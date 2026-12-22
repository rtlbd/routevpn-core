package api

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
)

// TestClientLocationHTTP runs ADR-0049 through the real router: the origin
// middleware records the address and Cloudflare's location on sessions,
// audit entries (AUDIT_RECORD_LOCATION on) and devices, drops the location through a node, the
// connect history is listed to its owner and to staff with devices:read
// only, and deleting the account erases it.
func TestClientLocationHTTP(t *testing.T) {
	s := newStack(t, map[string]string{"SCHEDULER_AUTO_MODE": "geo", "AUDIT_RECORD_LOCATION": "true"})
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	auditor := s.customRole(boss, "auditor", "audit:read", "users:read")
	dhaka := map[string]string{"CF-IPCountry": "BD", "cf-ipcity": "Dhaka", "cf-iplatitude": "23.8103", "cf-iplongitude": "90.4125"}

	// Sign-in from Dhaka.
	email, _, _ := s.signUp("cust")
	login := s.doH("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}, dhaka)
	s.expect(login, 200, "")
	cust := login.data()["tokens"].(map[string]any)["access_token"].(string)
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)
	sessions := s.do("GET", "/api/v1/profile/sessions", cust, nil)
	s.expect(sessions, 200, "")
	var current map[string]any
	for _, v := range sessions.body["data"].([]any) {
		sess := v.(map[string]any)
		for _, k := range []string{"country", "city", "last_ip", "last_country", "last_city", "last_location_at"} {
			if _, ok := sess[k]; !ok {
				t.Fatalf("session without %s: %v", k, sess)
			}
		}
		if sess["current"] == true {
			current = sess
		}
	}
	if current == nil || current["country"] != "BD" || current["city"] != "Dhaka" || current["ip"] != s.ip ||
		current["last_ip"] != s.ip || current["last_country"] != "BD" || current["last_location_at"] == nil {
		t.Fatalf("current session: %v", current)
	}
	// Staff see the same in the user's sessions and in the audit log.
	if l := s.do("GET", "/api/v1/admin/users/"+custID+"/sessions", boss, nil); l.code != 200 ||
		!hasSession(l.body["data"].([]any), "BD", "Dhaka") {
		t.Fatalf("admin sessions: %s", l.raw)
	}
	a := s.do("GET", "/api/v1/admin/audit-logs?action=auth.login_succeeded&actor_id="+custID, auditor, nil)
	s.expect(a, 200, "")
	entries := a.body["data"].([]any)
	if len(entries) != 2 {
		t.Fatalf("audit entries: %s", a.raw)
	}
	// Newest first: the Dhaka sign-in, then the sign-up's (no headers).
	if e := entries[0].(map[string]any); e["client_country"] != "BD" || e["client_city"] != "Dhaka" || e["client_ip"] != s.ip {
		t.Fatalf("located audit entry: %v", e)
	}
	if e := entries[1].(map[string]any); e["client_country"] != nil || e["client_city"] != nil {
		t.Fatalf("audit entry without headers: %v", e)
	} else if _, ok := e["client_country"]; !ok {
		t.Fatalf("audit entry without client_country: %v", e)
	}

	// A node with an IP literal as its public host, loaded by the origin
	// middleware's address set.
	node := s.vpnNode("sg-1")
	if _, err := s.pool.Exec(ctx, `UPDATE vpn_nodes SET public_host = '198.51.100.10', latitude = 1.35, longitude = 103.82 WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if err := s.nodes.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+node+"/ip-pool", boss, map[string]string{"cidr": "10.50.0.0/24"}), 200, "")
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "vpn", "name": "VPN", "duration_days": 30, "device_limit": 10})
	s.expect(plan, 201, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": custID, "plan_id": plan.data()["id"].(string)}), 201, "")
	d := s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
	s.expect(d, 201, "")
	dev := d.data()["id"].(string)
	if d.data()["last_ip"] != nil || d.data()["last_via_node"] != nil || d.data()["last_location_at"] != nil {
		t.Fatalf("a new device has a last connect: %s", d.raw)
	}

	// Connect from Dhaka, then through the node (tunnel up): Cloudflare
	// reports the node's location, which is dropped.
	s.expect(s.doH("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": dev, "region_code": "sg"}, dhaka), 201, "")
	home := s.ip
	s.ip = "198.51.100.10"
	s.expect(s.doH("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": dev},
		map[string]string{"CF-IPCountry": "SG", "cf-ipcity": "Singapore"}), 200, "")
	s.ip = home
	// A failed connect is not recorded.
	s.expect(s.doH("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": dev, "region_code": "de"}, dhaka), 503, "")

	got := s.do("GET", "/api/v1/devices/"+dev, cust, nil)
	s.expect(got, 200, "")
	g := got.data()
	if g["last_ip"] != "198.51.100.10" || g["last_via_node"] != true || g["last_country"] != "BD" || g["last_city"] != "Dhaka" ||
		g["last_location_at"] == nil {
		t.Fatalf("device after connects: %s", got.raw)
	}
	for _, k := range []string{"last_lat", "last_lon"} {
		if _, ok := g[k]; ok {
			t.Fatalf("the device view shows %s", k)
		}
	}
	if l := s.do("GET", "/api/v1/devices", cust, nil); l.code != 200 || l.body["data"].([]any)[0].(map[string]any)["last_country"] != "BD" {
		t.Fatalf("device list: %s", l.raw)
	}
	if a := s.do("GET", "/api/v1/admin/devices/"+dev, boss, nil); a.code != 200 || a.data()["last_ip"] != "198.51.100.10" {
		t.Fatalf("admin device: %s", a.raw)
	}

	// The owner's connect history, newest first, one per page.
	page := s.do("GET", "/api/v1/devices/"+dev+"/connections?limit=1", cust, nil)
	s.expect(page, 200, "")
	rows := page.body["data"].([]any)
	first := rows[0].(map[string]any)
	if len(rows) != 1 || first["via_node"] != true || first["client_ip"] != "198.51.100.10" || first["country"] != nil ||
		first["city"] != nil || first["requested_region"] != nil || first["region_code"] != "sg" || first["scope"] != "session" {
		t.Fatalf("first page: %s", page.raw)
	}
	if len(first) != 9 {
		t.Fatalf("customer view has %d fields: %v", len(first), first)
	}
	next := page.body["meta"].(map[string]any)["pagination"].(map[string]any)["next_cursor"].(string)
	page2 := s.do("GET", "/api/v1/devices/"+dev+"/connections?limit=1&cursor="+next, cust, nil)
	s.expect(page2, 200, "")
	second := page2.body["data"].([]any)[0].(map[string]any)
	if second["via_node"] != false || second["country"] != "BD" || second["city"] != "Dhaka" || second["client_ip"] != s.ip ||
		second["requested_region"] != "sg" {
		t.Fatalf("second page: %s", page2.raw)
	}
	if p := page2.body["meta"].(map[string]any)["pagination"].(map[string]any); p["next_cursor"] != nil {
		t.Fatalf("a third page: %v", p)
	}
	all := s.do("GET", "/api/v1/devices/"+dev+"/connections", cust, nil)
	if all.code != 200 || len(all.body["data"].([]any)) != 2 {
		t.Fatalf("all connects (a failed connect recorded?): %s", all.raw)
	}
	s.expect(s.do("GET", "/api/v1/devices/"+dev+"/connections?cursor=bm9wZQ", cust, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/devices/"+dev+"/connections?limit=101", cust, nil), 422, "validation_failed")

	// Staff with devices:read see the node too.
	adm := s.do("GET", "/api/v1/admin/devices/"+dev+"/connections", boss, nil)
	s.expect(adm, 200, "")
	if r := adm.body["data"].([]any)[0].(map[string]any); r["node_id"] != node || r["node_name"] != "sg-1" || len(r) != 11 {
		t.Fatalf("admin view: %v", r)
	}
	s.expect(s.do("GET", "/api/v1/admin/devices/"+uuid.NewString()+"/connections", boss, nil), 404, "not_found")

	// Negative: unauthenticated, another account, staff without
	// devices:read, a reseller.
	s.expect(s.do("GET", "/api/v1/devices/"+dev+"/connections", "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", "/api/v1/admin/devices/"+dev+"/connections", "", nil), 401, "unauthenticated")
	_, other, _ := s.signUp("other")
	s.expect(s.do("GET", "/api/v1/devices/"+dev+"/connections", other, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/devices/"+uuid.NewString()+"/connections", other, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/admin/devices/"+dev+"/connections", other, nil), 403, "")
	s.expect(s.do("GET", "/api/v1/admin/devices/"+dev+"/connections", auditor, nil), 403, "forbidden")
	resellerAccess, resellerID := s.staffWithMFA("partner", admin.RoleCustomer)
	r := s.doH("POST", "/api/v1/admin/resellers", boss, map[string]string{"user_id": resellerID, "name": "Partner", "currency": "BDT"},
		map[string]string{"Idempotency-Key": "rs-" + uuid.NewString()})
	s.expect(r, 201, "")
	s.expect(s.do("GET", "/api/v1/reseller/account", resellerAccess, nil), 200, "")
	s.expect(s.do("GET", "/api/v1/devices/"+dev+"/connections", resellerAccess, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/admin/devices/"+dev+"/connections", resellerAccess, nil), 403, "forbidden")

	// Deleting the account erases the connect history, the device's last
	// address and location and the sessions' locations; its audit entries
	// stay.
	s.expect(s.do("POST", "/api/v1/profile/delete", cust, map[string]string{"password": pw}), 204, "")
	if n := s.count(`SELECT count(*) FROM device_connections WHERE user_id = $1`, custID); n != 0 {
		t.Fatalf("%d connect rows after deletion", n)
	}
	if n := s.count(`SELECT count(*) FROM devices WHERE user_id = $1 AND (last_ip IS NOT NULL OR last_via_node IS NOT NULL
		OR last_country IS NOT NULL OR last_city IS NOT NULL OR last_lat IS NOT NULL OR last_lon IS NOT NULL OR last_location_at IS NOT NULL)`, custID); n != 0 {
		t.Fatalf("%d devices kept their location after deletion", n)
	}
	if n := s.count(`SELECT count(*) FROM user_sessions WHERE user_id = $1 AND (country IS NOT NULL OR city IS NOT NULL
		OR last_ip IS NOT NULL OR last_country IS NOT NULL OR last_city IS NOT NULL OR last_location_at IS NOT NULL)`, custID); n != 0 {
		t.Fatalf("%d sessions kept their location after deletion", n)
	}
	if n := s.count(`SELECT count(*) FROM user_sessions WHERE user_id = $1 AND ip IS NOT NULL`, custID); n == 0 {
		t.Fatal("deletion erased the sessions' sign-in address")
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE actor_id = $1 AND client_country = 'BD'`, custID); n == 0 {
		t.Fatal("deletion removed audit entries")
	}
}

