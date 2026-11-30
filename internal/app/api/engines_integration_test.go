package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/admin"
)

// TestDualStackHTTPFlow covers the Phase 8 admin and client surface: engine
// pools by family, node tiers and engines in the node view, a dual-stack
// connection, and removing an IPv6 pool.
func TestDualStackHTTPFlow(t *testing.T) {
	s := newStack(t)
	s.provisioningWorker()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)
	nodeID := s.vpnNode("sg-ds")
	if _, err := s.pool.Exec(context.Background(), `UPDATE vpn_node_engines SET ipv6_subnet = 'fd50::/120' WHERE node_id = $1`, nodeID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/admin/nodes/" + nodeID + "/engines/default/ip-pools/"

	// Pools by engine and family, with their validation.
	s.expect(s.do("PUT", base+"ipv4", support, map[string]string{"cidr": "10.50.0.0/24"}), 403, "forbidden")
	r := s.do("PUT", base+"ipv4", boss, map[string]string{"cidr": "10.50.0.0/24"})
	if s.expect(r, 200, ""); r.data()["engine_id"] != "default" || r.data()["family"].(float64) != 4 {
		t.Fatalf("v4 pool: %v", r.data())
	}
	for _, bad := range []string{"10.52.0.0/24", "fd50::/56", "2001:db8::/64", "fd50::5/120"} {
		s.expect(s.do("PUT", base+"ipv6", boss, map[string]string{"cidr": bad}), 422, "validation_failed")
	}
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+nodeID+"/engines/default/ip-pools/ipv5", boss, map[string]string{"cidr": "fd50::/120"}), 404, "not_found")
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+nodeID+"/engines/Bad!/ip-pools/ipv6", boss, map[string]string{"cidr": "fd50::/120"}), 404, "not_found")
	r = s.do("PUT", base+"ipv6", boss, map[string]string{"cidr": "fd50::/120"})
	if s.expect(r, 200, ""); r.data()["family"].(float64) != 6 || r.data()["server_address"] != "fd50::1" || r.data()["size"].(float64) != 254 {
		t.Fatalf("v6 pool: %v", r.data())
	}
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+nodeID+"/engines/alt/ip-pools/ipv6", boss, map[string]string{"cidr": "fd50::/120"}), 409, "conflict")
	if l := s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/ip-pools", support, nil); l.code != 200 || len(l.body["data"].([]any)) != 2 {
		t.Fatalf("pools: %s", l.raw)
	}

	// Tiers and engines in the node view.
	n := s.do("GET", "/api/v1/admin/nodes/"+nodeID, support, nil)
	engines, _ := n.data()["engines"].([]any)
	if n.code != 200 || len(engines) != 1 || engines[0].(map[string]any)["ipv6_subnet"] != "fd50::/120" ||
		engines[0].(map[string]any)["engine_id"] != "default" || n.data()["engine"] == nil {
		t.Fatalf("node view: %s", n.raw)
	}
	if tiers := n.data()["tiers"].([]any); len(tiers) != 1 || tiers[0] != "standard" {
		t.Fatalf("tiers: %v", tiers)
	}
	s.expect(s.do("PATCH", "/api/v1/admin/nodes/"+nodeID, boss, map[string]any{"tiers": []string{}}), 422, "validation_failed")
	n = s.do("PATCH", "/api/v1/admin/nodes/"+nodeID, boss, map[string]any{"tiers": []string{"Premium", "standard"}})
	if tiers := n.data()["tiers"].([]any); n.code != 200 || len(tiers) != 2 || tiers[0] != "premium" {
		t.Fatalf("patched tiers: %s", n.raw)
	}

	// A dual-stack connection.
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "ds", "name": "Dual", "duration_days": 30, "device_limit": 3})
	s.expect(plan, 201, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": custID, "plan_id": plan.data()["id"].(string)}), 201, "")
	dev := s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
	s.expect(dev, 201, "")
	devID := dev.data()["id"].(string)
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID})
	s.expect(r, 201, "")
	connID := r.data()["id"].(string)
	deadline := time.Now().Add(10 * time.Second)
	for {
		r = s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil)
		if r.data()["status"] == "active" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not active: %s", r.raw)
		}
		time.Sleep(50 * time.Millisecond)
	}
	cfg := r.data()["config"].(map[string]any)
	if r.data()["address"] != "10.50.0.2/32" || r.data()["address_v6"] != "fd50::2/128" ||
		cfg["address"] != "10.50.0.2/32, fd50::2/128" || !strings.Contains(cfg["text"].(string), "Address = 10.50.0.2/32, fd50::2/128") {
		t.Fatalf("dual-stack connection: %s", r.raw)
	}
	if p := s.do("GET", "/api/v1/admin/peers/"+connID, support, nil); p.code != 200 ||
		p.data()["engine_id"] != "default" || p.data()["address_v6"] != "fd50::2/128" {
		t.Fatalf("admin peer: %s", p.raw)
	}

	// The IPv6 pool cannot be removed while a connection uses it; once the
	// connection is revoked it can, and new connections are IPv4 only.
	s.expect(s.do("DELETE", base+"ipv6", boss, nil), 409, "conflict")
	if p := s.do("POST", "/api/v1/admin/peers/"+connID+"/revoke", boss, nil); p.code != 200 {
		t.Fatalf("admin revoke: %s", p.raw)
	}
	deadline = time.Now().Add(10 * time.Second)
	for s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil).data()["status"] != "revoked" {
		if time.Now().After(deadline) {
			t.Fatal("revocation not applied")
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.expect(s.do("DELETE", base+"ipv6", support, nil), 403, "forbidden")
	s.expect(s.do("DELETE", base+"ipv6", boss, nil), 204, "")
	s.expect(s.do("DELETE", base+"ipv6", boss, nil), 404, "not_found")
	s.expect(s.do("DELETE", base+"ipv4", boss, nil), 409, "conflict") // earlier connections used it
	// The engine still reports IPv6 but has no IPv6 pool: IPv4 only.
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID})
	if s.expect(r, 201, ""); r.data()["address_v6"] != nil {
		t.Fatalf("IPv6 without a pool: %s", r.raw)
	}
}
