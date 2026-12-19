//go:build e2e

package e2e

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
)

// testAgent is a minimal RouteVPN Agent for end-to-end tests: it keeps the
// Connect stream open and applies peer commands to an in-memory engine.
type testAgent struct {
	client agentv1.AgentServiceClient
	stream grpc.BidiStreamingClient[agentv1.ConnectRequest, agentv1.ConnectResponse]

	mu    sync.Mutex
	peers map[string]uint64
	kinds []string
	// sent is the last definition of each peer (EnsurePeer or Reconcile).
	sent map[string]*agentv1.Peer
}

func (a *testAgent) lastSent(peerID string) *agentv1.Peer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sent[peerID]
}

func (a *testAgent) has(peerID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.peers[peerID]
	return ok
}

func (a *testAgent) serve() {
	for {
		cmd, err := a.stream.Recv()
		if err != nil {
			return
		}
		res := &agentv1.CommandResult{CommandId: cmd.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK}
		a.mu.Lock()
		switch c := cmd.GetCommand().(type) {
		case *agentv1.ConnectResponse_EnsurePeer:
			a.kinds = append(a.kinds, "ensure")
			p := c.EnsurePeer.GetPeer()
			// One IPv4 address, plus one IPv6 address on a dual-stack engine.
			if len(p.GetPublicKey()) != 32 || len(p.GetAllowedIps()) < 1 || len(p.GetAllowedIps()) > 2 {
				res.Status = agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT
				break
			}
			if a.sent != nil {
				a.sent[p.GetPeerId()] = p
			}
			if a.peers[p.GetPeerId()] < p.GetGeneration() {
				a.peers[p.GetPeerId()] = p.GetGeneration()
			}
			res.Result = &agentv1.CommandResult_EnsurePeer{EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: a.peers[p.GetPeerId()]}}
		case *agentv1.ConnectResponse_RevokePeer:
			a.kinds = append(a.kinds, "revoke")
			_, had := a.peers[c.RevokePeer.GetPeerId()]
			delete(a.peers, c.RevokePeer.GetPeerId())
			res.Result = &agentv1.CommandResult_RevokePeer{RevokePeer: &agentv1.RevokePeerResult{Removed: had}}
		case *agentv1.ConnectResponse_Reconcile:
			a.kinds = append(a.kinds, "reconcile")
			r := &agentv1.ReconcileResult{}
			next := map[string]uint64{}
			for _, p := range c.Reconcile.GetDesired() {
				// A reconciliation (the Agent connected, an engine
				// changed, the periodic one) makes a provisioning peer
				// it applied active, so the connection can be active
				// before the peer's EnsurePeer reaches the Agent.
				if a.sent != nil {
					a.sent[p.GetPeerId()] = p
				}
				next[p.GetPeerId()] = p.GetGeneration()
				r.Applied = append(r.Applied, &agentv1.AppliedPeer{PeerId: p.GetPeerId(), Generation: p.GetGeneration()})
			}
			a.peers = next
			res.Result = &agentv1.CommandResult_Reconcile{Reconcile: r}
		}
		a.mu.Unlock()
		if err := a.stream.Send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: res}}); err != nil {
			return
		}
	}
}

