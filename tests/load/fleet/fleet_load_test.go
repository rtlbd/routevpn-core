//go:build load

package fleet_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// TestFleetLoad is the Phase 3 fleet load test (ADR-0048 decision 41):
// FLEET_LOAD_DEVICES fleet-eligible devices (default 2,000) on
// FLEET_LOAD_NODES fleet nodes (default 5), up to 65,000 × 20 (1.3 million
// installations). See doc.go and docs/testing/load-testing.md.
//
// It drives the Core's own code: the node gateway (revision sync: sealing,
// deltas, snapshots, engine results) with one in-process sync Agent per
// node over mTLS gRPC; the provisioner's periodic tasks vpn_fleet_reconcile,
// vpn_fleet_health and vpn_fleet_renewal_sweep (run by the test under their
// production time limits); and the job queue runner with the provisioning
// handlers (revocation outbox, fleet device jobs). Accounts, subscriptions,
// devices, keys and fleet addresses are inserted in bulk (the state after
// each device's first fleet connect). The assertions are sanity checks
// (completeness, revocation, renewal, Agents equal to the database), not
// timing thresholds; the timings go into the results table.
func TestFleetLoad(t *testing.T) {
	dbtest.AdminURL(t) // skips without ROUTEVPN_TEST_DATABASE_URL
	cfg := loadSettings(t)
	rep := &report{}
	t.Cleanup(func() { rep.print(t, cfg.out) })
	s := newStack(t, cfg, rep)
	s.environment()

	start := time.Now()
	s.enrolNodes()
	rep.add("setup", "fleet nodes enrolled, healthy, in sync, first snapshot stored", "%d in %s", cfg.nodes, secs(time.Since(start)))
	start = time.Now()
	s.seedDevices(cfg.devices)
	rep.add("setup", "fleet-eligible devices inserted (accounts, subscriptions, keys, fleet addresses)", "%s in %s",
		count(int64(cfg.devices)), secs(time.Since(start)))

	s.backfill()
	rep.add("full scale", "dead rows vacuumed and planner statistics refreshed (VACUUM (ANALYZE) as the owner, as autovacuum would)", "%s", secs(s.analyze()))
	s.steadyState()
	s.explainAll()
	s.snapshot()
	s.sizes("after backfill")
	suspended := s.revocation()
	s.renewByJobs()
	if cfg.sweepRenewal {
		s.renewBySweep()
	} else {
		rep.add("renewal (sweep)", "skipped", "FLEET_LOAD_SWEEP_RENEWAL=0")
	}
	s.verifyAgents(suspended)
	s.sizes("at the end")
	s.gatewayCounters()
	rep.finish()
	if len(s.overran) > 0 {
		t.Errorf("periodic tasks passed their production time limits at this scale: %s", strings.Join(s.overran, "; "))
	}
}

// environment records the database server and the host.
func (s *stack) environment() {
	var version, sb, wm, wal, ecs string
	err := s.db.QueryRow(s.ctx, `SELECT current_setting('server_version'), current_setting('shared_buffers'),
		current_setting('work_mem'), current_setting('max_wal_size'), current_setting('effective_cache_size')`).
		Scan(&version, &sb, &wm, &wal, &ecs)
	s.must(err, "read server settings")
	s.rep.add("environment", "PostgreSQL", "%s (shared_buffers %s, work_mem %s, max_wal_size %s, effective_cache_size %s)",
		version, sb, wm, wal, ecs)
	s.rep.add("environment", "test process", "%s, %d CPUs, GOMAXPROCS %d", runtime.Version(), runtime.NumCPU(), runtime.GOMAXPROCS(0))
	s.rep.add("environment", "scale", "%s devices × %d nodes = %s wanted installations", count(int64(s.cfg.devices)), s.cfg.nodes,
		count(int64(s.cfg.devices*s.cfg.nodes)))
	s.rep.add("environment", "pools", "gateway %d, worker %d connections; worker concurrency %d", s.cfg.poolConnections,
		s.cfg.poolConnections, s.cfg.concurrency)
}

// seedDevices inserts n active accounts, each with an active subscription
// (tier standard, every region, 29 days left), one active device with a
// key and a live IPv4 fleet address, in batches.
func (s *stack) seedDevices(n int) {
	ctx := s.ctx
	var planID, poolID uuid.UUID
	s.must(s.db.QueryRow(ctx, `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('fleet-load', 'Fleet load', 30, 5)
		RETURNING id`).Scan(&planID), "insert plan")
	fp, err := ipam.GetFleetPool(ctx, s.db, ipam.IPv4, false)
	s.must(err, "IPv4 fleet pool")
	poolID = fp.ID
	const batch = 5000
	for done := 0; done < n; done += batch {
		k := min(batch, n-done)
		var made int
		s.must(s.db.QueryRow(ctx, `
			WITH u AS (INSERT INTO users (email, password_hash, status, email_verified_at)
			           SELECT 'fl' || ($2 + g) || '@example.com', '!', 'active', now() FROM generate_series(1, $1) g RETURNING id),
			s AS (INSERT INTO subscriptions (user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit,
			          tier, allowed_regions, starts_at, ends_at)
			      SELECT u.id, $3, 'active', 'admin', 'fleet-load', 'Fleet load', 30, 5, 'standard', '{}', now() - interval '1 day',
			             date_trunc('second', now()) + interval '29 days' FROM u RETURNING user_id),
			d AS (INSERT INTO devices (user_id, name, platform) SELECT user_id, 'd', 'android' FROM s RETURNING id),
			k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5(id::text) || md5(id::text), 'hex') FROM d
			      RETURNING device_id),
			a AS (INSERT INTO device_addresses (device_id, family, pool_id, address)
			      SELECT device_id, 4, $4, set_masklen('10.200.0.0'::inet + ($5 + row_number() OVER (ORDER BY device_id) - 1), 32) FROM k
			      RETURNING device_id)
			SELECT count(*) FROM a`, k, done, planID, poolID, 2+done).Scan(&made), "insert devices")
		if made != k {
			s.t.Fatalf("inserted %d devices, want %d", made, k)
		}
	}
}

