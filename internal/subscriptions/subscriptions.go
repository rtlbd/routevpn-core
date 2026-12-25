// Package subscriptions owns the subscription lifecycle: activation (admin
// grant in Phase 3; payments and scratch cards), extension, suspension,
// reactivation, cancellation and expiry, with a full append-only history.
// Subscription state is derived only from server-side records, never from
// client input. Design: docs/modules/subscriptions.md.
package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Status of a subscription.
type Status string

// Statuses. active and suspended are "current"; expired and cancelled are
// terminal.
const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusExpired   Status = "expired"
	StatusCancelled Status = "cancelled"
)

// Current reports whether s is a non-terminal status.
func (s Status) Current() bool { return s == StatusActive || s == StatusSuspended }

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead  authctx.Permission = "subscriptions:read"
	PermWrite authctx.Permission = "subscriptions:write"
)

// KindExpire ends a subscription whose period is over. It is scheduled at
// ends_at and is idempotent; a periodic sweep catches anything it missed.
const KindExpire = "subscriptions.expire"

// MaxExtendDays bounds a single extension.
const MaxExtendDays = 3660

// Errors.
var (
	ErrNotFound           = errors.New("subscriptions: subscription not found")
	ErrHasCurrent         = errors.New("subscriptions: the user already has a current subscription")
	ErrInvalidState       = errors.New("subscriptions: not allowed in the subscription's current state")
	ErrPlanArchived       = errors.New("subscriptions: the plan is archived")
	ErrAccountNotEligible = errors.New("subscriptions: the account must be active (e-mail verified, not suspended)")
	ErrForbidden          = errors.New("subscriptions: forbidden")
)

// Subscription is an entitlement with a snapshot of its plan.
type Subscription struct {
	ID                  uuid.UUID
	UserID              uuid.UUID
	PlanID              uuid.UUID
	Status              Status
	Source              string
	PlanCode            string
	PlanName            string
	DurationDays        int
	DeviceLimit         int
	BandwidthLimitBytes *int64
	Tier                string
	AllowedRegions      []string
	StartsAt            time.Time
	EndsAt              time.Time
	CancelAtPeriodEnd   bool
	SuspendedAt         *time.Time
	SuspendReason       *string
	EndedAt             *time.Time
	EndReason           *string
	GrantedBy           *uuid.UUID
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// HistoryEntry is one state change.
type HistoryEntry struct {
	ID           int64
	Event        string
	FromStatus   *Status
	ToStatus     Status
	EndsAtBefore *time.Time
	EndsAtAfter  time.Time
	ActorType    string
	ActorID      *uuid.UUID
	Reason       *string
	OccurredAt   time.Time
}

// Manager authorises administrative actions on another user's resources
// (implemented by *users.Service).
type Manager interface {
	CheckManage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*users.User, error)
}

// Service implements subscription use cases.
type Service struct {
	pool    *pgxpool.Pool
	manager Manager
	log     *slog.Logger
	events  *prometheus.CounterVec
}

// NewService returns the service. reg may be nil.
func NewService(pool *pgxpool.Pool, manager Manager, log *slog.Logger, reg prometheus.Registerer) *Service {
	s := &Service{pool: pool, manager: manager, log: log}
	s.events = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "subscription", Name: "events_total",
		Help: "Subscription state changes by event.",
	}, []string{"event"})
	if reg != nil {
		reg.MustRegister(s.events)
	}
	return s
}

const subColumns = `s.id, s.user_id, s.plan_id, s.status, s.source, s.plan_code, s.plan_name, s.duration_days,
	s.device_limit, s.bandwidth_limit_bytes, s.tier, s.allowed_regions, s.starts_at, s.ends_at,
	s.cancel_at_period_end, s.suspended_at, s.suspend_reason, s.ended_at, s.end_reason, s.granted_by,
	s.created_at, s.updated_at`

