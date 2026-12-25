// Package payments accepts payments through provider adapters and verifies
// them server-side, and lets administrators record, approve and refund
// payments.
//
// A payment becomes succeeded only when (a) a verified provider webhook
// arrives and the provider's API, queried by the Core, confirms the payment
// with the expected amount and currency, or (b) an administrator records or
// approves it. Client input never changes a payment's state. Success,
// fulfilment (a subscription term), the ledger row and the invoice update
// commit together. Anything that cannot be applied automatically is held
// for review instead of being dropped.
//
// Design: docs/modules/payments.md, ADR-0020.
package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Payment statuses.
const (
	StatusPending   = "pending"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusReview    = "review"
	StatusRefunded  = "refunded"
	// StatusReturned: money held for review was refunded in full without
	// ever being applied.
	StatusReturned = "returned"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead   authctx.Permission = "payments:read"
	PermWrite  authctx.Permission = "payments:write"
	PermRefund authctx.Permission = "payments:refund"
)

// Timing.
const (
	// CheckoutTTL is how long a started checkout stays pending.
	CheckoutTTL = 24 * time.Hour
	// providerTimeout bounds one call to a provider.
	providerTimeout = 20 * time.Second
)

// Errors.
var (
	ErrNotFound            = errors.New("payments: payment not found")
	ErrForbidden           = errors.New("payments: forbidden")
	ErrProviderUnavailable = errors.New("payments: no payment provider is configured")
	ErrUnknownProvider     = errors.New("payments: unknown payment provider")
	ErrProviderFailed      = errors.New("payments: the payment provider failed")
	ErrPlanUnavailable     = errors.New("payments: the plan cannot be bought")
	ErrAccountInactive     = errors.New("payments: the account must be active")
	ErrInvalidState        = errors.New("payments: not allowed in the payment's current state")
	ErrInvalidAmount       = errors.New("payments: invalid amount")
	ErrDuplicateReference  = errors.New("payments: a payment with this reference already exists")
	ErrInvalidReference    = errors.New("payments: invalid reference")
	ErrInvalidEvent        = errors.New("payments: invalid webhook event")
	// ErrReferenceCredited: the money of a manual payment's reference was
	// already added to a wallet (ADR-0054).
	ErrReferenceCredited   = errors.New("payments: the reference was already credited to a wallet")
	ErrPriceChanged        = errors.New("payments: the price is not the one the customer agreed to")
	ErrInsufficientBalance = errors.New("payments: the wallet balance is too low")
	ErrAccountDeleted      = errors.New("payments: the account is deleted")
	// ErrSubscriptionSuspended: no term is sold with the wallet while the
	// current subscription is suspended.
	ErrSubscriptionSuspended = errors.New("payments: the current subscription is suspended")
	// ErrSubscriptionChanged: the current subscription does not end when the
	// customer who buys another term saw it end.
	ErrSubscriptionChanged = errors.New("payments: the subscription was renewed or changed meanwhile")
	// ErrNotRenewable: the plan is not the one of an active subscription
	// that goes on, or is not on sale (ADR-0055).
	ErrNotRenewable = errors.New("payments: there is no current subscription to this plan that can renew")
)

// Payment is one payment of an invoice.
type Payment struct {
	ID               uuid.UUID
	InvoiceID        uuid.UUID
	UserID           uuid.UUID
	Provider         string
	ProviderRef      *string
	AmountMinor      int64
	Currency         string
	Status           string
	CheckoutURL      *string
	FailureReason    *string
	ReviewReason     *string
	ReceivedMinor    *int64
	ReceivedCurrency *string
	RefundedMinor    int64
	RecordedBy       *uuid.UUID
	CreatedAt        time.Time
	UpdatedAt        time.Time
	SucceededAt      *time.Time
	FailedAt         *time.Time
}

const paymentColumns = `id, invoice_id, user_id, provider, provider_ref, amount_minor, currency, status, checkout_url,
	failure_reason, review_reason, received_minor, received_currency, refunded_minor, recorded_by, created_at, updated_at,
	succeeded_at, failed_at`

