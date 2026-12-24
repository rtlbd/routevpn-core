package payments_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/payments/paymenttest"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

type allow struct{}

func (allow) Hit(context.Context, ratelimit.Rule, string) (ratelimit.Decision, error) {
	return ratelimit.Decision{Allowed: true}, nil
}

func ptr[T any](v T) *T { return &v }

type fixture struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	dsn   string
	svc   *payments.Service
	users *users.Service
	purse *wallet.Service
	prov  *paymenttest.Provider
	subs  *subscriptions.Service
	plans *plans.Service
	boss  *authctx.Principal
	plan  *plans.Plan
	done  map[uuid.UUID]bool
}

func newFixture(t *testing.T, withProvider bool) *fixture {
	t.Helper()
	pool, dsn := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, ctx: context.Background(), pool: pool, dsn: dsn, done: map[uuid.UUID]bool{}}
	rbac := admin.Repository{}
	usersv := users.NewService(pool, rbac, auth.Repository{}, rbac)
	f.users = usersv
	f.subs = subscriptions.NewService(pool, usersv, logger.Discard(), nil)
	f.plans = plans.NewService(pool)
	f.prov = paymenttest.New("testpay", []byte("webhook-secret"))
	var reg *payments.Registry
	var err error
	if withProvider {
		reg, err = payments.NewRegistry(f.prov)
	} else {
		reg, err = payments.NewRegistry()
	}
	if err != nil {
		t.Fatal(err)
	}
	purse, err := wallet.NewService(wallet.Config{Pool: pool, Manager: usersv, Limiter: allow{}, ManualPaymentExists: payments.ManualReferenceUsed})
	if err != nil {
		t.Fatal(err)
	}
	f.purse = purse
	if f.svc, err = payments.NewService(pool, reg, f.subs, usersv, purse, allow{}, logger.Discard(), nil); err != nil {
		t.Fatal(err)
	}
	f.boss = f.staff(admin.RoleSuperadmin)
	f.plan, err = f.plans.Create(f.ctx, f.boss, "monthly", plans.Fields{Name: ptr("Monthly"), DurationDays: ptr(30), DeviceLimit: ptr(3),
		Prices: &[]plans.Price{{Currency: "BDT", AmountMinor: 30000}, {Currency: "USD", AmountMinor: 299}}})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) staff(role string) *authctx.Principal {
	f.t.Helper()
	u := f.user()
	if err := (admin.Repository{}).GrantRole(f.ctx, f.pool, u, role, nil); err != nil {
		f.t.Fatal(err)
	}
	perms, _ := admin.Repository{}.UserPermissions(f.ctx, f.pool, u)
	return &authctx.Principal{UserID: u, Permissions: perms}
}

func (f *fixture) user() uuid.UUID {
	f.t.Helper()
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(f.ctx, f.pool, u.ID); err != nil {
		f.t.Fatal(err)
	}
	return u.ID
}

func (f *fixture) customer() *authctx.Principal { return &authctx.Principal{UserID: f.user()} }

