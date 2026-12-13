package api

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// okAgent answers every command with OK (an in-test Agent).
type okAgent struct{}

func (okAgent) Execute(_ context.Context, _ uuid.UUID, _ string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	res := &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_OK}
	switch c := msg.GetCommand().(type) {
	case *agentv1.ConnectResponse_EnsurePeer:
		res.Result = &agentv1.CommandResult_EnsurePeer{EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: c.EnsurePeer.GetPeer().GetGeneration()}}
	case *agentv1.ConnectResponse_RevokePeer:
		res.Result = &agentv1.CommandResult_RevokePeer{RevokePeer: &agentv1.RevokePeerResult{Removed: true}}
	case *agentv1.ConnectResponse_Reconcile:
		r := &agentv1.ReconcileResult{}
		for _, p := range c.Reconcile.GetDesired() {
			r.Applied = append(r.Applied, &agentv1.AppliedPeer{PeerId: p.GetPeerId(), Generation: p.GetGeneration()})
		}
		res.Result = &agentv1.CommandResult_Reconcile{Reconcile: r}
	}
	return res, nil
}

// provisioningWorker runs the provisioning queue against okAgent.
func (s *stack) provisioningWorker() {
	s.t.Helper()
	prov, err := provisioning.NewProvisioner(s.pool, okAgent{}, logger.Discard(), nil)
	if err != nil {
		s.t.Fatal(err)
	}
	registry := queue.NewRegistry()
	if err := prov.Register(registry); err != nil {
		s.t.Fatal(err)
	}
	runner, err := queue.NewRunner(queue.RunnerConfig{WorkerID: "vpn-test", Queues: []string{provisioning.Queue}, Concurrency: 2,
		PollInterval: 20 * time.Millisecond, LeaseGrace: time.Second, ShutdownTimeout: 5 * time.Second,
		ReaperInterval: time.Minute, JobRetention: time.Hour, Backoff: queue.Backoff{Base: 10 * time.Millisecond, Max: 100 * time.Millisecond}},
		queue.NewStore(s.pool), registry, queue.NewMetrics(prometheus.NewRegistry()), logger.Discard())
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = runner.Run(ctx) }()
	s.t.Cleanup(func() { cancel(); <-done })
}

// vpnNode inserts an eligible node (as if enrolled and connected).
func (s *stack) vpnNode(name string) string {
	s.t.Helper()
	ctx := context.Background()
	var id string
	if err := s.pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
		VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled') RETURNING id`, name).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	for _, q := range []string{
		`INSERT INTO vpn_node_status (node_id, health, stream_gateway, stream_seen_at, capabilities, last_heartbeat_at) VALUES ($1, 'healthy', 'gw', now(), '{peers.v1}', now())`,
		// The engine's subnet; the test sets the same pool through the API.
		`INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet) VALUES ($1, 'amneziawg', $2, 51820, '10.50.0.0/24')`,
	} {
		args := []any{id}
		if strings.Contains(q, "$2") {
			args = append(args, key)
		}
		if _, err := s.pool.Exec(ctx, q, args...); err != nil {
			s.t.Fatal(err)
		}
	}
	return id
}

