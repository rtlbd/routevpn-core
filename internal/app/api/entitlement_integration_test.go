package api

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// TestIdempotentRoutesExist keeps the Idempotency-Key route list in sync
// with the router.
func TestIdempotentRoutesExist(t *testing.T) {
	h, _ := newTestRouter(t, nil)
	routes := map[string]bool{}
	_ = chi.Walk(h.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes[method+" "+route] = true
		return nil
	})
	for r := range v1.IdempotentRoutes() {
		if !routes[r] {
			t.Errorf("idempotent route %q is not mounted", r)
		}
		if !strings.HasPrefix(r, "POST ") {
			t.Errorf("%q: only POST routes take Idempotency-Key", r)
		}
	}
}

func wgKey(t *testing.T) string {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}

// staffWithMFA signs up an account, grants role and enrols 2FA; it returns
// the access token and user ID.
func (s *stack) staffWithMFA(name, role string) (string, string) {
	s.t.Helper()
	email, access, _ := s.signUp(name)
	ctx := context.Background()
	u, err := users.GetByEmail(ctx, s.pool, email)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, u.ID, role, nil); err != nil {
		s.t.Fatal(err)
	}
	r := s.do("POST", "/api/v1/profile/2fa/setup", access, nil)
	s.expect(r, 200, "")
	s.expect(s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": pw, "code": totpNow(s.t, r.data()["secret"].(string), time.Now())}), 200, "")
	return access, u.ID.String()
}

