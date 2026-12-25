package payments_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/usage"
)

// quote is what the customer sees for the plan, or nil.
func (f *fixture) quote(p *authctx.Principal, plan *plans.Plan) *payments.PlanChange {
	f.t.Helper()
	list, err := f.svc.PlanChanges(f.ctx, p)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, q := range list {
		if q.PlanID == plan.ID {
			return q
		}
	}
	return nil
}

// seen is the request of a customer who accepts q.
func seen(q *payments.PlanChange) payments.PlanChangeRequest {
	return payments.PlanChangeRequest{PlanID: q.PlanID, Starts: q.Starts, AmountMinor: q.AmountMinor, PriceMinor: q.PriceMinor,
		DurationDays: q.DurationDays, EndsAt: q.EndsAt, Renews: q.RenewsAt != nil, ExtraBytes: q.ExtraBytes}
}

func (f *fixture) change(p *authctx.Principal, plan *plans.Plan) *payments.PlanChanged {
	f.t.Helper()
	q := f.quote(p, plan)
	if q == nil {
		f.t.Fatalf("no change to %s on offer", plan.Code)
	}
	out, err := f.svc.ChangePlan(f.ctx, p, seen(q))
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) onPlan(p *authctx.Principal, plan *plans.Plan) {
	f.t.Helper()
	sub, err := f.subs.Current(f.ctx, p.UserID)
	if err != nil || sub == nil || sub.PlanID != plan.ID || sub.PlanName != plan.Name || sub.DurationDays != plan.DurationDays || sub.DeviceLimit != plan.DeviceLimit {
		f.t.Fatalf("subscription %+v, want %s (%v)", sub, plan.Code, err)
	}
}

func (f *fixture) addDevices(p *authctx.Principal, n int) {
	f.t.Helper()
	f.exec(`INSERT INTO devices (user_id, name, platform) SELECT $1, 'd', 'linux' FROM generate_series(1, $2)`, p.UserID, n)
}

func (f *fixture) audited(action string, p *authctx.Principal) int64 {
	return f.num(`SELECT count(*) FROM audit_logs WHERE action = $1 AND (actor_id = $2 OR metadata->>'user_id' = $2::text)`, action, p.UserID)
}

const almostEighteenDays = 18*24*time.Hour - time.Hour

