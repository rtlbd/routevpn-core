package provisioning

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// sweepTTL is the idle TTL these tests sweep with.
const sweepTTL = time.Hour

// statusNode creates a node whose status row is set by the given SET
// clause (for example "health = 'healthy', last_heartbeat_at = now()").
func statusNode(t *testing.T, pool *pgxpool.Pool, set string, args ...any) uuid.UUID {
	t.Helper()
	id := mailboxNode(t, pool, false)
	if _, err := pool.Exec(context.Background(), `UPDATE vpn_node_status SET `+set+` WHERE node_id = $1`, append([]any{id}, args...)...); err != nil {
		t.Fatal(err)
	}
	return id
}

// reporting is the status of a node that reports handshakes now.
const reporting = `health = 'healthy', health_reason = NULL, last_heartbeat_at = now(), stream_gateway = 'gw-1', stream_seen_at = now()`

// peerOn inserts a device and a peer on the node (host is the last octet
// of its address) whose idle clock started idle ago.
func peerOn(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID, status PeerStatus, host int, idle time.Duration) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var poolID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.8.0.0/24')
		ON CONFLICT (node_id, engine_id, family) DO UPDATE SET cidr = EXCLUDED.cidr RETURNING id`, nodeID).Scan(&poolID); err != nil {
		t.Fatal(err)
	}
	cols := map[PeerStatus]string{
		PeerProvisioning: `'provisioning', 1, 0, NULL, NULL, NULL, NULL`,
		PeerActive:       `'active', 1, 1, now(), NULL, NULL, NULL`,
		PeerRevoking:     `'revoking', 2, 1, now(), 'admin', now(), NULL`,
		PeerRevoked:      `'revoked', 2, 2, now(), 'admin', now(), now()`,
	}[status]
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($2, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($2) || md5($2), 'hex') FROM d RETURNING id, device_id)
		INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, last_used_at,
		                       status, generation, applied_generation, activated_at, revoke_reason, revoke_requested_at, revoked_at)
		SELECT d.user_id, d.id, k.id, $1, $3, ('10.8.0.' || $4::int || '/32')::inet, now() - make_interval(secs => $5), `+cols+`
		FROM d JOIN k ON k.device_id = d.id RETURNING id`,
		nodeID, uuid.NewString()+"@example.com", poolID, host, idle.Seconds()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func peerStatus(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) PeerStatus {
	t.Helper()
	p, err := GetPeer(context.Background(), pool, id, false)
	if err != nil {
		t.Fatal(err)
	}
	return p.Status
}

// idleFor is how long ago the peer's idle clock started.
func idleFor(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) time.Duration {
	t.Helper()
	var secs float64
	if err := pool.QueryRow(context.Background(), `SELECT extract(epoch FROM now() - last_used_at)::float8 FROM vpn_peers WHERE id = $1`, id).
		Scan(&secs); err != nil {
		t.Fatal(err)
	}
	return time.Duration(secs * float64(time.Second))
}

