package payments

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Changing the plan of a current subscription (ADR-0056). A plan that costs
// more per day starts at once: the customer pays the difference for the days
// left, and the end stays. Any other starts when the term ends, through the
// automatic renewal (autorenew.go).

// When a plan change starts.
const (
	ChangeStartsNow      = "now"
	ChangeStartsNextTerm = "next_term"
)

var (
	// ErrChangeUnavailable: there is no active subscription that goes on, or
	// the plan is not one it can change to.
	ErrChangeUnavailable = errors.New("payments: the subscription cannot change to this plan")
	// ErrTooManyDevices: the customer has more devices than the plan allows.
	ErrTooManyDevices = errors.New("payments: more devices are active than the plan allows")
)

var rulePlanChange = ratelimit.Rule{Name: "wallet.plan_change.user", Limit: 20, Window: time.Hour}

// PlanChange is what changing to one plan costs and does, now.
type PlanChange struct {
	PlanID uuid.UUID
	Starts string
	// AmountMinor is paid now; 0 for a change at the next term.
	AmountMinor int64
	// PriceMinor and DurationDays are one full term of the plan, for this
	// customer.
	PriceMinor   int64
	DurationDays int
	// DaysLeft are the days AmountMinor is for, the current one included.
	DaysLeft int
	// EndsAt is the end of the current term: it stays when the change
	// starts now, and is when the plan starts otherwise.
	EndsAt time.Time
	// ExtraBytes is the data AmountMinor adds for DaysLeft, on top of what
	// is left; nil for a change at the next term, and when one of the two
	// plans is unlimited.
	ExtraBytes *int64
	// RenewsAt is when one term of the plan is bought by itself after this
	// change; nil when it is not.
	RenewsAt *time.Time
	// ExcessDevices must be removed before the change.
	ExcessDevices int
	// Scheduled: the next term already changes to this plan.
	Scheduled bool
}

// maxChangeMinor is the largest amount an invoice line can hold.
const maxChangeMinor = 1_000_000_000_000

// changeAmount is what days days of the plan (price, term) cost more than
// those of the current plan, rounded up to a whole unit of 100 minor. It is
// 0 when the plan is not dearer per day. ok is false when the amount is too
// large to sell.
func changeAmount(price int64, term int, curPrice int64, curTerm, days int) (amount int64, ok bool) {
	mul := func(a, b int64) *big.Int { return new(big.Int).Mul(big.NewInt(a), big.NewInt(b)) }
	n := new(big.Int).Sub(mul(price, int64(curTerm)), mul(curPrice, int64(term)))
	if n.Sign() <= 0 {
		return 0, true
	}
	n.Mul(n, big.NewInt(int64(days)))
	d := mul(int64(term), int64(curTerm))
	d.Mul(d, big.NewInt(100))
	// Up: (n + d - 1) / d
	n.Add(n, d).Sub(n, big.NewInt(1)).Quo(n, d).Mul(n, big.NewInt(100))
	if !n.IsInt64() || n.Int64() > maxChangeMinor {
		return 0, false
	}
	return n.Int64(), true
}

// changeFacts is what a change depends on beside the target plan.
type changeFacts struct {
	*renewalFacts
	curPlan  *plans.Plan
	curPrice int64
	devices  int
}

// readChangeFacts reads the facts, or returns nil when the customer has no
// subscription whose plan can change. Under the locks of lockTerm they stay
// true, like readFacts.
func (s *Service) readChangeFacts(ctx context.Context, db database.DBTX, u *users.User) (*changeFacts, error) {
	r, err := s.readFacts(ctx, db, u)
	if err != nil {
		return nil, err
	}
	f := &changeFacts{renewalFacts: r}
	if !r.active || r.sub == nil || r.sub.Status != subscriptions.StatusActive || r.sub.CancelAtPeriodEnd || !r.now.Before(r.sub.EndsAt) {
		return nil, nil
	}
	if f.curPlan, err = plans.Get(ctx, db, r.sub.PlanID); err != nil {
		return nil, err
	}
	f.curPrice, _, err = billing.PriceFor(ctx, db, u.ID, f.curPlan, WalletCurrency)
	if errors.Is(err, billing.ErrNoPrice) {
		return nil, nil // nothing says what its days are worth
	}
	if err != nil {
		return nil, err
	}
	f.devices, err = devices.ActiveCount(ctx, db, u.ID)
	return f, err
}

