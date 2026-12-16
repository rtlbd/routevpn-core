package nodeprobe

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"github.com/google/uuid"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/nodes"
)

// params are AmneziaWG obfuscation parameters as a node reports them,
// including a header range and the AmneziaWG 2.0 paddings.
var params = []nodes.EngineParam{
	{Key: "Jc", Value: "4"}, {Key: "Jmin", Value: "40"}, {Key: "Jmax", Value: "70"},
	{Key: "S1", Value: "20"}, {Key: "S2", Value: "30"}, {Key: "S3", Value: "11"}, {Key: "S4", Value: "7"},
	{Key: "H1", Value: "1000-1999"}, {Key: "H2", Value: "2000"}, {Key: "H3", Value: "3000"}, {Key: "H4", Value: "4000"},
}

// fakeNode is a node: a userspace AmneziaWG device listening on loopback,
// an HTTP server inside its tunnel, and an Agent that adds and removes the
// device's peers on command. Like the real Agent, it changes nothing for a
// peer it holds already; changes counts what it changed (each change of a
// real 3x-ui inbound resets its sessions, ADR-0028).
type fakeNode struct {
	t        *testing.T
	dev      *device.Device
	port     int
	pub      []byte
	refuse   bool
	mu       sync.Mutex
	peers    map[string]bool
	changes  int
	ensured  []string
	revoked  []string
	failNext error
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func newFakeNode(t *testing.T, serverParams []nodes.EngineParam) *fakeNode {
	t.Helper()
	return newFakeNodeServing(t, serverParams, 0, true)
}

// newFakeNodeServing is a node whose HTTP server inside the tunnel starts
// after serveAfter, or never: until then a connection through the tunnel
// is refused, as on a 3x-ui node until Xray carries the new inbound.
func newFakeNodeServing(t *testing.T, serverParams []nodes.EngineParam, serveAfter time.Duration, serve bool) *fakeNode {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tunDev, tnet, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("10.64.0.1")}, nil, 1280)
	if err != nil {
		t.Fatal(err)
	}
	dev := device.NewDevice(tunDev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(dev.Close)
	port := freeUDPPort(t)
	var b strings.Builder
	fmt.Fprintf(&b, "private_key=%s\nlisten_port=%d\n", hex.EncodeToString(key.Bytes()), port)
	for _, p := range serverParams {
		k, v := uapiParam(p)
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	if err := dev.IpcSet(b.String()); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}
	t.Cleanup(func() { _ = srv.Close() })
	addr := netip.MustParseAddrPort("10.64.0.1:80")
	switch {
	case !serve:
	case serveAfter == 0:
		ln, err := tnet.ListenTCPAddrPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = srv.Serve(ln) }()
	default:
		// A late listener may find the test over and the tunnel closed;
		// the test checks the probe's result, not this.
		timer := time.AfterFunc(serveAfter, func() {
			if ln, err := tnet.ListenTCPAddrPort(addr); err == nil {
				_ = srv.Serve(ln)
			}
		})
		t.Cleanup(func() { timer.Stop() })
	}
	return &fakeNode{t: t, dev: dev, port: port, pub: key.PublicKey().Bytes(), peers: map[string]bool{}}
}

