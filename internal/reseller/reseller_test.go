package reseller_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// limiter allows max hits per key and rule.
type limiter struct {
	mu   sync.Mutex
	max  int64
	hits map[string]int64
}

func (l *limiter) Hit(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = map[string]int64{}
	}
	l.hits[r.Name+"/"+key]++
	n := l.hits[r.Name+"/"+key]
	limit := l.max
	if limit == 0 {
		limit = r.Limit
	}
	return ratelimit.Decision{Allowed: n <= limit, Count: n, Limit: limit, RetryAfter: time.Minute}, nil
}

// Exceeded reads a counter without counting (the cards service checks its
// fleet-wide budget of failed attempts this way).
func (l *limiter) Exceeded(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := l.hits[r.Name+"/"+key]
	limit := l.max
	if limit == 0 {
		limit = r.Limit
	}
	return ratelimit.Decision{Allowed: n < limit, Count: n, Limit: limit, RetryAfter: time.Minute}, nil
}

// inviter creates customer accounts like auth.Service (InviteNamed,
// HashNewPassword, CreateAccount), with a fake hash.
type inviter struct{}

func (inviter) InviteNamed(ctx context.Context, tx pgx.Tx, email, name string, by uuid.UUID) (*users.User, error) {
	u, err := users.Create(ctx, tx, email, users.NoPassword)
	if err != nil {
		return nil, err
	}
	if name != "" {
		if err := users.UpdateProfile(ctx, tx, u.ID, users.ProfilePatch{DisplayName: &name}); err != nil {
			return nil, err
		}
	}
	return u, admin.Repository{}.GrantRole(ctx, tx, u.ID, admin.RoleCustomer, &by)
}

func (inviter) HashNewPassword(_ context.Context, email, password string) (string, error) {
	if err := auth.ValidatePassword(password, email); err != nil {
		return "", err
	}
	return "$argon2id$fake-hash", nil
}

func (inviter) CreateAccount(ctx context.Context, tx pgx.Tx, a users.NewAccount, by uuid.UUID) (*users.User, error) {
	u, err := users.CreateActive(ctx, tx, a)
	if err != nil {
		return nil, err
	}
	return u, admin.Repository{}.GrantRole(ctx, tx, u.ID, admin.RoleCustomer, &by)
}

func ptr[T any](v T) *T { return &v }

// noSessions stands in for the auth service: these tests never sign a card in.
type noSessions struct{}

func (noSessions) StartSessionTx(context.Context, pgx.Tx, uuid.UUID, string) (*auth.TokenPair, error) {
	return &auth.TokenPair{}, nil
}

func (noSessions) RevokeSessionsTx(context.Context, pgx.Tx, uuid.UUID, string) (int64, error) {
	return 0, nil
}

func (noSessions) RemovePasskeysTx(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, string) (int64, error) {
	return 0, nil
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	svc   *reseller.Service
	cards *cards.Service
	subs  *subscriptions.Service
	lim   *limiter
	boss  *authctx.Principal
	plan  *plans.Plan
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, ctx: context.Background(), pool: pool, lim: &limiter{}}
	rbac := admin.Repository{}
	usersv := users.NewService(pool, rbac, auth.Repository{}, rbac)
	f.subs = subscriptions.NewService(pool, usersv, logger.Discard(), nil)
	var err error
	if f.cards, err = cards.NewService(cards.Config{Pool: pool, Subs: f.subs, Limiter: f.lim, Log: logger.Discard(),
		Key: make([]byte, cards.KeySize), Devices: devices.NewService(pool, usersv, f.lim, nil, nil), Sessions: noSessions{},
		Roles: rbac, CustomerRole: admin.RoleCustomer}); err != nil {
		t.Fatal(err)
	}
	f.svc = reseller.NewService(pool, f.subs, f.cards, usersv, inviter{}, rbac, f.lim, logger.Discard())
	f.boss = f.staff(admin.RoleSuperadmin)
	if f.plan, err = plans.NewService(pool).Create(f.ctx, f.boss, "monthly", plans.Fields{Name: ptr("Monthly"), DurationDays: ptr(30),
		DeviceLimit: ptr(3)}); err != nil {
		t.Fatal(err)
	}
	return f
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

func (f *fixture) staff(role string) *authctx.Principal {
	f.t.Helper()
	u := f.user()
	if err := (admin.Repository{}).GrantRole(f.ctx, f.pool, u, role, nil); err != nil {
		f.t.Fatal(err)
	}
	perms, _ := admin.Repository{}.UserPermissions(f.ctx, f.pool, u)
	return &authctx.Principal{UserID: u, Permissions: perms}
}

// newReseller creates a reseller with the plan at a wholesale price of 100
// and the given balance.
func (f *fixture) newReseller(balance int64) (*reseller.Reseller, *authctx.Principal) {
	f.t.Helper()
	u := f.user()
	r, err := f.svc.Create(f.ctx, f.boss, u, "Partner "+u.String()[:4], "BDT")
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.svc.SetPlan(f.ctx, f.boss, r.ID, f.plan.ID, 100, ptr(int64(150))); err != nil {
		f.t.Fatal(err)
	}
	if balance > 0 {
		if _, err := f.svc.Credit(f.ctx, f.boss, r.ID, balance, "prepaid"); err != nil {
			f.t.Fatal(err)
		}
	}
	return r, &authctx.Principal{UserID: u}
}

// activeCustomer invites a customer and activates the account.
func (f *fixture) activeCustomer(p *authctx.Principal) uuid.UUID {
	f.t.Helper()
	c, err := f.svc.InviteCustomer(f.ctx, p, uuid.NewString()+"@Example.com")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(f.ctx, f.pool, c.UserID); err != nil {
		f.t.Fatal(err)
	}
	return c.UserID
}

func (f *fixture) reconciled() {
	f.t.Helper()
	bad, err := reseller.Reconcile(f.ctx, f.pool)
	if err != nil || len(bad) != 0 {
		f.t.Fatalf("wallets do not reconcile: %v %v", bad, err)
	}
}

