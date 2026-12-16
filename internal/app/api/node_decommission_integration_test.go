package api

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
)

// TestNodeDecommissionHTTPFlow decommissions a node with a customer's live
// connection over the admin API: the permission and state rules, the
// connection revoked by the Core, the node out of the default list, and the
// device placed on another node on its next connect.
func TestNodeDecommissionHTTPFlow(t *testing.T) {
	s := newStack(t)
	s.provisioningWorker()
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)
	oldNode, newNode := s.vpnNode("sg-1"), s.vpnNode("sg-2")
	for _, id := range []string{oldNode, newNode} {
		s.expect(s.do("PUT", "/api/v1/admin/nodes/"+id+"/ip-pool", boss, map[string]string{"cidr": "10.50.0.0/24"}), 200, "")
	}
	// Only the old node takes connections at first.
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+newNode+"/maintenance", boss, nil), 200, "")

	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "vpn", "name": "VPN", "duration_days": 30, "device_limit": 3})
	s.expect(plan, 201, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": custID, "plan_id": plan.data()["id"].(string)}), 201, "")
	dev := s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
	s.expect(dev, 201, "")
	devID := dev.data()["id"].(string)
	r := s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID})
	s.expect(r, 201, "")
	connID := r.data()["id"].(string)
	waitStatus := func(id, want string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for s.do("GET", "/api/v1/vpn/connections/"+id, cust, nil).data()["status"] != want {
			if time.Now().After(deadline) {
				t.Fatalf("connection %s never became %s", id, want)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	waitStatus(connID, "active")

	path := "/api/v1/admin/nodes/" + oldNode + "/decommission"
	why := map[string]string{"reason": "datacentre closed"}
	// Unauthenticated, customer, support (nodes:read only): refused.
	s.expect(s.do("POST", path, "", why), 401, "unauthenticated")
	s.expect(s.do("POST", path, cust, why), 403, "")
	s.expect(s.do("POST", path, support, why), 403, "forbidden")
	// Validation, unknown nodes and an enabled node.
	s.expect(s.do("POST", path, boss, map[string]string{}), 422, "validation_failed")
	s.expect(s.do("POST", path, boss, map[string]string{"reason": "  "}), 422, "validation_failed")
	s.expect(s.do("POST", path, boss, map[string]string{"reason": "x", "force": "yes"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+uuid.NewString()+"/decommission", boss, why), 404, "not_found")
	s.expect(s.do("POST", "/api/v1/admin/nodes/not-a-uuid/decommission", boss, why), 400, "invalid_request")
	s.expect(s.do("POST", path, boss, why), 409, "conflict")
	if c := s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil); c.data()["status"] != "active" {
		t.Fatalf("a refused decommission changed the connection: %s", c.raw)
	}

	// Take it out of service, open the other node, decommission.
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+oldNode+"/drain", boss, nil), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+newNode+"/enable", boss, nil), 200, "")
	r = s.do("POST", path, boss, why)
	s.expect(r, 200, "")
	at, _ := r.data()["decommissioned_at"].(string)
	if at == "" || r.data()["decommission_reason"] != "datacentre closed" || r.data()["admin_state"] != "disabled" ||
		r.data()["decommissioned_by"] == nil {
		t.Fatalf("decommission: %s", r.raw)
	}
	// The connection is revoked at once (no Agent confirmation).
	if c := s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil); c.data()["status"] != "revoked" {
		t.Fatalf("connection after decommission: %s", c.raw)
	}
	if p := s.do("GET", "/api/v1/admin/peers/"+connID, support, nil); p.code != 200 || p.data()["revoke_reason"] != "node_decommissioned" {
		t.Fatalf("admin peer: %s", p.raw)
	}

	// Idempotent; the node can no longer be changed.
	if again := s.do("POST", path, boss, map[string]string{"reason": "again"}); again.code != 200 || again.data()["decommissioned_at"] != at ||
		again.data()["decommission_reason"] != "datacentre closed" {
		t.Fatalf("again: %s", again.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+oldNode+"/enable", boss, nil), 409, "conflict")
	s.expect(s.do("PATCH", "/api/v1/admin/nodes/"+oldNode, boss, map[string]any{"max_peers": 10}), 409, "conflict")

	// Lists: left out by default, included on request.
	if l := s.do("GET", "/api/v1/admin/nodes", support, nil); l.code != 200 || len(l.body["data"].([]any)) != 1 {
		t.Fatalf("default list: %s", l.raw)
	}
	if l := s.do("GET", "/api/v1/admin/nodes?include_decommissioned=true", support, nil); l.code != 200 || len(l.body["data"].([]any)) != 2 {
		t.Fatalf("list with decommissioned: %s", l.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/nodes?include_decommissioned=maybe", support, nil), 422, "validation_failed")
	if n := s.do("GET", "/api/v1/admin/nodes/"+oldNode, support, nil); n.code != 200 || n.data()["decommissioned_at"] != at {
		t.Fatalf("get: %s", n.raw)
	}

	// The device's next connect lands on the other node.
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID})
	s.expect(r, 201, "")
	second := r.data()["id"].(string)
	if p := s.do("GET", "/api/v1/admin/peers/"+second, support, nil); p.data()["node_id"] != newNode {
		t.Fatalf("new connection: %s", p.raw)
	}
	waitStatus(second, "active")

	var audits int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.node_decommissioned' AND target_id = $1`, oldNode).
		Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit entries: %d %v", audits, err)
	}

	// Delete: a node that had a customer stays, decommissioned or not.
	s.expect(s.do("DELETE", "/api/v1/admin/nodes/"+oldNode, boss, nil), 409, "conflict")
	s.expect(s.do("DELETE", "/api/v1/admin/nodes/"+newNode, boss, nil), 409, "conflict")
	if n := s.do("GET", "/api/v1/admin/nodes/"+oldNode, support, nil); n.code != 200 {
		t.Fatalf("a refused delete removed the node: %s", n.raw)
	}
}

// TestNodeDeleteHTTPFlow deletes a node no customer used (one that never
// enrolled) over the admin API.
func TestNodeDeleteHTTPFlow(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	body := map[string]any{"name": "abandoned", "country_code": "sg", "city": "Singapore", "region_code": "sg",
		"public_host": "abandoned.example.net", "vpn_port": 443, "max_peers": 100, "bandwidth_mbps": 1000}
	r := s.do("POST", "/api/v1/admin/nodes", boss, body)
	s.expect(r, 201, "")
	id := r.data()["id"].(string)
	path := "/api/v1/admin/nodes/" + id

	s.expect(s.do("DELETE", path, "", nil), 401, "unauthenticated")
	s.expect(s.do("DELETE", path, cust, nil), 403, "")
	s.expect(s.do("DELETE", path, support, nil), 403, "forbidden")
	s.expect(s.do("DELETE", "/api/v1/admin/nodes/not-a-uuid", boss, nil), 400, "invalid_request")
	s.expect(s.do("DELETE", "/api/v1/admin/nodes/"+uuid.NewString(), boss, nil), 404, "not_found")

	if d := s.do("DELETE", path, boss, nil); d.code != 204 || len(d.raw) != 0 {
		t.Fatalf("delete: %d %s", d.code, d.raw)
	}
	s.expect(s.do("GET", path, support, nil), 404, "not_found")
	s.expect(s.do("DELETE", path, boss, nil), 404, "not_found")
	var audits int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.node_deleted' AND target_id = $1
		AND metadata->>'name' = 'abandoned'`, id).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit entries: %d %v", audits, err)
	}
	// The name is free again.
	s.expect(s.do("POST", "/api/v1/admin/nodes", boss, body), 201, "")
}