// run processes the queued payments.process jobs (attempt is the attempt
// number to simulate) and returns their errors.
func (f *fixture) run(attempt int) []error {
	f.t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT id, payload, max_attempts FROM jobs WHERE kind = $1 ORDER BY created_at`, payments.KindProcess)
	if err != nil {
		f.t.Fatal(err)
	}
	type j struct {
		id      uuid.UUID
		payload []byte
		max     int
	}
	var jobs []j
	for rows.Next() {
		var x j
		if err := rows.Scan(&x.id, &x.payload, &x.max); err != nil {
			f.t.Fatal(err)
		}
		if !f.done[x.id] {
			jobs = append(jobs, x)
		}
	}
	rows.Close()
	var errs []error
	for _, x := range jobs {
		a := attempt
		if a == 0 {
			a = 1
		}
		err := f.svc.Handle(f.ctx, &queue.Job{ID: x.id, Kind: payments.KindProcess, Payload: json.RawMessage(x.payload), Attempt: a, MaxAttempts: x.max})
		if err == nil || queue.IsPermanent(err) {
			f.done[x.id] = true
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func (f *fixture) webhook(id string, typ payments.EventType, ref string) int {
	f.t.Helper()
	h, body := f.prov.Webhook(id, typ, ref, time.Now())
	n, err := f.svc.Webhook(f.ctx, "testpay", h, body)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) payment(id uuid.UUID) *payments.Payment {
	f.t.Helper()
	p, _, err := f.svc.AdminGet(f.ctx, f.boss, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) balanced() {
	f.t.Helper()
	d, err := billing.Reconcile(f.ctx, f.pool)
	if err != nil || len(d) != 0 {
		f.t.Fatalf("ledger discrepancies: %+v %v", d, err)
	}
}

func TestCheckoutWithoutProvider(t *testing.T) {
	f := newFixture(t, false)
	if _, err := f.svc.Checkout(f.ctx, f.customer(), f.plan.ID, "BDT", ""); !errors.Is(err, payments.ErrProviderUnavailable) {
		t.Fatalf("no provider: %v", err)
	}
	if _, err := f.svc.Webhook(f.ctx, "stripe", http.Header{}, []byte("{}")); !errors.Is(err, payments.ErrUnknownProvider) {
		t.Fatalf("webhook to an unknown provider: %v", err)
	}
	if f.count(`SELECT count(*) FROM payments`) != 0 || f.count(`SELECT count(*) FROM invoices`) != 0 {
		t.Fatal("records created")
	}
}

func TestCheckoutWebhookAndFulfilment(t *testing.T) {
	f := newFixture(t, true)
	cust := f.customer()
	// Validation of what can be bought.
	if _, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "EUR", ""); !errors.Is(err, billing.ErrNoPrice) {
		t.Fatalf("currency without a price: %v", err)
	}
	if _, err := f.svc.Checkout(f.ctx, cust, uuid.New(), "BDT", ""); !errors.Is(err, payments.ErrPlanUnavailable) {
		t.Fatalf("unknown plan: %v", err)
	}
	if _, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "BDT", "other"); !errors.Is(err, payments.ErrUnknownProvider) {
		t.Fatalf("unknown provider: %v", err)
	}
	pay, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "BDT", "")
	if err != nil {
		t.Fatal(err)
	}
	if pay.Status != payments.StatusPending || pay.AmountMinor != 30000 || pay.CheckoutURL == nil || pay.ProviderRef == nil {
		t.Fatalf("checkout: %+v", pay)
	}
	ref := *pay.ProviderRef

	// Forged, stale and tampered webhooks are rejected and leave no trace.
	h, body := f.prov.Webhook("ev1", payments.EventSucceeded, ref, time.Now())
	forged := paymenttest.New("testpay", []byte("wrong-secret"))
	fh, fbody := forged.Webhook("ev1", payments.EventSucceeded, ref, time.Now())
	sh, sbody := f.prov.Webhook("ev1", payments.EventSucceeded, ref, time.Now().Add(-time.Hour))
	tampered := append([]byte{}, body...)
	tampered[len(tampered)-3] = 'X'
	for name, req := range map[string]struct {
		h http.Header
		b []byte
	}{"forged": {fh, fbody}, "stale": {sh, sbody}, "tampered": {h, tampered}, "unsigned": {http.Header{}, body}} {
		if _, err := f.svc.Webhook(f.ctx, "testpay", req.h, req.b); !errors.Is(err, payments.ErrInvalidSignature) {
			t.Errorf("%s webhook: %v", name, err)
		}
	}
	if f.count(`SELECT count(*) FROM payment_events`) != 0 {
		t.Fatal("rejected webhook recorded")
	}

	// A genuine event while the provider still reports pending changes
	// nothing (the webhook body alone is never trusted) and is retried.
	if n := f.webhook("ev1", payments.EventSucceeded, ref); n != 1 {
		t.Fatalf("accepted %d", n)
	}
	if n := f.webhook("ev1", payments.EventSucceeded, ref); n != 0 {
		t.Fatalf("duplicate accepted %d", n)
	}
	if errs := f.run(1); len(errs) != 1 || queue.IsPermanent(errs[0]) {
		t.Fatalf("pending at the provider: %v", errs)
	}
	if got := f.payment(pay.ID); got.Status != payments.StatusPending {
		t.Fatalf("payment after an unconfirmed webhook: %s", got.Status)
	}

	// Confirmed by the provider: the term is applied.
	f.prov.Set(ref, payments.StateSucceeded, 30000, "BDT")
	if errs := f.run(1); len(errs) != 0 {
		t.Fatal(errs)
	}
	got := f.payment(pay.ID)
	if got.Status != payments.StatusSucceeded || got.ReceivedMinor == nil || *got.ReceivedMinor != 30000 {
		t.Fatalf("payment: %+v", got)
	}
	sub, err := f.subs.Current(f.ctx, cust.UserID)
	if err != nil || sub == nil || sub.Source != subscriptions.SourcePayment || sub.PlanID != f.plan.ID {
		t.Fatalf("subscription: %+v %v", sub, err)
	}
	inv, err := f.svc.InvoiceOwn(f.ctx, cust, pay.InvoiceID)
	if err != nil || inv.Status != billing.InvoicePaid || inv.TotalMinor != 30000 || len(inv.Lines) != 1 {
		t.Fatalf("invoice: %+v %v", inv, err)
	}
	if f.count(`SELECT count(*) FROM transactions WHERE payment_id = $1 AND kind = 'payment' AND amount_minor = 30000`, pay.ID) != 1 ||
		f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'payment_receipt'`, cust.UserID) != 1 ||
		f.count(`SELECT count(*) FROM audit_logs WHERE action = 'payments.succeeded'`) != 1 {
		t.Fatal("ledger, receipt or audit missing")
	}
	// A second confirmation of the same payment does nothing.
	f.webhook("ev2", payments.EventSucceeded, ref)
	if errs := f.run(1); len(errs) != 0 {
		t.Fatal(errs)
	}
	if f.count(`SELECT count(*) FROM transactions`) != 1 || f.count(`SELECT count(*) FROM payment_events WHERE outcome = 'already_processed'`) != 1 {
		t.Fatal("second confirmation applied")
	}
	// Retention prunes the processed event while its job is still kept. A
	// redelivery is then a new event: accepted, processed, and harmless.
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM payment_events WHERE provider_event_id = 'ev1'`); err != nil {
		t.Fatal(err)
	}
	if n := f.webhook("ev1", payments.EventSucceeded, ref); n != 1 {
		t.Fatalf("redelivery after pruning: accepted %d", n)
	}
	if errs := f.run(1); len(errs) != 0 {
		t.Fatal(errs)
	}
	if f.count(`SELECT count(*) FROM transactions`) != 1 || f.count(`SELECT count(*) FROM payment_events WHERE outcome = 'already_processed'`) != 2 {
		t.Fatal("a redelivered event after pruning was applied again")
	}

	// Paying again extends the same subscription by one term.
	pay2, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "BDT", "")
	if err != nil {
		t.Fatal(err)
	}
	f.prov.Set(*pay2.ProviderRef, payments.StateSucceeded, 30000, "BDT")
	f.webhook("ev3", payments.EventSucceeded, *pay2.ProviderRef)
	f.run(1)
	sub2, _ := f.subs.Current(f.ctx, cust.UserID)
	if sub2.ID != sub.ID || !sub2.EndsAt.Equal(sub.EndsAt.Add(30*24*time.Hour)) {
		t.Fatalf("extension: %v -> %v", sub.EndsAt, sub2.EndsAt)
	}

	// The customer cannot buy another plan while subscribed.
	other, _ := f.plans.Create(f.ctx, f.boss, "yearly", plans.Fields{Name: ptr("Yearly"), DurationDays: ptr(365), DeviceLimit: ptr(3),
		Prices: &[]plans.Price{{Currency: "BDT", AmountMinor: 300000}}})
	if _, err := f.svc.Checkout(f.ctx, cust, other.ID, "BDT", ""); !errors.Is(err, subscriptions.ErrPlanChange) {
		t.Fatalf("plan change: %v", err)
	}
	// Customers see only their own records.
	if _, err := f.svc.GetOwn(f.ctx, f.customer(), pay.ID); !errors.Is(err, payments.ErrNotFound) {
		t.Fatalf("another customer's payment: %v", err)
	}
	if _, err := f.svc.InvoiceOwn(f.ctx, f.customer(), pay.InvoiceID); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("another customer's invoice: %v", err)
	}
	f.balanced()
}

func TestReviewApproveFailAndExpire(t *testing.T) {
	f := newFixture(t, true)
	support := f.staff(admin.RoleSupport)

	// Amount mismatch: held for review, then approved with what arrived.
	cust := f.customer()
	pay, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "BDT", "")
	if err != nil {
		t.Fatal(err)
	}
	f.prov.Set(*pay.ProviderRef, payments.StateSucceeded, 100, "BDT")
	f.webhook("m1", payments.EventSucceeded, *pay.ProviderRef)
	f.run(1)
	got := f.payment(pay.ID)
	if got.Status != payments.StatusReview || got.ReceivedMinor == nil || *got.ReceivedMinor != 100 || got.ReviewReason == nil {
		t.Fatalf("mismatch: %+v", got)
	}
	if sub, _ := f.subs.Current(f.ctx, cust.UserID); sub != nil || f.count(`SELECT count(*) FROM transactions`) != 0 {
		t.Fatal("a mismatched payment was applied")
	}
	if _, err := f.svc.Approve(f.ctx, support, pay.ID, "customer paid by mistake"); !errors.Is(err, payments.ErrForbidden) {
		t.Fatalf("support approving: %v", err)
	}
	if _, err := f.svc.Approve(f.ctx, f.boss, pay.ID, ""); err == nil {
		t.Fatal("approval without a reason")
	}
	approved, err := f.svc.Approve(f.ctx, f.boss, pay.ID, "underpayment accepted")
	if err != nil || approved.Status != payments.StatusSucceeded || *approved.ReceivedMinor != 100 {
		t.Fatalf("approve: %+v %v", approved, err)
	}
	if f.count(`SELECT count(*) FROM transactions WHERE payment_id = $1 AND amount_minor = 100`, pay.ID) != 1 {
		t.Fatal("approved amount not in the ledger")
	}
	if _, err := f.svc.Approve(f.ctx, f.boss, pay.ID, "again"); !errors.Is(err, payments.ErrInvalidState) {
		t.Fatalf("approving twice: %v", err)
	}

	// Fulfilment refused (another plan became current): held for review.
	cust2 := f.customer()
	pay2, _ := f.svc.Checkout(f.ctx, cust2, f.plan.ID, "BDT", "")
	other, _ := f.plans.Create(f.ctx, f.boss, "other", plans.Fields{Name: ptr("Other"), DurationDays: ptr(7), DeviceLimit: ptr(1)})
	if _, err := f.subs.Grant(f.ctx, f.boss, cust2.UserID, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	f.prov.Set(*pay2.ProviderRef, payments.StateSucceeded, 30000, "BDT")
	f.webhook("r1", payments.EventSucceeded, *pay2.ProviderRef)
	f.run(1)
	if got := f.payment(pay2.ID); got.Status != payments.StatusReview {
		t.Fatalf("refused fulfilment: %+v", got)
	}

	// Provider-reported failure.
	cust3 := f.customer()
	pay3, _ := f.svc.Checkout(f.ctx, cust3, f.plan.ID, "BDT", "")
	f.prov.Set(*pay3.ProviderRef, payments.StateFailed, 30000, "BDT")
	f.webhook("f1", payments.EventFailed, *pay3.ProviderRef)
	f.run(1)
	if got := f.payment(pay3.ID); got.Status != payments.StatusFailed || got.FailureReason == nil {
		t.Fatalf("failed: %+v", got)
	}

	// Expired checkout: failed and voided; a late confirmation still pays it.
	cust4 := f.customer()
	pay4, _ := f.svc.Checkout(f.ctx, cust4, f.plan.ID, "BDT", "")
	if _, err := f.pool.Exec(f.ctx, `UPDATE payments SET created_at = now() - interval '25 hours' WHERE id = $1`, pay4.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE invoices SET created_at = now() - interval '25 hours' WHERE id = $1`, pay4.InvoiceID); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.ExpireStale(f.ctx); err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if inv, _ := f.svc.InvoiceOwn(f.ctx, cust4, pay4.InvoiceID); inv.Status != billing.InvoiceVoid {
		t.Fatalf("invoice after expiry: %s", inv.Status)
	}
	f.prov.Set(*pay4.ProviderRef, payments.StateSucceeded, 30000, "BDT")
	f.webhook("late", payments.EventSucceeded, *pay4.ProviderRef)
	f.run(1)
	if got := f.payment(pay4.ID); got.Status != payments.StatusSucceeded {
		t.Fatalf("late confirmation: %+v", got)
	}
	if inv, _ := f.svc.InvoiceOwn(f.ctx, cust4, pay4.InvoiceID); inv.Status != billing.InvoicePaid || inv.VoidedAt != nil {
		t.Fatalf("invoice after a late payment: %+v", inv)
	}

	// A webhook for an unknown payment is retried, then given up.
	f.webhook("u1", payments.EventSucceeded, "pay_unknown")
	if errs := f.run(1); len(errs) != 1 {
		t.Fatalf("unknown payment, early attempt: %v", errs)
	}
	if errs := f.run(20); len(errs) != 0 {
		t.Fatalf("unknown payment, last attempt: %v", errs)
	}
	if f.count(`SELECT count(*) FROM payment_events WHERE outcome = 'unknown_payment'`) != 1 {
		t.Fatal("unknown payment outcome")
	}
	// Checkout failure: the payment fails and its invoice is voided.
	f.prov.FailCheckout = true
	if _, err := f.svc.Checkout(f.ctx, f.customer(), f.plan.ID, "BDT", ""); !errors.Is(err, payments.ErrProviderFailed) {
		t.Fatalf("checkout failure: %v", err)
	}
	f.prov.FailCheckout = false
	if f.count(`SELECT count(*) FROM payments WHERE failure_reason = 'the checkout could not be created'`) != 1 {
		t.Fatal("failed checkout not recorded")
	}
	f.balanced()
}

