package nodes_test

import (
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

var supernet = netip.MustParsePrefix("10.64.0.0/10")

func setupFields(name string) nodes.Fields {
	return nodes.Fields{Name: ptr(name), CountryCode: ptr("de"), City: ptr("Frankfurt"), RegionCode: ptr("EU"),
		PublicHost: ptr(name + ".example.net")}
}

func (f *fixture) setup(name string, autoEnable bool) *nodes.SetupResult {
	f.t.Helper()
	r, err := f.svc.Setup(f.ctx, f.boss, setupFields(name), nodes.SetupOptions{Supernet: supernet, AutoEnable: autoEnable})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// online enrols a node and reports a healthy Agent with its inbound on
// the node's pool over a fresh command stream.
func (f *fixture) online(r *nodes.SetupResult) {
	f.t.Helper()
	e, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: r.Token.Token, CSR: csr(f.t, newKey(f.t)), AgentVersion: "1.2.0"})
	if err != nil {
		f.t.Fatal(err)
	}
	id := f.identity(e.Cert.Cert)
	key := make([]byte, 32)
	key[0] = 9
	in := okBeat()
	in.Capabilities = append(in.Capabilities, "peers.v1")
	in.Engine = &nodes.EngineReport{Kind: nodes.EngineAmneziaWG, ServerPublicKey: key, ListenPort: 51820,
		IPv4Subnet: r.Pool.Prefix.String(), Params: map[string]string{"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35"}}
	if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET stream_gateway = 'gw-1', stream_seen_at = now() WHERE node_id = $1`,
		r.Node.ID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) targets() map[uuid.UUID]*nodes.ProbeTarget {
	f.t.Helper()
	return f.targetsEvery(0)
}

// targetsEvery is targets with the routine probe of enabled nodes on.
func (f *fixture) targetsEvery(every time.Duration) map[uuid.UUID]*nodes.ProbeTarget {
	f.t.Helper()
	ts, err := f.svc.ProbeTargets(f.ctx, 10, provisioning.StreamFreshness, every)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[uuid.UUID]*nodes.ProbeTarget{}
	for _, t := range ts {
		out[t.NodeID] = t
	}
	return out
}

func TestSetupChoosesPoolAndIssuesToken(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.Setup(f.ctx, f.support, setupFields("de-1"), nodes.SetupOptions{}); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support: %v", err)
	}
	if _, err := f.svc.Setup(f.ctx, f.boss, nodes.Fields{Name: ptr("x")}, nodes.SetupOptions{}); err == nil {
		t.Fatal("invalid fields were accepted")
	}

	// UDP 443 (the HTTP/3 port) passes networks that block unknown UDP ports.
	if nodes.DefaultVPNPort != 443 {
		t.Fatalf("default VPN port: %d", nodes.DefaultVPNPort)
	}
	a := f.setup("de-1", true)
	n := a.Node
	if n.VPNPort != nodes.DefaultVPNPort || n.MaxPeers != nodes.DefaultMaxPeers || n.BandwidthMbps != nodes.DefaultBandwidthMbps ||
		!n.AutoEnable || n.AdminState != nodes.StateDisabled || n.EnrolmentStatus == nodes.EnrolmentEnrolled {
		t.Fatalf("node: %+v", n)
	}
	if a.Pool.Prefix.String() != "10.64.0.0/16" || a.Pool.Family != 4 || a.Pool.EngineID != nodes.DefaultEngineID {
		t.Fatalf("pool: %+v", a.Pool)
	}
	if a.Token == nil || a.Token.NodeID != n.ID || !a.Token.ExpiresAt.After(time.Now()) {
		t.Fatalf("token: %+v", a.Token)
	}
	if got := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_created' AND metadata->>'ipv4_pool' = '10.64.0.0/16'`); got != 1 {
		t.Fatalf("created audit events: %d", got)
	}

	// The next node gets the next free block; a pool set by hand inside
	// the supernet is skipped.
	manual := f.node("de-manual")
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		_, _, err := ipam.Set(f.ctx, tx, manual.ID, nodes.DefaultEngineID, netip.MustParsePrefix("10.65.3.0/24"), f.boss.UserID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if b := f.setup("de-2", false); b.Pool.Prefix.String() != "10.66.0.0/16" || b.Node.AutoEnable {
		t.Fatalf("second setup: %v auto %v", b.Pool.Prefix, b.Node.AutoEnable)
	}

	// Concurrent setups never share a block.
	var wg sync.WaitGroup
	got := make([]string, 6)
	for i := range got {
		wg.Go(func() {
			r, err := f.svc.Setup(f.ctx, f.boss, setupFields("par-"+string(rune('a'+i))), nodes.SetupOptions{Supernet: supernet})
			if err != nil {
				t.Error(err)
				return
			}
			got[i] = r.Pool.Prefix.String()
		})
	}
	wg.Wait()
	seen := map[string]bool{"10.64.0.0/16": true, "10.65.0.0/16": true, "10.66.0.0/16": true}
	for _, p := range got {
		if seen[p] {
			t.Fatalf("block %s given twice: %v", p, got)
		}
		seen[p] = true
	}
}

