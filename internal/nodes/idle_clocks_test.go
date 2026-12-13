package nodes_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// The idle peer sweep and nodes that could not report (ADR-0028, amendment
// of 2026-12-13). These tests drive real heartbeats; no test waits for real
// time: they move last_heartbeat_at, health_changed_at and last_used_at
// back instead.

// idleTTL is the idle TTL these tests sweep with.
const idleTTL = time.Hour

// away is a gap far beyond provisioning.MaxReportingGap.
const away = 30 * time.Minute

// idleNode is an enrolled node with one active peer nobody has used for two
// TTLs. It starts out reporting: healthy, with a fresh heartbeat and an
// open stream.
type idleNode struct {
	f    *fixture
	id   uuid.UUID
	cert *nodes.Identity
	peer uuid.UUID
	// restarts0 is the fixture's restart counter when the peer was created.
	restarts0 float64
}

func (f *fixture) mustExec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) restartEvents() float64 {
	f.t.Helper()
	return metric(f.t, f.reg, "routevpn_node_events_total", map[string]string{"event": "idle_clocks_restarted"})
}

func (f *fixture) reportingNode(name string) *idleNode {
	f.t.Helper()
	n := f.node(name)
	e, _ := f.enrol(n.ID)
	x := &idleNode{f: f, id: n.ID, cert: f.identity(e.Cert.Cert)}
	x.beat(nodes.EngineOK, nodes.HealthHealthy)
	x.stream(0)
	x.peer = f.peerOn(n.ID, "active", 2)
	x.age(x.peer, 2*idleTTL)
	x.restarts0 = f.restartEvents()
	return x
}

// beat sends a heartbeat with the given engine status and checks the
// node's health after it.
func (x *idleNode) beat(status nodes.EngineStatus, want nodes.Health) {
	x.f.t.Helper()
	in := okBeat()
	in.EngineStatus = status
	r, err := x.f.svc.Heartbeat(x.f.ctx, x.cert, in)
	if err != nil {
		x.f.t.Fatal(err)
	}
	if r.Health != want {
		x.f.t.Fatalf("health after a heartbeat with engine %s: %s, want %s", status, r.Health, want)
	}
}

// heal sends the heartbeats that make an unhealthy node healthy and
// checks that only the last of them restarts idle clocks (or none, with
// wantRestart false).
func (x *idleNode) heal(wantRestart bool) {
	x.f.t.Helper()
	before := x.restarts()
	for i := 1; i < nodes.RecoveryHeartbeats; i++ {
		x.beat(nodes.EngineOK, nodes.HealthUnhealthy)
		if x.restarts() != before {
			x.f.t.Fatalf("recovery heartbeat %d restarted idle clocks; only the one that makes the node healthy may", i)
		}
	}
	x.beat(nodes.EngineOK, nodes.HealthHealthy)
	if got := x.restarts() - before; (got == 1) != wantRestart || got > 1 {
		x.f.t.Fatalf("the recovering heartbeat restarted idle clocks %v times, want restart=%v", got, wantRestart)
	}
}

// silent makes the node's last heartbeat d old, as if none had arrived
// since.
func (x *idleNode) silent(d time.Duration) { x.f.backdate(x.id, d) }

// missed runs the health sweep, which must find the node's heartbeats
// missing.
func (x *idleNode) missed() {
	x.f.t.Helper()
	if _, err := x.f.svc.Sweep(x.f.ctx); err != nil {
		x.f.t.Fatal(err)
	}
	var health string
	var reason *string
	if err := x.f.pool.QueryRow(x.f.ctx, `SELECT health, health_reason FROM vpn_node_status WHERE node_id = $1`, x.id).
		Scan(&health, &reason); err != nil {
		x.f.t.Fatal(err)
	}
	if health != string(nodes.HealthUnhealthy) || reason == nil || *reason != nodes.ReasonHeartbeatMissed {
		x.f.t.Fatalf("health sweep left the node %s (%v)", health, reason)
	}
}

// unhealthySince moves the last change of the node's health or reason back
// by d.
func (x *idleNode) unhealthySince(d time.Duration) {
	x.f.t.Helper()
	x.f.mustExec(`UPDATE vpn_node_status SET health_changed_at = now() - make_interval(secs => $2) WHERE node_id = $1`, x.id, d.Seconds())
}

