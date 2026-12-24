package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Automatic renewal from the wallet (ADR-0055). decide is the only place
// that says whether a plan renews; the customer's page, staff, the
// reminders and the worker all ask it.

// Statuses of an automatic renewal.
const (
	AutoRenewOff            = "off"
	AutoRenewScheduled      = "scheduled"
	AutoRenewNeedsMoney     = "needs_money"
	AutoRenewNeedsAgreement = "needs_agreement"
	AutoRenewUnavailable    = "unavailable"
)

// Outcomes of routevpn_wallet_auto_renewals_total.
const (
	renewalRenewed = "renewed"
	renewalError   = "error"
)

// maxRenewalLeadHours is how long before the end a term renews; a term
// shorter than four days renews in its last quarter.
const maxRenewalLeadHours = 24

// renewalOverdue is how long a renewal that is due and lacks nothing may
// still be on its way (RenewDue runs every few minutes). Later the customer
// gets the ordinary reminder.
const renewalOverdue = time.Hour

var ruleAutoRenew = ratelimit.Rule{Name: "wallet.auto_renew.user", Limit: 30, Window: time.Hour}

// errTermEnded: the term ended while it was being renewed. Everything rolls
// back: nothing is bought after the end.
var errTermEnded = errors.New("payments: the term ended before it was renewed")

// AutoRenew is the automatic renewal of a customer's plan and what the next
// one needs. The pointers are nil when there is nothing to renew.
type AutoRenew struct {
	Enabled bool
	Status  string
	PlanID  *uuid.UUID
	// PlanName is also set when the plan has no price.
	PlanName     *string
	DurationDays *int
	// AmountMinor is the price of the next term for this customer.
	AmountMinor *int64
	// AgreedMinor is the highest price they agreed to for this plan, and
	// AgreedDays the shortest term; both nil when they never did.
	AgreedMinor *int64
	AgreedDays  *int
	// MissingMinor is what the balance lacks for the next term, on or off.
	MissingMinor int64
	// PendingMinor is the sum of the customer's top-ups that wait for
	// approval. MissingMinor does not count on them.
	PendingMinor int64
	// RenewsAt is when the next term is bought; nil when unavailable.
	RenewsAt *time.Time
	// EndsAt is the end of the current subscription, also when unavailable.
	EndsAt *time.Time
}

// agreement is a row of wallet_auto_renewals: what a customer agreed to,
// for one subscription. When that one ended, the next starts without.
type agreement struct {
	enabled  bool
	subID    uuid.UUID
	planID   uuid.UUID
	minor    int64
	currency string
	days     int
}

func readAgreement(ctx context.Context, db database.DBTX, userID uuid.UUID) (*agreement, error) {
	var a agreement
	err := db.QueryRow(ctx, `SELECT enabled, subscription_id, plan_id, agreed_minor, currency, agreed_days FROM wallet_auto_renewals WHERE user_id = $1`, userID).
		Scan(&a.enabled, &a.subID, &a.planID, &a.minor, &a.currency, &a.days)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("payments: read automatic renewal: %w", err)
	}
	return &a, nil
}

func agreementTo(subID uuid.UUID, plan *plans.Plan, price int64) agreement {
	return agreement{enabled: true, subID: subID, planID: plan.ID, minor: price, currency: WalletCurrency, days: plan.DurationDays}
}

// save writes the agreement. The caller holds the customer's user row.
func (a agreement) save(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `INSERT INTO wallet_auto_renewals (user_id, enabled, subscription_id, plan_id, agreed_minor, currency, agreed_days)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id) DO UPDATE SET enabled = EXCLUDED.enabled, subscription_id = EXCLUDED.subscription_id, plan_id = EXCLUDED.plan_id,
			agreed_minor = EXCLUDED.agreed_minor, currency = EXCLUDED.currency, agreed_days = EXCLUDED.agreed_days`,
		userID, a.enabled, a.subID, a.planID, a.minor, a.currency, a.days); err != nil {
		return fmt.Errorf("payments: save automatic renewal: %w", err)
	}
	return nil
}