func TestInstallTargetAndSetupToken(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", true)

	tg, err := f.svc.InstallTarget(f.ctx, a.Token.Token)
	if err != nil {
		t.Fatal(err)
	}
	if tg.NodeID != a.Node.ID || tg.VPNPort != nodes.DefaultVPNPort || tg.Subnet != a.Pool.Prefix || tg.Kind != nodes.SetupStandard || tg.Name != "de-1" {
		t.Fatalf("target: %+v", tg)
	}
	// Looking the token up does not use it.
	if _, err := f.svc.InstallTarget(f.ctx, a.Token.Token); err != nil {
		t.Fatalf("second lookup: %v", err)
	}
	// A well-formed token with its last character changed. The token is
	// random, so pick a replacement that differs from the real last
	// character (a fixed "A" matched it once in 64 runs).
	tok := a.Token.Token
	last := "A"
	if strings.HasSuffix(tok, last) {
		last = "B"
	}
	for _, bad := range []string{"", "rvn_enrol_", tok[:len(tok)-1] + last, "x" + tok} {
		if _, err := f.svc.InstallTarget(f.ctx, bad); !errors.Is(err, nodes.ErrInvalidSetupToken) {
			t.Fatalf("token %q: %v", bad, err)
		}
	}

	// A new setup command revokes the old token.
	if _, err := f.svc.SetupToken(f.ctx, f.support, a.Node.ID, nil); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support: %v", err)
	}
	again, err := f.svc.SetupToken(f.ctx, f.boss, a.Node.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Pool.Prefix != a.Pool.Prefix || again.Token.Token == a.Token.Token {
		t.Fatalf("setup token: %+v", again)
	}
	if _, err := f.svc.InstallTarget(f.ctx, a.Token.Token); !errors.Is(err, nodes.ErrInvalidSetupToken) {
		t.Fatalf("revoked token: %v", err)
	}

	// Enrolling uses the token.
	f.online(again)
	if _, err := f.svc.InstallTarget(f.ctx, again.Token.Token); !errors.Is(err, nodes.ErrInvalidSetupToken) {
		t.Fatalf("used token: %v", err)
	}

	// A node without a pool cannot get a setup command.
	plain := f.node("plain")
	if _, err := f.svc.SetupToken(f.ctx, f.boss, plain.ID, nil); !errors.Is(err, ipam.ErrNoPool) {
		t.Fatalf("setup token without pool: %v", err)
	}
	if _, err := f.svc.InstallTarget(f.ctx, f.token(plain.ID)); !errors.Is(err, ipam.ErrNoPool) {
		t.Fatalf("install target without pool: %v", err)
	}
}