func TestConcurrentConfirmationsApplyOnce(t *testing.T) {
	f := newFixture(t, true)
	cust := f.customer()
	pay, _ := f.svc.Checkout(f.ctx, cust, f.plan.ID, "BDT", "")
	f.prov.Set(*pay.ProviderRef, payments.StateSucceeded, 30000, "BDT")
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5", "c6"} {
		f.webhook(id, payments.EventSucceeded, *pay.ProviderRef)
	}
	rows, _ := f.pool.Query(f.ctx, `SELECT payload, max_attempts FROM jobs WHERE kind = $1`, payments.KindProcess)
	var payloads [][]byte
	for rows.Next() {
		var p []byte
		var m int
		_ = rows.Scan(&p, &m)
		payloads = append(payloads, p)
	}
	rows.Close()
	var wg sync.WaitGroup
	for _, p := range payloads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.svc.Handle(f.ctx, &queue.Job{Kind: payments.KindProcess, Payload: json.RawMessage(p), Attempt: 1, MaxAttempts: 20}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if f.count(`SELECT count(*) FROM transactions`) != 1 || f.count(`SELECT count(*) FROM subscriptions WHERE user_id = $1`, cust.UserID) != 1 ||
		f.count(`SELECT count(*) FROM payment_events WHERE outcome = 'succeeded'`) != 1 ||
		f.count(`SELECT count(*) FROM payment_events WHERE outcome = 'already_processed'`) != 5 {
		t.Fatal("concurrent confirmations applied more than once")
	}
	sub, _ := f.subs.Current(f.ctx, cust.UserID)
	if sub.EndsAt.Sub(sub.StartsAt) != 30*24*time.Hour {
		t.Fatalf("term applied more than once: %v", sub.EndsAt.Sub(sub.StartsAt))
	}
	f.balanced()
}