func TestAdministration(t *testing.T) {
	f := newFixture(t)
	support := f.staff(admin.RoleSupport)
	u := f.user()
	if _, err := f.svc.Create(f.ctx, support, u, "X", "BDT"); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("support creates: %v", err)
	}
	if _, err := f.svc.Create(f.ctx, f.boss, f.boss.UserID, "Me", "BDT"); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("self: %v", err)
	}
	if _, err := f.svc.Create(f.ctx, f.boss, u, "X", "bdt"); err == nil {
		t.Fatal("lower-case currency accepted")
	}
	r, err := f.svc.Create(f.ctx, f.boss, u, " Partner One ", "BDT")
	if err != nil || r.Name != "Partner One" || r.BalanceMinor != 0 || r.Status != reseller.StatusActive {
		t.Fatalf("create: %+v %v", r, err)
	}
	if _, err := f.svc.Create(f.ctx, f.boss, u, "Again", "BDT"); !errors.Is(err, reseller.ErrExists) {
		t.Fatalf("twice: %v", err)
	}
	var roles int
	_ = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM user_roles ur JOIN roles r ON r.id = ur.role_id WHERE ur.user_id = $1 AND r.name = 'reseller'`, u).Scan(&roles)
	if roles != 1 {
		t.Fatal("reseller role not granted")
	}
	// Wallet changes: credit, adjustments, never negative, reason required.
	if _, err := f.svc.Credit(f.ctx, f.boss, r.ID, 0, "zero"); !errors.Is(err, reseller.ErrInvalidAmount) {
		t.Fatalf("zero credit: %v", err)
	}
	if _, err := f.svc.Credit(f.ctx, f.boss, r.ID, 500, ""); err == nil {
		t.Fatal("credit without a reason")
	}
	if tx, err := f.svc.Credit(f.ctx, f.boss, r.ID, 500, "bank transfer 42"); err != nil || tx.BalanceAfter != 500 {
		t.Fatalf("credit: %+v %v", tx, err)
	}
	if _, err := f.svc.Adjust(f.ctx, f.boss, r.ID, -501, "too much"); !errors.Is(err, reseller.ErrInsufficientBalance) {
		t.Fatalf("negative balance: %v", err)
	}
	if tx, err := f.svc.Adjust(f.ctx, f.boss, r.ID, -200, "correction"); err != nil || tx.BalanceAfter != 300 {
		t.Fatalf("adjust: %+v %v", tx, err)
	}
	// The reseller cannot change its own wallet even with admin rights.
	rp := &authctx.Principal{UserID: u, Permissions: f.boss.Permissions}
	if _, err := f.svc.Credit(f.ctx, rp, r.ID, 1000, "self"); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("self-credit: %v", err)
	}
	// Plans and prices.
	if _, err := f.svc.SetPlan(f.ctx, f.boss, r.ID, f.plan.ID, 100, ptr(int64(50))); !errors.Is(err, reseller.ErrInvalidAmount) {
		t.Fatalf("retail below wholesale: %v", err)
	}
	if pl, err := f.svc.SetPlan(f.ctx, f.boss, r.ID, f.plan.ID, 100, nil); err != nil || pl.WholesaleMinor != 100 {
		t.Fatalf("set plan: %+v %v", pl, err)
	}
	if err := f.svc.RemovePlan(f.ctx, f.boss, r.ID, f.plan.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemovePlan(f.ctx, f.boss, r.ID, f.plan.ID); !errors.Is(err, reseller.ErrPlanNotOffered) {
		t.Fatalf("remove twice: %v", err)
	}
	// Suspension.
	if _, err := f.svc.SetStatus(f.ctx, f.boss, r.ID, true, ""); err == nil {
		t.Fatal("suspension without a reason")
	}
	if got, err := f.svc.SetStatus(f.ctx, f.boss, r.ID, true, "unpaid"); err != nil || got.Status != reseller.StatusSuspended {
		t.Fatalf("suspend: %+v %v", got, err)
	}
	if _, err := f.svc.InviteCustomer(f.ctx, &authctx.Principal{UserID: u}, "c@example.com"); !errors.Is(err, reseller.ErrSuspended) {
		t.Fatalf("suspended reseller invites: %v", err)
	}
	if got, err := f.svc.SetStatus(f.ctx, f.boss, r.ID, false, ""); err != nil || got.Status != reseller.StatusActive {
		t.Fatalf("reactivate: %+v %v", got, err)
	}
	if list, next, err := f.svc.AdminList(f.ctx, support, reseller.ListFilter{}); err != nil || len(list) != 1 || next != nil {
		t.Fatalf("support lists: %v %v %v", list, next, err)
	}
	f.reconciled()
}

func TestSalesScopeAndWallet(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(250)
	_, other := f.newReseller(1000)

	// Not a reseller.
	if _, err := f.svc.Me(f.ctx, &authctx.Principal{UserID: f.user()}); !errors.Is(err, reseller.ErrNotReseller) {
		t.Fatalf("not a reseller: %v", err)
	}
	// Invitations create new accounts only.
	existing := f.user()
	var email string
	_ = f.pool.QueryRow(f.ctx, `SELECT email FROM users WHERE id = $1`, existing).Scan(&email)
	if _, err := f.svc.InviteCustomer(f.ctx, rp, email); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("existing account: %v", err)
	}
	if _, err := f.svc.InviteCustomer(f.ctx, rp, "not an address"); err == nil {
		t.Fatal("bad address accepted")
	}
	cust := f.activeCustomer(rp)

	// Scope: another reseller cannot see or sell to this customer.
	if _, _, err := f.svc.Customer(f.ctx, other, cust); !errors.Is(err, reseller.ErrCustomerNotFound) {
		t.Fatalf("foreign customer: %v", err)
	}
	if _, err := f.svc.SellTerm(f.ctx, other, cust, f.plan.ID); !errors.Is(err, reseller.ErrCustomerNotFound) {
		t.Fatalf("selling to a foreign customer: %v", err)
	}
	if _, err := f.svc.SellTerm(f.ctx, rp, existing, f.plan.ID); !errors.Is(err, reseller.ErrCustomerNotFound) {
		t.Fatalf("selling to a non-customer: %v", err)
	}
	// Plans not offered.
	unoffered, _ := plans.NewService(f.pool).Create(f.ctx, f.boss, "yearly", plans.Fields{Name: ptr("Yearly"), DurationDays: ptr(365), DeviceLimit: ptr(3)})
	if _, err := f.svc.SellTerm(f.ctx, rp, cust, unoffered.ID); !errors.Is(err, reseller.ErrPlanNotOffered) {
		t.Fatalf("plan not offered: %v", err)
	}

	// Sell, then extend; the wallet pays the wholesale price each time.
	sale, err := f.svc.SellTerm(f.ctx, rp, cust, f.plan.ID)
	if err != nil || !sale.Created || sale.Subscription.Source != subscriptions.SourceReseller || sale.Transaction.BalanceAfter != 150 ||
		*sale.Transaction.MarginMinor != 50 {
		t.Fatalf("sale: %+v %v", sale, err)
	}
	sale2, err := f.svc.SellTerm(f.ctx, rp, cust, f.plan.ID)
	if err != nil || sale2.Created || sale2.Transaction.BalanceAfter != 50 ||
		!sale2.Subscription.EndsAt.Equal(sale.Subscription.EndsAt.Add(30*24*time.Hour)) {
		t.Fatalf("extension: %+v %v", sale2, err)
	}
	// Not enough money: nothing changes.
	if _, err := f.svc.SellTerm(f.ctx, rp, cust, f.plan.ID); !errors.Is(err, reseller.ErrInsufficientBalance) {
		t.Fatalf("insufficient balance: %v", err)
	}
	if sub, _ := f.subs.Current(f.ctx, cust); !sub.EndsAt.Equal(sale2.Subscription.EndsAt) {
		t.Fatal("subscription extended without payment")
	}
	if me, _ := f.svc.Me(f.ctx, rp); me.BalanceMinor != 50 || me.ID != r.ID {
		t.Fatalf("balance: %+v", me)
	}
	list, _, err := f.svc.Customers(f.ctx, rp, reseller.CustomerFilter{})
	if err != nil || len(list) != 1 || list[0].UserID != cust {
		t.Fatalf("customers: %v %v", list, err)
	}
	if txs, _ := f.svc.Transactions(f.ctx, rp, reseller.TransactionFilter{}); len(txs) != 3 { // credit + two sales
		t.Fatalf("ledger: %d rows", len(txs))
	}
	f.reconciled()
}

func TestConcurrentPurchasesNeverOverdraw(t *testing.T) {
	f := newFixture(t)
	_, rp := f.newReseller(500) // five terms at 100
	var custs []uuid.UUID
	for range 12 {
		custs = append(custs, f.activeCustomer(rp))
	}
	var ok, poor atomic.Int64
	var wg sync.WaitGroup
	for _, c := range custs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.svc.SellTerm(f.ctx, rp, c, f.plan.ID)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, reseller.ErrInsufficientBalance):
				poor.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	// Card purchases race the sales too.
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.svc.BuyCards(f.ctx, rp, "Race", f.plan.ID, 1)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, reseller.ErrInsufficientBalance):
				poor.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	me, _ := f.svc.Me(f.ctx, rp)
	if ok.Load() != 5 || poor.Load() != 10 || me.BalanceMinor != 0 {
		t.Fatalf("ok=%d poor=%d balance=%d", ok.Load(), poor.Load(), me.BalanceMinor)
	}
	f.reconciled()
}

// staffBatch makes a staff batch, which a second administrator approves
// (a superadmin's is approved when it is made, ADR-0041).
func (f *fixture) staffBatch(actor *authctx.Principal, name string, planID uuid.UUID, n int) (*cards.Batch, []string, error) {
	b, numbers, err := f.cards.CreateBatch(f.ctx, actor, cards.NewBatch{Name: name, PlanID: planID, Count: n})
	if err != nil {
		return nil, nil, err
	}
	if b.Status != cards.BatchPending {
		return b, numbers, nil
	}
	if b, err = f.cards.ApproveBatch(f.ctx, f.staff(admin.RoleAdmin), b.ID, "checked"); err != nil {
		return nil, nil, err
	}
	return b, numbers, nil
}

func TestCardBatchesAndRedemption(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(1000)
	support := f.staff(admin.RoleSupport)
	if _, _, err := f.staffBatch(support, "x", f.plan.ID, 1); !errors.Is(err, cards.ErrForbidden) {
		t.Fatalf("support creates: %v", err)
	}
	for _, bad := range []cards.NewBatch{{Name: "x", PlanID: f.plan.ID, Count: cards.MaxBatch + 1}, {Name: " ", PlanID: f.plan.ID, Count: 1},
		{Name: strings.Repeat("n", 101), PlanID: f.plan.ID, Count: 1}} {
		if _, _, err := f.cards.CreateBatch(f.ctx, f.boss, bad); err == nil {
			t.Fatalf("invalid batch accepted: %+v", bad)
		}
	}
	batch, numbers, err := f.staffBatch(f.boss, " Promo ", f.plan.ID, 5)
	if err != nil || len(numbers) != 5 || batch.Counts.NotActive != 5 || batch.Name != "Promo" || batch.PlanDays != 30 || batch.Status != cards.BatchActive {
		t.Fatalf("batch: %+v %v %v", batch, numbers, err)
	}
	// Plaintext numbers are stored nowhere.
	for _, c := range numbers {
		var n int
		_ = f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM cards WHERE encode(code_hash, 'escape') LIKE '%' || $1 || '%')
			+ (SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%')
			+ (SELECT count(*) FROM jobs WHERE payload::text LIKE '%' || $1 || '%')`, c).Scan(&n)
		if n != 0 {
			t.Fatalf("plaintext number stored: %s", c)
		}
	}

	cust := &authctx.Principal{UserID: f.user()}
	red, err := f.cards.Redeem(f.ctx, cust, " "+numbers[0]+" ")
	if err != nil || !red.Created || red.Subscription.Source != subscriptions.SourceCard {
		t.Fatalf("redeem: %+v %v", red, err)
	}
	// Every unusable number answers the same error.
	typo := []byte(numbers[1])
	typo[3] = '0' + (typo[3]-'0'+1)%10
	for _, bad := range []string{numbers[0], "not-a-card", numbers[1][:4] + "-" + numbers[1][4:], string(typo)} {
		if _, err := f.cards.Redeem(f.ctx, cust, bad); !errors.Is(err, cards.ErrInvalidCard) {
			t.Fatalf("Redeem(%q): %v", bad, err)
		}
	}
	// A second card of the same plan extends.
	red2, err := f.cards.Redeem(f.ctx, cust, numbers[1])
	if err != nil || red2.Created || !red2.Subscription.EndsAt.Equal(red.Subscription.EndsAt.Add(30*24*time.Hour)) {
		t.Fatalf("extend: %+v %v", red2, err)
	}
	// Another plan while subscribed: refused, and the card stays usable.
	other, _ := plans.NewService(f.pool).Create(f.ctx, f.boss, "weekly", plans.Fields{Name: ptr("Weekly"), DurationDays: ptr(7), DeviceLimit: ptr(1)})
	_, onumbers, _ := f.staffBatch(f.boss, "Weekly", other.ID, 1)
	if _, err := f.cards.Redeem(f.ctx, cust, onumbers[0]); !errors.Is(err, subscriptions.ErrPlanChange) {
		t.Fatalf("other plan: %v", err)
	}
	if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.user()}, onumbers[0]); err != nil {
		t.Fatalf("card unusable after a refused redemption: %v", err)
	}

	// Suspension stops unused cards until the batch is reactivated;
	// removal stops them for good.
	if _, err := f.cards.SuspendBatch(f.ctx, support, batch.ID, "audit"); !errors.Is(err, cards.ErrForbidden) {
		t.Fatalf("support suspends: %v", err)
	}
	got, err := f.cards.SuspendBatch(f.ctx, f.boss, batch.ID, "lost box")
	if err != nil || got.Status != cards.BatchSuspended || got.Counts.Suspended != 3 || got.Counts.Active != 2 {
		t.Fatalf("suspend: %+v %v", got, err)
	}
	if _, err := f.cards.SuspendBatch(f.ctx, f.boss, batch.ID, "again"); !errors.Is(err, cards.ErrBatchState) {
		t.Fatalf("suspend twice: %v", err)
	}
	if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.user()}, numbers[2]); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("suspended: %v", err)
	}
	if got, err := f.cards.ReactivateBatch(f.ctx, f.boss, batch.ID, "found"); err != nil || got.Status != cards.BatchActive {
		t.Fatalf("reactivate: %+v %v", got, err)
	}
	if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.user()}, numbers[2]); err != nil {
		t.Fatalf("after reactivation: %v", err)
	}
	got, err = f.cards.RemoveBatch(f.ctx, f.boss, batch.ID, "printing error")
	if err != nil || got.Status != cards.BatchRemoved || got.Counts.Removed != 2 {
		t.Fatalf("remove: %+v %v", got, err)
	}
	for _, change := range []func() (*cards.Batch, error){
		func() (*cards.Batch, error) { return f.cards.ReactivateBatch(f.ctx, f.boss, batch.ID, "x") },
		func() (*cards.Batch, error) { return f.cards.SuspendBatch(f.ctx, f.boss, batch.ID, "x") },
		func() (*cards.Batch, error) { return f.cards.RemoveBatch(f.ctx, f.boss, batch.ID, "x") },
	} {
		if _, err := change(); !errors.Is(err, cards.ErrBatchRemoved) {
			t.Fatalf("change of a removed batch: %v", err)
		}
	}
	if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.user()}, numbers[3]); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("removed: %v", err)
	}
	// Removed batches leave the default listing and the statistics.
	if list, _ := f.cards.AdminListBatches(f.ctx, support, cards.BatchFilter{}); len(list) != 1 || list[0].Name != "Weekly" {
		t.Fatalf("default listing: %+v", list)
	}
	if list, _ := f.cards.AdminListBatches(f.ctx, support, cards.BatchFilter{Status: cards.BatchRemoved}); len(list) != 1 {
		t.Fatalf("removed listing: %+v", list)
	}
	if st, err := f.cards.AdminStats(f.ctx, support, cards.Issuer{}); err != nil || st.Batches != 1 || st.Cards != 1 || st.Active != 1 {
		t.Fatalf("stats: %+v %v", st, err)
	}

	// Reseller batches debit the wallet; the numbers work; listings are
	// scoped.
	bought, err := f.svc.BuyCards(f.ctx, rp, "Shop", f.plan.ID, 3)
	if err != nil || len(bought.Numbers) != 3 || bought.BalanceBefore != 1000 || bought.Transaction.AmountMinor != -300 ||
		bought.Transaction.BalanceAfter != 700 || bought.Transaction.Kind != "card_batch" || *bought.Transaction.CardBatchID != bought.Batch.ID {
		t.Fatalf("reseller batch: %+v %v", bought, err)
	}
	// The wallet paid for it, so it needs no approval.
	if bought.Batch.Status != cards.BatchActive || bought.Batch.ApprovedAt == nil || bought.Batch.ApprovedBy != nil {
		t.Fatalf("reseller batch approval: %+v", bought.Batch)
	}
	if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.user()}, bought.Numbers[0]); err != nil {
		t.Fatalf("reseller card: %v", err)
	}
	if list, _ := f.svc.CardBatches(f.ctx, rp, cards.BatchFilter{}); len(list) != 1 || list[0].Counts.Active != 1 || list[0].Counts.NotActive != 2 {
		t.Fatalf("reseller batches: %+v", list)
	}
	if st, _ := f.svc.CardStats(f.ctx, rp); st.Batches != 1 || st.Cards != 3 || st.Active != 1 || st.NotActive != 2 {
		t.Fatalf("reseller stats: %+v", st)
	}
	if list, _ := f.svc.Cards(f.ctx, rp, cards.CardFilter{Status: cards.NotActive}); len(list) != 2 {
		t.Fatalf("reseller cards: %+v", list)
	}
	if _, err := f.svc.CardBatch(f.ctx, rp, got.ID); !errors.Is(err, cards.ErrNotFound) {
		t.Fatalf("another issuer's batch: %v", err)
	}
	if list, _ := f.cards.AdminListBatches(f.ctx, support, cards.BatchFilter{Issuer: cards.Issuer{ResellerID: r.ID}}); len(list) != 1 || list[0].ResellerName == nil {
		t.Fatalf("filter by reseller: %+v", list)
	}
	if list, _ := f.cards.AdminListBatches(f.ctx, support, cards.BatchFilter{Issuer: cards.Issuer{Staff: true}, Query: "week"}); len(list) != 1 {
		t.Fatalf("staff batches named week: %+v", list)
	}
	// Card search: the full number, or its last digits.
	if list, _ := f.cards.AdminListCards(f.ctx, support, cards.CardFilter{Query: bought.Numbers[1]}); len(list) != 1 || list[0].Hint != bought.Numbers[1][8:] {
		t.Fatalf("search by number: %+v", list)
	}
	if list, _ := f.cards.AdminListCards(f.ctx, support, cards.CardFilter{Query: bought.Numbers[1][8:]}); len(list) < 1 {
		t.Fatalf("search by last digits: %+v", list)
	}
	f.reconciled()
}