func scanSub(row pgx.Row, extra ...any) (*Subscription, error) {
	var s Subscription
	var status string
	dst := []any{&s.ID, &s.UserID, &s.PlanID, &status, &s.Source, &s.PlanCode, &s.PlanName, &s.DurationDays,
		&s.DeviceLimit, &s.BandwidthLimitBytes, &s.Tier, &s.AllowedRegions, &s.StartsAt, &s.EndsAt,
		&s.CancelAtPeriodEnd, &s.SuspendedAt, &s.SuspendReason, &s.EndedAt, &s.EndReason, &s.GrantedBy,
		&s.CreatedAt, &s.UpdatedAt}
	if err := row.Scan(append(dst, extra...)...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("subscriptions: scan: %w", err)
	}
	s.Status = Status(status)
	if s.AllowedRegions == nil {
		s.AllowedRegions = []string{}
	}
	return &s, nil
}

// lock loads a subscription FOR UPDATE and reports whether its period is
// over by the database clock.
func lock(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Subscription, bool, error) {
	var due bool
	s, err := scanSub(tx.QueryRow(ctx, `SELECT `+subColumns+`, s.ends_at <= now() FROM subscriptions s WHERE s.id = $1 FOR UPDATE`, id), &due)
	return s, due, err
}

func reload(ctx context.Context, db database.DBTX, id uuid.UUID) (*Subscription, error) {
	return scanSub(db.QueryRow(ctx, `SELECT `+subColumns+` FROM subscriptions s WHERE s.id = $1`, id))
}

// actorOf returns the history actor columns (nil principal = system).
func actorOf(p *authctx.Principal) (string, *uuid.UUID) {
	if p == nil {
		return "system", nil
	}
	id := p.UserID
	return "user", &id
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func addHistory(ctx context.Context, tx pgx.Tx, after *Subscription, event string, from *Status, endsBefore *time.Time, actor *authctx.Principal, reason string) error {
	actorType, actorID := actorOf(actor)
	var fromStr *string
	if from != nil {
		v := string(*from)
		fromStr = &v
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO subscription_history (subscription_id, event, from_status, to_status, ends_at_before, ends_at_after, actor_type, actor_id, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		after.ID, event, fromStr, string(after.Status), endsBefore, after.EndsAt, actorType, actorID, strPtr(reason))
	if err != nil {
		return fmt.Errorf("subscriptions: history: %w", err)
	}
	return nil
}

type expirePayload struct {
	SubscriptionID uuid.UUID `json:"subscription_id"`
}

// scheduleExpiry enqueues the expiry job for the subscription's current end.
// The key includes the end time, so every extension schedules a new job and
// earlier jobs become no-ops.
func scheduleExpiry(ctx context.Context, tx pgx.Tx, s *Subscription) error {
	_, err := queue.Enqueue(ctx, tx, queue.EnqueueParams{
		Kind:           KindExpire,
		Payload:        expirePayload{SubscriptionID: s.ID},
		RunAt:          s.EndsAt,
		MaxAttempts:    20,
		Timeout:        time.Minute,
		IdempotencyKey: fmt.Sprintf("%s:%d", s.ID, s.EndsAt.UnixMicro()),
	})
	return err
}

func validReason(reason string, required bool) (string, error) {
	if reason == "" && !required {
		return "", nil
	}
	return users.ValidateReason(reason)
}

func (s *Service) observe(event string) { s.events.WithLabelValues(event).Inc() }

// Grant activates a subscription to planID for userID, starting now. The
// account must be active and must not already have a current subscription.
func (s *Service) Grant(ctx context.Context, actor *authctx.Principal, userID, planID uuid.UUID, reason string) (*Subscription, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if _, err := validReason(reason, false); err != nil {
		return nil, err
	}
	var out *Subscription
	err := idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, err = s.GrantTx(ctx, tx, actor, userID, planID, reason)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.observe("activated")
	return out, nil
}

// GrantTx is Grant inside the caller's transaction (an account created
// with a plan, ADR-0045). The caller counts the event with
// Observe("activated") once the transaction committed.
func (s *Service) GrantTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, reason string) (*Subscription, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	reason, err := validReason(reason, false)
	if err != nil {
		return nil, err
	}
	u, err := s.manager.CheckManage(ctx, tx, actor, userID, PermWrite)
	if err != nil {
		return nil, err
	}
	if u.Status != users.StatusActive {
		return nil, ErrAccountNotEligible
	}
	p, err := plans.GetForShare(ctx, tx, planID)
	if err != nil {
		return nil, err
	}
	if p.Status != plans.StatusActive {
		return nil, ErrPlanArchived
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	out, err := scanSub(tx.QueryRow(ctx, `
		INSERT INTO subscriptions AS s (id, user_id, plan_id, status, source, plan_code, plan_name, duration_days,
		                           device_limit, bandwidth_limit_bytes, tier, allowed_regions, starts_at, ends_at, granted_by)
		VALUES ($1, $2, $3, 'active', 'admin', $4, $5, $6, $7, $8, $9, $10, now(), now() + make_interval(days => $6), $11)
		RETURNING `+subColumns,
		id, userID, planID, p.Code, p.Name, p.DurationDays, p.DeviceLimit, p.BandwidthLimitBytes, p.Tier, p.AllowedRegions, actor.UserID))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "subscriptions_one_current_per_user_uq" {
			return nil, ErrHasCurrent
		}
		return nil, err
	}
	if err := addHistory(ctx, tx, out, "activated", nil, nil, actor, reason); err != nil {
		return nil, err
	}
	if err := scheduleExpiry(ctx, tx, out); err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.subscription_granted").Target("subscription", out.ID.String()).
		With("user_id", userID.String()).With("plan_code", p.Code).With("ends_at", out.EndsAt.UTC().Format(time.RFC3339))); err != nil {
		return nil, err
	}
	return out, nil
}

