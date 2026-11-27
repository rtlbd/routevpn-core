package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/money"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// KindProcess processes one verified webhook event.
const KindProcess = "payments.process"

// MaxWebhookBytes bounds a webhook request body.
const MaxWebhookBytes = 64 << 10

type processPayload struct {
	EventID int64 `json:"event_id"`
}

// Webhook authenticates a provider's webhook request and records its
// events; each new event is processed by a job. It returns how many events
// were new (a redelivered event is accepted and ignored).
func (s *Service) Webhook(ctx context.Context, providerName string, header http.Header, body []byte) (int, error) {
	prov, ok := s.providers.Get(providerName)
	if !ok {
		s.webhooks.WithLabelValues("unknown", "unknown_provider").Inc()
		return 0, ErrUnknownProvider
	}
	events, err := prov.VerifyWebhook(ctx, header, body)
	if err != nil {
		if errors.Is(err, ErrInvalidSignature) {
			s.webhooks.WithLabelValues(providerName, "invalid_signature").Inc()
			return 0, ErrInvalidSignature
		}
		s.webhooks.WithLabelValues(providerName, "error").Inc()
		return 0, err
	}
	for _, e := range events {
		if e.ID == "" || len(e.ID) > 200 || !validRef(e.ProviderRef) || (e.Type != EventSucceeded && e.Type != EventFailed) {
			s.webhooks.WithLabelValues(providerName, "error").Inc()
			return 0, ErrInvalidEvent
		}
	}
	accepted := 0
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		accepted = 0
		for _, e := range events {
			var id int64
			err := tx.QueryRow(ctx, `INSERT INTO payment_events (provider, provider_event_id, type, provider_ref)
				VALUES ($1, $2, $3, $4) ON CONFLICT (provider, provider_event_id) DO NOTHING RETURNING id`,
				providerName, e.ID, string(e.Type), e.ProviderRef).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue // redelivery
			}
			if err != nil {
				return err
			}
			if _, err := queue.Enqueue(ctx, tx, queue.EnqueueParams{
				Kind: KindProcess, Payload: processPayload{EventID: id}, Priority: 30, MaxAttempts: 20, Timeout: time.Minute,
				// Keyed on the stored event row, not the provider's event ID:
				// once retention has pruned a processed event, a redelivery is
				// a new row and must get a new job (the old job can outlive
				// the event; jobs are kept for WORKER_JOB_RETENTION).
				IdempotencyKey: fmt.Sprintf("payment_event:%d", id),
			}); err != nil {
				return err
			}
			accepted++
		}
		return nil
	})
	if err != nil {
		s.webhooks.WithLabelValues(providerName, "error").Inc()
		return 0, err
	}
	s.webhooks.WithLabelValues(providerName, "accepted").Add(float64(accepted))
	s.webhooks.WithLabelValues(providerName, "duplicate").Add(float64(len(events) - accepted))
	return accepted, nil
}

// Register adds the job handler to reg.
func (s *Service) Register(reg *queue.Registry) error {
	return reg.Register(KindProcess, queue.HandlerFunc(s.process))
}

func (s *Service) process(ctx context.Context, job *queue.Job) error {
	var p processPayload
	if err := job.DecodePayload(&p); err != nil {
		return err
	}
	var provider, ref, typ string
	var processed bool
	err := s.pool.QueryRow(ctx, `SELECT provider, provider_ref, type, processed_at IS NOT NULL FROM payment_events WHERE id = $1`, p.EventID).
		Scan(&provider, &ref, &typ, &processed)
	if errors.Is(err, pgx.ErrNoRows) || processed {
		return nil
	}
	if err != nil {
		return err
	}
	last := job.Attempt >= job.MaxAttempts
	done := func(payment *uuid.UUID, outcome string) error {
		_, err := s.pool.Exec(ctx, `UPDATE payment_events SET processed_at = now(), outcome = $2, payment_id = COALESCE($3, payment_id)
			WHERE id = $1 AND processed_at IS NULL`, p.EventID, outcome, payment)
		return err
	}
	prov, ok := s.providers.Get(provider)
	if !ok {
		return done(nil, "ignored") // the provider was removed from the configuration
	}
	var paymentID uuid.UUID
	err = s.pool.QueryRow(ctx, `SELECT id FROM payments WHERE provider = $1 AND provider_ref = $2`, provider, ref).Scan(&paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The webhook can overtake storing the reference after checkout.
		if !last {
			return queue.RetryAfter(fmt.Errorf("payments: no payment for %s reference yet", provider), 30*time.Second)
		}
		s.log.WarnContext(ctx, "webhook for an unknown payment", slog.String("provider", provider))
		return done(nil, "unknown_payment")
	}
	if err != nil {
		return err
	}
	// Never act on the webhook body alone: ask the provider.
	cctx, cancel := context.WithTimeout(ctx, providerTimeout)
	pp, err := prov.FetchPayment(cctx, ref)
	cancel()
	if err != nil {
		return err
	}
	if pp == nil || pp.ProviderRef != ref {
		return fmt.Errorf("payments: %s returned another payment", provider)
	}
	switch pp.State {
	case StatePending:
		if !last {
			return queue.RetryAfter(errors.New("payments: the provider still reports the payment pending"), time.Minute)
		}
		return done(&paymentID, "still_pending")
	case StateFailed:
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE payments SET status = 'failed', failed_at = now(),
				failure_reason = 'the provider reported the payment as failed' WHERE id = $1 AND status = 'pending'`, paymentID)
			if err != nil {
				return err
			}
			outcome := "ignored"
			if tag.RowsAffected() == 1 {
				outcome = "failed"
				s.outcomes.WithLabelValues(provider, "failed").Inc()
			}
			_, err = tx.Exec(ctx, `UPDATE payment_events SET processed_at = now(), outcome = $2, payment_id = $3
				WHERE id = $1 AND processed_at IS NULL`, p.EventID, outcome, paymentID)
			return err
		})
	case StateSucceeded:
		// Only a success records the amount, so only a success needs one.
		if !money.ValidCurrency(pp.Currency) || pp.AmountMinor < 0 || pp.AmountMinor > money.MaxAmount {
			// An adapter bug: nothing can be recorded from this answer. The
			// job is dead-lettered (alerted) and the event stays
			// unprocessed, so it can be replayed once the adapter is fixed.
			s.log.ErrorContext(ctx, "payment provider returned an invalid amount or currency", slog.String("provider", provider),
				slog.String("payment_id", paymentID.String()))
			return queue.Permanent(fmt.Errorf("payments: %s reported an invalid amount or currency", provider))
		}
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			outcome, err := s.confirm(ctx, tx, paymentID, pp)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE payment_events SET processed_at = now(), outcome = $2, payment_id = $3
				WHERE id = $1 AND processed_at IS NULL`, p.EventID, outcome, paymentID)
			return err
		})
	}
	return queue.Permanent(fmt.Errorf("payments: %s reported unknown state %q", provider, pp.State))
}

// ExpireTask runs ExpireStale every 10 minutes in the worker.
func (s *Service) ExpireTask() periodic.Task {
	return periodic.Task{Name: "payments_expire", Interval: 10 * time.Minute, Run: func(ctx context.Context) error {
		_, err := s.ExpireStale(ctx)
		return err
	}}
}

// Handle runs one job of this module's kind (tests and tools; the worker
// uses Register).
func (s *Service) Handle(ctx context.Context, job *queue.Job) error {
	if job.Kind != KindProcess {
		return fmt.Errorf("payments: no handler for %q", job.Kind)
	}
	return s.process(ctx, job)
}