func TestAdminIssuesCardsForReseller(t *testing.T) {
	f := newFixture(t)
	r, _ := f.newReseller(250)
	clerk := f.staff(admin.RoleSupport)
	if _, err := f.svc.IssueCards(f.ctx, clerk, r.ID, reseller.CardOrder{Name: "x", PlanID: f.plan.ID, Count: 1}); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("without cards:write: %v", err)
	}
	if _, err := f.svc.IssueCards(f.ctx, f.boss, r.ID, reseller.CardOrder{Name: "Too many", PlanID: f.plan.ID, Count: 3}); !errors.Is(err, reseller.ErrInsufficientBalance) {
		t.Fatalf("over the balance: %v", err)
	}
	buy, err := f.svc.IssueCards(f.ctx, f.boss, r.ID, reseller.CardOrder{Name: "Counter", PlanID: f.plan.ID, Count: 2, Reference: "desk-1"})
	if err != nil || buy.BalanceBefore != 250 || buy.Transaction.BalanceAfter != 50 || *buy.Batch.ResellerID != r.ID {
		t.Fatalf("issue: %+v %v", buy, err)
	}
	// Repeated: the same batch, and nothing is paid.
	again, err := f.svc.IssueCards(f.ctx, f.boss, r.ID, reseller.CardOrder{Name: "Counter", PlanID: f.plan.ID, Count: 2, Reference: " desk-1 "})
	if err != nil || !again.Replayed || again.Batch.ID != buy.Batch.ID || !slices.Equal(again.Numbers, buy.Numbers) {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	if _, err := f.svc.IssueCards(f.ctx, clerk, r.ID, reseller.CardOrder{Name: "Counter", PlanID: f.plan.ID, Count: 2, Reference: "desk-1"}); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("repeat without cards:write: %v", err)
	}
	if _, err := f.svc.IssueCards(f.ctx, f.boss, r.ID, reseller.CardOrder{Name: "Counter", PlanID: f.plan.ID, Count: 1, Reference: "desk-1"}); !errors.Is(err, reseller.ErrReferenceUsed) {
		t.Fatalf("another order with the reference: %v", err)
	}
	// The reference is the reseller's: another one can have the same.
	other, _ := f.newReseller(500)
	if o, err := f.svc.IssueCards(f.ctx, f.boss, other.ID, reseller.CardOrder{Name: "Counter", PlanID: f.plan.ID, Count: 2, Reference: "desk-1"}); err != nil || o.Replayed || o.Batch.ID == buy.Batch.ID {
		t.Fatalf("another reseller: %+v %v", o, err)
	}
	f.reconciled()
}