// manage runs fn on a locked subscription after authorising the actor
// against its owner.
func (s *Service) manage(ctx context.Context, actor *authctx.Principal, id uuid.UUID, fn func(tx pgx.Tx, sub *Subscription, due bool) error) error {
	if !actor.Has(PermWrite) {
		return ErrForbidden
	}
	return idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		return s.manageTx(ctx, tx, actor, id, fn)
	})
}

// manageTx is manage inside the caller's transaction.
func (s *Service) manageTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, id uuid.UUID, fn func(tx pgx.Tx, sub *Subscription, due bool) error) error {
	if !actor.Has(PermWrite) {
		return ErrForbidden
	}
	// Authorise against the owner first (locks the user row), then lock
	// the subscription: the same order as Grant, so no deadlock.
	var owner uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT user_id FROM subscriptions WHERE id = $1`, id).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := s.manager.CheckManage(ctx, tx, actor, owner, PermWrite); err != nil {
		return err
	}
	sub, due, err := lock(ctx, tx, id)
	if err != nil {
		return err
	}
	return fn(tx, sub, due)
}

// Observe counts a subscription event (Suspended, Reactivated) after the
// caller's transaction committed: SuspendTx and ReactivateTx do not.
func (s *Service) Observe(event string) { s.observe(event) }

// Extend adds days to a current subscription. The extension counts from the
// later of now and the current end, so a subscription whose period ran out
// but has not been expired yet does not get time back retroactively.
func (s *Service) Extend(ctx context.Context, actor *authctx.Principal, id uuid.UUID, days int, reason string) (*Subscription, error) {
	if days < 1 || days > MaxExtendDays {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "days", Reason: fmt.Sprintf("must be 1-%d", MaxExtendDays)}}}
	}
	reason, err := validReason(reason, false)
	if err != nil {
		return nil, err
	}
	var out *Subscription
	err = s.manage(ctx, actor, id, func(tx pgx.Tx, sub *Subscription, _ bool) error {
		if !sub.Status.Current() {
			return ErrInvalidState
		}
		before := sub.EndsAt
		var err error
		out, err = scanSub(tx.QueryRow(ctx, `
			UPDATE subscriptions s SET ends_at = GREATEST(ends_at, now()) + make_interval(days => $2)
			WHERE id = $1 RETURNING `+subColumns, id, days))
		if err != nil {
			return err
		}
		from := sub.Status
		if err := addHistory(ctx, tx, out, "extended", &from, &before, actor, reason); err != nil {
			return err
		}
		if err := scheduleExpiry(ctx, tx, out); err != nil {
			return err
		}
		if err := renewFleet(ctx, tx, out); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.subscription_extended").Target("subscription", id.String()).
			With("user_id", sub.UserID.String()).With("days", days).With("ends_at", out.EndsAt.UTC().Format(time.RFC3339)))
	})
	if err != nil {
		return nil, err
	}
	s.observe("extended")
	return out, nil
}

// Suspend pauses an active subscription and revokes the user's VPN peers.
// The period keeps running while suspended.
func (s *Service) Suspend(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Subscription, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	var out *Subscription
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, err = s.SuspendTx(ctx, tx, actor, id, reason)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.observe("suspended")
	return out, nil
}

// SuspendTx is Suspend inside the caller's transaction (a card suspension,
// ADR-0041). The caller counts the event with Observe("suspended") once
// the transaction committed.
func (s *Service) SuspendTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, id uuid.UUID, reason string) (*Subscription, error) {
	reason, err := validReason(reason, true)
	if err != nil {
		return nil, err
	}
	var out *Subscription
	err = s.manageTx(ctx, tx, actor, id, func(tx pgx.Tx, sub *Subscription, _ bool) error {
		if sub.Status != StatusActive {
			return ErrInvalidState
		}
		var err error
		out, err = scanSub(tx.QueryRow(ctx, `
			UPDATE subscriptions s SET status = 'suspended', suspended_at = now(), suspend_reason = $2
			WHERE id = $1 RETURNING `+subColumns, id, reason))
		if err != nil {
			return err
		}
		from := sub.Status
		if err := addHistory(ctx, tx, out, "suspended", &from, nil, actor, reason); err != nil {
			return err
		}
		uid := sub.UserID
		if err := provisioning.EnqueueRevokePeers(ctx, tx, provisioning.RevokePeers{UserID: &uid, Reason: provisioning.ReasonSubscriptionSuspended}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.subscription_suspended").Target("subscription", id.String()).
			With("user_id", sub.UserID.String()).With("reason", reason))
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// renewFleet queues the fleet reconciliation of the user's devices in tx
// (outbox), after the subscription's ends_at moved: their fleet
// installations get not_after = the new ends_at (ADR-0048 decision 37).
// A 15-minute sweep in the worker catches anything this misses.
func renewFleet(ctx context.Context, tx pgx.Tx, sub *Subscription) error {
	uid := sub.UserID
	return provisioning.EnqueueFleetReconcile(ctx, tx, provisioning.FleetReconcile{UserID: &uid, Reason: provisioning.FleetJobRenewed})
}

// end moves a current subscription to a terminal status inside tx and
// revokes the user's peers.
func end(ctx context.Context, tx pgx.Tx, sub *Subscription, endReason string, actor *authctx.Principal, reason string) (*Subscription, string, error) {
	status, event := StatusExpired, "expired"
	if endReason != "expired" {
		status, event = StatusCancelled, "cancelled"
	}
	out, err := scanSub(tx.QueryRow(ctx, `
		UPDATE subscriptions s SET status = $2, ended_at = now(), end_reason = $3, suspended_at = NULL, suspend_reason = NULL
		WHERE id = $1 RETURNING `+subColumns, sub.ID, string(status), endReason))
	if err != nil {
		return nil, "", err
	}
	from := sub.Status
	if err := addHistory(ctx, tx, out, event, &from, nil, actor, reason); err != nil {
		return nil, "", err
	}
	uid := sub.UserID
	if err := provisioning.EnqueueRevokePeers(ctx, tx, provisioning.RevokePeers{UserID: &uid, Reason: provisioning.ReasonSubscriptionEnded}); err != nil {
		return nil, "", err
	}
	return out, event, nil
}

// Reactivate lifts a suspension. If the period ended while suspended, the
// subscription expires instead (or is cancelled, if cancellation at period
// end was scheduled).
func (s *Service) Reactivate(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Subscription, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	var out *Subscription
	var event string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, event, err = s.ReactivateTx(ctx, tx, actor, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.observe(event)
	return out, nil
}

// ReactivateTx is Reactivate inside the caller's transaction. It returns
// the event to count with Observe once the transaction committed
// (reactivated, expired or cancelled).
func (s *Service) ReactivateTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, id uuid.UUID) (*Subscription, string, error) {
	var out *Subscription
	var event string
	err := s.manageTx(ctx, tx, actor, id, func(tx pgx.Tx, sub *Subscription, due bool) error {
		if sub.Status != StatusSuspended {
			return ErrInvalidState
		}
		var err error
		if due {
			endReason := "expired"
			if sub.CancelAtPeriodEnd {
				endReason = "cancelled_at_period_end"
			}
			if out, event, err = end(ctx, tx, sub, endReason, actor, "period ended while suspended"); err != nil {
				return err
			}
		} else {
			out, err = scanSub(tx.QueryRow(ctx, `
				UPDATE subscriptions s SET status = 'active', suspended_at = NULL, suspend_reason = NULL
				WHERE id = $1 RETURNING `+subColumns, id))
			if err != nil {
				return err
			}
			event = "reactivated"
			from := sub.Status
			if err := addHistory(ctx, tx, out, event, &from, nil, actor, ""); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.subscription_reactivated").Target("subscription", id.String()).
			With("user_id", sub.UserID.String()).With("result", string(out.Status)))
	})
	if err != nil {
		return nil, "", err
	}
	return out, event, nil
}

// Cancel ends a current subscription now, or schedules the end for the end
// of the period (the subscription stays usable until then).
func (s *Service) Cancel(ctx context.Context, actor *authctx.Principal, id uuid.UUID, atPeriodEnd bool, reason string) (*Subscription, error) {
	reason, err := validReason(reason, false)
	if err != nil {
		return nil, err
	}
	var out *Subscription
	var event string
	err = s.manage(ctx, actor, id, func(tx pgx.Tx, sub *Subscription, _ bool) error {
		if !sub.Status.Current() {
			return ErrInvalidState
		}
		var err error
		if atPeriodEnd {
			if sub.CancelAtPeriodEnd {
				return ErrInvalidState
			}
			out, err = scanSub(tx.QueryRow(ctx, `UPDATE subscriptions s SET cancel_at_period_end = true WHERE id = $1 RETURNING `+subColumns, id))
			if err != nil {
				return err
			}
			event = "cancellation_scheduled"
			from := sub.Status
			if err := addHistory(ctx, tx, out, event, &from, nil, actor, reason); err != nil {
				return err
			}
		} else if out, event, err = end(ctx, tx, sub, "cancelled", actor, reason); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.subscription_cancelled").Target("subscription", id.String()).
			With("user_id", sub.UserID.String()).With("at_period_end", atPeriodEnd))
	})
	if err != nil {
		return nil, err
	}
	s.observe(event)
	return out, nil
}

// WithdrawCancellation undoes a scheduled cancellation at period end.
func (s *Service) WithdrawCancellation(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Subscription, error) {
	var out *Subscription
	err := s.manage(ctx, actor, id, func(tx pgx.Tx, sub *Subscription, _ bool) error {
		if !sub.Status.Current() || !sub.CancelAtPeriodEnd {
			return ErrInvalidState
		}
		var err error
		out, err = scanSub(tx.QueryRow(ctx, `UPDATE subscriptions s SET cancel_at_period_end = false WHERE id = $1 RETURNING `+subColumns, id))
		if err != nil {
			return err
		}
		from := sub.Status
		if err := addHistory(ctx, tx, out, "cancellation_withdrawn", &from, nil, actor, ""); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.subscription_cancellation_withdrawn").Target("subscription", id.String()).
			With("user_id", sub.UserID.String()))
	})
	if err != nil {
		return nil, err
	}
	s.observe("cancellation_withdrawn")
	return out, nil
}

// Expire ends the subscription if its period is over (by the database
// clock); otherwise it does nothing. It is safe to call any number of times.
func (s *Service) Expire(ctx context.Context, id uuid.UUID) (bool, error) {
	changed := false
	var event string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		sub, due, err := lock(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !sub.Status.Current() || !due {
			return nil
		}
		endReason := "expired"
		if sub.CancelAtPeriodEnd {
			endReason = "cancelled_at_period_end"
		}
		var out *Subscription
		if out, event, err = end(ctx, tx, sub, endReason, nil, ""); err != nil {
			return err
		}
		changed = true
		return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "subscriptions.ended"}.
			Target("subscription", id.String()).With("user_id", sub.UserID.String()).With("end_reason", endReason).
			With("status", string(out.Status)))
	})
	if err != nil {
		return false, err
	}
	if changed {
		s.observe(event)
	}
	return changed, nil
}

// SweepDue expires every current subscription whose period is over. It backs
// up the scheduled expiry jobs (for example if one was dead-lettered).
func (s *Service) SweepDue(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM subscriptions WHERE status IN ('active', 'suspended') AND ends_at <= now()
		ORDER BY ends_at LIMIT 500`)
	if err != nil {
		return 0, fmt.Errorf("subscriptions: sweep: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		changed, err := s.Expire(ctx, id)
		if err != nil {
			return n, err
		}
		if changed {
			n++
		}
	}
	return n, nil
}