// liveCounts counts the live fleet installations by status.
func (s *stack) liveCounts() (prov, active int64) {
	s.must(s.db.QueryRow(s.ctx, `SELECT count(*) FILTER (WHERE status = 'provisioning'), count(*) FILTER (WHERE status = 'active')
		FROM vpn_peers WHERE scope = 'fleet' AND status IN ('provisioning', 'active')`).Scan(&prov, &active), "count installations")
	return prov, active
}

// provisioningCount counts the provisioning fleet installations of the
// test's nodes (vpn_peers_node_live_idx, one probe per node).
func (s *stack) provisioningCount() int64 {
	var n int64
	s.must(s.db.QueryRow(s.ctx, `SELECT count(*) FROM vpn_peers WHERE node_id = ANY($1) AND status = 'provisioning' AND scope = 'fleet'`,
		s.nodeIDs).Scan(&n), "count provisioning installations")
	return n
}

func (s *stack) changes(action string) float64 {
	return metric(s.t, s.wkReg, "routevpn_vpn_fleet_reconcile_changes_total", map[string]string{"action": action})
}

// backfill runs vpn_fleet_reconcile from an empty fleet until every
// wanted installation is active. Each run creates up to the pending limit
// (4,096) per node; the next run starts once the Agents applied the
// previous batch (in production the task runs every minute).
func (s *stack) backfill() {
	t := s.t
	want := int64(s.cfg.devices * s.cfg.nodes)
	var runTimes, applyWaits []time.Duration
	var created []int64
	start := time.Now()
	maxRuns := int(want/int64(provisioning.FleetPendingLimit*s.cfg.nodes)) + 10
	var active int64
	for run := 1; ; run++ {
		before := s.changes("created")
		runTimes = append(runTimes, s.runTask("vpn_fleet_reconcile"))
		n := int64(s.changes("created") - before)
		created = append(created, n)
		applyWaits = append(applyWaits, s.waitFor("the Agents applied the batch", 10*time.Minute, 500*time.Millisecond,
			func() (bool, error) { return s.provisioningCount() == 0, nil }))
		_, active = s.liveCounts()
		if active == want {
			break
		}
		if n == 0 {
			t.Fatalf("backfill stalled after %d runs: %d of %d active; gated sync_hold %v, waiting_snapshot %v, throttled %v", run, active,
				want, metric(t, s.wkReg, "routevpn_vpn_fleet_nodes", map[string]string{"state": "sync_hold"}),
				metric(t, s.wkReg, "routevpn_vpn_fleet_nodes", map[string]string{"state": "waiting_snapshot"}),
				metric(t, s.wkReg, "routevpn_vpn_fleet_nodes", map[string]string{"state": "throttled"}))
		}
		if run == maxRuns {
			t.Fatalf("backfill not complete after %d runs: %d of %d active", run, active, want)
		}
	}
	total := time.Since(start)
	stats := s.tracer.takeStats()
	var sumRun time.Duration
	for _, d := range runTimes {
		sumRun += d
	}
	s.rep.add("backfill", "time to full coverage from an empty fleet (every installation active)", "**%s** (%s installations, %.0f/s)",
		secs(total), count(want), float64(want)/total.Seconds())
	s.rep.add("backfill", "vpn_fleet_reconcile runs needed", "%d (created per run: %v)", len(runTimes), created)
	s.rep.add("backfill", "vpn_fleet_reconcile run time", "%s; sum %s", dist(runTimes, secs), secs(sumRun))
	s.rep.add("backfill", "wait after a run until the Agents applied its batch", "%s", dist(applyWaits, secs))
	s.rep.add("backfill", "production estimate (one run a minute)", "about %d min: the pending limit (%d per node) lets one run create "+
		"at most %s installations", len(runTimes), provisioning.FleetPendingLimit, count(int64(provisioning.FleetPendingLimit*s.cfg.nodes)))
	s.stmtRows("backfill", stats, stmtInsert, stmtMissing, stmtPending, stmtUnwanted)

	d := s.runTask("vpn_fleet_health")
	h, err := provisioning.ReadStoredFleetHealth(s.ctx, s.db)
	s.must(err, "read fleet health")
	if h == nil || h.Missing != 0 || h.CoverageGap != 0 {
		t.Fatalf("fleet health after the backfill: %+v", h)
	}
	s.rep.add("backfill", "vpn_fleet_health after the backfill", "missing 0, coverage gap 0 (%s)", secs(d))
}

func (s *stack) stmtRows(section string, stats map[string]stmtStats, names ...string) {
	for _, n := range names {
		st, ok := stats[n]
		if !ok || st.calls == 0 {
			continue
		}
		s.rep.add(section, "statement "+n, "%d calls, mean %s, max %s", st.calls, millis(st.total/time.Duration(st.calls)), millis(st.max))
	}
}

