package api

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// TestAdminNodeFleetHTTP: PUT /admin/nodes/{id}/fleet (security review S1)
// opts a node in or out of the fleet. It needs nodes:write and enrolled
// MFA (401 without a token, 403 for a customer, for support with
// nodes:read only and for an admin without 2FA); the body is strict and
// enabled required (422); unknown nodes 404, malformed IDs 400,
// decommissioned nodes 409. The node view carries fleet_enabled, the
// change is audited with both values, and the node's fleet object then
// reports not_enabled.
func TestAdminNodeFleetHTTP(t *testing.T) {
	s := newStack(t, map[string]string{"VPN_FLEET_MODE": "all"})
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	noMFAEmail, noMFA, _ := s.signUp("nomfa")
	u, err := users.GetByEmail(ctx, s.pool, noMFAEmail)
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, u.ID, admin.RoleAdmin, nil); err != nil {
		t.Fatal(err)
	}
	node := s.fleetNode("fleet-a")
	path := "/api/v1/admin/nodes/" + node + "/fleet"
	off := map[string]any{"enabled": false}
	on := map[string]any{"enabled": true}

	s.expect(s.do("PUT", path, "", off), 401, "unauthenticated")
	s.expect(s.do("PUT", path, cust, off), 403, "")
	s.expect(s.do("PUT", path, support, off), 403, "forbidden")
	s.expect(s.do("PUT", path, noMFA, off), 403, "mfa_enrollment_required")
	s.expect(s.do("PUT", path, boss, map[string]any{}), 422, "validation_failed")
	s.expect(s.do("PUT", path, boss, map[string]any{"enabled": "no"}), 422, "validation_failed")
	s.expect(s.do("PUT", path, boss, map[string]any{"enabled": false, "force": true}), 422, "validation_failed")
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+uuid.NewString()+"/fleet", boss, off), 404, "not_found")
	s.expect(s.do("PUT", "/api/v1/admin/nodes/not-a-uuid/fleet", boss, off), 400, "invalid_request")
	audits := func() int {
		t.Helper()
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.node_fleet_changed' AND target_id = $1`,
			node).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if audits() != 0 {
		t.Fatal("a refused request was audited")
	}
	if r := s.do("GET", "/api/v1/admin/nodes/"+node, support, nil); r.code != 200 || r.data()["fleet_enabled"] != true {
		t.Fatalf("opted-in node: %s", r.raw)
	}

	r := s.do("PUT", path, boss, off)
	s.expect(r, 200, "")
	if r.data()["id"] != node || r.data()["fleet_enabled"] != false {
		t.Fatalf("opt out: %s", r.raw)
	}
	var meta string
	if err := s.pool.QueryRow(ctx, `SELECT metadata::text FROM audit_logs WHERE action = 'admin.node_fleet_changed' AND target_id = $1`,
		node).Scan(&meta); err != nil || !strings.Contains(meta, `"from": true`) || !strings.Contains(meta, `"to": false`) {
		t.Fatalf("audit: %s %v", meta, err)
	}
	r = s.do("GET", "/api/v1/admin/nodes/"+node, support, nil)
	s.expect(r, 200, "")
	if f, _ := r.data()["fleet"].(map[string]any); r.data()["fleet_enabled"] != false || f == nil || f["eligible"] != false ||
		f["reason"] != "not_enabled" {
		t.Fatalf("opted-out node: %s", r.raw)
	}
	// Idempotent: no second audit row.
	s.expect(s.do("PUT", path, boss, off), 200, "")
	if audits() != 1 {
		t.Fatalf("%d audit rows after a repeat", audits())
	}
	r = s.do("PUT", path, boss, on)
	s.expect(r, 200, "")
	if r.data()["fleet_enabled"] != true || audits() != 2 {
		t.Fatalf("opt in: %s", r.raw)
	}

	// Decommissioned: 409.
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+node+"/drain", boss, nil), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+node+"/decommission", boss, map[string]string{"reason": "gone"}), 200, "")
	s.expect(s.do("PUT", path, boss, off), 409, "conflict")
}