func TestProbeAutoEnable(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", true)
	manual := f.setup("de-2", false)
	if len(f.targets()) != 0 {
		t.Fatal("nodes that are not enrolled are due for a probe")
	}
	f.online(a)
	f.online(manual)

	ts := f.targets()
	tg := ts[a.Node.ID]
	if len(ts) != 1 || tg == nil || !tg.AutoEnable || tg.Requested || tg.Pool4 != a.Pool.Prefix || tg.Pool6.IsValid() ||
		tg.Engine == nil || tg.Engine.IPv4Subnet != a.Pool.Prefix || tg.ProbeAddressTaken || tg.VPNPort != nodes.DefaultVPNPort {
		t.Fatalf("targets: %+v", ts)
	}

	// A stale command stream: the node is not probed.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET stream_seen_at = now() - interval '1 hour' WHERE node_id = $1`, a.Node.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.targets()) != 0 {
		t.Fatal("a node without a command stream is due")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET stream_seen_at = now() WHERE node_id = $1`, a.Node.ID); err != nil {
		t.Fatal(err)
	}

	// A failure is recorded and retried later.
	started := time.Now()
	enabled, err := f.svc.RecordProbe(f.ctx, a.Node.ID, nodes.ProbeOutcome{StartedAt: started, Stage: "handshake",
		Error: "no handshake within 30s", Duration: 30 * time.Second})
	if err != nil || enabled {
		t.Fatalf("failed probe: %v %v", enabled, err)
	}
	n, err := f.svc.AdminGet(f.ctx, f.boss, a.Node.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := n.Status.Probe
	if n.AdminState != nodes.StateDisabled || !n.AutoEnable || p.Failures != 1 || p.Last == nil || p.Last.OK || p.Last.Stage != "handshake" ||
		p.Last.Error == nil || *p.Last.Error != "no handshake within 30s" || p.Last.Duration != 30*time.Second ||
		p.NextAt == nil || p.NextAt.Before(started.Add(nodes.ProbeRetryMin-time.Second)) {
		t.Fatalf("after failure: %+v %+v", n, p.Last)
	}
	if len(f.targets()) != 0 {
		t.Fatal("due again before the retry delay")
	}
	if _, err := f.svc.RecordProbe(f.ctx, a.Node.ID, nodes.ProbeOutcome{StartedAt: time.Now(), Stage: "traffic", Error: "x"}); err != nil {
		t.Fatal(err)
	}
	if n, _ = f.svc.AdminGet(f.ctx, f.boss, a.Node.ID); n.Status.Probe.Failures != 2 ||
		n.Status.Probe.NextAt.Before(time.Now().Add(2*nodes.ProbeRetryMin-time.Second)) {
		t.Fatalf("second failure: %+v", n.Status.Probe)
	}

	// Success enables the node, as the system, once.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET probe_next_at = now() WHERE node_id = $1`, a.Node.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.targets()) != 1 {
		t.Fatal("not due after the retry delay")
	}
	enabled, err = f.svc.RecordProbe(f.ctx, a.Node.ID, nodes.ProbeOutcome{StartedAt: time.Now(), OK: true, Stage: "done", Duration: 1500 * time.Millisecond})
	if err != nil || !enabled {
		t.Fatalf("successful probe: %v %v", enabled, err)
	}
	n, _ = f.svc.AdminGet(f.ctx, f.boss, a.Node.ID)
	p = n.Status.Probe
	if n.AdminState != nodes.StateEnabled || n.AutoEnable || p.Failures != 0 || p.NextAt != nil || p.Last == nil || !p.Last.OK ||
		p.Last.Error != nil || p.Last.Stage != "done" {
		t.Fatalf("after success: %+v %+v", n, p)
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'system.node_auto_enabled' AND actor_type = 'system' AND target_id = $1`,
		a.Node.ID.String()) != 1 {
		t.Fatal("no system audit event")
	}
	if len(f.targets()) != 0 {
		t.Fatal("an enabled node is still due")
	}
	if enabled, err := f.svc.RecordProbe(f.ctx, a.Node.ID, nodes.ProbeOutcome{StartedAt: time.Now(), OK: true, Stage: "done"}); err != nil || enabled {
		t.Fatalf("second success: %v %v", enabled, err)
	}
	if metric(t, f.reg, "routevpn_node_events_total", map[string]string{"event": "auto_enabled"}) != 1 ||
		metric(t, f.reg, "routevpn_node_events_total", map[string]string{"event": "probe_failed"}) != 2 {
		t.Fatal("metrics")
	}
}

func TestRequestProbe(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", false)
	if _, err := f.svc.RequestProbe(f.ctx, f.boss, a.Node.ID); !errors.Is(err, nodes.ErrNotEnrolled) {
		t.Fatalf("not enrolled: %v", err)
	}
	f.online(a)
	if _, err := f.svc.RequestProbe(f.ctx, f.support, a.Node.ID); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support: %v", err)
	}
	before := time.Now().Add(-time.Second)
	n, err := f.svc.RequestProbe(f.ctx, f.boss, a.Node.ID)
	if err != nil || n.Status.Probe.RequestedAt == nil {
		t.Fatalf("request: %+v %v", n, err)
	}
	if tg := f.targets()[a.Node.ID]; tg == nil || !tg.Requested || tg.AutoEnable {
		t.Fatalf("target: %+v", tg)
	}
	// A probe that started before the request leaves it pending.
	if _, err := f.svc.RecordProbe(f.ctx, a.Node.ID, nodes.ProbeOutcome{StartedAt: before, OK: true, Stage: "done"}); err != nil {
		t.Fatal(err)
	}
	if n, _ = f.svc.AdminGet(f.ctx, f.boss, a.Node.ID); n.Status.Probe.RequestedAt == nil {
		t.Fatal("an earlier probe answered the request")
	}
	enabled, err := f.svc.RecordProbe(f.ctx, a.Node.ID, nodes.ProbeOutcome{StartedAt: time.Now(), Stage: "add_peer", Error: "agent offline"})
	if err != nil || enabled {
		t.Fatal(enabled, err)
	}
	n, _ = f.svc.AdminGet(f.ctx, f.boss, a.Node.ID)
	if n.Status.Probe.RequestedAt != nil || n.Status.Probe.NextAt != nil || n.AdminState != nodes.StateDisabled {
		t.Fatalf("after the requested probe: %+v", n.Status.Probe)
	}
	if len(f.targets()) != 0 {
		t.Fatal("a node with neither a request nor auto-enable is due")
	}
}

func TestEnablingByHandCancelsAutoEnable(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", true)
	f.online(a)
	// Disabling the waiting node by hand keeps it disabled for good.
	n, err := f.svc.SetAdminState(f.ctx, f.boss, a.Node.ID, nodes.StateDisabled, ptr("maintenance"))
	if err != nil || n.AutoEnable || n.AdminState != nodes.StateDisabled {
		t.Fatalf("disable: %+v %v", n, err)
	}
	if len(f.targets()) != 0 {
		t.Fatal("still due after auto-enable was cancelled")
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_state_changed' AND metadata->>'auto_enable_cancelled' = 'true'`) != 1 {
		t.Fatal("cancellation not audited")
	}
}

