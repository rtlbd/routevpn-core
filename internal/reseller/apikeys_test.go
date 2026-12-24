package reseller_test

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// reauther accepts one password.
type reauther struct{ asked atomic.Int64 }

func (r *reauther) Reauthenticate(_ context.Context, _ *authctx.Principal, re auth.Reauth) error {
	r.asked.Add(1)
	if re.Password != "right" {
		return auth.ErrInvalidCredentials
	}
	return nil
}

func (r *reauther) LockLiveSession(context.Context, pgx.Tx, *authctx.Principal) error { return nil }

func right() auth.Reauth { return auth.Reauth{Password: "right"} }

func invalidFields(err error) []string {
	var ve *users.ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	var out []string
	for _, f := range ve.Fields {
		out = append(out, f.Field)
	}
	return out
}

// enable turns the API on for r with a 24-hour limit.
func (f *fixture) enable(r *reseller.Reseller, limit int64) {
	f.t.Helper()
	f.svc.WithReauth(&reauther{})
	if a, err := f.svc.SetAPIAccess(f.ctx, f.boss, r.ID, true, &limit, "wants a website"); err != nil || !a.Enabled || *a.LimitMinor != limit {
		f.t.Fatalf("enable: %+v %v", a, err)
	}
}

// key makes a key with every scope and returns it and its principal.
func (f *fixture) key(p *authctx.Principal, limit int64) (string, *authctx.Principal) {
	f.t.Helper()
	k, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "Shop", Scopes: []string{"cards", "customers"}, LimitMinor: &limit}, right())
	if err != nil {
		f.t.Fatal(err)
	}
	kp, err := f.svc.AuthenticateKey(f.ctx, k)
	if err != nil {
		f.t.Fatal(err)
	}
	return k, kp
}