// TestIdleSweepOnlyOnNodesThatReport: a peer nobody used for the TTL is
// revoked when its node reports now, and left alone on every node that does
// not, whatever the reason.
func TestIdleSweepOnlyOnNodesThatReport(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	fresh := (StreamFreshness - 20*time.Second).Seconds()
	stale := (StreamFreshness + 20*time.Second).Seconds()
	cases := []struct {
		name  string
		set   string
		args  []any
		swept bool
	}{
		{"reporting", reporting, nil, true},
		{"reporting, heartbeat and stream just inside the window",
			`health = 'healthy', last_heartbeat_at = now() - make_interval(secs => $2), stream_gateway = 'gw-1',
			 stream_seen_at = now() - make_interval(secs => $2)`, []any{fresh}, true},
		// Still "healthy" because no health sweep ran: the Core was down,
		// or the row came from a backup.
		{"healthy with an old heartbeat",
			`health = 'healthy', last_heartbeat_at = now() - make_interval(secs => $2), stream_gateway = 'gw-1', stream_seen_at = now()`,
			[]any{stale}, false},
		{"healthy with a heartbeat from yesterday and the marker of a dead gateway",
			`health = 'healthy', last_heartbeat_at = now() - interval '26 hours', stream_gateway = 'gw-1',
			 stream_seen_at = now() - interval '26 hours'`, nil, false},
		{"healthy without any heartbeat",
			`health = 'healthy', last_heartbeat_at = NULL, stream_gateway = 'gw-1', stream_seen_at = now()`, nil, false},
		{"heartbeats missed",
			`health = 'unhealthy', health_reason = 'heartbeat_missed', last_heartbeat_at = now() - interval '10 minutes'`, nil, false},
		// The Agent is connected and sends heartbeats, but cannot use the panel.
		{"engine down, heartbeats and stream fresh",
			`health = 'unhealthy', health_reason = 'engine_down', last_heartbeat_at = now(), stream_gateway = 'gw-1', stream_seen_at = now()`, nil, false},
		{"engine degraded, heartbeats and stream fresh",
			`health = 'unhealthy', health_reason = 'engine_degraded', last_heartbeat_at = now(), stream_gateway = 'gw-1', stream_seen_at = now()`, nil, false},
		{"enrolled again, no heartbeat yet",
			`health = 'unknown', last_heartbeat_at = NULL, stream_gateway = 'gw-1', stream_seen_at = now()`, nil, false},
		// Handshakes arrive on the stream only.
		{"healthy, stream closed",
			`health = 'healthy', last_heartbeat_at = now(), stream_gateway = NULL, stream_seen_at = NULL`, nil, false},
		{"healthy, stream marker stale",
			`health = 'healthy', last_heartbeat_at = now(), stream_gateway = 'gw-1', stream_seen_at = now() - make_interval(secs => $2)`,
			[]any{stale}, false},
	}
	peers := make([]uuid.UUID, len(cases))
	nodes := make([]uuid.UUID, len(cases))
	want := 0
	for i, c := range cases {
		nodes[i] = statusNode(t, pool, c.set, c.args...)
		peers[i] = peerOn(t, pool, nodes[i], PeerActive, 2, 2*sweepTTL)
		if c.swept {
			want++
		}
	}
	// A peer in use on a reporting node stays, as before.
	inUse := peerOn(t, pool, nodes[0], PeerActive, 3, sweepTTL-time.Minute)

	n, err := SweepIdlePeers(ctx, pool, sweepTTL)
	if err != nil || n != want {
		t.Fatalf("sweep: %d %v, want %d", n, err, want)
	}
	for i, c := range cases {
		if got := peerStatus(t, pool, peers[i]) == PeerRevoking; got != c.swept {
			t.Errorf("%s: revoked=%v, want %v", c.name, got, c.swept)
		}
	}
	if peerStatus(t, pool, inUse) != PeerActive {
		t.Error("a peer used within the TTL was revoked")
	}
	var reasons int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peers WHERE status = 'revoking' AND revoke_reason = $1`, RevokeIdle).Scan(&reasons); err != nil || reasons != want {
		t.Fatalf("revoked as idle: %d %v", reasons, err)
	}

	// The gate alone protects a peer only while its node is away: once the
	// node reports again with its old clocks, they count. (The heartbeat
	// that ends a long gap restarts them in the same transaction; the tests
	// of internal/nodes drive that.)
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET `+reporting+` WHERE node_id = ANY($1)`, nodes); err != nil {
		t.Fatal(err)
	}
	if n, err := SweepIdlePeers(ctx, pool, sweepTTL); err != nil || n != len(cases)-want {
		t.Fatalf("sweep after every node reports again: %d %v, want %d", n, err, len(cases)-want)
	}
}

