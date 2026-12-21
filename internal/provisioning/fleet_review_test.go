package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// Integration tests of the fixes of the ADR-0048 Phase 3 security review
// (B1, B2, S1, S2, L4). They skip without ROUTEVPN_TEST_DATABASE_URL.

// widePool opens a test database through a pool wide enough for the
// concurrent sessions of a test (the default is the CPU count, at least
// 4): blocked transactions, the creators and the poller each hold one.
func widePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	_, dsn := dbtest.NewMigratedPool(t)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 20
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// lockWaiters counts the sessions of the test's database that wait for a
// lock (row, transaction or advisory).
func lockWaiters(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitForWaiters polls until at least n sessions wait for a lock.
func waitForWaiters(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for lockWaiters(t, pool) < n {
		if time.Now().After(deadline) {
			t.Fatalf("fewer than %d sessions wait for a lock", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// holdInstallation inserts, in a transaction it leaves open, a live fleet
// installation of the device on the node: a creator that inserts the same
// (device, node, engine) waits for it at the unique index, after it has
// read the device as eligible. The returned function rolls it back.
func holdInstallation(t *testing.T, pool *pgxpool.Pool, node uuid.UUID, c fleetCustomer) func() {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address, not_after)
		SELECT $1, $2, $3, $4, 'fleet', a.pool_id, a.address, now() + interval '1 day'
		FROM device_addresses a WHERE a.device_id = $2 AND a.family = 4 AND a.released_at IS NULL`,
		c.user, c.device, c.key, node); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { _ = tx.Rollback(ctx) }) }
	t.Cleanup(release)
	return release
}

// jobOf returns the newest queued job of the kind whose payload matches
// (a JSON containment test), as the queue would hand it to a handler.
func jobOf(t *testing.T, pool *pgxpool.Pool, kind, contains string) (*queue.Job, time.Duration) {
	t.Helper()
	var id uuid.UUID
	var payload []byte
	var delay float64
	if err := pool.QueryRow(context.Background(), `SELECT id, payload, extract(epoch FROM run_at - created_at)::float8 FROM jobs
		WHERE kind = $1 AND payload @> $2::jsonb ORDER BY created_at DESC LIMIT 1`, kind, contains).Scan(&id, &payload, &delay); err != nil {
		t.Fatalf("job %s %s: %v", kind, contains, err)
	}
	return &queue.Job{ID: id, Kind: kind, Payload: payload, Attempt: 1, MaxAttempts: 20}, time.Duration(delay * float64(time.Second))
}

func liveFleetCount(t *testing.T, pool *pgxpool.Pool, device uuid.UUID) int {
	t.Helper()
	return len(fleetRows(t, pool, device))
}

// TestFleetRevocationCatchesConcurrentCreators (B1): a creator that read
// the device as eligible and is still open when the entitlement changes
// leaves no live installation once the revocation and its follow-up ran.
//
//   - Suspension: the creator (the device job) holds the account FOR SHARE,
//     so the suspension waits for it; the revocation job, queued in the
//     suspension's transaction, then sees the new row and revokes it.
//   - Data limit (no row lock covers usage_terms): the revocation job runs
//     while the creator is still open and finds nothing; the creator then
//     commits a live row for a device over its limit, and the follow-up
//     device job (FleetRevokeFollowUp later) revokes it.
//   - Creation time no longer matters for fleet rows: an installation
//     created after RequestedAt is revoked (the old cut-off skipped it).
func TestFleetRevocationCatchesConcurrentCreators(t *testing.T) {
	pool := widePool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	p, err := NewProvisioner(pool, &readyAgent{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Fleet = fleetAll

	// Suspension during an open device job.
	a := newFleetCustomer(t, pool, false, true)
	release := holdInstallation(t, pool, node, a)
	created := make(chan error, 1)
	go func() {
		_, err := ReconcileFleetDevices(ctx, pool, fleetAll, []uuid.UUID{a.device})
		created <- err
	}()
	waitForWaiters(t, pool, 1) // the creator waits at the unique index
	suspended := make(chan error, 1)
	go func() {
		suspended <- pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`, a.user); err != nil {
				return err
			}
			return EnqueueRevokePeers(ctx, tx, RevokePeers{UserID: &a.user, Reason: ReasonAccountSuspended})
		})
	}()
	waitForWaiters(t, pool, 2) // the suspension waits for the creator's FOR SHARE
	release()
	if err := <-created; err != nil {
		t.Fatalf("creator: %v", err)
	}
	if err := <-suspended; err != nil {
		t.Fatalf("suspension: %v", err)
	}
	if n := liveFleetCount(t, pool, a.device); n != 1 {
		t.Fatalf("the creator committed %d installations, want 1", n)
	}
	job, _ := jobOf(t, pool, KindRevokePeers, `{"user_id": "`+a.user.String()+`"}`)
	if err := p.Handle(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n := liveFleetCount(t, pool, a.device); n != 0 {
		t.Fatalf("live installations after the revocation: %d", n)
	}
	hist := fleetHistory(t, pool, a.device)
	if len(hist) != 1 || hist[0].RevokeReason == nil || *hist[0].RevokeReason != ReasonAccountSuspended {
		t.Fatalf("revoked installation: %+v", hist)
	}
	if c := lastChange(t, pool, hist[0].ID); c.Kind != ChangeRemove || c.Priority != PriorityEnforcement {
		t.Fatalf("remove change: %+v", c)
	}
	follow, delay := jobOf(t, pool, KindFleetReconcileDevice, `{"user_id": "`+a.user.String()+`", "reason": "revoked"}`)
	if delay < FleetRevokeFollowUp-time.Second || FleetRevokeFollowUp <= FleetCreatorTxTimeout {
		t.Fatalf("follow-up delay %v (creators are bounded to %v)", delay, FleetCreatorTxTimeout)
	}
	if err := p.Handle(ctx, follow); err != nil {
		t.Fatal(err)
	}

	// The data limit, which no creator locks: the follow-up catches it.
	b := newFleetCustomer(t, pool, false, true)
	release = holdInstallation(t, pool, node, b)
	go func() {
		_, err := ReconcileFleetDevices(ctx, pool, fleetAll, []uuid.UUID{b.device})
		created <- err
	}()
	waitForWaiters(t, pool, 1)
	if _, err := pool.Exec(ctx, `INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes, exceeded_at)
		VALUES ($1, 0, 2000000, 1000000, now())`, b.sub); err != nil {
		t.Fatal(err)
	}
	runJob(t, ctx, p, KindRevokePeers, RevokePeers{UserID: &b.user, Reason: ReasonBandwidthExceeded, RequestedAt: time.Now()})
	release()
	if err := <-created; err != nil {
		t.Fatalf("creator: %v", err)
	}
	if n := liveFleetCount(t, pool, b.device); n != 1 {
		t.Fatalf("the late creator committed %d installations, want 1 (the race the follow-up covers)", n)
	}
	follow, _ = jobOf(t, pool, KindFleetReconcileDevice, `{"user_id": "`+b.user.String()+`", "reason": "revoked"}`)
	if err := p.Handle(ctx, follow); err != nil {
		t.Fatal(err)
	}
	if n := liveFleetCount(t, pool, b.device); n != 0 {
		t.Fatalf("live installations after the follow-up: %d", n)
	}
	if h := fleetHistory(t, pool, b.device); len(h) != 1 || *h[0].RevokeReason != ReasonBandwidthExceeded {
		t.Fatalf("follow-up revocation: %+v", h)
	}

	// Created after RequestedAt: revoked by eligibility, whatever the time.
	c := newFleetCustomer(t, pool, false, true)
	requested := time.Now().Add(-time.Hour)
	if run := reconcile(t, pool, fleetAll); run.Created != 1 {
		t.Fatalf("install: %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'user' WHERE id = $1`,
		c.device); err != nil {
		t.Fatal(err)
	}
	runJob(t, ctx, p, KindRevokePeers, RevokePeers{DeviceID: &c.device, Reason: ReasonDeviceRevoked, RequestedAt: requested})
	if n := liveFleetCount(t, pool, c.device); n != 0 {
		t.Fatalf("an installation created after RequestedAt survived: %d", n)
	}
	// A key-level revocation queues its follow-up for the key's device; an
	// entitled device's installations stay.
	d := newFleetCustomer(t, pool, false, true)
	if run := reconcile(t, pool, fleetAll); run.Created != 1 {
		t.Fatalf("install: %+v", run)
	}
	runJob(t, ctx, p, KindRevokePeers, RevokePeers{DeviceKeyID: &d.key, Reason: ReasonKeyRotated, RequestedAt: time.Now()})
	if n := liveFleetCount(t, pool, d.device); n != 1 {
		t.Fatalf("an entitled device lost its installation: %d", n)
	}
	jobOf(t, pool, KindFleetReconcileDevice, `{"device_id": "`+d.device.String()+`", "reason": "revoked"}`)
}

// TestBoundFleetTx (B1): creator transactions carry the statement and
// transaction timeouts, which end with the transaction, and PostgreSQL
// enforces a transaction_timeout set inside the transaction.
func TestBoundFleetTx(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	inTx(t, pool, func(tx pgx.Tx) error {
		if err := boundFleetTx(ctx, tx); err != nil {
			return err
		}
		var st, tt string
		if err := tx.QueryRow(ctx, `SELECT current_setting('statement_timeout'), current_setting('transaction_timeout')`).Scan(&st, &tt); err != nil {
			return err
		}
		if st != "5s" || tt != "8s" {
			t.Errorf("timeouts %s %s", st, tt)
		}
		return nil
	})
	var tt string
	if err := pool.QueryRow(ctx, `SELECT current_setting('transaction_timeout')`).Scan(&tt); err != nil || tt != "0" {
		t.Fatalf("after the transaction: %q %v", tt, err)
	}
	// The server ends the session on a transaction timeout (FATAL 25P04),
	// which the client sees as that error or as a closed connection.
	start := time.Now()
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('transaction_timeout', '300ms', true)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `SELECT pg_sleep(5)`)
		return err
	})
	if err == nil || time.Since(start) > 4*time.Second {
		t.Fatalf("a transaction past its transaction_timeout: %v after %v", err, time.Since(start))
	}
}