func (n *fakeNode) Execute(_ context.Context, _ uuid.UUID, _ string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.failNext; err != nil {
		n.failNext = nil
		return nil, err
	}
	ok := &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_OK}
	switch c := msg.GetCommand().(type) {
	case *agentv1.ConnectResponse_EnsurePeer:
		p := c.EnsurePeer.GetPeer()
		n.ensured = append(n.ensured, p.GetPeerId())
		if n.refuse {
			return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION, Message: "the panel is not safe"}, nil
		}
		if n.peers[p.GetPeerId()] {
			break
		}
		cfg := fmt.Sprintf("public_key=%s\n", hex.EncodeToString(p.GetPublicKey()))
		for _, a := range p.GetAllowedIps() {
			cfg += "allowed_ip=" + a + "\n"
		}
		if err := n.dev.IpcSet(cfg); err != nil {
			n.t.Errorf("node: add peer: %v", err)
		}
		n.peers[p.GetPeerId()] = true
		n.changes++
	case *agentv1.ConnectResponse_RevokePeer:
		n.revoked = append(n.revoked, c.RevokePeer.GetPeerId())
		if err := n.dev.IpcSet("replace_peers=true\n"); err != nil {
			n.t.Errorf("node: remove peers: %v", err)
		}
		if n.peers[c.RevokePeer.GetPeerId()] {
			delete(n.peers, c.RevokePeer.GetPeerId())
			n.changes++
		}
	}
	return ok, nil
}

func (n *fakeNode) target() Target { return n.targetWith(params) }

// targetWith is the node as the Core knows it, with the given parameters,
// and a new probe peer.
func (n *fakeNode) targetWith(ps []nodes.EngineParam) Target {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		n.t.Fatal(err)
	}
	return Target{NodeID: uuid.New(), Host: "127.0.0.1", Port: n.port, Address: netip.MustParseAddr("10.64.255.254"),
		Engine: &nodes.Engine{ID: nodes.DefaultEngineID, Kind: nodes.EngineAmneziaWG, ServerPublicKey: n.pub,
			ListenPort: n.port, IPv4Subnet: netip.MustParsePrefix("10.64.0.0/16"), Params: ps},
		Peer: Peer{ID: uuid.New(), Key: key}}
}

// params31 is an AmneziaWG 3.1 set shaped like the one 3x-ui v3.12.0
// generates: every padding at least 12, a header protection key (random,
// so that no key is checked in), padding and timing ranges, both switches.
func params31(t *testing.T) []nodes.EngineParam {
	t.Helper()
	hpk := make([]byte, 32)
	if _, err := rand.Read(hpk); err != nil {
		t.Fatal(err)
	}
	return []nodes.EngineParam{
		{Key: "Jc", Value: "4"}, {Key: "Jmin", Value: "50"}, {Key: "Jmax", Value: "180"},
		{Key: "S1", Value: "40"}, {Key: "S2", Value: "77"}, {Key: "S3", Value: "30"}, {Key: "S4", Value: "16"},
		{Key: "H1", Value: "123456789"}, {Key: "H2", Value: "623456789"}, {Key: "H3", Value: "1123456789"}, {Key: "H4", Value: "1623456789"},
		{Key: "I1", Value: "<r 64>"},
		{Key: "HeaderProtectionKey", Value: base64.StdEncoding.EncodeToString(hpk)},
		{Key: "ContentPaddingAddition", Value: "12-40"},
		{Key: "RekeyAfterTime", Value: "110-130"}, {Key: "RekeyTimeout", Value: "4-6"},
		{Key: "RejectAfterTime", Value: "170-220"}, {Key: "KeepaliveTimeout", Value: "9-14"},
		{Key: "MaxHandshakeAttempts", Value: "18-30"},
		{Key: "RandomTrailers", Value: "on"}, {Key: "DisableCookies", Value: "on"},
	}
}

func TestProbeConnectsThroughARealTunnel(t *testing.T) {
	n := newFakeNode(t, params)
	p := &Prober{Commands: n, URL: "http://10.64.0.1/check", HandshakeTimeout: 15 * time.Second, TrafficTimeout: 10 * time.Second}
	target := n.target()
	res := p.Run(t.Context(), target)
	if !res.OK || res.Stage != StageDone || res.HTTPStatus != http.StatusNoContent || res.Error != "" || !res.PeerApplied {
		t.Fatalf("probe: %+v", res)
	}
	// The peer stays (ADR-0039): the next probe finds it and changes
	// nothing on the node, so it resets no customer's session.
	res = p.Run(t.Context(), target)
	if !res.OK || res.Stage != StageDone || !res.PeerApplied {
		t.Fatalf("second probe: %+v", res)
	}
	if len(n.ensured) != 2 || len(n.revoked) != 0 || n.changes != 1 || !n.peers[target.Peer.ID.String()] {
		t.Fatalf("the probe peer was not added once and kept: ensured %v revoked %v changes %d", n.ensured, n.revoked, n.changes)
	}
}