// agreeByPurchase updates the agreement of a customer who bought a term by
// hand while automatic renewal is on (ADR-0055), and reports a change. subID
// is the subscription that now runs: a new one starts with it off.
func agreeByPurchase(ctx context.Context, tx pgx.Tx, userID, subID uuid.UUID, plan *plans.Plan, price int64) (bool, error) {
	old, err := readAgreement(ctx, tx, userID)
	if err != nil || old == nil || !old.enabled || old.subID != subID {
		return false, err
	}
	agreed := agreementTo(subID, plan, price)
	if *old == agreed {
		return false, nil
	}
	return true, agreed.save(ctx, tx, userID)
}

// renewalFacts is all a decision depends on.
type renewalFacts struct {
	// active: the account is.
	active  bool
	agreed  *agreement                  // nil: never turned on
	sub     *subscriptions.Subscription // the current one, or nil
	plan    *plans.Plan                 // of sub
	price   int64                       // of one term for this customer; 0 when not for sale
	balance int64
	pending int64     // top-ups that wait for approval
	now     time.Time // the database's clock
}

// readFacts reads the facts about a customer. Inside a transaction that
// holds the user row and lockTerm they stay true until it ends, except the
// customer's own price (CreatePlanInvoice reads it again) and the time.
func (s *Service) readFacts(ctx context.Context, db database.DBTX, u *users.User) (*renewalFacts, error) {
	f := &renewalFacts{active: u.Status == users.StatusActive}
	var err error
	if f.agreed, err = readAgreement(ctx, db, u.ID); err != nil {
		return nil, err
	}
	if f.balance, err = s.wallet.Balance(ctx, db, u.ID); err != nil {
		return nil, err
	}
	if f.pending, err = s.wallet.Pending(ctx, db, u.ID); err != nil {
		return nil, err
	}
	if f.sub, err = subscriptions.GetCurrent(ctx, db, u.ID); err != nil {
		return nil, err
	}
	if f.sub != nil {
		if f.plan, err = plans.Get(ctx, db, f.sub.PlanID); err != nil {
			return nil, err
		}
		f.price, _, err = billing.PriceFor(ctx, db, u.ID, f.plan, WalletCurrency)
		if err != nil && !errors.Is(err, billing.ErrNoPrice) {
			return nil, err
		}
	}
	// Not now(), the start of the transaction: it can have waited for a lock
	// until after the end of the term.
	if err := db.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&f.now); err != nil {
		return nil, fmt.Errorf("payments: read the time: %w", err)
	}
	return f, nil
}

// renewalLead is how long before its end a subscription renews. RenewDue
// has the same rule in SQL.
func renewalLead(sub *subscriptions.Subscription) time.Duration {
	return time.Duration(min(maxRenewalLeadHours, 6*sub.DurationDays)) * time.Hour
}

// decide says whether and how the plan renews. It reads nothing.
func (f *renewalFacts) decide() *AutoRenew {
	a := &AutoRenew{Status: AutoRenewUnavailable, PendingMinor: f.pending}
	if f.sub == nil {
		return a
	}
	agreed := f.agreed != nil && f.agreed.subID == f.sub.ID
	a.Enabled = agreed && f.agreed.enabled
	a.PlanName, a.EndsAt = &f.sub.PlanName, &f.sub.EndsAt
	if f.price <= 0 { // free plans are granted, not sold
		return a
	}
	a.PlanID, a.DurationDays, a.AmountMinor = &f.plan.ID, &f.plan.DurationDays, &f.price
	a.MissingMinor = max(0, f.price-f.balance)
	samePlan := agreed && f.agreed.planID == f.plan.ID && f.agreed.currency == WalletCurrency
	if samePlan {
		a.AgreedMinor, a.AgreedDays = &f.agreed.minor, &f.agreed.days
	}
	if !f.active || f.sub.Status != subscriptions.StatusActive || f.sub.CancelAtPeriodEnd || !f.now.Before(f.sub.EndsAt) ||
		f.plan.Status != plans.StatusActive || !f.plan.Public {
		return a
	}
	at := f.sub.EndsAt.Add(-renewalLead(f.sub))
	a.RenewsAt = &at
	switch {
	case !a.Enabled:
		a.Status = AutoRenewOff
	case !samePlan, f.price > f.agreed.minor, f.plan.DurationDays < f.agreed.days:
		a.Status = AutoRenewNeedsAgreement
	case a.MissingMinor > 0:
		a.Status = AutoRenewNeedsMoney
	default:
		a.Status = AutoRenewScheduled
	}
	return a
}