func scanPayment(row pgx.Row) (*Payment, error) {
	var p Payment
	if err := row.Scan(&p.ID, &p.InvoiceID, &p.UserID, &p.Provider, &p.ProviderRef, &p.AmountMinor, &p.Currency, &p.Status,
		&p.CheckoutURL, &p.FailureReason, &p.ReviewReason, &p.ReceivedMinor, &p.ReceivedCurrency, &p.RefundedMinor,
		&p.RecordedBy, &p.CreatedAt, &p.UpdatedAt, &p.SucceededAt, &p.FailedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

func getPayment(ctx context.Context, db database.DBTX, id uuid.UUID) (*Payment, error) {
	return scanPayment(db.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE id = $1`, id))
}

func lockPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Payment, error) {
	return scanPayment(tx.QueryRow(ctx, `SELECT `+paymentColumns+` FROM payments WHERE id = $1 FOR UPDATE`, id))
}

// Manager authorises administrative actions on a user's resources
// (implemented by *users.Service).
type Manager interface {
	CheckManage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*users.User, error)
}

// Service implements payment use cases.
type Service struct {
	pool      *pgxpool.Pool
	providers *Registry
	subs      *subscriptions.Service
	manager   Manager
	wallet    Wallet
	limiter   ratelimit.Hitter
	log       *slog.Logger
	outcomes  *prometheus.CounterVec
	webhooks  *prometheus.CounterVec
	purchases *prometheus.CounterVec
	renewals  *prometheus.CounterVec
	// renewalPage is how many due customers RenewDue reads at once.
	renewalPage int
}

var ruleCheckout = ratelimit.Rule{Name: "payments.checkout.user", Limit: 20, Window: time.Hour}

// NewService returns the service. providers may be empty; reg may be nil.
// The worker confirms and expires provider payments and renews plans
// (RenewDue), so it has the wallet but no limiter: what customers ask for
// themselves fails there.
func NewService(pool *pgxpool.Pool, providers *Registry, subs *subscriptions.Service, manager Manager, wallet Wallet, limiter ratelimit.Hitter,
	log *slog.Logger, reg prometheus.Registerer) (*Service, error) {
	if providers == nil {
		providers, _ = NewRegistry()
	}
	s := &Service{pool: pool, providers: providers, subs: subs, manager: manager, wallet: wallet, limiter: limiter, log: log, renewalPage: 500,
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "payments", Name: "outcomes_total",
			Help: "Payment state changes by provider and outcome (succeeded, review, failed, refunded, expired). " +
				"The provider is manual for payments staff recorded and wallet for those paid with the prepaid balance."}, []string{"provider", "outcome"}),
		webhooks: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "payments", Name: "webhooks_total",
			Help: "Webhook requests by provider and result (accepted, duplicate, invalid_signature, unknown_provider, error)."}, []string{"provider", "result"}),
		purchases: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "wallet", Name: "purchases_total",
			Help: "Purchases with a customer's wallet by outcome (succeeded, insufficient_balance, price_changed, " +
				"refused: the plan, its price or the subscription does not allow it, error)."}, []string{"outcome"}),
		renewals: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "wallet", Name: "auto_renewals_total",
			Help: "Automatic renewals from customers' wallets by outcome (renewed: a term was bought, error: an attempt that failed " +
				"and is made again at the next run). A customer without enough money or agreement is not counted."}, []string{"outcome"}),
	}
	for _, o := range []string{renewalRenewed, renewalError} {
		s.renewals.WithLabelValues(o)
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{s.outcomes, s.webhooks, s.purchases, s.renewals} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// Providers lists the configured provider names.
func (s *Service) Providers() []string { return s.providers.Names() }

func (s *Service) provider(name string) (Provider, error) {
	if name == "" {
		names := s.providers.Names()
		switch len(names) {
		case 0:
			return nil, ErrProviderUnavailable
		case 1:
			name = names[0]
		default:
			return nil, ErrUnknownProvider
		}
	}
	p, ok := s.providers.Get(name)
	if !ok {
		if len(s.providers.Names()) == 0 {
			return nil, ErrProviderUnavailable
		}
		return nil, ErrUnknownProvider
	}
	return p, nil
}

func insertPayment(ctx context.Context, tx pgx.Tx, inv *billing.Invoice, provider string, ref *string, recordedBy *uuid.UUID) (*Payment, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	p, err := scanPayment(tx.QueryRow(ctx, `INSERT INTO payments (id, invoice_id, user_id, provider, provider_ref, amount_minor, currency, recorded_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+paymentColumns,
		id, inv.ID, inv.UserID, provider, ref, inv.TotalMinor, inv.Currency, recordedBy))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "payments_provider_ref_uq" {
		return nil, ErrDuplicateReference
	}
	return p, err
}

// sellable loads a plan the customer may buy now, with a price for them in
// currency (their own, or the plan's).
func sellable(ctx context.Context, tx pgx.Tx, userID, planID uuid.UUID, currency string, public bool) (*plans.Plan, error) {
	if _, err := plans.GetForShare(ctx, tx, planID); err != nil {
		if errors.Is(err, plans.ErrNotFound) {
			return nil, ErrPlanUnavailable
		}
		return nil, err
	}
	p, err := plans.Get(ctx, tx, planID)
	if err != nil {
		return nil, err
	}
	if p.Status != plans.StatusActive || (public && !p.Public) {
		return nil, ErrPlanUnavailable
	}
	if _, _, err := billing.PriceFor(ctx, tx, userID, p, currency); err != nil {
		return nil, err
	}
	return p, nil
}

// refusePlanChange refuses to sell a plan to a customer whose current
// subscription is for another one, before anything is created.
func refusePlanChange(ctx context.Context, tx pgx.Tx, userID, planID uuid.UUID) error {
	var current uuid.UUID
	err := tx.QueryRow(ctx, `SELECT plan_id FROM subscriptions WHERE user_id = $1 AND status IN ('active', 'suspended')`, userID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err == nil && current != planID {
		return subscriptions.ErrPlanChange
	}
	return err
}

// Checkout starts a payment for one term of a public plan through a
// provider ("" picks the only configured one). The payment stays pending
// until the provider confirms it.
func (s *Service) Checkout(ctx context.Context, p *authctx.Principal, planID uuid.UUID, currency, providerName string) (*Payment, error) {
	prov, err := s.provider(providerName)
	if err != nil {
		return nil, err
	}
	if s.limiter == nil {
		return nil, errors.New("payments: checkout needs a rate limiter (API process only)")
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleCheckout, p.UserID.String()); err != nil {
		return nil, err
	}
	var pay *Payment
	var desc string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM users WHERE id = $1 FOR SHARE`, p.UserID).Scan(&status); err != nil {
			return err
		}
		if status != string(users.StatusActive) {
			return ErrAccountInactive
		}
		plan, err := sellable(ctx, tx, p.UserID, planID, currency, true)
		if err != nil {
			return err
		}
		if price, _, _ := billing.PriceFor(ctx, tx, p.UserID, plan, currency); price <= 0 {
			return ErrPlanUnavailable // free plans are granted, not sold
		}
		if err := refusePlanChange(ctx, tx, p.UserID, planID); err != nil {
			return err
		}
		inv, err := billing.CreatePlanInvoice(ctx, tx, p.UserID, plan, currency)
		if err != nil {
			return err
		}
		desc = inv.Lines[0].Description
		pay, err = insertPayment(ctx, tx, inv, prov.Name(), nil, nil)
		return err
	})
	if err != nil {
		return nil, err
	}

	cctx, cancel := context.WithTimeout(ctx, providerTimeout)
	co, cerr := prov.CreateCheckout(cctx, CheckoutRequest{PaymentID: pay.ID, AmountMinor: pay.AmountMinor, Currency: pay.Currency, Description: desc})
	cancel()
	if cerr == nil {
		cerr = validCheckout(co)
	}
	if cerr != nil {
		s.log.WarnContext(ctx, "payment checkout failed", slog.String("provider", prov.Name()), slog.String("payment_id", pay.ID.String()),
			slog.String("error", cerr.Error()))
		// Not cancelled with the request: the outcome must be recorded.
		bg := context.WithoutCancel(ctx)
		if err := pgx.BeginFunc(bg, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(bg, `UPDATE payments SET status = 'failed', failed_at = now(), failure_reason = 'the checkout could not be created'
				WHERE id = $1 AND status = 'pending'`, pay.ID); err != nil {
				return err
			}
			_, err := tx.Exec(bg, `UPDATE invoices SET status = 'void', voided_at = now() WHERE id = $1 AND status = 'open'`, pay.InvoiceID)
			return err
		}); err != nil {
			return nil, err
		}
		s.outcomes.WithLabelValues(prov.Name(), "checkout_failed").Inc()
		return nil, ErrProviderFailed
	}
	// Stored even if the client has gone: the provider will send webhooks
	// for this reference.
	out, err := scanPayment(s.pool.QueryRow(context.WithoutCancel(ctx), `UPDATE payments SET provider_ref = $2, checkout_url = $3
		WHERE id = $1 AND provider_ref IS NULL RETURNING `+paymentColumns, pay.ID, co.ProviderRef, co.URL))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "payments_provider_ref_uq" {
		return nil, ErrProviderFailed // the provider returned a reference it already used
	}
	return out, err
}

func validCheckout(co *Checkout) error {
	if co == nil || !validRef(co.ProviderRef) {
		return fmt.Errorf("%w: invalid provider reference", ErrProviderFailed)
	}
	u, err := url.Parse(co.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || len(co.URL) > 2000 {
		return fmt.Errorf("%w: invalid checkout URL", ErrProviderFailed)
	}
	return nil
}

func validRef(ref string) bool {
	if ref == "" || len(ref) > 200 {
		return false
	}
	for _, r := range ref {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// hold puts a locked payment on review with what was received.
func (s *Service) hold(ctx context.Context, tx pgx.Tx, pay *Payment, received int64, currency, reason string) error {
	if len(reason) > 500 {
		reason = reason[:500]
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET status = 'review', review_reason = $2, received_minor = $3, received_currency = $4,
		failed_at = NULL, failure_reason = NULL WHERE id = $1`, pay.ID, reason, received, currency); err != nil {
		return err
	}
	s.outcomes.WithLabelValues(pay.Provider, "review").Inc()
	s.log.WarnContext(ctx, "payment held for review", slog.String("payment_id", pay.ID.String()), slog.String("provider", pay.Provider),
		slog.String("reason", reason))
	return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "payments.held_for_review"}.
		Target("payment", pay.ID.String()).With("invoice_id", pay.InvoiceID.String()).With("reason", reason))
}

