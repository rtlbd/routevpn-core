package wallet_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/billing"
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

// limiter allows everything until it is told to refuse.
type limiter struct{ err error }

func (l *limiter) Hit(context.Context, ratelimit.Rule, string) (ratelimit.Decision, error) {
	return ratelimit.Decision{Allowed: l.err == nil}, l.err
}

// reauther accepts the password "right" with the code "123456".
type reauther struct{ asked atomic.Int64 }

func (r *reauther) Reauthenticate(_ context.Context, _ *authctx.Principal, re auth.Reauth) error {
	r.asked.Add(1)
	if re.Password != "right" {
		return auth.ErrInvalidCredentials
	}
	if re.Code != "123456" {
		return auth.ErrInvalidMFACode
	}
	return nil
}

func (r *reauther) LockLiveSession(ctx context.Context, tx pgx.Tx, p *authctx.Principal) error {
	_, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
	return err
}

func right() auth.Reauth { return auth.Reauth{Password: "right", Code: "123456"} }

func ptr[T any](v T) *T { return &v }

type fixture struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	limiter *limiter
	reauth  *reauther
	users   *users.Service
	subs    *subscriptions.Service
	plans   *plans.Service
	svc     *wallet.Service
	pay     *payments.Service
	boss    *authctx.Principal
	plan    *plans.Plan
}

// newFixture connects as the application role (least privilege), as the
// services do in production, unless a pool is given.
func newFixture(t *testing.T, pools ...*pgxpool.Pool) *fixture {
	t.Helper()
	var pool *pgxpool.Pool
	if len(pools) > 0 {
		pool = pools[0]
	} else {
		pool, _ = dbtest.NewMigratedPool(t)
	}
	f := &fixture{t: t, ctx: context.Background(), pool: pool, limiter: &limiter{}, reauth: &reauther{}}
	rbac := admin.Repository{}
	f.users = users.NewService(pool, rbac, auth.Repository{}, rbac)
	f.subs = subscriptions.NewService(pool, f.users, logger.Discard(), nil)
	f.plans = plans.NewService(pool)
	var err error
	if f.svc, err = wallet.NewService(wallet.Config{Pool: pool, Manager: f.users, Limiter: f.limiter,
		ManualPaymentExists: payments.ManualReferenceUsed, Registerer: prometheus.NewRegistry()}); err != nil {
		t.Fatal(err)
	}
	f.svc.WithReauth(f.reauth)
	if f.pay, err = payments.NewService(pool, nil, f.subs, f.users, f.svc, f.limiter, logger.Discard(), nil); err != nil {
		t.Fatal(err)
	}
	f.users.AddLifecycleHook(f.subs)
	f.users.AddLifecycleHook(f.svc)
	f.boss = f.staff(admin.RoleSuperadmin)
	f.plan = f.newPlan("monthly", 30_000)
	return f
}

func (f *fixture) newPlan(code string, price int64) *plans.Plan {
	f.t.Helper()
	p, err := f.plans.Create(f.ctx, f.boss, code, plans.Fields{Name: ptr("Plan " + code), DurationDays: ptr(30), DeviceLimit: ptr(3),
		Prices: &[]plans.Price{{Currency: "BDT", AmountMinor: price}}})
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) customer() *authctx.Principal {
	f.t.Helper()
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(f.ctx, f.pool, u.ID); err != nil {
		f.t.Fatal(err)
	}
	return &authctx.Principal{UserID: u.ID}
}

func (f *fixture) staff(role string) *authctx.Principal {
	f.t.Helper()
	p := f.customer()
	if err := (admin.Repository{}).GrantRole(f.ctx, f.pool, p.UserID, role, nil); err != nil {
		f.t.Fatal(err)
	}
	p.Permissions, _ = admin.Repository{}.UserPermissions(f.ctx, f.pool, p.UserID)
	return p
}

func (f *fixture) offer() {
	f.t.Helper()
	if _, err := f.setNumbers(f.boss, ptr("01712345678"), ptr("01898765432")); err != nil {
		f.t.Fatal(err)
	}
}

// setNumbers reads the settings and saves them with other numbers.
func (f *fixture) setNumbers(p *authctx.Principal, bkash, nagad *string) (*wallet.Settings, error) {
	f.t.Helper()
	old, err := f.svc.Settings(f.ctx, f.boss)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.svc.SetSettings(f.ctx, p, wallet.NewSettings{BkashNumber: bkash, NagadNumber: nagad, UpdatedAt: old.UpdatedAt}, right())
}

