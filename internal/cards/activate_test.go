package cards_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// memLimiter counts hits per rule and key and enforces each rule's limit.
// Rules with the same name share a counter, as in Valkey.
type memLimiter struct {
	mu   sync.Mutex
	hits map[string]int64
}

func (m *memLimiter) Hit(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hits == nil {
		m.hits = map[string]int64{}
	}
	m.hits[r.Name+"|"+key]++
	n := m.hits[r.Name+"|"+key]
	return ratelimit.Decision{Allowed: n <= r.Limit, Count: n, Limit: r.Limit, RetryAfter: time.Minute}, nil
}

func (m *memLimiter) Exceeded(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.hits[r.Name+"|"+key]
	d := ratelimit.Decision{Allowed: n < r.Limit, Count: n, Limit: r.Limit}
	if !d.Allowed {
		d.RetryAfter = time.Minute
	}
	return d, nil
}

// count returns a counter; clear ends a rule's window for every key.
func (m *memLimiter) count(rule, key string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits[rule+"|"+key]
}

func (m *memLimiter) clear(rule string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.hits {
		if strings.HasPrefix(k, rule+"|") {
			delete(m.hits, k)
		}
	}
}

func (m *memLimiter) Reset(context.Context, ratelimit.Rule, string) error { return nil }