// fulfilmentRefused reports business reasons a term cannot be applied.
func fulfilmentRefused(err error) (string, bool) {
	switch {
	case errors.Is(err, subscriptions.ErrPlanChange):
		return "the customer's current subscription is for another plan", true
	case errors.Is(err, subscriptions.ErrAccountNotEligible):
		return "the customer's account is not active", true
	case errors.Is(err, subscriptions.ErrPlanArchived):
		return "the plan is archived", true
	}
	return "", false
}

// settle applies a confirmed payment to its locked, unsettled invoice: the
// subscription term, the payment's success, the ledger row, the invoice
// and the receipt, or for an automatic renewal (a wallet payment without an
// actor, ADR-0055) its own message. Business refusals are returned
// unwrapped.
func (s *Service) settle(ctx context.Context, tx pgx.Tx, pay *Payment, inv *billing.Invoice, received int64, actor *authctx.Principal, allowArchived bool, change subscriptions.PlanChange) (*subscriptions.Fulfilment, error) {
	line := inv.PlanLine()
	if line == nil || line.PlanID == nil || line.DurationDays == nil {
		return nil, fmt.Errorf("payments: invoice %s has no plan line", inv.ID)
	}
	f, err := s.subs.Fulfil(ctx, tx, subscriptions.FulfilRequest{UserID: pay.UserID, PlanID: *line.PlanID, Source: subscriptions.SourcePayment,
		Days: *line.DurationDays, Actor: actor, AllowArchived: allowArchived, Reason: "invoice " + fmt.Sprint(inv.Number), Change: change})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET status = 'succeeded', succeeded_at = now(), received_minor = $2, received_currency = $3,
		review_reason = NULL, failed_at = NULL, failure_reason = NULL WHERE id = $1`, pay.ID, received, inv.Currency); err != nil {
		return nil, err
	}
	// The ledger names the administrator who acted, not a customer who paid
	// with their own wallet.
	var actorID *uuid.UUID
	if actor != nil && actor.UserID != pay.UserID {
		actorID = &actor.UserID
	}
	if _, err := billing.Record(ctx, tx, billing.Transaction{UserID: pay.UserID, InvoiceID: inv.ID, PaymentID: pay.ID, Kind: billing.KindPayment,
		AmountMinor: received, Currency: inv.Currency, Description: "Payment, invoice " + fmt.Sprint(inv.Number), ActorID: actorID}); err != nil {
		return nil, err
	}
	if err := billing.SetStatus(ctx, tx, inv.ID, billing.InvoicePaid); err != nil {
		return nil, err
	}
	message := notifications.PaymentReceipt
	if pay.Provider == ProviderWallet && actor == nil {
		message = notifications.SubscriptionRenewed
	}
	if _, err := notifications.Notify(ctx, tx, pay.UserID, message, pay.ID.String(), map[string]string{
		"invoice_number": fmt.Sprint(inv.Number), "amount_minor": fmt.Sprint(received), "currency": inv.Currency,
		"plan_name": f.Subscription.PlanName, "ends_at": f.Subscription.EndsAt.UTC().Format(time.RFC3339),
	}); err != nil {
		return nil, err
	}
	s.outcomes.WithLabelValues(pay.Provider, "succeeded").Inc()
	return f, nil
}

// confirm applies a provider-confirmed payment, or holds it for review. It
// returns the event outcome.
func (s *Service) confirm(ctx context.Context, tx pgx.Tx, paymentID uuid.UUID, pp *ProviderPayment) (string, error) {
	pay, err := lockPayment(ctx, tx, paymentID)
	if err != nil {
		return "", err
	}
	switch pay.Status {
	case StatusSucceeded, StatusRefunded, StatusReview, StatusReturned:
		return "already_processed", nil
	}
	if pp.AmountMinor != pay.AmountMinor || pp.Currency != pay.Currency {
		return "review", s.hold(ctx, tx, pay, pp.AmountMinor, pp.Currency,
			fmt.Sprintf("the provider reported %d %s, %d %s was expected", pp.AmountMinor, pp.Currency, pay.AmountMinor, pay.Currency))
	}
	inv, err := billing.Lock(ctx, tx, pay.InvoiceID)
	if err != nil {
		return "", err
	}
	if inv.Status != billing.InvoiceOpen && inv.Status != billing.InvoiceVoid {
		return "review", s.hold(ctx, tx, pay, pp.AmountMinor, pp.Currency, "the invoice was already "+inv.Status+" by another payment")
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return "", err
	}
	f, err := s.settle(ctx, sp, pay, inv, pp.AmountMinor, nil, true, subscriptions.NoPlanChange)
	if reason, refused := fulfilmentRefused(err); refused {
		if rerr := sp.Rollback(ctx); rerr != nil {
			return "", rerr
		}
		return "review", s.hold(ctx, tx, pay, pp.AmountMinor, pp.Currency, reason)
	}
	if err != nil {
		_ = sp.Rollback(ctx)
		return "", err
	}
	if err := sp.Commit(ctx); err != nil {
		return "", err
	}
	return "succeeded", audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "payments.succeeded"}.
		Target("payment", pay.ID.String()).With("invoice_id", inv.ID.String()).With("provider", pay.Provider).
		With("amount_minor", pp.AmountMinor).With("currency", pp.Currency).With("subscription_id", f.Subscription.ID.String()))
}

// cleanText validates a free-text field (no control characters).
func cleanText(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) > max {
		return "", false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return s, true
}

// RecordManual records a payment an administrator received by other means
// (bank transfer, cash) for one term of a plan at its price, and applies it.
// reference must be unique among manual payments (for example the bank
// transfer ID), however it is typed (billing.NormalizeReference), and not
// one that was credited to a wallet.
func (s *Service) RecordManual(ctx context.Context, actor *authctx.Principal, userID, planID uuid.UUID, currency, reference, note string) (*Payment, error) {
	if _, _, err := manualInput(actor, reference, note); err != nil {
		return nil, err
	}
	var out *Payment
	err := idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, err = s.RecordManualTx(ctx, tx, actor, userID, planID, currency, reference, note)
		return err
	})
	return out, err
}

// manualInput authorises a manual payment and cleans its reference and
// note.
func manualInput(actor *authctx.Principal, reference, note string) (string, string, error) {
	if !actor.Has(PermWrite) {
		return "", "", ErrForbidden
	}
	ref, ok := cleanText(reference, 200)
	if !ok || ref == "" {
		return "", "", ErrInvalidReference
	}
	note, ok = cleanText(note, 500)
	if !ok {
		return "", "", &users.ValidationError{Fields: []users.FieldError{{Field: "note", Reason: "must be at most 500 characters without control characters"}}}
	}
	return ref, note, nil
}

// RecordManualTx is RecordManual inside the caller's transaction (an
// account created with a paid plan, ADR-0045): invoice, payment,
// settlement, receipt and audit commit or roll back with the caller's
// work.
func (s *Service) RecordManualTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, currency, reference, note string) (*Payment, error) {
	ref, note, err := manualInput(actor, reference, note)
	if err != nil {
		return nil, err
	}
	if _, err := s.manager.CheckManage(ctx, tx, actor, userID, PermWrite); err != nil {
		return nil, err
	}
	if err := s.refuseUsed(ctx, tx, ref); err != nil {
		return nil, err
	}
	plan, err := sellable(ctx, tx, userID, planID, currency, false)
	if err != nil {
		return nil, err
	}
	inv, err := billing.CreatePlanInvoice(ctx, tx, userID, plan, currency)
	if err != nil {
		return nil, err
	}
	pay, err := insertPayment(ctx, tx, inv, ProviderManual, &ref, &actor.UserID)
	if err != nil {
		return nil, err
	}
	if _, err := s.settle(ctx, tx, pay, inv, inv.TotalMinor, actor, false, subscriptions.NoPlanChange); err != nil {
		return nil, err
	}
	out, err := getPayment(ctx, tx, pay.ID)
	if err != nil {
		return nil, err
	}
	ev := audit.User(actor.UserID, "admin.payment_recorded").Target("payment", pay.ID.String()).With("user_id", userID.String()).
		With("invoice_id", inv.ID.String()).With("amount_minor", inv.TotalMinor).With("currency", currency).With("reference", ref)
	if note != "" {
		ev = ev.With("note", note)
	}
	if err := audit.Record(ctx, tx, ev); err != nil {
		return nil, err
	}
	return out, nil
}

// authorise checks the actor against the payment's customer and returns the
// customer and the payment, both locked.
func (s *Service) authorise(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, id uuid.UUID, perm authctx.Permission) (*users.User, *Payment, error) {
	if !actor.Has(perm) {
		return nil, nil, ErrForbidden
	}
	var owner uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT user_id FROM payments WHERE id = $1`, id).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	u, err := s.manager.CheckManage(ctx, tx, actor, owner, perm)
	if err != nil {
		return nil, nil, err
	}
	pay, err := lockPayment(ctx, tx, id)
	return u, pay, err
}

