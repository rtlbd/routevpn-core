//go:build load

package fleet_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// stmtTracer is a pgx query tracer on the worker's pool. It recognises the
// fleet statements by fragments of their SQL, keeps the text and arguments
// of the latest execution of each (so the test can EXPLAIN exactly what the
// Core ran, without a copy of the SQL that could drift), and times them.
type stmtTracer struct {
	kinds []stmtKind

	mu    sync.Mutex
	last  map[string]capturedStmt
	stats map[string]*stmtStats
}

type stmtKind struct {
	name string
	// all fragments must occur in the SQL.
	all []string
}

type capturedStmt struct {
	sql  string
	args []any
}

type stmtStats struct {
	calls      int
	total, max time.Duration
}

// The fleet statements the test reports on.
const (
	stmtCoverage = "coverage"
	stmtPending  = "pending_count"
	stmtMissing  = "missing"
	stmtUnwanted = "unwanted_node"
	stmtInsert   = "insert"
	stmtRenew    = "renew"
	stmtRevoke   = "revoke_unentitled"
	// The device job's own reads (ReconcileFleetDevices).
	stmtJobCandidates = "job_candidates"
	stmtJobUnwanted   = "job_unwanted"
	stmtNodeStates    = "node_states"
	// The device job's unlocked read of the nodes that miss an
	// installation (fleetNodesMissing).
	stmtJobNodes = "job_nodes_missing"
	// The sweep's one read of the due devices per run
	// (fleetRenewalBatches).
	stmtRenewDue = "renew_due"
)

func newStmtTracer() *stmtTracer {
	return &stmtTracer{
		kinds: []stmtKind{
			// vpn_fleet_health's coverage statement (fleetCoverageSQL).
			{stmtCoverage, []string{"WITH e AS MATERIALIZED (SELECT d.id AS device_id, k.id AS key_id, s.tier"}},
			// fleetNodeGate's pending count.
			{stmtPending, []string{"snapshot_revision > 0 FROM vpn_node_sync WHERE node_id = $1)",
				"FROM vpn_peers WHERE node_id = $1 AND status = 'provisioning' AND scope = 'fleet')"}},
			// createOnNode's candidates.
			{stmtMissing, []string{"FOR SHARE OF d, u, s, k SKIP LOCKED"}},
			// The periodic run's unwanted installations of one node.
			{stmtUnwanted, []string{"THEN 'device_revoked'", "AND p.node_id = $2 ORDER BY p.id"}},
			// insertFleetRows.
			{stmtInsert, []string{"INSERT INTO vpn_peers (id, user_id, device_id, device_key_id, node_id, engine_id, scope, fleet_pool_id"}},
			// renewFleet (sweep batches and device jobs).
			{stmtRenew, []string{"SELECT id, 'renewed', status, status, generation"}},
			// The device job's candidates on one node.
			{stmtJobCandidates, []string{"AND d.id = ANY($4)", "ORDER BY d.id LIMIT $5"}},
			// The device job's unwanted installations.
			{stmtJobUnwanted, []string{"THEN 'device_revoked'", "AND p.device_id = ANY($2) ORDER BY p.id"}},
			// FleetNodeStates (every node, or one in fleetNodeGate).
			{stmtNodeStates, []string{"EXISTS (SELECT 1 FROM vpn_node_sync y WHERE y.node_id = n.id AND y.created_at <="}},
			// fleetNodesMissing.
			{stmtJobNodes, []string{"AND NOT EXISTS (SELECT 1 FROM vpn_peers p WHERE p.device_id = d.id AND p.node_id = n.id"}},
			// fleetRenewalBatches.
			{stmtRenewDue, []string{"GROUP BY p.device_id", "ORDER BY min(p.not_after), p.device_id"}},
			// handleRevokePeers' unentitled fleet rows.
			{stmtRevoke, []string{"AND p.status IN ('provisioning', 'active') AND NOT EXISTS (SELECT 1 FROM devices d JOIN users u"}},
		},
		last:  map[string]capturedStmt{},
		stats: map[string]*stmtStats{},
	}
}

type traceKey struct{}

type traceStart struct {
	name string
	at   time.Time
}

func (s *stmtTracer) match(sql string) string {
	for _, k := range s.kinds {
		ok := true
		for _, f := range k.all {
			if !strings.Contains(sql, f) {
				ok = false
				break
			}
		}
		if ok {
			return k.name
		}
	}
	return ""
}

// TraceQueryStart implements pgx.QueryTracer.
func (s *stmtTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	name := s.match(d.SQL)
	if name == "" {
		return ctx
	}
	s.mu.Lock()
	s.last[name] = capturedStmt{sql: d.SQL, args: slices.Clone(d.Args)}
	s.mu.Unlock()
	return context.WithValue(ctx, traceKey{}, traceStart{name: name, at: time.Now()})
}

// TraceQueryEnd implements pgx.QueryTracer.
func (s *stmtTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	st, ok := ctx.Value(traceKey{}).(traceStart)
	if !ok {
		return
	}
	d := time.Since(st.at)
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.stats[st.name]
	if x == nil {
		x = &stmtStats{}
		s.stats[st.name] = x
	}
	x.calls++
	x.total += d
	x.max = max(x.max, d)
}

// latest returns the latest captured execution of the named statement.
func (s *stmtTracer) latest(name string) (capturedStmt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.last[name]
	return c, ok
}

// takeStats returns the timings since the last call and resets them.
func (s *stmtTracer) takeStats() map[string]stmtStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]stmtStats, len(s.stats))
	for k, v := range s.stats {
		out[k] = *v
	}
	s.stats = map[string]*stmtStats{}
	return out
}
