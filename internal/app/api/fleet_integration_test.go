package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/ipam"
)

// HTTP tests of the fleet endpoints (ADR-0048 Phase 3, step 3E). They skip
// without ROUTEVPN_TEST_DATABASE_URL and ROUTEVPN_TEST_VALKEY_ADDR.

// fleetNode inserts a fleet-eligible node with a first snapshot stored: as
// if its Agent synced by revision and reported fleet_address.v1 on a
// single awg engine named default on the IPv4 fleet range.
func (s *stack) fleetNode(name string) string {
	s.t.Helper()
	ctx := context.Background()
	var id string
	if err := s.pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state, fleet_enabled)
		VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled', true) RETURNING id`,
		name).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO vpn_node_status (node_id, health, stream_gateway, stream_seen_at, capabilities, last_heartbeat_at, engine_backend,
			fleet_capable_since) VALUES ($1, 'healthy', 'gw-test', now(), ARRAY['peers.v1', 'peersync.v1', '` + ipam.CapabilityFleetAddress + `'],
			now(), 'awg', now())`,
		`INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
			VALUES ($1, 'amneziawg', decode(repeat('ab', 32), 'hex'), 51820, '10.200.0.0/16', '{"Jc": "4"}')`,
		`INSERT INTO vpn_node_sync (node_id, desired_revision, snapshot_revision, created_at) VALUES ($1, 1, 1, now() - interval '1 hour')`,
	} {
		if _, err := s.pool.Exec(ctx, q, id); err != nil {
			s.t.Fatal(err)
		}
	}
	return id
}

// allocateFleet gives the device its IPv4 fleet address, as its first
// fleet connect does (the profile never allocates, security review S3).
func (s *stack) allocateFleet(device string) {
	s.t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := ipam.AllocateFleet(ctx, tx, uuid.MustParse(device), ipam.IPv4)
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
}

// installFleet inserts an active fleet installation of the device on the
// node at the device's fleet address (the worker's reconciler and the
// Agent's apply status do this in production), last used at the given
// offset from now.
func (s *stack) installFleet(node, device, lastUsed string) string {
	s.t.Helper()
	var id string
	if err := s.pool.QueryRow(context.Background(), `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope,
			fleet_pool_id, address, status, generation, applied_generation, activated_at, last_used_at, not_after)
		SELECT d.user_id, d.id, k.id, $2, 'fleet', a.pool_id, a.address, 'active', 1, 1, now(), now() + $3::interval, now() + interval '30 days'
		FROM devices d JOIN device_keys k ON k.device_id = d.id AND k.revoked_at IS NULL
		JOIN device_addresses a ON a.device_id = d.id AND a.family = 4 AND a.released_at IS NULL
		WHERE d.id = $1 RETURNING id`, device, node, lastUsed).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	return id
}

// fleetCustomer signs up a customer with a subscription and a device whose
// key the Core holds.
func (s *stack) fleetCustomer(boss, planID, name string) (access, userID, deviceID string) {
	s.t.Helper()
	_, access, _ = s.signUp(name)
	userID = s.do("GET", "/api/v1/profile", access, nil).data()["id"].(string)
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": userID, "plan_id": planID}), 201, "")
	dev := s.do("POST", "/api/v1/devices", access, map[string]string{"name": "Phone", "platform": "android"})
	s.expect(dev, 201, "")
	return access, userID, dev.data()["id"].(string)
}

func (s *stack) fleetPlan(boss string) string {
	s.t.Helper()
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "vpn-" + randomHex(3), "name": "VPN", "duration_days": 30,
		"device_limit": 3})
	s.expect(plan, 201, "")
	return plan.data()["id"].(string)
}

// TestFleetNetworkProfileHTTP: GET /devices/{id}/network for the owner
// only (401 without a token, 404 for another account's or an unknown
// device, 400 for a malformed ID), with an ETag that answers 304, changes
// with the content and accepts a weakened tag; no private key and no node
// ID; ineligible devices 404; the per-device rate limit answers 429.
func TestFleetNetworkProfileHTTP(t *testing.T) {
	s := newStack(t, map[string]string{"VPN_FLEET_MODE": "all"})
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	planID := s.fleetPlan(boss)
	cust, custID, dev := s.fleetCustomer(boss, planID, "cust")
	_, other, _ := s.signUp("other")
	nodeA, nodeB := s.fleetNode("fleet-a"), s.fleetNode("fleet-b")
	path := "/api/v1/devices/" + dev + "/network"

	s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
	cross := s.do("GET", path, other, nil)
	s.expect(cross, 404, "not_found")
	s.expect(s.do("GET", "/api/v1/devices/"+uuid.NewString()+"/network", cust, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/devices/nope/network", cust, nil), 400, "invalid_request")
	// Staff cannot read a customer's profile either.
	s.expect(s.do("GET", path, boss, nil), 404, "not_found")

	// Without a fleet address the profile is a 404 like any other refusal
	// (it never allocates); the first fleet connect allocates it.
	if r := s.do("GET", path, cust, nil); r.code != 404 || sameError(t, r) != sameError(t, cross) {
		t.Fatalf("before the address: %d %s", r.code, r.raw)
	}
	s.allocateFleet(dev)
	// No server has applied an installation yet.
	r := s.do("GET", path, cust, nil)
	s.expect(r, 200, "")
	d := r.data()
	tag1 := r.header.Get("ETag")
	if len(tag1) != 66 || !strings.HasPrefix(tag1, `"`) || r.header.Get("Cache-Control") != "private, no-store" ||
		r.header.Get("Vary") != "Authorization" || d["device_id"] != dev || !strings.HasPrefix(d["address"].(string), "10.200.") || d["address_v6"] != nil ||
		len(d["servers"].([]any)) != 0 || d["expires_at"] == nil || len(d["allowed_ips"].([]any)) != 2 || d["dns"] == nil || d["mtu"] == nil {
		t.Fatalf("first profile: %v %s", r.header, r.raw)
	}
	nm := s.doH("GET", path, cust, nil, map[string]string{"If-None-Match": tag1})
	if nm.code != http.StatusNotModified || nm.raw != "" || nm.header.Get("ETag") != tag1 || nm.header.Get("Cache-Control") != "private, no-store" ||
		nm.header.Get("Vary") != "Authorization" {
		t.Fatalf("304: %d %v %q", nm.code, nm.header, nm.raw)
	}
	s.expect(s.doH("GET", path, cust, nil, map[string]string{"If-None-Match": `"other"`}), 200, "")

	// Installed and active on both nodes: listed, sorted, and the tag
	// changes; the old tag gets the new profile.
	s.installFleet(nodeA, dev, "-1 hour")
	recent := s.installFleet(nodeB, dev, "0 seconds")
	r = s.doH("GET", path, cust, nil, map[string]string{"If-None-Match": tag1})
	s.expect(r, 200, "")
	tag2 := r.header.Get("ETag")
	servers := r.data()["servers"].([]any)
	if tag2 == tag1 || len(servers) != 2 {
		t.Fatalf("installed profile: %s", r.raw)
	}
	first := servers[0].(map[string]any)
	if first["endpoint"] != "fleet-a.example.net:51820" || servers[1].(map[string]any)["endpoint"] != "fleet-b.example.net:51820" ||
		first["region_code"] != "sg" || first["server_public_key"] == "" || len(first["obfuscation"].([]any)) != 1 {
		t.Fatalf("servers: %s", r.raw)
	}
	for _, leak := range []string{nodeA, nodeB, custID, "private", "PrivateKey", "node_id"} {
		if strings.Contains(r.raw, leak) {
			t.Fatalf("profile contains %q: %s", leak, r.raw)
		}
	}
	for _, inm := range []string{tag2, "W/" + tag2, `"x", ` + tag2, "*"} {
		if nm := s.doH("GET", path, cust, nil, map[string]string{"If-None-Match": inm}); nm.code != http.StatusNotModified {
			t.Fatalf("If-None-Match %s: %d %s", inm, nm.code, nm.raw)
		}
	}

	// Decision 36: one fleet row per device in the connections list, the
	// most recently used one; the configuration names that server.
	r = s.do("GET", "/api/v1/vpn/connections", cust, nil)
	s.expect(r, 200, "")
	if list := r.body["data"].([]any); len(list) != 1 || list[0].(map[string]any)["id"] != recent {
		t.Fatalf("connections: %s", r.raw)
	}
	r = s.do("GET", "/api/v1/devices/"+dev+"/config", cust, nil)
	s.expect(r, 200, "")
	if r.data()["connection_id"] != recent || !strings.Contains(r.data()["text"].(string), "Endpoint = fleet-b.example.net:51820") {
		t.Fatalf("config: %s", r.raw)
	}

	// Connect scopes: fleet returns the installation (existing: 200);
	// session never uses the fleet (no session server here: 503); unknown
	// or empty scopes are refused.
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": dev, "scope": "fleet"})
	s.expect(r, 200, "")
	if id := r.data()["id"]; id != recent && id != s.otherInstallation(dev, recent) {
		t.Fatalf("fleet connect: %s", r.raw)
	}
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": dev, "scope": "session"}), 503, "no_server_available")
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": dev, "scope": "bogus"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": dev, "scope": ""}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": dev}), 200, "")

	// App configuration: every account may switch locally.
	r = s.do("GET", "/api/v1/app/config?platform=android", "", nil)
	s.expect(r, 200, "")
	if f, _ := r.data()["features"].(map[string]any); f == nil || f["local_switching"] != true || f["country_connect"] != true || len(f) != 2 {
		t.Fatalf("app config: %s", r.raw)
	}

	// An ineligible device (revoked) answers like an unknown one.
	_, _, dev2 := s.fleetCustomerDevice(cust)
	s.expect(s.do("DELETE", "/api/v1/devices/"+dev2, cust, nil), 204, "")
	revoked := s.do("GET", "/api/v1/devices/"+dev2+"/network", cust, nil)
	s.expect(revoked, 404, "not_found")
	// The same body (but the request ID) for another account's device and
	// an ineligible own device.
	if sameError(t, cross) != sameError(t, revoked) {
		t.Fatalf("404 bodies differ: %s / %s", cross.raw, revoked.raw)
	}

	// The per-device limit (120 an hour; the requests above count).
	limited := false
	for range 130 {
		r = s.do("GET", path, cust, nil)
		if r.code == http.StatusTooManyRequests {
			limited = true
			break
		}
		s.expect(r, 200, "")
	}
	if !limited || r.errCode() != "rate_limited" || r.header.Get("Retry-After") == "" {
		t.Fatalf("no 429 after 130 requests: %d %v %s", r.code, r.header, r.raw)
	}
	// Another device of the same account is not limited by it: its fleet
	// connect allocates its address, then its profile answers.
	_, _, dev3 := s.fleetCustomerDevice(cust)
	s.expect(s.do("GET", "/api/v1/devices/"+dev3+"/network", cust, nil), 404, "not_found")
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": dev3, "scope": "fleet"}), 201, "")
	s.expect(s.do("GET", "/api/v1/devices/"+dev3+"/network", cust, nil), 200, "")
}