// Current returns the user's active or suspended subscription, or nil.
func (s *Service) Current(ctx context.Context, userID uuid.UUID) (*Subscription, error) {
	return GetCurrent(ctx, s.pool, userID)
}

// GetCurrent is Current on any connection or transaction.
func GetCurrent(ctx context.Context, db database.DBTX, userID uuid.UUID) (*Subscription, error) {
	return current(ctx, db, userID, "")
}

// CurrentForUpdate is GetCurrent with the subscription locked until tx ends,
// so that it cannot expire meanwhile. The caller holds the user row (Expire
// locks only the subscription, so this order cannot deadlock with it).
func CurrentForUpdate(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (*Subscription, error) {
	return current(ctx, tx, userID, " FOR UPDATE")
}

func current(ctx context.Context, db database.DBTX, userID uuid.UUID, lock string) (*Subscription, error) {
	sub, err := scanSub(db.QueryRow(ctx, `SELECT `+subColumns+` FROM subscriptions s
		WHERE s.user_id = $1 AND s.status IN ('active', 'suspended')`+lock, userID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return sub, err
}

// ActiveForUpdate returns the user's active subscription whose period has
// not ended, locked until tx ends, or nil. Device registration uses it so
// that concurrent registrations cannot exceed the device limit.
func ActiveForUpdate(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (*Subscription, error) {
	sub, err := scanSub(tx.QueryRow(ctx, `
		SELECT `+subColumns+` FROM subscriptions s
		WHERE s.user_id = $1 AND s.status = 'active' AND s.ends_at > now() FOR UPDATE`, userID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return sub, err
}

// Cursor is a keyset position for listings (newest first).
type Cursor struct {
	CreatedAt time.Time `json:"t"`
	ID        uuid.UUID `json:"id"`
}

// Filter selects subscriptions.
type Filter struct {
	UserID *uuid.UUID
	Status Status
	After  *Cursor
	Limit  int
}

func list(ctx context.Context, db database.DBTX, f Filter) ([]*Subscription, *Cursor, error) {
	if f.Limit < 1 || f.Limit > 100 {
		return nil, nil, errors.New("subscriptions: limit must be 1-100")
	}
	q := `SELECT ` + subColumns + ` FROM subscriptions s WHERE true`
	var args []any
	if f.UserID != nil {
		args = append(args, *f.UserID)
		q += fmt.Sprintf(" AND s.user_id = $%d", len(args))
	}
	if f.Status != "" {
		args = append(args, string(f.Status))
		q += fmt.Sprintf(" AND s.status = $%d", len(args))
	}
	if f.After != nil {
		args = append(args, f.After.CreatedAt, f.After.ID)
		q += fmt.Sprintf(" AND (s.created_at, s.id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, f.Limit+1)
	q += fmt.Sprintf(" ORDER BY s.created_at DESC, s.id DESC LIMIT $%d", len(args))
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("subscriptions: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Subscription, error) { return scanSub(r) })
	if err != nil {
		return nil, nil, err
	}
	var next *Cursor
	if len(out) > f.Limit {
		out = out[:f.Limit]
		last := out[len(out)-1]
		next = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return out, next, nil
}

// ListOwn lists the caller's subscriptions, newest first.
func (s *Service) ListOwn(ctx context.Context, p *authctx.Principal, after *Cursor, limit int) ([]*Subscription, *Cursor, error) {
	uid := p.UserID
	return list(ctx, s.pool, Filter{UserID: &uid, After: after, Limit: limit})
}

// AdminList lists subscriptions.
func (s *Service) AdminList(ctx context.Context, actor *authctx.Principal, f Filter) ([]*Subscription, *Cursor, error) {
	if !actor.Has(PermRead) {
		return nil, nil, ErrForbidden
	}
	return list(ctx, s.pool, f)
}

// AdminGet returns one subscription.
func (s *Service) AdminGet(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Subscription, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return reload(ctx, s.pool, id)
}

// History returns a subscription's state changes, oldest first.
func (s *Service) History(ctx context.Context, actor *authctx.Principal, id uuid.UUID) ([]HistoryEntry, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	if _, err := reload(ctx, s.pool, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, event, from_status, to_status, ends_at_before, ends_at_after, actor_type, actor_id, reason, occurred_at
		FROM subscription_history WHERE subscription_id = $1 ORDER BY id LIMIT 1000`, id)
	if err != nil {
		return nil, fmt.Errorf("subscriptions: history: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (HistoryEntry, error) {
		var h HistoryEntry
		var from *string
		var to string
		err := r.Scan(&h.ID, &h.Event, &from, &to, &h.EndsAtBefore, &h.EndsAtAfter, &h.ActorType, &h.ActorID, &h.Reason, &h.OccurredAt)
		if from != nil {
			st := Status(*from)
			h.FromStatus = &st
		}
		h.ToStatus = Status(to)
		return h, err
	})
}

// AccountSuspended implements users.LifecycleHook. The subscription is not
// changed (its period keeps running); access is revoked by the devices
// module's hook.
func (s *Service) AccountSuspended(context.Context, pgx.Tx, uuid.UUID) error { return nil }

// AccountDeleted implements users.LifecycleHook: the current subscription is
// cancelled (recorded in its history; the account deletion's own audit entry
// covers the event). Hooks must not write audit records: audit.Record takes a
// global lock and must be the last statement of a transaction, otherwise a
// concurrent transaction waiting for a row this one locks later can deadlock.
func (s *Service) AccountDeleted(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM subscriptions WHERE user_id = $1 AND status IN ('active', 'suspended')`, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	sub, _, err := lock(ctx, tx, id)
	if err != nil {
		return err
	}
	_, _, err = end(ctx, tx, sub, "account_deleted", nil, "account deleted")
	return err
}