// steadyState times the periodic tasks at full coverage: reconcile runs
// with nothing to do, and vpn_fleet_health.
func (s *stack) steadyState() {
	var rec, health []time.Duration
	s.tracer.takeStats()
	for range s.cfg.repeat {
		c, r := s.changes("created"), s.changes("revoked")
		rec = append(rec, s.runTask("vpn_fleet_reconcile"))
		if s.changes("created") != c || s.changes("revoked") != r {
			s.t.Fatal("a reconcile run at full coverage changed installations")
		}
	}
	s.rep.add("full scale", "vpn_fleet_reconcile run, nothing to do", "%s", dist(rec, secs))
	s.stmtRows("full scale", s.tracer.takeStats(), stmtUnwanted, stmtPending, stmtMissing)
	for range s.cfg.repeat {
		health = append(health, s.runTask("vpn_fleet_health"))
	}
	s.rep.add("full scale", "vpn_fleet_health run (limit 2 min)", "%s", dist(health, secs))
	s.stmtRows("full scale", s.tracer.takeStats(), stmtCoverage)
	h, err := provisioning.ReadStoredFleetHealth(s.ctx, s.db)
	s.must(err, "read fleet health")
	if h == nil || h.Missing != 0 || h.CoverageGap != 0 || h.RenewalLate != 0 {
		s.t.Fatalf("fleet health at full coverage: %+v", h)
	}
	due := time.Now()
	n, err := provisioning.FleetRenewalDue(s.ctx, s.wkPool, s.fleet)
	s.must(err, "renewals due")
	if n != 0 {
		s.t.Fatalf("renewals due at full coverage: %d", n)
	}
	s.rep.add("full scale", "FleetRenewalDue (renewal sweep's gauge), nothing due", "%s", secs(time.Since(due)))
}

// errRollback ends the EXPLAIN transaction.
var errRollback = errors.New("rollback")

// explain runs EXPLAIN (ANALYZE, BUFFERS) of the latest captured execution
// of a statement in a transaction that is rolled back, and its generic plan
// (EXPLAIN (GENERIC_PLAN), what a cached prepared statement may switch to).
func (s *stack) explain(name, title string, generic bool) {
	c, ok := s.tracer.latest(name)
	if !ok {
		s.t.Fatalf("statement %s was not captured", name)
	}
	var lines []string
	// On the test's own pool: the worker's pool would capture the EXPLAIN.
	err := pgx.BeginFunc(s.ctx, s.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(s.ctx, "EXPLAIN (ANALYZE, BUFFERS) "+c.sql, c.args...)
		if err != nil {
			return err
		}
		if lines, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		s.must(err, "EXPLAIN "+name)
	}
	plan := strings.Join(lines, "\n")
	s.rep.plan(title+" — EXPLAIN (ANALYZE, BUFFERS)", plan)
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "Execution Time:") || strings.HasPrefix(l, "Planning Time:") {
			s.rep.add("query plans", title, "%s", l)
		}
	}
	if !generic {
		return
	}
	// The statement text with its $n placeholders and no values, over the
	// simple protocol (pgx would refuse placeholders without arguments).
	conn, err := s.db.Acquire(s.ctx)
	s.must(err, "acquire a connection")
	defer conn.Release()
	res, err := conn.Conn().PgConn().Exec(s.ctx, "EXPLAIN (GENERIC_PLAN) "+c.sql).ReadAll()
	if err == nil && len(res) == 1 {
		gl := make([]string, len(res[0].Rows))
		for i, r := range res[0].Rows {
			gl[i] = string(r[0])
		}
		s.rep.plan(title+" — EXPLAIN (GENERIC_PLAN)", strings.Join(gl, "\n"))
		return
	}
	s.rep.add("query plans", title+" (generic plan)", "not available: %v", err)
}

// explainAll explains the coverage and pending-count statements (and the
// reconciler's per-node reads) at full scale.
func (s *stack) explainAll() {
	s.explain(stmtCoverage, "coverage (vpn_fleet_health)", true)
	s.coverageLinear()
	s.explain(stmtPending, "pending count (fleetNodeGate)", true)
	s.explain(stmtMissing, "missing installations of one node (createOnNode)", false)
	s.explain(stmtUnwanted, "unwanted installations of one node (vpn_fleet_reconcile)", false)
}

// planNode is a node of an EXPLAIN (ANALYZE, FORMAT JSON) plan.
type planNode struct {
	Type     string     `json:"Node Type"`
	Relation string     `json:"Relation Name"`
	Rows     float64    `json:"Actual Rows"`
	Loops    float64    `json:"Actual Loops"`
	Filtered float64    `json:"Rows Removed by Filter"`
	Joined   float64    `json:"Rows Removed by Join Filter"`
	Plans    []planNode `json:"Plans"`
}

// handled is the number of rows the node returned or its filters dropped,
// over all its loops.
func (n planNode) handled() float64 { return (n.Rows + n.Filtered + n.Joined) * n.Loops }

// largest returns the plan node that handled the most rows.
func (n planNode) largest() planNode {
	m := n
	for _, c := range n.Plans {
		if l := c.largest(); l.handled() > m.handled() {
			m = l
		}
	}
	return m
}

// probes sums the loops of the scans of relation.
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