// TestIdleSweepCountsHandshakesOnReportingNodes: on a reporting node the
// latest handshake still decides, as before.
func TestIdleSweepCountsHandshakesOnReportingNodes(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := statusNode(t, pool, reporting)
	used := peerOn(t, pool, node, PeerActive, 2, 2*sweepTTL)
	unused := peerOn(t, pool, node, PeerActive, 3, 2*sweepTTL)
	for peer, ago := range map[uuid.UUID]time.Duration{used: sweepTTL - time.Minute, unused: sweepTTL + time.Minute} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason)
			SELECT id, user_id, device_id, node_id, now() - make_interval(secs => $2), now() - make_interval(secs => $2),
			       now() - make_interval(secs => $2), $3 FROM vpn_peers WHERE id = $1`, peer, ago.Seconds(), sessions.EndTimeout); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := SweepIdlePeers(ctx, pool, sweepTTL); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if peerStatus(t, pool, used) != PeerActive || peerStatus(t, pool, unused) != PeerRevoking {
		t.Fatalf("used %s, unused %s", peerStatus(t, pool, used), peerStatus(t, pool, unused))
	}
}

func TestLockAndRestartIdleClocks(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := statusNode(t, pool, reporting)
	other := statusNode(t, pool, reporting)
	active := peerOn(t, pool, node, PeerActive, 2, 2*sweepTTL)
	provisioningPeer := peerOn(t, pool, node, PeerProvisioning, 3, 2*sweepTTL)
	revoking := peerOn(t, pool, node, PeerRevoking, 4, 2*sweepTTL)
	revoked := peerOn(t, pool, node, PeerRevoked, 5, 2*sweepTTL)
	elsewhere := peerOn(t, pool, other, PeerActive, 2, 2*sweepTTL)
	// A connect in a transaction that started later touched this one first.
	ahead := peerOn(t, pool, node, PeerActive, 6, -time.Minute)

	var locked []uuid.UUID
	var restarted int
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		if locked, err = LockIdleClocks(ctx, tx, node); err != nil {
			return err
		}
		restarted, err = RestartIdleClocks(ctx, tx, locked)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(locked) != 3 || restarted != 3 {
		t.Fatalf("locked %d and restarted %d clocks, want the active and provisioning peers (3)", len(locked), restarted)
	}
	for i := 1; i < len(locked); i++ {
		if locked[i-1].String() >= locked[i].String() {
			t.Fatalf("peers are not locked in ID order: %v", locked)
		}
	}
	for name, p := range map[string]uuid.UUID{"active": active, "provisioning": provisioningPeer} {
		if d := idleFor(t, pool, p); d < 0 || d > time.Minute {
			t.Errorf("the %s peer's clock started %v ago, want it restarted", name, d)
		}
	}
	for name, p := range map[string]uuid.UUID{"revoking": revoking, "revoked": revoked, "another node's": elsewhere} {
		if d := idleFor(t, pool, p); d < sweepTTL {
			t.Errorf("the %s peer's clock was restarted (%v)", name, d)
		}
	}
	if d := idleFor(t, pool, ahead); d > -50*time.Second {
		t.Errorf("a clock ahead of the restart was moved back: %v", d)
	}
	// Nothing to restart: no statement at all (a nil transaction would panic).
	if n, err := RestartIdleClocks(ctx, nil, nil); err != nil || n != 0 {
		t.Fatalf("no peers: %d %v", n, err)
	}
	// The restarted peers are not idle any more; the others were never
	// candidates on this node.
	if n, err := SweepIdlePeers(ctx, pool, sweepTTL); err != nil || n != 1 || peerStatus(t, pool, elsewhere) != PeerRevoking {
		t.Fatalf("sweep after the restart: %d %v", n, err)
	}
}

// TestIdleSweepWaitsForNoHeartbeat: the sweep reads node status rows
// without locking them and skips locked peers, so neither a heartbeat that
// holds a status row nor a restart that holds a node's peers delays it, and
// it never sees a reporting node with the clocks from before its gap.
func TestIdleSweepWaitsForNoHeartbeat(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// A node that was away and whose heartbeat is being applied.
	back := statusNode(t, pool, `health = 'healthy', last_heartbeat_at = now() - interval '30 minutes', stream_gateway = 'gw-1', stream_seen_at = now()`)
	kept := peerOn(t, pool, back, PeerActive, 2, 2*sweepTTL)
	// A node that reported all along.
	steady := statusNode(t, pool, reporting)
	idle := peerOn(t, pool, steady, PeerActive, 2, 2*sweepTTL)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// The heartbeat's transaction (nodes.Service.Heartbeat, second run):
	// the node's peers, the restart, the status rows (the steady node's
	// only to show that the sweep does not wait for it), the new status.
	clocks, err := LockIdleClocks(ctx, tx, back)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := RestartIdleClocks(ctx, tx, clocks); err != nil || n != 1 {
		t.Fatalf("restart: %d %v", n, err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM vpn_node_status WHERE node_id = ANY($1) FOR UPDATE`, []uuid.UUID{back, steady}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE vpn_node_status SET last_heartbeat_at = now() WHERE node_id = $1`, back); err != nil {
		t.Fatal(err)
	}

	// Before the heartbeat commits: the steady node's idle peer goes, the
	// returning node is not reporting yet in the sweep's snapshot.
	if n, err := SweepIdlePeers(ctx, pool, sweepTTL); err != nil || n != 1 {
		t.Fatalf("sweep during a heartbeat: %d %v", n, err)
	}
	if peerStatus(t, pool, idle) != PeerRevoking || peerStatus(t, pool, kept) != PeerActive {
		t.Fatalf("during the heartbeat: idle %s, kept %s", peerStatus(t, pool, idle), peerStatus(t, pool, kept))
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// After it: the node reports, and its clocks are new.
	if n, err := SweepIdlePeers(ctx, pool, sweepTTL); err != nil || n != 0 || peerStatus(t, pool, kept) != PeerActive {
		t.Fatalf("sweep after the heartbeat: %d %v", n, err)
	}
}