func TestParallelRedemptionOneWinner(t *testing.T) {
	f := newFixture(t)
	_, numbers, err := f.staffBatch(f.boss, "One", f.plan.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var won, lost atomic.Int64
	var wg sync.WaitGroup
	for range 10 {
		u := &authctx.Principal{UserID: f.user()}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.cards.Redeem(f.ctx, u, numbers[0])
			switch {
			case err == nil:
				won.Add(1)
			case errors.Is(err, cards.ErrInvalidCard):
				lost.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var subs int
	_ = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM subscriptions WHERE source = 'card'`).Scan(&subs)
	if won.Load() != 1 || lost.Load() != 9 || subs != 1 {
		t.Fatalf("won=%d lost=%d subscriptions=%d", won.Load(), lost.Load(), subs)
	}
}

func TestRedemptionRateLimits(t *testing.T) {
	f := newFixture(t)
	f.lim.max = 3
	u := &authctx.Principal{UserID: f.user()}
	for i := range 3 {
		if _, err := f.cards.Redeem(f.ctx, u, "guess"); !errors.Is(err, cards.ErrInvalidCard) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	var ex *ratelimit.ExceededError
	if _, err := f.cards.Redeem(f.ctx, u, "guess"); !errors.As(err, &ex) {
		t.Fatalf("fourth attempt: %v", err)
	}
}

func TestDeletedAccountSuspendsReseller(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(1000)
	cust := f.activeCustomer(rp)
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error { return f.svc.AccountDeleted(f.ctx, tx, r.UserID) }); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.AdminGet(f.ctx, f.boss, r.ID)
	if err != nil || got.Status != reseller.StatusSuspended || got.SuspendReason == nil {
		t.Fatalf("after deletion: %+v %v", got, err)
	}
	if _, err := f.svc.SellTerm(f.ctx, rp, cust, f.plan.ID); !errors.Is(err, reseller.ErrSuspended) {
		t.Fatalf("sale by a suspended reseller: %v", err)
	}
	// A second call (already suspended) changes nothing.
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error { return f.svc.AccountDeleted(f.ctx, tx, r.UserID) }); err != nil {
		t.Fatal(err)
	}
	f.reconciled()
}

// Administrative wallet actions and the reseller's own purchases lock the
// same rows in the same order: running them concurrently never deadlocks.
func TestAdministrationAndPurchasesDoNotDeadlock(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(100_000)
	cust := f.activeCustomer(rp)
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := range 25 {
		wg.Add(3)
		go func() {
			defer wg.Done()
			_, err := f.svc.Credit(f.ctx, f.boss, r.ID, 10, "top-up")
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, err := f.svc.BuyCards(f.ctx, rp, "Race", f.plan.ID, 1)
			errs <- err
		}()
		go func() {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				_, err = f.svc.SellTerm(f.ctx, rp, cust, f.plan.ID)
			} else {
				_, err = f.svc.Rename(f.ctx, f.boss, r.ID, fmt.Sprintf("Partner %d", i))
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent wallet operation: %v", err)
		}
	}
	f.reconciled()
}

func TestRedemptionEligibilityAndSelfGrant(t *testing.T) {
	f := newFixture(t)
	_, numbers, err := f.staffBatch(f.boss, "Two", f.plan.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	// The creator of a staff batch cannot redeem it, and gets the uniform
	// answer.
	if _, err := f.cards.Redeem(f.ctx, f.boss, numbers[0]); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("creator redeeming: %v", err)
	}
	// An inactive account is refused before the number is looked up: the
	// answer is the same for a valid and an unusable number.
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	pending := &authctx.Principal{UserID: u.ID}
	suspended, dead, err := f.staffBatch(f.boss, "Dead", f.plan.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.cards.SuspendBatch(f.ctx, f.boss, suspended.ID, "test"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{numbers[1], dead[0]} {
		if _, err := f.cards.Redeem(f.ctx, pending, n); !errors.Is(err, subscriptions.ErrAccountNotEligible) {
			t.Fatalf("pending account, number %q: %v", n, err)
		}
	}
	// Both numbers remain usable by an eligible customer.
	for _, n := range numbers {
		if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.user()}, n); err != nil {
			t.Fatalf("redeem %q: %v", n, err)
		}
	}
}

// Plan default reseller prices (00027): offered to every reseller in the
// currency, overridden by a reseller's own price, which can be removed again.
func TestDefaultAndOwnResellerPrices(t *testing.T) {
	f := newFixture(t)
	ps := plans.NewService(f.pool)
	weekly, err := ps.Create(f.ctx, f.boss, "weekly", plans.Fields{Name: ptr("Weekly"), DurationDays: ptr(7), DeviceLimit: ptr(1),
		ResellerPrices: &[]plans.ResellerPrice{{Currency: "bdt", WholesaleMinor: 40, RetailMinor: ptr(int64(60))}, {Currency: "USD", WholesaleMinor: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(weekly.ResellerPrices) != 2 || weekly.ResellerPrices[0].Currency != "BDT" || weekly.ResellerPrices[0].WholesaleMinor != 40 {
		t.Fatalf("reseller prices %+v", weekly.ResellerPrices)
	}
	r, rp := f.newReseller(1000) // offered f.plan at its own price 100
	find := func(list []*reseller.Plan, id uuid.UUID) *reseller.Plan {
		for _, p := range list {
			if p.PlanID == id {
				return p
			}
		}
		return nil
	}

	// The default reaches every BDT reseller without any per-reseller setup.
	list, err := f.svc.Plans(f.ctx, rp)
	if err != nil {
		t.Fatal(err)
	}
	w := find(list, weekly.ID)
	if w == nil || w.Custom || w.WholesaleMinor != 40 || w.RetailMinor == nil || *w.RetailMinor != 60 ||
		w.DefaultWholesaleMinor == nil || *w.DefaultWholesaleMinor != 40 {
		t.Fatalf("default offer %+v", w)
	}
	if m := find(list, f.plan.ID); m == nil || !m.Custom || m.WholesaleMinor != 100 || m.DefaultWholesaleMinor != nil {
		t.Fatalf("own price without a default %+v", m)
	}
	cust := f.activeCustomer(rp)
	if _, err := f.svc.SellTerm(f.ctx, rp, cust, weekly.ID); err != nil {
		t.Fatal(err)
	}
	bal := func() int64 {
		me, err := f.svc.Me(f.ctx, rp)
		if err != nil {
			t.Fatal(err)
		}
		return me.BalanceMinor
	}
	if b := bal(); b != 960 {
		t.Fatalf("balance after a sale at the default: %d", b)
	}

	// The reseller's own price overrides the default.
	if _, err := f.svc.SetPlan(f.ctx, f.boss, r.ID, weekly.ID, 30, nil); err != nil {
		t.Fatal(err)
	}
	list, _ = f.svc.AdminPlans(f.ctx, f.boss, r.ID)
	if w := find(list, weekly.ID); w == nil || !w.Custom || w.WholesaleMinor != 30 || w.RetailMinor != nil || *w.DefaultWholesaleMinor != 40 {
		t.Fatalf("override %+v", w)
	}
	if _, err := f.svc.SellTerm(f.ctx, rp, cust, weekly.ID); err != nil {
		t.Fatal(err)
	}
	if b := bal(); b != 930 {
		t.Fatalf("balance after a sale at the own price: %d", b)
	}

	// Changing the plan's default does not touch the override.
	if _, err := ps.Update(f.ctx, f.boss, weekly.ID, plans.Fields{ResellerPrices: &[]plans.ResellerPrice{{Currency: "BDT", WholesaleMinor: 45}}}); err != nil {
		t.Fatal(err)
	}
	list, _ = f.svc.Plans(f.ctx, rp)
	if w := find(list, weekly.ID); w.WholesaleMinor != 30 || *w.DefaultWholesaleMinor != 45 {
		t.Fatalf("override after a default change %+v", w)
	}

	// Removing the override returns to the default; removing a price with no
	// default stops the offer.
	if err := f.svc.RemovePlan(f.ctx, f.boss, r.ID, weekly.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemovePlan(f.ctx, f.boss, r.ID, f.plan.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = f.svc.Plans(f.ctx, rp)
	if w := find(list, weekly.ID); w == nil || w.Custom || w.WholesaleMinor != 45 {
		t.Fatalf("after removing the override %+v", w)
	}
	if find(list, f.plan.ID) != nil {
		t.Fatal("a plan without a default is still offered after its own price was removed")
	}
	if err := f.svc.RemovePlan(f.ctx, f.boss, r.ID, weekly.ID); !errors.Is(err, reseller.ErrPlanNotOffered) {
		t.Fatalf("removing a missing own price: %v", err)
	}

	// Another currency's default does not apply; archived plans drop out.
	usd, err := f.svc.Create(f.ctx, f.boss, f.user(), "Dollar shop", "USD")
	if err != nil {
		t.Fatal(err)
	}
	usdList, _ := f.svc.AdminPlans(f.ctx, f.boss, usd.ID)
	if w := find(usdList, weekly.ID); w != nil {
		t.Fatalf("the USD default was removed by the BDT-only update, still offered: %+v", w)
	}
	archived := plans.StatusArchived
	if _, err := ps.Update(f.ctx, f.boss, weekly.ID, plans.Fields{Status: &archived}); err != nil {
		t.Fatal(err)
	}
	list, _ = f.svc.Plans(f.ctx, rp)
	if find(list, weekly.ID) != nil {
		t.Fatal("an archived plan is still offered at its default")
	}
	if _, err := f.svc.SellTerm(f.ctx, rp, cust, weekly.ID); !errors.Is(err, reseller.ErrPlanNotOffered) {
		t.Fatalf("selling an archived default: %v", err)
	}
	f.reconciled()

	// Validation of the defaults.
	for _, bad := range [][]plans.ResellerPrice{
		{{Currency: "TAKA", WholesaleMinor: 1}},
		{{Currency: "BDT", WholesaleMinor: -1}},
		{{Currency: "BDT", WholesaleMinor: 50, RetailMinor: ptr(int64(49))}},
		{{Currency: "BDT", WholesaleMinor: 1}, {Currency: "bdt", WholesaleMinor: 2}},
	} {
		if _, err := ps.Update(f.ctx, f.boss, f.plan.ID, plans.Fields{ResellerPrices: &bad}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestResellerCards(t *testing.T) {
	f := newFixture(t)
	_, rp := f.newReseller(1000)
	_, other := f.newReseller(1000)
	bought, err := f.svc.BuyCards(f.ctx, rp, "Shop", f.plan.ID, 2)
	if err != nil || len(bought.Numbers) != 2 || bought.Transaction.AmountMinor != -200 {
		t.Fatalf("card batch: %+v %v", bought, err)
	}
	if !strings.Contains(bought.Transaction.Description, "2 scratch cards") {
		t.Fatalf("description %q", bought.Transaction.Description)
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dev := &devices.Input{Name: "Phone", Platform: "android", PublicKey: base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())}
	a, err := f.cards.Activate(f.ctx, bought.Numbers[0], dev)
	if err != nil {
		t.Fatal(err)
	}
	// Another reseller cannot reset it, by number or by ID.
	if _, err := f.svc.ResetCard(f.ctx, other, bought.Numbers[0], uuid.Nil, "lost phone"); !errors.Is(err, cards.ErrCardNotFound) {
		t.Fatalf("reset by another reseller: %v", err)
	}
	if _, err := f.svc.ResetCard(f.ctx, other, "", a.CardID, "lost phone"); !errors.Is(err, cards.ErrCardNotFound) {
		t.Fatalf("reset by ID by another reseller: %v", err)
	}
	res, err := f.svc.ResetCard(f.ctx, rp, "", a.CardID, "lost phone")
	if err != nil || res.ResetCount != 1 || res.DevicesRevoked != 1 {
		t.Fatalf("reset: %+v %v", res, err)
	}
	if list, _ := f.svc.Cards(f.ctx, rp, cards.CardFilter{Status: cards.Active}); len(list) != 1 || !list[0].RebindPending {
		t.Fatalf("card after reset: %+v", list)
	}
	f.reconciled()
}

// TestResellerCardOwners: a reseller's card listing shows each used card's
// owner: the full address and the account's id for the reseller's own
// customers, no id and a partly hidden address for anyone else; a card
// account as "card" and a deleted account as "deleted", both without an
// address (ADR-0041, amended 2026-12-18).
func TestResellerCardOwners(t *testing.T) {
	f := newFixture(t)
	_, rp := f.newReseller(10000)
	_, other := f.newReseller(10000)
	bought, err := f.svc.BuyCards(f.ctx, rp, "Shop", f.plan.ID, 5)
	if err != nil {
		t.Fatal(err)
	}
	// [0]: own customer; [1]: a stranger; [2]: a card account; [3]: an own
	// customer deleted since; [4]: never used.
	cust, stranger, gone := f.activeCustomer(rp), f.user(), f.activeCustomer(rp)
	for i, u := range map[int]uuid.UUID{0: cust, 1: stranger, 3: gone} {
		if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: u}, bought.Numbers[i]); err != nil {
			t.Fatalf("redeem %d: %v", i, err)
		}
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	act, err := f.cards.Activate(f.ctx, bought.Numbers[2], &devices.Input{Name: "Phone", Platform: "android",
		PublicKey: base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())})
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Anonymise(f.ctx, f.pool, gone); err != nil {
		t.Fatal(err)
	}
	custUser, err := users.GetByID(f.ctx, f.pool, cust)
	if err != nil {
		t.Fatal(err)
	}
	strangerUser, err := users.GetByID(f.ctx, f.pool, stranger)
	if err != nil {
		t.Fatal(err)
	}

	list, err := f.svc.Cards(f.ctx, rp, cards.CardFilter{BatchID: bought.Batch.ID})
	if err != nil || len(list) != 5 {
		t.Fatalf("cards: %d %v", len(list), err)
	}
	c := map[int]*cards.Card{}
	for _, x := range list {
		c[x.Serial] = x
	}
	if a := c[1].Account; a == nil || a.Kind != cards.AccountKindEmail || a.ID == nil || *a.ID != cust || a.Email == nil ||
		*a.Email != custUser.Email {
		t.Fatalf("own customer: %+v", a)
	}
	if a := c[2].Account; a == nil || a.Kind != cards.AccountKindEmail || a.ID != nil || a.Email == nil ||
		*a.Email != cards.MaskEmail(strangerUser.Email) || strings.Contains(*a.Email, strangerUser.Email[:8]) {
		t.Fatalf("stranger: %+v", a)
	}
	if a := c[3].Account; a == nil || a.Kind != cards.AccountKindCard || a.ID != nil || a.Email != nil {
		t.Fatalf("card account %s: %+v", act.UserID, a)
	}
	if a := c[4].Account; a == nil || a.Kind != cards.AccountKindDeleted || a.Email != nil || a.ID == nil || *a.ID != gone {
		t.Fatalf("deleted customer: %+v", a)
	}
	if c[5].Account != nil {
		t.Fatalf("unused card has an owner: %+v", c[5].Account)
	}
	// Another reseller does not see these cards at all.
	if l, err := f.svc.Cards(f.ctx, other, cards.CardFilter{BatchID: bought.Batch.ID}); err != nil || len(l) != 0 {
		t.Fatalf("another reseller's listing: %d %v", len(l), err)
	}
}

// TestResellerRevealsUnusedCard: a reseller shows the number of one unused
// card of their own batches; any other card is 404 (not found) or 409 (not
// unused); the limit is shared with the administrators' reveal (ADR-0041,
// amended 2026-12-18).
func TestResellerRevealsUnusedCard(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(10000)
	_, other := f.newReseller(10000)
	bought, err := f.svc.BuyCards(f.ctx, rp, "Shop", f.plan.ID, 4)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.Cards(f.ctx, rp, cards.CardFilter{BatchID: bought.Batch.ID})
	if err != nil || len(list) != 4 {
		t.Fatalf("cards: %d %v", len(list), err)
	}
	id := map[int]uuid.UUID{}
	for _, x := range list {
		id[x.Serial] = x.ID
	}

	rev, err := f.svc.RevealCard(f.ctx, rp, id[1])
	if err != nil || rev.Number != bought.Numbers[0] || rev.Card.ID != id[1] || rev.Card.Status != cards.NotActive {
		t.Fatalf("reveal: %+v %v", rev, err)
	}
	var count int
	var by *uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `SELECT reveal_count, revealed_by FROM cards WHERE id = $1`, id[1]).Scan(&count, &by); err != nil ||
		count != 1 || by == nil || *by != rp.UserID {
		t.Fatalf("counted: %d %v %v", count, by, err)
	}
	var actor uuid.UUID
	var resellerID, serial, raw string
	if err := f.pool.QueryRow(f.ctx, `SELECT actor_id, metadata->>'reseller_id', metadata->>'serial', metadata::text FROM audit_logs
		WHERE action = 'reseller.card_revealed' AND target_type = 'card' AND target_id = $1`, id[1].String()).
		Scan(&actor, &resellerID, &serial, &raw); err != nil || actor != rp.UserID || resellerID != r.ID.String() || serial != "1" {
		t.Fatalf("audit: %v %q %q %v", actor, resellerID, serial, err)
	}
	for _, n := range bought.Numbers {
		if strings.Contains(raw, n) {
			t.Fatal("the audit log holds a card number")
		}
	}

	// Not the caller's card: not found, as for a card that does not exist.
	_, staffNumbers, err := f.staffBatch(f.boss, "Staff", f.plan.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	staffCards, err := f.cards.AdminListCards(f.ctx, f.boss, cards.CardFilter{Query: staffNumbers[0]})
	if err != nil || len(staffCards) != 1 {
		t.Fatalf("staff card: %d %v", len(staffCards), err)
	}
	for name, try := range map[string]func() error{
		"another reseller's card": func() error { _, err := f.svc.RevealCard(f.ctx, other, id[2]); return err },
		"a staff card":            func() error { _, err := f.svc.RevealCard(f.ctx, rp, staffCards[0].ID); return err },
		"an unknown card":         func() error { _, err := f.svc.RevealCard(f.ctx, rp, uuid.New()); return err },
	} {
		if err := try(); !errors.Is(err, cards.ErrCardNotFound) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// Not unused: an activated card (its number signs in to the customer's
	// account) and a suspended one.
	if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.activeCustomer(rp)}, bought.Numbers[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.cards.SuspendCard(f.ctx, f.boss, id[3], "stolen"); err != nil {
		t.Fatal(err)
	}
	for _, card := range []uuid.UUID{id[2], id[3]} {
		if _, err := f.svc.RevealCard(f.ctx, rp, card); !errors.Is(err, cards.ErrCardState) {
			t.Fatalf("card that is not unused: %v", err)
		}
	}
	// A card made before numbers were sealed.
	if _, err := f.pool.Exec(f.ctx, `UPDATE cards SET code_sealed = NULL WHERE id = $1`, id[4]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RevealCard(f.ctx, rp, id[4]); !errors.Is(err, cards.ErrNumberUnavailable) {
		t.Fatalf("unsealed card: %v", err)
	}
	if n := f.counted(id[2]) + f.counted(id[3]) + f.counted(id[4]); n != 0 {
		t.Fatalf("refused reveals counted on cards: %d", n)
	}
	// Not a reseller.
	if _, err := f.svc.RevealCard(f.ctx, &authctx.Principal{UserID: f.user()}, id[1]); !errors.Is(err, reseller.ErrNotReseller) {
		t.Fatalf("not a reseller: %v", err)
	}

	// 20 an hour per user, shared with the administrators' reveal: the
	// same account holding cards:reveal is refused too.
	f.lim.mu.Lock()
	f.lim.hits["cards.reveal.user/"+rp.UserID.String()] = 19
	f.lim.mu.Unlock()
	if _, err := f.svc.RevealCard(f.ctx, rp, id[1]); err != nil {
		t.Fatalf("20th reveal: %v", err)
	}
	var rl *ratelimit.ExceededError
	if _, err := f.svc.RevealCard(f.ctx, rp, id[1]); !errors.As(err, &rl) {
		t.Fatalf("21st reveal: %v", err)
	}
	asAdmin := &authctx.Principal{UserID: rp.UserID, Permissions: []authctx.Permission{cards.PermReveal}}
	if _, err := f.cards.Reveal(f.ctx, asAdmin, id[1], ""); !errors.As(err, &rl) {
		t.Fatalf("administrators' reveal after the reseller's limit: %v", err)
	}

	// A suspended reseller is refused.
	if _, err := f.svc.SetStatus(f.ctx, f.boss, r.ID, true, "unpaid invoice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RevealCard(f.ctx, rp, id[1]); !errors.Is(err, reseller.ErrSuspended) {
		t.Fatalf("suspended reseller: %v", err)
	}
}

// counted reads how often a card's number was shown.
func (f *fixture) counted(card uuid.UUID) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, `SELECT reveal_count FROM cards WHERE id = $1`, card).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// count runs a count query.
func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) noAccount(email string) {
	f.t.Helper()
	if _, err := users.GetByEmail(f.ctx, f.pool, email); !errors.Is(err, users.ErrNotFound) {
		f.t.Fatalf("account %s exists (%v)", email, err)
	}
}

func TestCreateCustomer(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(250)
	const pw = "a handed over passphrase"
	planID := f.plan.ID

	// Not a reseller (a suspended one: TestAdministration).
	if _, err := f.svc.CreateCustomer(f.ctx, &authctx.Principal{UserID: f.user()}, reseller.NewCustomer{Email: "x@example.com", Password: pw}); !errors.Is(err, reseller.ErrNotReseller) {
		t.Fatalf("not a reseller: %v", err)
	}
	// Validation, before anything is created.
	for _, tc := range []struct {
		c     reseller.NewCustomer
		field string
	}{
		{reseller.NewCustomer{Email: "bad address", Password: pw}, "email"},
		{reseller.NewCustomer{Email: "v@example.com", Password: "short"}, "password"},
		{reseller.NewCustomer{Email: "v@example.com", Name: " \t "}, "name"},
		{reseller.NewCustomer{Email: "v@example.com", PlanID: &planID}, "plan_id"},
	} {
		var ve *users.ValidationError
		if _, err := f.svc.CreateCustomer(f.ctx, rp, tc.c); !errors.As(err, &ve) || ve.Fields[0].Field != tc.field {
			t.Fatalf("%+v: %v", tc.c, err)
		}
	}
	f.noAccount("v@example.com")

	// With a password and a plan: one transaction, wallet debited.
	c, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "Karim@Example.com", Name: " Karim ", Password: pw, PlanID: &planID})
	if err != nil || c.Status != users.StatusActive || c.Email != "karim@example.com" {
		t.Fatalf("create: %+v %v", c, err)
	}
	u, _ := users.GetByID(f.ctx, f.pool, c.UserID)
	if !u.EmailVerified() || u.PasswordHash == users.NoPassword || u.Profile.DisplayName == nil || *u.Profile.DisplayName != "Karim" {
		t.Fatalf("account: %+v", u)
	}
	got, sub, err := f.svc.Customer(f.ctx, rp, c.UserID)
	if err != nil || got.UserID != c.UserID || sub == nil || sub.Status != subscriptions.StatusActive || sub.Source != subscriptions.SourceReseller {
		t.Fatalf("customer: %+v %+v %v", got, sub, err)
	}
	if me, _ := f.svc.Me(f.ctx, rp); me.BalanceMinor != 150 {
		t.Fatalf("balance %d", me.BalanceMinor)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.customer_created' AND target_id = $1`, c.UserID.String()); n != 1 {
		t.Fatalf("%d creation audit entries", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.term_sold' AND metadata->>'customer_id' = $1`, c.UserID.String()); n != 1 {
		t.Fatalf("%d sale audit entries", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%'`, pw); n != 0 {
		t.Fatal("the password is in the audit log")
	}

	// Not enough balance for another term (150 - 100 - 100 < 0 after the
	// next one): the first succeeds, the second rolls back entirely.
	if _, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "second@example.com", Password: pw, PlanID: &planID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "poor@example.com", Password: pw, PlanID: &planID}); !errors.Is(err, reseller.ErrInsufficientBalance) {
		t.Fatalf("insufficient balance: %v", err)
	}
	f.noAccount("poor@example.com")
	// A plan that is not offered: the same.
	unoffered, _ := plans.NewService(f.pool).Create(f.ctx, f.boss, "yearly", plans.Fields{Name: ptr("Yearly"), DurationDays: ptr(365), DeviceLimit: ptr(3)})
	if _, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "unoffered@example.com", Password: pw, PlanID: &unoffered.ID}); !errors.Is(err, reseller.ErrPlanNotOffered) {
		t.Fatalf("plan not offered: %v", err)
	}
	f.noAccount("unoffered@example.com")
	if n := f.count(`SELECT count(*) FROM reseller_customers WHERE reseller_id = $1`, r.ID); n != 2 {
		t.Fatalf("%d customers", n)
	}
	if me, _ := f.svc.Me(f.ctx, rp); me.BalanceMinor != 50 {
		t.Fatalf("balance after a refused sale %d", me.BalanceMinor)
	}

	// The invitation, with a name.
	inv, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "invited@example.com", Name: "Invited"})
	if err != nil || inv.Status != users.StatusPendingVerification {
		t.Fatalf("invite: %+v %v", inv, err)
	}
	if u, _ := users.GetByID(f.ctx, f.pool, inv.UserID); u.PasswordHash != users.NoPassword || *u.Profile.DisplayName != "Invited" {
		t.Fatalf("invited account: %+v", u)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.customer_invited' AND target_id = $1`, inv.UserID.String()); n != 1 {
		t.Fatalf("%d invitation audit entries", n)
	}
	// Existing accounts are never taken over, with or without a password.
	if _, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "karim@example.com", Password: pw}); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("existing account: %v", err)
	}
	f.reconciled()
}

func TestCreateCustomerSharesTheInvitationLimit(t *testing.T) {
	f := newFixture(t)
	f.lim.max = 2
	_, rp := f.newReseller(0)
	if _, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "a@example.com", Password: "a handed over passphrase"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "b@example.com"}); err != nil {
		t.Fatal(err)
	}
	var rl *ratelimit.ExceededError
	if _, err := f.svc.CreateCustomer(f.ctx, rp, reseller.NewCustomer{Email: "c@example.com", Password: "a handed over passphrase"}); !errors.As(err, &rl) {
		t.Fatalf("third: %v", err)
	}
	f.noAccount("c@example.com")
}
