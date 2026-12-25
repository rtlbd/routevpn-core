package api

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
)

// TestVPNOriginHTTP runs ADR-0058 through the real router: where a VPN
// connection comes from is shown to its owner and to staff, by permission,
// on sessions and devices; the session list is filtered by e-mail address;
// resellers never get any of it; and deleting the account erases it.
func TestVPNOriginHTTP(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, bossID := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	peersOnly := s.customRole(boss, "peersonly", "peers:read")
	email, cust, _ := s.signUp("cust")
	custID := s.account(email).ID.String()
	_, other, _ := s.signUp("other")
	node := s.vpnNode("sg-1")
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+node+"/ip-pool", boss, map[string]string{"cidr": "10.50.0.0/24"}), 200, "")
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "vpn", "name": "VPN", "duration_days": 30, "device_limit": 5})
	s.expect(plan, 201, "")
	const ip, firstIP = "203.0.113.24", "198.51.100.77"
	// connected gives the account a device whose tunnel changed networks.
	connected := func(access, id string) string {
		t.Helper()
		s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": id, "plan_id": plan.data()["id"].(string)}), 201, "")
		d := s.do("POST", "/api/v1/devices", access, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
		s.expect(d, 201, "")
		for _, k := range []string{"vpn_ip", "vpn_country", "vpn_seen_at"} {
			if v, ok := d.data()[k]; !ok || v != nil {
				t.Fatalf("a new device's %s: %v (present %t)", k, v, ok)
			}
		}
		dev := d.data()["id"].(string)
		s.expect(s.do("POST", "/api/v1/vpn/connect", access, map[string]string{"device_id": dev}), 201, "")
		if _, err := s.pool.Exec(ctx, `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at,
				first_ip, first_country, last_ip, last_country)
			SELECT id, user_id, device_id, node_id, now(), now(), $2, 'SG', $3, 'BD' FROM vpn_peers WHERE device_id = $1`,
			dev, firstIP, ip); err != nil {
			t.Fatal(err)
		}
		return dev
	}
	dev := connected(cust, custID)
	// Staff cannot manage themselves: the superadmin's session is written
	// directly, with the customer's node and pool.
	var bossDev string
	if err := s.pool.QueryRow(ctx, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'Boss phone', 'ios') RETURNING id`, bossID).Scan(&bossDev); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `
		WITH k AS (INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(repeat('cd', 32), 'hex')) RETURNING id),
		     p AS (INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, activated_at)
		           SELECT $2, $1, k.id, i.node_id, i.id, '10.50.0.200/32', 'active', now() FROM k, ip_pools i WHERE i.node_id = $3 RETURNING id)
		INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, first_ip, last_ip)
		SELECT id, $2, $1, $3, now(), now(), '192.0.2.99', '192.0.2.99' FROM p`, bossDev, bossID, node); err != nil {
		t.Fatal(err)
	}

	rows := func(r response) []map[string]any {
		t.Helper()
		s.expect(r, 200, "")
		var out []map[string]any
		for _, v := range r.body["data"].([]any) {
			out = append(out, v.(map[string]any))
		}
		return out
	}
	has := func(what string, m map[string]any, want map[string]any) {
		t.Helper()
		for k, v := range want {
			if got, ok := m[k]; !ok || got != v {
				t.Errorf("%s: %s = %v (present %t), want %v", what, k, got, ok, v)
			}
		}
	}
	session := map[string]any{"ip": ip, "country": "BD", "first_ip": firstIP, "first_country": "SG"}
	noSession := map[string]any{"ip": nil, "country": nil, "first_ip": nil, "first_country": nil}
	device := map[string]any{"vpn_ip": ip, "vpn_country": "BD"}
	noDevice := map[string]any{"vpn_ip": nil, "vpn_country": nil, "vpn_seen_at": nil}

	// The customer: their own only.
	own := rows(s.do("GET", "/api/v1/vpn/sessions", cust, nil))
	if len(own) != 1 {
		t.Fatalf("own sessions: %v", own)
	}
	has("own session", own[0], session)
	for _, k := range []string{"user_id", "user_email", "node_id", "device_name"} {
		if _, ok := own[0][k]; ok {
			t.Errorf("the customer's session shows %s", k)
		}
	}
	d := s.do("GET", "/api/v1/devices/"+dev, cust, nil)
	has("own device", d.data(), device)
	if d.data()["vpn_seen_at"] == nil {
		t.Error("own device without vpn_seen_at")
	}
	has("own devices", rows(s.do("GET", "/api/v1/devices", cust, nil))[0], device)
	has("renamed", s.do("PATCH", "/api/v1/devices/"+dev, cust, map[string]string{"name": "Tablet"}).data(), device)
	if l := rows(s.do("GET", "/api/v1/vpn/sessions", other, nil)); len(l) != 0 {
		t.Fatalf("another customer's sessions: %v", l)
	}
	s.expect(s.do("GET", "/api/v1/devices/"+dev, other, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/vpn/sessions", "", nil), 401, "unauthenticated")

	// Staff.
	const list = "/api/v1/admin/vpn-sessions"
	bySession := func(access string) map[string]map[string]any {
		t.Helper()
		out := map[string]map[string]any{}
		for _, m := range rows(s.do("GET", list, access, nil)) {
			out[m["user_id"].(string)] = m
		}
		if len(out) != 2 {
			t.Fatalf("%d sessions, want 2", len(out))
		}
		return out
	}
	l := bySession(boss)
	has("superadmin", l[custID], session)
	has("superadmin", l[custID], map[string]any{"user_kind": "email", "user_email": email, "device_name": "Tablet", "node_id": node})
	has("superadmin, own", l[bossID], map[string]any{"ip": "192.0.2.99", "country": nil})
	l = bySession(support)
	has("support", l[custID], session)
	has("support, superadmin's", l[bossID], noSession)
	has("support, superadmin's", l[bossID], map[string]any{"device_name": "Boss phone"})
	l = bySession(peersOnly)
	has("peers:read only", l[custID], noSession)
	has("peers:read only", l[custID], map[string]any{"user_kind": "email", "user_email": nil, "device_name": nil})
	has("admin device", s.do("GET", "/api/v1/admin/devices/"+dev, support, nil).data(), device)
	has("admin device list", rows(s.do("GET", "/api/v1/admin/users/"+custID+"/devices", support, nil))[0], device)
	has("superadmin's device", s.do("GET", "/api/v1/admin/devices/"+bossDev, support, nil).data(), noDevice)

	// The e-mail filter.
	byEmail := func(q string) string { return list + "?email=" + url.QueryEscape(q) }
	if got := rows(s.do("GET", byEmail(strings.ToUpper(email[:8])), support, nil)); len(got) != 1 || got[0]["user_id"] != custID {
		t.Errorf("by e-mail: %v", got)
	}
	for _, q := range []string{"%", "cust_", "nobody@"} {
		if got := rows(s.do("GET", byEmail(q), support, nil)); len(got) != 0 {
			t.Errorf("email=%s: %d sessions", q, len(got))
		}
	}
	s.expect(s.do("GET", byEmail(strings.Repeat("a", 320)), support, nil), 200, "")
	for _, q := range []string{strings.Repeat("a", 321), "", "a\x00b", "a\xffb"} {
		s.expectFields(s.do("GET", byEmail(q), support, nil), "email")
	}
	s.expect(s.do("GET", byEmail("cust"), peersOnly, nil), 403, "forbidden")
	s.expect(s.do("GET", byEmail("cust"), cust, nil), 403, "")
	s.expect(s.do("GET", byEmail("cust"), "", nil), 401, "unauthenticated")

	// A reseller whose customer this is gets nothing of it, in any of its
	// responses, and no session or device view.
	partner, partnerID := s.staffWithMFA("partner", admin.RoleCustomer)
	r := s.do("POST", "/api/v1/admin/resellers", boss, map[string]string{"user_id": partnerID, "name": "Partner", "currency": "BDT"})
	s.expect(r, 201, "")
	if _, err := s.pool.Exec(ctx, `INSERT INTO reseller_customers (user_id, reseller_id) VALUES ($1, $2)`, custID, r.data()["id"]); err != nil {
		t.Fatal(err)
	}
	if got := rows(s.do("GET", "/api/v1/reseller/customers", partner, nil)); len(got) != 1 || got[0]["email"] != email {
		t.Fatalf("the reseller's customers: %v", got)
	}
	reads := 0
	for _, route := range v1.ResellerRoutes() {
		if route.Method != "GET" {
			continue
		}
		path := "/api/v1/reseller" + strings.NewReplacer("{userID}", custID, "{customerID}", custID).Replace(route.Pattern)
		if strings.Contains(path, "{") {
			continue
		}
		reads++
		got := s.do("GET", path, partner, nil)
		for _, secret := range []string{ip, firstIP, `"vpn_ip"`, `"vpn_country"`, `"vpn_seen_at"`, `"first_ip"`, `"first_country"`} {
			if strings.Contains(got.raw, secret) {
				t.Errorf("%s shows %s", path, secret)
			}
		}
	}
	if reads < 5 {
		t.Fatalf("only %d reseller reads checked", reads)
	}
	s.expect(s.do("GET", "/api/v1/devices/"+dev, partner, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/admin/devices/"+dev, partner, nil), 403, "forbidden")
	s.expect(s.do("GET", "/api/v1/admin/users/"+custID+"/devices", partner, nil), 403, "forbidden")
	s.expect(s.do("GET", list+"?user_id="+custID, partner, nil), 403, "forbidden")
	if got := rows(s.do("GET", "/api/v1/vpn/sessions", partner, nil)); len(got) != 0 {
		t.Fatalf("the reseller's own sessions: %v", got)
	}

	// Deletion.
	s.expect(s.do("POST", "/api/v1/profile/delete", cust, map[string]string{"password": pw}), 204, "")
	l = bySession(boss)
	has("deleted account", l[custID], noSession)
	has("deleted account", l[custID], map[string]any{"user_kind": "deleted", "user_email": nil, "device_name": "deleted device"})
	has("deleted account's device", s.do("GET", "/api/v1/admin/devices/"+dev, boss, nil).data(), noDevice)
	if got := rows(s.do("GET", byEmail("deleted-"+uuid.MustParse(custID).String()), boss, nil)); len(got) != 0 {
		t.Errorf("a deleted account's placeholder matches: %v", got)
	}
}
