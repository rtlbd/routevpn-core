package devices_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func ptr[T any](v T) *T { return &v }

func newKey(t testing.TB) string {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}

// le encodes n as a 32-byte little-endian field element.
func le(n *big.Int) []byte {
	b := make([]byte, 32)
	be := n.Bytes()
	for i := range be {
		b[i] = be[len(be)-1-i]
	}
	return b
}

func TestParsePublicKey(t *testing.T) {
	for i := 0; i < 50; i++ {
		k := newKey(t)
		b, err := devices.ParsePublicKey(k)
		if err != nil || len(b) != 32 || devices.EncodePublicKey(b) != k {
			t.Fatalf("valid key %s rejected: %v", k, err)
		}
	}
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	order8a, _ := new(big.Int).SetString("325606250916557431795983626356110631294008115727848805560023387167927233504", 10)
	order8b, _ := new(big.Int).SetString("39382357235489614581723060781553021112529911719440698176882885853963445705823", 10)
	enc := func(n *big.Int) string { return base64.StdEncoding.EncodeToString(le(n)) }
	valid := newKey(t)
	raw, _ := base64.StdEncoding.DecodeString(valid)
	// The URL-safe alphabet differs only in '-' and '_'; force one so the
	// case is meaningful even when the key has no '+' or '/'.
	urlSafe := strings.NewReplacer("+", "-", "/", "_").Replace(valid)
	if urlSafe == valid {
		urlSafe = "-" + valid[1:]
	}
	topBit := append([]byte(nil), raw...)
	topBit[31] |= 0x80
	bad := map[string]string{
		"empty":                 "",
		"short":                 valid[:43],
		"no padding":            strings.TrimRight(valid, "="),
		"url-safe alphabet":     urlSafe,
		"whitespace":            " " + valid[1:],
		"hex":                   strings.Repeat("ab", 32),
		"31 bytes":              base64.StdEncoding.EncodeToString(raw[:31]) + "=",
		"zero (low order)":      enc(big.NewInt(0)),
		"one (low order)":       enc(big.NewInt(1)),
		"p-1 (low order)":       enc(new(big.Int).Sub(p, big.NewInt(1))),
		"order 8 point a":       enc(order8a),
		"order 8 point b":       enc(order8b),
		"p (non-canonical 0)":   enc(p),
		"p+2 (non-canonical 2)": enc(new(big.Int).Add(p, big.NewInt(2))),
		"top bit set":           base64.StdEncoding.EncodeToString(topBit),
	}
	for name, k := range bad {
		if _, err := devices.ParsePublicKey(k); !errors.Is(err, devices.ErrInvalidPublicKey) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

type memLimiter struct {
	mu     sync.Mutex
	counts map[string]int64
	fail   bool
}

func (m *memLimiter) Hit(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return ratelimit.Decision{}, ratelimit.ErrUnavailable
	}
	m.counts[r.Name+key]++
	c := m.counts[r.Name+key]
	return ratelimit.Decision{Allowed: c <= r.Limit, Count: c, Limit: r.Limit, RetryAfter: r.Window}, nil
}

type fixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	users *users.Service
	subs  *subscriptions.Service
	devs  *devices.Service
	lim   *memLimiter
	boss  *authctx.Principal
	plan  *plans.Plan
	// sealer seals Core-generated keys (ADR-0034).
	sealer *devices.KeySealer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, pool: pool, lim: &memLimiter{counts: map[string]int64{}}}
	var err error
	if f.sealer, err = devices.NewKeySealer(bytes.Repeat([]byte{7}, 32)); err != nil {
		t.Fatal(err)
	}
	rbac := admin.Repository{}
	f.users = users.NewService(pool, rbac, auth.Repository{}, rbac)
	f.subs = subscriptions.NewService(pool, f.users, logger.Discard(), nil)
	f.devs = devices.NewService(pool, f.users, f.lim, nil, f.sealer)
	f.users.AddLifecycleHook(f.subs)
	f.users.AddLifecycleHook(f.devs)
	f.boss = f.staff(admin.RoleSuperadmin)
	f.plan, err = plans.NewService(pool).Create(context.Background(), f.boss, "trio", plans.Fields{
		Name: ptr("Trio"), DurationDays: ptr(30), DeviceLimit: ptr(3)})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) account() uuid.UUID {
	f.t.Helper()
	ctx := context.Background()
	u, err := users.Create(ctx, f.pool, uuid.NewString()+"@example.com", "!")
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
	id := f.account()
	ctx := context.Background()
	if err := (admin.Repository{}).GrantRole(ctx, f.pool, id, role, nil); err != nil {
		f.t.Fatal(err)
	}
	perms, _ := admin.Repository{}.UserPermissions(ctx, f.pool, id)
	return &authctx.Principal{UserID: id, Permissions: perms}
}

