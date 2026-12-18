//go:build e2e

package e2e

import (
	"testing"
)

// Quick user creation (ADR-0045): administrators and resellers create an
// account with a password, optionally starting it on a plan.
func TestQuickUserCreation(t *testing.T) {
	adminToken, _ := adminSession(t)
	code := "e2e-quick-" + randomSuffix()
	plan := must(t, call(t, "POST", "/api/v1/admin/plans", adminToken, map[string]any{"code": code, "name": "E2E quick", "duration_days": 30,
		"device_limit": 1, "prices": []map[string]any{{"currency": "BDT", "amount_minor": 20000}}}), 201, "").data()
	planID := plan["id"].(string)
	const handedOver = "e2e handed over passphrase"

	signIn := func(email string) string {
		t.Helper()
		login := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": handedOver}), 200, "").data()
		return login["tokens"].(map[string]any)["access_token"].(string)
	}
	active := func(access string) {
		t.Helper()
		if cur := must(t, call(t, "GET", "/api/v1/subscriptions/current", access, nil), 200, "").data(); cur["status"] != "active" ||
			cur["plan"].(map[string]any)["id"] != planID {
			t.Fatalf("subscription: %v", cur)
		}
	}

	// An administrator: paid (a manual payment, idempotent), then free.
	must(t, call(t, "POST", "/api/v1/admin/users", "", map[string]any{"email": uniqueEmail("e2e-anon"), "password": handedOver}), 401, "unauthenticated")
	paidEmail := uniqueEmail("e2e-quick-paid")
	body := map[string]any{"email": paidEmail, "name": "E2E Paid", "password": handedOver,
		"plan": map[string]any{"plan_id": planID, "sale": "paid", "currency": "BDT", "reference": "e2e-" + code}}
	key := map[string]string{"Idempotency-Key": "e2e-quick-" + code}
	created := must(t, callH(t, "POST", "/api/v1/admin/users", adminToken, body, key), 201, "").data()
	if created["status"] != "active" || created["email_verified_at"] == nil || created["has_password"] != true || created["display_name"] != "E2E Paid" {
		t.Fatalf("created: %v", created)
	}
	if r := callH(t, "POST", "/api/v1/admin/users", adminToken, body, key); r.status != 201 || r.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", r.status, r.raw)
	}
	paid := signIn(paidEmail)
	active(paid)
	waitForMail(t, paidEmail, "Your RouteVPN receipt")
	// Without a password a plan is refused, and nothing is created.
	must(t, call(t, "POST", "/api/v1/admin/users", adminToken, map[string]any{"email": uniqueEmail("e2e-quick-noplan"),
		"plan": map[string]any{"plan_id": planID, "sale": "free"}}), 422, "validation_failed")
	freeEmail := uniqueEmail("e2e-quick-free")
	must(t, call(t, "POST", "/api/v1/admin/users", adminToken, map[string]any{"email": freeEmail, "password": handedOver,
		"plan": map[string]any{"plan_id": planID, "sale": "free", "reason": "e2e"}}), 201, "")
	active(signIn(freeEmail))

	// A reseller: the wholesale price comes from the wallet.
	must(t, call(t, "POST", "/api/v1/reseller/customers", "", map[string]any{"email": uniqueEmail("e2e-anon")}), 401, "unauthenticated")
	// The partner's own account is made the same way (not registered: the
	// suite's registrations share one per-IP hourly limit).
	partnerEmail := uniqueEmail("e2e-quick-partner")
	partnerID := must(t, call(t, "POST", "/api/v1/admin/users", adminToken, map[string]any{"email": partnerEmail, "password": e2ePassword}),
		201, "").data()["id"].(string)
	partner := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": partnerEmail, "password": e2ePassword}), 200, "").
		data()["tokens"].(map[string]any)["access_token"].(string)
	withMFA(t, partner)
	must(t, call(t, "POST", "/api/v1/reseller/customers", partner, map[string]any{"email": uniqueEmail("e2e-quick-x"), "password": handedOver}), 403, "forbidden")
	rid := must(t, call(t, "POST", "/api/v1/admin/resellers", adminToken, map[string]string{"user_id": partnerID, "name": "E2E quick partner",
		"currency": "BDT"}), 201, "").data()["id"].(string)
	must(t, call(t, "PUT", "/api/v1/admin/resellers/"+rid+"/plans/"+planID, adminToken, map[string]any{"wholesale_minor": 15000}), 200, "")
	must(t, call(t, "POST", "/api/v1/admin/resellers/"+rid+"/credit", adminToken, map[string]any{"amount_minor": 20000, "reason": "e2e deposit"}), 201, "")
	custEmail := uniqueEmail("e2e-quick-rcust")
	c := must(t, call(t, "POST", "/api/v1/reseller/customers", partner, map[string]any{"email": custEmail, "name": "E2E Customer",
		"password": handedOver, "plan_id": planID}), 201, "").data()
	if c["status"] != "active" {
		t.Fatalf("customer: %v", c)
	}
	if acc := must(t, call(t, "GET", "/api/v1/reseller/account", partner, nil), 200, "").data(); acc["balance_minor"].(float64) != 5000 {
		t.Fatalf("wallet: %v", acc)
	}
	active(signIn(custEmail))
	poor := uniqueEmail("e2e-quick-poor")
	must(t, call(t, "POST", "/api/v1/reseller/customers", partner, map[string]any{"email": poor, "password": handedOver, "plan_id": planID}),
		409, "insufficient_balance")
	must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": poor, "password": handedOver}), 401, "invalid_credentials")
}