func TestAPIKeyCreation(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(0)
	re := &reauther{}
	limit := ptr(int64(500))
	good := reseller.NewAPIKey{Name: " Shop ", Scopes: []string{"customers", "cards", "cards"}, LimitMinor: limit, AllowedIPs: []string{"203.0.113.7", "2001:db8::1/32"}}

	// Nothing can confirm the caller: no keys.
	if _, _, err := f.svc.CreateAPIKey(f.ctx, p, good, right()); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("without a re-check: %v", err)
	}
	f.svc.WithReauth(re)
	// Off until an administrator turns it on; the password is not asked for.
	if _, _, err := f.svc.CreateAPIKey(f.ctx, p, good, right()); !errors.Is(err, reseller.ErrAPIDisabled) || re.asked.Load() != 0 {
		t.Fatalf("API off: %v (asked %d)", err, re.asked.Load())
	}
	support := f.staff(admin.RoleSupport)
	if _, err := f.svc.SetAPIAccess(f.ctx, support, r.ID, true, limit, "x"); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("support turns the API on: %v", err)
	}
	if _, err := f.svc.SetAPIAccess(f.ctx, &authctx.Principal{UserID: p.UserID, Permissions: f.boss.Permissions}, r.ID, true, limit, "x"); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("a reseller turns its own API on: %v", err)
	}
	if _, err := f.svc.SetAPIAccess(f.ctx, f.boss, r.ID, true, nil, "x"); !slices.Equal(invalidFields(err), []string{"daily_limit_minor"}) {
		t.Fatalf("on without a limit: %v", err)
	}
	if _, err := f.svc.SetAPIAccess(f.ctx, f.boss, r.ID, true, limit, " "); err == nil {
		t.Fatal("on without a reason")
	}
	f.enable(r, 1000)
	f.svc.WithReauth(re)

	for name, tc := range map[string]struct {
		n     reseller.NewAPIKey
		field string
	}{
		"no name":                {reseller.NewAPIKey{Name: " "}, "name"},
		"long name":              {reseller.NewAPIKey{Name: strings.Repeat("a", 61)}, "name"},
		"unknown scope":          {reseller.NewAPIKey{Name: "X", Scopes: []string{"admin"}, LimitMinor: limit}, "scopes"},
		"spending without limit": {reseller.NewAPIKey{Name: "X", Scopes: []string{"cards"}}, "daily_limit_minor"},
		"zero limit":             {reseller.NewAPIKey{Name: "X", Scopes: []string{"cards"}, LimitMinor: ptr(int64(0))}, "daily_limit_minor"},
		"limit over the cap":     {reseller.NewAPIKey{Name: "X", Scopes: []string{"cards"}, LimitMinor: ptr(int64(1001))}, "daily_limit_minor"},
		"reading with limit":     {reseller.NewAPIKey{Name: "X", LimitMinor: limit}, "daily_limit_minor"},
		"not an address":         {reseller.NewAPIKey{Name: "X", AllowedIPs: []string{"example.com"}}, "allowed_ips"},
		"every address":          {reseller.NewAPIKey{Name: "X", AllowedIPs: []string{"0.0.0.0/0"}}, "allowed_ips"},
		"too many addresses":     {reseller.NewAPIKey{Name: "X", AllowedIPs: slices.Repeat([]string{"203.0.113.7"}, 11)}, "allowed_ips"},
	} {
		if _, _, err := f.svc.CreateAPIKey(f.ctx, p, tc.n, right()); !slices.Equal(invalidFields(err), []string{tc.field}) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if re.asked.Load() != 0 {
		t.Fatal("the password was checked for a key that could not be made")
	}
	if _, _, err := f.svc.CreateAPIKey(f.ctx, p, good, auth.Reauth{Password: "wrong"}); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM reseller_api_keys`); n != 0 {
		t.Fatalf("%d keys after refusals", n)
	}

	key, k, err := f.svc.CreateAPIKey(f.ctx, p, good, right())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, "rvk_") || len(key) != 47 || k.Name != "Shop" || k.Hint != key[43:] || !slices.Equal(k.Scopes, []string{"cards", "customers"}) ||
		*k.LimitMinor != 500 || k.RevokedAt != nil || len(k.AllowedIPs) != 2 || k.AllowedIPs[1] != netip.MustParsePrefix("2001:db8::/32") {
		t.Fatalf("key %q: %+v", key, k)
	}
	// The key is nowhere in the database: not in its row, the audit log or
	// the notice.
	if n := f.count(`SELECT (SELECT count(*) FROM reseller_api_keys k WHERE k::text LIKE '%'||$1||'%')
		+ (SELECT count(*) FROM audit_logs a WHERE a::text LIKE '%'||$1||'%') + (SELECT count(*) FROM notifications n WHERE n::text LIKE '%'||$1||'%')`, key[4:]); n != 0 {
		t.Fatal("the key was stored")
	}
	if n := f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'reseller_api_key_created'`, p.UserID); n != 1 {
		t.Fatalf("%d notices", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.key_created' AND actor_id = $1 AND metadata->>'name' = 'Shop'`, p.UserID); n != 1 {
		t.Fatalf("%d audit entries", n)
	}

	// At most 10 in use; a revoked one makes room.
	for range reseller.MaxAPIKeys - 1 {
		if _, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "Read"}, right()); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "One more"}, right()); !errors.Is(err, reseller.ErrTooManyKeys) {
		t.Fatalf("the 11th key: %v", err)
	}
	for range 2 { // repeating it changes nothing
		if k, err := f.svc.RevokeAPIKey(f.ctx, p, k.ID); err != nil || k.RevokedAt == nil {
			t.Fatalf("revoke: %+v %v", k, err)
		}
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.key_revoked'`); n != 1 {
		t.Fatalf("%d revocations audited", n)
	}
	if _, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "One more"}, right()); err != nil {
		t.Fatal(err)
	}
	a, err := f.svc.APIAccess(f.ctx, p)
	if err != nil || len(a.Keys) != 11 || a.Keys[10].ID != k.ID || !a.Enabled || *a.LimitMinor != 1000 || a.Currency != "BDT" {
		t.Fatalf("access: %+v %v", a, err)
	}
	// A suspended reseller makes no keys.
	if _, err := f.svc.SetStatus(f.ctx, f.boss, r.ID, true, "late"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "X"}, right()); !errors.Is(err, reseller.ErrSuspended) {
		t.Fatalf("suspended: %v", err)
	}
}