func (f *fixture) submit(p *authctx.Principal, amount int64, ref string) *wallet.Topup {
	f.t.Helper()
	t, err := f.svc.Submit(f.ctx, p, wallet.MethodBkash, amount, ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

// fund adds money the way staff do.
func (f *fixture) fund(p *authctx.Principal, amount int64) {
	f.t.Helper()
	if _, err := f.svc.TopUp(f.ctx, f.boss, p.UserID, wallet.MethodCash, amount, "R-"+uuid.NewString()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) balance(p *authctx.Principal, want int64) {
	f.t.Helper()
	got, err := f.svc.UserWallet(f.ctx, f.boss, p.UserID)
	if err != nil || got != want {
		f.t.Fatalf("balance %d, want %d (%v)", got, want, err)
	}
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// booksBalance checks the wallets and the money ledger.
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

func wantInvalid(t *testing.T, what string, err error, field string) {
	t.Helper()
	var ve *users.ValidationError
	if !errors.As(err, &ve) || ve.Fields[0].Field != field {
		t.Fatalf("%s: got %v, want a validation error of %s", what, err, field)
	}
}

// parallel runs fn n times at once and returns the errors.
func parallel(n int, fn func(i int) error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = fn(i)
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// onlyOK counts successes; every failure must be one of allowed.
func onlyOK(t *testing.T, errs []error, allowed ...error) int {
	t.Helper()
	ok := 0
next:
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		for _, a := range allowed {
			if errors.Is(err, a) {
				continue next
			}
		}
		t.Fatalf("unexpected error: %v", err)
	}
	return ok
}

func TestWalletCurrencyIsShared(t *testing.T) {
	if payments.WalletCurrency != wallet.Currency {
		t.Fatal("payments and wallet disagree on the currency")
	}
	if _, err := wallet.NewService(wallet.Config{}); err == nil {
		t.Fatal("an incomplete configuration was accepted")
	}
}

func TestSubmitValidatesAndApproveCreditsOnce(t *testing.T) {
	f := newFixture(t)
	c := f.customer()
	_, err := f.svc.Submit(f.ctx, c, "bkash", 50_000, "ABC123XYZ9")
	wantErr(t, "no number set", err, wallet.ErrMethodUnavailable)
	f.offer()

	for _, amount := range []int64{-100, 0, 900, 1_050, 1_000_100} {
		_, err := f.svc.Submit(f.ctx, c, "bkash", amount, "ABC123XYZ9")
		wantInvalid(t, fmt.Sprint("amount ", amount), err, "amount_minor")
	}
	for _, ref := range []string{"", "AB12", "ABC-12", "TrxID: ABC12", "এবিসি১২৩৪", strings.Repeat("A", 41)} {
		_, err := f.svc.Submit(f.ctx, c, "nagad", 50_000, ref)
		wantInvalid(t, "reference "+ref, err, "reference")
	}
	for _, m := range []string{"", "cash", "bank", "rocket"} {
		_, err := f.svc.Submit(f.ctx, c, m, 50_000, "ABC123XYZ9")
		wantInvalid(t, "method "+m, err, "method")
	}
	f.submit(f.customer(), wallet.MinTopup, "MINIMUM1")
	f.submit(f.customer(), wallet.MaxTopup, "MAXIMUM1")

	top := f.submit(c, 50_000, " abc 123\txyz9 ")
	if top.Reference != "ABC123XYZ9" || top.Status != wallet.StatusPending || top.DecidedAt != nil || top.Currency != "BDT" {
		t.Fatalf("submitted: %+v", top)
	}
	f.balance(c, 0)
	_, err = f.svc.Submit(f.ctx, c, "bkash", 60_000, "ABC123XYZ9")
	wantErr(t, "the same reference again", err, wallet.ErrAlreadySubmitted)

	got, err := f.svc.Approve(f.ctx, f.boss, top.ID)
	if err != nil || got.Status != wallet.StatusApproved || got.BalanceMinor != 50_000 || *got.DecidedBy != f.boss.UserID || got.RecordedBy != nil {
		t.Fatalf("approve: %+v %v", got, err)
	}
	_, err = f.svc.Approve(f.ctx, f.boss, top.ID)
	wantErr(t, "approve again", err, wallet.ErrInvalidState)
	_, err = f.svc.Reject(f.ctx, f.boss, top.ID, "late")
	wantErr(t, "reject an approved one", err, wallet.ErrInvalidState)
	_, err = f.svc.Cancel(f.ctx, c, top.ID)
	wantErr(t, "cancel an approved one", err, wallet.ErrInvalidState)
	_, err = f.svc.Approve(f.ctx, f.boss, uuid.New())
	wantErr(t, "approve an unknown one", err, wallet.ErrNotFound)
	f.balance(c, 50_000)

	// Once credited, nobody can submit it again.
	_, err = f.svc.Submit(f.ctx, f.customer(), "bkash", 50_000, "abc123xyz9")
	wantErr(t, "a credited reference", err, wallet.ErrAlreadySubmitted)

	if n := f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'wallet_topped_up'
		AND data = '{"amount_minor":"50000","currency":"BDT","balance_minor":"50000"}'::jsonb`, c.UserID); n != 1 {
		t.Fatalf("%d notices", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.wallet_topup_approved' AND target_id = $1 AND actor_id = $2
		AND metadata->>'reference' = 'ABC123XYZ9'`, top.ID.String(), f.boss.UserID); n != 1 {
		t.Fatalf("%d audit records", n)
	}
	rows, err := f.svc.Transactions(f.ctx, c, 0, 0)
	if err != nil || len(rows) != 1 || rows[0].Kind != wallet.KindTopup || *rows[0].Method != "bkash" || rows[0].BalanceAfter != 50_000 {
		t.Fatalf("ledger: %+v %v", rows, err)
	}
	f.booksBalance()
}

// TestReferenceBelongsToOneTopup: a transaction ID is submitted once,
// whoever submits it, until the top-up that has it is rejected or
// cancelled.
func TestReferenceBelongsToOneTopup(t *testing.T) {
	f := newFixture(t)
	f.offer()
	a, b := f.customer(), f.customer()
	refused := func(what string) {
		t.Helper()
		for _, method := range []string{wallet.MethodBkash, wallet.MethodNagad} {
			for _, ref := range []string{"SHARED1234", "shared1234", " Shared 12 34 "} {
				_, err := f.svc.Submit(f.ctx, b, method, 50_000, ref)
				wantErr(t, fmt.Sprintf("%s: %s %q", what, method, ref), err, wallet.ErrAlreadySubmitted)
			}
		}
		for _, method := range []string{"bkash", "nagad", "bank", "cash"} {
			_, err := f.svc.TopUp(f.ctx, f.boss, b.UserID, method, 50_000, "shared 1234")
			wantErr(t, what+": recorded by staff, "+method, err, wallet.ErrAlreadySubmitted)
		}
	}
	// a submits b's transaction ID before b does. Staff reject it, and b
	// can submit it.
	stolen := f.submit(a, 50_000, "SHARED1234")
	refused("pending")
	reason := strings.Repeat("ক", 200)
	_, err := f.svc.Reject(f.ctx, f.boss, stolen.ID, reason+"ক")
	wantInvalid(t, "a reason too long", err, "reason")
	_, err = f.svc.Reject(f.ctx, f.boss, stolen.ID, " ")
	wantInvalid(t, "no reason", err, "reason")
	r, err := f.svc.Reject(f.ctx, f.boss, stolen.ID, reason)
	if err != nil || r.Status != wallet.StatusRejected || *r.RejectReason != reason {
		t.Fatalf("reject: %+v %v", r, err)
	}
	if n := f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'wallet_topup_rejected' AND data->>'reason' = $2`,
		a.UserID, reason); n != 1 {
		t.Fatal("the customer was not told the whole reason")
	}
	// A cancelled one frees it too.
	first := f.submit(b, 50_000, "shared1234")
	if _, err := f.svc.Cancel(f.ctx, b, first.ID); err != nil {
		t.Fatal(err)
	}
	mine := f.submit(b, 50_000, "shared1234")
	if _, err := f.svc.Approve(f.ctx, f.boss, mine.ID); err != nil {
		t.Fatal(err)
	}
	refused("approved")
	_, err = f.svc.Submit(f.ctx, a, wallet.MethodNagad, 50_000, "SHARED1234")
	wantErr(t, "the first customer again", err, wallet.ErrAlreadySubmitted)
	f.balance(a, 0)
	f.balance(b, 50_000)
	f.booksBalance()
}

func TestConcurrentSubmissionsOfOneReference(t *testing.T) {
	f := newFixture(t)
	f.offer()
	who := []*authctx.Principal{f.customer(), f.customer(), f.customer(), f.customer()}
	for i := range wallet.MaxPending {
		ref := fmt.Sprintf("SAME%06d", i)
		errs := parallel(len(who), func(k int) error {
			_, err := f.svc.Submit(f.ctx, who[k], []string{wallet.MethodBkash, wallet.MethodNagad}[k%2], 1_000, ref)
			return err
		})
		if n := onlyOK(t, errs, wallet.ErrAlreadySubmitted); n != 1 {
			t.Fatalf("%s was submitted %d times", ref, n)
		}
	}
}

func TestConcurrentApprovalsCreditOnce(t *testing.T) {
	f := newFixture(t)
	f.offer()
	c := f.customer()
	top := f.submit(c, 50_000, "ONCE123456")
	errs := parallel(8, func(int) error { _, err := f.svc.Approve(f.ctx, f.boss, top.ID); return err })
	if n := onlyOK(t, errs, wallet.ErrInvalidState); n != 1 {
		t.Fatalf("approved %d times", n)
	}
	f.balance(c, 50_000)

	// Cancelling and approving at the same time: one of them wins, and the
	// balance says which.
	want := int64(50_000)
	for i := range 6 {
		top := f.submit(c, 1_000, fmt.Sprintf("RACE%06d", i))
		errs := parallel(2, func(k int) error {
			if k == 0 {
				_, err := f.svc.Cancel(f.ctx, c, top.ID)
				return err
			}
			_, err := f.svc.Approve(f.ctx, f.boss, top.ID)
			return err
		})
		if n := onlyOK(t, errs, wallet.ErrInvalidState); n != 1 {
			t.Fatalf("%d decisions: %v", n, errs)
		}
		if errs[1] == nil {
			want += 1_000
		}
		f.balance(c, want)
	}
	f.booksBalance()
}

func TestPendingLimitAndRateLimit(t *testing.T) {
	f := newFixture(t)
	f.offer()
	c := f.customer()
	errs := parallel(8, func(i int) error {
		_, err := f.svc.Submit(f.ctx, c, "bkash", 1_000, fmt.Sprintf("PEND%06d", i))
		return err
	})
	if n := onlyOK(t, errs, wallet.ErrTooManyPending); n != wallet.MaxPending {
		t.Fatalf("%d pending", n)
	}
	list, err := f.svc.Topups(f.ctx, c, "pending", uuid.Nil, 2)
	if err != nil || len(list) != 2 {
		t.Fatalf("first page: %+v %v", list, err)
	}
	if rest, err := f.svc.Topups(f.ctx, c, "", list[1].ID, 10); err != nil || len(rest) != 1 {
		t.Fatalf("second page: %+v %v", rest, err)
	}
	// Withdrawing one makes room, for the owner only.
	_, err = f.svc.Cancel(f.ctx, f.customer(), list[0].ID)
	wantErr(t, "cancel another customer's", err, wallet.ErrNotFound)
	if got, err := f.svc.Cancel(f.ctx, c, list[0].ID); err != nil || got.Status != wallet.StatusCancelled || got.DecidedBy != nil {
		t.Fatalf("cancel: %+v %v", got, err)
	}
	f.submit(c, 1_000, "ROOM123456")

	d := f.customer()
	f.limiter.err = ratelimit.ErrUnavailable
	_, err = f.svc.Submit(f.ctx, d, "bkash", 1_000, "LIMIT12345")
	wantErr(t, "limiter down", err, ratelimit.ErrUnavailable)
	_, err = f.pay.PayWithWallet(f.ctx, d, f.plan.ID, 30_000, nil)
	wantErr(t, "limiter down", err, ratelimit.ErrUnavailable)
	f.limiter.err = nil

	if _, err := f.pool.Exec(f.ctx, `UPDATE users SET status = 'suspended', suspended_at = now(), suspended_reason = 'x' WHERE id = $1`, d.UserID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Submit(f.ctx, d, "bkash", 1_000, "SUSPEND123")
	wantErr(t, "suspended account", err, wallet.ErrAccountInactive)
	_, err = f.pay.PayWithWallet(f.ctx, d, f.plan.ID, 30_000, nil)
	wantErr(t, "suspended account", err, payments.ErrAccountInactive)
}

func TestBalanceLimitAndAdjustments(t *testing.T) {
	f := newFixture(t)
	f.offer()
	c := f.customer()
	for range 4 {
		f.fund(c, wallet.MaxTopup)
	}
	f.fund(c, wallet.MaxTopup-1_000)
	top := f.submit(c, 1_100, "OVERCAP123")
	_, err := f.svc.Approve(f.ctx, f.boss, top.ID)
	wantErr(t, "approve over the limit", err, wallet.ErrLimitReached)
	_, err = f.svc.TopUp(f.ctx, f.boss, c.UserID, "bank", 1_100, "BANK 1")
	wantErr(t, "record over the limit", err, wallet.ErrLimitReached)
	_, err = f.svc.Adjust(f.ctx, f.boss, c.UserID, 1_001, "too much")
	wantErr(t, "adjust over the limit", err, wallet.ErrLimitReached)
	if n := f.count(`SELECT count(*) FROM wallet_topups WHERE status = 'pending' AND id = $1`, top.ID); n != 1 {
		t.Fatal("a refused approval changed the top-up")
	}
	f.fund(c, 1_000) // exactly the limit
	f.balance(c, wallet.MaxBalance)

	row, err := f.svc.Adjust(f.ctx, f.boss, c.UserID, -wallet.MaxBalance, "wrong account")
	if err != nil || row.Kind != wallet.KindAdjustment || row.BalanceAfter != 0 || row.Description != "Adjustment: wrong account" ||
		*row.ActorID != f.boss.UserID || row.ActorEmail == nil {
		t.Fatalf("adjust: %+v %v", row, err)
	}
	_, err = f.svc.Adjust(f.ctx, f.boss, c.UserID, -1, "below zero")
	wantErr(t, "adjust below zero", err, wallet.ErrInsufficientBalance)
	for _, n := range []int64{0, 1 << 62, -1 << 63} {
		_, err = f.svc.Adjust(f.ctx, f.boss, c.UserID, n, "x")
		wantInvalid(t, fmt.Sprint("adjust ", n), err, "amount_minor")
	}
	_, err = f.svc.Adjust(f.ctx, f.boss, c.UserID, 1, "")
	wantInvalid(t, "adjust without a reason", err, "reason")
	_, err = f.svc.Adjust(f.ctx, f.boss, uuid.New(), 1, "x")
	wantErr(t, "adjust an unknown account", err, users.ErrNotFound)
	f.balance(c, 0)
	f.booksBalance()
}

func TestStaffTopUpsAndManualPaymentsShareReferences(t *testing.T) {
	f := newFixture(t)
	f.offer()
	c := f.customer()
	got, err := f.svc.TopUp(f.ctx, f.boss, c.UserID, "bank", 50_000, "ft 12-34/a")
	if err != nil || got.Reference != "FT1234A" || got.Status != wallet.StatusApproved || got.BalanceMinor != 50_000 ||
		*got.RecordedBy != f.boss.UserID || *got.DecidedBy != f.boss.UserID {
		t.Fatalf("staff top-up: %+v %v", got, err)
	}
	_, err = f.svc.TopUp(f.ctx, f.boss, f.customer().UserID, "bank", 50_000, "FT12-34/A")
	wantErr(t, "the reference again", err, wallet.ErrAlreadySubmitted)
	_, err = f.svc.TopUp(f.ctx, f.boss, c.UserID, "bkash", 50_000, "FT-123")
	wantInvalid(t, "no TrxID", err, "reference")
	_, err = f.svc.TopUp(f.ctx, f.boss, c.UserID, "card", 50_000, "FT1234")
	wantInvalid(t, "unknown method", err, "method")
	_, err = f.svc.TopUp(f.ctx, f.boss, c.UserID, "cash", 1_050, "FT1234")
	wantInvalid(t, "with paisa", err, "amount_minor")
	_, err = f.svc.TopUp(f.ctx, f.boss, uuid.New(), "cash", 1_000, "FT1234")
	wantErr(t, "unknown account", err, users.ErrNotFound)

	// Credited to a wallet: no manual payment, however it is typed.
	for _, ref := range []string{"FT12-34/A", "ft 12-34 / a", "FT1234A"} {
		_, err = f.pay.RecordManual(f.ctx, f.boss, c.UserID, f.plan.ID, "BDT", ref, "")
		wantErr(t, "manual payment of "+ref, err, payments.ErrReferenceCredited)
	}
	// Used by a manual payment: no top-up.
	if _, err := f.pay.RecordManual(f.ctx, f.boss, c.UserID, f.plan.ID, "BDT", "trx 9kq 2zz", ""); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.TopUp(f.ctx, f.boss, c.UserID, "nagad", 50_000, "TRX9KQ2ZZ")
	wantErr(t, "top-up of a manual payment", err, wallet.ErrReferenceUsed)
	_, err = f.svc.Submit(f.ctx, c, "nagad", 50_000, "TRX9KQ2ZZ")
	wantErr(t, "submission of a manual payment", err, wallet.ErrReferenceUsed)
	// Submitted first, used by a manual payment meanwhile.
	top := f.submit(c, 50_000, "LATER12345")
	if _, err := f.pay.RecordManual(f.ctx, f.boss, c.UserID, f.plan.ID, "BDT", "later12345", ""); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Approve(f.ctx, f.boss, top.ID)
	wantErr(t, "approval of a manual payment", err, wallet.ErrReferenceUsed)

	// Both at once, for two customers: the money counts once.
	for i := range 6 {
		d, ref := f.customer(), fmt.Sprintf("BOTH%06d", i)
		top := f.submit(d, 50_000, ref)
		other := f.customer()
		errs := parallel(2, func(k int) error {
			if k == 0 {
				_, err := f.svc.Approve(f.ctx, f.boss, top.ID)
				return err
			}
			_, err := f.pay.RecordManual(f.ctx, f.boss, other.UserID, f.plan.ID, "BDT", strings.ToLower(ref), "")
			return err
		})
		if n := onlyOK(t, errs, wallet.ErrReferenceUsed, payments.ErrReferenceCredited); n != 1 {
			t.Fatalf("%s counted %d times: %v", ref, n, errs)
		}
	}
	f.booksBalance()
}

// variants are other ways to type or paste one TrxID.
var variants = map[string]func(ref string) string{
	"as it is":       func(ref string) string { return ref },
	"small letters":  strings.ToLower,
	"no-break space": func(ref string) string { return ref[:4] + "\u00a0" + ref[4:] },
	"narrow space":   func(ref string) string { return ref[:4] + "\u202f" + ref[4:] },
	"zero width":     func(ref string) string { return ref + "\u200b" },
	"left-to-right":  func(ref string) string { return ref + "\u200e" },
	"Bangla digit":   func(ref string) string { return strings.Replace(ref, "7", "৭", 1) },
	"dash":           func(ref string) string { return ref[:4] + "-" + ref[4:] },
	"prefix":         func(ref string) string { return "TrxID: " + ref },
	"Bangla prefix":  func(ref string) string { return "বিকাশ " + ref },
}

// TestOnePaymentHoweverItIsTyped: money of one reference is counted once,
// as a top-up or as a manual payment, whichever comes first.
func TestOnePaymentHoweverItIsTyped(t *testing.T) {
	f := newFixture(t)
	f.offer()
	a, b := f.customer(), f.customer()
	manual := func(p *authctx.Principal, ref string) error {
		_, err := f.pay.RecordManual(f.ctx, f.boss, p.UserID, f.plan.ID, "BDT", ref, "")
		return err
	}
	i := 0
	next := func() string { i++; return fmt.Sprintf("9KD7XY%04d", i) }
	for name, typed := range variants {
		// Credited to a wallet first.
		ref := next()
		if _, err := f.svc.TopUp(f.ctx, f.boss, a.UserID, wallet.MethodBkash, 1_000, ref); err != nil {
			t.Fatal(err)
		}
		wantErr(t, name+": manual payment after the top-up", manual(b, typed(ref)), payments.ErrReferenceCredited)
		_, err := f.svc.Submit(f.ctx, b, wallet.MethodNagad, 1_000, typed(ref))
		wantErr(t, name+": another top-up", err, wallet.ErrAlreadySubmitted)

		// The same, typed differently the first time.
		ref = next()
		got, err := f.svc.TopUp(f.ctx, f.boss, a.UserID, wallet.MethodCash, 1_000, typed(ref))
		if err != nil || got.Reference != ref {
			t.Fatalf("%s: stored %+v %v", name, got, err)
		}
		wantErr(t, name+": manual payment after it", manual(b, ref), payments.ErrReferenceCredited)

		// A manual payment first, typed differently.
		ref = next()
		if err := manual(b, typed(ref)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err = f.svc.TopUp(f.ctx, f.boss, a.UserID, wallet.MethodBkash, 1_000, ref)
		wantErr(t, name+": top-up after the manual payment", err, wallet.ErrReferenceUsed)
		_, err = f.svc.Submit(f.ctx, a, wallet.MethodBkash, 1_000, ref)
		wantErr(t, name+": submission after the manual payment", err, wallet.ErrReferenceUsed)
		wantErr(t, name+": another manual payment", manual(a, ref), payments.ErrDuplicateReference)

		// And the other way round.
		ref = next()
		if err := manual(b, ref); err != nil {
			t.Fatal(err)
		}
		_, err = f.svc.TopUp(f.ctx, f.boss, a.UserID, wallet.MethodBank, 1_000, typed(ref))
		wantErr(t, name+": top-up, typed differently", err, wallet.ErrReferenceUsed)
		wantErr(t, name+": manual payment, typed differently", manual(a, typed(ref)), payments.ErrDuplicateReference)
	}

	// Two manual payments at once, for two customers.
	for range 6 {
		ref := next()
		errs := parallel(2, func(k int) error {
			return manual([]*authctx.Principal{a, b}[k], []string{ref, "bKash " + strings.ToLower(ref)}[k])
		})
		if n := onlyOK(t, errs, payments.ErrDuplicateReference); n != 1 {
			t.Fatalf("%s was recorded %d times: %v", ref, n, errs)
		}
	}

	// A reference that names no payment is only compared as it was typed.
	for _, ref := range []string{"নগদ", "নগদ ২", "a-1", "A1"} {
		if err := manual(a, ref); err != nil {
			t.Fatalf("%q: %v", ref, err)
		}
		wantErr(t, "again "+ref, manual(b, ref), payments.ErrDuplicateReference)
		_, err := f.svc.TopUp(f.ctx, f.boss, a.UserID, wallet.MethodCash, 1_000, ref)
		wantInvalid(t, "top-up with "+ref, err, "reference")
	}
	f.booksBalance()

	// The check of a top-up finds manual payments by the index.
	var plan strings.Builder
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(f.ctx, `SET LOCAL enable_seqscan = off`); err != nil {
			return err
		}
		rows, err := tx.Query(f.ctx, `EXPLAIN SELECT 1 FROM payments WHERE provider = 'manual' AND payment_reference_key(provider_ref) = $1`, "9KD7XY0001")
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		plan.WriteString(strings.Join(lines, "\n"))
		return err
	}); err != nil || !strings.Contains(plan.String(), "payments_manual_reference_key_idx") {
		t.Fatalf("plan: %v\n%s", err, plan.String())
	}
}

// TestSuspendedSubscriptionIsNotExtended: a customer does not pay for days
// they cannot use.
func TestSuspendedSubscriptionIsNotExtended(t *testing.T) {
	f := newFixture(t)
	c := f.customer()
	f.fund(c, 100_000)
	got, err := f.pay.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.subs.Suspend(f.ctx, f.boss, got.Subscription.ID, "abuse"); err != nil {
		t.Fatal(err)
	}
	_, err = f.pay.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil)
	wantErr(t, "suspended subscription", err, payments.ErrSubscriptionSuspended)
	f.balance(c, 70_000)
	if n := f.count(`SELECT count(*) FROM invoices WHERE user_id = $1`, c.UserID); n != 1 {
		t.Fatalf("%d invoices", n)
	}
	if _, err := f.subs.Reactivate(f.ctx, f.boss, got.Subscription.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pay.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil); err != nil {
		t.Fatal(err)
	}
	f.booksBalance()
}

func TestPurchase(t *testing.T) {
	f := newFixture(t)
	c := f.customer()
	buy := func(plan uuid.UUID, amount int64) (*payments.WalletPurchase, error) {
		return f.pay.PayWithWallet(f.ctx, c, plan, amount, nil)
	}
	_, err := buy(f.plan.ID, 30_000)
	wantErr(t, "without a wallet", err, payments.ErrInsufficientBalance)
	f.fund(c, 100_000)
	for _, amount := range []int64{29_900, 30_001} {
		_, err = buy(f.plan.ID, amount)
		wantErr(t, "another price", err, payments.ErrPriceChanged)
	}
	_, err = buy(uuid.New(), 30_000)
	wantErr(t, "unknown plan", err, payments.ErrPlanUnavailable)
	free, hidden, other := f.newPlan("free", 0), f.newPlan("hidden", 1_000), f.newPlan("other", 1_000)
	if _, err := f.plans.Update(f.ctx, f.boss, hidden.ID, plans.Fields{Public: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	usd, err := f.plans.Create(f.ctx, f.boss, "usd", plans.Fields{Name: ptr("USD"), DurationDays: ptr(30), DeviceLimit: ptr(1),
		Prices: &[]plans.Price{{Currency: "USD", AmountMinor: 299}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]uuid.UUID{"free": free.ID, "hidden": hidden.ID, "usd": usd.ID} {
		_, err = buy(id, 1_000)
		wantErr(t, name, err, payments.ErrPlanUnavailable)
	}
	f.balance(c, 100_000)
	if n := f.count(`SELECT count(*) FROM invoices`); n != 0 {
		t.Fatalf("refused purchases left %d invoices", n)
	}

	got, err := buy(f.plan.ID, 30_000)
	if err != nil {
		t.Fatal(err)
	}
	if p := got.Payment; p.Provider != payments.ProviderWallet || p.Status != payments.StatusSucceeded || p.ProviderRef != nil ||
		p.RecordedBy != nil || *p.ReceivedMinor != 30_000 || got.BalanceMinor != 70_000 || got.Subscription.Source != subscriptions.SourcePayment {
		t.Fatalf("purchase: %+v %+v", p, got)
	}
	// One more term of the same plan, at a price of the customer's own.
	if _, err := f.pay.SetCustomerPrice(f.ctx, f.boss, c.UserID, f.plan.ID, "BDT", 20_000); err != nil {
		t.Fatal(err)
	}
	_, err = buy(f.plan.ID, 30_000)
	wantErr(t, "the old price", err, payments.ErrPriceChanged)
	again, err := buy(f.plan.ID, 20_000)
	if err != nil || again.Subscription.ID != got.Subscription.ID || !again.Subscription.EndsAt.After(got.Subscription.EndsAt) || again.BalanceMinor != 50_000 {
		t.Fatalf("extension: %+v %v", again, err)
	}
	_, err = buy(other.ID, 1_000)
	wantErr(t, "another plan", err, subscriptions.ErrPlanChange)
	f.balance(c, 50_000)

	rows, err := f.svc.Transactions(f.ctx, c, 0, 0)
	if err != nil || len(rows) != 3 || rows[0].Kind != wallet.KindPurchase || rows[0].AmountMinor != -20_000 || *rows[0].PlanName != "Plan monthly" ||
		*rows[0].InvoiceID != again.Payment.InvoiceID || rows[0].Method != nil || rows[0].ActorEmail != nil {
		t.Fatalf("ledger: %+v %v", rows, err)
	}
	if page, err := f.svc.UserTransactions(f.ctx, f.boss, c.UserID, rows[0].ID, 1); err != nil || len(page) != 1 || page[0].ID != rows[1].ID {
		t.Fatalf("page: %+v %v", page, err)
	}
	if n := f.count(`SELECT count(*) FROM transactions WHERE user_id = $1 AND kind = 'payment' AND actor_id IS NULL`, c.UserID); n != 2 {
		t.Fatalf("%d money ledger rows", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'payments.wallet_purchase' AND actor_id = $1`, c.UserID); n != 2 {
		t.Fatalf("%d audit records", n)
	}
	if n := f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'payment_receipt'`, c.UserID); n != 2 {
		t.Fatalf("%d receipts", n)
	}
	f.booksBalance()
}

func TestConcurrentPurchasesNeverOverspend(t *testing.T) {
	f := newFixture(t)
	c := f.customer()
	f.fund(c, 100_000) // three terms and a rest
	errs := parallel(8, func(int) error {
		_, err := f.pay.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil)
		return err
	})
	if n := onlyOK(t, errs, payments.ErrInsufficientBalance); n != 3 {
		t.Fatalf("bought %d terms", n)
	}
	f.balance(c, 10_000)
	if n := f.count(`SELECT count(*) FROM payments WHERE user_id = $1 AND status = 'succeeded'`, c.UserID); n != 3 {
		t.Fatalf("%d payments", n)
	}
	sub, err := f.subs.Current(f.ctx, c.UserID)
	if err != nil || int(sub.EndsAt.Sub(sub.StartsAt).Hours()+0.5) != 90*24 {
		t.Fatalf("subscription: %+v %v", sub, err)
	}
	f.booksBalance()
}

func TestRefundReturnsToTheWallet(t *testing.T) {
	f := newFixture(t)
	c := f.customer()
	f.fund(c, 30_000)
	got, err := f.pay.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Full again meanwhile: a refund may pass the limit.
	for range 5 {
		f.fund(c, wallet.MaxTopup)
	}
	id := got.Payment.ID
	if p, err := f.pay.Refund(f.ctx, f.boss, id, 10_000, "partly"); err != nil || p.RefundedMinor != 10_000 || p.Status != payments.StatusSucceeded {
		t.Fatalf("partial: %+v %v", p, err)
	}
	f.balance(c, wallet.MaxBalance+10_000)
	_, err = f.pay.Refund(f.ctx, f.boss, id, 20_001, "too much")
	wantErr(t, "over-refund", err, payments.ErrInvalidAmount)
	errs := parallel(4, func(int) error { _, err := f.pay.Refund(f.ctx, f.boss, id, 20_000, "rest"); return err })
	if n := onlyOK(t, errs, payments.ErrInvalidState); n != 1 {
		t.Fatalf("refunded the rest %d times", n)
	}
	f.balance(c, wallet.MaxBalance+30_000)
	_, err = f.svc.Adjust(f.ctx, f.boss, c.UserID, 1, "above the limit already")
	wantErr(t, "adjust above the limit", err, wallet.ErrLimitReached)
	rows, _ := f.svc.UserTransactions(f.ctx, f.boss, c.UserID, 0, 1)
	if rows[0].Kind != wallet.KindRefund || *rows[0].InvoiceID != got.Payment.InvoiceID || *rows[0].ActorID != f.boss.UserID {
		t.Fatalf("refund row: %+v", rows[0])
	}
	f.booksBalance()

	// The expiry of checkouts leaves wallet payments alone.
	if n, err := f.pay.ExpireStale(f.ctx); err != nil || n != 0 {
		t.Fatalf("expired %d: %v", n, err)
	}
}

func TestDeletedAccountForfeits(t *testing.T) {
	f := newFixture(t)
	f.offer()
	c := f.customer()
	f.fund(c, 100_000)
	bought, err := f.pay.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil)
	if err != nil {
		t.Fatal(err)
	}
	top := f.submit(c, 50_000, "TOOLATE123")
	empty := f.customer() // never had a wallet
	for _, p := range []*authctx.Principal{c, empty} {
		if err := f.users.AdminDelete(f.ctx, f.boss, p.UserID); err != nil {
			t.Fatal(err)
		}
	}
	f.balance(c, 0)
	rows, _ := f.svc.UserTransactions(f.ctx, f.boss, c.UserID, 0, 1)
	if rows[0].Kind != wallet.KindForfeit || rows[0].AmountMinor != -70_000 || rows[0].ActorID != nil {
		t.Fatalf("forfeit row: %+v", rows[0])
	}
	if n := f.count(`SELECT count(*) FROM wallet_topups WHERE id = $1 AND status = 'cancelled'`, top.ID); n != 1 {
		t.Fatal("the open top-up was not cancelled")
	}
	if n := f.count(`SELECT count(*) FROM customer_wallets WHERE user_id = $1`, empty.UserID); n != 0 {
		t.Fatal("deletion made a wallet")
	}
	_, err = f.svc.Approve(f.ctx, f.boss, top.ID)
	wantErr(t, "approve", err, wallet.ErrInvalidState)
	_, err = f.svc.TopUp(f.ctx, f.boss, c.UserID, "cash", 1_000, "R-1234")
	wantErr(t, "top up", err, wallet.ErrAccountDeleted)
	_, err = f.svc.Adjust(f.ctx, f.boss, c.UserID, 1_000, "x")
	wantErr(t, "adjust", err, wallet.ErrAccountDeleted)
	_, err = f.pay.Refund(f.ctx, f.boss, bought.Payment.ID, 30_000, "x")
	wantErr(t, "refund", err, payments.ErrAccountDeleted)
	f.booksBalance()
}

func TestPermissions(t *testing.T) {
	f := newFixture(t)
	f.offer()
	support, adm := f.staff(admin.RoleSupport), f.staff(admin.RoleAdmin)
	c := f.customer()
	top := f.submit(c, 50_000, "PERMISSION")
	own := f.submit(adm, 50_000, "OWNMONEY12")
	bosses := f.submit(f.boss, 50_000, "BOSSMONEY1")

	for name, call := range map[string]func(p *authctx.Principal) error{
		"approve": func(p *authctx.Principal) error { _, err := f.svc.Approve(f.ctx, p, top.ID); return err },
		"reject":  func(p *authctx.Principal) error { _, err := f.svc.Reject(f.ctx, p, top.ID, "x"); return err },
		"top up": func(p *authctx.Principal) error {
			_, err := f.svc.TopUp(f.ctx, p, c.UserID, "cash", 1_000, "R-1")
			return err
		},
		"adjust":   func(p *authctx.Principal) error { _, err := f.svc.Adjust(f.ctx, p, c.UserID, 1, "x"); return err },
		"settings": func(p *authctx.Principal) error { _, err := f.setNumbers(p, nil, nil); return err },
	} {
		wantErr(t, "support: "+name, call(support), wallet.ErrForbidden)
		wantErr(t, "customer: "+name, call(c), wallet.ErrForbidden)
	}
	for name, call := range map[string]func(p *authctx.Principal) error{
		"summary":  func(p *authctx.Principal) error { _, err := f.svc.Summary(f.ctx, p); return err },
		"settings": func(p *authctx.Principal) error { _, err := f.svc.Settings(f.ctx, p); return err },
		"top-ups":  func(p *authctx.Principal) error { _, err := f.svc.AdminTopups(f.ctx, p, wallet.Filter{}); return err },
		"wallet":   func(p *authctx.Principal) error { _, err := f.svc.UserWallet(f.ctx, p, c.UserID); return err },
		"transactions": func(p *authctx.Principal) error {
			_, err := f.svc.UserTransactions(f.ctx, p, c.UserID, 0, 0)
			return err
		},
	} {
		wantErr(t, "customer reads "+name, call(c), wallet.ErrForbidden)
		if err := call(support); err != nil {
			t.Fatalf("support reads %s: %v", name, err)
		}
	}
	// Nobody acts on their own wallet, nor on one of a higher role.
	_, err := f.svc.Approve(f.ctx, adm, own.ID)
	wantErr(t, "own top-up", err, users.ErrSelfAction)
	_, err = f.svc.TopUp(f.ctx, adm, adm.UserID, "cash", 1_000, "R-123")
	wantErr(t, "own wallet", err, users.ErrSelfAction)
	_, err = f.svc.Adjust(f.ctx, adm, adm.UserID, 1_000, "x")
	wantErr(t, "own wallet", err, users.ErrSelfAction)
	_, err = f.svc.Approve(f.ctx, adm, bosses.ID)
	wantErr(t, "a higher role", err, users.ErrForbidden)
	if _, err := f.svc.Approve(f.ctx, adm, top.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.UserWallet(f.ctx, adm, uuid.New())
	wantErr(t, "unknown account", err, users.ErrNotFound)
}

// TestChangingTheNumbersNeedsConfirmation: the password, a code and the
// settings as they are now.
func TestChangingTheNumbersNeedsConfirmation(t *testing.T) {
	f := newFixture(t)
	set := func(n wallet.NewSettings, re auth.Reauth) (*wallet.Settings, error) {
		return f.svc.SetSettings(f.ctx, f.boss, n, re)
	}
	n := wallet.NewSettings{BkashNumber: ptr("01712345678")}
	unchanged := func(what string, want int) {
		t.Helper()
		if got := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.wallet_settings_updated'`); got != want {
			t.Fatalf("%s: %d changes, want %d", what, got, want)
		}
	}
	_, err := set(n, auth.Reauth{Password: "wrong", Code: "123456"})
	wantErr(t, "wrong password", err, auth.ErrInvalidCredentials)
	_, err = set(n, auth.Reauth{Password: "right"})
	wantErr(t, "no code", err, auth.ErrInvalidMFACode)
	asked := f.reauth.asked.Load()
	stale := n
	stale.UpdatedAt = ptr(time.Now())
	_, err = set(stale, right())
	wantErr(t, "a time although never saved", err, wallet.ErrSettingsChanged)
	if f.reauth.asked.Load() != asked {
		t.Fatal("a stale request used up a code")
	}
	unchanged("refused", 0)
	first, err := set(n, right())
	if err != nil || first.UpdatedAt == nil || *first.BkashNumber != "01712345678" {
		t.Fatalf("first: %+v %v", first, err)
	}
	_, err = set(n, right())
	wantErr(t, "saved meanwhile", err, wallet.ErrSettingsChanged)

	// Two administrators who read the same settings: one of them wins.
	errs := parallel(4, func(k int) error {
		_, err := set(wallet.NewSettings{NagadNumber: ptr(fmt.Sprintf("0181234567%d", k)), UpdatedAt: first.UpdatedAt}, right())
		return err
	})
	if ok := onlyOK(t, errs, wallet.ErrSettingsChanged); ok != 1 {
		t.Fatalf("%d saved over each other", ok)
	}
	unchanged("saved", 2)
	if got := f.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%right%' OR metadata::text LIKE '%123456"%'`); got != 0 {
		t.Fatal("the audit log has the password or the code")
	}

	// Without anything to confirm with, nothing can be changed.
	f.svc.WithReauth(nil)
	_, err = set(wallet.NewSettings{}, right())
	wantErr(t, "no reauthentication", err, wallet.ErrForbidden)
}