// subscriber returns a principal with an active 3-device subscription.
func (f *fixture) subscriber() (*authctx.Principal, *subscriptions.Subscription) {
	f.t.Helper()
	id := f.account()
	s, err := f.subs.Grant(context.Background(), f.boss, id, f.plan.ID, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return &authctx.Principal{UserID: id}, s
}

func (f *fixture) register(p *authctx.Principal, name string) (*devices.Device, error) {
	return f.devs.Register(context.Background(), p, devices.Input{Name: name, Platform: devices.PlatformAndroid, AppVersion: "1.2.3", PublicKey: newKey(f.t)})
}

func (f *fixture) revokeJobs(field, id string) []string {
	f.t.Helper()
	rows, err := f.pool.Query(context.Background(),
		`SELECT payload->>'reason' FROM jobs WHERE kind = $1 AND queue = $2 AND payload->>`+field+` = $3 ORDER BY created_at`,
		provisioning.KindRevokePeers, provisioning.Queue, id)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		_ = rows.Scan(&r)
		out = append(out, r)
	}
	return out
}

func TestRegistrationRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// No subscription.
	if _, err := f.register(&authctx.Principal{UserID: f.account()}, "Phone"); !errors.Is(err, devices.ErrSubscriptionRequired) {
		t.Fatalf("no subscription: %v", err)
	}
	// An account that no longer exists has no subscription either.
	if _, err := f.register(&authctx.Principal{UserID: uuid.New()}, "Phone"); !errors.Is(err, devices.ErrSubscriptionRequired) {
		t.Fatalf("no account: %v", err)
	}
	p, sub := f.subscriber()
	key := newKey(t)
	d, err := f.devs.Register(ctx, p, devices.Input{Name: "  Pixel 9  ", Platform: devices.PlatformAndroid, AppVersion: "2.0.1+45", PublicKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "Pixel 9" || d.Status != devices.StatusActive || devices.EncodePublicKey(d.PublicKey) != key || d.KeyID == nil || *d.AppVersion != "2.0.1+45" {
		t.Fatalf("device: %+v", d)
	}
	// The same key cannot be registered twice, by anyone.
	other, _ := f.subscriber()
	if _, err := f.devs.Register(ctx, other, devices.Input{Name: "x", Platform: devices.PlatformIOS, PublicKey: key}); !errors.Is(err, devices.ErrKeyInUse) {
		t.Fatalf("duplicate key: %v", err)
	}
	var ve *users.ValidationError
	for _, in := range []devices.Input{
		{Name: "", Platform: devices.PlatformIOS, PublicKey: newKey(t)},
		{Name: "x", Platform: "toaster", PublicKey: newKey(t)},
		{Name: "x", Platform: devices.PlatformIOS, AppVersion: "1.0 beta", PublicKey: newKey(t)},
		{Name: "x", Platform: devices.PlatformIOS, PublicKey: strings.Repeat("A", 43) + "="},
		{Name: "bad\x00name", Platform: devices.PlatformIOS, PublicKey: newKey(t)},
	} {
		if _, err := f.devs.Register(ctx, p, in); !errors.As(err, &ve) {
			t.Errorf("%+v accepted: %v", in, err)
		}
	}
	// Device limit.
	for _, name := range []string{"Two", "Three"} {
		if _, err := f.register(p, name); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
	_, err = f.register(p, "Four")
	var le *devices.LimitError
	if !errors.Is(err, devices.ErrLimitReached) || !errors.As(err, &le) || le.Limit != 3 {
		t.Fatalf("limit: %v", err)
	}
	// Revoking frees a slot.
	if err := f.devs.Revoke(ctx, p, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.register(p, "Four"); err != nil {
		t.Fatalf("after revoke: %v", err)
	}
	// Suspended, and lapsed-but-not-yet-expired, subscriptions do not entitle.
	if _, err := f.subs.Suspend(ctx, f.boss, sub.ID, "x"); err != nil {
		t.Fatal(err)
	}
	p2, sub2 := f.subscriber()
	if _, err := f.register(p, "Five"); !errors.Is(err, devices.ErrSubscriptionRequired) {
		t.Fatalf("suspended subscription: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE subscriptions SET starts_at = now() - interval '40 days', ends_at = now() - interval '1 minute' WHERE id = $1`, sub2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.register(p2, "x"); !errors.Is(err, devices.ErrSubscriptionRequired) {
		t.Fatalf("lapsed subscription: %v", err)
	}
}

func TestConcurrentRegistrationRespectsLimit(t *testing.T) {
	f := newFixture(t)
	p, _ := f.subscriber()
	const n = 12
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.register(p, "phone")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	ok, limited := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, devices.ErrLimitReached):
			limited++
		default:
			var rl *ratelimit.ExceededError
			if !errors.As(err, &rl) {
				t.Errorf("unexpected: %v", err)
			}
		}
	}
	if ok != 3 {
		t.Fatalf("%d registrations succeeded with a limit of 3 (limited %d)", ok, limited)
	}
	if n, _ := f.devs.CountActive(context.Background(), p.UserID); n != 3 {
		t.Fatalf("active devices %d", n)
	}
}

func TestRotateRevokeAndOwnership(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.subscriber()
	d, _ := f.register(p, "Laptop")
	oldKey := *d.KeyID

	newPub := newKey(t)
	rot, err := f.devs.RotateKey(ctx, p, d.ID, newPub)
	if err != nil || devices.EncodePublicKey(rot.PublicKey) != newPub || *rot.KeyID == oldKey {
		t.Fatalf("rotate: %+v %v", rot, err)
	}
	if jobs := f.revokeJobs("'device_key_id'", oldKey.String()); len(jobs) != 1 || jobs[0] != provisioning.ReasonKeyRotated {
		t.Fatalf("rotation must queue revocation of the old key: %v", jobs)
	}
	var reason string
	_ = f.pool.QueryRow(ctx, `SELECT revoked_reason FROM device_keys WHERE id = $1`, oldKey).Scan(&reason)
	if reason != "rotated" {
		t.Fatalf("old key reason %q", reason)
	}
	// Re-using any previously registered key is refused.
	if _, err := f.devs.RotateKey(ctx, p, d.ID, newPub); !errors.Is(err, devices.ErrKeyInUse) {
		t.Fatalf("same key: %v", err)
	}
	if _, err := f.devs.RotateKey(ctx, p, d.ID, devices.EncodePublicKey(d.PublicKey)); !errors.Is(err, devices.ErrKeyInUse) {
		t.Fatalf("old key: %v", err)
	}

	// Another user's device is invisible.
	stranger, _ := f.subscriber()
	if _, err := f.devs.Get(ctx, stranger, d.ID); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("foreign get: %v", err)
	}
	if err := f.devs.Revoke(ctx, stranger, d.ID); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("foreign revoke: %v", err)
	}
	if _, err := f.devs.RotateKey(ctx, stranger, d.ID, newKey(t)); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("foreign rotate: %v", err)
	}
	if _, err := f.devs.Update(ctx, stranger, d.ID, devices.Patch{Name: ptr("mine now")}); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("foreign update: %v", err)
	}

	upd, err := f.devs.Update(ctx, p, d.ID, devices.Patch{Name: ptr("Work laptop"), ClearAppVersion: true})
	if err != nil || upd.Name != "Work laptop" || upd.AppVersion != nil {
		t.Fatalf("update: %+v %v", upd, err)
	}

	// Revocation queues peer removal once; repeating it is a no-op.
	if err := f.devs.Revoke(ctx, p, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.devs.Revoke(ctx, p, d.ID); err != nil {
		t.Fatalf("second revoke: %v", err)
	}
	if jobs := f.revokeJobs("'device_id'", d.ID.String()); len(jobs) != 1 || jobs[0] != provisioning.ReasonDeviceRevoked {
		t.Fatalf("revoke jobs: %v", jobs)
	}
	got, _ := f.devs.Get(ctx, p, d.ID)
	if got.Status != devices.StatusRevoked || got.PublicKey != nil || *got.RevokedReason != "user" {
		t.Fatalf("revoked: %+v", got)
	}
	if _, err := f.devs.RotateKey(ctx, p, d.ID, newKey(t)); !errors.Is(err, devices.ErrRevoked) {
		t.Fatalf("rotate revoked: %v", err)
	}
	if _, err := f.devs.Update(ctx, p, d.ID, devices.Patch{Name: ptr("x")}); !errors.Is(err, devices.ErrRevoked) {
		t.Fatalf("update revoked: %v", err)
	}
	active, _ := f.devs.List(ctx, p, devices.StatusActive)
	all, _ := f.devs.List(ctx, p, "")
	if len(active) != 0 || len(all) != 1 {
		t.Fatalf("lists %d %d", len(active), len(all))
	}
	var n int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action LIKE 'devices.%'`).Scan(&n)
	if n != 4 { // registered, key_rotated, updated, revoked
		t.Fatalf("audit entries %d", n)
	}
}

func TestAdminRevocationAndHierarchy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	support := f.staff(admin.RoleSupport)
	cust, _ := f.subscriber()
	d, _ := f.register(cust, "Phone")

	if list, err := f.devs.AdminList(ctx, support, cust.UserID, ""); err != nil || len(list) != 1 {
		t.Fatalf("support list: %v %v", list, err)
	}
	if _, err := f.devs.AdminList(ctx, cust, cust.UserID, ""); !errors.Is(err, devices.ErrForbidden) {
		t.Fatalf("customer admin list: %v", err)
	}
	got, err := f.devs.AdminRevoke(ctx, support, d.ID)
	if err != nil || got.Status != devices.StatusRevoked || *got.RevokedReason != "admin" || *got.RevokedBy != support.UserID {
		t.Fatalf("admin revoke: %+v %v", got, err)
	}
	if _, err := f.devs.AdminRevoke(ctx, support, d.ID); err != nil {
		t.Fatalf("repeat admin revoke: %v", err)
	}

	// Support cannot touch a more privileged account's devices, nor its own.
	adm := f.staff(admin.RoleAdmin)
	if _, err := f.subs.Grant(ctx, f.boss, adm.UserID, f.plan.ID, ""); err != nil {
		t.Fatal(err)
	}
	ad, err := f.register(adm, "Admin phone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.devs.AdminRevoke(ctx, support, ad.ID); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("hierarchy: %v", err)
	}
	if _, err := f.devs.AdminRevoke(ctx, adm, ad.ID); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("self: %v", err)
	}
	if _, err := f.devs.AdminRevoke(ctx, support, uuid.New()); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestAccountLifecycleHooks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, sub := f.subscriber()
	d, _ := f.register(p, "Alice's phone")

	// Suspending the account queues revocation of all its peers.
	if _, err := f.users.Suspend(ctx, f.boss, p.UserID, "abuse"); err != nil {
		t.Fatal(err)
	}
	if jobs := f.revokeJobs("'user_id'", p.UserID.String()); len(jobs) != 1 || jobs[0] != provisioning.ReasonAccountSuspended {
		t.Fatalf("suspend jobs: %v", jobs)
	}
	if _, err := f.users.Reactivate(ctx, f.boss, p.UserID); err != nil {
		t.Fatal(err)
	}

	// Deleting it revokes and anonymises every device and cancels the
	// subscription, in one transaction.
	err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		return f.users.DeleteAccount(ctx, tx, p.UserID, audit.User(p.UserID, "users.self_deleted").Target("user", p.UserID.String()))
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.devs.AdminGet(ctx, f.boss, d.ID)
	if got.Status != devices.StatusRevoked || *got.RevokedReason != "account_deleted" || got.Name != "deleted device" || got.AppVersion != nil || got.PublicKey != nil {
		t.Fatalf("device after deletion: %+v", got)
	}
	s, _ := f.subs.AdminGet(ctx, f.boss, sub.ID)
	if s.Status != subscriptions.StatusCancelled {
		t.Fatalf("subscription after deletion: %s", s.Status)
	}
	if jobs := f.revokeJobs("'user_id'", p.UserID.String()); len(jobs) < 2 {
		t.Fatalf("deletion jobs: %v", jobs)
	}
	if res, err := audit.Verify(ctx, f.pool); err != nil || !res.OK() {
		t.Fatalf("audit chain: %+v %v", res, err)
	}
}

func TestRateLimitsFailClosed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.subscriber()
	f.lim.fail = true
	if _, err := f.register(p, "x"); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("limiter down: %v", err)
	}
	f.lim.fail = false
	f.lim.counts["devices.register.user"+"user:"+p.UserID.String()] = 10
	var rl *ratelimit.ExceededError
	if _, err := f.register(p, "x"); !errors.As(err, &rl) {
		t.Fatalf("limit: %v", err)
	}
	_ = ctx
}

// TestCoreGeneratedKeys covers ADR-0034: a device registered or rotated
// without a public key gets a key pair from the Core, whose private key is
// stored sealed until the key is revoked.
func TestCoreGeneratedKeys(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.subscriber()
	sealedOf := func(keyID uuid.UUID) []byte {
		t.Helper()
		var sealed []byte
		if err := f.pool.QueryRow(ctx, `SELECT private_key_sealed FROM device_keys WHERE id = $1`, keyID).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	matches := func(d *devices.Device) {
		t.Helper()
		private, stored, err := f.devs.PrivateKey(ctx, f.pool, *d.KeyID)
		if err != nil || !stored {
			t.Fatalf("private key: %v %v", stored, err)
		}
		raw, _ := base64.StdEncoding.DecodeString(private)
		k, err := ecdh.X25519().NewPrivateKey(raw)
		if err != nil || !bytes.Equal(k.PublicKey().Bytes(), d.PublicKey) {
			t.Fatalf("the stored private key does not match the public key: %v", err)
		}
		if bytes.Contains(sealedOf(*d.KeyID), raw) {
			t.Fatal("the private key is stored in clear")
		}
	}

	d, err := f.devs.Register(ctx, p, devices.Input{Name: "Phone", Platform: devices.PlatformAndroid})
	if err != nil || !d.PrivateKeyStored || len(d.PublicKey) != 32 {
		t.Fatalf("register: %+v %v", d, err)
	}
	matches(d)
	var custody string
	if err := f.pool.QueryRow(ctx, `SELECT metadata->>'key_custody' FROM audit_logs WHERE action = 'devices.registered' AND target_id = $1`,
		d.ID.String()).Scan(&custody); err != nil || custody != "core" {
		t.Fatalf("audit custody %q %v", custody, err)
	}

	// A device that brings its own key: nothing stored.
	own, err := f.register(p, "Laptop")
	if err != nil || own.PrivateKeyStored {
		t.Fatalf("device key: %+v %v", own, err)
	}
	if _, stored, err := f.devs.PrivateKey(ctx, f.pool, *own.KeyID); stored || err != nil {
		t.Fatalf("device-held key reported stored: %v", err)
	}

	// Rotating to a Core key stores the new private key; rotating back to a
	// device key wipes it.
	rot, err := f.devs.RotateKey(ctx, p, own.ID, "")
	if err != nil || !rot.PrivateKeyStored || *rot.KeyID == *own.KeyID {
		t.Fatalf("rotate to a Core key: %+v %v", rot, err)
	}
	matches(rot)
	back, err := f.devs.RotateKey(ctx, p, own.ID, newKey(t))
	if err != nil || back.PrivateKeyStored {
		t.Fatalf("rotate to a device key: %+v %v", back, err)
	}
	if sealedOf(*rot.KeyID) != nil {
		t.Fatal("a rotated key's private key was not wiped")
	}
	if _, stored, _ := f.devs.PrivateKey(ctx, f.pool, *rot.KeyID); stored {
		t.Fatal("a revoked key's private key is still served")
	}

	// Revocation wipes it too, whoever revokes (the database does it).
	if err := f.devs.Revoke(ctx, p, d.ID); err != nil {
		t.Fatal(err)
	}
	if sealedOf(*d.KeyID) != nil {
		t.Fatal("a revoked device's private key was not wiped")
	}
	// The database refuses a stored private key of the wrong size.
	if _, err := f.pool.Exec(ctx, `UPDATE device_keys SET private_key_sealed = '\x00' WHERE id = $1`, *back.KeyID); err == nil {
		t.Fatal("a malformed sealed key was stored")
	}

	// Without a sealer the Core cannot generate keys; client keys still work.
	plain := devices.NewService(f.pool, f.users, f.lim, nil, nil)
	if _, err := plain.Register(ctx, p, devices.Input{Name: "Watch", Platform: devices.PlatformAndroid}); !errors.Is(err, devices.ErrKeyGeneration) {
		t.Fatalf("no sealer: %v", err)
	}
}
