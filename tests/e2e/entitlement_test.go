//go:build e2e

package e2e

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func publicKey(t *testing.T) string {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}

func randomSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// verifiedCustomer registers through the API, confirms the e-mail via
// Mailpit and signs in. It returns the access token and user ID.
func verifiedCustomer(t *testing.T, name string) (string, string) {
	t.Helper()
	email := uniqueEmail(name)
	must(t, call(t, "POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": e2ePassword}), 202, "")
	must(t, call(t, "POST", "/api/v1/auth/verify-email", "", map[string]string{"token": waitForMail(t, email, "Confirm")}), 204, "")
	login := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": e2ePassword}), 200, "")
	access := login.data()["tokens"].(map[string]any)["access_token"].(string)
	id := must(t, call(t, "GET", "/api/v1/profile", access, nil), 200, "").data()["id"].(string)
	return access, id
}

func TestSubscriptionAndDeviceLifecycle(t *testing.T) {
	adminToken, _ := adminSession(t)
	code := "e2e-" + randomSuffix()

	// Plan (idempotent create) and public catalogue.
	body := map[string]any{"code": code, "name": "E2E single", "duration_days": 30, "device_limit": 1,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}}
	key := map[string]string{"Idempotency-Key": "e2e-plan-" + code}
	plan := must(t, callH(t, "POST", "/api/v1/admin/plans", adminToken, body, key), 201, "").data()
	if r := callH(t, "POST", "/api/v1/admin/plans", adminToken, body, key); r.status != 201 || r.header.Get("Idempotent-Replayed") != "true" || r.data()["id"] != plan["id"] {
		t.Fatalf("plan replay: %d %v", r.status, r.header)
	}
	found := false
	for _, p := range must(t, call(t, "GET", "/api/v1/plans", "", nil), 200, "").body["data"].([]any) {
		found = found || p.(map[string]any)["code"] == code
	}
	if !found {
		t.Fatal("new plan missing from the public catalogue")
	}

	cust, custID := verifiedCustomer(t, "e2e-dev")
	must(t, call(t, "POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": publicKey(t)}), 403, "subscription_required")

	sub := must(t, call(t, "POST", "/api/v1/admin/subscriptions", adminToken, map[string]string{"user_id": custID, "plan_id": plan["id"].(string)}), 201, "").data()
	subID := sub["id"].(string)
	cur := must(t, call(t, "GET", "/api/v1/subscriptions/current", cust, nil), 200, "").data()
	if cur["status"] != "active" || cur["device_limit"].(float64) != 1 || cur["devices_used"].(float64) != 0 {
		t.Fatalf("current: %v", cur)
	}

	// Device registration within the limit, key rotation, revocation.
	k1 := publicKey(t)
	dev := must(t, call(t, "POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": k1}), 201, "").data()
	if dev["public_key"] != k1 {
		t.Fatalf("device: %v", dev)
	}
	must(t, call(t, "POST", "/api/v1/devices", cust, map[string]string{"name": "Tablet", "platform": "android", "public_key": publicKey(t)}), 409, "device_limit_reached")
	must(t, call(t, "POST", "/api/v1/devices", cust, map[string]any{"name": "x", "platform": "ios", "public_key": publicKey(t), "private_key": publicKey(t)}), 422, "validation_failed")
	k2 := publicKey(t)
	rot := must(t, call(t, "POST", "/api/v1/devices/"+dev["id"].(string)+"/keys", cust, map[string]string{"public_key": k2}), 200, "").data()
	if rot["public_key"] != k2 {
		t.Fatalf("rotation: %v", rot)
	}
	must(t, call(t, "POST", "/api/v1/devices/"+dev["id"].(string)+"/keys", cust, map[string]string{"public_key": k1}), 409, "conflict")

	// Suspension blocks new devices; the owner never sees the internal reason.
	must(t, call(t, "POST", "/api/v1/admin/subscriptions/"+subID+"/suspend", adminToken, map[string]string{"reason": "e2e internal reason"}), 200, "")
	if r := call(t, "GET", "/api/v1/subscriptions/current", cust, nil); r.data()["status"] != "suspended" || strings.Contains(r.raw, "e2e internal reason") {
		t.Fatalf("owner view: %s", r.raw)
	}
	must(t, call(t, "DELETE", "/api/v1/devices/"+dev["id"].(string), cust, nil), 204, "")
	must(t, call(t, "POST", "/api/v1/devices", cust, map[string]string{"name": "New", "platform": "ios", "public_key": publicKey(t)}), 403, "subscription_required")
	must(t, call(t, "POST", "/api/v1/admin/subscriptions/"+subID+"/reactivate", adminToken, nil), 200, "")
	must(t, call(t, "POST", "/api/v1/devices", cust, map[string]string{"name": "New", "platform": "ios", "public_key": publicKey(t)}), 201, "")
	must(t, call(t, "POST", "/api/v1/admin/subscriptions/"+subID+"/extend", adminToken, map[string]any{"days": 30}), 200, "")

	hist := must(t, call(t, "GET", "/api/v1/admin/subscriptions/"+subID+"/history", adminToken, nil), 200, "").body["data"].([]any)
	if len(hist) != 4 {
		t.Fatalf("history: %v", hist)
	}
	devs := must(t, call(t, "GET", "/api/v1/admin/users/"+custID+"/devices", adminToken, nil), 200, "").body["data"].([]any)
	if len(devs) != 2 {
		t.Fatalf("admin devices: %v", devs)
	}

	must(t, call(t, "POST", "/api/v1/admin/subscriptions/"+subID+"/cancel", adminToken, map[string]any{"at_period_end": false}), 200, "")
	if r := call(t, "GET", "/api/v1/subscriptions/current", cust, nil); r.body["data"] != nil {
		t.Fatalf("current after cancel: %s", r.raw)
	}
	audit := must(t, call(t, "GET", "/api/v1/admin/audit-logs?target_type=subscription&target_id="+subID, adminToken, nil), 200, "").body["data"].([]any)
	if len(audit) != 5 { // granted, suspended, reactivated, extended, cancelled
		t.Fatalf("subscription audit entries: %d", len(audit))
	}
}