func TestProbeConnectsWithAmneziaWG31Params(t *testing.T) {
	// The 3.1 fields reach the device in its own form (hex key, booleans)
	// and a real handshake and request complete with them.
	ps := params31(t)
	n := newFakeNode(t, ps)
	p := &Prober{Commands: n, URL: "http://10.64.0.1/check", HandshakeTimeout: 15 * time.Second, TrafficTimeout: 10 * time.Second}
	res := p.Run(t.Context(), n.targetWith(ps))
	if !res.OK || res.Stage != StageDone || res.HTTPStatus != http.StatusNoContent {
		t.Fatalf("probe: %+v", res)
	}
}

func TestProbeFailsOnAnotherHeaderProtectionKey(t *testing.T) {
	// Clients with another header protection key than the node's never
	// complete a handshake.
	server := params31(t)
	client := append([]nodes.EngineParam(nil), server...)
	for i, p := range params31(t) {
		if p.Key == "HeaderProtectionKey" {
			client[i] = p
		}
	}
	n := newFakeNode(t, server)
	p := &Prober{Commands: n, URL: "http://10.64.0.1/", HandshakeTimeout: 3 * time.Second}
	res := p.Run(t.Context(), n.targetWith(client))
	if res.OK || res.Stage != StageHandshake || !strings.Contains(res.Error, "no handshake") {
		t.Fatalf("probe: %+v", res)
	}
}

func TestProbeFailsOnMismatchedObfuscation(t *testing.T) {
	// The node uses other headers than the Core hands to clients: the
	// handshake never completes, as it would for a real customer.
	other := append([]nodes.EngineParam(nil), params...)
	other[7] = nodes.EngineParam{Key: "H1", Value: "5000"}
	n := newFakeNode(t, other)
	p := &Prober{Commands: n, URL: "http://10.64.0.1/", HandshakeTimeout: 3 * time.Second}
	res := p.Run(t.Context(), n.target())
	if res.OK || res.Stage != StageHandshake || !strings.Contains(res.Error, "no handshake") {
		t.Fatalf("probe: %+v", res)
	}
	if len(n.revoked) != 0 || len(n.peers) != 1 {
		t.Fatalf("the probe peer was not kept after the failure: revoked %v", n.revoked)
	}
}

func TestProbeReportsAgentFailures(t *testing.T) {
	n := newFakeNode(t, params)
	n.refuse = true
	p := &Prober{Commands: n, URL: "http://10.64.0.1/"}
	res := p.Run(t.Context(), n.target())
	if res.OK || res.Stage != StageAddPeer || !strings.Contains(res.Error, "(failed_precondition): the panel is not safe") || res.PeerApplied {
		t.Fatalf("refused: %+v", res)
	}
	if len(n.revoked) != 0 {
		t.Fatalf("a refused probe peer was removed: %v", n.revoked)
	}

	n.refuse = false
	n.failNext = errors.New("provisioning: the node's Agent is not connected")
	res = p.Run(t.Context(), n.target())
	if res.OK || res.Stage != StageAddPeer || !strings.Contains(res.Error, "not connected") {
		t.Fatalf("offline: %+v", res)
	}
}