type fixture struct {
	t       *testing.T
	pool    *pgxpool.Pool
	auth    *auth.Service
	devices *devices.Service
	svc     *cards.Service
	lim     *memLimiter
	boss    *authctx.Principal
	// maker is an administrator whose batches wait for a second one.
	maker   *authctx.Principal
	checker *authctx.Principal // a second administrator, who approves maker's batches
	plan    *plans.Plan
	ipN     int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, pool: pool}
	ctx := context.Background()
	rbac := admin.Repository{}
	usersv := users.NewService(pool, rbac, auth.Repository{}, rbac)
	lim := &memLimiter{}
	f.lim = lim
	hasher, err := auth.NewHasher(config.Argon2Config{MemoryKiB: 19456, Iterations: 1, Parallelism: 1, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	tokens, err := auth.NewTokenIssuer(priv, nil, "routevpn-core", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	box, _ := auth.NewSecretBox(secret)
	if f.auth, err = auth.NewService(auth.Config{Pool: pool, Hasher: hasher, Tokens: tokens, SecretBox: box, Limiter: lim,
		Permissions: rbac, Roles: rbac, Accounts: usersv, RefreshTTL: 24 * time.Hour, SessionMaxAge: 48 * time.Hour,
		TOTPIssuer: "RouteVPN", Log: logger.Discard(), DefaultRole: admin.RoleCustomer}); err != nil {
		t.Fatal(err)
	}
	subs := subscriptions.NewService(pool, usersv, logger.Discard(), nil)
	f.devices = devices.NewService(pool, usersv, lim, nil, nil)
	key, err := cards.DeriveKey(secret)
	if err != nil {
		t.Fatal(err)
	}
	if f.svc, err = cards.NewService(cards.Config{Pool: pool, Subs: subs, Limiter: lim, Log: logger.Discard(), Key: key,
		Devices: f.devices, Sessions: f.auth, Roles: rbac, CustomerRole: admin.RoleCustomer}); err != nil {
		t.Fatal(err)
	}
	f.boss = f.staff(admin.RoleSuperadmin)
	f.checker = f.staff(admin.RoleAdmin)
	f.maker = f.staff(admin.RoleAdmin)
	name, days, limit := "Monthly", 30, 3
	if f.plan, err = plans.NewService(pool).Create(ctx, f.boss, "monthly", plans.Fields{Name: &name, DurationDays: &days,
		DeviceLimit: &limit}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) emailUser() uuid.UUID {
	f.t.Helper()
	ctx := context.Background()
	u, err := users.Create(ctx, f.pool, uuid.NewString()+"@example.com", users.NoPassword)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(ctx, f.pool, u.ID); err != nil {
		f.t.Fatal(err)
	}
	return u.ID
}

func (f *fixture) staff(role string) *authctx.Principal {
	f.t.Helper()
	u := f.emailUser()
	ctx := context.Background()
	if err := (admin.Repository{}).GrantRole(ctx, f.pool, u, role, nil); err != nil {
		f.t.Fatal(err)
	}
	perms, _ := admin.Repository{}.UserPermissions(ctx, f.pool, u)
	return &authctx.Principal{UserID: u, Permissions: perms}
}

// ctx is a request from a new client address, so per-address limits do
// not add up across a test.
func (f *fixture) ctx() context.Context {
	f.ipN++
	ip := netip.AddrFrom4([4]byte{198, 51, byte(f.ipN / 250), byte(1 + f.ipN%250)})
	return reqctx.WithUserAgent(reqctx.WithClientIP(context.Background(), ip), "card-test/1.0")
}

// batch makes an approved staff batch of n cards.
func (f *fixture) batch(n int) (*cards.Batch, []string) {
	f.t.Helper()
	b, numbers, err := f.svc.CreateBatch(context.Background(), f.maker, cards.NewBatch{Name: "Test", PlanID: f.plan.ID, Count: n})
	if err != nil {
		f.t.Fatal(err)
	}
	if b, err = f.svc.ApproveBatch(context.Background(), f.checker, b.ID, "checked"); err != nil {
		f.t.Fatal(err)
	}
	return b, numbers
}

func TestBatchNeedsASecondAdministrator(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b, numbers, err := f.svc.CreateBatch(ctx, f.maker, cards.NewBatch{Name: "Unchecked", PlanID: f.plan.ID, Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != cards.BatchPending || b.ApprovedAt != nil || b.Counts.Pending != 3 || b.Counts.NotActive != 0 {
		t.Fatalf("new batch %+v", b)
	}
	// Its cards are worth nothing yet: they neither activate nor redeem,
	// and the refusal is the same as for a number that does not exist.
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("activate a pending card: %v", err)
	}
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: f.emailUser()}, numbers[0]); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("redeem a pending card: %v", err)
	}
	if list, err := f.svc.AdminListCards(ctx, f.boss, cards.CardFilter{Status: cards.Pending}); err != nil || len(list) != 3 {
		t.Fatalf("pending cards %d %v", len(list), err)
	}
	if list, err := f.svc.AdminListBatches(ctx, f.boss, cards.BatchFilter{Status: cards.BatchPending}); err != nil || len(list) != 1 {
		t.Fatalf("pending batches %d %v", len(list), err)
	}
	if list, err := f.svc.AdminListBatches(ctx, f.boss, cards.BatchFilter{Status: cards.BatchActive}); err != nil || len(list) != 0 {
		t.Fatalf("active batches %d %v", len(list), err)
	}
	if st, err := f.svc.AdminStats(ctx, f.boss, cards.Issuer{}); err != nil || st.Pending != 3 || st.NotActive != 0 {
		t.Fatalf("stats %+v %v", st, err)
	}
	// It cannot be suspended (there is nothing to stop), and its creator
	// cannot approve it, nor can someone without cards:write.
	if _, err := f.svc.SuspendBatch(ctx, f.checker, b.ID, "x"); !errors.Is(err, cards.ErrBatchState) {
		t.Fatalf("suspend a pending batch: %v", err)
	}
	if _, err := f.svc.ApproveBatch(ctx, f.maker, b.ID, "mine"); !errors.Is(err, cards.ErrSelfApproval) {
		t.Fatalf("self-approval: %v", err)
	}
	if _, err := f.svc.ApproveBatch(ctx, f.staff(admin.RoleSupport), b.ID, "x"); !errors.Is(err, cards.ErrForbidden) {
		t.Fatalf("approval without cards:write: %v", err)
	}
	if _, err := f.svc.ApproveBatch(ctx, f.checker, uuid.New(), "x"); !errors.Is(err, cards.ErrNotFound) {
		t.Fatalf("approve a missing batch: %v", err)
	}
	// A second administrator approves it, once.
	if b, err = f.svc.ApproveBatch(ctx, f.checker, b.ID, "counted the box"); err != nil {
		t.Fatal(err)
	}
	if b.Status != cards.BatchActive || b.ApprovedAt == nil || b.ApprovedBy == nil || *b.ApprovedBy != f.checker.UserID ||
		b.Counts.NotActive != 3 || b.Counts.Pending != 0 {
		t.Fatalf("approved batch %+v", b)
	}
	if _, err := f.svc.ApproveBatch(ctx, f.checker, b.ID, "again"); !errors.Is(err, cards.ErrBatchState) {
		t.Fatalf("second approval: %v", err)
	}
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); err != nil {
		t.Fatalf("activate an approved card: %v", err)
	}
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.card_batch_approved'
		AND actor_id = $1 AND target_id = $2`, f.checker.UserID, b.ID.String()).Scan(&n); err != nil || n != 1 {
		t.Fatalf("approval audit entries %d %v", n, err)
	}
	// Removing a pending batch rejects it; a removed batch cannot be approved.
	r, _, err := f.svc.CreateBatch(ctx, f.maker, cards.NewBatch{Name: "Wrong plan", PlanID: f.plan.ID, Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RemoveBatch(ctx, f.checker, r.ID, "wrong plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ApproveBatch(ctx, f.checker, r.ID, "x"); !errors.Is(err, cards.ErrBatchRemoved) {
		t.Fatalf("approve a removed batch: %v", err)
	}
	// The database refuses a self-approval too.
	if _, err := f.pool.Exec(ctx, `UPDATE card_batches SET approved_at = now(), approved_by = created_by WHERE id = $1`, r.ID); err == nil {
		t.Fatal("the database accepted a self-approved batch")
	}
}

func device(t *testing.T) *devices.Input {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &devices.Input{Name: "Phone", Platform: devices.Platform("android"), AppVersion: "1.0.0",
		PublicKey: base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())}
}

func TestBatchNumbersAndOrder(t *testing.T) {
	f := newFixture(t)
	b, numbers := f.batch(500)
	if len(numbers) != 500 || b.Count != 500 || b.Counts.NotActive != 500 || b.PlanName != "Monthly" || b.PlanDays != 30 {
		t.Fatalf("batch %+v", b)
	}
	seen := map[string]bool{}
	for _, n := range numbers {
		if _, ok := cards.ParseNumber(n); !ok || len(n) != 12 || seen[n] {
			t.Fatalf("number %q is not a fresh 12-digit card number", n)
		}
		seen[n] = true
	}
	// The listing finds each card by its number.
	list, err := f.svc.AdminListCards(context.Background(), f.boss, cards.CardFilter{Query: numbers[7]})
	if err != nil || len(list) != 1 || list[0].Hint != numbers[7][8:] || list[0].Status != cards.NotActive || list[0].Serial != 8 {
		t.Fatalf("lookup: %+v %v", list, err)
	}
	// Serials follow the order of the numbers; a serial finds its card.
	list, err = f.svc.AdminListCards(context.Background(), f.boss, cards.CardFilter{BatchID: b.ID, Serial: 500})
	if err != nil || len(list) != 1 || list[0].Hint != numbers[499][8:] {
		t.Fatalf("serial lookup: %+v %v", list, err)
	}
	if _, err := f.svc.AdminListCards(context.Background(), f.boss, cards.CardFilter{Query: "12-34"}); err == nil {
		t.Fatal("a malformed search was accepted")
	}
}

func TestActivateCard(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(3)
	before := time.Now()

	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	if a.Rebound || a.Tokens == nil || a.Tokens.AccessToken == "" || a.Tokens.RefreshToken == "" || a.Device == nil {
		t.Fatalf("activation %+v", a)
	}
	// The term starts at activation.
	if a.Subscription.StartsAt.Before(before.Add(-time.Minute)) ||
		a.Subscription.EndsAt.Sub(a.Subscription.StartsAt) != 30*24*time.Hour || a.Subscription.Source != subscriptions.SourceCard {
		t.Fatalf("term %+v", a.Subscription)
	}
	p, err := f.auth.Authenticate(context.Background(), a.Tokens.AccessToken)
	if err != nil || p.UserID != a.UserID {
		t.Fatalf("the access token does not sign the card account in: %v", err)
	}
	u, err := users.GetByID(context.Background(), f.pool, a.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if u.Kind != users.KindCard || u.Status != users.StatusActive || users.Mailable(u.Email) || u.PasswordHash != users.NoPassword {
		t.Fatalf("card account %+v", u)
	}
	// Signing in again with the card on another device signs the same
	// account in there, like a password: the first device and its session
	// stay (amendment of 2026-12-18).
	again, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	if !again.Rebound || !again.SignedInAgain || again.UserID != a.UserID || again.Subscription == nil ||
		again.Subscription.ID != a.Subscription.ID || again.Device == nil || again.Device.ID == a.Device.ID {
		t.Fatalf("sign-in again %+v", again)
	}
	if d, err := f.devices.AdminGet(context.Background(), f.boss, a.Device.ID); err != nil || d.Status != devices.StatusActive {
		t.Fatalf("first device %+v %v", d, err)
	}
	for _, tok := range []string{a.Tokens.AccessToken, again.Tokens.AccessToken} {
		if _, err := f.auth.Authenticate(context.Background(), tok); err != nil {
			t.Fatalf("a session ended at the second sign-in: %v", err)
		}
	}
	// A card account has its plan's device limit (3), like an e-mail
	// account: a third device registers, a fourth does not.
	if _, err := f.devices.Register(context.Background(), p, *device(t)); err != nil {
		t.Fatalf("third device: %v", err)
	}
	if _, err := f.devices.Register(context.Background(), p, *device(t)); !errors.Is(err, devices.ErrLimitReached) {
		t.Fatalf("fourth device: %v, want ErrLimitReached", err)
	}
	// With the limit reached, a sign-in with a device still signs in,
	// without registering it: the customer removes a device first.
	full, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil || full.Device != nil || full.Subscription == nil || full.UserID != a.UserID {
		t.Fatalf("sign-in at the device limit %+v %v", full, err)
	}
	// The dashboard signs in with the number alone.
	only, err := f.svc.Activate(f.ctx(), numbers[0], nil)
	if err != nil || !only.Rebound || only.Device != nil || only.Subscription == nil || only.UserID != a.UserID {
		t.Fatalf("sign-in without a device %+v %v", only, err)
	}
	if n := f.activeDevices(a.UserID); n != 3 {
		t.Fatalf("active devices %d, want 3", n)
	}
	// An unused card activated without a device creates the account and
	// starts the term, with no device yet.
	bare, err := f.svc.Activate(f.ctx(), numbers[2], nil)
	if err != nil || bare.Rebound || bare.Device != nil || bare.Subscription == nil || bare.UserID == a.UserID {
		t.Fatalf("activation without a device %+v %v", bare, err)
	}
	if n := f.activeDevices(bare.UserID); n != 0 {
		t.Fatalf("active devices %d, want 0", n)
	}
	if list, _ := f.svc.AdminListCards(context.Background(), f.boss, cards.CardFilter{Status: cards.Active}); len(list) != 2 {
		t.Fatalf("active cards: %+v", list)
	}
	// A card redeemed by an e-mail account is not a sign-in.
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: f.emailUser()}, numbers[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Activate(f.ctx(), numbers[1], device(t)); !errors.Is(err, cards.ErrCardInUse) {
		t.Fatalf("card of an e-mail account: %v, want ErrCardInUse", err)
	}
}

func TestActivateRejectsOtherNumbers(t *testing.T) {
	f := newFixture(t)
	b, numbers := f.batch(2)
	n := numbers[0]
	wrongCheck := n[:11] + string('0'+(n[11]-'0'+1)%10)
	for _, in := range []string{wrongCheck, "000000000000", n[:4] + "-" + n[4:8] + "-" + n[8:], "0A1B2-C3D4E-F5G6H-7J8K9-MNPQR-S5", "abc"} {
		if _, err := f.svc.Activate(f.ctx(), in, device(t)); !errors.Is(err, cards.ErrInvalidCard) {
			t.Errorf("Activate(%q) = %v, want ErrInvalidCard", in, err)
		}
	}
	// A bad device is refused before the card is looked at, and the card
	// stays unused.
	bad := device(t)
	bad.PublicKey = "not a key"
	var ve *users.ValidationError
	if _, err := f.svc.Activate(f.ctx(), n, bad); !errors.As(err, &ve) {
		t.Fatalf("bad device: %v, want a validation error", err)
	}
	// A suspended batch refuses activation until it is reactivated.
	if _, err := f.svc.SuspendBatch(context.Background(), f.boss, b.ID, "check"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Activate(f.ctx(), n, device(t)); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("suspended batch: %v", err)
	}
	if _, err := f.svc.ReactivateBatch(context.Background(), f.boss, b.ID, "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Activate(f.ctx(), n, device(t)); err != nil {
		t.Fatalf("the card was spent by a failed request: %v", err)
	}
	// Cards do not expire with their batch: a batch made long ago still works.
	if _, err := f.pool.Exec(context.Background(), `UPDATE card_batches SET created_at = now() - interval '6 years' WHERE id = $1`, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Activate(f.ctx(), numbers[1], device(t)); err != nil {
		t.Fatalf("an old card: %v", err)
	}
}

func TestActivateIsRateLimitedPerAddress(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx()
	var limited bool
	for range 11 {
		_, err := f.svc.Activate(ctx, "000000000000", device(t))
		var rl *ratelimit.ExceededError
		if errors.As(err, &rl) {
			limited = true
		}
	}
	if !limited {
		t.Fatal("11 activations from one address were not limited")
	}
}

// TestFailedAttemptsHaveAFleetWideBudget: failed attempts from any address
// count against one budget; when it is used up, activation is refused with
// a rate limit (the card is not spent) while a signed-in account still
// redeems; successes and other refusals do not count.
func TestFailedAttemptsHaveAFleetWideBudget(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(4)
	budget := func() int64 { return f.lim.count(cards.FailedRuleName, "all") }

	// A success does not count, nor does a sign-in again.
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); err != nil {
		t.Fatalf("sign-in again: %v", err)
	}
	if n := budget(); n != 0 {
		t.Fatalf("success or sign-in again counted: %d", n)
	}
	// Unknown well-formed numbers (looked up in the database) and
	// malformed ones count, each from its own address.
	for i := range cards.FailedLimitAnonymous {
		in := "000000000001"
		if i%50 == 0 {
			var err error
			if in, err = cards.NewNumber(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.svc.Activate(f.ctx(), in, device(t)); !errors.Is(err, cards.ErrInvalidCard) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if n := budget(); n != int64(cards.FailedLimitAnonymous) {
		t.Fatalf("budget %d, want %d", n, cards.FailedLimitAnonymous)
	}
	// A real, unused card is now refused, and is not spent.
	var rl *ratelimit.ExceededError
	if _, err := f.svc.Activate(f.ctx(), numbers[1], device(t)); !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatalf("activation over the budget: %v", err)
	}
	if list, _ := f.svc.AdminListCards(context.Background(), f.boss, cards.CardFilter{Status: cards.NotActive}); len(list) != 3 {
		t.Fatalf("unused cards %d, want 3", len(list))
	}
	// A signed-in account still renews.
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: f.emailUser()}, numbers[2]); err != nil {
		t.Fatalf("redemption while activation is refused: %v", err)
	}
	// When the window passes, the refused card activates.
	f.lim.clear(cards.FailedRuleName)
	if _, err := f.svc.Activate(f.ctx(), numbers[1], device(t)); err != nil {
		t.Fatalf("activation after the window: %v", err)
	}
}

// TestRedemptionHasASignedInBudget: at the signed-in threshold, redemption
// is refused too, before the number is looked up.
func TestRedemptionHasASignedInBudget(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(1)
	f.lim.mu.Lock()
	if f.lim.hits == nil {
		f.lim.hits = map[string]int64{}
	}
	f.lim.hits[cards.FailedRuleName+"|all"] = int64(cards.FailedLimitSignedIn)
	f.lim.mu.Unlock()
	var rl *ratelimit.ExceededError
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: f.emailUser()}, numbers[0]); !errors.As(err, &rl) {
		t.Fatalf("redemption over the signed-in budget: %v", err)
	}
	f.lim.clear(cards.FailedRuleName)
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: f.emailUser()}, numbers[0]); err != nil {
		t.Fatalf("the card was spent by a refused request: %v", err)
	}
}

func TestResetAndRebind(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(2)
	n := numbers[0]
	first, err := f.svc.Activate(f.ctx(), n, device(t))
	if err != nil {
		t.Fatal(err)
	}
	support := f.staff(admin.RoleSupport)
	if _, err := f.svc.AdminResetByNumber(context.Background(), support, n, "lost phone"); !errors.Is(err, cards.ErrForbidden) {
		t.Fatalf("reset without cards:write: %v", err)
	}
	res, err := f.svc.AdminResetByID(context.Background(), f.boss, first.CardID, "lost phone")
	if err != nil {
		t.Fatal(err)
	}
	if res.UserID != first.UserID || res.ResetCount != 1 || res.DevicesRevoked != 1 {
		t.Fatalf("reset %+v", res)
	}
	// The old device is revoked and signed out.
	d, err := f.devices.AdminGet(context.Background(), f.boss, first.Device.ID)
	if err != nil || d.Status != devices.StatusRevoked {
		t.Fatalf("old device %+v %v", d, err)
	}
	if _, err := f.auth.Authenticate(context.Background(), first.Tokens.AccessToken); err == nil {
		t.Fatal("the old device's session survived the reset")
	}
	second, err := f.svc.Activate(f.ctx(), n, device(t))
	if err != nil {
		t.Fatal(err)
	}
	if !second.Rebound || second.UserID != first.UserID || second.Subscription == nil ||
		second.Subscription.ID != first.Subscription.ID {
		t.Fatalf("rebind %+v", second)
	}
	// Bound again: a later sign-in adds a device and keeps the second.
	third, err := f.svc.Activate(f.ctx(), n, device(t))
	if err != nil || !third.SignedInAgain || third.Device == nil || third.UserID != first.UserID {
		t.Fatalf("after rebind: %+v %v", third, err)
	}
	if got := f.activeDevices(first.UserID); got != 2 {
		t.Fatalf("active devices %d, want 2", got)
	}
	// Unused and unknown cards cannot be reset; a reseller's scope excludes
	// a staff batch.
	if _, err := f.svc.AdminResetByNumber(context.Background(), f.boss, numbers[1], "x"); !errors.Is(err, cards.ErrCardNotFound) {
		t.Fatalf("reset of an unused card: %v", err)
	}
	if _, err := f.svc.ResetByNumber(context.Background(), f.boss.UserID, uuid.New(), n, "x"); !errors.Is(err, cards.ErrCardNotFound) {
		t.Fatalf("reset outside the reseller's batches: %v", err)
	}
}

func TestCardRenewsAndEmailRedemption(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(3)
	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	// The card account renews with another card.
	red, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: a.UserID}, numbers[1])
	if err != nil {
		t.Fatal(err)
	}
	if red.Created || !red.Subscription.EndsAt.Equal(a.Subscription.EndsAt.Add(30*24*time.Hour)) {
		t.Fatalf("renewal %+v, first term ended %v", red.Subscription, a.Subscription.EndsAt)
	}
	// An e-mail account may redeem a card as time; it is not bound to a
	// device, so it cannot be reset.
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: f.emailUser()}, numbers[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdminResetByNumber(context.Background(), f.boss, numbers[2], "x"); !errors.Is(err, cards.ErrCardNotBound) {
		t.Fatalf("reset of a card on an e-mail account: %v", err)
	}
	// A card whose subscription has ended counts as expired.
	if _, err := f.pool.Exec(context.Background(), `UPDATE subscriptions SET starts_at = now() - interval '90 days',
		ends_at = now() - interval '1 day' WHERE id = $1`, a.Subscription.ID); err != nil {
		t.Fatal(err)
	}
	st, err := f.svc.AdminStats(context.Background(), f.boss, cards.Issuer{})
	if err != nil || st.Batches != 1 || st.Cards != 3 || st.Expired != 2 || st.Active != 1 || st.NotActive != 0 {
		t.Fatalf("stats %+v %v", st, err)
	}
}

// TestConcurrentActivationCreatesOneAccount: concurrent activations of one
// card create one account; the others sign it in again (at most 20 an hour
// per card) and the account ends with its plan's device limit (3).
func TestConcurrentActivationCreatesOneAccount(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(1)
	var wg sync.WaitGroup
	var mu sync.Mutex
	created, again, limited := 0, 0, 0
	accounts := map[uuid.UUID]bool{}
	for range 23 {
		ctx := f.ctx()
		d := device(t)
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := f.svc.Activate(ctx, numbers[0], d)
			mu.Lock()
			defer mu.Unlock()
			var rl *ratelimit.ExceededError
			switch {
			case err == nil && a.Rebound:
				again++
				accounts[a.UserID] = true
			case err == nil:
				created++
				accounts[a.UserID] = true
			case errors.As(err, &rl):
				limited++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if created != 1 || again != 20 || limited != 2 || len(accounts) != 1 {
		t.Fatalf("created %d, signed in again %d, limited %d, accounts %d; want 1, 20, 2, 1", created, again, limited, len(accounts))
	}
	var active int
	for id := range accounts {
		if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM devices WHERE user_id = $1 AND status = 'active'`, id).
			Scan(&active); err != nil {
			t.Fatal(err)
		}
	}
	if active != 3 {
		t.Fatalf("%d active devices, want 3", active)
	}
}

