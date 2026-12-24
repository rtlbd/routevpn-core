package payments_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	tag, err := f.pool.Exec(f.ctx, q, args...)
	if err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	if tag.RowsAffected() == 0 {
		f.t.Fatalf("%s changed nothing", q)
	}
}

func (f *fixture) num(q string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (f *fixture) fund(p *authctx.Principal, amount int64) {
	f.t.Helper()
	if _, err := f.purse.TopUp(f.ctx, f.boss, p.UserID, wallet.MethodCash, amount, "R-"+uuid.NewString()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) wantBalance(p *authctx.Principal, want int64) {
	f.t.Helper()
	if got, err := f.purse.Balance(f.ctx, f.pool, p.UserID); err != nil || got != want {
		f.t.Fatalf("balance %d, want %d (%v)", got, want, err)
	}
}

// subscriber has a term of the plan that ends in endsIn, bought with the
// wallet, and balance left.
func (f *fixture) subscriber(plan *plans.Plan, endsIn time.Duration, balance int64) *authctx.Principal {
	f.t.Helper()
	p := f.customer()
	if _, err := f.subs.Grant(f.ctx, f.boss, p.UserID, plan.ID, ""); err != nil {
		f.t.Fatal(err)
	}
	f.endIn(p, endsIn)
	if balance > 0 {
		f.fund(p, balance)
	}
	return p
}

func (f *fixture) endIn(p *authctx.Principal, d time.Duration) {
	f.t.Helper()
	f.exec(`UPDATE subscriptions SET starts_at = now() - interval '29 days', ends_at = now() + make_interval(secs => $2)
		WHERE user_id = $1 AND status IN ('active', 'suspended')`, p.UserID, d.Seconds())
}

func (f *fixture) endsAt(p *authctx.Principal) time.Time {
	f.t.Helper()
	sub, err := f.subs.Current(f.ctx, p.UserID)
	if err != nil || sub == nil {
		f.t.Fatalf("no subscription: %v", err)
	}
	return sub.EndsAt
}

// block suspends an account, or lifts the suspension.
func (f *fixture) block(p *authctx.Principal, on bool) {
	f.t.Helper()
	f.exec(`UPDATE users SET status = CASE WHEN $2 THEN 'suspended' ELSE 'active' END, suspended_at = CASE WHEN $2 THEN now() END
		WHERE id = $1`, p.UserID, on)
}

// days is the plan's term now.
func (f *fixture) days(plan *plans.Plan) int {
	return int(f.num(`SELECT duration_days FROM plans WHERE id = $1`, plan.ID))
}

func (f *fixture) agree(p *authctx.Principal, plan *plans.Plan, amount int64) {
	f.t.Helper()
	if _, err := f.svc.SetAutoRenew(f.ctx, p, true, plan.ID, amount, f.days(plan)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) state(p *authctx.Principal, want string) *payments.AutoRenew {
	f.t.Helper()
	a, err := f.svc.AutoRenew(f.ctx, p)
	if err != nil || a.Status != want {
		f.t.Fatalf("state %+v, want %s (%v)", a, want, err)
	}
	return a
}

func (f *fixture) renews(want int) {
	f.t.Helper()
	if n, err := f.svc.RenewDue(f.ctx); err != nil || n != want {
		f.t.Fatalf("renewed %d, want %d (%v)", n, want, err)
	}
}

func (f *fixture) newPlan(code string, days int, price int64) *plans.Plan {
	f.t.Helper()
	p, err := f.plans.Create(f.ctx, f.boss, code, plans.Fields{Name: ptr("Plan " + code), DurationDays: ptr(days), DeviceLimit: ptr(3),
		Prices: &[]plans.Price{{Currency: "BDT", AmountMinor: price}}})
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) setPrice(plan *plans.Plan, price int64) {
	f.t.Helper()
	if _, err := f.plans.Update(f.ctx, f.boss, plan.ID, plans.Fields{Prices: &[]plans.Price{{Currency: "BDT", AmountMinor: price}}}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) booksBalance() {
	f.t.Helper()
	if bad, err := wallet.Reconcile(f.ctx, f.pool); err != nil || len(bad) != 0 {
		f.t.Fatalf("wallets that do not reconcile: %v %v", bad, err)
	}
	if d, err := billing.Reconcile(f.ctx, f.pool); err != nil || len(d) != 0 {
		f.t.Fatalf("ledger discrepancies: %+v %v", d, err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: got %v, want %v", what, err, want)
	}
}

const walletPayments = `SELECT count(*) FROM payments WHERE user_id = $1 AND provider = 'wallet' AND status = 'succeeded'`

// TestSetAutoRenew: who may turn it on, for what, and what is recorded.
func TestSetAutoRenew(t *testing.T) {
	f := newFixture(t, false)
	set := func(p *authctx.Principal, plan uuid.UUID, amount int64) error {
		_, err := f.svc.SetAutoRenew(f.ctx, p, true, plan, amount, 30)
		return err
	}
	audits := func(p *authctx.Principal, action string) int64 {
		return f.num(`SELECT count(*) FROM audit_logs WHERE action = $2 AND actor_type = 'user' AND actor_id = $1 AND target_id = $1::text`, p.UserID, action)
	}
	other := f.newPlan("other", 30, 10_000)

	// Without a subscription there is nothing to turn on; turning it off
	// always works and leaves nothing behind.
	none := f.customer()
	if a := f.state(none, payments.AutoRenewUnavailable); a.Enabled || a.PlanName != nil {
		t.Fatalf("no subscription: %+v", a)
	}
	wantErr(t, "no subscription", set(none, f.plan.ID, 30_000), payments.ErrNotRenewable)
	if a, err := f.svc.SetAutoRenew(f.ctx, none, false, uuid.Nil, 0, 0); err != nil || a.Enabled {
		t.Fatalf("off without a row: %+v %v", a, err)
	}
	if n := f.num(`SELECT count(*) FROM wallet_auto_renewals`) + audits(none, "payments.auto_renew_disabled"); n != 0 {
		t.Fatalf("%d traces of nothing", n)
	}

	c := f.subscriber(f.plan, 240*time.Hour, 0)
	f.state(c, payments.AutoRenewOff)
	wantErr(t, "another plan", set(c, other.ID, 10_000), payments.ErrNotRenewable)
	wantErr(t, "an unknown plan", set(c, uuid.New(), 30_000), payments.ErrNotRenewable)
	wantErr(t, "another price", set(c, f.plan.ID, 29_999), payments.ErrPriceChanged)
	wantErr(t, "another price", set(c, f.plan.ID, 30_001), payments.ErrPriceChanged)
	f.exec(`UPDATE subscriptions SET cancel_at_period_end = true WHERE user_id = $1`, c.UserID)
	wantErr(t, "ends with its period", set(c, f.plan.ID, 30_000), payments.ErrNotRenewable)
	f.exec(`UPDATE subscriptions SET cancel_at_period_end = false WHERE user_id = $1`, c.UserID)
	f.block(c, true)
	wantErr(t, "suspended account", set(c, f.plan.ID, 30_000), payments.ErrAccountInactive)
	f.block(c, false)
	if _, err := f.plans.Update(f.ctx, f.boss, f.plan.ID, plans.Fields{Public: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "plan not on sale", set(c, f.plan.ID, 30_000), payments.ErrNotRenewable)
	if _, err := f.plans.Update(f.ctx, f.boss, f.plan.ID, plans.Fields{Public: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if n := f.num(`SELECT count(*) FROM wallet_auto_renewals`); n != 0 {
		t.Fatalf("refusals saved %d rows", n)
	}

	// On, without the money yet; the same again changes nothing.
	for range 2 {
		a, err := f.svc.SetAutoRenew(f.ctx, c, true, f.plan.ID, 30_000, 30)
		if err != nil || !a.Enabled || a.Status != payments.AutoRenewNeedsMoney || a.MissingMinor != 30_000 || *a.AgreedMinor != 30_000 ||
			!a.RenewsAt.Equal(f.endsAt(c).Add(-24*time.Hour)) {
			t.Fatalf("turned on: %+v %v", a, err)
		}
	}
	if n := audits(c, "payments.auto_renew_enabled"); n != 1 {
		t.Fatalf("%d audit records", n)
	}
	// They agree to the term they saw, not to a shorter one that came
	// meanwhile; the old agreement stays as it was.
	setDays := func(n int) {
		t.Helper()
		if _, err := f.plans.Update(f.ctx, f.boss, f.plan.ID, plans.Fields{DurationDays: &n}); err != nil {
			t.Fatal(err)
		}
	}
	setDays(7)
	wantErr(t, "a term not seen", set(c, f.plan.ID, 30_000), payments.ErrPriceChanged)
	if a := f.state(c, payments.AutoRenewNeedsAgreement); *a.AgreedDays != 30 || *a.DurationDays != 7 {
		t.Fatalf("after the refusal: %+v", a)
	}
	setDays(30)
	if n := audits(c, "payments.auto_renew_enabled"); n != 1 {
		t.Fatalf("%d audit records", n)
	}
	// A new price needs a new agreement, which is recorded too.
	f.setPrice(f.plan, 40_000)
	f.state(c, payments.AutoRenewNeedsAgreement)
	f.agree(c, f.plan, 40_000)
	if n := audits(c, "payments.auto_renew_enabled"); n != 2 {
		t.Fatalf("%d audit records", n)
	}
	f.state(c, payments.AutoRenewNeedsMoney)

	// Off works for everybody, also while the limiter is down.
	down, err := payments.NewService(f.pool, nil, f.subs, f.users, f.purse, refuse{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = down.SetAutoRenew(f.ctx, c, true, f.plan.ID, 40_000, 30)
	wantErr(t, "limiter down", err, errLimiter)
	for range 2 {
		if a, err := down.SetAutoRenew(f.ctx, c, false, uuid.Nil, 0, 0); err != nil || a.Enabled || a.Status != payments.AutoRenewOff || *a.AgreedMinor != 40_000 {
			t.Fatalf("turned off: %+v %v", a, err)
		}
	}
	if n := audits(c, "payments.auto_renew_disabled"); n != 1 {
		t.Fatalf("%d audit records", n)
	}

	// Staff with payments:read see it; nobody else does.
	if a, err := f.svc.UserAutoRenew(f.ctx, f.staff(admin.RoleSupport), c.UserID); err != nil || a.Status != payments.AutoRenewOff {
		t.Fatalf("staff: %+v %v", a, err)
	}
	_, err = f.svc.UserAutoRenew(f.ctx, none, c.UserID)
	wantErr(t, "a customer asks for another", err, payments.ErrForbidden)
	_, err = f.svc.UserAutoRenew(f.ctx, f.boss, uuid.New())
	wantErr(t, "unknown account", err, users.ErrNotFound)
}

var errLimiter = errors.New("the limiter is down")

type refuse struct{}

func (refuse) Hit(context.Context, ratelimit.Rule, string) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, errLimiter
}

// TestRenewal: one term is bought when it is due, from the old end, once,
// and it is recorded as automatic everywhere.
func TestRenewal(t *testing.T) {
	f := newFixture(t, false)
	c := f.subscriber(f.plan, 25*time.Hour, 100_000)
	off := f.subscriber(f.plan, 2*time.Hour, 100_000) // never turned it on
	f.agree(c, f.plan, 30_000)
	f.renews(0) // an hour too early
	f.wantBalance(c, 100_000)

	f.endIn(c, 24*time.Hour-time.Second)
	before := f.endsAt(c)
	if a := f.state(c, payments.AutoRenewScheduled); a.RenewsAt.After(time.Now()) {
		t.Fatalf("not due: %+v", a)
	}
	f.renews(1)
	f.renews(0)
	f.wantBalance(c, 70_000)
	f.wantBalance(off, 100_000)
	if after := f.endsAt(c); !after.Equal(before.Add(30 * 24 * time.Hour)) {
		t.Fatalf("ends at %s, before %s", after, before)
	}
	for what, q := range map[string]string{
		"payment":       walletPayments,
		"wallet ledger": `SELECT count(*) FROM customer_wallet_transactions WHERE user_id = $1 AND kind = 'purchase' AND amount_minor = -30000 AND actor_id IS NULL AND description LIKE 'Automatic renewal, invoice %'`,
		"money ledger":  `SELECT count(*) FROM transactions WHERE user_id = $1 AND kind = 'payment' AND actor_id IS NULL`,
		"history": `SELECT count(*) FROM subscription_history h JOIN subscriptions s ON s.id = h.subscription_id
			WHERE s.user_id = $1 AND h.event = 'extended' AND h.actor_type = 'system' AND h.actor_id IS NULL`,
		"audit": `SELECT count(*) FROM audit_logs WHERE action = 'payments.auto_renewed' AND actor_type = 'system' AND actor_id IS NULL
			AND metadata->>'user_id' = $1::uuid::text AND metadata->>'balance_after' = '70000'`,
		"message": `SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'subscription_renewed'
			AND data->>'amount_minor' = '30000' AND data->>'plan_name' = 'Monthly'`,
	} {
		if n := f.num(q, c.UserID); n != 1 {
			t.Errorf("%s: %d rows", what, n)
		}
	}
	if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'payment_receipt'`, c.UserID); n != 0 {
		t.Errorf("%d receipts besides the message", n)
	}
	rows, err := f.purse.Transactions(f.ctx, c, 0, 1)
	if err != nil || !rows[0].Automatic() || rows[0].ActorEmail != nil {
		t.Fatalf("ledger: %+v %v", rows, err)
	}
	f.booksBalance()

	// A purchase by hand is not automatic and has its receipt.
	if _, err := f.svc.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil); err != nil {
		t.Fatal(err)
	}
	if rows, err = f.purse.Transactions(f.ctx, c, 0, 1); err != nil || rows[0].Automatic() {
		t.Fatalf("ledger: %+v %v", rows, err)
	}
	if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'payment_receipt'`, c.UserID); n != 1 {
		t.Errorf("%d receipts", n)
	}

	// The renewal is refunded like any purchase.
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `SELECT payment_id FROM customer_wallet_transactions WHERE kind = 'purchase' AND actor_id IS NULL`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Refund(f.ctx, f.boss, id, 30_000, "not wanted"); err != nil {
		t.Fatal(err)
	}
	f.wantBalance(c, 70_000)
	if rows, err = f.purse.Transactions(f.ctx, c, 0, 1); err != nil || rows[0].Kind != wallet.KindRefund || rows[0].Automatic() {
		t.Fatalf("refund: %+v %v", rows, err)
	}
	f.booksBalance()
}

// TestWorkerRenewsWithTheLedgerAlone: the worker has no wallet service and
// no limiter, and counts what it does.
func TestWorkerRenewsWithTheLedgerAlone(t *testing.T) {
	f := newFixture(t, false)
	c := f.subscriber(f.plan, time.Hour, 30_000)
	f.agree(c, f.plan, 30_000)
	reg := prometheus.NewRegistry()
	w, err := payments.NewService(f.pool, nil, f.subs, f.users, wallet.Ledger{}, nil, logger.Discard(), reg)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AutoRenewTask().Run(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.wantBalance(c, 0)
	n, err := testutil.GatherAndCount(reg, "routevpn_wallet_auto_renewals_total")
	if err != nil || n != 2 {
		t.Fatalf("%d series %v", n, err)
	}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(`
		# HELP routevpn_wallet_auto_renewals_total Automatic renewals from customers' wallets by outcome (renewed: a term was bought, error: an attempt that failed and is made again at the next run). A customer without enough money or agreement is not counted.
		# TYPE routevpn_wallet_auto_renewals_total counter
		routevpn_wallet_auto_renewals_total{outcome="error"} 0
		routevpn_wallet_auto_renewals_total{outcome="renewed"} 1
	`), "routevpn_wallet_auto_renewals_total"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil); err == nil {
		t.Fatal("the worker sold to a customer without a rate limit")
	}
	if _, err := w.SetAutoRenew(f.ctx, c, true, f.plan.ID, 30_000, 30); err == nil {
		t.Fatal("the worker changed the setting")
	}
	bare, err := payments.NewService(f.pool, nil, f.subs, f.users, nil, nil, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bare.RenewDue(f.ctx); err == nil {
		t.Fatal("renewed without a wallet")
	}
}

// TestRenewalWaitsForMoneyUntilTheEnd: a late top-up is used; after the end
// nothing is bought.
func TestRenewalWaitsForMoneyUntilTheEnd(t *testing.T) {
	f := newFixture(t, false)
	c := f.subscriber(f.plan, 5*time.Minute, 20_000)
	f.agree(c, f.plan, 30_000)
	f.renews(0)
	if a := f.state(c, payments.AutoRenewNeedsMoney); a.MissingMinor != 10_000 {
		t.Fatalf("missing: %+v", a)
	}
	f.wantBalance(c, 20_000)
	before := f.endsAt(c)
	f.fund(c, 10_000)
	f.renews(1)
	f.wantBalance(c, 0)
	if !f.endsAt(c).Equal(before.Add(30 * 24 * time.Hour)) {
		t.Fatal("days were lost")
	}

	// Over, but not expired yet; then expired.
	late := f.subscriber(f.plan, time.Hour, 0)
	f.agree(late, f.plan, 30_000)
	f.fund(late, 90_000)
	f.endIn(late, -time.Second)
	f.renews(0)
	f.state(late, payments.AutoRenewUnavailable)
	if n, err := f.subs.SweepDue(f.ctx); err != nil || n != 1 {
		t.Fatalf("expired %d: %v", n, err)
	}
	f.renews(0)
	f.wantBalance(late, 90_000)
	if a := f.state(late, payments.AutoRenewUnavailable); a.Enabled {
		t.Fatalf("still on after the end: %+v", a)
	}
	// They come back by hand: it is off until they turn it on again.
	if _, err := f.svc.PayWithWallet(f.ctx, late, f.plan.ID, 30_000, nil); err != nil {
		t.Fatal(err)
	}
	if a := f.state(late, payments.AutoRenewOff); a.Enabled || a.AgreedMinor != nil {
		t.Fatalf("back with it on: %+v", a)
	}
	f.endIn(late, time.Hour)
	f.renews(0)
	f.wantBalance(late, 60_000)
	if n, err := notifications.QueueReminders(f.ctx, f.pool, f.svc.Renewals); err != nil || n != 1 ||
		f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'subscription_expiring'`, late.UserID) != 1 {
		t.Fatalf("they were not told that it ends: %d (%v)", n, err)
	}
	f.agree(late, f.plan, 30_000)
	f.renews(1)
	f.booksBalance()
}

// TestNothingIsBoughtWhenTheTermEndsMeanwhile: the renewal waits for the
// customer's row until after the end. now() is then still before the end,
// as the transaction began before it.
func TestNothingIsBoughtWhenTheTermEndsMeanwhile(t *testing.T) {
	f := newFixture(t, false)
	c := f.subscriber(f.plan, time.Hour, 90_000)
	f.agree(c, f.plan, 30_000)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := users.GetByIDForUpdate(f.ctx, tx, c.UserID); err != nil {
		t.Fatal(err)
	}
	f.endIn(c, 3*time.Second)
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() { n, err := f.svc.RenewDue(f.ctx); done <- result{n, err} }()
	f.until("the renewal waits", `SELECT count(*) > 0 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`)
	f.until("the term is over", `SELECT ends_at < clock_timestamp() FROM subscriptions WHERE user_id = $1`, c.UserID)
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || r.n != 0 {
		t.Fatalf("renewed %d: %v", r.n, r.err)
	}
	f.wantBalance(c, 90_000)
	if n := f.num(`SELECT count(*) FROM invoices WHERE user_id = $1`, c.UserID); n != 0 {
		t.Fatalf("%d invoices", n)
	}
}

// until polls a condition of the database.
func (f *fixture) until(what, q string, args ...any) {
	f.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var ok bool
		if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&ok); err != nil {
			f.t.Fatal(err)
		}
		if ok {
			return
		}
	}
	f.t.Fatalf("never: %s", what)
}

// TestRenewalKeepsToTheAgreement: what may change without asking, what may
// not, and how a purchase by hand agrees again.
func TestRenewalKeepsToTheAgreement(t *testing.T) {
	f := newFixture(t, false)
	type step struct {
		name   string
		change func(p *authctx.Principal, plan *plans.Plan)
		charge int64 // 0: not renewed
		status string
	}
	ownPrice := func(price int64) func(*authctx.Principal, *plans.Plan) {
		return func(p *authctx.Principal, plan *plans.Plan) {
			if _, err := f.svc.SetCustomerPrice(f.ctx, f.boss, p.UserID, plan.ID, "BDT", price); err != nil {
				t.Fatal(err)
			}
		}
	}
	price := func(v int64) func(*authctx.Principal, *plans.Plan) {
		return func(_ *authctx.Principal, plan *plans.Plan) { f.setPrice(plan, v) }
	}
	days := func(v int) func(*authctx.Principal, *plans.Plan) {
		return func(_ *authctx.Principal, plan *plans.Plan) {
			if _, err := f.plans.Update(f.ctx, f.boss, plan.ID, plans.Fields{DurationDays: &v}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, s := range []step{
		{"cheaper", price(20_000), 20_000, payments.AutoRenewScheduled},
		{"dearer", price(30_100), 0, payments.AutoRenewNeedsAgreement},
		{"own price, lower", ownPrice(5_000), 5_000, payments.AutoRenewScheduled},
		{"own price, higher", ownPrice(35_000), 0, payments.AutoRenewNeedsAgreement},
		{"own price, free", ownPrice(0), 0, payments.AutoRenewUnavailable},
		{"longer", days(40), 30_000, payments.AutoRenewScheduled},
		{"shorter", days(29), 0, payments.AutoRenewNeedsAgreement},
	} {
		plan := f.newPlan(fmt.Sprintf("p-%d", i), 30, 30_000)
		c := f.subscriber(plan, time.Hour, 200_000)
		f.agree(c, plan, 30_000)
		s.change(c, plan)
		want := 0
		if s.charge > 0 {
			want = 1
		} else {
			f.state(c, s.status)
		}
		if n, err := f.svc.RenewDue(f.ctx); err != nil || n != want {
			t.Fatalf("%s: renewed %d (%v)", s.name, n, err)
		}
		f.state(c, s.status)
		f.wantBalance(c, 200_000-s.charge)
		if s.status != payments.AutoRenewNeedsAgreement {
			continue
		}
		// Agreeing again is enough.
		a := f.state(c, s.status)
		f.agree(c, plan, *a.AmountMinor)
		f.renews(1)
		f.wantBalance(c, 200_000-*a.AmountMinor)
	}

	// A purchase by hand agrees to its price, in the same transaction, but
	// turns nothing on.
	plan := f.newPlan("byhand", 30, 30_000)
	c, off := f.subscriber(plan, time.Hour, 200_000), f.subscriber(plan, time.Hour, 200_000)
	f.agree(c, plan, 30_000)
	f.setPrice(plan, 45_000)
	for _, p := range []*authctx.Principal{c, off} {
		if _, err := f.svc.PayWithWallet(f.ctx, p, plan.ID, 45_000, nil); err != nil {
			t.Fatal(err)
		}
	}
	if a := f.state(c, payments.AutoRenewScheduled); *a.AgreedMinor != 45_000 {
		t.Fatalf("agreed: %+v", a)
	}
	if n := f.num(`SELECT count(*) FROM audit_logs WHERE action = 'payments.wallet_purchase' AND actor_id = $1 AND metadata->>'auto_renew_agreed' = 'true'`, c.UserID); n != 1 {
		t.Fatalf("%d purchases say so", n)
	}
	if a := f.state(off, payments.AutoRenewOff); a.AgreedMinor != nil {
		t.Fatalf("a purchase turned it on: %+v", a)
	}
	f.renews(0) // a purchase by hand moved the end

	// A new subscription, granted by staff: nothing is bought until the
	// customer turns it on again.
	sub, err := f.subs.Current(f.ctx, c.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.subs.Cancel(f.ctx, f.boss, sub.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.subs.Grant(f.ctx, f.boss, c.UserID, f.plan.ID, ""); err != nil {
		t.Fatal(err)
	}
	f.endIn(c, time.Hour)
	if a := f.state(c, payments.AutoRenewOff); a.Enabled || a.AgreedMinor != nil || *a.PlanID != f.plan.ID {
		t.Fatalf("a new subscription: %+v", a)
	}
	f.renews(0)
	f.wantBalance(c, 155_000)
	f.booksBalance()
}

// TestNothingToRenew: the subscriptions, plans and accounts for which
// nothing is bought although it was turned on; it stays on as long as there
// is a subscription.
func TestNothingToRenew(t *testing.T) {
	f := newFixture(t, false)
	f.users.AddLifecycleHook(f.subs)
	f.users.AddLifecycleHook(f.purse)
	archived, hidden := f.newPlan("archived", 30, 30_000), f.newPlan("hidden", 30, 30_000)
	newOne := func(plan *plans.Plan) *authctx.Principal {
		p := f.subscriber(plan, time.Hour, 90_000)
		f.agree(p, plan, 30_000)
		return p
	}
	subID := func(p *authctx.Principal) uuid.UUID {
		sub, err := f.subs.Current(f.ctx, p.UserID)
		if err != nil {
			t.Fatal(err)
		}
		return sub.ID
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	suspended, ending, noPlan, noSale, blocked, deleted, turnedOff := newOne(f.plan), newOne(f.plan), newOne(archived), newOne(hidden),
		newOne(f.plan), newOne(f.plan), newOne(f.plan)
	_, err := f.subs.Suspend(f.ctx, f.boss, subID(suspended), "abuse")
	check(err)
	_, err = f.subs.Cancel(f.ctx, f.boss, subID(ending), true, "")
	check(err)
	_, err = f.plans.Update(f.ctx, f.boss, archived.ID, plans.Fields{Status: ptr(plans.StatusArchived)})
	check(err)
	_, err = f.plans.Update(f.ctx, f.boss, hidden.ID, plans.Fields{Public: ptr(false)})
	check(err)
	f.block(blocked, true)
	check(f.users.AdminDelete(f.ctx, f.boss, deleted.UserID))
	_, err = f.svc.SetAutoRenew(f.ctx, turnedOff, false, uuid.Nil, 0, 0)
	check(err)

	f.renews(0)
	for name, p := range map[string]*authctx.Principal{"suspended": suspended, "ending": ending, "archived": noPlan, "hidden": noSale,
		"blocked": blocked, "deleted": deleted} {
		a, err := f.svc.UserAutoRenew(f.ctx, f.boss, p.UserID)
		if err != nil || a.Status != payments.AutoRenewUnavailable || a.Enabled != (p != deleted) || a.RenewsAt != nil {
			t.Errorf("%s: %+v %v", name, a, err)
		}
		if n := f.num(walletPayments, p.UserID); n != 0 {
			t.Errorf("%s: bought %d terms", name, n)
		}
	}
	f.state(turnedOff, payments.AutoRenewOff)
	f.wantBalance(turnedOff, 90_000)

	// Once the reason is gone, it renews.
	_, err = f.subs.Reactivate(f.ctx, f.boss, subID(suspended))
	check(err)
	_, err = f.subs.WithdrawCancellation(f.ctx, f.boss, subID(ending))
	check(err)
	f.block(blocked, false)
	f.renews(3)
	f.booksBalance()
}

// TestShortTermsRenewInTheirLastQuarter: the rule in SQL and in Go is one.
func TestShortTermsRenewInTheirLastQuarter(t *testing.T) {
	f := newFixture(t, false)
	for days, lead := range map[int]time.Duration{1: 6 * time.Hour, 3: 18 * time.Hour, 4: 24 * time.Hour} {
		plan := f.newPlan(fmt.Sprintf("d-%d", days), days, 1_000)
		c := f.subscriber(plan, lead+time.Minute, 10_000)
		f.agree(c, plan, 1_000)
		if a := f.state(c, payments.AutoRenewScheduled); !a.RenewsAt.Equal(f.endsAt(c).Add(-lead)) {
			t.Fatalf("%d days: %+v", days, a)
		}
		f.renews(0)
		f.endIn(c, lead-time.Second)
		before := f.endsAt(c)
		f.renews(1)
		f.renews(0)
		if !f.endsAt(c).Equal(before.Add(time.Duration(days) * 24 * time.Hour)) {
			t.Fatalf("%d days: ends at %s, before %s", days, f.endsAt(c), before)
		}
		f.wantBalance(c, 9_000)
	}
}

// TestConcurrentRenewals: several workers, and purchases by hand at the same
// moment, never charge one term twice.
func TestConcurrentRenewals(t *testing.T) {
	f := newFixture(t, false)
	var all []*authctx.Principal
	for range 4 {
		c := f.subscriber(f.plan, time.Hour, 200_000)
		f.agree(c, f.plan, 30_000)
		all = append(all, c)
	}
	run := func(fns ...func() error) {
		t.Helper()
		errs := make([]error, len(fns))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, fn := range fns {
			wg.Add(1)
			go func() { defer wg.Done(); <-start; errs[i] = fn() }()
		}
		close(start)
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	renew := func() error { _, err := f.svc.RenewDue(f.ctx); return err }
	run(renew, renew, renew, renew)
	for _, c := range all {
		f.wantBalance(c, 170_000)
	}

	// By hand at the same time: one term by hand, and one automatically
	// only if it came first.
	for _, c := range all {
		f.endIn(c, time.Hour)
	}
	before := map[uuid.UUID]time.Time{}
	fns := []func() error{renew, renew}
	for _, c := range all {
		before[c.UserID] = f.endsAt(c)
		fns = append(fns, func() error { _, err := f.svc.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil); return err })
	}
	run(fns...)
	for _, c := range all {
		auto := f.num(`SELECT count(*) FROM customer_wallet_transactions WHERE user_id = $1 AND kind = 'purchase' AND actor_id IS NULL`, c.UserID)
		byHand := f.num(`SELECT count(*) FROM customer_wallet_transactions WHERE user_id = $1 AND kind = 'purchase' AND actor_id IS NOT NULL`, c.UserID)
		if byHand != 1 || auto < 1 || auto > 2 {
			t.Fatalf("%d automatic, %d by hand", auto, byHand)
		}
		terms := auto + byHand - 1 // since before
		if !f.endsAt(c).Equal(before[c.UserID].Add(time.Duration(terms) * 30 * 24 * time.Hour)) {
			t.Fatalf("%d terms paid, but it ends at %s", terms, f.endsAt(c))
		}
		f.wantBalance(c, 200_000-(auto+byHand)*30_000)
	}
	// With money for one term, exactly one is bought.
	c := f.subscriber(f.plan, time.Hour, 30_000)
	f.agree(c, f.plan, 30_000)
	run(renew, renew, func() error {
		if _, err := f.svc.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil); err != nil && !errors.Is(err, payments.ErrInsufficientBalance) {
			return err
		}
		return nil
	})
	f.wantBalance(c, 0)
	if n := f.num(walletPayments, c.UserID); n != 1 {
		t.Fatalf("%d terms", n)
	}
	f.booksBalance()
}

// TestOneFailureDoesNotStopTheOthers: the database refuses one customer's
// extension after the debit; everything of theirs rolls back, the others
// renew, and the run reports it.
func TestOneFailureDoesNotStopTheOthers(t *testing.T) {
	f := newFixture(t, false)
	f.svc.SetRenewalPage(1) // the failure is on a page of its own
	first, bad, last := f.subscriber(f.plan, time.Hour, 50_000), f.subscriber(f.plan, 2*time.Hour, 50_000), f.subscriber(f.plan, 3*time.Hour, 50_000)
	poor := f.subscriber(f.plan, 90*time.Minute, 1_000)
	for _, p := range []*authctx.Principal{first, bad, last, poor} {
		f.agree(p, f.plan, 30_000)
	}
	owner := dbtest.OwnerPool(t, f.dsn)
	for _, q := range []string{
		`CREATE FUNCTION refuse_one() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF NEW.user_id = '` + bad.UserID.String() + `' AND NEW.ends_at > OLD.ends_at THEN RAISE EXCEPTION 'refused by the test'; END IF;
			RETURN NEW; END $$`,
		`CREATE TRIGGER refuse_one BEFORE UPDATE ON subscriptions FOR EACH ROW EXECUTE FUNCTION refuse_one()`,
	} {
		if _, err := owner.Exec(f.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	before := f.endsAt(bad)
	n, err := f.svc.RenewDue(f.ctx)
	if err == nil || n != 2 || !strings.Contains(err.Error(), "1 automatic renewals failed") || strings.Contains(err.Error(), "@") {
		t.Fatalf("renewed %d: %v", n, err)
	}
	f.wantBalance(first, 20_000)
	f.wantBalance(last, 20_000)
	f.wantBalance(bad, 50_000)
	f.wantBalance(poor, 1_000)
	if !f.endsAt(bad).Equal(before) {
		t.Fatal("extended without a payment")
	}
	for _, table := range []string{"invoices", "payments", "transactions", "notifications"} {
		where := ` WHERE user_id = $1`
		if table == "notifications" {
			where += ` AND template = 'subscription_renewed'`
		}
		if n := f.num(`SELECT count(*) FROM `+table+where, bad.UserID); n != 0 {
			t.Errorf("%s: %d rows of a purchase that failed", table, n)
		}
	}
	if _, err := owner.Exec(f.ctx, `DROP TRIGGER refuse_one ON subscriptions`); err != nil {
		t.Fatal(err)
	}
	f.renews(1) // the next run makes it good
	f.wantBalance(bad, 20_000)
	f.booksBalance()

	stopped, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := f.svc.RenewDue(stopped); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopping: %v", err)
	}
}

// TestRemindersOfRenewals: who is told what before the end (ADR-0055), once
// per window.
func TestRemindersOfRenewals(t *testing.T) {
	f := newFixture(t, false)
	dear := f.newPlan("dear", 30, 30_000)
	on := func(plan *plans.Plan, endsIn time.Duration, balance int64) *authctx.Principal {
		p := f.subscriber(plan, endsIn, balance)
		f.agree(p, plan, 30_000)
		return p
	}
	const day = 24 * time.Hour
	ready, poor, asked := on(f.plan, 3*day, 30_000), on(f.plan, 3*day, 10_000), on(dear, 3*day, 90_000)
	stuck, off, far := on(f.plan, 3*day, 30_000), f.subscriber(f.plan, 3*day, 30_000), on(f.plan, 9*day, 0)
	ending := on(f.plan, 3*day, 0)
	f.setPrice(dear, 50_000)
	f.block(stuck, true) // cannot renew: the ordinary reminder
	f.exec(`UPDATE subscriptions SET cancel_at_period_end = true WHERE user_id = $1`, ending.UserID)

	queue := func(want int) {
		t.Helper()
		if n, err := notifications.QueueReminders(f.ctx, f.pool, f.svc.Renewals); err != nil || n != want {
			t.Fatalf("queued %d, want %d (%v)", n, want, err)
		}
	}
	sent := func(p *authctx.Principal) string {
		t.Helper()
		rows, err := f.pool.Query(f.ctx, `SELECT template || right(dedup_key, 3) FROM notifications
			WHERE user_id = $1 AND template <> 'wallet_topped_up' ORDER BY id`, p.UserID)
		if err != nil {
			t.Fatal(err)
		}
		list, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(list, " ")
	}
	wantSent := func(p *authctx.Principal, want string) {
		t.Helper()
		if got := sent(p); got != want {
			t.Fatalf("sent %q, want %q", got, want)
		}
	}
	queue(4)
	queue(0)
	for want, p := range map[string]*authctx.Principal{"renewal_needs_money:7d": poor, "renewal_needs_agreement:7d": asked} {
		wantSent(p, want)
	}
	wantSent(stuck, "subscription_expiring:7d")
	wantSent(off, "subscription_expiring:7d")
	for _, p := range []*authctx.Principal{ready, far, ending} {
		wantSent(p, "")
	}
	ends := f.endsAt(poor).UTC().Format(time.RFC3339)
	if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND data = jsonb_build_object('plan_name', 'Monthly', 'missing_minor', '20000',
		'currency', 'BDT', 'ends_at', $2::text)`, poor.UserID, ends); n != 1 {
		t.Fatal("the message does not say how much is missing")
	}
	if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND data->>'amount_minor' = '50000' AND data->>'plan_name' = 'Plan dear'`, asked.UserID); n != 1 {
		t.Fatal("the message does not say the price")
	}

	// The money came, the other agreed: nothing more. What waits for
	// something else is told so, also in the same window.
	f.fund(poor, 20_000)
	f.agree(asked, dear, 50_000)
	queue(0)
	f.setPrice(f.plan, 31_000)
	queue(2) // ready and poor
	wantSent(ready, "renewal_needs_agreement:7d")
	wantSent(poor, "renewal_needs_money:7d renewal_needs_agreement:7d")

	// The last day, still short: once more, although the renewal is overdue.
	f.agree(poor, f.plan, 31_000)
	f.exec(`UPDATE subscriptions SET ends_at = now() + interval '2 hours' WHERE user_id = $1`, poor.UserID)
	f.renews(0)
	queue(1)
	queue(0)
	if got := sent(poor); !strings.HasSuffix(got, "renewal_needs_money:1d") {
		t.Fatalf("sent %q", got)
	}
	// Renewed: the end is far away and nothing is due.
	f.fund(poor, 1_000)
	f.renews(1)
	queue(0)
	if sub, err := f.subs.Current(f.ctx, poor.UserID); err != nil || sub.Status != subscriptions.StatusActive {
		t.Fatalf("%+v %v", sub, err)
	}
}

// TestPurchaseFromAnOldPage: the customer read the end of the subscription,
// the automatic renewal moved it, and then they press the button.
func TestPurchaseFromAnOldPage(t *testing.T) {
	f := newFixture(t, false)
	reg := prometheus.NewRegistry()
	var err error
	if f.svc, err = payments.NewService(f.pool, nil, f.subs, f.users, f.purse, allow{}, logger.Discard(), reg); err != nil {
		t.Fatal(err)
	}
	c := f.subscriber(f.plan, time.Hour, 200_000)
	f.agree(c, f.plan, 30_000)
	seen := f.endsAt(c)
	buy := func(p *authctx.Principal, end *time.Time) error {
		_, err := f.svc.PayWithWallet(f.ctx, p, f.plan.ID, 30_000, end)
		return err
	}
	f.renews(1)
	wantErr(t, "the end before the renewal", buy(c, &seen), payments.ErrSubscriptionChanged)
	f.wantBalance(c, 170_000)
	if n := f.num(`SELECT count(*) FROM invoices WHERE user_id = $1`, c.UserID); n != 1 {
		t.Fatalf("%d invoices", n)
	}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(`
		# HELP routevpn_wallet_purchases_total Purchases with a customer's wallet by outcome (succeeded, insufficient_balance, price_changed, refused: the plan, its price or the subscription does not allow it, error).
		# TYPE routevpn_wallet_purchases_total counter
		routevpn_wallet_purchases_total{outcome="refused"} 1
	`), "routevpn_wallet_purchases_total"); err != nil {
		t.Fatal(err)
	}
	// With the end of now it is bought; from the same page not again.
	now := f.endsAt(c)
	if err := buy(c, &now); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "the same page again", buy(c, &now), payments.ErrSubscriptionChanged)
	f.wantBalance(c, 140_000)
	// Without it, as before.
	if err := buy(c, nil); err != nil {
		t.Fatal(err)
	}
	none := f.customer()
	f.fund(none, 50_000)
	wantErr(t, "no subscription any more", buy(none, &now), payments.ErrSubscriptionChanged)
	f.wantBalance(none, 50_000)

	// At the same moment: one of the two buys the term, whichever is first.
	for range 5 {
		both := f.subscriber(f.plan, time.Hour, 90_000)
		f.agree(both, f.plan, 30_000)
		end := f.endsAt(both)
		var wg sync.WaitGroup
		var renewErr, buyErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, renewErr = f.svc.RenewDue(f.ctx) }()
		go func() { defer wg.Done(); buyErr = buy(both, &end) }()
		wg.Wait()
		if renewErr != nil || (buyErr != nil && !errors.Is(buyErr, payments.ErrSubscriptionChanged)) {
			t.Fatalf("renewal: %v, purchase: %v", renewErr, buyErr)
		}
		f.wantBalance(both, 60_000)
	}
	f.booksBalance()
}

// TestReminderWhenTheRenewalKeepsFailing: nothing is missing for an hour,
// but the term was not bought: the customer is told that it ends. Money that
// arrived on the last day only has to wait for the next run.
func TestReminderWhenTheRenewalKeepsFailing(t *testing.T) {
	f := newFixture(t, false)
	c := f.subscriber(f.plan, 23*time.Hour+time.Minute, 30_000)
	f.agree(c, f.plan, 30_000)
	queue := func(want int) {
		t.Helper()
		if n, err := notifications.QueueReminders(f.ctx, f.pool, f.svc.Renewals); err != nil || n != want {
			t.Fatalf("queued %d, want %d (%v)", n, want, err)
		}
	}
	queue(0) // 59 minutes late: it may still be on its way
	owner := dbtest.OwnerPool(t, f.dsn)
	for _, q := range []string{
		`CREATE FUNCTION refuse_all() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused by the test'; END $$`,
		`CREATE TRIGGER refuse_all BEFORE INSERT ON invoices FOR EACH ROW EXECUTE FUNCTION refuse_all()`,
	} {
		if _, err := owner.Exec(f.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	f.endIn(c, 23*time.Hour-time.Minute)
	if _, err := f.svc.RenewDue(f.ctx); err == nil {
		t.Fatal("the renewal did not fail")
	}
	f.state(c, payments.AutoRenewScheduled)
	queue(0) // the money came just now
	for _, table := range []string{"customer_wallets", "wallet_auto_renewals"} {
		if _, err := owner.Exec(f.ctx, `ALTER TABLE `+table+` DISABLE TRIGGER `+table+`_set_updated_at`); err != nil {
			t.Fatal(err)
		}
		queue(0)
		if _, err := owner.Exec(f.ctx, `UPDATE `+table+` SET updated_at = now() - interval '61 minutes' WHERE user_id = $1`, c.UserID); err != nil {
			t.Fatal(err)
		}
	}
	queue(1)
	queue(0)
	if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'subscription_expiring' AND dedup_key LIKE '%:1d'`, c.UserID); n != 1 {
		t.Fatalf("%d ordinary reminders", n)
	}
}

// TestPendingTopups: money that waits for approval is shown and told, but
// buys nothing.
func TestPendingTopups(t *testing.T) {
	f := newFixture(t, false)
	f.exec(`UPDATE wallet_settings SET bkash_number = '01712345678'`)
	submit := func(p *authctx.Principal, amount int64) *wallet.Topup {
		t.Helper()
		top, err := f.purse.Submit(f.ctx, p, wallet.MethodBkash, amount, "T"+strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", ""))[:12])
		if err != nil {
			t.Fatal(err)
		}
		return top
	}
	lonely := f.customer()
	submit(lonely, 5_000)
	if a := f.state(lonely, payments.AutoRenewUnavailable); a.PendingMinor != 5_000 {
		t.Fatalf("without a subscription: %+v", a)
	}
	none, part, all := f.subscriber(f.plan, time.Hour, 0), f.subscriber(f.plan, time.Hour, 10_000), f.subscriber(f.plan, time.Hour, 10_000)
	for _, p := range []*authctx.Principal{none, part, all} {
		f.agree(p, f.plan, 30_000)
	}
	submit(part, 5_000)
	submit(all, 5_000)
	enough := submit(all, 15_000)
	if _, err := f.purse.Reject(f.ctx, f.boss, submit(none, 30_000).ID, "No such payment"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []struct {
		p                *authctx.Principal
		missing, pending int64
	}{{none, 30_000, 0}, {part, 20_000, 5_000}, {all, 20_000, 20_000}} {
		if a := f.state(w.p, payments.AutoRenewNeedsMoney); a.MissingMinor != w.missing || a.PendingMinor != w.pending {
			t.Fatalf("%+v, want %d missing, %d pending", a, w.missing, w.pending)
		}
	}
	f.renews(0)
	if n, err := notifications.QueueReminders(f.ctx, f.pool, f.svc.Renewals); err != nil || n != 3 {
		t.Fatalf("queued %d (%v)", n, err)
	}
	for p, want := range map[*authctx.Principal]string{none: "none", part: "5000", all: "20000"} {
		if n := f.num(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'renewal_needs_money'
			AND COALESCE(data->>'pending_minor', 'none') = $2`, p.UserID, want); n != 1 {
			t.Fatalf("no message with pending_minor %s", want)
		}
	}
	if _, err := f.purse.Approve(f.ctx, f.boss, enough.ID); err != nil {
		t.Fatal(err)
	}
	if a := f.state(all, payments.AutoRenewNeedsMoney); a.MissingMinor != 5_000 || a.PendingMinor != 5_000 {
		t.Fatalf("after one approval: %+v", a)
	}
	f.booksBalance()
}