func TestAPIKeyAuthentication(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(0)
	f.enable(r, 1000)
	from := func(ip string) context.Context { return reqctx.WithClientIP(f.ctx, netip.MustParseAddr(ip)) }
	invalid := func(what, key string, ctx context.Context) {
		t.Helper()
		if kp, err := f.svc.AuthenticateKey(ctx, key); !errors.Is(err, reseller.ErrInvalidAPIKey) || kp != nil {
			t.Fatalf("%s: %+v %v", what, kp, err)
		}
	}
	key, kp := f.key(p, 100)
	// No staff permission reaches the key's principal, even if the account
	// has some, and it is not a session.
	if err := (admin.Repository{}).GrantRole(f.ctx, f.pool, p.UserID, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	kp2, err := f.svc.AuthenticateKey(f.ctx, key)
	if err != nil || kp2.UserID != p.UserID || len(kp2.Permissions) != 0 || kp2.SessionID != uuid.Nil || kp2.MFAEnabled || kp2.PasskeySession ||
		kp2.APIKey == nil || kp2.APIKey.ID != kp.APIKey.ID {
		t.Fatalf("principal: %+v %v", kp2, err)
	}
	if !kp2.KeyAllows("read") || !kp2.KeyAllows("cards") || kp2.KeyAllows("") || kp2.KeyAllows("admin") || !p.KeyAllows("") {
		t.Fatal("KeyAllows")
	}
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM user_roles ur USING roles r WHERE r.id = ur.role_id AND ur.user_id = $1 AND r.name = $2`,
		p.UserID, admin.RoleSuperadmin); err != nil {
		t.Fatal(err)
	}
	invalid("empty", "", f.ctx)
	invalid("prefix only", "rvk_", f.ctx)
	invalid("unknown", "rvk_"+strings.Repeat("a", 43), f.ctx)
	invalid("longer", key+"a", f.ctx)
	invalid("changed", key[:46]+string(key[46]^1), f.ctx)

	// Networks.
	limited, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "Office", AllowedIPs: []string{"203.0.113.0/24"}}, right())
	if err != nil {
		t.Fatal(err)
	}
	invalid("another address", limited, from("198.51.100.1"))
	invalid("an unknown address", limited, f.ctx)
	for _, ip := range []string{"203.0.113.9", "::ffff:203.0.113.9"} {
		if _, err := f.svc.AuthenticateKey(from(ip), limited); err != nil {
			t.Fatalf("from %s: %v", ip, err)
		}
	}
	a, _ := f.svc.APIAccess(f.ctx, p)
	if a.Keys[0].LastUsedAt == nil || a.Keys[0].LastUsedIP == nil || a.Keys[0].LastUsedIP.String() != "203.0.113.9" {
		t.Fatalf("last use: %+v", a.Keys[0])
	}

	// The administrator's switch works at once, both ways.
	if a, err := f.svc.SetAPIAccess(f.ctx, f.boss, r.ID, false, nil, "abuse"); err != nil || a.Enabled || *a.LimitMinor != 1000 {
		t.Fatalf("off: %+v %v", a, err)
	}
	invalid("API off", key, f.ctx)
	if _, err := f.svc.SetAPIAccess(f.ctx, f.boss, r.ID, true, ptr(int64(1000)), "sorted out"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AuthenticateKey(f.ctx, key); err != nil {
		t.Fatalf("on again: %v", err)
	}
	// An account that is not active.
	if _, err := f.pool.Exec(f.ctx, `UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`, p.UserID); err != nil {
		t.Fatal(err)
	}
	invalid("suspended account", key, f.ctx)
	if _, err := f.pool.Exec(f.ctx, `UPDATE users SET status = 'active', suspended_at = NULL WHERE id = $1`, p.UserID); err != nil {
		t.Fatal(err)
	}

	// Revoked: by an administrator, only through its own reseller, and by
	// the reseller, only its own.
	r2, p2 := f.newReseller(0)
	if _, err := f.svc.AdminRevokeAPIKey(f.ctx, f.boss, r2.ID, kp.APIKey.ID); !errors.Is(err, reseller.ErrNotFound) {
		t.Fatalf("through another reseller: %v", err)
	}
	if _, err := f.svc.RevokeAPIKey(f.ctx, p2, kp.APIKey.ID); !errors.Is(err, reseller.ErrNotFound) {
		t.Fatalf("another reseller's key: %v", err)
	}
	if _, err := f.svc.AdminRevokeAPIKey(f.ctx, f.staff(admin.RoleSupport), r.ID, kp.APIKey.ID); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("support revokes: %v", err)
	}
	if _, err := f.svc.AdminRevokeAPIKey(f.ctx, f.boss, r.ID, kp.APIKey.ID); err != nil {
		t.Fatal(err)
	}
	invalid("revoked", key, f.ctx)

	// Deleting the account revokes the rest.
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AccountDeleted(f.ctx, tx, p.UserID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM reseller_api_keys WHERE reseller_id = $1 AND revoked_at IS NULL`, r.ID); n != 0 {
		t.Fatalf("%d keys of a deleted account", n)
	}
}