// TestChangeToADearerPlanNow: the difference is paid, the plan is replaced
// at once, and everything that belongs to the subscription stays with it.
func TestChangeToADearerPlanNow(t *testing.T) {
	f := newFixture(t, false)
	pro := f.newPlan("pro", 30, 70_000)
	f.exec(`UPDATE plans SET bandwidth_limit_bytes = 500 WHERE id = $1`, pro.ID)
	c := f.subscriber(f.plan, almostEighteenDays, 50_000)
	before, err := f.subs.Current(f.ctx, c.UserID)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE subscriptions SET bandwidth_limit_bytes = 100, starts_at = ends_at - interval '30 days' WHERE id = $1`, before.ID)
	if before, err = f.subs.Current(f.ctx, c.UserID); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes, exceeded_at) VALUES ($1, 0, 100, 100, now())`, before.ID)
	if full, err := usage.LimitReached(f.ctx, f.pool, before.ID); err != nil || !full {
		t.Fatalf("the data should be used up: %v", err)
	}

	q := f.quote(c, pro)
	if q == nil || q.Starts != payments.ChangeStartsNow || q.AmountMinor != 24_000 || q.PriceMinor != 70_000 || q.DaysLeft != 18 || q.RenewsAt != nil ||
		q.ExtraBytes == nil || *q.ExtraBytes != 240 {
		t.Fatalf("quote: %+v", q)
	}
	out, err := f.svc.ChangePlan(f.ctx, c, seen(q))
	if err != nil {
		t.Fatal(err)
	}
	f.onPlan(c, pro)
	f.wantBalance(c, 26_000)
	if p := out.Purchase; p == nil || p.BalanceMinor != 26_000 || p.Payment.AmountMinor != 24_000 || p.Subscription.ID != before.ID ||
		!p.Subscription.EndsAt.Equal(before.EndsAt) || !p.Subscription.StartsAt.Equal(before.StartsAt) || out.AutoRenew.Enabled {
		t.Fatalf("changed: %+v %+v", out.Purchase, out.AutoRenew)
	}
	inv, err := billing.Get(f.ctx, f.pool, out.Purchase.Payment.InvoiceID)
	if err != nil {
		t.Fatal(err)
	}
	if line := inv.PlanLine(); inv.TotalMinor != 24_000 || line == nil || *line.PlanID != pro.ID || *line.DurationDays != 18 ||
		line.Description != "Plan pro instead of Monthly, 18 days" {
		t.Fatalf("invoice: %+v", inv)
	}
	// A new traffic term until the end, with the difference for its days.
	term, err := usage.CurrentTerm(f.ctx, f.pool, before.ID)
	if err != nil || term.Term != 1 || term.Bytes != 0 || term.LimitBytes == nil || *term.LimitBytes != 240+1 || !term.EndsAt.Equal(before.EndsAt) {
		t.Fatalf("traffic term: %+v %v", term, err)
	}
	if n := f.num(`SELECT count(*) FROM subscription_history WHERE subscription_id = $1 AND event = 'plan_changed' AND reason LIKE 'monthly to pro, invoice %'
		AND ends_at_before = ends_at_after`, before.ID); n != 1 {
		t.Fatalf("history rows: %d", n)
	}
	if f.audited("payments.plan_changed", c) != 1 {
		t.Fatal("not audited")
	}
	f.booksBalance()

	// The same click again buys nothing; a second change starts another term.
	_, err = f.svc.ChangePlan(f.ctx, c, seen(q))
	wantErr(t, "again", err, payments.ErrChangeUnavailable)
	f.wantBalance(c, 26_000)
	max := f.newPlan("max", 30, 80_000)
	f.change(c, max)
	if term, err = usage.CurrentTerm(f.ctx, f.pool, before.ID); err != nil || term.Term != 2 || term.LimitBytes != nil {
		t.Fatalf("second traffic term: %+v %v", term, err)
	}
	f.booksBalance()
}

// TestDataOfADearerPlan: the data follows the money. Whatever the moment and
// the length of the plans, the customer gets the difference for the days
// left, and full terms of the new plan end with the subscription.
func TestDataOfADearerPlan(t *testing.T) {
	f := newFixture(t, false)
	limited := func(code string, days int, price, limit int64) *plans.Plan {
		p := f.newPlan(code, days, price)
		f.exec(`UPDATE plans SET bandwidth_limit_bytes = $2 WHERE id = $1`, p.ID, limit)
		p.BandwidthLimitBytes = &limit
		return p
	}
	f.exec(`UPDATE plans SET bandwidth_limit_bytes = 3000 WHERE id = $1`, f.plan.ID)
	pro, year, week := limited("pro", 30, 70_000, 15_000), limited("year", 365, 730_000, 365_000), limited("week", 7, 14_000, 700)
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name  string
		to    *plans.Plan
		left  time.Duration
		used  int64
		first int64 // the data until the first full term
		full  int   // full terms after it
	}{
		{"on the last day", pro, 5 * time.Hour, 3000, 400 + 1, 0},
		{"nothing used", pro, 5 * time.Hour, 0, 400 + 3000, 0},
		{"a whole term", pro, 30*day - time.Hour, 0, 12_000 + 3000, 0},
		{"two terms", pro, 31*day - time.Hour, 3000, 400 + 1, 1},
		{"to a year", year, 10*day - time.Hour, 3000, 9_000 + 1, 0},
		{"to a shorter plan", week, 10*day - time.Hour, 500, 2_500, 0},
	} {
		c := f.subscriber(f.plan, tc.left, 60_000)
		f.exec(`UPDATE subscriptions SET starts_at = ends_at - make_interval(days => 30 * $2) WHERE user_id = $1`, c.UserID, int(tc.left/(30*day))+1)
		sub, err := f.subs.Current(f.ctx, c.UserID)
		if err != nil {
			t.Fatal(err)
		}
		was, err := usage.CurrentTerm(f.ctx, f.pool, sub.ID)
		if err != nil {
			t.Fatal(err)
		}
		if tc.used > 0 {
			f.exec(`INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes) VALUES ($1, $2, $3, 3000)`, sub.ID, was.Term, tc.used)
		}
		f.change(c, tc.to)
		term, err := usage.CurrentTerm(f.ctx, f.pool, sub.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ends := sub.EndsAt.AddDate(0, 0, -tc.full*tc.to.DurationDays); term.Term != was.Term+1 || term.Bytes != 0 || term.LimitBytes == nil ||
			*term.LimitBytes != tc.first || !term.EndsAt.Equal(ends) || term.StartsAt.Before(sub.StartsAt) || term.StartsAt.After(time.Now()) {
			t.Errorf("%s: %+v, want %d until %s", tc.name, term, tc.first, ends)
		}
		if tc.full > 0 { // the days before it pass
			f.exec(`UPDATE subscriptions SET starts_at = starts_at - make_interval(days => 5), ends_at = ends_at - make_interval(days => 5),
				terms_from = terms_from - make_interval(days => 5) WHERE id = $1`, sub.ID)
			if term, err = usage.CurrentTerm(f.ctx, f.pool, sub.ID); err != nil || term.Term != was.Term+2 || *term.LimitBytes != *tc.to.BandwidthLimitBytes {
				t.Errorf("%s, the first full term: %+v %v", tc.name, term, err)
			}
		}
	}
}