func TestManualPaymentsAndRefunds(t *testing.T) {
	f := newFixture(t, true)
	support := f.staff(admin.RoleSupport)
	cust := f.customer()
	if _, err := f.svc.RecordManual(f.ctx, support, cust.UserID, f.plan.ID, "BDT", "bank-1", ""); !errors.Is(err, payments.ErrForbidden) {
		t.Fatalf("support: %v", err)
	}
	if _, err := f.svc.RecordManual(f.ctx, f.boss, f.boss.UserID, f.plan.ID, "BDT", "bank-0", ""); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("self: %v", err)
	}
	if _, err := f.svc.RecordManual(f.ctx, f.boss, cust.UserID, f.plan.ID, "BDT", "", ""); !errors.Is(err, payments.ErrInvalidReference) {
		t.Fatalf("no reference: %v", err)
	}
	pay, err := f.svc.RecordManual(f.ctx, f.boss, cust.UserID, f.plan.ID, "BDT", "bank-1", "paid at the office")
	if err != nil || pay.Status != payments.StatusSucceeded || pay.Provider != payments.ProviderManual || *pay.ReceivedMinor != 30000 {
		t.Fatalf("manual: %+v %v", pay, err)
	}
	if _, err := f.svc.RecordManual(f.ctx, f.boss, cust.UserID, f.plan.ID, "BDT", "bank-1", ""); !errors.Is(err, payments.ErrDuplicateReference) {
		t.Fatalf("duplicate reference: %v", err)
	}
	if sub, _ := f.subs.Current(f.ctx, cust.UserID); sub == nil || sub.Source != subscriptions.SourcePayment {
		t.Fatalf("subscription: %+v", sub)
	}
	// Refunds: permission, reason, bounds; partial then full.
	if _, err := f.svc.Refund(f.ctx, support, pay.ID, 100, "x"); !errors.Is(err, payments.ErrForbidden) {
		t.Fatalf("support refund: %v", err)
	}
	if _, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 30001, "too much"); !errors.Is(err, payments.ErrInvalidAmount) {
		t.Fatalf("over-refund: %v", err)
	}
	if got, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 10000, "partial"); err != nil || got.Status != payments.StatusSucceeded || got.RefundedMinor != 10000 {
		t.Fatalf("partial: %+v %v", got, err)
	}
	if _, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 20001, "too much"); !errors.Is(err, payments.ErrInvalidAmount) {
		t.Fatalf("over-refund after partial: %v", err)
	}
	got, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 20000, "rest")
	if err != nil || got.Status != payments.StatusRefunded {
		t.Fatalf("full: %+v %v", got, err)
	}
	if inv, _ := f.svc.AdminInvoice(f.ctx, f.boss, pay.InvoiceID); inv.Status != billing.InvoiceRefunded {
		t.Fatalf("invoice: %s", inv.Status)
	}
	if _, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 1, "again"); !errors.Is(err, payments.ErrInvalidState) {
		t.Fatalf("refund of a refunded payment: %v", err)
	}
	if f.count(`SELECT COALESCE(sum(amount_minor), 0) FROM transactions WHERE payment_id = $1`, pay.ID) != 0 ||
		f.count(`SELECT count(*) FROM notifications WHERE template = 'payment_refunded'`) != 2 {
		t.Fatal("refund ledger or notifications")
	}

	// Provider refunds go through the provider; a provider error records nothing.
	cust2 := f.customer()
	p2, _ := f.svc.Checkout(f.ctx, cust2, f.plan.ID, "USD", "")
	f.prov.Set(*p2.ProviderRef, payments.StateSucceeded, 299, "USD")
	f.webhook("p2", payments.EventSucceeded, *p2.ProviderRef)
	f.run(1)
	f.prov.FailRefund = true
	if _, err := f.svc.Refund(f.ctx, f.boss, p2.ID, 299, "refund"); !errors.Is(err, payments.ErrProviderFailed) {
		t.Fatalf("provider refund failure: %v", err)
	}
	if f.count(`SELECT count(*) FROM transactions WHERE payment_id = $1 AND kind = 'refund'`, p2.ID) != 0 {
		t.Fatal("failed refund recorded")
	}
	f.prov.FailRefund = false
	if _, err := f.svc.Refund(f.ctx, f.boss, p2.ID, 299, "refund"); err != nil || f.prov.Refunded(*p2.ProviderRef) != 299 {
		t.Fatalf("provider refund: %v %d", err, f.prov.Refunded(*p2.ProviderRef))
	}
	f.balanced()

	// The ledger is append-only.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transactions SET amount_minor = 1`); err == nil {
		t.Fatal("ledger row updated")
	}
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM invoice_lines`); err == nil {
		t.Fatal("invoice line deleted")
	}
}

func TestHeldPaymentsAreReturnedAndProviderDataValidated(t *testing.T) {
	f := newFixture(t, true)

	// The provider confirms a payment in the wrong currency: held for
	// review, cannot be approved, and is returned in full.
	cust := f.customer()
	pay, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "BDT", "")
	if err != nil {
		t.Fatal(err)
	}
	f.prov.Set(*pay.ProviderRef, payments.StateSucceeded, 299, "USD")
	f.webhook("c1", payments.EventSucceeded, *pay.ProviderRef)
	f.run(1)
	if got := f.payment(pay.ID); got.Status != payments.StatusReview || *got.ReceivedCurrency != "USD" {
		t.Fatalf("currency mismatch: %+v", got)
	}
	if _, err := f.svc.Approve(f.ctx, f.boss, pay.ID, "wrong currency"); !errors.Is(err, payments.ErrInvalidState) {
		t.Fatalf("approving a currency mismatch: %v", err)
	}
	if _, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 100, "partial"); !errors.Is(err, payments.ErrInvalidAmount) {
		t.Fatalf("partial return: %v", err)
	}
	f.prov.FailRefund = true
	if _, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 299, "wrong currency"); !errors.Is(err, payments.ErrProviderFailed) {
		t.Fatalf("provider refusing the refund: %v", err)
	}
	f.prov.FailRefund = false
	if got := f.payment(pay.ID); got.Status != payments.StatusReview || got.RefundedMinor != 0 {
		t.Fatalf("after a failed return: %+v", got)
	}
	ret, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 299, "wrong currency")
	if err != nil || ret.Status != payments.StatusReturned || ret.RefundedMinor != 299 || ret.ReviewReason == nil {
		t.Fatalf("return: %+v %v", ret, err)
	}
	if f.prov.Refunded(*pay.ProviderRef) != 299 {
		t.Fatalf("provider refunded %d", f.prov.Refunded(*pay.ProviderRef))
	}
	if f.count(`SELECT count(*) FROM transactions WHERE payment_id = $1`, pay.ID) != 0 {
		t.Fatal("a returned payment reached the ledger")
	}
	if inv, _ := f.svc.InvoiceOwn(f.ctx, cust, pay.InvoiceID); inv.Status != billing.InvoiceOpen {
		t.Fatalf("invoice after a return: %s", inv.Status)
	}
	if f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'payment_refunded'`, cust.UserID) != 1 {
		t.Fatal("no refund notice for the returned money")
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.payment_returned' AND target_id = $1`, pay.ID.String()) != 1 {
		t.Fatal("return not audited")
	}
	for _, op := range []func() error{
		func() error { _, err := f.svc.Refund(f.ctx, f.boss, pay.ID, 1, "again"); return err },
		func() error { _, err := f.svc.Approve(f.ctx, f.boss, pay.ID, "again"); return err },
	} {
		if err := op(); !errors.Is(err, payments.ErrInvalidState) {
			t.Fatalf("acting on a returned payment: %v", err)
		}
	}
	// A redelivered confirmation does not revive it.
	f.webhook("c2", payments.EventSucceeded, *pay.ProviderRef)
	f.run(1)
	if got := f.payment(pay.ID); got.Status != payments.StatusReturned {
		t.Fatalf("returned payment after a new event: %s", got.Status)
	}
	f.balanced()

	// Repeated provider refund requests with one idempotency key refund once.
	for range 2 {
		if err := f.prov.Refund(f.ctx, payments.RefundRequest{ProviderRef: "r", AmountMinor: 5, Currency: "BDT", IdempotencyKey: "k"}); err != nil {
			t.Fatal(err)
		}
	}
	if f.prov.Refunded("r") != 5 {
		t.Fatal("test double ignores idempotency keys")
	}

	// Invalid provider data: nothing is recorded, the job is dead-lettered.
	for _, bad := range []struct {
		amount   int64
		currency string
	}{{30000, "bdt"}, {-1, "BDT"}, {2_000_000_000_000, "BDT"}} {
		p, err := f.svc.Checkout(f.ctx, f.customer(), f.plan.ID, "BDT", "")
		if err != nil {
			t.Fatal(err)
		}
		f.prov.Set(*p.ProviderRef, payments.StateSucceeded, bad.amount, bad.currency)
		f.webhook("bad-"+p.ID.String(), payments.EventSucceeded, *p.ProviderRef)
		errs := f.run(1)
		if len(errs) != 1 || !queue.IsPermanent(errs[0]) {
			t.Fatalf("%+v: errors %v", bad, errs)
		}
		if got := f.payment(p.ID); got.Status != payments.StatusPending {
			t.Fatalf("%+v: payment %s", bad, got.Status)
		}
	}
	if f.count(`SELECT count(*) FROM payment_events WHERE processed_at IS NULL`) != 3 {
		t.Fatal("events with invalid provider data should stay unprocessed")
	}
	// A failed payment needs no amount or currency from the provider.
	failed, err := f.svc.Checkout(f.ctx, f.customer(), f.plan.ID, "BDT", "")
	if err != nil {
		t.Fatal(err)
	}
	f.prov.Set(*failed.ProviderRef, payments.StateFailed, 0, "")
	f.webhook("failed-no-amount", payments.EventFailed, *failed.ProviderRef)
	if errs := f.run(1); len(errs) != 0 {
		t.Fatalf("failed payment without amount: %v", errs)
	}
	if got := f.payment(failed.ID); got.Status != payments.StatusFailed {
		t.Fatalf("failed payment without amount: %s", got.Status)
	}

	// Reconcile catches a ledger row for a payment that was never applied.
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO transactions (user_id, invoice_id, payment_id, kind, amount_minor, currency, description)
		VALUES ($1, $2, $3, 'refund', -1, 'BDT', 'stray')`, cust.UserID, pay.InvoiceID, pay.ID); err != nil {
		t.Fatal(err)
	}
	d, err := billing.Reconcile(f.ctx, f.pool)
	if err != nil || len(d) != 2 || d[1].PaymentID == nil || *d[1].PaymentID != pay.ID {
		t.Fatalf("reconcile after tampering: %+v %v", d, err)
	}
}

// A customer's own price (00027) replaces the plan's on every invoice issued
// to them, in checkout and in payments recorded by staff, and only for them.
func TestCustomerPrices(t *testing.T) {
	f := newFixture(t, true)
	support := f.staff(admin.RoleSupport)
	cust, other := f.customer(), f.customer()

	// Permissions: plans:read to list, plans:write to change.
	if _, err := f.svc.SetCustomerPrice(f.ctx, support, cust.UserID, f.plan.ID, "BDT", 25000); !errors.Is(err, payments.ErrForbidden) {
		t.Fatalf("support set: %v", err)
	}
	if _, err := f.svc.CustomerPrices(f.ctx, cust, cust.UserID); !errors.Is(err, payments.ErrForbidden) {
		t.Fatalf("customer list: %v", err)
	}
	// Validation and unknown targets.
	for _, tc := range []struct {
		user, plan uuid.UUID
		cur        string
		amount     int64
		want       error
	}{
		{cust.UserID, f.plan.ID, "TAKA", 1, billing.ErrInvalidCurrency},
		{cust.UserID, f.plan.ID, "BDT", -1, billing.ErrInvalidAmount},
		{uuid.New(), f.plan.ID, "BDT", 1, billing.ErrUserNotFound},
		{cust.UserID, uuid.New(), "BDT", 1, billing.ErrPlanNotFound},
	} {
		if _, err := f.svc.SetCustomerPrice(f.ctx, f.boss, tc.user, tc.plan, tc.cur, tc.amount); !errors.Is(err, tc.want) {
			t.Errorf("%+v: %v", tc, err)
		}
	}

	list, err := f.svc.SetCustomerPrice(f.ctx, f.boss, cust.UserID, f.plan.ID, "bdt", 25000)
	if err != nil || len(list) != 1 || list[0].AmountMinor != 25000 || list[0].Currency != "BDT" || list[0].DefaultMinor == nil ||
		*list[0].DefaultMinor != 30000 || list[0].UpdatedBy == nil || *list[0].UpdatedBy != f.boss.UserID {
		t.Fatalf("set: %+v %v", list, err)
	}
	// Changing it again updates the same row.
	if list, err = f.svc.SetCustomerPrice(f.ctx, f.boss, cust.UserID, f.plan.ID, "BDT", 24000); err != nil || len(list) != 1 || list[0].AmountMinor != 24000 {
		t.Fatalf("change: %+v %v", list, err)
	}
	if mine, err := f.svc.MyPrices(f.ctx, cust); err != nil || len(mine) != 1 || mine[0].AmountMinor != 24000 {
		t.Fatalf("own prices: %+v %v", mine, err)
	}
	if mine, _ := f.svc.MyPrices(f.ctx, other); len(mine) != 0 {
		t.Fatalf("another customer sees prices: %+v", mine)
	}

	// Checkout and a staff-recorded payment use it; another customer and
	// another currency do not.
	pay, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "BDT", "")
	if err != nil || pay.AmountMinor != 24000 {
		t.Fatalf("checkout at the own price: %+v %v", pay, err)
	}
	if p2, err := f.svc.Checkout(f.ctx, other, f.plan.ID, "BDT", ""); err != nil || p2.AmountMinor != 30000 {
		t.Fatalf("another customer's checkout: %+v %v", p2, err)
	}
	if p3, err := f.svc.Checkout(f.ctx, cust, f.plan.ID, "USD", ""); err != nil || p3.AmountMinor != 299 {
		t.Fatalf("another currency: %+v %v", p3, err)
	}
	manual := f.customer()
	if _, err := f.svc.SetCustomerPrice(f.ctx, f.boss, manual.UserID, f.plan.ID, "BDT", 20000); err != nil {
		t.Fatal(err)
	}
	mp, err := f.svc.RecordManual(f.ctx, f.boss, manual.UserID, f.plan.ID, "BDT", "bank-own", "")
	if err != nil || *mp.ReceivedMinor != 20000 || mp.AmountMinor != 20000 {
		t.Fatalf("manual at the own price: %+v %v", mp, err)
	}
	var invTotal int64
	if err := f.pool.QueryRow(f.ctx, `SELECT i.total_minor FROM invoices i JOIN invoice_lines l ON l.invoice_id = i.id
		WHERE i.user_id = $1 AND l.unit_minor = 20000`, manual.UserID).Scan(&invTotal); err != nil || invTotal != 20000 {
		t.Fatalf("invoice: %d %v", invTotal, err)
	}

	// Removing it restores the plan's price; the invoice already issued keeps its amount.
	if err := f.svc.DeleteCustomerPrice(f.ctx, support, cust.UserID, f.plan.ID, "BDT"); !errors.Is(err, payments.ErrForbidden) {
		t.Fatalf("support delete: %v", err)
	}
	if err := f.svc.DeleteCustomerPrice(f.ctx, f.boss, cust.UserID, f.plan.ID, "BDT"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteCustomerPrice(f.ctx, f.boss, cust.UserID, f.plan.ID, "BDT"); !errors.Is(err, billing.ErrPriceNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if got := f.payment(pay.ID); got.AmountMinor != 24000 {
		t.Fatalf("issued payment changed: %d", got.AmountMinor)
	}
	if list, _ := f.svc.CustomerPrices(f.ctx, f.boss, cust.UserID); len(list) != 0 {
		t.Fatalf("after delete: %+v", list)
	}

	// A free own price cannot be checked out (free plans are granted).
	if _, err := f.svc.SetCustomerPrice(f.ctx, f.boss, other.UserID, f.plan.ID, "USD", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Checkout(f.ctx, other, f.plan.ID, "USD", ""); !errors.Is(err, payments.ErrPlanUnavailable) {
		t.Fatalf("free own price at checkout: %v", err)
	}

	// Audited.
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action IN ('admin.customer_price_set', 'admin.customer_price_removed')`); n != 5 {
		t.Fatalf("audit entries: %d", n)
	}
}