// TestAPIKeyScopes: the service refuses what the route table would, so a
// wiring mistake there opens nothing.
// 300 requests a minute for each key, whatever address they come from. A
// refused address does not count, and another key is not affected.
func TestAPIKeyRequestLimit(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(0)
	f.enable(r, 1000)
	key, _ := f.key(p, 100) // authenticates once
	other, _ := f.key(p, 100)
	for i := range 299 {
		ctx := reqctx.WithClientIP(f.ctx, netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}))
		if _, err := f.svc.AuthenticateKey(ctx, key); err != nil {
			t.Fatalf("request %d: %v", i+2, err)
		}
	}
	var limited *ratelimit.ExceededError
	if kp, err := f.svc.AuthenticateKey(f.ctx, key); !errors.As(err, &limited) || limited.RetryAfter <= 0 || kp != nil {
		t.Fatalf("request 301: %+v %v", kp, err)
	}
	if _, err := f.svc.AuthenticateKey(f.ctx, other); err != nil {
		t.Fatalf("another key: %v", err)
	}
}

func TestAPIKeyScopes(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(1000)
	f.enable(r, 1000)
	k, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "Read"}, right())
	if err != nil {
		t.Fatal(err)
	}
	read, err := f.svc.AuthenticateKey(f.ctx, k)
	if err != nil {
		t.Fatal(err)
	}
	_, all := f.key(p, 1000)
	id := uuid.New()
	order := reseller.CardOrder{Name: "B", PlanID: f.plan.ID, Count: 1, Reference: "r"}
	calls := map[string]func(p *authctx.Principal) error{
		"OrderCards":  func(p *authctx.Principal) error { _, err := f.svc.OrderCards(f.ctx, p, order); return err },
		"ExportCards": func(p *authctx.Principal) error { _, err := f.svc.ExportCards(f.ctx, p, id); return err },
		"SellTerm":    func(p *authctx.Principal) error { _, err := f.svc.SellTerm(f.ctx, p, id, f.plan.ID); return err },
		"CreateCustomer": func(p *authctx.Principal) error {
			_, err := f.svc.InviteCustomer(f.ctx, p, "x@example.com")
			return err
		},
	}
	for name, call := range calls {
		if err := call(read); !errors.Is(err, reseller.ErrForbidden) {
			t.Errorf("%s with a key that only reads: %v", name, err)
		}
	}
	calls = map[string]func(p *authctx.Principal) error{
		"RevealCard":   func(p *authctx.Principal) error { _, err := f.svc.RevealCard(f.ctx, p, id); return err },
		"ResetCard":    func(p *authctx.Principal) error { _, err := f.svc.ResetCard(f.ctx, p, "", id, "x"); return err },
		"APIAccess":    func(p *authctx.Principal) error { _, err := f.svc.APIAccess(f.ctx, p); return err },
		"RevokeAPIKey": func(p *authctx.Principal) error { _, err := f.svc.RevokeAPIKey(f.ctx, p, p.APIKey.ID); return err },
		"CreateAPIKey": func(p *authctx.Principal) error {
			_, _, err := f.svc.CreateAPIKey(f.ctx, p, reseller.NewAPIKey{Name: "X"}, right())
			return err
		},
	}
	for name, call := range calls {
		if err := call(all); !errors.Is(err, reseller.ErrForbidden) {
			t.Errorf("%s with a key: %v", name, err)
		}
	}
	if n := f.count(`SELECT count(*) FROM card_batches`); n != 0 {
		t.Fatalf("%d batches", n)
	}
}