func TestLargeBatch(t *testing.T) {
	if testing.Short() {
		t.Skip("large batch")
	}
	f := newFixture(t)
	start := time.Now()
	b, numbers := f.batch(cards.MaxBatch)
	if len(numbers) != cards.MaxBatch || b.Counts.NotActive != cards.MaxBatch {
		t.Fatalf("batch %+v", b)
	}
	t.Logf("%d cards in %v", cards.MaxBatch, time.Since(start))
}

func TestExportUnused(t *testing.T) {
	f := newFixture(t)
	b, numbers := f.batch(5)
	if _, err := f.svc.Activate(f.ctx(), numbers[1], device(t)); err != nil {
		t.Fatal(err)
	}
	support := f.staff(admin.RoleSupport)
	if _, err := f.svc.AdminExportUnused(context.Background(), support, b.ID); !errors.Is(err, cards.ErrForbidden) {
		t.Fatalf("support exported numbers: %v", err)
	}
	e, err := f.svc.AdminExportUnused(context.Background(), f.boss, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The activated card (serial 2) is never exported.
	want := []cards.Numbered{{Serial: 1, Number: numbers[0]}, {Serial: 3, Number: numbers[2]},
		{Serial: 4, Number: numbers[3]}, {Serial: 5, Number: numbers[4]}}
	if len(e.Cards) != len(want) || e.Unavailable != 0 || e.Batch.ID != b.ID {
		t.Fatalf("export %+v", e)
	}
	for i := range want {
		if e.Cards[i] != want[i] {
			t.Fatalf("export card %d: %+v, want %+v", i, e.Cards[i], want[i])
		}
	}
	var audited int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs
		WHERE action = 'cards.numbers_exported' AND target_id = $1`, b.ID.String()).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("audit events: %d, %v", audited, err)
	}
	// A card made before numbers were sealed counts as unavailable; a
	// sealed number moved to another card does not open.
	if _, err := f.pool.Exec(context.Background(), `UPDATE cards SET code_sealed = NULL WHERE batch_id = $1 AND serial = 1`, b.ID); err != nil {
		t.Fatal(err)
	}
	if e, err = f.svc.AdminExportUnused(context.Background(), f.boss, b.ID); err != nil || len(e.Cards) != 3 || e.Unavailable != 1 {
		t.Fatalf("export without a sealed number: %+v, %v", e, err)
	}
	if _, err := f.pool.Exec(context.Background(), `UPDATE cards SET code_sealed = (SELECT code_sealed FROM cards
		WHERE batch_id = $1 AND serial = 3) WHERE batch_id = $1 AND serial = 4`, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdminExportUnused(context.Background(), f.boss, b.ID); !errors.Is(err, cards.ErrSealed) {
		t.Fatalf("a moved sealed number: %v, want ErrSealed", err)
	}
	// A suspended batch has no cards to sell.
	other, _ := f.batch(2)
	if _, err := f.svc.SuspendBatch(context.Background(), f.boss, other.ID, "lost box"); err != nil {
		t.Fatal(err)
	}
	if e, err = f.svc.AdminExportUnused(context.Background(), f.boss, other.ID); err != nil || len(e.Cards) != 0 {
		t.Fatalf("export of a suspended batch: %+v, %v", e, err)
	}
	if _, err := f.svc.ExportUnused(context.Background(), f.boss.UserID, uuid.New(), other.ID); !errors.Is(err, cards.ErrNotFound) {
		t.Fatalf("another reseller's batch: %v, want ErrNotFound", err)
	}
}

// lapse ends the subscription a card started, as if its term ran out.
func (f *fixture) lapse(subID uuid.UUID) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), `UPDATE subscriptions
		SET starts_at = now() - interval '40 days', ends_at = now() - interval '1 minute' WHERE id = $1`, subID); err != nil {
		f.t.Fatal(err)
	}
}

func TestResetRefusedWhenTheTermEnded(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(1)
	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	f.lapse(a.Subscription.ID)
	if _, err := f.svc.AdminResetByID(context.Background(), f.boss, a.CardID, "new phone"); !errors.Is(err, cards.ErrCardLapsed) {
		t.Fatalf("reset of a lapsed card: %v, want ErrCardLapsed", err)
	}
	// Nothing changed: the device and its session are kept, so the card
	// account can still sign in and redeem a renewal card.
	d, err := f.devices.AdminGet(context.Background(), f.boss, a.Device.ID)
	if err != nil || d.Status != devices.StatusActive {
		t.Fatalf("device after a refused reset %+v %v", d, err)
	}
	if _, err := f.auth.Authenticate(context.Background(), a.Tokens.AccessToken); err != nil {
		t.Fatalf("session after a refused reset: %v", err)
	}
	var resets int
	var pending bool
	if err := f.pool.QueryRow(context.Background(), `SELECT reset_count, rebind_allowed_at IS NOT NULL FROM cards WHERE id = $1`,
		a.CardID).Scan(&resets, &pending); err != nil || resets != 0 || pending {
		t.Fatalf("card after a refused reset: resets %d pending %v %v", resets, pending, err)
	}
	// A suspended subscription is not current either.
	if _, err := f.pool.Exec(context.Background(), `UPDATE subscriptions SET status = 'suspended', suspended_at = now(),
		suspend_reason = 'test', starts_at = now() - interval '1 day', ends_at = now() + interval '29 days' WHERE id = $1`,
		a.Subscription.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdminResetByID(context.Background(), f.boss, a.CardID, "new phone"); !errors.Is(err, cards.ErrCardLapsed) {
		t.Fatalf("reset with a suspended subscription: %v, want ErrCardLapsed", err)
	}
}

func TestRebindAfterTheTermEnded(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(1)
	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdminResetByID(context.Background(), f.boss, a.CardID, "new phone"); err != nil {
		t.Fatal(err)
	}
	// The term ends before the card is activated on the new phone: the
	// account signs in without a device (amendment of 2026-12-12).
	f.lapse(a.Subscription.ID)
	r, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil || !r.Rebound || r.Device != nil || r.Subscription != nil || r.UserID != a.UserID {
		t.Fatalf("rebind of a lapsed card: %+v %v", r, err)
	}
	if n := f.activeDevices(a.UserID); n != 0 {
		t.Fatalf("active devices %d", n)
	}
}

// TestSignInAgainAfterTheTermEnded: a card account whose term ended signs
// in on a new phone with its card, without a device; it renews with a new
// card and then registers the phone.
func TestSignInAgainAfterTheTermEnded(t *testing.T) {
	f := newFixture(t)
	_, numbers := f.batch(2)
	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	f.lapse(a.Subscription.ID)
	r, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Rebound || r.Device != nil || r.Subscription != nil || r.UserID != a.UserID {
		t.Fatalf("sign-in again after the term %+v", r)
	}
	// No device is registered while the term has ended; the old phone's
	// device stays on the account.
	if n := f.activeDevices(a.UserID); n != 1 {
		t.Fatalf("active devices %d", n)
	}
	// Renew on the new phone, then register it.
	p, err := f.auth.Authenticate(context.Background(), r.Tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Redeem(f.ctx(), p, numbers[1]); err != nil {
		t.Fatalf("renewal: %v", err)
	}
	if _, err := f.devices.Register(context.Background(), p, *device(t)); err != nil {
		t.Fatalf("device after renewal: %v", err)
	}
	if n := f.activeDevices(a.UserID); n != 2 {
		t.Fatalf("active devices %d", n)
	}
}

func (f *fixture) activeDevices(userID uuid.UUID) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM devices WHERE user_id = $1 AND status = 'active'`,
		userID).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestActivatedCardsOfARemovedBatchStayListed(t *testing.T) {
	f := newFixture(t)
	b, numbers := f.batch(2)
	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RemoveBatch(context.Background(), f.boss, b.ID, "batch withdrawn"); err != nil {
		t.Fatal(err)
	}
	ids := func(cs []*cards.Card) map[uuid.UUID]cards.Status {
		m := map[uuid.UUID]cards.Status{}
		for _, c := range cs {
			m[c.ID] = c.Status
		}
		return m
	}
	// Every state, no batch: the activated card is found, the unused one is not.
	all, err := f.svc.ListCards(context.Background(), f.pool, cards.CardFilter{})
	if err != nil {
		t.Fatal(err)
	}
	got := ids(all)
	if got[a.CardID] != cards.Active || len(got) != 1 {
		t.Fatalf("list of every state: %v", got)
	}
	// By the last four digits, as support searches.
	byHint, err := f.svc.ListCards(context.Background(), f.pool, cards.CardFilter{Query: numbers[0][8:]})
	if err != nil {
		t.Fatal(err)
	}
	if ids(byHint)[a.CardID] != cards.Active {
		t.Fatalf("search by last digits: %v", ids(byHint))
	}
	// The unused card is listed as removed when asked for.
	removed, err := f.svc.ListCards(context.Background(), f.pool, cards.CardFilter{Status: cards.Removed})
	if err != nil {
		t.Fatal(err)
	}
	if r := ids(removed); len(r) != 1 || r[a.CardID] != "" {
		t.Fatalf("removed cards: %v", r)
	}
}