// e2eEngineParams are AmneziaWG obfuscation parameters the Core accepts.
var e2eEngineParams = map[string]string{
	"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35",
	"H1": "1015214312", "H2": "1350826210", "H3": "1797442106", "H4": "2045112961",
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestVPNConnectThroughAgent(t *testing.T) {
	access, _ := adminSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	agentClient(t, nil)

	// A node with a pool, enrolled by the test Agent. Its region is unique
	// so other nodes of the stack cannot receive the peer.
	suffix := randomSuffix()
	name, region := "e2e-vpn-"+suffix, "sg-"+suffix
	nodeID := must(t, call(t, "POST", "/api/v1/admin/nodes", access, map[string]any{
		"name": name, "country_code": "SG", "city": "Singapore", "region_code": region,
		"public_host": name + ".example.net", "vpn_port": 51820, "max_peers": 100, "bandwidth_mbps": 1000,
	}), 201, "").data()["id"].(string)
	must(t, call(t, "PUT", "/api/v1/admin/nodes/"+nodeID+"/ip-pool", access, map[string]string{"cidr": "10.77.0.0/24"}), 200, "")
	token := must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enrolment-token", access, nil), 201, "").data()["token"].(string)
	_, cert := enrol(t, ctx, token)
	agent := &testAgent{client: agentClient(t, cert), peers: map[string]uint64{}}
	serverKey := make([]byte, 32)
	_, _ = rand.Read(serverKey)
	vpnBeat := func() *agentv1.HeartbeatRequest {
		hb := heartbeat()
		hb.Capabilities = []string{"peers.v1"}
		hb.Engine = &agentv1.EngineInfo{Kind: "amneziawg", ServerPublicKey: serverKey, ListenPort: 51820,
			Ipv4Subnet: "10.77.0.0/24", Params: e2eEngineParams}
		return hb
	}
	bad := vpnBeat()
	bad.Engine.Params = map[string]string{"Jc": "4", "Jmin": "90", "Jmax": "70", "S1": "15", "S2": "35"}
	if _, err := agent.client.Heartbeat(ctx, bad); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("heartbeat with invalid engine parameters: %v", err)
	}
	if _, err := agent.client.Heartbeat(ctx, vpnBeat()); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	var err error
	if agent.stream, err = agent.client.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	go agent.serve()
	must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enable", access, nil), 200, "")
	node := must(t, call(t, "GET", "/api/v1/admin/nodes/"+nodeID, access, nil), 200, "").data()
	if eng, _ := node["engine"].(map[string]any); eng == nil || eng["kind"] != "amneziawg" || eng["ipv4_subnet"] != "10.77.0.0/24" {
		t.Fatalf("engine not recorded: %v", node)
	}

	// A subscribed customer with a device connects.
	cust, custID := verifiedCustomer(t, "vpn")
	plan := must(t, call(t, "POST", "/api/v1/admin/plans", access, map[string]any{"code": "e2e-vpn-" + randomSuffix(),
		"name": "VPN", "duration_days": 30, "device_limit": 2}), 201, "").data()["id"].(string)
	must(t, call(t, "POST", "/api/v1/admin/subscriptions", access, map[string]string{"user_id": custID, "plan_id": plan}), 201, "")
	devID := must(t, call(t, "POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android",
		"public_key": publicKey(t)}), 201, "").data()["id"].(string)

	// The scheduler only uses nodes with a fresh stream and heartbeat; keep beating.
	stopBeats := make(chan struct{})
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stopBeats:
				return
			case <-tick.C:
				_, _ = agent.client.Heartbeat(ctx, vpnBeat())
			}
		}
	}()
	defer close(stopBeats)

	var conn map[string]any
	waitFor(t, "an eligible server", func() bool {
		r := call(t, "POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID, "region_code": region})
		if r.status == 201 || r.status == 200 {
			conn = r.data()
			return true
		}
		return false
	})
	connID := conn["id"].(string)
	var cfg map[string]any
	waitFor(t, "the connection to become active", func() bool {
		r := must(t, call(t, "GET", "/api/v1/vpn/connections/"+connID, cust, nil), 200, "").data()
		cfg, _ = r["config"].(map[string]any)
		return r["status"] == "active"
	})
	if !agent.has(connID) || cfg["address"] != "10.77.0.2/32" || cfg["endpoint"] != name+".example.net:51820" ||
		strings.Contains(cfg["text"].(string), "PrivateKey") || !strings.Contains(cfg["text"].(string), "Jc = 4") {
		t.Fatalf("connection: agent has peer=%v config=%v", agent.has(connID), cfg)
	}

	// Handshake telemetry from the node makes the session visible.
	if err := agent.stream.Send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{
		Event: &agentv1.Event_PeerHandshakes{PeerHandshakes: &agentv1.PeerHandshakes{Handshakes: []*agentv1.PeerHandshake{
			{PeerId: connID, LatestHandshake: timestamppb.Now(), RxBytes: 1, TxBytes: 2, CounterEpoch: "e2e"}}}}}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a connected session", func() bool {
		list := must(t, call(t, "GET", "/api/v1/vpn/sessions", cust, nil), 200, "").body["data"].([]any)
		return len(list) == 1 && list[0].(map[string]any)["status"] == "connected"
	})

	// Disconnect keeps the peer on the node (ADR-0028): every peer change
	// on a 3x-ui inbound resets all its sessions.
	must(t, call(t, "POST", "/api/v1/vpn/disconnect", cust, map[string]string{"device_id": devID}), 204, "")
	if r := must(t, call(t, "GET", "/api/v1/vpn/connections/"+connID, cust, nil), 200, "").data(); r["status"] != "active" || !agent.has(connID) {
		t.Fatalf("connection after disconnect: %v", r)
	}
	// Revoking it (here by an administrator) removes it from the node.
	must(t, call(t, "POST", "/api/v1/admin/peers/"+connID+"/revoke", access, nil), 200, "")
	waitFor(t, "the peer to be revoked", func() bool {
		r := must(t, call(t, "GET", "/api/v1/vpn/connections/"+connID, cust, nil), 200, "").data()
		return r["status"] == "revoked" && !agent.has(connID)
	})
	sessions := must(t, call(t, "GET", "/api/v1/vpn/sessions", cust, nil), 200, "").body["data"].([]any)
	if sessions[0].(map[string]any)["end_reason"] != "peer_revoked" {
		t.Fatalf("session after revocation: %v", sessions)
	}
	peers := must(t, call(t, "GET", "/api/v1/admin/peers?node_id="+nodeID, access, nil), 200, "").body["data"].([]any)
	if len(peers) != 1 {
		t.Fatalf("admin peers: %v", peers)
	}
	agent.mu.Lock()
	kinds := strings.Join(agent.kinds, ",")
	agent.mu.Unlock()
	if !strings.Contains(kinds, "ensure") || !strings.Contains(kinds, "revoke") {
		t.Fatalf("commands received by the agent: %s", kinds)
	}
}