// coverageLinear checks the property ADR-0048 decision 50 states and
// TestFleetCoverageIsLinear (internal/provisioning) checks on a small
// database, on the coverage statement vpn_fleet_health ran at full scale:
// no plan node handles more rows than the eligible devices plus the
// installations plus 4 × nodes (a pairwise device × node join handles
// devices × nodes, and a probe per pair reads every installation of the
// device once per node). A violation fails the test at its end.
func (s *stack) coverageLinear() {
	c, ok := s.tracer.latest(stmtCoverage)
	if !ok {
		s.t.Fatal("the coverage statement was not captured")
	}
	var raw []byte
	err := pgx.BeginFunc(s.ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(s.ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+c.sql, c.args...).Scan(&raw); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		s.must(err, "EXPLAIN the coverage statement")
	}
	var plan []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
		s.t.Fatalf("coverage plan: %v", err)
	}
	_, active := s.liveCounts()
	bound := float64(int64(s.cfg.devices) + active + int64(4*s.cfg.nodes))
	big := plan[0].Plan.largest()
	probes := plan[0].Plan.probes("vpn_peers")
	s.rep.add("query plans", "coverage: largest plan node (bound: devices + installations + 4 × nodes)", "%s %s handled %s rows; bound %s",
		big.Type, big.Relation, count(int64(big.handled())), count(int64(bound)))
	s.rep.add("query plans", "coverage: probes of vpn_peers (decision 50: one per eligible device's key)", "%s (eligible devices %s)",
		count(int64(probes)), count(int64(s.cfg.devices)))
	if big.handled() > bound {
		msg := fmt.Sprintf("the coverage statement is not linear at %d devices × %d nodes: a %s node handled %.0f rows (bound %.0f), "+
			"vpn_peers probed %.0f times for %d devices", s.cfg.devices, s.cfg.nodes, big.Type, big.handled(), bound, probes, s.cfg.devices)
		s.rep.add("findings", "coverage statement (decision 50)", "%s", msg)
		s.t.Errorf("%s", msg)
	}
}

// snapshot measures one node's full snapshot: the read (BuildSnapshot) and
// its chunk messages' sizes against the 4 MiB message limit, then an
// end-to-end transfer to the node's Agent on an Agent's SyncRequest.
func (s *stack) snapshot() {
	ctx, node, a := s.ctx, s.nodeIDs[0], s.agents[0]
	start := time.Now()
	snap, err := provisioning.BuildSnapshot(ctx, s.gwPool, node)
	s.must(err, "build snapshot")
	build := time.Since(start)
	var biggest, total int
	for i, c := range snap.Chunks {
		msg := &agentv1.ConnectResponse{CommandId: uuid.NewString(), Command: &agentv1.ConnectResponse_PeerSync{PeerSync: &agentv1.PeerSync{
			NodeId: node.String(), Mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK, SnapshotId: uuid.NewString(),
			ToRevision: uint64(snap.Target), ChunkCount: uint32(len(snap.Chunks)), ChunkIndex: uint32(i),
			Upsert: c.Upserts, Remove: c.Removes}}}
		n := proto.Size(msg)
		biggest, total = max(biggest, n), total+n
	}
	if snap.Entries != s.cfg.devices {
		s.t.Fatalf("snapshot of node 0: %d entries, want %d", snap.Entries, s.cfg.devices)
	}
	s.rep.add("snapshot", "BuildSnapshot, one node", "%s for %s entries in %d chunks", secs(build), count(int64(snap.Entries)), len(snap.Chunks))
	s.rep.add("snapshot", "largest chunk message (limit 4 MiB)", "%s (%.0f %% of the limit); all chunks %s", mib(int64(biggest)),
		100*float64(biggest)/float64(4<<20), mib(int64(total)))

	// End to end: the Agent asks for a snapshot (STORE_CORRUPT); the
	// gateway serves at most one per node and minute.
	var wait time.Duration
	for _, every := range []time.Duration{provisioning.AgentRequestInterval, provisioning.SnapshotStartInterval} {
		w, err := provisioning.SnapshotWait(ctx, s.db, node, every)
		s.must(err, "snapshot rate limit")
		wait = max(wait, w)
	}
	if wait > 0 {
		time.Sleep(wait + time.Second) // the rate limit's window, not a condition
	}
	before := a.stats().commits
	asked := time.Now()
	a.requestSnapshot()
	s.waitFor("the requested snapshot committed", 5*time.Minute, 50*time.Millisecond, func() (bool, error) {
		return a.stats().commits > before, nil
	})
	st := a.stats()
	s.rep.add("snapshot", "end to end on an Agent's SyncRequest (request → Agent committed)", "%s (SNAPSHOT_BEGIN → commit %s)",
		secs(st.committedAt.Sub(asked)), secs(st.committedAt.Sub(st.snapBegunAt)))
	s.rep.add("snapshot", "largest message the Agent received", "chunk %s, delta %s", mib(int64(st.maxBytes["snapshot_chunk"])),
		mib(int64(st.maxBytes["delta"])))
}