// sameError is an error body without its request ID.
func sameError(t *testing.T, r response) string {
	t.Helper()
	e, _ := r.body["error"].(map[string]any)
	if e == nil {
		t.Fatalf("no error body: %s", r.raw)
	}
	return strings.ReplaceAll(r.raw, e["request_id"].(string), "")
}

// otherInstallation is the device's live fleet installation other than id.
func (s *stack) otherInstallation(device, id string) string {
	s.t.Helper()
	var other string
	if err := s.pool.QueryRow(context.Background(), `SELECT id FROM vpn_peers WHERE device_id = $1 AND scope = 'fleet'
		AND status = 'active' AND id <> $2`, device, id).Scan(&other); err != nil {
		s.t.Fatal(err)
	}
	return other
}

// fleetCustomerDevice registers another Core-key device of the account.
func (s *stack) fleetCustomerDevice(access string) (string, string, string) {
	s.t.Helper()
	dev := s.do("POST", "/api/v1/devices", access, map[string]string{"name": "Tablet " + randomHex(2), "platform": "android"})
	s.expect(dev, 201, "")
	return access, "", dev.data()["id"].(string)
}

// TestFleetStaffModeHTTP: with VPN_FLEET_MODE=staff only accounts that hold
// a permission get a profile (decision 45); a customer gets 404 and a
// fleet-scoped connect 503; the public app configuration does not offer
// local switching.
func TestFleetStaffModeHTTP(t *testing.T) {
	s := newStack(t, map[string]string{"VPN_FLEET_MODE": "staff"})
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, supportID := s.staffWithMFA("support", admin.RoleSupport)
	planID := s.fleetPlan(boss)
	cust, _, dev := s.fleetCustomer(boss, planID, "cust")
	s.fleetNode("fleet-a")

	r := s.do("GET", "/api/v1/devices/"+dev+"/network", cust, nil)
	s.expect(r, 404, "not_found")
	if !strings.Contains(sameError(t, r), `"message":"resource not found"`) {
		t.Fatalf("404 body: %s", r.raw)
	}
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": dev, "scope": "fleet"}), 503, "no_server_available")

	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": supportID, "plan_id": planID}), 201, "")
	staffDev := s.do("POST", "/api/v1/devices", support, map[string]string{"name": "Phone", "platform": "android"})
	s.expect(staffDev, 201, "")
	s.expect(s.do("POST", "/api/v1/vpn/connect", support, map[string]any{"device_id": staffDev.data()["id"], "scope": "fleet"}), 201, "")
	r = s.do("GET", "/api/v1/devices/"+staffDev.data()["id"].(string)+"/network", support, nil)
	s.expect(r, 200, "")
	if r.header.Get("ETag") == "" {
		t.Fatalf("staff profile: %v", r.header)
	}

	r = s.do("GET", "/api/v1/app/config?platform=android", "", nil)
	s.expect(r, 200, "")
	if f, _ := r.data()["features"].(map[string]any); f == nil || f["local_switching"] != false {
		t.Fatalf("app config: %s", r.raw)
	}
}