// stream sets the node's stream marker as a gateway that confirmed the
// stream age ago.
func (x *idleNode) stream(age time.Duration) {
	x.f.t.Helper()
	x.f.mustExec(`UPDATE vpn_node_status SET stream_gateway = 'gw-test', stream_seen_at = now() - make_interval(secs => $2)
		WHERE node_id = $1`, x.id, age.Seconds())
}

// noStream clears the marker, as a gateway does when a stream closes.
func (x *idleNode) noStream() {
	x.f.t.Helper()
	x.f.mustExec(`UPDATE vpn_node_status SET stream_gateway = NULL, stream_seen_at = NULL WHERE node_id = $1`, x.id)
}

// age moves a peer's idle clock back by d.
func (x *idleNode) age(peer uuid.UUID, d time.Duration) {
	x.f.t.Helper()
	x.f.mustExec(`UPDATE vpn_peers SET last_used_at = last_used_at - make_interval(secs => $2) WHERE id = $1`, peer, d.Seconds())
}

// idle is how long ago a peer's idle clock started.
func (x *idleNode) idle(peer uuid.UUID) time.Duration {
	x.f.t.Helper()
	var secs float64
	if err := x.f.pool.QueryRow(x.f.ctx, `SELECT extract(epoch FROM now() - last_used_at)::float8 FROM vpn_peers WHERE id = $1`, peer).
		Scan(&secs); err != nil {
		x.f.t.Fatal(err)
	}
	return time.Duration(secs * float64(time.Second))
}

// restarts counts the idle clock restarts since the node's peer was created.
func (x *idleNode) restarts() float64 { return x.f.restartEvents() - x.restarts0 }

// swept runs the idle sweep and reports whether it revoked the node's peer.
func (x *idleNode) swept() bool {
	x.f.t.Helper()
	if _, err := provisioning.SweepIdlePeers(x.f.ctx, x.f.pool, idleTTL); err != nil {
		x.f.t.Fatal(err)
	}
	var status string
	if err := x.f.pool.QueryRow(x.f.ctx, `SELECT status FROM vpn_peers WHERE id = $1`, x.peer).Scan(&status); err != nil {
		x.f.t.Fatal(err)
	}
	return status != string(provisioning.PeerActive)
}

func (x *idleNode) mustNotSweep(when string) {
	x.f.t.Helper()
	if x.swept() {
		x.f.t.Fatalf("the idle sweep revoked the peer %s", when)
	}
}

func (x *idleNode) mustNotRestart(when string) {
	x.f.t.Helper()
	if n := x.restarts(); n != 0 {
		x.f.t.Fatalf("idle clocks restarted %v times %s", n, when)
	}
	if d := x.idle(x.peer); d < idleTTL {
		x.f.t.Fatalf("the peer's idle clock moved %s: it started %v ago", when, d)
	}
}