// sizes records the database's largest tables with their index sizes.
func (s *stack) sizes(when string) {
	ctx := s.ctx
	var dbSize int64
	s.must(s.db.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&dbSize), "database size")
	s.rep.add("sizes "+when, "database", "%s", mib(dbSize))
	rows, err := s.db.Query(ctx, `SELECT c.relname, pg_relation_size(c.oid), pg_indexes_size(c.oid), pg_total_relation_size(c.oid),
		c.reltuples::bigint
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r' ORDER BY pg_total_relation_size(c.oid) DESC LIMIT 8`)
	s.must(err, "table sizes")
	type tbl struct {
		name                string
		heap, idx, all, est int64
	}
	tables, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tbl, error) {
		var x tbl
		err := r.Scan(&x.name, &x.heap, &x.idx, &x.all, &x.est)
		return x, err
	})
	s.must(err, "table sizes")
	for _, x := range tables {
		est := "rows not estimated yet"
		if x.est >= 0 {
			est = "~" + count(x.est) + " rows"
		}
		s.rep.add("sizes "+when, "table "+x.name, "%s total (heap %s, indexes %s), %s", mib(x.all), mib(x.heap), mib(x.idx), est)
	}
	rows, err = s.db.Query(ctx, `SELECT i.relname, pg_relation_size(i.oid) FROM pg_index x
		JOIN pg_class i ON i.oid = x.indexrelid JOIN pg_class t ON t.oid = x.indrelid
		WHERE t.relname = 'vpn_peers' ORDER BY pg_relation_size(i.oid) DESC`)
	s.must(err, "index sizes")
	type idx struct {
		name string
		size int64
	}
	idxs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (idx, error) {
		var x idx
		err := r.Scan(&x.name, &x.size)
		return x, err
	})
	s.must(err, "index sizes")
	var parts []string
	for _, x := range idxs {
		if x.size >= 1<<20 {
			parts = append(parts, fmt.Sprintf("%s %s", x.name, mib(x.size)))
		}
	}
	s.rep.add("sizes "+when, "vpn_peers indexes of 1 MiB or more", "%s", strings.Join(parts, "; "))
}

// deviceOf maps the seeded users to their device.
func (s *stack) usersAndDevices(limit int) (us, ds []uuid.UUID) {
	rows, err := s.db.Query(s.ctx, `SELECT d.user_id, d.id FROM devices d JOIN users u ON u.id = d.user_id
		WHERE u.status = 'active' ORDER BY d.user_id LIMIT $1`, limit)
	s.must(err, "read devices")
	for rows.Next() {
		var u, d uuid.UUID
		s.must(rows.Scan(&u, &d), "read devices")
		us, ds = append(us, u), append(ds, d)
	}
	s.must(rows.Err(), "read devices")
	return us, ds
}

// suspend suspends an account as the admin API does (users.Suspend and the
// devices hook, which queues the revocation outbox job) and returns the
// database time just before the commit.
func (s *stack) suspend(user uuid.UUID) time.Time {
	var t0 time.Time
	s.must(pgx.BeginFunc(s.ctx, s.db, func(tx pgx.Tx) error {
		if err := users.Suspend(s.ctx, tx, user, "fleet load test"); err != nil {
			return err
		}
		if err := new(devices.Service).AccountSuspended(s.ctx, tx, user); err != nil {
			return err
		}
		return tx.QueryRow(s.ctx, `SELECT clock_timestamp()`).Scan(&t0)
	}), "suspend account")
	return t0
}

// timeline is one suspended account's revocation on the database clock.
type timeline struct {
	rows                                 int
	requested, sealedMin, sealed, revoke time.Time
	enforced                             bool
}

func (s *stack) timelines(devs []uuid.UUID) map[uuid.UUID]timeline {
	rows, err := s.db.Query(s.ctx, `SELECT p.device_id, count(*), max(p.revoke_requested_at), min(c.sealed_at), max(c.sealed_at),
		max(p.revoked_at), bool_and(c.priority = 1 AND p.revoke_reason = 'account_suspended')
		FROM vpn_peers p JOIN vpn_node_changes c ON c.peer_id = p.id AND c.kind = 'remove' AND c.generation = p.generation
		WHERE p.device_id = ANY($1) AND p.scope = 'fleet' AND p.status = 'revoked' GROUP BY p.device_id`, devs)
	s.must(err, "read revocation timelines")
	out := map[uuid.UUID]timeline{}
	for rows.Next() {
		var d uuid.UUID
		var x timeline
		s.must(rows.Scan(&d, &x.rows, &x.requested, &x.sealedMin, &x.sealed, &x.revoke, &x.enforced), "read revocation timelines")
		out[d] = x
	}
	s.must(rows.Err(), "read revocation timelines")
	return out
}

func (s *stack) notRevoked(devs []uuid.UUID) int64 {
	var n int64
	s.must(s.db.QueryRow(s.ctx, `SELECT count(*) FROM vpn_peers WHERE device_id = ANY($1) AND scope = 'fleet' AND status <> 'revoked'`,
		devs).Scan(&n), "count unrevoked installations")
	return n
}