// TestFleetAdminHTTP: the node views' fleet object, the peers scope filter
// and GET /admin/vpn/fleet, with their permissions (401 without a token,
// 403 for a customer and for staff without nodes:read or peers:read).
func TestFleetAdminHTTP(t *testing.T) {
	s := newStack(t, map[string]string{"VPN_FLEET_MODE": "all"})
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	noPerm, _ := s.staffWithMFA("reseller", admin.RoleReseller)
	planID := s.fleetPlan(boss)
	cust, _, dev := s.fleetCustomer(boss, planID, "cust")
	node := s.fleetNode("fleet-a")
	session := s.vpnNode("sg-session")

	s.allocateFleet(dev)
	s.expect(s.do("GET", "/api/v1/devices/"+dev+"/network", cust, nil), 200, "")
	peer := s.installFleet(node, dev, "0 seconds")

	// GET /admin/vpn/fleet.
	s.expect(s.do("GET", "/api/v1/admin/vpn/fleet", "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", "/api/v1/admin/vpn/fleet", cust, nil), 403, "")
	s.expect(s.do("GET", "/api/v1/admin/vpn/fleet", noPerm, nil), 403, "forbidden")
	r := s.do("GET", "/api/v1/admin/vpn/fleet", support, nil)
	s.expect(r, 200, "")
	d := r.data()
	pools := d["pools"].([]any)
	inst := d["installations"].(map[string]any)
	if d["mode"] != "all" || len(pools) != 1 || d["eligible_nodes"] != float64(1) || inst["active"] != float64(1) ||
		inst["provisioning"] != float64(0) || d["key_shared_devices"] != float64(0) || d["renewal_late"] != float64(0) {
		t.Fatalf("fleet: %s", r.raw)
	}
	if p := pools[0].(map[string]any); p["family"] != float64(4) || p["cidr"] != "10.200.0.0/16" || p["capacity"] != float64(65532) ||
		p["live"] != float64(1) || p["quarantined"] != float64(0) {
		t.Fatalf("pool: %v", p)
	}
	// Coverage comes from the worker's vpn_fleet_health snapshot: unknown
	// (null) before its first run, then the stored counts.
	if d["missing"] != nil || d["coverage_gap"] != nil || d["coverage_measured_at"] != nil {
		t.Fatalf("coverage before a snapshot: %s", r.raw)
	}
	if _, err := s.pool.Exec(context.Background(), `INSERT INTO vpn_fleet_health (mode, missing, coverage_gap, renewal_late)
		VALUES ('all', 4, 2, 0)`); err != nil {
		t.Fatal(err)
	}
	r = s.do("GET", "/api/v1/admin/vpn/fleet", support, nil)
	s.expect(r, 200, "")
	if d := r.data(); d["missing"] != float64(4) || d["coverage_gap"] != float64(2) || d["coverage_measured_at"] == nil {
		t.Fatalf("coverage from the snapshot: %s", r.raw)
	}

	// The node views: the fleet node is eligible with one installation;
	// the session node is not (an operator has not opted it in).
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+node, cust, nil), 403, "")
	r = s.do("GET", "/api/v1/admin/nodes/"+node, support, nil)
	s.expect(r, 200, "")
	if f, _ := r.data()["fleet"].(map[string]any); f == nil || f["eligible"] != true || f["reason"] != nil ||
		f["installations"] != float64(1) || f["provisioning"] != float64(0) || f["revoking"] != float64(0) || f["failed"] != float64(0) {
		t.Fatalf("node fleet: %s", r.raw)
	}
	r = s.do("GET", "/api/v1/admin/nodes", support, nil)
	s.expect(r, 200, "")
	seen := 0
	for _, it := range r.body["data"].([]any) {
		n := it.(map[string]any)
		f, _ := n["fleet"].(map[string]any)
		switch n["id"] {
		case node:
			seen++
			if f == nil || f["eligible"] != true {
				t.Fatalf("list fleet node: %v", n)
			}
		case session:
			seen++
			if f == nil || f["eligible"] != false || f["reason"] != "not_enabled" || f["installations"] != float64(0) ||
				n["fleet_enabled"] != false {
				t.Fatalf("list session node: %v", n)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("nodes: %s", r.raw)
	}

	// The peers list: scope filter and field.
	s.expect(s.do("GET", "/api/v1/admin/peers?scope=fleet", noPerm, nil), 403, "forbidden")
	s.expect(s.do("GET", "/api/v1/admin/peers?scope=bogus", boss, nil), 422, "validation_failed")
	r = s.do("GET", "/api/v1/admin/peers?scope=fleet", boss, nil)
	s.expect(r, 200, "")
	if list := r.body["data"].([]any); len(list) != 1 || list[0].(map[string]any)["id"] != peer || list[0].(map[string]any)["scope"] != "fleet" {
		t.Fatalf("fleet peers: %s", r.raw)
	}
	r = s.do("GET", "/api/v1/admin/peers?scope=session", boss, nil)
	s.expect(r, 200, "")
	if list := r.body["data"].([]any); len(list) != 0 {
		t.Fatalf("session peers: %s", r.raw)
	}
}

// TestFleetNodeViewWithoutFleet: with the mode off a device has no profile
// (404), node views without fleet installations have no fleet object, the
// app configuration offers no local switching, and the overview answers.
func TestFleetNodeViewWithoutFleet(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	node := s.fleetNode("fleet-a")
	cust, _, dev := s.fleetCustomer(boss, s.fleetPlan(boss), "cust")
	s.expect(s.do("GET", "/api/v1/devices/"+dev+"/network", cust, nil), 404, "not_found")
	r := s.do("GET", "/api/v1/admin/nodes/"+node, boss, nil)
	s.expect(r, 200, "")
	if _, ok := r.data()["fleet"]; ok {
		t.Fatalf("fleet object with the mode off: %s", r.raw)
	}
	r = s.do("GET", "/api/v1/admin/vpn/fleet", boss, nil)
	s.expect(r, 200, "")
	if r.data()["mode"] != "off" || r.data()["eligible_nodes"] != float64(1) || r.data()["missing"] != float64(0) {
		t.Fatalf("fleet: %s", r.raw)
	}
	r = s.do("GET", "/api/v1/app/config?platform=android", "", nil)
	if f, _ := r.data()["features"].(map[string]any); f == nil || f["local_switching"] != false {
		t.Fatalf("app config: %s", r.raw)
	}
}