// Approve applies a payment held for review, with the amount actually
// received. The invoice must not have been settled by another payment, and
// the received currency must be the invoice's (otherwise refund it).
func (s *Service) Approve(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Payment, error) {
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Payment
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, pay, err := s.authorise(ctx, tx, actor, id, PermWrite)
		if err != nil {
			return err
		}
		if pay.Status != StatusReview || pay.ReceivedMinor == nil || pay.ReceivedCurrency == nil {
			return ErrInvalidState
		}
		inv, err := billing.Lock(ctx, tx, pay.InvoiceID)
		if err != nil {
			return err
		}
		if (inv.Status != billing.InvoiceOpen && inv.Status != billing.InvoiceVoid) || *pay.ReceivedCurrency != inv.Currency {
			return ErrInvalidState
		}
		if _, err := s.settle(ctx, tx, pay, inv, *pay.ReceivedMinor, actor, true, subscriptions.NoPlanChange); err != nil {
			return err
		}
		if out, err = getPayment(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.payment_approved").Target("payment", id.String()).
			With("user_id", pay.UserID.String()).With("amount_minor", *pay.ReceivedMinor).With("reason", reason))
	})
	return out, err
}

// Refund returns part or all of a succeeded payment through its provider
// (manual payments: the money was returned by other means and is only
// recorded; wallet payments: it goes back into the customer's wallet, in
// the same transaction). The subscription is not changed; cancel it separately if
// needed. A payment held for review is returned in full instead (status
// returned): it was never applied, so the ledger and invoice stay as they
// are.
func (s *Service) Refund(ctx context.Context, actor *authctx.Principal, id uuid.UUID, amountMinor int64, reason string) (*Payment, error) {
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Payment
	err = idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		customer, pay, err := s.authorise(ctx, tx, actor, id, PermRefund)
		if err != nil {
			return err
		}
		held := pay.Status == StatusReview
		if (pay.Status != StatusSucceeded && !held) || pay.ReceivedMinor == nil || pay.ReceivedCurrency == nil {
			return ErrInvalidState
		}
		remaining := *pay.ReceivedMinor - pay.RefundedMinor
		if amountMinor < 1 || amountMinor > remaining || (held && amountMinor != remaining) {
			return ErrInvalidAmount // money held for review is returned in full
		}
		switch pay.Provider {
		case ProviderManual:
		case ProviderWallet:
			if err := s.refundToWallet(ctx, tx, actor, customer, pay, amountMinor); err != nil {
				return err
			}
		default:
			prov, ok := s.providers.Get(pay.Provider)
			if !ok || pay.ProviderRef == nil {
				return ErrUnknownProvider
			}
			// The payment row stays locked during the call, so two
			// refunds cannot both pass the remaining-amount check. The
			// idempotency key identifies this refund (amount refunded
			// before it, and its amount): if the commit below fails after
			// the provider refunded, a retry does not refund twice.
			key := fmt.Sprintf("%s:%d:%d", id, pay.RefundedMinor, amountMinor)
			cctx, cancel := context.WithTimeout(ctx, providerTimeout)
			err := prov.Refund(cctx, RefundRequest{ProviderRef: *pay.ProviderRef, AmountMinor: amountMinor,
				Currency: *pay.ReceivedCurrency, IdempotencyKey: key})
			cancel()
			if err != nil {
				s.log.WarnContext(ctx, "payment refund failed", slog.String("payment_id", id.String()), slog.String("error", err.Error()))
				return ErrProviderFailed
			}
		}
		if held {
			return s.returnHeld(ctx, tx, actor, pay, reason, &out)
		}
		full := amountMinor == remaining
		if _, err := tx.Exec(ctx, `UPDATE payments SET refunded_minor = refunded_minor + $2,
			status = CASE WHEN $3 THEN 'refunded' ELSE status END WHERE id = $1`, id, amountMinor, full); err != nil {
			return err
		}
		inv, err := billing.Lock(ctx, tx, pay.InvoiceID)
		if err != nil {
			return err
		}
		if _, err := billing.Record(ctx, tx, billing.Transaction{UserID: pay.UserID, InvoiceID: inv.ID, PaymentID: id, Kind: billing.KindRefund,
			AmountMinor: -amountMinor, Currency: *pay.ReceivedCurrency, Description: "Refund, invoice " + fmt.Sprint(inv.Number),
			ActorID: &actor.UserID}); err != nil {
			return err
		}
		if full {
			if err := billing.SetStatus(ctx, tx, inv.ID, billing.InvoiceRefunded); err != nil {
				return err
			}
			s.outcomes.WithLabelValues(pay.Provider, "refunded").Inc()
		}
		if _, err := notifications.Notify(ctx, tx, pay.UserID, notifications.PaymentRefunded,
			fmt.Sprintf("%s:%d", id, pay.RefundedMinor+amountMinor), map[string]string{
				"invoice_number": fmt.Sprint(inv.Number), "amount_minor": fmt.Sprint(amountMinor), "currency": *pay.ReceivedCurrency,
			}); err != nil {
			return err
		}
		if out, err = getPayment(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.payment_refunded").Target("payment", id.String()).
			With("user_id", pay.UserID.String()).With("amount_minor", amountMinor).With("full", full).With("reason", reason))
	})
	return out, err
}

