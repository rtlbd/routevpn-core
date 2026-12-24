package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/auth"
)

// regexpParam matches a path parameter of a route pattern.
var regexpParam = regexp.MustCompile(`\{[^}]+\}`)

// TestResellerAPIKeysHTTP covers ADR-0052 over HTTP: who may turn the API
// on and make keys, what a key opens (only the reseller endpoints that name
// a scope), and buying with one.
func TestResellerAPIKeysHTTP(t *testing.T) {
	s := newStack(t, map[string]string{"PUBLIC_URL": "https://api.example.com/"})
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	noPerms, _ := s.staffWithMFA("noperms", admin.RoleCustomer)
	_, plain, _ := s.signUp("plain")

	r := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 30,
		"device_limit": 2, "public": true, "prices": []map[string]any{{"currency": "BDT", "amount_minor": 100}}})
	s.expect(r, 201, "")
	planID := r.data()["id"].(string)
	shop := func(name string) (id, access string) {
		email, access, _ := s.signUp(name)
		r := s.do("POST", "/api/v1/admin/resellers", boss, map[string]any{"user_id": s.account(email).ID.String(), "name": name, "currency": "BDT",
			"deposit": map[string]any{"amount_minor": 10000, "reason": "cash"}})
		s.expect(r, 201, "")
		return r.data()["id"].(string), access
	}
	shopID, seller := shop("shop")
	otherID, _ := shop("other")

	// --- the administrator's switch ---------------------------------------------
	apiPath := "/api/v1/admin/resellers/" + shopID + "/api"
	on := map[string]any{"enabled": true, "daily_limit_minor": 1000, "reason": "has a website"}
	for _, m := range []string{"GET", "PUT"} {
		var body any
		if m == "PUT" {
			body = on
		}
		s.expect(s.do(m, apiPath, "", body), 401, "unauthenticated")
		s.expect(s.do(m, apiPath, seller, body), 403, "mfa_enrollment_required")
		s.expect(s.do(m, apiPath, noPerms, body), 403, "forbidden")
	}
	s.expect(s.do("PUT", apiPath, support, on), 403, "forbidden") // reads only
	s.expectFields(s.do("PUT", apiPath, boss, map[string]any{"daily_limit_minor": 5, "reason": "x"}), "enabled")
	s.expectFields(s.do("PUT", apiPath, boss, map[string]any{"enabled": true, "reason": "x"}), "daily_limit_minor")
	s.expectFields(s.do("PUT", apiPath, boss, map[string]any{"enabled": true, "daily_limit_minor": 5}), "reason")
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+uuid.NewString()+"/api", boss, on), 404, "not_found")

	const keys = "/api/v1/reseller/api-keys"
	newKey := map[string]any{"name": "Website", "scopes": []string{"cards", "customers"}, "daily_limit_minor": 500, "password": pw}
	s.expect(s.do("GET", keys, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", keys, plain, nil), 403, "forbidden")
	s.expect(s.do("POST", keys, plain, newKey), 403, "forbidden")
	s.expect(s.do("POST", keys, seller, newKey), 403, "forbidden") // not turned on yet
	r = s.do("PUT", apiPath, boss, on)
	s.expect(r, 200, "")
	if d := r.data(); d["enabled"] != true || d["daily_limit_minor"].(float64) != 1000 || d["max_keys"].(float64) != 10 || d["base_url"] != "https://api.example.com/api/v1" || len(d["keys"].([]any)) != 0 {
		t.Fatalf("settings: %s", r.raw)
	}

	// --- making a key -------------------------------------------------------------
	wrong := map[string]any{"name": "Website", "password": "not the password"}
	s.expect(s.do("POST", keys, seller, wrong), 401, "invalid_credentials")
	s.expectFields(s.do("POST", keys, seller, map[string]any{"name": "", "password": pw}), "name")
	s.expect(s.do("POST", keys, seller, map[string]any{"name": "X", "password": pw, "card_code": "1"}), 422, "validation_failed")
	mk := func(body map[string]any) (key, id string) {
		t.Helper()
		r := s.do("POST", keys, seller, body)
		s.expect(r, 201, "")
		if r.header.Get("Cache-Control") != "no-store" {
			t.Fatal("the answer with the key may be cached")
		}
		return r.data()["key"].(string), r.data()["api_key"].(map[string]any)["id"].(string)
	}
	key, keyID := mk(newKey)
	reader, readerID := mk(map[string]any{"name": "Reports", "password": pw})
	r = s.do("GET", keys, seller, nil)
	s.expect(r, 200, "")
	if strings.Contains(r.raw, key[4:]) || !strings.Contains(r.raw, `"hint":"`+key[43:]+`"`) {
		t.Fatalf("list: %s", r.raw)
	}
	s.expect(s.do("GET", apiPath, support, nil), 200, "")

	// --- what a key opens ------------------------------------------------------------
	// Every reseller endpoint: open exactly as its row in the table says.
	fill := strings.NewReplacer("{userID}", uuid.NewString(), "{batchID}", uuid.NewString(), "{cardID}", uuid.NewString(), "{keyID}", keyID)
	for _, rt := range v1.ResellerRoutes() {
		var body any
		if rt.Method == http.MethodPost {
			body = map[string]any{}
		}
		path := "/api/v1/reseller" + fill.Replace(rt.Pattern)
		full, read := s.do(rt.Method, path, key, body), s.do(rt.Method, path, reader, body)
		if (rt.KeyScope == "") != (full.code == 403) {
			t.Errorf("%s %s with every scope: %d %s", rt.Method, rt.Pattern, full.code, full.raw)
		}
		if (rt.KeyScope != "read") != (read.code == 403) {
			t.Errorf("%s %s with a key that reads: %d %s", rt.Method, rt.Pattern, read.code, read.raw)
		}
	}
	// Nowhere else: not the account, not the VPN, not the admin API.
	for _, rt := range v1.AdminRoutes() {
		p := regexpParam.ReplaceAllString(rt.Pattern, uuid.NewString())
		if r := s.do(rt.Method, "/api/v1/admin"+p, key, nil); r.code != 401 || r.errCode() != "unauthenticated" {
			t.Errorf("%s /admin%s with a key: %d", rt.Method, rt.Pattern, r.code)
		}
	}
	for _, p := range []string{"GET /profile", "DELETE /profile", "GET /profile/sessions", "GET /devices", "GET /vpn/servers", "GET /vpn/connections",
		"GET /subscriptions", "GET /payments", "GET /notifications", "POST /cards/redeem", "POST /auth/password/change", "POST /profile/passkeys/options"} {
		m, path, _ := strings.Cut(p, " ")
		if r := s.do(m, "/api/v1"+path, key, nil); r.code != 401 && r.code != 404 && r.code != 405 {
			t.Errorf("%s with a key: %d %s", p, r.code, r.raw)
		}
	}
	for _, bad := range []string{"rvk_", "rvk_" + strings.Repeat("x", 43), key + "x"} {
		s.expect(s.do("GET", "/api/v1/reseller/account", bad, nil), 401, "unauthenticated")
	}

	// --- buying cards ------------------------------------------------------------------
	const batches = "/api/v1/reseller/card-batches"
	order := map[string]any{"name": "Web", "plan_id": planID, "count": 2, "reference": "order-1"}
	s.expectFields(s.do("POST", batches, key, map[string]any{"name": "Web", "plan_id": planID, "count": 2}), "reference")
	s.expectFields(s.do("POST", batches, seller, map[string]any{"name": "Web", "plan_id": planID, "count": 2, "reference": " "}), "reference")
	r = s.do("POST", batches, key, order)
	s.expect(r, 201, "")
	batch := r.data()["batch"].(map[string]any)["id"]
	if tx := r.data()["transaction"].(map[string]any); tx["api_key_id"] != keyID || tx["amount_minor"].(float64) != -200 {
		t.Fatalf("transaction: %v", tx)
	}
	again := s.do("POST", batches, key, order)
	s.expect(again, 200, "")
	if again.header.Get("Idempotent-Replayed") != "true" || again.data()["batch"].(map[string]any)["id"] != batch || len(again.data()["numbers"].([]any)) != 2 ||
		again.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("again: %s", again.raw)
	}
	order["count"] = 3
	s.expect(s.do("POST", batches, key, order), 409, "conflict")
	order["reference"], order["count"] = "order-2", 4
	s.expect(s.do("POST", batches, key, order), 409, "spend_limit_reached") // 200 + 400 > 500
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action LIKE 'reseller.%' AND metadata->>'reseller_key_id' = $1`, keyID); n != 1 {
		t.Fatalf("%d purchases audited with the key", n)
	}
	// Without a reference nothing changed for the dashboard.
	s.expect(s.do("POST", batches, seller, map[string]any{"name": "Mine", "plan_id": planID, "count": 1}), 201, "")

	// --- customers -----------------------------------------------------------------------
	r = s.do("POST", "/api/v1/reseller/customers", key, map[string]any{"email": s.email("buyer"), "password": createdPW})
	s.expect(r, 201, "")
	sell := "/api/v1/reseller/customers/" + r.data()["user_id"].(string) + "/subscriptions"
	s.expectFields(s.do("POST", sell, key, map[string]any{"plan_id": planID}), "Idempotency-Key")
	h := map[string]string{"Idempotency-Key": "sale-" + s.suffix}
	first := s.doH("POST", sell, key, map[string]any{"plan_id": planID}, h)
	s.expect(first, 201, "")
	second := s.doH("POST", sell, key, map[string]any{"plan_id": planID}, h)
	s.expect(second, 201, "")
	if second.header.Get("Idempotent-Replayed") != "true" {
		t.Fatal("the repeated sale was not a replay")
	}
	// The ledger of one key.
	for access, path := range map[string]string{seller: "/api/v1/reseller/transactions", support: "/api/v1/admin/resellers/" + shopID + "/transactions"} {
		r = s.do("GET", path+"?api_key_id="+keyID, access, nil)
		s.expect(r, 200, "")
		if n := strings.Count(r.raw, `"api_key_id":"`+keyID+`"`); n != 2 || strings.Contains(r.raw, `"api_key_id":null`) {
			t.Fatalf("%s: %s", path, r.raw)
		}
		s.expectFields(s.do("GET", path+"?api_key_id=x", access, nil), "api_key_id")
	}
	// The scope is checked before a stored answer is replayed.
	s.expect(s.doH("POST", sell, reader, map[string]any{"plan_id": planID}, h), 403, "forbidden")
	if n := s.count(`SELECT count(*) FROM reseller_transactions WHERE kind = 'subscription' AND api_key_id = $1`, keyID); n != 1 {
		t.Fatalf("%d sales", n)
	}

	// What the API guide says to do after a refusal: fix the cause, then use a
	// new Idempotency-Key. The old one keeps the refusal.
	wallet := "/api/v1/admin/resellers/" + shopID
	left := int64(s.do("GET", "/api/v1/reseller/account", seller, nil).data()["balance_minor"].(float64))
	s.expect(s.do("POST", wallet+"/adjust", boss, map[string]any{"amount_minor": -left, "reason": "empty"}), 201, "")
	h["Idempotency-Key"] = "sale-2-" + s.suffix
	s.expect(s.doH("POST", sell, key, map[string]any{"plan_id": planID}, h), 409, "insufficient_balance")
	s.expect(s.do("POST", wallet+"/credit", boss, map[string]any{"amount_minor": left, "reason": "topped up"}), 201, "")
	s.expect(s.doH("POST", sell, key, map[string]any{"plan_id": planID}, h), 409, "insufficient_balance")
	h["Idempotency-Key"] = "sale-3-" + s.suffix
	s.expect(s.doH("POST", sell, key, map[string]any{"plan_id": planID}, h), 200, "") // extends the term

	// --- turning off -----------------------------------------------------------------------
	revoke := func(reseller, key string) string {
		return "/api/v1/admin/resellers/" + reseller + "/api-keys/" + key + "/revoke"
	}
	s.expect(s.do("POST", revoke(shopID, readerID), "", nil), 401, "unauthenticated")
	s.expect(s.do("POST", revoke(shopID, readerID), support, nil), 403, "forbidden")
	s.expect(s.do("POST", revoke(otherID, readerID), boss, nil), 404, "not_found")
	r = s.do("POST", revoke(shopID, readerID), boss, nil)
	s.expect(r, 200, "")
	if r.data()["revoked_at"] == nil {
		t.Fatalf("revoked: %s", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/reseller/account", reader, nil), 401, "unauthenticated")
	s.expect(s.do("GET", "/api/v1/reseller/account", key, nil), 200, "")
	s.expect(s.do("PUT", apiPath, boss, map[string]any{"enabled": false, "reason": "abuse"}), 200, "")
	s.expect(s.do("GET", "/api/v1/reseller/account", key, nil), 401, "unauthenticated")
	s.expect(s.do("GET", "/api/v1/reseller/account", seller, nil), 200, "") // the session goes on
	s.expect(s.do("PUT", apiPath, boss, on), 200, "")
	s.expect(s.do("GET", "/api/v1/reseller/account", key, nil), 200, "")
	s.expect(s.do("POST", keys+"/"+keyID+"/revoke", plain, nil), 403, "forbidden")
	s.expect(s.do("POST", keys+"/"+uuid.NewString()+"/revoke", seller, nil), 404, "not_found")
	s.expect(s.do("POST", keys+"/"+keyID+"/revoke", seller, nil), 200, "")
	s.expect(s.do("GET", "/api/v1/reseller/account", key, nil), 401, "unauthenticated")
}

// TestResellerAPIKeyNeedsTwoFactorCode: with two-factor authentication on,
// the password alone makes no key.
func TestResellerAPIKeyNeedsTwoFactorCode(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	seller, sellerID := s.staffWithMFA("shop", admin.RoleCustomer)
	r := s.do("POST", "/api/v1/admin/resellers", boss, map[string]any{"user_id": sellerID, "name": "Shop", "currency": "BDT"})
	s.expect(r, 201, "")
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+r.data()["id"].(string)+"/api", boss,
		map[string]any{"enabled": true, "daily_limit_minor": 1000, "reason": "x"}), 200, "")
	s.expectFields(s.do("POST", "/api/v1/reseller/api-keys", seller, map[string]any{"name": "X", "password": pw}), "code")
	s.expect(s.do("POST", "/api/v1/reseller/api-keys", seller, map[string]any{"name": "X", "password": pw, "code": "000000"}), 401, "invalid_mfa_code")
	if n := s.count(`SELECT count(*) FROM reseller_api_keys`); n != 0 {
		t.Fatalf("%d keys", n)
	}
}

// TestPasswordResetRevokesAPIKeys: whoever knew the old password may have
// made a key, so a reset ends them all; and a request whose session ended
// makes none.
func TestPasswordResetRevokesAPIKeys(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	email, seller, _ := s.signUp("shop")
	r := s.do("POST", "/api/v1/admin/resellers", boss, map[string]any{"user_id": s.account(email).ID.String(), "name": "Shop", "currency": "BDT"})
	s.expect(r, 201, "")
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+r.data()["id"].(string)+"/api", boss,
		map[string]any{"enabled": true, "daily_limit_minor": 1000, "reason": "x"}), 200, "")
	r = s.do("POST", "/api/v1/reseller/api-keys", seller, map[string]any{"name": "Theirs", "password": pw})
	s.expect(r, 201, "")
	key := r.data()["key"].(string)
	s.expect(s.do("GET", "/api/v1/reseller/account", key, nil), 200, "")

	// 300 requests a minute for each key, counted in Valkey. The dashboard
	// is not affected.
	r = s.do("GET", "/api/v1/reseller/account", key, nil)
	for n := 1; r.code == 200 && n <= 300; n++ {
		r = s.do("GET", "/api/v1/reseller/account", key, nil)
	}
	s.expect(r, 429, "rate_limited")
	if wait, err := strconv.Atoi(r.header.Get("Retry-After")); err != nil || wait < 1 || wait > 60 {
		t.Fatalf("Retry-After %q", r.header.Get("Retry-After"))
	}
	s.expect(s.do("GET", "/api/v1/reseller/account", seller, nil), 200, "")

	s.expect(s.do("POST", "/api/v1/auth/forgot-password", "", map[string]string{"email": email}), 202, "")
	m := s.sender.waitFor(t, email, "Reset")
	const next = "a completely new passphrase"
	s.expect(s.do("POST", "/api/v1/auth/reset-password", "", map[string]string{"token": tokenOf(t, m), "new_password": next}), 204, "")
	s.expect(s.do("GET", "/api/v1/reseller/account", key, nil), 401, "unauthenticated")
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.keys_revoked' AND metadata->>'count' = '1'`); n != 1 {
		t.Fatalf("%d audit entries", n)
	}

	// The race: re-authenticated, then the session ends before the key is
	// written. LockLiveSession decides under the users row lock.
	deps := s.deps
	ctx := context.Background()
	access, _ := s.passwordSignIn(email, next)
	p, err := deps.Auth.Authenticate(ctx, access)
	if err != nil {
		t.Fatal(err)
	}
	live := func() error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return deps.Passkeys.LockLiveSession(ctx, tx, p) })
	}
	if err := live(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE user_sessions SET revoked_at = now(), revoked_reason = 'logout' WHERE id = $1`, p.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := live(); !errors.Is(err, auth.ErrInvalidAccessToken) {
		t.Fatalf("a session that ended: %v", err)
	}
}