// The probe address of a pool is never given to a peer.
func TestSetupPoolReservesProbeAddress(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", true)
	if probe := a.Pool.ProbeAddress(); probe.String() != "10.64.255.254" {
		t.Fatalf("probe address %v", probe)
	}
	if ipam.PoolSize(a.Pool.Prefix) != 1<<16-4 {
		t.Fatalf("size %d", ipam.PoolSize(a.Pool.Prefix))
	}
}

// The routine probe: an enabled, healthy node is probed every so often; a
// failure is retried sooner, and two in a row mark its tunnel as failing
// (counted, and published for the alert) without disabling the node.
func TestRoutineProbeOfEnabledNodes(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", false)
	f.online(a)
	id := a.Node.ID
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, id, nodes.StateEnabled, nil); err != nil {
		t.Fatal(err)
	}
	every := 30 * time.Minute
	if _, ok := f.targets()[id]; ok {
		t.Fatal("an enabled node was chosen with the routine probe off")
	}
	// Without its permanent probe peer (ADR-0039) the node is not probed
	// routinely: adding the peer would reset its customers' sessions.
	if _, ok := f.targetsEvery(every)[id]; ok {
		t.Fatal("a node without its probe peer was chosen for the routine probe")
	}
	installed := func() bool {
		t.Helper()
		n, err := f.svc.AdminGet(f.ctx, f.boss, id)
		if err != nil {
			t.Fatal(err)
		}
		return n.Status.Probe.PeerInstalled
	}
	// A peer for another address (an earlier pool) does not count.
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_probe_peers (id, node_id, engine_id, public_key, private_key_sealed, address, installed_at)
		SELECT gen_random_uuid(), node_id, 'default', decode(repeat('ab', 32), 'hex'), decode(repeat('cd', 60), 'hex'),
		       set_masklen(broadcast(cidr) - 2, 32), now()
		FROM ip_pools WHERE node_id = $1 AND engine_id = 'default' AND family = 4`, id); err != nil {
		t.Fatal(err)
	}
	if installed() {
		t.Fatal("a probe peer for another address counts as installed")
	}
	if _, ok := f.targetsEvery(every)[id]; ok {
		t.Fatal("a node with a probe peer for another address was chosen for the routine probe")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_probe_peers pp SET address = set_masklen(broadcast(p.cidr) - 1, 32)
		FROM ip_pools p WHERE p.node_id = pp.node_id AND p.engine_id = 'default' AND p.family = 4 AND pp.node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if !installed() {
		t.Fatal("the probe peer is not reported as installed")
	}
	tg, ok := f.targetsEvery(every)[id]
	if !ok || !tg.Routine || tg.Requested || tg.Engine == nil {
		t.Fatalf("never probed: %+v", tg)
	}

	// Probed now: not due again until the interval has passed.
	if _, err := f.svc.RecordProbe(f.ctx, id, nodes.ProbeOutcome{StartedAt: time.Now(), OK: true, Stage: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.targetsEvery(every)[id]; ok {
		t.Fatal("probed again at once")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET last_probe_at = now() - interval '31 minutes' WHERE node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.targetsEvery(every)[id]; !ok {
		t.Fatal("not probed after the interval")
	}

	failing := func() (bool, float64) {
		t.Helper()
		n, err := f.svc.AdminGet(f.ctx, f.boss, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Sweep(f.ctx); err != nil {
			t.Fatal(err)
		}
		return n.TunnelFailing(), metric(t, f.reg, "routevpn_nodes_tunnel_failing", nil)
	}
	fail := func() {
		t.Helper()
		if _, err := f.svc.RecordProbe(f.ctx, id, nodes.ProbeOutcome{StartedAt: time.Now(), Stage: "handshake", Error: "no handshake"}); err != nil {
			t.Fatal(err)
		}
	}

	// One failure: retried after ProbeRetryMin, not yet failing.
	fail()
	if bad, g := failing(); bad || g != 0 {
		t.Fatalf("one failure: failing %v gauge %v", bad, g)
	}
	if _, ok := f.targetsEvery(every)[id]; ok {
		t.Fatal("retried before the retry delay")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET probe_next_at = now() - interval '1 second' WHERE node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.targetsEvery(every)[id]; !ok {
		t.Fatal("failed probe not retried")
	}

	// Two in a row: failing, counted once, still enabled.
	fail()
	if bad, g := failing(); !bad || g != 1 {
		t.Fatalf("two failures: failing %v gauge %v", bad, g)
	}
	fail()
	if c := metric(t, f.reg, "routevpn_node_events_total", map[string]string{"event": "tunnel_failing"}); c != 1 {
		t.Fatalf("tunnel_failing counted %v times", c)
	}
	if n, _ := f.svc.AdminGet(f.ctx, f.boss, id); n.AdminState != nodes.StateEnabled {
		t.Fatalf("node state %s", n.AdminState)
	}

	// A success ends it.
	if _, err := f.svc.RecordProbe(f.ctx, id, nodes.ProbeOutcome{StartedAt: time.Now(), OK: true, Stage: "done"}); err != nil {
		t.Fatal(err)
	}
	if bad, g := failing(); bad || g != 0 {
		t.Fatalf("after success: failing %v gauge %v", bad, g)
	}
	if c := f.count(`SELECT count(*) FROM vpn_node_status WHERE node_id = $1 AND probe_next_at IS NULL AND probe_failures = 0`, id); c != 1 {
		t.Fatal("success left a retry or failures behind")
	}

	// Unhealthy, disabled or silent nodes get no routine probe.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET last_probe_at = now() - interval '2 hours' WHERE node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET stream_seen_at = now() - interval '1 hour' WHERE node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.targetsEvery(every)[id]; ok {
		t.Fatal("a node without a command stream was chosen")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET stream_seen_at = now() WHERE node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, id, nodes.StateMaintenance, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.targetsEvery(every)[id]; ok {
		t.Fatal("a node under maintenance was chosen")
	}
}

// The high-latency gauge: enabled, healthy nodes whose round trip over the
// last 5 minutes averages above HighLatency.
func TestLatencyHighGauge(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", false)
	f.online(a)
	id := a.Node.ID
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, id, nodes.StateEnabled, nil); err != nil {
		t.Fatal(err)
	}
	gauge := func() float64 {
		t.Helper()
		if _, err := f.svc.Sweep(f.ctx); err != nil {
			t.Fatal(err)
		}
		return metric(t, f.reg, "routevpn_nodes_latency_high", nil)
	}
	if g := gauge(); g != 0 {
		t.Fatalf("no round trips: %v", g)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_heartbeats SET round_trip_ms = 900 WHERE node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if g := gauge(); g != 1 {
		t.Fatalf("slow: %v", g)
	}
	// Older samples do not count.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_heartbeats SET received_at = now() - interval '10 minutes' WHERE node_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if g := gauge(); g != 0 {
		t.Fatalf("old samples: %v", g)
	}
}

// Enabled, healthy nodes with a nearly full disk or a load above their CPU
// count are counted for the alerts.
func TestDiskAndLoadGauges(t *testing.T) {
	f := newFixture(t)
	a := f.setup("de-1", false)
	f.online(a)
	id := a.Node.ID
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, id, nodes.StateEnabled, nil); err != nil {
		t.Fatal(err)
	}
	gauges := func() (disk, load float64) {
		t.Helper()
		if _, err := f.svc.Sweep(f.ctx); err != nil {
			t.Fatal(err)
		}
		return metric(t, f.reg, "routevpn_nodes_disk_high", nil), metric(t, f.reg, "routevpn_nodes_load_high", nil)
	}
	if d, l := gauges(); d != 0 || l != 0 {
		t.Fatalf("no host metrics: %v %v", d, l)
	}
	set := func(q string) {
		t.Helper()
		if _, err := f.pool.Exec(f.ctx, q, id); err != nil {
			t.Fatal(err)
		}
	}
	set(`UPDATE vpn_node_heartbeats SET load_1m = 9, load_5m = 9, load_15m = 3, swap_used_bytes = 0, swap_total_bytes = 0,
	        disk_used_bytes = 89, disk_total_bytes = 100 WHERE node_id = $1`)
	set(`UPDATE vpn_node_status SET cpu_cores = 4 WHERE node_id = $1`)
	if d, l := gauges(); d != 0 || l != 0 {
		t.Fatalf("below the thresholds: %v %v", d, l)
	}
	set(`UPDATE vpn_node_heartbeats SET load_15m = 4.5, disk_used_bytes = 90 WHERE node_id = $1`)
	if d, l := gauges(); d != 1 || l != 1 {
		t.Fatalf("above the thresholds: %v %v", d, l)
	}
	// Without a known CPU count the load does not count; a disabled node
	// does not count at all.
	set(`UPDATE vpn_node_status SET cpu_cores = NULL WHERE node_id = $1`)
	if d, l := gauges(); d != 1 || l != 0 {
		t.Fatalf("unknown cores: %v %v", d, l)
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, id, nodes.StateDisabled, nil); err != nil {
		t.Fatal(err)
	}
	if d, l := gauges(); d != 0 || l != 0 {
		t.Fatalf("disabled: %v %v", d, l)
	}
}