// TestIdleClocksRestartAfterALongGap covers every way a node can be unable
// to report handshakes for long. In each of them the sweep revokes nothing
// while the node is away, the heartbeat that ends the gap restarts the
// peer's idle clock exactly once, and the peer then lives for a full TTL of
// time in which the node could report.
func TestIdleClocksRestartAfterALongGap(t *testing.T) {
	f := newFixture(t)
	for i, c := range []struct {
		name string
		// gap takes the node away and brings it back. It returns after the
		// heartbeat that must have restarted the clock, with the node
		// reporting again.
		gap func(x *idleNode)
	}{
		{"the Agent was disconnected", func(x *idleNode) {
			// Heartbeats stop, the stream closes, and the health sweep
			// notices after HeartbeatTimeout.
			x.silent(away)
			x.noStream()
			x.missed()
			x.unhealthySince(away - nodes.HeartbeatTimeout)
			x.mustNotSweep("while the Agent was away")
			// The Agent is back: its stream opens, then its heartbeats
			// count up to recovery.
			x.stream(0)
			x.mustNotSweep("on a node with a stream that is not healthy yet")
			x.heal(true)
		}},
		{"the Core was down", func(x *idleNode) {
			// No health sweep ran: the node is still "healthy", with an old
			// heartbeat and the marker of a gateway that went down with it.
			x.silent(away)
			x.stream(away)
			x.mustNotSweep("when the worker started after an outage")
			// The gateway is back. Whichever comes first, the stream or the
			// heartbeat, the node is not reporting until both are there.
			x.stream(0)
			x.mustNotSweep("on a node with a stream and an old heartbeat")
			x.beat(nodes.EngineOK, nodes.HealthHealthy)
		}},
		{"the database was restored from a backup", func(x *idleNode) {
			// The status row is as old as the backup; the Agent kept running.
			x.silent(26 * time.Hour)
			x.unhealthySince(40 * 24 * time.Hour) // healthy since long before the backup
			x.noStream()
			x.mustNotSweep("after a restore")
			x.beat(nodes.EngineOK, nodes.HealthHealthy)
			x.stream(0)
		}},
		{"the worker was down too", func(x *idleNode) {
			// The health sweep noticed the silence only when the worker
			// came back, just before the Agent did: health_changed_at says
			// "a moment ago", last_heartbeat_at says the truth. The first
			// heartbeat overwrites it, so it must act on it.
			x.silent(away)
			x.noStream()
			x.missed()
			x.stream(0)
			x.beat(nodes.EngineOK, nodes.HealthUnhealthy)
			if n := x.restarts(); n != 1 {
				t.Fatalf("the first heartbeat after a silence that was noticed late restarted idle clocks %v times, want 1", n)
			}
			x.mustNotSweep("before the node recovered")
			x.healRest()
		}},
		{"the engine was down while heartbeats continued", func(x *idleNode) {
			// The Agent is connected but cannot use the panel: it reports
			// the engine down, so the node is unhealthy although its
			// heartbeats are fresh and its stream is open.
			x.beat(nodes.EngineDown, nodes.HealthUnhealthy)
			x.unhealthySince(away)
			for range 4 {
				x.beat(nodes.EngineDown, nodes.HealthUnhealthy)
				x.mustNotRestart("on a heartbeat of a node that stays unhealthy")
			}
			x.mustNotSweep("while the engine was down")
			x.heal(true)
		}},
		{"the reason changed during a long outage", func(x *idleNode) {
			// health_changed_at moves with the reason, so the time before
			// the change is acted on by the heartbeat that changes it.
			x.beat(nodes.EngineDown, nodes.HealthUnhealthy)
			x.unhealthySince(away)
			x.beat(nodes.EngineDegraded, nodes.HealthUnhealthy)
			if n := x.restarts(); n != 1 {
				t.Fatalf("the heartbeat that changed the reason restarted idle clocks %v times, want 1", n)
			}
			x.mustNotSweep("while the engine was degraded")
			x.heal(false) // recovered soon after the change: nothing more
		}},
		{"the node was enrolled again", func(x *idleNode) {
			// Enrolment resets the status row; how long the node was away
			// (a rebuilt server, an expired certificate) is not recorded.
			e, _ := x.f.enrol(x.id)
			x.cert = x.f.identity(e.Cert.Cert)
			x.mustNotSweep("before the first heartbeat of the new enrolment")
			x.beat(nodes.EngineOK, nodes.HealthHealthy)
		}},
	} {
		x := f.reportingNode(fmt.Sprintf("sg-%d", i+1))
		c.gap(x)
		if n := x.restarts(); n != 1 {
			t.Fatalf("%s: idle clocks restarted %v times, want 1", c.name, n)
		}
		if d := x.idle(x.peer); d > time.Minute {
			t.Fatalf("%s: the peer's idle clock started %v ago, want it restarted", c.name, d)
		}
		// Heartbeats of a node that reports again change no peer.
		var updated time.Time
		if err := f.pool.QueryRow(f.ctx, `SELECT updated_at FROM vpn_peers WHERE id = $1`, x.peer).Scan(&updated); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			x.beat(nodes.EngineOK, nodes.HealthHealthy)
		}
		if n := f.count(`SELECT count(*) FROM vpn_peers WHERE id = $1 AND updated_at = $2`, x.peer, updated); n != 1 || x.restarts() != 1 {
			t.Fatalf("%s: later heartbeats touched the peer (restarts %v)", c.name, x.restarts())
		}
		x.mustNotSweep(c.name + ": right after the gap")
		// The clock runs from the end of the gap: a full TTL of time in
		// which the node could report, not less.
		x.age(x.peer, idleTTL-time.Minute)
		x.mustNotSweep(c.name + ": a minute before a full TTL since the gap")
		x.age(x.peer, 2*time.Minute)
		if !x.swept() {
			t.Fatalf("%s: the peer was not revoked a full TTL after the gap", c.name)
		}
		if f.count(`SELECT count(*) FROM vpn_peers WHERE id = $1 AND status = 'revoking' AND revoke_reason = 'idle'`, x.peer) != 1 {
			t.Fatalf("%s: the peer was not revoked as idle", c.name)
		}
	}
}