// TestFleetPendingLimitUnderConcurrency (L4): device jobs that run at the
// same time cannot pass the node's pending limit together.
func TestFleetPendingLimitUnderConcurrency(t *testing.T) {
	pool := widePool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	s := FleetSettings{Mode: FleetModeAll, PendingLimit: 3}
	jobs := make([][]uuid.UUID, 4)
	var first fleetCustomer
	for i := range jobs {
		for j := range 2 {
			c := newFleetCustomer(t, pool, false, true)
			if i == 0 && j == 0 {
				first = c
			}
			jobs[i] = append(jobs[i], c.device)
		}
	}
	// The first job blocks after its count, at its first insert; the
	// others queue at the node's creation lock.
	release := holdInstallation(t, pool, node, first)
	errs := make(chan error, len(jobs))
	go func() {
		_, err := ReconcileFleetDevices(ctx, pool, s, jobs[0])
		errs <- err
	}()
	waitForWaiters(t, pool, 1)
	for _, devs := range jobs[1:] {
		go func() {
			_, err := ReconcileFleetDevices(ctx, pool, s, devs)
			errs <- err
		}()
	}
	waitForWaiters(t, pool, len(jobs))
	release()
	for range jobs {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	var pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peers WHERE node_id = $1 AND scope = 'fleet' AND status = 'provisioning'`,
		node).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 3 {
		t.Fatalf("%d provisioning installations, want the limit 3", pending)
	}
	// The periodic run respects it too.
	if run, err := ReconcileFleet(ctx, pool, s, logger.Discard()); err != nil || run.Created != 0 || run.Gated[fleetGateThrottled] != 1 {
		t.Fatalf("periodic run at the limit: %+v %v", run, err)
	}
}

// holdCreationLocks takes the nodes' creation locks (lockFleetCreation)
// in a transaction it leaves open; the returned function rolls it back.
func holdCreationLocks(t *testing.T, pool *pgxpool.Pool, nodes ...uuid.UUID) func() {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if err := lockFleetCreation(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
	}
	var once sync.Once
	release := func() { once.Do(func() { _ = tx.Rollback(ctx) }) }
	t.Cleanup(release)
	return release
}

// TestFleetDeviceJobLocksOnlyMissingNodes (Phase 3 load test, finding 3):
// a device job takes a node's creation lock only on a node where one of
// its devices misses an installation, one short transaction per node, so
// jobs with nothing to create (a renewal, a revocation's follow-up) never
// queue behind the reconciler or each other. Each job here must finish
// while another transaction holds the creation locks of the nodes it has
// nothing to create on (before the fix, it waited at the first node's
// lock until its deadline).
func TestFleetDeviceJobLocksOnlyMissingNodes(t *testing.T) {
	pool := widePool(t)
	ctx := context.Background()
	n1, n2 := readyFleetNode(t, pool), readyFleetNode(t, pool)
	c := newFleetCustomer(t, pool, false, true)
	if run := reconcile(t, pool, fleetAll); run.Created != 2 {
		t.Fatalf("install: %+v", run)
	}
	job := func(devices ...uuid.UUID) (FleetDeviceRun, error) {
		jctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return ReconcileFleetDevices(jctx, pool, fleetAll, devices)
	}

	// Nothing missing: no creation lock, also when the job renews.
	release := holdCreationLocks(t, pool, n1, n2)
	if out, err := job(c.device); err != nil || out != (FleetDeviceRun{}) {
		t.Fatalf("nothing to do, the creation locks held elsewhere: %+v %v", out, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days' WHERE id = $1`, c.sub); err != nil {
		t.Fatal(err)
	}
	if out, err := job(c.device); err != nil || out != (FleetDeviceRun{Renewed: 2}) {
		t.Fatalf("renewal only, the creation locks held elsewhere: %+v %v", out, err)
	}
	release()

	// Missing on the second node only: the first node's lock is not taken.
	d := newFleetCustomer(t, pool, false, true)
	installFleet(t, pool, n1, d.fleetDevice, PeerActive, nil)
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers p SET not_after = s.ends_at FROM subscriptions s
		WHERE p.device_id = $1 AND s.id = $2`, d.device, d.sub); err != nil {
		t.Fatal(err)
	}
	release = holdCreationLocks(t, pool, n1)
	out, err := job(d.device)
	if err != nil || out != (FleetDeviceRun{Created: 1}) {
		t.Fatalf("missing on the second node, the first node's lock held elsewhere: %+v %v", out, err)
	}
	if rows := fleetRows(t, pool, d.device); rows[n1] == nil || rows[n2] == nil || rows[n2].Status != PeerProvisioning {
		t.Fatalf("installations: %v", rows)
	}
	release()

	// Missing on a node whose lock is held: the job waits for it (decision
	// 54) and creates once it is free; the pending limit is counted under it.
	e := newFleetCustomer(t, pool, false, true)
	release = holdCreationLocks(t, pool, n2)
	done := make(chan error, 1)
	go func() {
		out, err := ReconcileFleetDevices(ctx, pool, fleetAll, []uuid.UUID{e.device})
		if err == nil && out.Created != 2 {
			err = fmt.Errorf("created %d, want 2", out.Created)
		}
		done <- err
	}()
	waitForWaiters(t, pool, 1)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestFleetSyncHold (S2): nothing is created on, and no client is offered,
// a node that joined revision sync less than FleetSyncHold ago.
func TestFleetSyncHold(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	c := newFleetCustomer(t, pool, false, true)
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET created_at = now() - interval '9 minutes' WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	run := reconcile(t, pool, fleetAll)
	if run.Created != 0 || run.Eligible != 1 || run.Gated[fleetGateSyncHold] != 1 {
		t.Fatalf("in the hold: %+v", run)
	}
	if out, err := ReconcileFleetDevices(ctx, pool, fleetAll, []uuid.UUID{c.device}); err != nil || out.Created != 0 {
		t.Fatalf("device job in the hold: %+v %v", out, err)
	}
	if nodes, err := FleetUsableNodes(ctx, pool, "standard", nil, ""); err != nil || len(nodes) != 0 {
		t.Fatalf("usable nodes in the hold: %+v %v", nodes, err)
	}
	inTx(t, pool, func(tx pgx.Tx) error {
		a, err := ipam.DeviceFleetAddress(ctx, tx, c.device, ipam.IPv4)
		if err != nil {
			return err
		}
		_, err = CreateFleetPeer(ctx, tx, NewFleetPeer{UserID: c.user, DeviceID: c.device, DeviceKeyID: c.key, NodeID: node,
			PoolID: a.PoolID, Address: a.Address, NotAfter: time.Now().Add(time.Hour)})
		if !errors.Is(err, ErrPeerNotFound) {
			t.Errorf("connect in the hold: %v", err)
		}
		return nil
	})
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET created_at = now() - interval '11 minutes' WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != 1 {
		t.Fatalf("after the hold: %+v", run)
	}
	nodes, err := FleetUsableNodes(ctx, pool, "standard", nil, "")
	if err != nil || len(nodes) != 1 {
		t.Fatalf("usable nodes after the hold: %+v %v", nodes, err)
	}
	// The node's location, for the server list.
	var region, country, city string
	if err := pool.QueryRow(ctx, `SELECT region_code, country_code, city FROM vpn_nodes WHERE id = $1`, node).
		Scan(&region, &country, &city); err != nil {
		t.Fatal(err)
	}
	if n := nodes[0]; n.NodeID != node || n.RegionCode != region || n.CountryCode != country || n.City != city || city == "" {
		t.Fatalf("usable node: %+v, want %s %s %s", n, region, country, city)
	}
}

// TestFleetNodeOptOut (S1): a capable node gets nothing until an operator
// opts it in, and opting it out revokes its installations (node_drained,
// priority 0) at the reconciler's pace; the node's sync class follows.
func TestFleetNodeOptOut(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	c := newFleetCustomer(t, pool, false, true)
	if class, err := NodeSyncClass(ctx, pool, node); err != nil || class != NodeClassFleet {
		t.Fatalf("class: %q %v", class, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET fleet_enabled = false WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if class, _ := NodeSyncClass(ctx, pool, node); class != NodeClassStandard {
		t.Fatalf("class opted out: %q", class)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != 0 || run.Eligible != 0 {
		t.Fatalf("opted out: %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET fleet_enabled = true WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != 1 {
		t.Fatalf("opted in: %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET fleet_enabled = false WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if run := reconcile(t, pool, fleetAll); run.Revoked != 1 {
		t.Fatalf("opted out again: %+v", run)
	}
	h := fleetHistory(t, pool, c.device)
	if len(h) != 1 || h[0].Status != PeerRevoking || *h[0].RevokeReason != RevokeNodeDrained {
		t.Fatalf("installation: %+v", h)
	}
	if ch := lastChange(t, pool, h[0].ID); ch.Kind != ChangeRemove || ch.Priority != PriorityNormal {
		t.Fatalf("change: %+v", ch)
	}
	if class, _ := NodeSyncClass(ctx, pool, uuid.New()); class != NodeClassStandard {
		t.Fatalf("unknown node class: %q", class)
	}
}

// bruteCoverage is the coverage count of step 3D: one row per (eligible
// device, serving eligible node) pair. The tests compare the linear count
// with it.
func bruteCoverage(t *testing.T, pool *pgxpool.Pool, nodes []uuid.UUID) (missing, gap int64) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `
		SELECT count(*) FILTER (WHERE p.id IS NULL),
		       count(*) FILTER (WHERE (p.id IS NULL OR p.status <> 'active') AND st.health = 'healthy')
		FROM (SELECT d.id AS device_id, k.id AS key_id, s.tier, s.allowed_regions`+fleetDevicesFrom(1)+`) s
		JOIN vpn_nodes n ON n.id = ANY($2::uuid[]) AND `+fleetServesSQL+`
		JOIN vpn_node_status st ON st.node_id = n.id
		LEFT JOIN vpn_peers p ON p.device_id = s.device_id AND p.node_id = n.id AND p.engine_id = $3 AND p.device_key_id = s.key_id
		     AND p.scope = 'fleet' AND p.status IN ('provisioning', 'active')`,
		FleetModeAll, nodes, DefaultEngineID).Scan(&missing, &gap); err != nil {
		t.Fatal(err)
	}
	return missing, gap
}

// TestFleetCoverageIsLinear (B2): the coverage count equals the pairwise
// count of step 3D over devices of several tiers and regions, nodes in
// several regions, healthy or not, with provisioning and active
// installations; its plan never handles a row per (device, node) pair;
// the vpn_fleet_health task stores what it measured.
func TestFleetCoverageIsLinear(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	const nNodes, nDevices = 8, 120
	nodes := make([]uuid.UUID, nNodes)
	for i := range nodes {
		nodes[i] = readyFleetNode(t, pool)
		region := []string{"sg", "de", "us"}[i%3]
		tiers := []string{"{standard}", "{standard,premium}"}[i%2]
		if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET region_code = $2, tiers = $3::text[] WHERE id = $1`, nodes[i], region, tiers); err != nil {
			t.Fatal(err)
		}
		if i%4 == 3 {
			if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET health = 'unhealthy', health_reason = 'heartbeat_missed' WHERE node_id = $1`,
				nodes[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range nDevices {
		c := newFleetCustomer(t, pool, false, true)
		tier := []string{"standard", "premium"}[i%2]
		regions := []string{"{}", "{sg}", "{de,us}"}[i%3]
		if _, err := pool.Exec(ctx, `UPDATE subscriptions SET tier = $2, allowed_regions = $3::text[] WHERE id = $1`, c.sub, tier, regions); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step string) FleetHealth {
		t.Helper()
		h, err := ReadFleetHealth(ctx, pool, fleetAll)
		if err != nil {
			t.Fatal(err)
		}
		m, g := bruteCoverage(t, pool, nodes)
		if h.Missing != m || h.CoverageGap != g {
			t.Fatalf("%s: missing %d gap %d, pairwise %d %d", step, h.Missing, h.CoverageGap, m, g)
		}
		return h
	}
	if h := check("nothing installed"); h.Missing == 0 {
		t.Fatal("no wanted pairs")
	}
	// Install part of it (two runs: some stay provisioning, some active).
	reconcile(t, pool, FleetSettings{Mode: FleetModeAll, PendingLimit: 40})
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'active', activated_at = now(), applied_generation = generation
		WHERE scope = 'fleet' AND status = 'provisioning' AND id IN (SELECT id FROM vpn_peers WHERE scope = 'fleet' ORDER BY id LIMIT 150)`); err != nil {
		t.Fatal(err)
	}
	h := check("partly installed")
	if h.Missing == 0 || h.CoverageGap < h.Missing {
		t.Fatalf("partly installed: %+v", h)
	}

	// The plan: no node handles more rows than devices plus installations
	// (the pairwise join handles devices x nodes), and vpn_peers is probed
	// once per eligible device's key at most.
	if maxRows, _ := checkCoveragePlan(t, pool, dsn, nodes, nDevices); maxRows*2 > float64(nDevices*nNodes) {
		t.Fatalf("a plan node handles %.0f rows, devices x nodes is %d", maxRows, nDevices*nNodes)
	}

	// The task stores it; mode off stores zeros.
	p, err := NewProvisioner(pool, &readyAgent{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := ReadStoredFleetHealth(ctx, pool); err != nil || st != nil {
		t.Fatalf("before the first run: %+v %v", st, err)
	}
	p.Fleet = fleetAll
	if err := p.fleetHealth(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStoredFleetHealth(ctx, pool)
	if err != nil || st == nil || st.Mode != FleetModeAll || st.Missing != h.Missing || st.CoverageGap != h.CoverageGap ||
		time.Since(st.MeasuredAt) > time.Minute {
		t.Fatalf("stored: %+v %v (want %+v)", st, err, h)
	}
	p.Fleet = fleetOff
	if err := p.fleetHealth(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := ReadStoredFleetHealth(ctx, pool); err != nil || st.Mode != FleetModeOff || st.Missing != 0 || st.CoverageGap != 0 {
		t.Fatalf("stored with the mode off: %+v %v", st, err)
	}
}

// TestFleetCoverageIsLinearUniform (Phase 3 load test, finding 1): the
// common case, every device on one tier with every region and every node
// serving it, so each device matches every node. The planner misjudged
// the devices x nodes join under the tier and region filter at a few
// rows and nested the per-device probe of vpn_peers under it, reading
// each device's installations once per node (the load test: 1.3 million
// probes for 65,000 devices, 200 x 2 already over the bound).
func TestFleetCoverageIsLinearUniform(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	const nNodes, nDevices = 3, 300
	nodes := make([]uuid.UUID, nNodes)
	for i := range nodes {
		nodes[i] = readyFleetNode(t, pool)
	}
	if n := bulkFleetDevices(t, pool, nDevices, 2); n != nDevices {
		t.Fatalf("made %d", n)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != nNodes*nDevices {
		t.Fatalf("created %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'active', activated_at = now(), applied_generation = generation
		WHERE scope = 'fleet' AND id IN (SELECT id FROM vpn_peers WHERE scope = 'fleet' ORDER BY id LIMIT 500)`); err != nil {
		t.Fatal(err)
	}
	h, err := ReadFleetHealth(ctx, pool, fleetAll)
	if err != nil {
		t.Fatal(err)
	}
	if m, g := bruteCoverage(t, pool, nodes); h.Missing != m || h.CoverageGap != g || m != 0 || g != nNodes*nDevices-500 {
		t.Fatalf("missing %d gap %d, pairwise %d %d", h.Missing, h.CoverageGap, m, g)
	}
	checkCoveragePlan(t, pool, dsn, nodes, nDevices)
}

// analyzeFleet vacuums the fleet statements' tables and refreshes their
// statistics, as autovacuum keeps them in production (an index scan
// otherwise also counts the dead versions a test's UPDATE left). It needs
// the owner: the application role's VACUUM and ANALYZE skip the tables
// with a warning only.
func analyzeFleet(t *testing.T, dsn string) {
	t.Helper()
	if _, err := dbtest.OwnerPool(t, dsn).Exec(context.Background(), `VACUUM (ANALYZE) vpn_peers, devices, users, subscriptions, device_keys,
		device_addresses, usage_terms, user_roles, vpn_nodes, vpn_node_status, vpn_node_sync`); err != nil {
		t.Fatal(err)
	}
}

// checkCoveragePlan runs EXPLAIN ANALYZE of the coverage statement over
// nodes, with fresh statistics as autovacuum keeps them in production, and
// fails when a plan node handles more rows than the eligible devices plus
// the fleet installations plus 4 x nodes, or when vpn_peers is probed more
// often than there are eligible devices (decision 50: one probe per
// eligible device's key). It returns the largest node's rows.
func checkCoveragePlan(t *testing.T, pool *pgxpool.Pool, dsn string, nodes []uuid.UUID, devices int) (maxRows, probes float64) {
	t.Helper()
	ctx := context.Background()
	analyzeFleet(t, dsn)
	var raw []byte
	if err := pool.QueryRow(ctx, `EXPLAIN (ANALYZE, FORMAT JSON) `+coverageSQL(), FleetModeAll, nodes, DefaultEngineID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var plan []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
		t.Fatalf("plan: %v", err)
	}
	var installs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peers WHERE scope = 'fleet'`).Scan(&installs); err != nil {
		t.Fatal(err)
	}
	maxRows, probes = plan[0].Plan.maxRows(), plan[0].Plan.probes("vpn_peers")
	t.Logf("coverage plan: largest node %.0f rows, vpn_peers probed %.0f times (devices %d, installations %d, nodes %d)",
		maxRows, probes, devices, installs, len(nodes))
	if bound := float64(devices + installs + 4*len(nodes)); maxRows > bound || probes > float64(devices) {
		t.Fatalf("a plan node handles %.0f rows (bound %.0f: devices %d, installations %d, nodes %d), vpn_peers probed %.0f times; plan: %s",
			maxRows, bound, devices, installs, len(nodes), probes, raw)
	}
	return maxRows, probes
}

// renewalTracer records the renewal statements a pool runs (their SQL
// and arguments), in order.
type renewalTracer struct {
	mu    sync.Mutex
	stmts []tracedStatement
}

type tracedStatement struct {
	sql  string
	args []any
}

func (r *renewalTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "'renewed'") {
		r.mu.Lock()
		r.stmts = append(r.stmts, tracedStatement{sql: d.SQL, args: d.Args})
		r.mu.Unlock()
	}
	return ctx
}

func (*renewalTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestFleetRenewalSweepIsLinear (Phase 3 load test, finding 2): the
// renewal sweep renews every due installation once, soonest old not_after
// first, and a batch's statement handles rows of its own batch only. The
// first design re-read every installation still due and sorted it to keep
// FleetBatch per batch, so a mass renewal was quadratic (65 minutes at
// 1.3 million installations; an installation whose old not_after passed
// before its batch stopped on its node). Here 16,000 installations of
// 8,000 devices are due, about four batches; the first batch's statement,
// as the sweep ran it, is explained again with every installation due: no
// plan node may handle more rows than the batch itself (its devices or its
// FleetBatch installations, whichever is more) plus a small constant, so
// a scan of every eligible device (8,000) or every due installation
// (16,000) fails.
func TestFleetRenewalSweepIsLinear(t *testing.T) {
	_, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	tracer := &renewalTracer{}
	cfg.ConnConfig.Tracer = tracer
	cfg.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	const nNodes, nDevices = 2, 8000
	for range nNodes {
		readyFleetNode(t, pool)
	}
	if n := bulkFleetDevices(t, pool, nDevices, 2); n != nDevices {
		t.Fatalf("made %d", n)
	}
	if run := reconcile(t, pool, FleetSettings{Mode: FleetModeAll, PendingLimit: nDevices}); run.Created != nNodes*nDevices {
		t.Fatalf("created %+v", run)
	}
	// Every device's installations expire at a time of their own (some an
	// hour ago: the Agent has removed them, the row is still live), in no
	// relation to the IDs; then every subscription is extended.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET not_after = date_trunc('second', now()) - interval '1 hour'
		+ make_interval(mins => hashtext(device_id::text) & 4095) WHERE scope = 'fleet'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days'`); err != nil {
		t.Fatal(err)
	}
	type inst struct {
		id       uuid.UUID
		notAfter time.Time
	}
	rows, err := pool.Query(ctx, `SELECT id, not_after FROM vpn_peers WHERE scope = 'fleet' ORDER BY not_after, id`)
	if err != nil {
		t.Fatal(err)
	}
	before, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (inst, error) {
		var i inst
		err := r.Scan(&i.id, &i.notAfter)
		return i, err
	})
	if err != nil || len(before) != nNodes*nDevices {
		t.Fatalf("installations %d %v", len(before), err)
	}
	analyzeFleet(t, dsn)

	start := time.Now()
	n, err := RenewFleet(ctx, pool, fleetAll)
	if err != nil || n != nNodes*nDevices {
		t.Fatalf("renewed %d %v", n, err)
	}
	t.Logf("sweep: %d installations in %v, %d statements", n, time.Since(start), len(tracer.stmts))

	// Each once: generation 2, not_after = ends_at, one renewed event and
	// one priority-0 upsert at generation 2.
	var wrong, events, changes int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM vpn_peers p JOIN subscriptions s ON s.user_id = p.user_id
		 WHERE p.scope = 'fleet' AND (p.generation <> 2 OR p.not_after <> s.ends_at OR p.status <> 'provisioning')),
		(SELECT count(DISTINCT peer_id) FILTER (WHERE generation = 2) + count(*) - count(DISTINCT peer_id)
		 FROM vpn_peer_events WHERE event = 'renewed'),
		(SELECT count(DISTINCT peer_id) FILTER (WHERE generation = 2 AND priority = 0) + count(*) - count(DISTINCT peer_id)
		 FROM vpn_node_changes WHERE kind = 'upsert' AND generation > 1)`).Scan(&wrong, &events, &changes); err != nil {
		t.Fatal(err)
	}
	if wrong != 0 || events != nNodes*nDevices || changes != nNodes*nDevices {
		t.Fatalf("not renewed once: %d wrong rows, %d events, %d change rows", wrong, events, changes)
	}
	// Soonest first: the batches (one transaction, one timestamp each)
	// follow the old not_after.
	batchOf := map[uuid.UUID]time.Time{}
	rows, err = pool.Query(ctx, `SELECT peer_id, created_at FROM vpn_peer_events WHERE event = 'renewed'`)
	if err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error { batchOf[id] = at; return nil }); err != nil {
		t.Fatal(err)
	}
	batches := map[time.Time]bool{}
	var latest, latestEarlier time.Time // latest batch of the installations seen, and of those with an earlier not_after
	for i, in := range before {
		if i > 0 && in.notAfter.After(before[i-1].notAfter) {
			latestEarlier = latest
		}
		b := batchOf[in.id]
		batches[b] = true
		if b.Before(latestEarlier) {
			t.Fatalf("installation %s (old not_after %v) renewed before one with an earlier not_after", in.id, in.notAfter)
		}
		if b.After(latest) {
			latest = b
		}
	}
	if len(batches) < (nNodes*nDevices+FleetBatch-1)/FleetBatch {
		t.Fatalf("%d batches for %d installations", len(batches), nNodes*nDevices)
	}

	// The first batch's statement, with every installation due again.
	if len(tracer.stmts) == 0 {
		t.Fatal("no renewal statement traced")
	}
	first := tracer.stmts[0]
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	analyzeFleet(t, dsn)
	var raw []byte
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `EXPLAIN (ANALYZE, FORMAT JSON) `+first.sql, first.args...).Scan(&raw); err != nil {
			return err
		}
		return errRollback
	}); !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	var plan []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
		t.Fatalf("plan: %v", err)
	}
	batchDevices := 0
	if len(first.args) == 3 {
		if devs, ok := first.args[2].([]uuid.UUID); ok {
			batchDevices = len(devs)
		}
	}
	// The change rows' sync check (EXISTS on vpn_node_sync, one probe of
	// a table of one row per sync node for each row written, as every
	// change writer does) costs written rows x sync nodes, whatever is
	// still due; it is left out of the bound and logged.
	maxRows, syncCheck := plan[0].Plan.maxRowsExcept("vpn_node_sync"), plan[0].Plan.maxRows()
	t.Logf("first batch: the change rows' sync check handles %.0f rows (%d sync nodes)", syncCheck, nNodes)
	bound := max(batchDevices, FleetBatch) + 16
	t.Logf("first batch (%d devices) with %d installations due: largest plan node %.0f rows (bound %d)", batchDevices,
		nNodes*nDevices, maxRows, bound)
	if maxRows > float64(bound) {
		t.Fatalf("a renewal batch of %d devices handles %.0f rows with %d installations due (bound %d); plan: %s", batchDevices,
			maxRows, nNodes*nDevices, bound, raw)
	}
}

// TestFleetRenewalSweepBatches: a device with more installations due than
// a batch is renewed in several statements; a sweep and device jobs that
// run at the same time renew each installation once (the sweep's UPDATE
// checks the due condition again on the locked row); mode off renews
// nothing.
func TestFleetRenewalSweepBatches(t *testing.T) {
	pool := widePool(t)
	ctx := context.Background()
	const nNodes = 3
	for range nNodes {
		readyFleetNode(t, pool)
	}
	c := newFleetCustomer(t, pool, false, true)
	if run := reconcile(t, pool, fleetAll); run.Created != nNodes {
		t.Fatalf("install: %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days' WHERE id = $1`, c.sub); err != nil {
		t.Fatal(err)
	}
	if n, err := RenewFleet(ctx, pool, fleetOff); err != nil || n != 0 {
		t.Fatalf("mode off: %d %v", n, err)
	}
	if n, err := RenewFleet(ctx, pool, FleetSettings{Mode: FleetModeAll, RenewBatch: 2}); err != nil || n != nNodes {
		t.Fatalf("one device, batch 2: %d %v", n, err)
	}
	for _, p := range fleetRows(t, pool, c.device) {
		if p.Generation != 2 {
			t.Fatalf("installation %s at generation %d", p.ID, p.Generation)
		}
	}

	// The sweep and the device jobs together.
	const nDevices = 60
	if n := bulkFleetDevices(t, pool, nDevices, 10); n != nDevices {
		t.Fatalf("made %d", n)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != nNodes*nDevices {
		t.Fatalf("install: %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT DISTINCT device_id FROM vpn_peers WHERE scope = 'fleet' ORDER BY device_id`)
	if err != nil {
		t.Fatal(err)
	}
	devices, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var renewed int64
	var wg sync.WaitGroup
	errs := make(chan error, len(devices)+1)
	wg.Go(func() {
		n, err := RenewFleet(ctx, pool, FleetSettings{Mode: FleetModeAll, RenewBatch: 9})
		mu.Lock()
		renewed += n
		mu.Unlock()
		errs <- err
	})
	for i := len(devices) - 1; i >= 0; i-- {
		wg.Go(func() {
			out, err := ReconcileFleetDevices(ctx, pool, fleetAll, devices[i:i+1])
			mu.Lock()
			renewed += out.Renewed
			mu.Unlock()
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	total := int64(nNodes * (nDevices + 1))
	var twice, events int64
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM vpn_peers p JOIN subscriptions s ON s.user_id = p.user_id
		 WHERE p.scope = 'fleet' AND (p.not_after <> s.ends_at OR p.generation <> CASE WHEN p.device_id = $1 THEN 3 ELSE 2 END)),
		(SELECT count(*) FROM vpn_peer_events WHERE event = 'renewed')`, c.device).Scan(&twice, &events); err != nil {
		t.Fatal(err)
	}
	if renewed != total || twice != 0 || events != total+nNodes {
		t.Fatalf("renewed %d (want %d), %d installations not renewed exactly once, %d events", renewed, total, twice, events)
	}
}

// explainPlan runs EXPLAIN (ANALYZE, FORMAT JSON) of a read-only
// statement and returns its plan and the raw JSON.
func explainPlan(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) (planNode, []byte) {
	t.Helper()
	var raw []byte
	if err := pool.QueryRow(context.Background(), `EXPLAIN (ANALYZE, FORMAT JSON) `+sql, args...).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var plan []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
		t.Fatalf("plan: %v", err)
	}
	return plan[0].Plan, raw
}

// TestFleetRenewalDueIsLinear (security review of the load-test fixes,
// S-1): the two statements that read the whole due set once per sweep,
// the sweep's batch list (fleetRenewalBatchesSQL) and the renewal gauge
// (fleetRenewalDueSQL), are linear in devices and installations, with
// statistics, for one device class and for several, with nothing due and
// with every installation due: no plan node handles more rows than the
// eligible devices plus the installations plus a small constant, and
// vpn_peers is not probed more often than there are eligible devices.
func TestFleetRenewalDueIsLinear(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "uniform", true: "mixed"}[mixed], func(t *testing.T) {
			pool, dsn := dbtest.NewMigratedPool(t)
			ctx := context.Background()
			const nNodes, nDevices = 4, 1500
			for i := range nNodes {
				node := readyFleetNode(t, pool)
				if mixed {
					if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET region_code = $2, tiers = $3::text[] WHERE id = $1`, node,
						[]string{"sg", "de"}[i%2], []string{"{standard}", "{standard,premium}"}[i/2%2]); err != nil {
						t.Fatal(err)
					}
				}
			}
			if n := bulkFleetDevices(t, pool, nDevices, 2); n != nDevices {
				t.Fatalf("made %d", n)
			}
			if mixed {
				if _, err := pool.Exec(ctx, `UPDATE subscriptions SET
					tier = (ARRAY['standard', 'premium'])[1 + (hashtext(id::text) & 1)],
					allowed_regions = (ARRAY['{}', '{sg}', '{de}'])[1 + (hashtext(id::text) >> 1 & 1) + (hashtext(id::text) >> 2 & 1)]::text[]`); err != nil {
					t.Fatal(err)
				}
			}
			reconcile(t, pool, FleetSettings{Mode: FleetModeAll, PendingLimit: nDevices})
			var installs int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peers WHERE scope = 'fleet'`).Scan(&installs); err != nil {
				t.Fatal(err)
			}
			if installs < nDevices {
				t.Fatalf("only %d installations", installs)
			}
			check := func(state string, wantDue int) {
				t.Helper()
				analyzeFleet(t, dsn)
				for name, sql := range map[string]string{"batches": fleetRenewalBatchesSQL(), "due": fleetRenewalDueSQL()} {
					plan, raw := explainPlan(t, pool, sql, FleetModeAll)
					maxRows, probes := plan.maxRows(), plan.probes("vpn_peers")
					t.Logf("%s, %s: largest plan node %.0f rows, vpn_peers probed %.0f times (devices %d, installations %d)",
						state, name, maxRows, probes, nDevices, installs)
					if bound := float64(nDevices + installs + 16); maxRows > bound || probes > nDevices {
						t.Fatalf("%s, %s: a plan node handles %.0f rows (bound %.0f), vpn_peers probed %.0f times; plan: %s",
							state, name, maxRows, bound, probes, raw)
					}
				}
				if due, err := FleetRenewalDue(ctx, pool, fleetAll); err != nil || due != int64(wantDue) {
					t.Fatalf("%s: due %d %v, want %d", state, due, err, wantDue)
				}
			}
			check("nothing due", 0)
			if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days'`); err != nil {
				t.Fatal(err)
			}
			check("all due", installs)
		})
	}
}