// TestALongTermToAShorterPlan: with the data of a year used up, a dearer
// monthly plan brings data for all days left at once, not weeks later.
func TestALongTermToAShorterPlan(t *testing.T) {
	f := newFixture(t, false)
	year, pro := f.newPlan("year", 365, 365_000), f.newPlan("pro", 30, 70_000)
	f.exec(`UPDATE plans SET bandwidth_limit_bytes = CASE id WHEN $1 THEN 1200 ELSE 500 END WHERE id IN ($1, $2)`, year.ID, pro.ID)
	c := f.subscriber(year, 200*24*time.Hour-time.Hour, 300_000)
	f.exec(`UPDATE subscriptions SET starts_at = ends_at - interval '365 days' WHERE user_id = $1`, c.UserID)
	sub, err := f.subs.Current(f.ctx, c.UserID)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes, exceeded_at) VALUES ($1, 0, 1200, 1200, now())`, sub.ID)
	if q := f.quote(c, pro); q.AmountMinor != 266_700 || *q.ExtraBytes != 2675 {
		t.Fatalf("quote: %+v", q)
	}
	f.change(c, pro)
	term, err := usage.CurrentTerm(f.ctx, f.pool, sub.ID)
	if err != nil || *term.LimitBytes != 2675+1 || !term.EndsAt.Equal(sub.EndsAt) || term.StartsAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("traffic term: %+v %v", term, err)
	}
	if full, err := usage.LimitReached(f.ctx, f.pool, sub.ID); err != nil || full {
		t.Fatalf("blocked after paying: %v", err)
	}
}

// TestChangeIsWhatTheCustomerSaw: nothing happens when anything moved, when
// the money is short, or when the plan cannot change.
func TestChangeIsWhatTheCustomerSaw(t *testing.T) {
	f := newFixture(t, false)
	pro, small := f.newPlan("pro", 30, 70_000), f.newPlan("small", 30, 20_000)
	c := f.subscriber(f.plan, almostEighteenDays, 23_900)
	q := f.quote(c, pro)
	try := func(what string, edit func(r *payments.PlanChangeRequest), want error) {
		t.Helper()
		r := seen(q)
		edit(&r)
		_, err := f.svc.ChangePlan(f.ctx, c, r)
		wantErr(t, what, err, want)
	}
	try("short of money", func(*payments.PlanChangeRequest) {}, payments.ErrInsufficientBalance)
	f.fund(c, 50_000)
	try("another amount", func(r *payments.PlanChangeRequest) { r.AmountMinor-- }, payments.ErrPriceChanged)
	try("another price", func(r *payments.PlanChangeRequest) { r.PriceMinor++ }, payments.ErrPriceChanged)
	try("another term", func(r *payments.PlanChangeRequest) { r.DurationDays++ }, payments.ErrPriceChanged)
	try("another start", func(r *payments.PlanChangeRequest) { r.Starts = payments.ChangeStartsNextTerm }, payments.ErrPriceChanged)
	try("a renewal they did not see", func(r *payments.PlanChangeRequest) { r.Renews = !r.Renews }, payments.ErrPriceChanged)
	try("another amount of data", func(r *payments.PlanChangeRequest) { r.ExtraBytes = new(int64) }, payments.ErrPriceChanged)
	try("another end", func(r *payments.PlanChangeRequest) { r.EndsAt = r.EndsAt.Add(time.Microsecond) }, payments.ErrSubscriptionChanged)
	try("an unknown plan", func(r *payments.PlanChangeRequest) { r.PlanID = uuid.New() }, payments.ErrChangeUnavailable)
	try("the current plan", func(r *payments.PlanChangeRequest) { r.PlanID = f.plan.ID }, payments.ErrChangeUnavailable)
	f.setPrice(f.plan, 60_000)
	try("a dearer current plan", func(*payments.PlanChangeRequest) {}, payments.ErrPriceChanged)
	f.setPrice(f.plan, 30_000)

	// More devices than either plan allows (3).
	f.exec(`UPDATE subscriptions SET device_limit = 5 WHERE user_id = $1`, c.UserID)
	f.addDevices(c, 4)
	try("too many devices", func(*payments.PlanChangeRequest) {}, payments.ErrTooManyDevices)
	_, err := f.svc.ChangePlan(f.ctx, c, seen(f.quote(c, small)))
	wantErr(t, "too many devices for the cheaper plan", err, payments.ErrTooManyDevices)
	f.exec(`UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'user' WHERE user_id = $1`, c.UserID)

	noOffer := func(what string, want error) {
		t.Helper()
		if list, err := f.svc.PlanChanges(f.ctx, c); err != nil || len(list) != 0 {
			t.Fatalf("%s: %d changes on offer (%v)", what, len(list), err)
		}
		try(what, func(*payments.PlanChangeRequest) {}, want)
	}
	f.exec(`UPDATE subscriptions SET cancel_at_period_end = true WHERE user_id = $1`, c.UserID)
	noOffer("ends with its period", payments.ErrChangeUnavailable)
	f.exec(`UPDATE subscriptions SET cancel_at_period_end = false, status = 'suspended', suspended_at = now(), suspend_reason = 'test' WHERE user_id = $1`, c.UserID)
	noOffer("suspended", payments.ErrChangeUnavailable)
	f.exec(`UPDATE subscriptions SET status = 'active', suspended_at = NULL, suspend_reason = NULL WHERE user_id = $1`, c.UserID)
	f.block(c, true)
	noOffer("account suspended", payments.ErrAccountInactive)
	f.block(c, false)
	if _, err := f.plans.Update(f.ctx, f.boss, f.plan.ID, plans.Fields{Prices: &[]plans.Price{{Currency: "USD", AmountMinor: 299}}}); err != nil {
		t.Fatal(err)
	}
	noOffer("a current plan without a price", payments.ErrChangeUnavailable)
	f.setPrice(f.plan, 30_000)

	f.exec(`UPDATE subscriptions SET device_limit = 3 WHERE user_id = $1`, c.UserID)
	f.wantBalance(c, 73_900)
	f.onPlan(c, f.plan)
	if n := f.num(walletPayments, c.UserID); n != 0 {
		t.Fatalf("%d payments", n)
	}
	nobody := f.customer()
	if list, err := f.svc.PlanChanges(f.ctx, nobody); err != nil || len(list) != 0 {
		t.Fatalf("without a subscription: %v %v", list, err)
	}

	// A free plan costs nothing per day; the customer's own price counts.
	free := f.newPlan("free", 30, 0)
	guest := f.subscriber(free, almostEighteenDays, 0)
	if q := f.quote(guest, f.plan); q == nil || q.AmountMinor != 18_000 {
		t.Fatalf("from a free plan: %+v", q)
	}
	if err := f.setCustomerPrice(guest, f.plan, 15_000); err != nil {
		t.Fatal(err)
	}
	if q := f.quote(guest, f.plan); q == nil || q.AmountMinor != 9_000 || q.PriceMinor != 15_000 {
		t.Fatalf("with an own price: %+v", q)
	}
	if q := f.quote(guest, free); q != nil {
		t.Fatalf("to the current plan: %+v", q)
	}
	if q := f.quote(c, free); q != nil {
		t.Fatalf("to a free plan: %+v", q)
	}
	limited := f.limitedService()
	var rl *ratelimit.ExceededError
	if _, err := limited.ChangePlan(f.ctx, c, seen(q)); !errors.As(err, &rl) {
		t.Fatalf("rate limit: %v", err)
	}
}

func (f *fixture) setCustomerPrice(p *authctx.Principal, plan *plans.Plan, amount int64) error {
	_, err := f.pool.Exec(f.ctx, `INSERT INTO customer_plan_prices (user_id, plan_id, currency, amount_minor) VALUES ($1, $2, 'BDT', $3)`, p.UserID, plan.ID, amount)
	return err
}

type deny struct{}

func (deny) Hit(context.Context, ratelimit.Rule, string) (ratelimit.Decision, error) {
	return ratelimit.Decision{RetryAfter: time.Minute}, nil
}

func (f *fixture) limitedService() *payments.Service {
	f.t.Helper()
	s, err := payments.NewService(f.pool, nil, f.subs, f.users, f.purse, deny{}, nil, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// TestChangeToACheaperPlanAtTheEnd: the customer keeps the plan they paid
// for until the last hour; then the cheaper one is bought and starts, once.
func TestChangeToACheaperPlanAtTheEnd(t *testing.T) {
	f := newFixture(t, false)
	small := f.newPlan("small", 30, 20_000)
	c := f.subscriber(f.plan, 25*time.Hour, 45_000)
	before, err := f.subs.Current(f.ctx, c.UserID)
	if err != nil {
		t.Fatal(err)
	}
	out := f.change(c, small)
	if out.Purchase != nil || !out.AutoRenew.Enabled || !out.AutoRenew.ChangesPlan || out.AutoRenew.Status != payments.AutoRenewScheduled {
		t.Fatalf("scheduled: %+v", out)
	}
	f.wantBalance(c, 45_000)
	f.onPlan(c, f.plan)
	f.change(c, small) // twice is once
	if f.audited("payments.plan_change_scheduled", c) != 1 {
		t.Fatal("audited more or less than once")
	}
	if q := f.quote(c, small); !q.Scheduled {
		t.Fatalf("quote: %+v", q)
	}

	// Not on the last day, as a renewal of the same plan would be.
	f.endIn(c, 61*time.Minute)
	f.renews(0)
	f.endIn(c, 59*time.Minute)
	ends := f.endsAt(c)
	other := f.secondWorker()
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for _, s := range []*payments.Service{f.svc, other, f.svc, other} {
		wg.Go(func() {
			n, err := s.RenewDue(f.ctx)
			mu.Lock()
			defer mu.Unlock()
			if total += n; err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if total != 1 {
		t.Fatalf("renewed %d times", total)
	}
	f.onPlan(c, small)
	f.wantBalance(c, 25_000)
	after, _ := f.subs.Current(f.ctx, c.UserID)
	if after.ID != before.ID || !after.EndsAt.Equal(ends.AddDate(0, 0, 30)) {
		t.Fatalf("after: %+v, before %+v", after, before)
	}
	a := f.state(c, payments.AutoRenewScheduled) // it goes on with the small plan
	if !a.Enabled || a.ChangesPlan || *a.PlanID != small.ID || *a.AgreedMinor != 20_000 {
		t.Fatalf("next renewal: %+v", a)
	}
	f.renews(0)
	if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'subscription_renewed' AND data->>'plan_name' = 'Plan small'`, c.UserID); n != 1 {
		t.Fatalf("%d messages", n)
	}
	if n := f.num(`SELECT count(*) FROM audit_logs WHERE action = 'payments.auto_renewed' AND metadata->>'from_plan_id' = $1`, f.plan.ID.String()); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
	f.booksBalance()
}