func hasSession(list []any, country, city string) bool {
	for _, v := range list {
		if s := v.(map[string]any); s["country"] == country && s["city"] == city && s["current"] == false {
			return true
		}
	}
	return false
}

// TestAuditLocationOffHTTP: with AUDIT_RECORD_LOCATION at its default
// (off) the audit log keeps the previous release's form, version 1 with no
// country or city, while the session still records the sign-in location.
func TestAuditLocationOffHTTP(t *testing.T) {
	s := newStack(t)
	dhaka := map[string]string{"CF-IPCountry": "BD", "cf-ipcity": "Dhaka"}
	email, _, _ := s.signUp("cust")
	login := s.doH("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}, dhaka)
	s.expect(login, 200, "")
	cust := login.data()["tokens"].(map[string]any)["access_token"].(string)
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)

	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.login_succeeded' AND actor_id = $1
		AND hash_version = 1 AND client_country IS NULL AND client_city IS NULL`, custID); n != 2 {
		// The sign-up's sign-in and the one from Dhaka.
		t.Fatalf("%d version-1 sign-in records without a location, want 2", n)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE hash_version <> 1 OR client_country IS NOT NULL OR client_city IS NOT NULL`); n != 0 {
		t.Fatalf("%d audit records in the new form with the setting off", n)
	}
	if n := s.count(`SELECT count(*) FROM user_sessions WHERE user_id = $1 AND country = 'BD' AND city = 'Dhaka'`, custID); n != 1 {
		t.Fatalf("session location not recorded with the audit setting off: %d", n)
	}
}