// TestDualStackEnginesThroughAgent: an Agent with engines.v1 reports a
// dual-stack engine "eu2"; a gold-tier customer is placed on it and gets
// IPv4 and IPv6 addresses and the engine's own port. When the Agent
// reports only an IPv4 "default" engine, "eu2" is withdrawn and the next
// connection is IPv4 only.
func TestDualStackEnginesThroughAgent(t *testing.T) {
	access, _ := adminSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	agentClient(t, nil)

	suffix := randomSuffix()
	name, region := "e2e-ds-"+suffix, "sg-"+suffix
	nodeID := must(t, call(t, "POST", "/api/v1/admin/nodes", access, map[string]any{
		"name": name, "country_code": "SG", "city": "Singapore", "region_code": region,
		"public_host": name + ".example.net", "vpn_port": 51820, "max_peers": 100, "bandwidth_mbps": 1000, "tiers": []string{"gold"},
	}), 201, "").data()["id"].(string)
	pools := "/api/v1/admin/nodes/" + nodeID + "/engines/"
	must(t, call(t, "PUT", pools+"default/ip-pools/ipv4", access, map[string]string{"cidr": "10.78.0.0/24"}), 200, "")
	must(t, call(t, "PUT", pools+"eu2/ip-pools/ipv4", access, map[string]string{"cidr": "10.79.0.0/24"}), 200, "")
	must(t, call(t, "PUT", pools+"eu2/ip-pools/ipv6", access, map[string]string{"cidr": "fd79::/120"}), 200, "")
	token := must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enrolment-token", access, nil), 201, "").data()["token"].(string)
	_, cert := enrol(t, ctx, token)
	agent := &testAgent{client: agentClient(t, cert), peers: map[string]uint64{}, sent: map[string]*agentv1.Peer{}}
	key := func() []byte { k := make([]byte, 32); _, _ = rand.Read(k); return k }
	defKey, eu2Key := key(), key()
	var mu sync.Mutex
	engines := []*agentv1.EngineInfo{{EngineId: "eu2", Kind: "amneziawg", ServerPublicKey: eu2Key, ListenPort: 51830,
		Ipv4Subnet: "10.79.0.0/24", Ipv6Subnet: "fd79::/120", Params: e2eEngineParams}}
	beat := func() *agentv1.HeartbeatRequest {
		hb := heartbeat()
		hb.Capabilities = []string{"peers.v1", "engines.v1"}
		mu.Lock()
		hb.Engines = engines
		mu.Unlock()
		return hb
	}
	// Without engines.v1 a list is refused.
	noCap := beat()
	noCap.Capabilities = []string{"peers.v1"}
	if _, err := agent.client.Heartbeat(ctx, noCap); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("engines without the capability: %v", err)
	}
	if _, err := agent.client.Heartbeat(ctx, beat()); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	var err error
	if agent.stream, err = agent.client.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	go agent.serve()
	must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enable", access, nil), 200, "")
	stopBeats := make(chan struct{})
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stopBeats:
				return
			case <-tick.C:
				_, _ = agent.client.Heartbeat(ctx, beat())
			}
		}
	}()
	defer close(stopBeats)

	// A gold-tier customer with two devices.
	cust, custID := verifiedCustomer(t, "ds")
	plan := must(t, call(t, "POST", "/api/v1/admin/plans", access, map[string]any{"code": "e2e-gold-" + randomSuffix(),
		"name": "Gold", "duration_days": 30, "device_limit": 2, "tier": "gold"}), 201, "").data()["id"].(string)
	must(t, call(t, "POST", "/api/v1/admin/subscriptions", access, map[string]string{"user_id": custID, "plan_id": plan}), 201, "")
	device := func() string {
		return must(t, call(t, "POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android",
			"public_key": publicKey(t)}), 201, "").data()["id"].(string)
	}
	connect := func(devID string) (string, map[string]any, map[string]any) {
		var conn map[string]any
		waitFor(t, "an eligible server", func() bool {
			r := call(t, "POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": devID, "region_code": region})
			conn = r.data()
			return r.status == 201 || r.status == 200
		})
		id := conn["id"].(string)
		var view map[string]any
		waitFor(t, "the connection to become active", func() bool {
			view = must(t, call(t, "GET", "/api/v1/vpn/connections/"+id, cust, nil), 200, "").data()
			return view["status"] == "active"
		})
		cfg, _ := view["config"].(map[string]any)
		return id, view, cfg
	}

	dev1 := device()
	c1, v1, cfg1 := connect(dev1)
	sent := agent.lastSent(c1)
	if v1["address"] != "10.79.0.2/32" || v1["address_v6"] != "fd79::2/128" || cfg1["address"] != "10.79.0.2/32, fd79::2/128" ||
		cfg1["endpoint"] != name+".example.net:51830" || sent == nil || sent.GetEngineId() != "eu2" ||
		strings.Join(sent.GetAllowedIps(), ",") != "10.79.0.2/32,fd79::2/128" {
		t.Fatalf("dual-stack connection: %v %v sent=%v", v1, cfg1, sent)
	}

	// The Agent now reports only an IPv4 "default" engine: "eu2" is
	// withdrawn and gets no new peers.
	mu.Lock()
	engines = []*agentv1.EngineInfo{{EngineId: "default", Kind: "amneziawg", ServerPublicKey: defKey, ListenPort: 51820,
		Ipv4Subnet: "10.78.0.0/24", Params: e2eEngineParams}}
	mu.Unlock()
	if _, err := agent.client.Heartbeat(ctx, beat()); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	node := must(t, call(t, "GET", "/api/v1/admin/nodes/"+nodeID, access, nil), 200, "").data()
	var withdrawn bool
	for _, e := range node["engines"].([]any) {
		e := e.(map[string]any)
		if e["engine_id"] == "eu2" && e["withdrawn_at"] != nil {
			withdrawn = true
		}
	}
	if !withdrawn || node["engine"] == nil {
		t.Fatalf("engines after withdrawal: %v", node["engines"])
	}
	dev2 := device()
	c2, v2, cfg2 := connect(dev2)
	if v2["address"] != "10.78.0.2/32" || v2["address_v6"] != nil || cfg2["endpoint"] != name+".example.net:51820" ||
		agent.lastSent(c2).GetEngineId() != "" {
		t.Fatalf("IPv4 connection on the default engine: %v %v", v2, cfg2)
	}

	for _, c := range []string{c1, c2} {
		must(t, call(t, "POST", "/api/v1/admin/peers/"+c+"/revoke", access, nil), 200, "")
	}
	waitFor(t, "both peers to be revoked", func() bool { return !agent.has(c1) && !agent.has(c2) })
}