// healRest sends the remaining heartbeats of a recovery whose first one
// was already sent; none of them may restart idle clocks again.
func (x *idleNode) healRest() {
	x.f.t.Helper()
	before := x.restarts()
	for i := 2; i < nodes.RecoveryHeartbeats; i++ {
		x.beat(nodes.EngineOK, nodes.HealthUnhealthy)
	}
	x.beat(nodes.EngineOK, nodes.HealthHealthy)
	if x.restarts() != before {
		x.f.t.Fatal("idle clocks restarted a second time for one gap")
	}
}

// TestShortInterruptionsDoNotRestartIdleClocks: a gateway restart during a
// deploy, an Agent reconnect and a panel restart are shorter than
// provisioning.MaxReportingGap. The handshakes of that time still arrive, so
// nothing restarts, and a peer nobody uses is revoked as before.
func TestShortInterruptionsDoNotRestartIdleClocks(t *testing.T) {
	f := newFixture(t)
	x := f.reportingNode("sg-1")
	blip := provisioning.MaxReportingGap - time.Minute

	// Heartbeats pause and nobody notices (the gateway restarted).
	x.silent(blip)
	x.beat(nodes.EngineOK, nodes.HealthHealthy)
	x.mustNotRestart("after a short pause in heartbeats")

	// The Agent reconnects after the health sweep marked the node.
	x.silent(blip)
	x.missed()
	x.unhealthySince(blip - nodes.HeartbeatTimeout)
	x.heal(false)
	x.mustNotRestart("after a short time without heartbeats")

	// The panel restarts: the engine is down, then degraded, then fine.
	x.beat(nodes.EngineDown, nodes.HealthUnhealthy)
	x.unhealthySince(blip / 2)
	x.beat(nodes.EngineDegraded, nodes.HealthUnhealthy)
	x.unhealthySince(blip / 2)
	x.heal(false)
	x.mustNotRestart("after a short engine outage")

	// Ordinary heartbeats change no peer row.
	var updated time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT updated_at FROM vpn_peers WHERE id = $1`, x.peer).Scan(&updated); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		x.beat(nodes.EngineOK, nodes.HealthHealthy)
	}
	if f.count(`SELECT count(*) FROM vpn_peers WHERE id = $1 AND updated_at = $2`, x.peer, updated) != 1 {
		t.Fatal("an ordinary heartbeat changed a peer")
	}

	// The node reports, the clock is two TTLs old: revoked as before.
	if !x.swept() {
		t.Fatal("an idle peer on a reporting node was not revoked")
	}
}

// capture collects log records.
type capture struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (c *capture) Enabled(context.Context, slog.Level) bool { return true }
func (c *capture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recs = append(c.recs, r.Clone())
	return nil
}
func (c *capture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *capture) WithGroup(string) slog.Handler      { return c }

// TestIdleClockRestartScopeAndLog: a restart moves the clocks of the node's
// provisioning and active peers only, and is logged once with the node, the
// gap and the number of peers.
func TestIdleClockRestartScopeAndLog(t *testing.T) {
	f := newFixture(t)
	logs := &capture{}
	svc, err := nodes.NewService(f.pool, nodes.Options{CA: f.ca, MinAgentVersion: "1.0.0", Log: slog.New(logs)})
	if err != nil {
		t.Fatal(err)
	}
	x := f.reportingNode("sg-1")
	other := f.reportingNode("sg-2")
	provisioningPeer := f.peerOn(x.id, "provisioning", 3)
	revoking := f.peerOn(x.id, "revoking", 4)
	revoked := f.peerOn(x.id, "revoked", 5)
	for _, p := range []uuid.UUID{provisioningPeer, revoking, revoked} {
		x.age(p, 2*idleTTL)
	}

	x.silent(away)
	if _, err := svc.Heartbeat(f.ctx, x.cert, okBeat()); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]uuid.UUID{"active": x.peer, "provisioning": provisioningPeer} {
		if d := x.idle(p); d > time.Minute {
			t.Errorf("the %s peer's idle clock started %v ago, want it restarted", name, d)
		}
	}
	for name, p := range map[string]uuid.UUID{"revoking": revoking, "revoked": revoked, "another node's": other.peer} {
		if d := x.idle(p); d < idleTTL {
			t.Errorf("the %s peer's idle clock was restarted (%v)", name, d)
		}
	}

	logs.mu.Lock()
	defer logs.mu.Unlock()
	var found int
	for _, r := range logs.recs {
		if r.Message != "idle clocks restarted: the node could not report handshakes" {
			continue
		}
		found++
		attrs := map[string]slog.Value{}
		r.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value; return true })
		if r.Level != slog.LevelInfo || attrs["node_id"].Kind() != slog.KindString || attrs["node_id"].String() != x.id.String() ||
			attrs["gap"].Kind() != slog.KindDuration || attrs["gap"].Duration() < away || attrs["gap"].Duration() > away+time.Minute ||
			attrs["peers"].Kind() != slog.KindInt64 || attrs["peers"].Int64() != 2 ||
			attrs["cause"].Kind() != slog.KindString || attrs["cause"].String() != "heartbeats_stopped" {
			t.Errorf("log line: level %v attrs %v", r.Level, attrs)
		}
	}
	if found != 1 {
		t.Errorf("%d log lines for one restart, want 1", found)
	}
}

// TestConcurrentHeartbeatsRestartIdleClocksOnce: two gateways (HA) may
// handle the same node's heartbeats at once after an outage. Each of them
// that saw the gap moves the clocks before it takes the status row (the
// peer locks order those moves); under the status row only the first finds
// the gap, so the restart is counted and logged once. The others find a
// fresh heartbeat; moving the clocks again was harmless.
func TestConcurrentHeartbeatsRestartIdleClocksOnce(t *testing.T) {
	f := newFixture(t)
	x := f.reportingNode("sg-1")
	peers := []uuid.UUID{x.peer}
	for host := 3; host < 23; host++ {
		p := f.peerOn(x.id, "active", host)
		x.age(p, 2*idleTTL)
		peers = append(peers, p)
	}
	x.silent(away)

	const gateways = 8
	errs := make(chan error, gateways)
	var wg sync.WaitGroup
	for range gateways {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.svc.Heartbeat(f.ctx, x.cert, okBeat()); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("heartbeat: %v", err)
	}
	if n := x.restarts(); n != 1 {
		t.Fatalf("idle clocks restarted %v times by %d concurrent heartbeats, want 1", n, gateways)
	}
	for _, p := range peers {
		if d := x.idle(p); d > time.Minute {
			t.Fatalf("a peer's idle clock started %v ago, want it restarted", d)
		}
	}
	if got := f.count(`SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1`, x.id); got != gateways+1 {
		t.Fatalf("%d heartbeats stored, want %d (a heartbeat run twice must be stored once)", got, gateways+1)
	}
}

// TestIdleClockRestartIsAtomicWithTheHeartbeat: the clocks restart in the
// transaction that makes the node count as reporting again. Another
// transaction holds the node's peer with the smallest ID (as a connect
// does), so a heartbeat that ends a long silence waits for it while it
// restarts. While it waits, the sweep must not see a reporting node: the
// other peer, which the heartbeat has not locked yet, still has its old
// clock. A heartbeat that committed the status row first and restarted the
// clocks afterwards would let the sweep revoke that peer here.
func TestIdleClockRestartIsAtomicWithTheHeartbeat(t *testing.T) {
	f := newFixture(t)
	x := f.reportingNode("sg-1")
	other := f.peerOn(x.id, "active", 3)
	x.age(other, 2*idleTTL)
	// LockIdleClocks locks in ID order: the heartbeat blocks on the first
	// peer, and the second stays unlocked, so SKIP LOCKED does not hide it
	// from the sweep.
	first, second := x.peer, other
	if bytes.Compare(first[:], second[:]) > 0 {
		first, second = second, first
	}
	x.silent(away)

	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_peers WHERE id = $1 FOR UPDATE`, first); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Heartbeat(f.ctx, x.cert, okBeat())
		done <- err
	}()
	// Wait until the heartbeat waits for the peer lock.
	for deadline := time.Now().Add(5 * time.Second); ; {
		if f.count(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the heartbeat never waited for the peer lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	n, err := provisioning.SweepIdlePeers(f.ctx, f.pool, idleTTL)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || f.count(`SELECT count(*) FROM vpn_peers WHERE id = $1 AND status = 'active'`, second) != 1 {
		t.Fatalf("the sweep revoked %d peers while the heartbeat that ends the silence waited to restart their clocks", n)
	}

	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if n, err := provisioning.SweepIdlePeers(f.ctx, f.pool, idleTTL); err != nil || n != 0 {
		t.Fatalf("the sweep after the heartbeat revoked %d peers (%v)", n, err)
	}
	for _, p := range []uuid.UUID{first, second} {
		if d := x.idle(p); d > time.Minute {
			t.Errorf("the idle clock of %s started %v ago, want it restarted", p, d)
		}
	}
	if n := x.restarts(); n != 1 {
		t.Errorf("idle clocks restarted %v times, want 1", n)
	}
}

// TestIdleClockRestartKeepsTheLockOrder runs restarts against transactions
// that take the same rows the way Connect (a peer, then the node row),
// Decommission (the node's peers in ID order, the node row, then its status
// row), the handshake recorder and the idle sweep do. A restart that took
// the status row before the peers would deadlock against the decommission
// order (40P01). This is the only test that catches a wrong lock order in
// the heartbeat itself.
func TestIdleClockRestartKeepsTheLockOrder(t *testing.T) {
	f := newFixture(t)
	x := f.reportingNode("sg-1")
	peers := []uuid.UUID{x.peer}
	for host := 3; host < 11; host++ {
		peers = append(peers, f.peerOn(x.id, "active", host))
	}
	sess, err := sessions.NewService(f.pool, nil)
	if err != nil {
		t.Fatal(err)
	}

	const rounds = 30
	errs := make(chan error, 64)
	var wg sync.WaitGroup
	run := func(what string, step func(i int) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range rounds {
				if err := step(i); err != nil {
					errs <- fmt.Errorf("%s: %w", what, err)
					return
				}
			}
		}()
	}
	// Every heartbeat ends a long silence, so every one restarts the clocks.
	run("heartbeat", func(int) error {
		if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET last_heartbeat_at = now() - interval '30 minutes' WHERE node_id = $1`, x.id); err != nil {
			return err
		}
		_, err := f.svc.Heartbeat(f.ctx, x.cert, okBeat())
		return err
	})
	// As Connect: the device's peer, then the node, then the peer's clock.
	run("connect", func(i int) error {
		return pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
			peer := peers[i%len(peers)]
			if _, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_peers WHERE id = $1 FOR UPDATE`, peer); err != nil {
				return err
			}
			if _, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_nodes WHERE id = $1 FOR NO KEY UPDATE`, x.id); err != nil {
				return err
			}
			return provisioning.TouchPeer(f.ctx, tx, peer)
		})
	})
	// As Decommission: the node's peers, the node, then its status.
	run("decommission order", func(int) error {
		return pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
			if err := provisioning.LockNodePeers(f.ctx, tx, x.id); err != nil {
				return err
			}
			if _, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_nodes WHERE id = $1 FOR NO KEY UPDATE`, x.id); err != nil {
				return err
			}
			_, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_node_status WHERE node_id = $1 FOR UPDATE`, x.id)
			return err
		})
	})
	// Handshake reports lock the peers they name, in ID order.
	run("handshakes", func(int) error {
		hs := make([]sessions.Handshake, 0, len(peers))
		for _, p := range peers {
			hs = append(hs, sessions.Handshake{PeerID: p, At: time.Now()})
		}
		_, err := sess.Observe(f.ctx, x.id, hs)
		return err
	})
	// The idle sweep skips locked peers and waits for none.
	run("idle sweep", func(int) error {
		_, err := provisioning.SweepIdlePeers(f.ctx, f.pool, 1000*time.Hour)
		return err
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if n := x.restarts(); n != rounds {
		t.Errorf("%v restarts for %d heartbeats that each ended a long silence", n, rounds)
	}
}