// jobsIdle waits until no job of kind is pending or running.
func (s *stack) jobsIdle(kind string, timeout time.Duration) time.Duration {
	return s.waitFor("no "+kind+" job pending or running", timeout, time.Second, func() (bool, error) {
		var n int64
		err := s.db.QueryRow(s.ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND status IN ('pending', 'running')`, kind).Scan(&n)
		return n == 0, err
	})
}

func (s *stack) deadJobs() int64 {
	var n int64
	s.must(s.db.QueryRow(s.ctx, `SELECT count(*) FROM jobs WHERE status = 'dead'`).Scan(&n), "count dead jobs")
	return n
}

// revocation suspends accounts with a full fleet: one at a time
// (FLEET_LOAD_REVOKE_SAMPLES), then FLEET_LOAD_REVOKE_BURST at once; it
// returns the suspended devices.
func (s *stack) revocation() []uuid.UUID {
	t := s.t
	us, ds := s.usersAndDevices(s.cfg.revokeSamples + s.cfg.revokeBurst)
	var toReq, toSeal, sealToApplied, total []time.Duration
	note := func(x timeline, t0 time.Time) {
		if x.rows != s.cfg.nodes || !x.enforced {
			t.Fatalf("revocation timeline: %+v, want %d priority-1 account_suspended removes", x, s.cfg.nodes)
		}
		toReq = append(toReq, x.requested.Sub(t0))
		toSeal = append(toSeal, x.sealed.Sub(x.requested))
		sealToApplied = append(sealToApplied, x.revoke.Sub(x.sealed))
		total = append(total, x.revoke.Sub(t0))
	}
	for i := range s.cfg.revokeSamples {
		t0 := s.suspend(us[i])
		dev := ds[i : i+1]
		s.waitFor("a suspended account's installations revoked on every node", 2*time.Minute, 20*time.Millisecond,
			func() (bool, error) { return s.notRevoked(dev) == 0, nil })
		note(s.timelines(dev)[ds[i]], t0)
	}
	s.rep.add("revocation (one account at a time)", "suspension commit → rows revoking (queue pick-up + revoke_peers)", "%s", dist(toReq, millis))
	s.rep.add("revocation (one account at a time)", "rows revoking → last change row sealed", "%s", dist(toSeal, millis))
	s.rep.add("revocation (one account at a time)", "last change row sealed → last engine result (row revoked)", "%s",
		dist(sealToApplied, millis))
	s.rep.add("revocation (one account at a time)", "**suspension commit → removed on every node** (objective 15 s)", "%s", dist(total, millis))
	s.stmtRows("revocation (one account at a time)", s.tracer.takeStats(), stmtRevoke)

	if s.cfg.revokeBurst > 0 {
		bu, bd := us[s.cfg.revokeSamples:], ds[s.cfg.revokeSamples:]
		t0s := make([]time.Time, len(bu))
		var wg sync.WaitGroup
		next := make(chan int)
		start := time.Now()
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range next {
					t0s[i] = s.suspend(bu[i])
				}
			}()
		}
		for i := range bu {
			next <- i
		}
		close(next)
		wg.Wait()
		issued := time.Since(start)
		s.waitFor("the burst's installations revoked on every node", 10*time.Minute, 100*time.Millisecond,
			func() (bool, error) { return s.notRevoked(bd) == 0, nil })
		all := time.Since(start)
		tl := s.timelines(bd)
		toReq, toSeal, sealToApplied, total = nil, nil, nil, nil
		for i, d := range bd {
			note(tl[d], t0s[i])
		}
		s.rep.add("revocation (burst)", "accounts suspended at once (8 writers)", "%d accounts, %s removes, issued in %s",
			len(bu), count(int64(len(bu)*s.cfg.nodes)), secs(issued))
		s.rep.add("revocation (burst)", "first suspension → every remove applied (wall clock)", "**%s**", secs(all))
		s.rep.add("revocation (burst)", "per account: suspension commit → removed on every node", "%s", dist(total, millis))
		s.rep.add("revocation (burst)", "per account: commit → rows revoking", "%s", dist(toReq, millis))
		s.rep.add("revocation (burst)", "per account: last sealed → last engine result", "%s", dist(sealToApplied, millis))
	}

	// The follow-up device jobs (FleetRevokeFollowUp) and a reconcile run
	// must not install a suspended account again.
	time.Sleep(provisioning.FleetRevokeFollowUp) // the follow-ups' delay, then wait for them
	s.jobsIdle(provisioning.KindFleetReconcileDevice, 10*time.Minute)
	c := s.changes("created")
	s.runTask("vpn_fleet_reconcile")
	if s.changes("created") != c {
		t.Fatal("the reconciler created installations after the suspensions")
	}
	if n := s.notRevoked(ds); n != 0 {
		t.Fatalf("%d installations of suspended accounts are not revoked", n)
	}
	if n := s.deadJobs(); n != 0 {
		t.Fatalf("%d dead jobs", n)
	}
	s.rep.add("revocation", "sanity", "no live installation of the %d suspended accounts after the follow-up jobs and a reconcile run", len(ds))
	return ds
}

// delivered waits until every Agent stored its node's desired revision,
// reported every engine result, and no live installation waits for an
// engine result of its generation.
func (s *stack) delivered(what string, timeout time.Duration) time.Duration {
	return s.waitFor(what, timeout, time.Second, func() (bool, error) {
		for i, a := range s.agents {
			row, err := provisioning.GetSyncRow(s.ctx, s.db, s.nodeIDs[i])
			if err != nil {
				return false, err
			}
			cur, _ := a.state()
			if row == nil || row.DurableRevision != row.DesiredRevision || cur != uint64(row.DesiredRevision) || !a.quiet() {
				return false, nil
			}
			var pending int64
			if err := s.db.QueryRow(s.ctx, `SELECT count(*) FROM vpn_node_changes WHERE node_id = $1 AND revision IS NULL`,
				s.nodeIDs[i]).Scan(&pending); err != nil || pending > 0 {
				return false, err
			}
		}
		var n int64
		err := s.db.QueryRow(s.ctx, `SELECT count(*) FROM vpn_peers WHERE scope = 'fleet' AND status IN ('provisioning', 'active')
			AND applied_generation < generation`).Scan(&n)
		return n == 0, err
	})
}

// renewByJobs renews the remaining subscriptions (FLEET_LOAD_RENEW_JOBS
// of them; 0: all) by 30 days and queues one vpn.fleet_reconcile_device
// job per account in the same transaction, as subscriptions.Extend does,
// in transactions of 1,000 accounts; the queue runner runs them.
func (s *stack) renewByJobs() {
	ctx := s.ctx
	limit := s.cfg.devices
	if s.cfg.renewJobs > 0 {
		limit = s.cfg.renewJobs
	}
	us, _ := s.usersAndDevices(limit)
	wantRows := int64(len(us) * s.cfg.nodes)
	renewed := s.changes("renewed")
	s.tracer.takeStats()
	start := time.Now()
	for i := 0; i < len(us); i += 1000 {
		part := us[i:min(i+1000, len(us))]
		s.must(pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days'
				WHERE status = 'active' AND user_id = ANY($1)`, part); err != nil {
				return err
			}
			for _, u := range part {
				if err := provisioning.EnqueueFleetReconcile(ctx, tx, provisioning.FleetReconcile{UserID: &u,
					Reason: provisioning.FleetJobRenewed}); err != nil {
					return err
				}
			}
			return nil
		}), "renew subscriptions")
	}
	enqueued := time.Since(start)
	drained := s.jobsIdle(provisioning.KindFleetReconcileDevice, 4*time.Hour) + enqueued
	n := int64(s.changes("renewed") - renewed)
	all := s.delivered("renewals delivered to every Agent", 30*time.Minute) + drained
	if n != wantRows {
		s.t.Fatalf("device jobs renewed %d installations, want %d", n, wantRows)
	}
	if d := s.deadJobs(); d != 0 {
		s.t.Fatalf("%d dead jobs", d)
	}
	due, err := provisioning.FleetRenewalDue(ctx, s.wkPool, s.fleet)
	s.must(err, "renewals due")
	if due != 0 {
		s.t.Fatalf("%d renewals still due after the device jobs", due)
	}
	sec := "renewal (device jobs)"
	s.rep.add(sec, "subscriptions renewed, one vpn.fleet_reconcile_device job each", "%s accounts, %s installations", count(int64(len(us))),
		count(wantRows))
	s.rep.add(sec, "renew + enqueue (transactions of 1,000 accounts)", "%s", secs(enqueued))
	s.rep.add(sec, "first enqueue → every job done", "**%s** (%.0f jobs/s at concurrency %d)", secs(drained),
		float64(len(us))/drained.Seconds(), s.cfg.concurrency)
	s.rep.add(sec, "first enqueue → every renewal applied by every Agent", "%s", secs(all))
	s.stmtRows(sec, s.tracer.takeStats(), stmtRenew, stmtJobUnwanted, stmtNodeStates, stmtJobNodes, stmtPending, stmtJobCandidates)
	// Since the device job reads first, without locks, which nodes miss an
	// installation, a renewal job with nothing to create never runs this.
	if _, ok := s.tracer.latest(stmtJobCandidates); ok {
		s.explain(stmtJobCandidates, "missing installations of one device on one node (device job)", false)
	} else {
		s.rep.add(sec, "candidates read under the creation lock", "not run: no device job had an installation to create")
	}
}