func TestSettingsAndSummary(t *testing.T) {
	f := newFixture(t)
	c := f.customer()
	if w, err := f.svc.Get(f.ctx, c); err != nil || w.BalanceMinor != 0 || w.Settings.BkashNumber != nil || w.Settings.NagadNumber != nil {
		t.Fatalf("a new wallet: %+v %v", w, err)
	}
	for _, n := range []string{"", "0171234567", "01212345678", "+8801712345678", "01712345678 "} {
		_, err := f.setNumbers(f.boss, nil, ptr(n))
		wantInvalid(t, "number "+n, err, "nagad_number")
	}
	f.offer()
	s, err := f.setNumbers(f.boss, ptr("01999999999"), nil)
	if err != nil || *s.BkashNumber != "01999999999" || s.NagadNumber != nil || *s.UpdatedBy != f.boss.UserID || s.UpdatedAt == nil {
		t.Fatalf("settings: %+v %v", s, err)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.wallet_settings_updated'
		AND metadata @> '{"previous_bkash_number":"01712345678","bkash_number":"01999999999","previous_nagad_number":"01898765432","nagad_number":null}'`); n != 1 {
		t.Fatal("the change of the numbers is not in the audit log")
	}

	f.fund(c, 50_000)
	f.submit(c, 20_000, "WAITING123")
	f.submit(c, 10_000, "WAITING456")
	if _, err := f.pay.PayWithWallet(f.ctx, c, f.plan.ID, 30_000, nil); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Summary(f.ctx, f.boss)
	if err != nil || *got != (wallet.Summary{PendingTopups: 2, PendingMinor: 30_000, BalanceMinor: 20_000, ToppedUpToday: 50_000, ToppedUpThisMonth: 50_000}) {
		t.Fatalf("summary: %+v %v", got, err)
	}
}
