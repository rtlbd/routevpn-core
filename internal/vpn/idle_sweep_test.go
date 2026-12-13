package vpn_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// The idle peer sweep and nodes that could not report (ADR-0028, amendment
// of 2026-12-13): "the node reported no handshake" is not "the customer did
// not use the VPN". Peers are created through Connect and the Agent double
// as everywhere in this package; no test waits for real time (clocks and
// heartbeats are moved back instead).

// nodeStatus sets columns of the node's status row.
func (f *fixture) nodeStatus(nodeID uuid.UUID, set string) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET `+set+` WHERE node_id = $1`, nodeID); err != nil {
		f.t.Fatal(err)
	}
}

// reporting is the status of a node that reports handshakes now (what
// f.node creates).
const reporting = `health = 'healthy', health_reason = NULL, last_heartbeat_at = now(), stream_gateway = 'gw-test', stream_seen_at = now()`

// sweepIdle runs the idle sweep and returns the number of peers it revoked.
func (f *fixture) sweepIdle(ttl time.Duration) int {
	f.t.Helper()
	n, err := provisioning.SweepIdlePeers(f.ctx, f.pool, ttl)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

// nodeAgent is the Agent side of the heartbeats of one of the fixture's
// nodes: the real node service, and the identity of a certificate of the
// node. The fixture's nodes are inserted, not enrolled, so the certificate
// row a heartbeat is checked against is inserted too.
type nodeAgent struct {
	f   *fixture
	svc *nodes.Service
	reg *prometheus.Registry
	id  *nodes.Identity
}

func (f *fixture) agentOf(nodeID uuid.UUID) *nodeAgent {
	f.t.Helper()
	a := &nodeAgent{f: f, reg: prometheus.NewRegistry(), id: &nodes.Identity{NodeID: nodeID}}
	var err error
	if a.svc, err = nodes.NewService(f.pool, nodes.Options{Registerer: a.reg}); err != nil {
		f.t.Fatal(err)
	}
	fp, spki := sha256.Sum256(nodeID[:]), sha256.Sum256(append([]byte("spki"), nodeID[:]...))
	if err := f.pool.QueryRow(f.ctx, `
		INSERT INTO vpn_node_certificates (node_id, serial, fingerprint, spki_fingerprint, issuer, not_before, not_after, issued_via)
		VALUES ($1, $2, $3, $4, 'CN=test issuing', now() - interval '1 day', now() + interval '29 days', 'enrolment')
		RETURNING id, not_before, not_after`, nodeID, hex.EncodeToString(fp[:8]), fp[:], spki[:]).
		Scan(&a.id.CertificateID, &a.id.NotBefore, &a.id.NotAfter); err != nil {
		f.t.Fatal(err)
	}
	return a
}

// heartbeat sends one heartbeat with the given engine status.
func (a *nodeAgent) heartbeat(engine nodes.EngineStatus) (nodes.Health, error) {
	r, err := a.svc.Heartbeat(a.f.ctx, a.id, nodes.HeartbeatInput{AgentVersion: "1.2.0", Capabilities: []string{"peers.v1"},
		EngineStatus: engine, MemoryUsedBytes: 1, MemoryTotalBytes: 2})
	if err != nil {
		return "", err
	}
	return r.Health, nil
}

// beat is heartbeat for the test's own goroutine.
func (a *nodeAgent) beat(engine nodes.EngineStatus) nodes.Health {
	a.f.t.Helper()
	h, err := a.heartbeat(engine)
	if err != nil {
		a.f.t.Fatal(err)
	}
	return h
}

// restarts is how often the Agent's heartbeats restarted idle clocks.
func (a *nodeAgent) restarts() float64 {
	a.f.t.Helper()
	mfs, err := a.reg.Gather()
	if err != nil {
		a.f.t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "routevpn_node_events_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "event" && l.GetValue() == "idle_clocks_restarted" {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

// TestIdleSweepNeedsAReportingNode: an idle peer is revoked as before on a
// node that reports, and never while its node does not, including right
// after the worker starts, when every heartbeat in the database is old.
func TestIdleSweepNeedsAReportingNode(t *testing.T) {
	f := newFixture(t)
	const ttl = time.Hour
	type placed struct {
		node uuid.UUID
		peer *provisioning.Peer
	}
	var all []placed
	for i, region := range []string{"sg", "de", "nl"} {
		node := f.node(region+"-1", nodeOpts{region: region, cidr: fmt.Sprintf("10.%d.0.0/24", 66+i)})
		cust, dev := f.customer(true)
		peer, created, err := f.svc.Connect(f.ctx, cust, dev, region)
		if err != nil || !created || peer.NodeID != node {
			t.Fatalf("connect %s: %+v %v", region, peer, err)
		}
		all = append(all, placed{node, peer})
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	for _, p := range all {
		// Nobody connected since, and no handshake was ever reported.
		f.ageUse(p.peer.ID, 2*ttl)
	}
	live := func() int {
		t.Helper()
		n := 0
		for _, p := range all {
			if f.peer(p.peer.ID).Status == provisioning.PeerActive && f.agent.has(p.node, p.peer.ID) {
				n++
			}
		}
		return n
	}

	// The worker starts after an outage, or on a database restored from a
	// backup: every node is still "healthy" (no health sweep ran), every
	// heartbeat and stream marker is as old as the outage. The worker runs
	// every periodic task at once when it starts, the idle sweep among
	// them, before any Agent has had the time to report.
	for _, p := range all {
		f.nodeStatus(p.node, `last_heartbeat_at = now() - interval '3 hours', stream_seen_at = now() - interval '3 hours'`)
	}
	f.prov.IdleTTL = ttl
	var ran bool
	for _, task := range f.prov.Tasks() {
		if task.Name == "vpn_idle_peer_sweep" {
			ran = true
			if err := task.Run(f.ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !ran {
		t.Fatal("the worker has no vpn_idle_peer_sweep task")
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if live() != len(all) {
		t.Fatalf("the sweep at worker start revoked peers: %d of %d left", live(), len(all))
	}

	// A node that does not report now, whatever the reason, keeps its
	// peers however long they have been idle.
	for name, set := range map[string]string{
		"heartbeats missed":           `health = 'unhealthy', health_reason = 'heartbeat_missed', stream_gateway = NULL, stream_seen_at = NULL`,
		"the Agent refuses the panel": `health = 'unhealthy', health_reason = 'engine_down', last_heartbeat_at = now(), stream_gateway = 'gw-test', stream_seen_at = now()`,
		"the engine is degraded":      `health = 'unhealthy', health_reason = 'engine_degraded', last_heartbeat_at = now(), stream_gateway = 'gw-test', stream_seen_at = now()`,
		"enrolled again":              `health = 'unknown', health_reason = NULL, last_heartbeat_at = NULL`,
		"healthy, old heartbeat":      `health = 'healthy', health_reason = NULL, last_heartbeat_at = now() - interval '2 minutes', stream_gateway = 'gw-test', stream_seen_at = now()`,
		"healthy, no stream":          `health = 'healthy', health_reason = NULL, last_heartbeat_at = now(), stream_gateway = NULL, stream_seen_at = NULL`,
	} {
		for _, p := range all {
			f.nodeStatus(p.node, set)
		}
		if n := f.sweepIdle(ttl); n != 0 || live() != len(all) {
			t.Fatalf("%s: the sweep revoked %d peers", name, n)
		}
	}

	// One node reports again: its idle peer is revoked as before, with the
	// same reason, and removed from the node. The others keep theirs.
	f.nodeStatus(all[0].node, reporting)
	if n := f.sweepIdle(ttl); n != 1 {
		t.Fatalf("sweep with one reporting node: %d", n)
	}
	if got := f.peer(all[0].peer.ID); got.Status != provisioning.PeerRevoking || got.RevokeReason == nil || *got.RevokeReason != provisioning.RevokeIdle {
		t.Fatalf("the reporting node's idle peer: %+v", got)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if f.agent.has(all[0].node, all[0].peer.ID) || f.peer(all[0].peer.ID).Status != provisioning.PeerRevoked {
		t.Fatal("the idle peer was not removed from its node")
	}
	if live() != len(all)-1 {
		t.Fatalf("peers of nodes that do not report: %d left, want %d", live(), len(all)-1)
	}
}

// TestIdlePeerOutlivesItsNodesOutage follows one customer who uses a saved
// configuration without the app, so only handshakes show the use. The node
// is cut off from the Core for hours: the peer is not revoked meanwhile,
// its idle clock starts again when the node recovers, a later short
// interruption changes nothing, and the peer is revoked once a full TTL
// has passed in which the node could have reported a handshake.
func TestIdlePeerOutlivesItsNodesOutage(t *testing.T) {
	f := newFixture(t)
	const ttl = 24 * time.Hour
	nodeID := f.node("sg-1", nodeOpts{})
	beat := f.agentOf(nodeID).beat
	cust, dev := f.customer(true)
	peer, _ := f.activeConnection(cust, dev)
	clockAge := func() time.Duration {
		t.Helper()
		var secs float64
		if err := f.pool.QueryRow(f.ctx, `SELECT extract(epoch FROM now() - last_used_at)::float8 FROM vpn_peers WHERE id = $1`, peer.ID).Scan(&secs); err != nil {
			t.Fatal(err)
		}
		return time.Duration(secs * float64(time.Second))
	}
	if h := beat(nodes.EngineOK); h != nodes.HealthHealthy || clockAge() > time.Minute {
		t.Fatalf("an ordinary heartbeat: health %s, clock %v", h, clockAge())
	}

	// 23 hours after the connect the node loses its link to the Core for
	// three hours. The health sweep marks it; the stream is gone.
	f.ageUse(peer.ID, 26*time.Hour)
	f.nodeStatus(nodeID, `health = 'unhealthy', health_reason = 'heartbeat_missed', consecutive_ok = 0,
		health_changed_at = now() - interval '3 hours', last_heartbeat_at = now() - interval '3 hours', stream_gateway = NULL, stream_seen_at = NULL`)
	if n := f.sweepIdle(ttl); n != 0 {
		t.Fatalf("the sweep revoked %d peers of a node that was away", n)
	}

	// The link is back: the stream opens and three good heartbeats make the
	// node healthy. Only the third restarts the clock; the customer may
	// have used the VPN all along.
	f.nodeStatus(nodeID, `stream_gateway = 'gw-test', stream_seen_at = now()`)
	for i := 1; i < nodes.RecoveryHeartbeats; i++ {
		if h := beat(nodes.EngineOK); h != nodes.HealthUnhealthy || clockAge() < ttl {
			t.Fatalf("recovery heartbeat %d: health %s, clock %v", i, h, clockAge())
		}
		if n := f.sweepIdle(ttl); n != 0 {
			t.Fatalf("the sweep revoked %d peers of a node that was not healthy yet", n)
		}
	}
	if h := beat(nodes.EngineOK); h != nodes.HealthHealthy || clockAge() > time.Minute {
		t.Fatalf("the recovering heartbeat: health %s, clock %v", h, clockAge())
	}
	// Recovery queues a reconciliation; the peer is still what the Core wants.
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if n := f.sweepIdle(ttl); n != 0 || f.peer(peer.ID).Status != provisioning.PeerActive || !f.agent.has(nodeID, peer.ID) {
		t.Fatalf("after the outage: %d revoked, peer %+v", n, f.peer(peer.ID))
	}

	// 23 hours later the gateway restarts during a deploy: heartbeats pause
	// for two minutes. Nothing restarts; the clock keeps running.
	f.ageUse(peer.ID, 23*time.Hour)
	f.nodeStatus(nodeID, `last_heartbeat_at = now() - interval '2 minutes'`)
	if h := beat(nodes.EngineOK); h != nodes.HealthHealthy || clockAge() < 23*time.Hour {
		t.Fatalf("a heartbeat after a short pause: health %s, clock %v", h, clockAge())
	}
	if n := f.sweepIdle(ttl); n != 0 {
		t.Fatalf("the sweep revoked %d peers an hour early", n)
	}

	// A full TTL after the outage ended, still without a handshake.
	f.ageUse(peer.ID, time.Hour+time.Minute)
	if n := f.sweepIdle(ttl); n != 1 {
		t.Fatalf("the sweep revoked %d peers a full TTL after the outage", n)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if got := f.peer(peer.ID); got.Status != provisioning.PeerRevoked || *got.RevokeReason != provisioning.RevokeIdle || f.agent.has(nodeID, peer.ID) {
		t.Fatalf("after a full TTL: %+v", got)
	}
}

// TestHandshakeAfterAnOutageKeepsThePeer: use that the node reports after it
// is back counts as before; the restart only covers what it could not say.
func TestHandshakeAfterAnOutageKeepsThePeer(t *testing.T) {
	f := newFixture(t)
	const ttl = time.Hour
	nodeID := f.node("sg-1", nodeOpts{})
	beat := f.agentOf(nodeID).beat
	sess, err := sessions.NewService(f.pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	cust, dev := f.customer(true)
	peer, _ := f.activeConnection(cust, dev)
	// The Core was down for half an hour; nobody marked the node.
	f.ageUse(peer.ID, 2*ttl)
	f.nodeStatus(nodeID, `last_heartbeat_at = now() - interval '30 minutes'`)
	if h := beat(nodes.EngineOK); h != nodes.HealthHealthy {
		t.Fatalf("health: %s", h)
	}
	// The Agent reports the peer's latest handshake: from the outage, and
	// too old for a session. The restarted clock covers it.
	if n, err := sess.Observe(f.ctx, nodeID, []sessions.Handshake{{PeerID: peer.ID, At: time.Now().Add(-20 * time.Minute)}}); err != nil || n != 0 {
		t.Fatalf("a handshake older than the window: %d %v", n, err)
	}
	f.ageUse(peer.ID, ttl-time.Minute)
	if n := f.sweepIdle(ttl); n != 0 {
		t.Fatalf("the sweep revoked %d peers within a TTL of the outage", n)
	}
	// A new handshake keeps the peer beyond that, as it always did.
	if n, err := sess.Observe(f.ctx, nodeID, []sessions.Handshake{{PeerID: peer.ID, At: time.Now()}}); err != nil || n != 1 {
		t.Fatalf("handshake: %d %v", n, err)
	}
	f.ageUse(peer.ID, ttl)
	if n := f.sweepIdle(ttl); n != 0 || f.peer(peer.ID).Status != provisioning.PeerActive {
		t.Fatalf("the sweep revoked %d peers with a recent handshake", n)
	}
}

// TestIdleClockRestartAndConnectDoNotDeadlock runs heartbeats that restart
// every idle clock of a node against real connects of the node's devices,
// handshake reports that open sessions, and the sweep. Connect locks the
// device, its peer and then the node; a restart locks the node's peers and
// then its status; a handshake report locks each peer after its user and
// device. A restart makes connects and reports queue for the same peers, as
// they do when a node comes back. The test proves that Connect, handshake
// reports and the sweep keep their lock order against restarts: a wrong
// order in any of them shows as a deadlock (40P01). It does not catch a
// wrong order in the heartbeat itself (status row before peers): nothing
// here takes peers and then a status row. Only
// TestIdleClockRestartKeepsTheLockOrder (internal/nodes), which runs the
// decommission order, catches that.
func TestIdleClockRestartAndConnectDoNotDeadlock(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	agent := f.agentOf(nodeID)
	sess, err := sessions.NewService(f.pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	type device struct {
		cust *authctx.Principal
		id   uuid.UUID
		peer uuid.UUID
	}
	var devs []device
	for range 6 {
		cust, dev := f.customer(true)
		peer, _ := f.activeConnection(cust, dev)
		devs = append(devs, device{cust, dev, peer.ID})
	}

	const rounds = 20
	errs := make(chan error, 64)
	var wg sync.WaitGroup
	run := func(what string, step func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				if err := step(); err != nil {
					errs <- fmt.Errorf("%s: %w", what, err)
					return
				}
			}
		}()
	}
	// Every heartbeat ends a long silence, so every one restarts the clocks.
	run("heartbeat", func() error {
		if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET last_heartbeat_at = now() - interval '30 minutes' WHERE node_id = $1`, nodeID); err != nil {
			return err
		}
		h, err := agent.heartbeat(nodes.EngineOK)
		if err == nil && h != nodes.HealthHealthy {
			err = fmt.Errorf("health %s", h)
		}
		return err
	})
	for _, d := range devs {
		run("connect", func() error {
			p, created, err := f.svc.Connect(f.ctx, d.cust, d.id, "")
			if err == nil && (created || p.ID != d.peer) {
				err = fmt.Errorf("connect returned another peer (created %v)", created)
			}
			return err
		})
	}
	run("handshakes", func() error {
		hs := make([]sessions.Handshake, 0, len(devs))
		for _, d := range devs {
			hs = append(hs, sessions.Handshake{PeerID: d.peer, At: time.Now()})
		}
		if _, err := sess.Observe(f.ctx, nodeID, hs); err != nil {
			return err
		}
		// Close the sessions as the session sweep would, so that every
		// report opens new ones (only a new session row locks the user and
		// the device through its foreign keys).
		_, err := f.pool.Exec(f.ctx, `UPDATE vpn_sessions SET ended_at = last_handshake_at, end_reason = 'timeout'
			WHERE node_id = $1 AND ended_at IS NULL`, nodeID)
		return err
	})
	run("idle sweep", func() error {
		_, err := provisioning.SweepIdlePeers(f.ctx, f.pool, time.Hour)
		return err
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if n := agent.restarts(); n != rounds {
		t.Errorf("%v restarts for %d heartbeats that each ended a long silence", n, rounds)
	}
	for _, d := range devs {
		if got := f.peer(d.peer); got.Status != provisioning.PeerActive {
			t.Errorf("peer %s is %s", d.peer, got.Status)
		}
	}
}