// returnHeld records that money held for review went back to the customer.
// It was never applied, so the money ledger and the invoice are unchanged.
func (s *Service) returnHeld(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, pay *Payment, reason string, out **Payment) error {
	if _, err := tx.Exec(ctx, `UPDATE payments SET status = 'returned', refunded_minor = received_minor WHERE id = $1`, pay.ID); err != nil {
		return err
	}
	inv, err := billing.Get(ctx, tx, pay.InvoiceID)
	if err != nil {
		return err
	}
	if _, err := notifications.Notify(ctx, tx, pay.UserID, notifications.PaymentRefunded, pay.ID.String()+":returned", map[string]string{
		"invoice_number": fmt.Sprint(inv.Number), "amount_minor": fmt.Sprint(*pay.ReceivedMinor), "currency": *pay.ReceivedCurrency,
	}); err != nil {
		return err
	}
	s.outcomes.WithLabelValues(pay.Provider, "returned").Inc()
	if *out, err = getPayment(ctx, tx, pay.ID); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.payment_returned").Target("payment", pay.ID.String()).
		With("user_id", pay.UserID.String()).With("amount_minor", *pay.ReceivedMinor).With("currency", *pay.ReceivedCurrency).
		With("reason", reason))
}

// ExpireStale fails checkouts pending for longer than CheckoutTTL and voids
// their invoices. A provider confirmation that still arrives later is
// applied normally (or held for review if the invoice was paid since).
func (s *Service) ExpireStale(ctx context.Context) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE payments SET status = 'failed', failed_at = now(), failure_reason = 'the checkout expired'
			WHERE status = 'pending' AND provider NOT IN ('manual', 'wallet') AND created_at < now() - make_interval(secs => $1)
			RETURNING provider`, CheckoutTTL.Seconds())
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, p := range names {
			s.outcomes.WithLabelValues(p, "expired").Inc()
		}
		n = int64(len(names))
		_, err = tx.Exec(ctx, `UPDATE invoices i SET status = 'void', voided_at = now()
			WHERE i.status = 'open' AND i.created_at < now() - make_interval(secs => $1)
			  AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.invoice_id = i.id AND p.status IN ('pending', 'review', 'succeeded', 'refunded'))`,
			CheckoutTTL.Seconds())
		return err
	})
	return n, err
}