// autoRenew reads the state of an account in one snapshot.
func (s *Service) autoRenew(ctx context.Context, userID uuid.UUID) (*AutoRenew, error) {
	if s.wallet == nil {
		return nil, errNoWallet
	}
	var out *AutoRenew
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		u, err := users.GetByID(ctx, tx, userID)
		if err != nil {
			return err
		}
		f, err := s.readFacts(ctx, tx, u)
		if err != nil {
			return err
		}
		out = f.decide()
		return nil
	})
	return out, err
}

// AutoRenew returns the caller's automatic renewal.
func (s *Service) AutoRenew(ctx context.Context, p *authctx.Principal) (*AutoRenew, error) {
	return s.autoRenew(ctx, p.UserID)
}

// UserAutoRenew returns an account's automatic renewal (payments:read). Only
// the customer can change it.
func (s *Service) UserAutoRenew(ctx context.Context, actor *authctx.Principal, userID uuid.UUID) (*AutoRenew, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return s.autoRenew(ctx, userID)
}

// SetAutoRenew turns the caller's automatic renewal on or off. Turning it
// on agrees to amountMinor and days, the price and the term of planID the
// customer saw (ErrPriceChanged when one of them is another now); planID
// must be the plan of their subscription.
// Turning it off is always possible, also when the rate limiter is down.
func (s *Service) SetAutoRenew(ctx context.Context, p *authctx.Principal, enabled bool, planID uuid.UUID, amountMinor int64, days int) (*AutoRenew, error) {
	if s.wallet == nil || s.limiter == nil {
		return nil, errNoWallet
	}
	if enabled {
		if err := ratelimit.Enforce(ctx, s.limiter, ruleAutoRenew, p.UserID.String()); err != nil {
			return nil, err
		}
	}
	var out *AutoRenew
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if enabled {
			out, err = s.enableAutoRenew(ctx, tx, u, planID, amountMinor, days)
		} else {
			out, err = s.disableAutoRenew(ctx, tx, u)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// lockTerm locks the current subscription of a customer whose user row the
// caller holds, and its plan, until tx ends. Nil: there is none.
func lockTerm(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (*subscriptions.Subscription, error) {
	sub, err := subscriptions.CurrentForUpdate(ctx, tx, userID)
	if err != nil || sub == nil {
		return nil, err
	}
	_, err = plans.GetForShare(ctx, tx, sub.PlanID)
	return sub, err
}

func (s *Service) enableAutoRenew(ctx context.Context, tx pgx.Tx, u *users.User, planID uuid.UUID, amountMinor int64, days int) (*AutoRenew, error) {
	if u.Status != users.StatusActive {
		return nil, ErrAccountInactive
	}
	sub, err := lockTerm(ctx, tx, u.ID)
	if err != nil {
		return nil, err
	}
	if sub == nil || sub.PlanID != planID {
		return nil, ErrNotRenewable
	}
	f, err := s.readFacts(ctx, tx, u)
	if err != nil {
		return nil, err
	}
	if f.decide().Status == AutoRenewUnavailable {
		return nil, ErrNotRenewable
	}
	if f.price != amountMinor || f.plan.DurationDays != days {
		return nil, ErrPriceChanged
	}
	old, agreed := f.agreed, agreementTo(sub.ID, f.plan, f.price)
	f.agreed = &agreed
	out := f.decide()
	if old != nil && *old == agreed {
		return out, nil
	}
	if err := agreed.save(ctx, tx, u.ID); err != nil {
		return nil, err
	}
	return out, audit.Record(ctx, tx, audit.User(u.ID, "payments.auto_renew_enabled").Target("user", u.ID.String()).
		With("plan_id", planID.String()).With("amount_minor", agreed.minor).With("currency", agreed.currency).With("duration_days", agreed.days))
}

func (s *Service) disableAutoRenew(ctx context.Context, tx pgx.Tx, u *users.User) (*AutoRenew, error) {
	tag, err := tx.Exec(ctx, `UPDATE wallet_auto_renewals SET enabled = false WHERE user_id = $1 AND enabled`, u.ID)
	if err != nil {
		return nil, fmt.Errorf("payments: turn off automatic renewal: %w", err)
	}
	f, err := s.readFacts(ctx, tx, u)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return f.decide(), nil
	}
	return f.decide(), audit.Record(ctx, tx, audit.User(u.ID, "payments.auto_renew_disabled").Target("user", u.ID.String()).
		With("plan_id", f.agreed.planID.String()))
}

// Renewals returns the renewals of those of the users who turned automatic
// renewal on and whose plan can renew (notifications.Renewals). One that
// is due and lacks nothing for more than an hour is left out: it keeps
// failing, and the customer must hear that the plan ends.
func (s *Service) Renewals(ctx context.Context, db database.DBTX, userIDs []uuid.UUID) (map[uuid.UUID]notifications.Renewal, error) {
	if s.wallet == nil {
		return nil, errNoWallet
	}
	rows, err := db.Query(ctx, `SELECT user_id FROM wallet_auto_renewals WHERE enabled AND user_id = ANY($1)`, userIDs)
	if err != nil {
		return nil, fmt.Errorf("payments: list automatic renewals: %w", err)
	}
	on, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("payments: list automatic renewals: %w", err)
	}
	out := make(map[uuid.UUID]notifications.Renewal, len(on))
	for _, id := range on {
		u, err := users.GetByID(ctx, db, id)
		if err != nil {
			return nil, err
		}
		f, err := s.readFacts(ctx, db, u)
		if err != nil {
			return nil, err
		}
		a := f.decide()
		r := notifications.Renewal{AmountMinor: f.price, MissingMinor: a.MissingMinor, PendingMinor: a.PendingMinor, Currency: WalletCurrency}
		switch a.Status {
		case AutoRenewScheduled:
			if f.now.Sub(*a.RenewsAt) > renewalOverdue {
				failing, err := readyFor(ctx, db, id, renewalOverdue)
				if err != nil {
					return nil, err
				}
				if failing {
					continue
				}
			}
			r.State = notifications.RenewalScheduled
		case AutoRenewNeedsMoney:
			r.State = notifications.RenewalWaitsForMoney
		case AutoRenewNeedsAgreement:
			r.State = notifications.RenewalWaitsForApproval
		default:
			continue
		}
		out[id] = r
	}
	return out, nil
}

// readyFor reports whether neither the balance nor the agreement of a
// customer changed for d: money approved or a price agreed to on the last
// day is not a renewal that fails.
func readyFor(ctx context.Context, db database.DBTX, userID uuid.UUID, d time.Duration) (bool, error) {
	var ready bool
	if err := db.QueryRow(ctx, `SELECT GREATEST(w.updated_at, r.updated_at) < clock_timestamp() - make_interval(secs => $2)
		FROM wallet_auto_renewals r JOIN customer_wallets w USING (user_id) WHERE r.user_id = $1`, userID, d.Seconds()).Scan(&ready); err != nil {
		return false, fmt.Errorf("payments: read since when a renewal is ready: %w", err)
	}
	return ready, nil
}

// dueRenewal is a term that is due to renew, as it was listed.
type dueRenewal struct {
	userID, subID uuid.UUID
	endsAt        time.Time
}

// RenewDue buys the next term for every customer whose automatic renewal is
// due and who has the money, each in a transaction of its own, and returns
// how many it bought. A customer who lacks money or agreement is looked at
// again at every run until the term ends. A failure for one customer is
// logged and does not stop the others; the error says how many failed.
func (s *Service) RenewDue(ctx context.Context) (int, error) {
	if s.wallet == nil {
		return 0, errNoWallet
	}
	renewed, failed := 0, 0
	var firstErr error
	// Keyset pages, the terms that end first in front: a customer who cannot
	// be renewed never hides another.
	var after dueRenewal
	for {
		page, err := s.listDue(ctx, after)
		if err != nil {
			return renewed, err
		}
		for _, d := range page {
			bought, err := s.renew(ctx, d)
			if ctx.Err() != nil {
				return renewed, ctx.Err() // stopping, or out of time: the next run goes on
			}
			if err != nil {
				failed++
				if firstErr == nil {
					firstErr = err
				}
				s.renewals.WithLabelValues(renewalError).Inc()
				s.log.ErrorContext(ctx, "automatic renewal failed", slog.String("user_id", d.userID.String()),
					slog.String("subscription_id", d.subID.String()), slog.String("error", err.Error()))
				continue
			}
			if bought {
				renewed++
				s.renewals.WithLabelValues(renewalRenewed).Inc()
			}
		}
		if len(page) < s.renewalPage {
			break
		}
		after = page[len(page)-1]
	}
	if failed > 0 {
		return renewed, fmt.Errorf("payments: %d automatic renewals failed, the first: %w", failed, firstErr)
	}
	return renewed, nil
}

// listDue lists terms that may be due. The lead is that of renewalLead; its
// longest value again as a bound for subscriptions_due_idx.
func (s *Service) listDue(ctx context.Context, after dueRenewal) ([]dueRenewal, error) {
	rows, err := s.pool.Query(ctx, `SELECT s.user_id, s.id, s.ends_at
		FROM subscriptions s
		JOIN wallet_auto_renewals r ON r.subscription_id = s.id AND r.user_id = s.user_id AND r.enabled
		JOIN users u ON u.id = s.user_id AND u.status = 'active'
		JOIN customer_wallets w ON w.user_id = s.user_id AND w.balance_minor > 0
		WHERE s.status = 'active' AND NOT s.cancel_at_period_end
		  AND s.ends_at > now() AND s.ends_at <= now() + make_interval(hours => $1)
		  AND s.ends_at <= now() + make_interval(hours => LEAST($1, 6 * s.duration_days))
		  AND (s.ends_at, s.id) > ($2, $3)
		ORDER BY s.ends_at, s.id LIMIT $4`, maxRenewalLeadHours, after.endsAt, after.subID, s.renewalPage)
	if err != nil {
		return nil, fmt.Errorf("payments: list due renewals: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (dueRenewal, error) {
		var d dueRenewal
		err := r.Scan(&d.userID, &d.subID, &d.endsAt)
		return d, err
	})
	if err != nil {
		return nil, fmt.Errorf("payments: list due renewals: %w", err)
	}
	return out, nil
}

// renew buys the next term if, under the locks, the term still ends when it
// was listed to and everything is as the customer agreed. It reports
// whether it bought one.
func (s *Service) renew(ctx context.Context, d dueRenewal) (bool, error) {
	bought := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, d.userID)
		if err != nil {
			return err
		}
		sub, err := lockTerm(ctx, tx, d.userID)
		if err != nil {
			return err
		}
		if sub == nil || sub.ID != d.subID || !sub.EndsAt.Equal(d.endsAt) {
			return nil // renewed, extended or ended meanwhile
		}
		f, err := s.readFacts(ctx, tx, u)
		if err != nil {
			return err
		}
		if a := f.decide(); a.Status != AutoRenewScheduled || a.RenewsAt.After(f.now) {
			return nil
		}
		out, created, err := s.buyTerm(ctx, tx, d.userID, f.plan, f.price, nil)
		if err != nil {
			return err
		}
		if created {
			return errTermEnded
		}
		bought = true
		return audit.Record(ctx, tx, out.describe(audit.Event{ActorType: audit.ActorSystem, Action: "payments.auto_renewed"}).
			With("user_id", d.userID.String()).With("ends_at", out.Subscription.EndsAt.UTC().Format(time.RFC3339)))
	})
	if errors.Is(err, errTermEnded) || errors.Is(err, ErrPriceChanged) {
		return false, nil // nothing was bought; the next run decides again
	}
	return bought && err == nil, err
}

// AutoRenewTask runs RenewDue every 5 minutes in the worker, so that money
// that arrives on the last day is used soon.
func (s *Service) AutoRenewTask() periodic.Task {
	return periodic.Task{Name: "wallet_auto_renew", Interval: 5 * time.Minute, Run: func(ctx context.Context) error {
		_, err := s.RenewDue(ctx)
		return err
	}}
}