// quote says what changing to p costs, or nil when that is not possible.
// price is one term of p for the customer. It reads nothing.
func (f *changeFacts) quote(p *plans.Plan, price int64) *PlanChange {
	if p.ID == f.sub.PlanID || p.Status != plans.StatusActive || !p.Public || price <= 0 {
		return nil
	}
	left := subscriptions.DaysUntil(f.now, f.sub.EndsAt)
	amount, ok := changeAmount(price, p.DurationDays, f.curPrice, f.curPlan.DurationDays, left)
	if !ok {
		return nil
	}
	q := &PlanChange{PlanID: p.ID, Starts: ChangeStartsNow, AmountMinor: amount, PriceMinor: price, DurationDays: p.DurationDays,
		DaysLeft: left, EndsAt: f.sub.EndsAt, ExcessDevices: max(0, f.devices-p.DeviceLimit)}
	base := f.agreement()
	lead := renewalLead(p.DurationDays)
	if amount == 0 {
		q.Starts, lead = ChangeStartsNextTerm, changeLead
		q.Scheduled = base != nil && base.next.planID == p.ID
	} else if from := f.sub; p.BandwidthLimitBytes != nil && from.BandwidthLimitBytes != nil {
		extra := max(0, subscriptions.MoreData(*p.BandwidthLimitBytes, p.DurationDays, left, *from.BandwidthLimitBytes, from.DurationDays, left))
		q.ExtraBytes = &extra
	}
	if amount == 0 || (base != nil && base.enabled) {
		at := f.sub.EndsAt.Add(-lead)
		q.RenewsAt = &at
	}
	return q
}

