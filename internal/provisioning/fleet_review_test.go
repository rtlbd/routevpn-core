package provisioning

import (
	"context"
	"encoding/json"
	"errors"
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
	if nodes, err := FleetUsableNodes(ctx, pool, "standard", nil, ""); err != nil || len(nodes) != 1 {
		t.Fatalf("usable nodes after the hold: %+v %v", nodes, err)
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
	pool, _ := dbtest.NewMigratedPool(t)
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
	// (the pairwise join handles devices x nodes). With statistics, as
	// autovacuum keeps them in production.
	if _, err := pool.Exec(ctx, `ANALYZE vpn_peers, devices, users, subscriptions, device_keys, device_addresses, usage_terms, vpn_nodes,
		vpn_node_status`); err != nil {
		t.Fatal(err)
	}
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
	maxRows := plan[0].Plan.maxRows()
	if bound := float64(nDevices + installs + 4*nNodes); maxRows > bound || maxRows*2 > float64(nDevices*nNodes) {
		t.Fatalf("a plan node handles %.0f rows (devices %d, installations %d, nodes %d); plan: %s", maxRows, nDevices, installs, nNodes, raw)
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

// planNode is a node of an EXPLAIN (ANALYZE, FORMAT JSON) plan.
type planNode struct {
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
