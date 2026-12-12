package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/admin"
)

func settingsBody(params map[string]string, extra map[string]any) map[string]any {
	list := make([]map[string]string, 0, len(params))
	for k, v := range params {
		list = append(list, map[string]string{"key": k, "value": v})
	}
	body := map[string]any{"params": list}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

// TestVPNSettingsHTTPFlow saves the Core-managed engine settings over the
// admin API (ADR-0035): permissions, validation, the preview count and its
// confirmation, the stale checks, the sync jobs, the audit entry and the
// customer e-mail, and that saving the same values again changes nothing.
func TestVPNSettingsHTTPFlow(t *testing.T) {
	s := newStack(t)
	s.provisioningWorker()
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)

	// sg-1's Agent lets the Core manage its engine; sg-2's does not.
	managed, unmanaged := s.vpnNode("sg-1"), s.vpnNode("sg-2")
	if _, err := s.pool.Exec(ctx, `UPDATE vpn_node_status SET capabilities = capabilities || '{engine_settings.v1}', sealing_public_key = $2
		WHERE node_id = $1`, managed, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{managed, unmanaged} {
		s.expect(s.do("PUT", "/api/v1/admin/nodes/"+id+"/ip-pool", boss, map[string]string{"cidr": "10.50.0.0/24"}), 200, "")
	}
	// The customer's live connection is on the managed node.
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+unmanaged+"/maintenance", boss, nil), 200, "")
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "vpn", "name": "VPN", "duration_days": 30, "device_limit": 3})
	s.expect(plan, 201, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": custID, "plan_id": plan.data()["id"].(string)}), 201, "")
	dev := s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
	s.expect(dev, 201, "")
	r := s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": dev.data()["id"].(string)})
	s.expect(r, 201, "")
	connID := r.data()["id"].(string)
	deadline := time.Now().Add(10 * time.Second)
	for s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil).data()["status"] != "active" {
		if time.Now().After(deadline) {
			t.Fatal("the connection never became active")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Reading: staff with nodes:read only.
	const path = "/api/v1/admin/vpn/settings"
	s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", path, cust, nil), 403, "")
	r = s.do("GET", path, support, nil)
	s.expect(r, 200, "")
	if r.data()["settings"] != nil {
		t.Fatalf("settings before any save: %s", r.raw)
	}
	states := map[string]string{}
	for _, e := range r.data()["engines"].([]any) {
		e := e.(map[string]any)
		states[e["node_id"].(string)] = e["state"].(string)
	}
	if len(states) != 2 || states[managed] != "adopting" || states[unmanaged] != "unmanaged" {
		t.Fatalf("engine states: %v", states)
	}

	params := map[string]string{"Jc": "4", "Jmin": "50", "Jmax": "180", "S1": "40", "S2": "77", "S3": "30", "S4": "16",
		"H1": "123456789", "H2": "623456789", "H3": "1123456789", "H4": "1623456789"}

	// Preview: what would change, written nowhere.
	const preview = path + "/preview"
	s.expect(s.do("POST", preview, "", settingsBody(params, nil)), 401, "unauthenticated")
	s.expect(s.do("POST", preview, cust, settingsBody(params, nil)), 403, "")
	s.expect(s.do("POST", preview, support, map[string]any{"params": []any{}}), 422, "validation_failed")
	s.expect(s.do("POST", preview, support, settingsBody(map[string]string{"Jc": "4"}, nil)), 422, "validation_failed")
	s.expect(s.do("POST", preview, support, settingsBody(params, map[string]any{"force": true})), 422, "validation_failed")
	dup := settingsBody(params, nil)
	dup["params"] = append(dup["params"].([]map[string]string), map[string]string{"key": "Jc", "value": "5"})
	s.expect(s.do("POST", preview, support, dup), 422, "validation_failed")
	r = s.do("POST", preview, support, settingsBody(params, nil))
	s.expect(r, 200, "")
	if d := r.data(); d["unchanged"] != false || d["affected_engines"].(float64) != 1 || d["affected_peers"].(float64) != 1 ||
		d["affected_users"].(float64) != 1 || d["params"].([]any)[0].(map[string]any)["key"] != "Jc" {
		t.Fatalf("preview: %s", r.raw)
	}

	// Saving: nodes:write, a current base generation and a current count.
	ok := map[string]any{"base_generation": 0, "confirm_affected_peers": 1}
	s.expect(s.do("PUT", path, "", settingsBody(params, ok)), 401, "unauthenticated")
	s.expect(s.do("PUT", path, cust, settingsBody(params, ok)), 403, "")
	s.expect(s.do("PUT", path, support, settingsBody(params, ok)), 403, "forbidden")
	s.expect(s.do("PUT", path, boss, settingsBody(params, map[string]any{"base_generation": 0})), 422, "validation_failed")
	s.expect(s.do("PUT", path, boss, settingsBody(params, map[string]any{"base_generation": -1, "confirm_affected_peers": 1})), 422, "validation_failed")
	s.expect(s.do("PUT", path, boss, settingsBody(params, map[string]any{"base_generation": 1, "confirm_affected_peers": 1})), 409, "conflict")
	s.expect(s.do("PUT", path, boss, settingsBody(params, map[string]any{"base_generation": 0, "confirm_affected_peers": 0})), 409, "conflict")
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_engine_settings`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused save wrote settings: %d %v", n, err)
	}
	r = s.do("PUT", path, boss, settingsBody(params, ok))
	s.expect(r, 200, "")
	st, _ := r.data()["settings"].(map[string]any)
	if st == nil || st["generation"].(float64) != 1 || len(st["params"].([]any)) != len(params) || st["updated_by"] == nil {
		t.Fatalf("saved: %s", r.raw)
	}

	// One sync queued for the managed engine only, the customer e-mailed,
	// and the change audited without the values.
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'vpn.sync_engine' AND payload->>'node_id' = $1`, managed).
		Scan(&n); err != nil || n != 1 {
		t.Fatalf("sync jobs for the managed engine: %d %v", n, err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'vpn.sync_engine' AND payload->>'node_id' = $1`, unmanaged).
		Scan(&n); err != nil || n != 0 {
		t.Fatalf("sync jobs for the unmanaged engine: %d %v", n, err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'vpn_configuration_changed'`, custID).
		Scan(&n); err != nil || n != 1 {
		t.Fatalf("customer notifications: %d %v", n, err)
	}
	var meta string
	if err := s.pool.QueryRow(ctx, `SELECT metadata::text FROM audit_logs WHERE action = 'admin.vpn_settings_changed'`).Scan(&meta); err != nil ||
		!strings.Contains(meta, `"affected_peers": 1`) || !strings.Contains(meta, `"generation": 1`) || strings.Contains(meta, "123456789") {
		t.Fatalf("audit: %s %v", meta, err)
	}
	// The customer sees the notice in their inbox.
	if inbox := s.do("GET", "/api/v1/notifications", cust, nil); inbox.code != 200 || !strings.Contains(inbox.raw, "vpn_configuration_changed") {
		t.Fatalf("inbox: %s", inbox.raw)
	}

	// The managed engine is now pending: no new connections land on it.
	r = s.do("GET", path, support, nil)
	for _, e := range r.data()["engines"].([]any) {
		if e := e.(map[string]any); e["node_id"] == managed && e["state"] != "adopting" && e["state"] != "pending" {
			t.Fatalf("managed engine after save: %v", e)
		}
	}

	// The same values again: nothing changes, nobody is e-mailed again.
	r = s.do("POST", preview, support, settingsBody(params, nil))
	if r.code != 200 || r.data()["unchanged"] != true || r.data()["affected_peers"].(float64) != 0 {
		t.Fatalf("preview of the same values: %s", r.raw)
	}
	r = s.do("PUT", path, boss, settingsBody(params, map[string]any{"base_generation": 1, "confirm_affected_peers": 0}))
	if r.code != 200 || r.data()["settings"].(map[string]any)["generation"].(float64) != 1 {
		t.Fatalf("same values again: %s", r.raw)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.vpn_settings_changed'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit entries: %d %v", n, err)
	}
	// An edit from the old generation is refused.
	params["Jc"] = "5"
	s.expect(s.do("PUT", path, boss, settingsBody(params, ok)), 409, "conflict")
}