// PlanChanges returns what changing the caller's plan to each plan on sale
// costs now; empty when their plan cannot change.
func (s *Service) PlanChanges(ctx context.Context, p *authctx.Principal) ([]*PlanChange, error) {
	if s.wallet == nil {
		return nil, errNoWallet
	}
	out := []*PlanChange{}
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		u, err := users.GetByID(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		f, err := s.readChangeFacts(ctx, tx, u)
		if err != nil || f == nil {
			return err
		}
		list, err := plans.Catalogue(ctx, tx)
		if err != nil {
			return err
		}
		for _, plan := range list {
			price, _, err := billing.PriceFor(ctx, tx, u.ID, plan, WalletCurrency)
			if errors.Is(err, billing.ErrNoPrice) {
				continue
			}
			if err != nil {
				return err
			}
			if q := f.quote(plan, price); q != nil {
				out = append(out, q)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// PlanChangeRequest is a change as the customer saw it (PlanChange).
type PlanChangeRequest struct {
	PlanID       uuid.UUID
	Starts       string
	AmountMinor  int64
	PriceMinor   int64
	DurationDays int
	EndsAt       time.Time
	// Renews: they saw a RenewsAt.
	Renews bool
	// ExtraBytes is that of the PlanChange.
	ExtraBytes *int64
}

// PlanChanged is the result of ChangePlan.
type PlanChanged struct {
	// Purchase is nil when the change starts with the next term.
	Purchase  *WalletPurchase
	AutoRenew *AutoRenew
}

// ChangePlan changes the plan of the caller's subscription. Nothing happens
// unless the change is still the one they saw: ErrSubscriptionChanged when
// the term ends at another time, ErrPriceChanged when it starts, costs,
// brings or renews something else.
func (s *Service) ChangePlan(ctx context.Context, p *authctx.Principal, r PlanChangeRequest) (*PlanChanged, error) {
	if s.wallet == nil || s.limiter == nil {
		return nil, errNoWallet
	}
	if err := ratelimit.Enforce(ctx, s.limiter, rulePlanChange, p.UserID.String()); err != nil {
		return nil, err
	}
	var out *PlanChanged
	err := idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, err = s.changePlan(ctx, tx, p, r)
		return err
	})
	if r.Starts == ChangeStartsNow {
		s.purchases.WithLabelValues(purchaseOutcome(err)).Inc()
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) changePlan(ctx context.Context, tx pgx.Tx, p *authctx.Principal, r PlanChangeRequest) (*PlanChanged, error) {
	u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
	if err != nil {
		return nil, err
	}
	if u.Status != users.StatusActive {
		return nil, ErrAccountInactive
	}
	sub, err := lockTerm(ctx, tx, u.ID)
	if err != nil {
		return nil, err
	}
	if sub == nil || !sub.EndsAt.Equal(r.EndsAt) {
		return nil, ErrSubscriptionChanged
	}
	plan, err := sellable(ctx, tx, u.ID, r.PlanID, WalletCurrency, true)
	if errors.Is(err, billing.ErrNoPrice) || errors.Is(err, ErrPlanUnavailable) {
		return nil, ErrChangeUnavailable
	}
	if err != nil {
		return nil, err
	}
	price, _, err := billing.PriceFor(ctx, tx, u.ID, plan, WalletCurrency)
	if err != nil {
		return nil, err
	}
	f, err := s.readChangeFacts(ctx, tx, u)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, ErrChangeUnavailable
	}
	q := f.quote(plan, price)
	switch {
	case q == nil:
		return nil, ErrChangeUnavailable
	case q.Starts != r.Starts || q.AmountMinor != r.AmountMinor || q.PriceMinor != r.PriceMinor || q.DurationDays != r.DurationDays ||
		(q.RenewsAt != nil) != r.Renews || (q.ExtraBytes == nil) != (r.ExtraBytes == nil) ||
		(q.ExtraBytes != nil && *q.ExtraBytes != *r.ExtraBytes):
		return nil, ErrPriceChanged
	case q.ExcessDevices > 0:
		return nil, ErrTooManyDevices
	}
	out := &PlanChanged{}
	if q.Starts == ChangeStartsNow {
		out.Purchase, err = s.changeNow(ctx, tx, p, f, plan, q)
	} else {
		err = s.changeNextTerm(ctx, tx, p, f, q)
	}
	if err != nil {
		return nil, err
	}
	after, err := s.readFacts(ctx, tx, u)
	if err != nil {
		return nil, err
	}
	out.AutoRenew = after.decide()
	return out, nil
}

// changeNow buys the difference. An automatic renewal that is on goes on
// with the new plan, at the price the customer saw; a change that waited for
// the next term is dropped.
func (s *Service) changeNow(ctx context.Context, tx pgx.Tx, p *authctx.Principal, f *changeFacts, plan *plans.Plan, q *PlanChange) (*WalletPurchase, error) {
	out, _, err := s.buyTerm(ctx, tx, p.UserID, term{plan: plan, price: q.AmountMinor, change: subscriptions.ChangeKeepingEnd,
		from: f.sub.PlanName, days: q.DaysLeft}, p)
	if err != nil {
		return nil, err
	}
	ev := out.describe(audit.User(p.UserID, "payments.plan_changed")).With("from_plan_id", f.sub.PlanID.String()).With("days_left", q.DaysLeft)
	if old := f.agreement(); old != nil {
		agreed := *old
		agreed.next = nextTerm{}
		if old.enabled {
			agreed = agreementTo(f.sub.ID, plan, q.PriceMinor)
			ev = ev.With("auto_renew_agreed", true)
		}
		if agreed != *old {
			if err := agreed.save(ctx, tx, p.UserID); err != nil {
				return nil, err
			}
		}
	}
	return out, audit.Record(ctx, tx, ev)
}

// changeNextTerm has the automatic renewal buy the plan. The agreement to
// the current plan stays as it is.
func (s *Service) changeNextTerm(ctx context.Context, tx pgx.Tx, p *authctx.Principal, f *changeFacts, q *PlanChange) error {
	next := nextTerm{planID: q.PlanID, minor: q.PriceMinor, days: q.DurationDays}
	// Never on for this subscription: a row that is off, about the plan
	// that was agreed to.
	agreed := agreement{subID: f.sub.ID, planID: q.PlanID, minor: q.PriceMinor, currency: WalletCurrency, days: q.DurationDays}
	if old := f.agreement(); old != nil {
		if old.next == next {
			return nil
		}
		agreed = *old
	}
	agreed.next = next
	if err := agreed.save(ctx, tx, p.UserID); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.User(p.UserID, "payments.plan_change_scheduled").Target("user", p.UserID.String()).
		With("from_plan_id", f.sub.PlanID.String()).With("plan_id", next.planID.String()).With("amount_minor", next.minor).
		With("currency", WalletCurrency).With("duration_days", next.days))
}

// CancelPlanChange takes back the caller's change at the next term, if there
// is one. Automatic renewal is then as it was before. It is always possible,
// also when the rate limiter is down.
func (s *Service) CancelPlanChange(ctx context.Context, p *authctx.Principal) (*AutoRenew, error) {
	if s.wallet == nil {
		return nil, errNoWallet
	}
	var out *AutoRenew
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		agreed, err := readAgreement(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		dropped := agreed != nil && agreed.next != nextTerm{}
		if dropped {
			after := *agreed
			after.next = nextTerm{}
			if err := after.save(ctx, tx, u.ID); err != nil {
				return err
			}
		}
		f, err := s.readFacts(ctx, tx, u)
		if err != nil {
			return err
		}
		out = f.decide()
		if !dropped {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(u.ID, "payments.plan_change_cancelled").Target("user", u.ID.String()).
			With("plan_id", agreed.next.planID.String()))
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