func TestAPIKeySpendLimits(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(100_000)
	f.enable(r, 700)
	_, k1 := f.key(p, 500) // 5 cards
	_, k2 := f.key(p, 500)
	buy := func(p *authctx.Principal, ref string, n int) error {
		_, err := f.svc.OrderCards(f.ctx, p, reseller.CardOrder{Name: "B", PlanID: f.plan.ID, Count: n, Reference: ref})
		return err
	}
	if err := buy(k1, "over", 6); !errors.Is(err, reseller.ErrSpendLimit) {
		t.Fatalf("over the key's limit: %v", err)
	}
	if err := buy(k1, "all", 4); err != nil {
		t.Fatal(err)
	}
	// A sale counts too: 400 + 100 reaches the key's limit exactly.
	c := f.activeCustomer(p)
	if s, err := f.svc.SellTerm(f.ctx, k1, c, f.plan.ID); err != nil || s.Transaction.APIKeyID == nil || *s.Transaction.APIKeyID != k1.APIKey.ID {
		t.Fatalf("sale: %+v %v", s, err)
	}
	if _, err := f.svc.SellTerm(f.ctx, k1, c, f.plan.ID); !errors.Is(err, reseller.ErrSpendLimit) {
		t.Fatalf("a sale over the key's limit: %v", err)
	}
	// The reseller's limit covers all keys: 500 + 200.
	if err := buy(k2, "cap-over", 3); !errors.Is(err, reseller.ErrSpendLimit) {
		t.Fatalf("over the reseller's limit: %v", err)
	}
	if err := buy(k2, "cap", 2); err != nil {
		t.Fatal(err)
	}
	a, _ := f.svc.APIAccess(f.ctx, p)
	if a.SpentMinor != 700 || a.Keys[0].SpentMinor+a.Keys[1].SpentMinor != 700 {
		t.Fatalf("spent: %+v", a)
	}
	// The dashboard has no such limit, and does not use it up.
	if _, err := f.svc.BuyCards(f.ctx, p, "Mine", f.plan.ID, 20); err != nil {
		t.Fatal(err)
	}
	// Lowering the reseller's limit binds keys made before.
	if _, err := f.svc.SetAPIAccess(f.ctx, f.boss, r.ID, true, ptr(int64(800)), "x"); err != nil {
		t.Fatal(err)
	}
	if err := buy(k2, "cap-2", 2); !errors.Is(err, reseller.ErrSpendLimit) {
		t.Fatalf("over the new limit: %v", err)
	}
	// Refused purchases left nothing.
	if n := f.count(`SELECT count(*) FROM reseller_card_orders`); n != 2 {
		t.Fatalf("%d orders", n)
	}
	// What the audit log says about a key's purchase.
	if n := f.count(`SELECT count(*) FROM reseller_transactions WHERE api_key_id IS NOT NULL`); n != 3 {
		t.Fatalf("%d purchases with a key", n)
	}
	f.reconciled()
	// One key's purchases, newest first and paged; another reseller finds
	// nothing by it.
	list, err := f.svc.Transactions(f.ctx, p, reseller.TransactionFilter{APIKeyID: k1.APIKey.ID})
	if err != nil || len(list) != 2 || list[0].Kind != "subscription" || *list[1].APIKeyID != k1.APIKey.ID {
		t.Fatalf("purchases with the key: %+v %v", list, err)
	}
	next, err := f.svc.AdminTransactions(f.ctx, f.boss, r.ID, reseller.TransactionFilter{APIKeyID: k1.APIKey.ID, Before: list[0].ID, Limit: 1})
	if err != nil || len(next) != 1 || next[0].ID != list[1].ID {
		t.Fatalf("next page: %+v %v", next, err)
	}
	_, other := f.newReseller(0)
	if l, err := f.svc.Transactions(f.ctx, other, reseller.TransactionFilter{APIKeyID: k1.APIKey.ID}); err != nil || len(l) != 0 {
		t.Fatalf("another reseller's key: %+v %v", l, err)
	}
}