func (f *fixture) secondWorker() *payments.Service {
	f.t.Helper()
	s, err := payments.NewService(f.pool, nil, f.subs, nil, f.purse, nil, nil, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// TestChangeAtTheEndWaits: for money, for agreement and for devices to be
// removed; the reminders name the new plan.
func TestChangeAtTheEndWaits(t *testing.T) {
	f := newFixture(t, false)
	small := f.newPlan("small", 30, 20_000)
	c := f.subscriber(f.plan, 30*time.Minute, 19_000)
	f.change(c, small)
	f.state(c, payments.AutoRenewNeedsMoney)
	f.renews(0)
	remind := func(template string, want int64) {
		t.Helper()
		if _, err := notifications.QueueReminders(f.ctx, f.pool, f.svc.Renewals); err != nil {
			t.Fatal(err)
		}
		if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = $2`, c.UserID, template); n != want {
			t.Fatalf("%d %s, want %d", n, template, want)
		}
	}
	remind("renewal_needs_money", 1)
	if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND data->>'plan_name' = 'Plan small'`, c.UserID); n != 1 {
		t.Fatal("the reminder names the plan that ends")
	}
	f.fund(c, 80_000)
	f.setPrice(small, 25_000)
	f.state(c, payments.AutoRenewNeedsAgreement)
	f.renews(0)
	_, err := f.svc.SetAutoRenew(f.ctx, c, true, f.plan.ID, 30_000, 30)
	wantErr(t, "agreeing to the plan that ends", err, payments.ErrNotRenewable)
	f.agree(c, small, 25_000)
	f.exec(`UPDATE subscriptions SET device_limit = 5 WHERE user_id = $1`, c.UserID)
	f.addDevices(c, 5)
	if a := f.state(c, payments.AutoRenewNeedsDevices); a.ExcessDevices != 2 {
		t.Fatalf("%+v", a)
	}
	f.renews(0)
	remind("subscription_expiring", 1)
	f.exec(`UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'user' WHERE id IN (SELECT id FROM devices WHERE user_id = $1 LIMIT 2)`, c.UserID)
	f.renews(1)
	f.onPlan(c, small)
	f.wantBalance(c, 74_000)
}

// TestTakingAChangeBack: automatic renewal is as it was before the change.
func TestTakingAChangeBack(t *testing.T) {
	f := newFixture(t, false)
	small, pro := f.newPlan("small", 30, 20_000), f.newPlan("pro", 30, 70_000)
	cancel := func(p *authctx.Principal) *payments.AutoRenew {
		t.Helper()
		a, err := f.svc.CancelPlanChange(f.ctx, p)
		if err != nil || a.ChangesPlan {
			t.Fatalf("cancelled: %+v %v", a, err)
		}
		return a
	}
	off := f.subscriber(f.plan, 40*time.Hour, 100_000)
	if a := cancel(off); a.Enabled {
		t.Fatalf("nothing to cancel: %+v", a)
	}
	f.change(off, small)
	if a := cancel(off); a.Enabled || a.Status != payments.AutoRenewOff || a.AgreedMinor != nil {
		t.Fatalf("was off: %+v", a)
	}
	on := f.subscriber(f.plan, 40*time.Hour, 100_000)
	f.agree(on, f.plan, 30_000)
	f.change(on, small)
	if a := cancel(on); !a.Enabled || a.Status != payments.AutoRenewScheduled || *a.PlanID != f.plan.ID || *a.AgreedMinor != 30_000 {
		t.Fatalf("was on: %+v", a)
	}
	if n := f.audited("payments.plan_change_cancelled", on); n != 1 {
		t.Fatalf("audited %d times", n)
	}

	// Turning automatic renewal off takes it back too.
	f.change(on, small)
	if a, err := f.svc.SetAutoRenew(f.ctx, on, false, uuid.Nil, 0, 0); err != nil || a.Enabled || a.ChangesPlan {
		t.Fatalf("turned off: %+v %v", a, err)
	}
	f.change(off, small) // on for the change only
	if a, err := f.svc.SetAutoRenew(f.ctx, off, false, uuid.Nil, 0, 0); err != nil || a.Enabled || a.ChangesPlan {
		t.Fatalf("turned off, on for the change only: %+v %v", a, err)
	}

	// Extending the current plan by hand moves the change to the new end.
	f.agree(on, f.plan, 30_000)
	f.change(on, small)
	if _, err := f.svc.PayWithWallet(f.ctx, on, f.plan.ID, 30_000, nil); err != nil {
		t.Fatal(err)
	}
	if a := f.state(on, payments.AutoRenewScheduled); !a.ChangesPlan || !a.RenewsAt.Equal(f.endsAt(on).Add(-time.Hour)) {
		t.Fatalf("extended: %+v", a)
	}

	// A dearer plan now drops it; automatic renewal goes on with that plan.
	out := f.change(on, pro)
	if a := out.AutoRenew; !a.Enabled || a.ChangesPlan || *a.PlanID != pro.ID || *a.AgreedMinor != 70_000 {
		t.Fatalf("dearer plan: %+v", a)
	}
	f.fund(off, 100_000)
	f.change(off, small)
	if a := f.change(off, pro).AutoRenew; a.Enabled || a.ChangesPlan {
		t.Fatalf("dearer plan, on for the change only: %+v", a)
	}

	// A change belongs to one subscription.
	f.fund(on, 100_000)
	f.change(on, small)
	f.exec(`UPDATE subscriptions SET status = 'expired', ended_at = now(), end_reason = 'expired', starts_at = now() - interval '60 days', ends_at = now() WHERE user_id = $1`, on.UserID)
	if _, err := f.svc.PayWithWallet(f.ctx, on, f.plan.ID, 30_000, nil); err != nil {
		t.Fatal(err)
	}
	if a := f.state(on, payments.AutoRenewOff); a.Enabled || a.ChangesPlan {
		t.Fatalf("a new subscription: %+v", a)
	}
	f.booksBalance()
}

// TestChangeRaces: a change against itself, a purchase and the renewal
// never takes money twice or leaves the books open.
func TestChangeRaces(t *testing.T) {
	f := newFixture(t, false)
	pro := f.newPlan("pro", 30, 70_000)
	for i := range 6 {
		c := f.subscriber(f.plan, 20*time.Hour, 200_000)
		f.agree(c, f.plan, 30_000)
		q := f.quote(c, pro)
		var wg sync.WaitGroup
		results := make([]error, 3)
		for n := range 2 {
			wg.Go(func() { _, results[n] = f.svc.ChangePlan(f.ctx, c, seen(q)) })
		}
		wg.Go(func() { _, results[2] = f.svc.RenewDue(f.ctx) })
		wg.Wait()
		for n, err := range results {
			if err != nil && (n == 2 || !errors.Is(err, payments.ErrChangeUnavailable) && !errors.Is(err, payments.ErrSubscriptionChanged)) {
				t.Fatalf("round %d, %d: %v", i, n, err)
			}
		}
		// One change at most; the renewal is of whichever plan it found.
		if n := f.num(`SELECT count(*) FROM audit_logs WHERE action = 'payments.plan_changed' AND actor_id = $1`, c.UserID); n > 1 {
			t.Fatalf("round %d: changed %d times", i, n)
		}
	}
	f.booksBalance()
	if n := f.num(`SELECT count(*) FROM payments WHERE status = 'pending'`); n != 0 {
		t.Fatalf("%d payments left open", n)
	}
}