func TestProbePreparationChecks(t *testing.T) {
	n := newFakeNode(t, params)
	p := &Prober{Commands: n, URL: "http://10.64.0.1/"}
	for name, mutate := range map[string]func(*Target, *Prober){
		"no engine":         func(t *Target, _ *Prober) { t.Engine = nil },
		"no peer":           func(t *Target, _ *Prober) { t.Peer = Peer{} },
		"address outside":   func(t *Target, _ *Prober) { t.Address = netip.MustParseAddr("10.65.0.9") },
		"bad url":           func(_ *Target, p *Prober) { p.URL = "ftp://x" },
		"unresolvable host": func(t *Target, _ *Prober) { t.Host = "node.invalid" },
	} {
		tg, pr := n.target(), *p
		mutate(&tg, &pr)
		res := pr.Run(t.Context(), tg)
		if res.OK || res.Stage != StagePrepare || res.Error == "" {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if len(n.ensured) != 0 {
		t.Fatalf("a peer was added despite failed preparation: %v", n.ensured)
	}
}

func TestUAPIConfig(t *testing.T) {
	key, _ := ecdh.X25519().GenerateKey(rand.Reader)
	pub, _ := base64.StdEncoding.DecodeString("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	got := uapiConfig(key, &nodes.Engine{ServerPublicKey: pub, Params: params[:2]}, netip.MustParseAddrPort("203.0.113.7:51820"))
	for _, want := range []string{"jc=4\n", "jmin=40\n", "public_key=000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f\n",
		"endpoint=203.0.113.7:51820\n", "allowed_ip=0.0.0.0/0\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	ps := params31(t)
	got = uapiConfig(key, &nodes.Engine{ServerPublicKey: pub, Params: ps}, netip.MustParseAddrPort("203.0.113.7:51820"))
	hpk, _ := base64.StdEncoding.DecodeString(ps[12].Value)
	for _, want := range []string{"header_protection_key=" + hex.EncodeToString(hpk) + "\n", "content_padding_addition=12-40\n",
		"rekey_after_time=110-130\n", "rekey_timeout=4-6\n", "reject_after_time=170-220\n", "keepalive_timeout=9-14\n",
		"max_handshake_attempts=18-30\n", "random_trailers=true\n", "disable_cookies=true\n", "i1=<r 64>\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if !handshakeDone("public_key=x\nlast_handshake_time_sec=1700000000\n") || handshakeDone("last_handshake_time_sec=0\n") {
		t.Error("handshakeDone")
	}
}

// A node's tunnel can answer before its data path does: 3x-ui starts
// carrying a new AmneziaWG inbound's traffic only once it has restarted
// Xray. The probe keeps asking until the traffic timeout.
func TestProbeWaitsForTheDataPath(t *testing.T) {
	n := newFakeNodeServing(t, params, 3*time.Second, true)
	p := &Prober{Commands: n, URL: "http://10.64.0.1/check", HandshakeTimeout: 15 * time.Second, TrafficTimeout: 20 * time.Second}
	r := p.Run(context.Background(), n.target())
	if !r.OK || r.Stage != StageDone || r.HTTPStatus != http.StatusNoContent {
		t.Fatalf("result: %+v", r)
	}
}

// A data path that never starts fails the traffic stage at its timeout,
// with the last refusal and the number of attempts.
func TestProbeTrafficTimesOut(t *testing.T) {
	n := newFakeNodeServing(t, params, 0, false)
	p := &Prober{Commands: n, URL: "http://10.64.0.1/check", HandshakeTimeout: 15 * time.Second, TrafficTimeout: 3 * time.Second}
	started := time.Now()
	r := p.Run(context.Background(), n.target())
	if r.OK || r.Stage != StageTraffic {
		t.Fatalf("result: %+v", r)
	}
	if !strings.Contains(r.Error, "no answer within 3s (") || !strings.Contains(r.Error, "attempts)") || !strings.Contains(r.Error, "refused") {
		t.Fatalf("error: %q", r.Error)
	}
	if d := time.Since(started); d < 3*time.Second {
		t.Fatalf("gave up after %s, before the traffic timeout", d)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.revoked) != 0 || len(n.peers) != 1 {
		t.Fatalf("the probe peer was not kept: revoked %v", n.revoked)
	}
}