// TestAPIKeyWindow: a purchase counts for 24 hours and no longer.
func TestAPIKeyWindow(t *testing.T) {
	f := newFixture(t)
	for age, want := range map[string]error{"23 hours 59 minutes": reseller.ErrSpendLimit, "24 hours 1 minute": nil} {
		r, p := f.newReseller(1000)
		f.enable(r, 100)
		_, k := f.key(p, 100)
		b, err := f.svc.BuyCards(f.ctx, p, "Mine", f.plan.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(f.ctx, `INSERT INTO reseller_transactions (reseller_id, kind, amount_minor, balance_after, currency, plan_id,
				quantity, unit_wholesale_minor, card_batch_id, description, api_key_id, created_at)
			VALUES ($1, 'card_batch', -100, 800, 'BDT', $4, 1, 100, $5, 'earlier', $2, now() - $3::interval)`,
			r.ID, k.APIKey.ID, age, f.plan.ID, b.Batch.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.OrderCards(f.ctx, k, reseller.CardOrder{Name: "B", PlanID: f.plan.ID, Count: 1, Reference: "a"}); !errors.Is(err, want) {
			t.Errorf("a purchase %s ago: %v", age, err)
		}
	}
}

// TestAPIKeyConcurrentSpending: purchases racing on two keys never pass a
// limit, and an order raced with itself is paid once.
func TestAPIKeyConcurrentSpending(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(100_000)
	f.enable(r, 700)
	_, k1 := f.key(p, 500)
	_, k2 := f.key(p, 500)
	var ok, limited atomic.Int64
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			k := []*authctx.Principal{k1, k2}[i%2]
			_, err := f.svc.OrderCards(f.ctx, k, reseller.CardOrder{Name: "B", PlanID: f.plan.ID, Count: 1, Reference: uuid.NewString()})
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, reseller.ErrSpendLimit):
				limited.Add(1)
			default:
				t.Errorf("order: %v", err)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 7 || limited.Load() != 9 {
		t.Fatalf("%d bought, %d limited", ok.Load(), limited.Load())
	}

	var fresh, replayed atomic.Int64
	before := f.count(`SELECT count(*) FROM card_batches`)
	for range 8 {
		wg.Go(func() {
			b, err := f.svc.OrderCards(f.ctx, p, reseller.CardOrder{Name: "Same", PlanID: f.plan.ID, Count: 2, Reference: "same"})
			if err != nil {
				t.Errorf("same order: %v", err)
				return
			}
			if len(b.Numbers) != 2 {
				t.Errorf("%d numbers", len(b.Numbers))
			}
			if b.Replayed {
				replayed.Add(1)
			} else {
				fresh.Add(1)
			}
		})
	}
	wg.Wait()
	if fresh.Load() != 1 || replayed.Load() != 7 || f.count(`SELECT count(*) FROM card_batches`) != before+1 {
		t.Fatalf("%d fresh, %d replayed", fresh.Load(), replayed.Load())
	}
	f.reconciled()
}

func TestCardOrderReference(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(1000)
	f.enable(r, 1000)
	_, k := f.key(p, 1000)
	order := reseller.CardOrder{Name: " Eid ", PlanID: f.plan.ID, Count: 3, Reference: "inv-1"}
	first, err := f.svc.OrderCards(f.ctx, k, order)
	if err != nil || first.Replayed || first.BalanceBefore != 1000 || len(first.Numbers) != 3 {
		t.Fatalf("first: %+v %v", first, err)
	}
	// One card is activated meanwhile: its number signs in to the
	// customer's account and must not come back.
	if _, err := f.cards.Redeem(f.ctx, &authctx.Principal{UserID: f.user()}, first.Numbers[1]); err != nil {
		t.Fatal(err)
	}
	// Repeating it, with a key or in the dashboard, pays nothing.
	for _, who := range []*authctx.Principal{k, p} {
		again, err := f.svc.OrderCards(f.ctx, who, order)
		if err != nil || !again.Replayed || again.Batch.ID != first.Batch.ID || again.Transaction.ID != first.Transaction.ID ||
			again.BalanceBefore != 1000 || !slices.Equal(again.Numbers, []string{first.Numbers[0], first.Numbers[2]}) {
			t.Fatalf("again: %+v %v", again, err)
		}
	}
	if m, _ := f.svc.Me(f.ctx, p); m.BalanceMinor != 700 {
		t.Fatalf("balance %d", m.BalanceMinor)
	}
	// Audited as an export; the key is named when a key asked.
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'cards.numbers_exported'`); n != 2 {
		t.Fatalf("%d exports audited", n)
	}
	// A key gives out only what it bought: not another key's order, nor what
	// was bought in the dashboard, though all are the same reseller's.
	_, k2 := f.key(p, 100)
	if _, err := f.svc.OrderCards(f.ctx, k2, order); !errors.Is(err, reseller.ErrReferenceUsed) {
		t.Fatalf("another key's order: %v", err)
	}
	if _, err := f.svc.ExportCards(f.ctx, k2, first.Batch.ID); !errors.Is(err, cards.ErrNotFound) {
		t.Fatalf("export of another key's batch: %v", err)
	}
	mine, err := f.svc.OrderCards(f.ctx, p, reseller.CardOrder{Name: "Mine", PlanID: f.plan.ID, Count: 1, Reference: "desk"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.OrderCards(f.ctx, k, reseller.CardOrder{Name: "Mine", PlanID: f.plan.ID, Count: 1, Reference: "desk"}); !errors.Is(err, reseller.ErrReferenceUsed) {
		t.Fatalf("a key repeats an order of the dashboard: %v", err)
	}
	if _, err := f.svc.ExportCards(f.ctx, k, mine.Batch.ID); !errors.Is(err, cards.ErrNotFound) {
		t.Fatalf("a key exports a batch of the dashboard: %v", err)
	}
	if x, err := f.svc.ExportCards(f.ctx, k, first.Batch.ID); err != nil || len(x.Cards) != 2 {
		t.Fatalf("its own: %+v %v", x, err)
	}
	// A full number can be looked up in a session, not with a key.
	if _, err := f.svc.Cards(f.ctx, k, cards.CardFilter{Query: first.Numbers[1]}); !slices.Equal(invalidFields(err), []string{"q"}) {
		t.Fatalf("a key looks a number up: %v", err)
	}
	if l, err := f.svc.Cards(f.ctx, k, cards.CardFilter{Query: first.Numbers[1][8:]}); err != nil || len(l) == 0 {
		t.Fatalf("last digits: %v %v", l, err)
	}
	if l, err := f.svc.Cards(f.ctx, p, cards.CardFilter{Query: first.Numbers[1]}); err != nil || len(l) != 1 {
		t.Fatalf("in a session: %v %v", l, err)
	}
	// Anything different under the same reference is refused.
	for _, change := range []func(o *reseller.CardOrder){
		func(o *reseller.CardOrder) { o.Count = 4 },
		func(o *reseller.CardOrder) { o.Name = "Puja" },
		func(o *reseller.CardOrder) { o.PlanID = uuid.New() },
	} {
		o := order
		change(&o)
		if _, err := f.svc.OrderCards(f.ctx, k, o); !errors.Is(err, reseller.ErrReferenceUsed) {
			t.Fatalf("a different order: %v", err)
		}
	}
	// A key must send one; it is trimmed and bounded.
	for _, ref := range []string{"", " ", "a\nb", strings.Repeat("a", 101)} {
		o := order
		o.Reference = ref
		if _, err := f.svc.OrderCards(f.ctx, k, o); !slices.Equal(invalidFields(err), []string{"reference"}) {
			t.Fatalf("reference %q: %v", ref, err)
		}
	}
	// Another reseller's references are its own.
	_, p2 := f.newReseller(1000)
	other, err := f.svc.OrderCards(f.ctx, p2, order)
	if err != nil || other.Replayed || other.Batch.ID == first.Batch.ID {
		t.Fatalf("another reseller: %+v %v", other, err)
	}
	f.reconciled()
}

// TestRevokedKeyCannotBuy: a key revoked (or an API turned off) after the
// request was authenticated buys nothing.
func TestRevokedKeyCannotBuy(t *testing.T) {
	f := newFixture(t)
	r, p := f.newReseller(1000)
	f.enable(r, 1000)
	_, k1 := f.key(p, 1000)
	_, k2 := f.key(p, 1000)
	if _, err := f.svc.RevokeAPIKey(f.ctx, p, k1.APIKey.ID); err != nil {
		t.Fatal(err)
	}
	order := reseller.CardOrder{Name: "B", PlanID: f.plan.ID, Count: 1, Reference: "x"}
	if _, err := f.svc.OrderCards(f.ctx, k1, order); !errors.Is(err, reseller.ErrInvalidAPIKey) {
		t.Fatalf("revoked: %v", err)
	}
	if _, err := f.svc.InviteCustomer(f.ctx, k1, "late@example.com"); !errors.Is(err, reseller.ErrInvalidAPIKey) {
		t.Fatalf("revoked, invite: %v", err)
	}
	// The account suspended after the request was authenticated.
	setStatus := func(q string) {
		t.Helper()
		if _, err := f.pool.Exec(f.ctx, `UPDATE users SET `+q+` WHERE id = $1`, p.UserID); err != nil {
			t.Fatal(err)
		}
	}
	setStatus(`status = 'suspended', suspended_at = now()`)
	for _, who := range []*authctx.Principal{k2, p} {
		if _, err := f.svc.OrderCards(f.ctx, who, order); !errors.Is(err, auth.ErrAccountSuspended) {
			t.Fatalf("suspended account: %v", err)
		}
	}
	setStatus(`status = 'active', suspended_at = NULL`)
	if _, err := f.svc.SetAPIAccess(f.ctx, f.boss, r.ID, false, nil, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.OrderCards(f.ctx, k2, order); !errors.Is(err, reseller.ErrInvalidAPIKey) {
		t.Fatalf("API off: %v", err)
	}
	if m, _ := f.svc.Me(f.ctx, p); m.BalanceMinor != 1000 {
		t.Fatalf("balance %d", m.BalanceMinor)
	}
}