// TestFleetRenewalNeverMovesBack (security review N-1): a sweep batch
// that read an installation as due at one ends_at, and then waits for
// its row while a device job renews it to a later ends_at, skips it (the
// generation changed) instead of moving not_after back.
func TestFleetRenewalNeverMovesBack(t *testing.T) {
	pool := widePool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	c := newFleetCustomer(t, pool, false, true)
	if run := reconcile(t, pool, fleetAll); run.Created != 1 {
		t.Fatalf("install: %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days' WHERE id = $1`, c.sub); err != nil {
		t.Fatal(err)
	}
	// The later renewal, open: the subscription extended again and the
	// installation renewed to it (as the device job does), not committed.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	var later time.Time
	if err := tx.QueryRow(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days' WHERE id = $1 RETURNING ends_at`,
		c.sub).Scan(&later); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE vpn_peers SET generation = generation + 1, not_after = $2 WHERE device_id = $1 AND scope = 'fleet'`,
		c.device, later); err != nil {
		t.Fatal(err)
	}
	type result struct {
		n   int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := RenewFleet(ctx, pool, fleetAll)
		done <- result{n, err}
	}()
	waitForWaiters(t, pool, 1) // the sweep's batch waits for the row
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.n != 0 {
		t.Fatalf("sweep: renewed %d %v, want 0 (the row changed under it)", r.n, r.err)
	}
	p := fleetRows(t, pool, c.device)[node]
	if p == nil || p.Generation != 2 || !p.NotAfter.Equal(later) {
		t.Fatalf("installation after the sweep: %+v, want generation 2 and not_after %v", p, later)
	}
}

// TestCreateForDevicesRechecksUnderLocks (security review N-3): the
// unlocked pre-check (fleetNodesMissing) only names nodes; a device
// revoked, or an account suspended, after it named the node gets nothing
// from the node's transaction, which reads the candidates again under the
// entitlement locks.
func TestCreateForDevicesRechecksUnderLocks(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	revoked, suspended, control := newFleetCustomer(t, pool, false, true), newFleetCustomer(t, pool, false, true),
		newFleetCustomer(t, pool, false, true)
	devices := []uuid.UUID{revoked.device, suspended.device, control.device}
	missing, err := fleetNodesMissing(ctx, pool, FleetModeAll, devices, []uuid.UUID{node})
	if err != nil || len(missing) != 1 || missing[0] != node {
		t.Fatalf("missing: %v %v", missing, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'user' WHERE id = $1`,
		revoked.device); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`, suspended.user); err != nil {
		t.Fatal(err)
	}
	for _, c := range []fleetCustomer{revoked, suspended} {
		if n, err := createForDevices(ctx, pool, fleetAll, []uuid.UUID{c.device}, node); err != nil || n != 0 {
			t.Fatalf("created %d %v for an ineligible device", n, err)
		}
		if len(fleetRows(t, pool, c.device)) != 0 {
			t.Fatal("an ineligible device got an installation")
		}
	}
	if n, err := createForDevices(ctx, pool, fleetAll, devices, node); err != nil || n != 1 || fleetRows(t, pool, control.device)[node] == nil {
		t.Fatalf("the eligible device: created %d %v", n, err)
	}
}

// errRollback ends a transaction a test only reads in.
var errRollback = errors.New("rollback")

// planNode is a node of an EXPLAIN (ANALYZE, FORMAT JSON) plan.
type planNode struct {
	Relation string     `json:"Relation Name"`
	Rows     float64    `json:"Actual Rows"`
	Loops    float64    `json:"Actual Loops"`
	Filtered float64    `json:"Rows Removed by Filter"`
	Joined   float64    `json:"Rows Removed by Join Filter"`
	Plans    []planNode `json:"Plans"`
}

// maxRows is the largest number of rows any node of the plan handled:
// the rows it returned and those its filters dropped, per loop (as
// EXPLAIN reports them) times loops.
func (n planNode) maxRows() float64 {
	m := (n.Rows + n.Filtered + n.Joined) * n.Loops
	for _, c := range n.Plans {
		m = max(m, c.maxRows())
	}
	return m
}

// probes is the number of scans of relation in the plan (loops summed).
func (n planNode) probes(relation string) float64 {
	var l float64
	if n.Relation == relation {
		l = n.Loops
	}
	for _, c := range n.Plans {
		l += c.probes(relation)
	}
	return l
}

// maxRowsExcept is maxRows without the scans of relation and the joins
// that read it directly.
func (n planNode) maxRowsExcept(relation string) float64 {
	if n.Relation == relation {
		return 0
	}
	m := (n.Rows + n.Filtered + n.Joined) * n.Loops
	for _, c := range n.Plans {
		if c.Relation == relation {
			m = 0
		}
	}
	for _, c := range n.Plans {
		m = max(m, c.maxRowsExcept(relation))
	}
	return m
}