// renewBySweep renews every remaining subscription again without jobs and
// lets vpn_fleet_renewal_sweep (limit 10 minutes) renew the installations.
func (s *stack) renewBySweep() {
	ctx := s.ctx
	tag, err := s.db.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days'
		WHERE status = 'active' AND user_id IN (SELECT user_id FROM devices)`)
	s.must(err, "renew subscriptions")
	start := time.Now()
	due, err := provisioning.FleetRenewalDue(ctx, s.wkPool, s.fleet)
	s.must(err, "renewals due")
	dueTime := time.Since(start)
	renewed := s.changes("renewed")
	s.tracer.takeStats()
	sec := "renewal (sweep)"
	s.rep.add(sec, "subscriptions renewed, installations due", "%s subscriptions, %s due (FleetRenewalDue %s)", count(tag.RowsAffected()),
		count(due), secs(dueTime))
	// One run renews in batches until nothing is due or its limit cancels
	// it; the worker's next run (15 minutes later) continues. The runs here
	// follow each other at once.
	var runs []time.Duration
	var perRun []int64
	var sweep time.Duration
	for run := 1; ; run++ {
		before := s.changes("renewed")
		d, over := s.runTaskOnce("vpn_fleet_renewal_sweep")
		runs, perRun, sweep = append(runs, d), append(perRun, int64(s.changes("renewed")-before)), sweep+d
		left, err := provisioning.FleetRenewalDue(ctx, s.wkPool, s.fleet)
		s.must(err, "renewals due")
		if left == 0 {
			break
		}
		if run == 1 {
			s.explain(stmtRenew, "renewal batch with renewals left (vpn_fleet_renewal_sweep)", false)
		}
		if !over || run == 20 {
			s.t.Fatalf("sweep run %d ended with %d renewals due (cancelled at its limit: %v)", run, left, over)
		}
	}
	n := int64(s.changes("renewed") - renewed)
	all := s.delivered("sweep renewals delivered to every Agent", 30*time.Minute) + sweep
	if n != due {
		s.t.Fatalf("the sweep renewed %d installations, %d were due", n, due)
	}
	s.rep.add(sec, "vpn_fleet_renewal_sweep runs needed (limit 10 min each)", "%d: %s; renewed per run %v", len(runs), dist(runs, secs), perRun)
	s.rep.add(sec, "renewal by the sweep alone", "**%s** for %s installations (%.0f/s)", secs(sweep), count(n), float64(n)/sweep.Seconds())
	if len(runs) > 1 {
		s.rep.add(sec, "production estimate (a run every 15 minutes)", "the last renewal after about %d min", (len(runs)-1)*15+
			int(runs[len(runs)-1].Minutes())+1)
	}
	s.rep.add(sec, "sweep start → every renewal applied by every Agent", "%s", secs(all))
	s.stmtRows(sec, s.tracer.takeStats(), stmtRenewDue, stmtRenew)
}

// verifyAgents compares every Agent's stored desired set with the node's
// live fleet installations (ID and generation), and checks that no Agent
// holds a suspended account's installation.
func (s *stack) verifyAgents(suspended []uuid.UUID) {
	ctx := s.ctx
	want := map[uuid.UUID]map[string]uint64{}
	for _, n := range s.nodeIDs {
		want[n] = map[string]uint64{}
	}
	rows, err := s.db.Query(ctx, `SELECT node_id, id, generation FROM vpn_peers WHERE scope = 'fleet' AND status IN ('provisioning', 'active')`)
	s.must(err, "read live installations")
	for rows.Next() {
		var n, id uuid.UUID
		var gen int64
		s.must(rows.Scan(&n, &id, &gen), "read live installations")
		want[n][id.String()] = uint64(gen)
	}
	s.must(rows.Err(), "read live installations")
	for i, a := range s.agents {
		_, got := a.state()
		w := want[s.nodeIDs[i]]
		if len(got) != len(w) {
			s.t.Fatalf("node %d: the Agent holds %d peers, the database %d live installations", i, len(got), len(w))
		}
		for id, gen := range w {
			if got[id] != gen {
				s.t.Fatalf("node %d: peer %s at generation %d on the Agent, %d in the database", i, id, got[id], gen)
			}
		}
	}
	rows, err = s.db.Query(ctx, `SELECT id, node_id FROM vpn_peers WHERE device_id = ANY($1)`, suspended)
	s.must(err, "read suspended installations")
	idx := map[uuid.UUID]int{}
	for i, n := range s.nodeIDs {
		idx[n] = i
	}
	for rows.Next() {
		var id, n uuid.UUID
		s.must(rows.Scan(&id, &n), "read suspended installations")
		if s.agents[idx[n]].holds(id) {
			s.t.Fatalf("node %d still holds suspended installation %s", idx[n], id)
		}
	}
	s.must(rows.Err(), "read suspended installations")
	s.rep.add("final check", "Agents equal the database", "every Agent holds exactly its node's live installations at their generations; "+
		"no suspended account's installation on any node")
}

// gatewayCounters records the gateway's revision sync counters and the
// Agents' message statistics.
func (s *stack) gatewayCounters() {
	t, reg := s.t, s.gwReg
	g := func(name string, labels map[string]string) float64 { return metric(t, reg, name, labels) }
	s.rep.add("gateway", "PeerSync messages sent", "delta %.0f, remove_only %.0f, snapshot chunks %.0f",
		g("routevpn_nodegw_sync_messages_total", map[string]string{"mode": "delta"}),
		g("routevpn_nodegw_sync_messages_total", map[string]string{"mode": "remove_only"}),
		g("routevpn_nodegw_sync_messages_total", map[string]string{"mode": "snapshot_chunk"}))
	s.rep.add("gateway", "engine results applied", "activated %.0f, revoked %.0f",
		g("routevpn_nodegw_sync_results_total", map[string]string{"outcome": "activated"}),
		g("routevpn_nodegw_sync_results_total", map[string]string{"outcome": "revoked"}))
	s.rep.add("gateway", "PeerSync answers timed out; events dropped by the per-node limits", "%.0f; %.0f",
		g("routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "timeout"}),
		g("routevpn_nodegw_sync_events_dropped_total", nil))
	s.rep.add("gateway", "desired-set digest checks (Agents' periodic sync_status)", "match %.0f, mismatch %.0f",
		g("routevpn_nodegw_sync_digest_checks_total", map[string]string{"outcome": "match"}),
		g("routevpn_nodegw_sync_digest_checks_total", map[string]string{"outcome": "mismatch"}))
	s.rep.add("gateway", "snapshots started", "cursor_unknown %.0f, agent_request %.0f, digest_mismatch %.0f",
		g("routevpn_nodegw_sync_snapshots_total", map[string]string{"reason": provisioning.SyncReasonCursorUnknown}),
		g("routevpn_nodegw_sync_snapshots_total", map[string]string{"reason": provisioning.SyncReasonAgentRequest}),
		g("routevpn_nodegw_sync_snapshots_total", map[string]string{"reason": provisioning.SyncReasonDigestMismatch}))
	var refused []string
	var maxDelta, reconnects int
	var lastClose string
	for i, a := range s.agents {
		st := a.stats()
		maxDelta = max(maxDelta, st.maxBytes["delta"])
		for mode, n := range st.refused {
			refused = append(refused, fmt.Sprintf("node %d %s %d", i, mode, n))
		}
		reconnects += st.reconnects
		if st.lastClose != "" {
			lastClose = st.lastClose
		}
	}
	s.rep.add("gateway", "largest delta message", "%s", mib(int64(maxDelta)))
	s.rep.add("gateway", "PeerSyncs an Agent refused (not its cursor)", "%d %v", len(refused), refused)
	s.rep.add("gateway", "streams the gateway closed and the Agents reopened (MaxConnectionAge 1 h)", "%d %s", reconnects, lastClose)
	s.rep.add("gateway", "warnings and errors logged (gateway and worker)", "%d", s.warnings.Load())
}