func TestEntitlementHTTPFlow(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)

	// Plans: create with an Idempotency-Key, replay, catalogue.
	planBody := map[string]any{"code": "duo", "name": "Duo", "duration_days": 30, "device_limit": 2,
		"bandwidth_limit_bytes": 107374182400, "allowed_regions": []string{"sg"},
		"prices": []map[string]any{{"currency": "usd", "amount_minor": 499}}}
	idem := map[string]string{"Idempotency-Key": "plan-" + uuid.NewString()}
	r := s.doH("POST", "/api/v1/admin/plans", boss, planBody, idem)
	s.expect(r, 201, "")
	planID := r.data()["id"].(string)
	if r.data()["prices"].([]any)[0].(map[string]any)["currency"] != "USD" || r.header.Get("Location") == "" {
		t.Fatalf("plan: %v", r.data())
	}
	replay := s.doH("POST", "/api/v1/admin/plans", boss, planBody, idem)
	if replay.code != 201 || replay.header.Get("Idempotent-Replayed") != "true" || replay.data()["id"] != planID {
		t.Fatalf("replay: %d %v", replay.code, replay.header)
	}
	planBody["name"] = "Different"
	s.expect(s.doH("POST", "/api/v1/admin/plans", boss, planBody, idem), 409, "conflict")
	s.expect(s.doH("POST", "/api/v1/admin/plans", boss, planBody, map[string]string{"Idempotency-Key": "short"}), 400, "invalid_request")
	s.expect(s.do("POST", "/api/v1/admin/plans", support, planBody), 403, "forbidden")
	r = s.do("GET", "/api/v1/plans", "", nil)
	s.expect(r, 200, "")
	if cat := r.body["data"].([]any); len(cat) != 1 || cat[0].(map[string]any)["code"] != "duo" || cat[0].(map[string]any)["status"] != nil {
		t.Fatalf("catalogue: %v", cat)
	}
	s.expect(s.do("PATCH", "/api/v1/admin/plans/"+planID, boss, map[string]any{"bandwidth_limit_bytes": nil, "sort_order": 5}), 200, "")
	if r := s.do("GET", "/api/v1/admin/plans/"+planID, support, nil); r.code != 200 || r.data()["bandwidth_limit_bytes"] != nil {
		t.Fatalf("plan after patch: %v", r.raw)
	}
	s.expect(s.do("PATCH", "/api/v1/admin/plans/"+planID, boss, map[string]any{}), 400, "invalid_request")

	// No subscription yet: no current subscription, no devices.
	if r := s.do("GET", "/api/v1/subscriptions/current", cust, nil); r.code != 200 || r.body["data"] != nil {
		t.Fatalf("current without subscription: %v", r.raw)
	}
	s.expect(s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)}), 403, "subscription_required")

	// Grant (idempotent).
	grant := map[string]string{"user_id": custID, "plan_id": planID, "reason": "promo"}
	gk := map[string]string{"Idempotency-Key": "grant-" + uuid.NewString()}
	r = s.doH("POST", "/api/v1/admin/subscriptions", boss, grant, gk)
	s.expect(r, 201, "")
	subID := r.data()["id"].(string)
	if r.data()["device_limit"].(float64) != 2 || r.data()["user_id"] != custID || r.data()["granted_by"] == nil {
		t.Fatalf("grant: %v", r.data())
	}
	if again := s.doH("POST", "/api/v1/admin/subscriptions", boss, grant, gk); again.code != 201 || again.data()["id"] != subID {
		t.Fatalf("grant replay: %d", again.code)
	}
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, grant), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", support, grant), 403, "forbidden")
	r = s.do("GET", "/api/v1/subscriptions/current", cust, nil)
	if r.code != 200 || r.data()["status"] != "active" || r.data()["devices_used"].(float64) != 0 || r.data()["granted_by"] != nil || r.data()["suspend_reason"] != nil {
		t.Fatalf("current: %v", r.raw)
	}
	if _, leaked := r.data()["granted_by"]; leaked {
		t.Fatal("owner view must not expose granted_by")
	}

	// Devices.
	key1 := wgKey(t)
	dk := map[string]string{"Idempotency-Key": "dev-" + uuid.NewString()}
	r = s.doH("POST", "/api/v1/devices", cust, map[string]string{"name": "Pixel", "platform": "android", "app_version": "1.0.0", "public_key": key1}, dk)
	s.expect(r, 201, "")
	devID := r.data()["id"].(string)
	if r.data()["public_key"] != key1 || r.header.Get("Location") != "/api/v1/devices/"+devID {
		t.Fatalf("device: %v %v", r.data(), r.header)
	}
	if again := s.doH("POST", "/api/v1/devices", cust, map[string]string{"name": "Pixel", "platform": "android", "app_version": "1.0.0", "public_key": key1}, dk); again.code != 201 || again.data()["id"] != devID {
		t.Fatalf("device replay must not register twice: %d %s", again.code, again.raw)
	}
	// A private key is never accepted, not even as an extra field.
	s.expect(s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "x", "platform": "ios", "public_key": wgKey(t), "private_key": wgKey(t)}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "x", "platform": "ios", "public_key": base64.StdEncoding.EncodeToString(make([]byte, 32))}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "x", "platform": "ios", "public_key": key1}), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Laptop", "platform": "linux", "public_key": wgKey(t)}), 201, "")
	s.expect(s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Third", "platform": "ios", "public_key": wgKey(t)}), 409, "device_limit_reached")
	if r := s.do("GET", "/api/v1/subscriptions/current", cust, nil); r.data()["devices_used"].(float64) != 2 {
		t.Fatalf("devices_used: %v", r.raw)
	}
	if list := s.do("GET", "/api/v1/devices", cust, nil).body["data"].([]any); len(list) != 2 {
		t.Fatalf("devices: %v", list)
	}
	s.expect(s.do("PATCH", "/api/v1/devices/"+devID, cust, map[string]any{"name": "Pixel 9", "app_version": nil}), 200, "")
	key2 := wgKey(t)
	r = s.doH("POST", "/api/v1/devices/"+devID+"/keys", cust, map[string]string{"public_key": key2}, map[string]string{"Idempotency-Key": "rot-" + uuid.NewString()})
	if s.expect(r, 200, ""); r.data()["public_key"] != key2 || r.data()["name"] != "Pixel 9" || r.data()["app_version"] != nil {
		t.Fatalf("rotated: %v", r.data())
	}
	// Strangers cannot see or touch the device.
	_, stranger, _ := s.signUp("stranger")
	s.expect(s.do("GET", "/api/v1/devices/"+devID, stranger, nil), 404, "not_found")
	s.expect(s.do("DELETE", "/api/v1/devices/"+devID, stranger, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/devices/not-a-uuid", cust, nil), 400, "invalid_request")

	// Administration of the subscription.
	r = s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/extend", boss, map[string]any{"days": 7})
	s.expect(r, 200, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/extend", boss, map[string]any{}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/suspend", boss, map[string]any{}), 422, "validation_failed")
	r = s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/suspend", boss, map[string]any{"reason": "chargeback"})
	if s.expect(r, 200, ""); r.data()["status"] != "suspended" || r.data()["suspend_reason"] != "chargeback" {
		t.Fatalf("suspend: %v", r.data())
	}
	// The owner sees the suspension but not the internal reason.
	r = s.do("GET", "/api/v1/subscriptions/current", cust, nil)
	if r.data()["status"] != "suspended" || strings.Contains(r.raw, "chargeback") {
		t.Fatalf("owner view of suspension: %s", r.raw)
	}
	s.expect(s.do("DELETE", "/api/v1/devices/"+devID, cust, nil), 204, "")
	s.expect(s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "New", "platform": "ios", "public_key": wgKey(t)}), 403, "subscription_required")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/reactivate", boss, nil), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/cancel", boss, map[string]any{}), 422, "validation_failed")
	r = s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/cancel", boss, map[string]any{"at_period_end": true})
	if s.expect(r, 200, ""); r.data()["cancel_at_period_end"] != true {
		t.Fatalf("cancel at period end: %v", r.data())
	}
	s.expect(s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/withdraw-cancellation", boss, nil), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/withdraw-cancellation", boss, nil), 409, "conflict")

	r = s.do("GET", "/api/v1/admin/subscriptions/"+subID+"/history", support, nil)
	s.expect(r, 200, "")
	var events []string
	for _, e := range r.body["data"].([]any) {
		events = append(events, e.(map[string]any)["event"].(string))
	}
	if strings.Join(events, ",") != "activated,extended,suspended,reactivated,cancellation_scheduled,cancellation_withdrawn" {
		t.Fatalf("history: %v", events)
	}
	r = s.do("GET", "/api/v1/admin/subscriptions?user_id="+custID, support, nil)
	if s.expect(r, 200, ""); len(r.body["data"].([]any)) != 1 {
		t.Fatalf("admin list: %v", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/subscriptions?status=bogus", support, nil), 422, "validation_failed")

	// Admin device views and revocation.
	r = s.do("GET", "/api/v1/admin/users/"+custID+"/devices", support, nil)
	if s.expect(r, 200, ""); len(r.body["data"].([]any)) != 2 {
		t.Fatalf("admin devices: %v", r.raw)
	}
	other := s.do("GET", "/api/v1/devices", cust, nil).body["data"].([]any)[0].(map[string]any)["id"].(string)
	r = s.do("POST", "/api/v1/admin/devices/"+other+"/revoke", support, nil)
	if s.expect(r, 200, ""); r.data()["status"] != "revoked" || r.data()["revoked_reason"] != "admin" {
		t.Fatalf("admin revoke: %v", r.data())
	}
	s.expect(s.do("GET", "/api/v1/admin/devices/"+other, support, nil), 200, "")

	// Cancel now; the owner's history lists it.
	s.expect(s.do("POST", "/api/v1/admin/subscriptions/"+subID+"/cancel", boss, map[string]any{"at_period_end": false, "reason": "refund"}), 200, "")
	if r := s.do("GET", "/api/v1/subscriptions/current", cust, nil); r.body["data"] != nil {
		t.Fatalf("current after cancel: %v", r.raw)
	}
	r = s.do("GET", "/api/v1/subscriptions", cust, nil)
	if list := r.body["data"].([]any); len(list) != 1 || list[0].(map[string]any)["status"] != "cancelled" {
		t.Fatalf("own subscriptions: %v", r.raw)
	}

	// Revocation work is queued for the provisioning subsystem.
	var jobs int
	_ = s.pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = 'vpn.revoke_peers' AND queue = 'provisioning'`).Scan(&jobs)
	if jobs != 5 { // suspend, user revoke, admin revoke, key rotation, cancel
		t.Fatalf("revocation jobs: %d", jobs)
	}
}