func TestVPNHTTPFlow(t *testing.T) {
	s := newStack(t)
	s.provisioningWorker()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)
	nodeID := s.vpnNode("sg-1")

	// Address pool through the admin API.
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+nodeID+"/ip-pool", support, map[string]string{"cidr": "10.50.0.0/24"}), 403, "forbidden")
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+nodeID+"/ip-pool", boss, map[string]string{"cidr": "8.8.8.0/24"}), 422, "validation_failed")
	r := s.do("PUT", "/api/v1/admin/nodes/"+nodeID+"/ip-pool", boss, map[string]string{"cidr": "10.50.0.0/24"})
	s.expect(r, 200, "")
	if r.data()["server_address"] != "10.50.0.1" || r.data()["size"].(float64) != 252 {
		t.Fatalf("pool: %v", r.data())
	}

	// Subscription and device.
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "vpn", "name": "VPN", "duration_days": 30, "device_limit": 3})
	s.expect(plan, 201, "")
	planID := plan.data()["id"].(string)
	dev := s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
	s.expect(dev, 403, "subscription_required")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": custID, "plan_id": planID}), 201, "")
	dev = s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
	s.expect(dev, 201, "")
	devID := dev.data()["id"].(string)

	// Servers and connect.
	r = s.do("GET", "/api/v1/vpn/servers", cust, nil)
	if r.code != 200 || len(r.body["data"].([]any)) != 1 || strings.Contains(r.raw, "example.net") || strings.Contains(r.raw, nodeID) {
		t.Fatalf("servers: %s", r.raw)
	}
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": "nope"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": uuid.NewString()}), 404, "not_found")
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]any{"device_id": devID, "private_key": "x"}), 422, "validation_failed")
	key := map[string]string{"Idempotency-Key": "connect-" + uuid.NewString()}
	r = s.doH("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID}, key)
	s.expect(r, 201, "")
	connID := r.data()["id"].(string)
	if r.data()["status"] != "provisioning" || r.data()["config"] != nil || r.header.Get("Location") != "/api/v1/vpn/connections/"+connID {
		t.Fatalf("connect: %v %v", r.data(), r.header)
	}
	if again := s.doH("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID}, key); again.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %v", again.header)
	}
	if again := s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID}); again.code != 200 || again.data()["id"] != connID {
		t.Fatalf("existing connection: %d %v", again.code, again.raw)
	}

	// The worker provisions it through the (in-test) Agent.
	deadline := time.Now().Add(10 * time.Second)
	var cfg map[string]any
	for {
		r = s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil)
		if r.data()["status"] == "active" {
			cfg, _ = r.data()["config"].(map[string]any)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not active: %s", r.raw)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if cfg == nil || cfg["address"] != "10.50.0.2/32" || cfg["endpoint"] != "sg-1.example.net:51820" ||
		strings.Contains(cfg["text"].(string), "PrivateKey") || r.data()["server"].(map[string]any)["region_code"] != "sg" {
		t.Fatalf("config: %v", r.raw)
	}
	_, other, _ := s.signUp("other")
	s.expect(s.do("GET", "/api/v1/vpn/connections/"+connID, other, nil), 404, "not_found")

	// Complete configuration (ADR-0034). The first device holds its own key:
	// the Core cannot include it.
	s.expect(s.do("GET", "/api/v1/devices/"+devID+"/config", cust, nil), 409, "config_unavailable")
	s.expect(s.do("GET", "/api/v1/devices/"+devID+"/config", "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", "/api/v1/devices/"+devID+"/config", other, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/devices/"+uuid.NewString()+"/config", cust, nil), 404, "not_found")
	// A device registered without a public key: the Core generates the pair.
	core := s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Tablet", "platform": "android"})
	s.expect(core, 201, "")
	coreID, corePublic := core.data()["id"].(string), core.data()["public_key"].(string)
	if core.data()["private_key_stored"] != true || strings.Contains(core.raw, "PrivateKey") || strings.Contains(core.raw, "private_key\"") {
		t.Fatalf("Core-generated device: %s", core.raw)
	}
	if first := s.do("GET", "/api/v1/devices/"+devID, cust, nil); first.data()["private_key_stored"] != false {
		t.Fatalf("device-held key: %s", first.raw)
	}
	s.expect(s.do("GET", "/api/v1/devices/"+coreID+"/config", cust, nil), 409, "config_unavailable") // not connected yet
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": coreID})
	s.expect(r, 201, "")
	coreConn := r.data()["id"].(string)
	deadline = time.Now().Add(10 * time.Second)
	for s.do("GET", "/api/v1/vpn/connections/"+coreConn, cust, nil).data()["status"] != "active" {
		if time.Now().After(deadline) {
			t.Fatal("the Core-key device did not become active")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for range 2 { // shown again at any time
		r = s.do("GET", "/api/v1/devices/"+coreID+"/config", cust, nil)
		s.expect(r, 200, "")
		text := r.data()["text"].(string)
		if r.data()["connection_id"] != coreConn || r.data()["device_id"] != coreID ||
			!strings.HasPrefix(text, "[Interface]\nPrivateKey = ") || !strings.Contains(text, "Address = 10.50.0.3/32") {
			t.Fatalf("config: %s", r.raw)
		}
		private := strings.TrimPrefix(strings.SplitN(text, "\n", 3)[1], "PrivateKey = ")
		raw, err := base64.StdEncoding.DecodeString(private)
		if err != nil {
			t.Fatal(err)
		}
		k, err := ecdh.X25519().NewPrivateKey(raw)
		if err != nil || base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()) != corePublic {
			t.Fatalf("the private key does not match the device's public key: %v", err)
		}
	}
	s.expect(s.do("GET", "/api/v1/devices/"+coreID+"/config", other, nil), 404, "not_found")
	var views int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action = 'devices.config_viewed' AND target_id = $1`, coreID).
		Scan(&views); err != nil || views != 2 {
		t.Fatalf("config views audited: %d %v", views, err)
	}
	// A new Core-generated key: the old configuration stops working, the
	// new one is shown once the device is connected again.
	r = s.do("POST", "/api/v1/devices/"+coreID+"/keys", cust, map[string]string{})
	if s.expect(r, 200, ""); r.data()["private_key_stored"] != true || r.data()["public_key"] == corePublic {
		t.Fatalf("rotate to a Core key: %s", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/devices/"+coreID+"/config", cust, nil), 409, "config_unavailable")
	var wiped int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM device_keys WHERE device_id = $1 AND revoked_at IS NOT NULL AND private_key_sealed IS NULL`,
		coreID).Scan(&wiped); err != nil || wiped != 1 {
		t.Fatalf("revoked private key wiped: %d %v", wiped, err)
	}
	// Remove the device again; the rest of the flow expects one connection.
	s.expect(s.do("DELETE", "/api/v1/devices/"+coreID, cust, nil), 204, "")
	deadline = time.Now().Add(10 * time.Second)
	for len(s.do("GET", "/api/v1/vpn/connections", cust, nil).body["data"].([]any)) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the removed device's connection was not revoked")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if l := s.do("GET", "/api/v1/vpn/connections", cust, nil); l.code != 200 || len(l.body["data"].([]any)) != 1 {
		t.Fatalf("connections: %s", l.raw)
	}
	s.expect(s.do("GET", "/api/v1/vpn/connections?status=weird", cust, nil), 422, "validation_failed")
	if l := s.do("GET", "/api/v1/vpn/sessions", cust, nil); l.code != 200 || len(l.body["data"].([]any)) != 0 {
		t.Fatalf("sessions: %s", l.raw)
	}

	// Admin views.
	s.expect(s.do("GET", "/api/v1/admin/peers", cust, nil), 403, "")
	if l := s.do("GET", "/api/v1/admin/peers?status=live&node_id="+nodeID, support, nil); l.code != 200 || len(l.body["data"].([]any)) != 1 {
		t.Fatalf("admin peers: %s", l.raw)
	}
	if p := s.do("GET", "/api/v1/admin/peers/"+connID, support, nil); p.code != 200 || len(p.data()["events"].([]any)) != 2 {
		t.Fatalf("admin peer: %s", p.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/peers?user_id=bad", support, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/admin/vpn-sessions?open=true", support, nil), 200, "")
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+nodeID+"/ip-pool", boss, map[string]string{"cidr": "10.51.0.0/24"}), 409, "conflict")
	if p := s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/ip-pool", support, nil); p.code != 200 || p.data()["live"].(float64) != 1 {
		t.Fatalf("pool usage: %s", p.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/reconcile", support, nil), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/reconcile", boss, nil), 202, "")

	// Disconnect keeps the connection on the node (ADR-0028): reconnecting
	// returns it. An admin revocation removes it; then a new connection,
	// revoked by an admin too.
	s.expect(s.do("POST", "/api/v1/vpn/disconnect", cust, map[string]string{"device_id": devID}), 204, "")
	s.expect(s.do("POST", "/api/v1/vpn/disconnect", cust, map[string]string{"device_id": devID}), 204, "")
	if c := s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil); c.data()["status"] != "active" {
		t.Fatalf("connection after disconnect: %s", c.raw)
	}
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID})
	s.expect(r, 200, "")
	if r.data()["id"] != connID {
		t.Fatalf("reconnect after disconnect: %s", r.raw)
	}
	if p := s.do("POST", "/api/v1/admin/peers/"+connID+"/revoke", support, nil); p.code != 200 || p.data()["status"] != "revoking" {
		t.Fatalf("admin revoke: %s", p.raw)
	}
	deadline = time.Now().Add(10 * time.Second)
	for s.do("GET", "/api/v1/vpn/connections/"+connID, cust, nil).data()["status"] != "revoked" {
		if time.Now().After(deadline) {
			t.Fatal("revocation not applied")
		}
		time.Sleep(50 * time.Millisecond)
	}
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID})
	s.expect(r, 201, "")
	second := r.data()["id"].(string)
	if p := s.do("POST", "/api/v1/admin/peers/"+second+"/revoke", support, nil); p.code != 200 || p.data()["status"] != "revoking" {
		t.Fatalf("admin revoke: %s", p.raw)
	}

	// No eligible server: 503 with Retry-After.
	if _, err := s.pool.Exec(context.Background(), `UPDATE vpn_nodes SET admin_state = 'maintenance' WHERE id = $1`, nodeID); err != nil {
		t.Fatal(err)
	}
	r = s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID})
	s.expect(r, 503, "no_server_available")
	if r.header.Get("Retry-After") != "30" {
		t.Fatalf("Retry-After: %v", r.header)
	}
	_, unsub, _ := s.signUp("unsub")
	s.expect(s.do("POST", "/api/v1/vpn/connect", unsub, map[string]string{"device_id": devID}), 403, "subscription_required")
}
