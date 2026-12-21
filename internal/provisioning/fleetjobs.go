package provisioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// fleetMetrics are the fleet reconciler's metrics (ADR-0048 Phase 3,
// plan section 8). Gauges are set by the worker's periodic tasks; every
// worker replica that runs a task reports the values of its last run, so
// alerts take max().
type fleetMetrics struct {
	addresses     *prometheus.GaugeVec // family, state (live, quarantined)
	capacity      *prometheus.GaugeVec // family
	installations *prometheus.GaugeVec // status
	nodes         *prometheus.GaugeVec // state
	gap           prometheus.Gauge
	backlog       *prometheus.GaugeVec // kind (create, revoke, renew)
	duration      prometheus.Histogram
	changes       *prometheus.CounterVec // action (created, renewed, revoked)
	renewalDue    prometheus.Gauge
	renewalLate   prometheus.Gauge
	keyShared     prometheus.Gauge
	keyDetections prometheus.Counter
	reclaimed     *prometheus.CounterVec // step (marked, released, cancelled)
	mailboxLive   prometheus.Counter
}

// Fleet node states of routevpn_vpn_fleet_nodes.
var fleetNodeStates = []string{"eligible", fleetGateSyncHold, fleetGateSnapshot, fleetGateThrottled}

func newFleetMetrics() *fleetMetrics {
	gv := func(name, help string, labels ...string) *prometheus.GaugeVec {
		return prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: name, Help: help}, labels)
	}
	g := func(name, help string) prometheus.Gauge {
		return prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: name, Help: help})
	}
	m := &fleetMetrics{
		addresses: gv("fleet_addresses", "Fleet addresses by family and state (live: held by a device; quarantined: released less "+
			"than 24 h ago), as of the last vpn_fleet_health run.", "family", "state"),
		capacity: gv("fleet_address_capacity", "Usable fleet addresses by family (65,532 for IPv4).", "family"),
		installations: gv("fleet_installations", "Fleet installations (vpn_peers scope fleet) by status (provisioning, active, revoking), "+
			"as of the last vpn_fleet_health run.", "status"),
		nodes: gv("fleet_nodes", "Fleet nodes by reconciler state (eligible: fleet-eligible; sync_hold: eligible, in revision sync "+
			"for less than 10 minutes; waiting_snapshot: eligible, no first snapshot stored yet; throttled: eligible, at the pending "+
			"limit), as of the last vpn_fleet_reconcile run.", "state"),
		gap: g("fleet_coverage_gap", "Pairs of a fleet-eligible device and a healthy fleet node that serves it without an active "+
			"installation, as of the last vpn_fleet_health run."),
		backlog: gv("fleet_reconcile_backlog", "Fleet installations the reconciler still has to write, by kind (create: missing on an "+
			"eligible node; revoke: unwanted, beyond the run's batch; renew: not_after differs from ends_at, as of the last renewal sweep).",
			"kind"),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_reconcile_duration_seconds",
			Help:    "Duration of vpn_fleet_reconcile runs.",
			Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}}),
		changes: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_reconcile_changes_total",
			Help: "Fleet installations written by the reconciler (periodic run, device jobs and renewal sweep), by action (created, renewed, revoked)."},
			[]string{"action"}),
		renewalDue: g("fleet_renewal_due", "Live fleet installations of eligible devices whose not_after differs from the subscription's "+
			"ends_at, as of the last vpn_fleet_renewal_sweep."),
		renewalLate: g("fleet_renewal_late", "Live fleet installations whose not_after is within an hour (or past) while their "+
			"subscription is active and ends later: the node will remove a paying device on its own unless a renewal reaches it, "+
			"as of the last vpn_fleet_health run."),
		keyShared: g("fleet_key_shared_devices", "Devices whose key had handshakes on two or more nodes in two 3-minute windows in a row "+
			"and still does (ADR-0048 decision 38; detection only), as of the last vpn_fleet_key_share run."),
		keyDetections: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_key_shared_detections_total",
			Help: "Devices that started to count as sharing their key across nodes (second window in a row)."}),
		reclaimed: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_address_reclaims_total",
			Help: "Fleet address reclaim steps (marked: unused for 30 days, installations revoked; released: into quarantine; " +
				"cancelled: used again before release; revoked_device: released for a revoked device)."}, []string{"step"}),
		mailboxLive: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_mailbox_live_total",
			Help: "Live fleet installations a mailbox reconciliation found on a node without a sync row (left out of the desired set, " +
				"logged, not revoked by it; the fleet reconciler revokes them)."}),
	}
	for _, fam := range []string{"4", "6"} {
		m.addresses.WithLabelValues(fam, "live")
		m.addresses.WithLabelValues(fam, "quarantined")
		m.capacity.WithLabelValues(fam)
	}
	for _, st := range []string{string(PeerProvisioning), string(PeerActive), string(PeerRevoking)} {
		m.installations.WithLabelValues(st)
	}
	for _, st := range fleetNodeStates {
		m.nodes.WithLabelValues(st)
	}
	for _, k := range []string{"create", "revoke", "renew"} {
		m.backlog.WithLabelValues(k)
	}
	for _, a := range []string{"created", "renewed", "revoked"} {
		m.changes.WithLabelValues(a)
	}
	for _, s := range []string{"marked", "released", "cancelled", "revoked_device"} {
		m.reclaimed.WithLabelValues(s)
	}
	return m
}

func (m *fleetMetrics) collectors() []prometheus.Collector {
	return []prometheus.Collector{m.addresses, m.capacity, m.installations, m.nodes, m.gap, m.backlog, m.duration, m.changes,
		m.renewalDue, m.renewalLate, m.keyShared, m.keyDetections, m.reclaimed, m.mailboxLive}
}

// handleFleetReconcile runs a vpn.fleet_reconcile_device job.
func (p *Provisioner) handleFleetReconcile(ctx context.Context, job *queue.Job) error {
	var r FleetReconcile
	if err := job.DecodePayload(&r); err != nil {
		return err
	}
	if err := r.validate(); err != nil {
		return queue.Permanent(err)
	}
	devices, err := fleetJobDevices(ctx, p.pool, r)
	if err != nil {
		return err
	}
	out, err := ReconcileFleetDevices(ctx, p.pool, p.Fleet, devices)
	p.fleet.changes.WithLabelValues("renewed").Add(float64(out.Renewed))
	p.fleet.changes.WithLabelValues("revoked").Add(float64(out.Revoked))
	p.fleet.changes.WithLabelValues("created").Add(float64(out.Created))
	return err
}

// FleetHealthInterval is how often vpn_fleet_health runs.
const FleetHealthInterval = time.Minute

// fleetTasks are the fleet reconciler's periodic tasks.
func (p *Provisioner) fleetTasks() []periodic.Task {
	return []periodic.Task{
		{Name: "vpn_fleet_reconcile", Interval: FleetReconcileInterval, Timeout: 5 * time.Minute, Run: p.reconcileFleet},
		// The gauges' counts, apart from the reconciler (security review
		// B2): a slow count never delays installations or removals.
		{Name: "vpn_fleet_health", Interval: FleetHealthInterval, Timeout: 2 * time.Minute, Run: p.fleetHealth},
		{Name: "vpn_fleet_renewal_sweep", Interval: FleetRenewalInterval, Timeout: 10 * time.Minute, Run: p.renewalSweep},
		{Name: "vpn_fleet_address_reclaim", Interval: time.Hour, Timeout: 10 * time.Minute, Run: p.reclaimAddresses},
		{Name: "vpn_fleet_key_share", Interval: time.Minute, Run: p.detectKeySharing},
	}
}

// reconcileFleet is one vpn_fleet_reconcile run plus the gauges.
func (p *Provisioner) reconcileFleet(ctx context.Context) error {
	start := time.Now()
	run, err := ReconcileFleet(ctx, p.pool, p.Fleet, p.log)
	p.fleet.duration.Observe(time.Since(start).Seconds())
	p.fleet.changes.WithLabelValues("created").Add(float64(run.Created))
	p.fleet.changes.WithLabelValues("revoked").Add(float64(run.Revoked))
	if run.Created > 0 || run.Revoked > 0 {
		p.log.InfoContext(ctx, "fleet reconciled", slog.Int64("created", run.Created), slog.Int64("revoked", run.Revoked),
			slog.Int64("revoke_backlog", run.RevokeBacklog))
	}
	p.fleet.nodes.WithLabelValues("eligible").Set(float64(run.Eligible))
	for _, st := range []string{fleetGateSyncHold, fleetGateSnapshot, fleetGateThrottled} {
		p.fleet.nodes.WithLabelValues(st).Set(float64(run.Gated[st]))
	}
	p.fleet.backlog.WithLabelValues("revoke").Set(float64(run.RevokeBacklog))
	return err
}

// fleetHealth is one vpn_fleet_health run: the fleet gauges' counts, also
// stored for GET /admin/vpn/fleet (StoreFleetHealth).
func (p *Provisioner) fleetHealth(ctx context.Context) error {
	h, err := ReadFleetHealth(ctx, p.pool, p.Fleet)
	if err != nil {
		return err
	}
	p.setFleetHealth(h)
	return StoreFleetHealth(ctx, p.pool, p.Fleet, h)
}

func (p *Provisioner) setFleetHealth(h FleetHealth) {
	for _, a := range h.Addresses {
		fam := fmt.Sprint(a.Family)
		p.fleet.addresses.WithLabelValues(fam, "live").Set(float64(a.Live))
		p.fleet.addresses.WithLabelValues(fam, "quarantined").Set(float64(a.Quarantined))
		p.fleet.capacity.WithLabelValues(fam).Set(float64(a.Capacity))
	}
	for _, st := range []PeerStatus{PeerProvisioning, PeerActive, PeerRevoking} {
		p.fleet.installations.WithLabelValues(string(st)).Set(float64(h.Installations[st]))
	}
	p.fleet.gap.Set(float64(h.CoverageGap))
	p.fleet.backlog.WithLabelValues("create").Set(float64(h.Missing))
	p.fleet.renewalLate.Set(float64(h.RenewalLate))
}

// renewalSweep is one vpn_fleet_renewal_sweep run.
func (p *Provisioner) renewalSweep(ctx context.Context) error {
	n, err := RenewFleet(ctx, p.pool, p.Fleet)
	p.fleet.changes.WithLabelValues("renewed").Add(float64(n))
	if n > 0 {
		p.log.InfoContext(ctx, "fleet installations renewed by the sweep", slog.Int64("installations", n))
	}
	due, derr := FleetRenewalDue(ctx, p.pool, p.Fleet)
	if derr == nil {
		p.fleet.renewalDue.Set(float64(due))
		p.fleet.backlog.WithLabelValues("renew").Set(float64(due))
	}
	return errors.Join(err, derr)
}

// FleetAddressUsage is one fleet pool's usage.
type FleetAddressUsage struct {
	Family                      int
	Live, Quarantined, Capacity int64
}

// FleetHealth is what the fleet gauges show.
type FleetHealth struct {
	Addresses     []FleetAddressUsage
	Installations map[PeerStatus]int64
	// Missing: wanted (device, eligible node) pairs without a live
	// installation. CoverageGap: wanted pairs on healthy eligible nodes
	// without an active one.
	Missing, CoverageGap int64
	// RenewalLate: live installations whose not_after is within
	// FleetRenewalWarning while their active subscription ends later.
	RenewalLate int64
}

// fleetCoverageSQL counts, in one statement, the wanted (device, node)
// pairs without a live installation (missing) and those on healthy nodes
// without an active one (coverage gap), over the eligible nodes $2 under
// mode $1 (security review B2; decision 50 as amended after the Phase 3
// load test). It is linear in devices, nodes and installations and never
// joins devices with nodes:
//
//   - wanted pairs: the eligible devices are counted per class (tier,
//     allowed regions), a handful of rows, and only the classes are joined
//     with the nodes;
//   - live pairs: each eligible device's installations are read once, by
//     one index probe per device and key (LATERAL on
//     vpn_peers_device_key_idx), and counted per (node, class); only those
//     counts, nodes x classes rows, are then matched with the nodes that
//     serve the class. The probe holds only the device and key conditions
//     and OFFSET 0 keeps it from being flattened into a join: otherwise the
//     planner, misled by small or fresh tables, may pick a partial index on
//     scope and status (or on node and engine) and filter every
//     installation once per device, or a nested loop that rescans the
//     eligible devices once per installation.
//
// The first design matched each device with the nodes before the probe;
// the planner estimated that product at a few rows where it is devices x
// nodes (1.3 million at 65,000 x 20) and nested the probe under it, so
// each device's installations were read once per node (the Phase 3 load
// test's finding 1).
const fleetCoverageSQL = `
	WITH e AS MATERIALIZED (SELECT d.id AS device_id, k.id AS key_id, s.tier, s.allowed_regions` + "%s" + `),
	cls AS (SELECT tier, allowed_regions, count(*) AS devices FROM e GROUP BY tier, allowed_regions),
	want AS (SELECT n.id AS node_id, sum(c.devices) AS wanted
	         FROM vpn_nodes n JOIN cls c ON c.tier = ANY(n.tiers)
	              AND (cardinality(c.allowed_regions) = 0 OR n.region_code = ANY(c.allowed_regions))
	         WHERE n.id = ANY($2::uuid[]) GROUP BY n.id),
	inst AS MATERIALIZED (SELECT p.node_id, e.tier, e.allowed_regions, count(*) AS live,
	              count(*) FILTER (WHERE p.status = 'active') AS active
	         FROM e CROSS JOIN LATERAL (
	              SELECT p.node_id, p.engine_id, p.scope, p.status FROM vpn_peers p
	              WHERE p.device_id = e.device_id AND p.device_key_id = e.key_id
	              OFFSET 0) p
	         WHERE p.scope = 'fleet' AND p.status IN ('provisioning', 'active')
	           AND p.node_id = ANY($2::uuid[]) AND p.engine_id = $3
	         GROUP BY p.node_id, e.tier, e.allowed_regions),
	have AS (SELECT i.node_id, sum(i.live) AS live, sum(i.active) AS active
	         FROM inst i JOIN vpn_nodes n ON n.id = i.node_id AND i.tier = ANY(n.tiers)
	              AND (cardinality(i.allowed_regions) = 0 OR n.region_code = ANY(i.allowed_regions))
	         GROUP BY i.node_id)
	SELECT COALESCE(sum(w.wanted - COALESCE(h.live, 0)), 0)::bigint,
	       COALESCE(sum(w.wanted - COALESCE(h.active, 0)) FILTER (WHERE st.health = 'healthy'), 0)::bigint
	FROM want w LEFT JOIN have h ON h.node_id = w.node_id JOIN vpn_node_status st ON st.node_id = w.node_id`

// coverageSQL is fleetCoverageSQL with the eligible devices' FROM clause
// (mode $1).
func coverageSQL() string { return fmt.Sprintf(fleetCoverageSQL, fleetDevicesFrom(1)) }

// ReadFleetHealth reads the fleet gauges' values. It runs in the worker's
// vpn_fleet_health task, never in the reconciler or an API request.
func ReadFleetHealth(ctx context.Context, pool *pgxpool.Pool, s FleetSettings) (FleetHealth, error) {
	h := FleetHealth{Installations: map[PeerStatus]int64{}}
	pools, err := ipam.FleetPools(ctx, pool)
	if err != nil {
		return h, err
	}
	for _, fp := range pools {
		live, q, err := ipam.FleetUsage(ctx, pool, fp)
		if err != nil {
			return h, err
		}
		h.Addresses = append(h.Addresses, FleetAddressUsage{Family: fp.Family, Live: live, Quarantined: q, Capacity: fp.Usable()})
	}
	// One statement: installations by status (vpn_peers_node_live_idx) and
	// the late renewals (vpn_peers_fleet_not_after_idx, 00060).
	var prov, act, rev int64
	if err := pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE status = 'provisioning'), count(*) FILTER (WHERE status = 'active'),
			count(*) FILTER (WHERE status = 'revoking'),
			(SELECT count(*) FROM vpn_peers p JOIN subscriptions s ON s.user_id = p.user_id AND s.status = 'active'
			 WHERE p.scope = 'fleet' AND p.status IN ('provisioning', 'active') AND p.not_after < now() + make_interval(secs => $1)
			   AND s.ends_at > p.not_after)
		FROM vpn_peers WHERE scope = 'fleet' AND status IN ('provisioning', 'active', 'revoking')`,
		FleetRenewalWarning.Seconds()).Scan(&prov, &act, &rev, &h.RenewalLate); err != nil {
		return h, fmt.Errorf("provisioning: count fleet installations: %w", err)
	}
	h.Installations[PeerProvisioning], h.Installations[PeerActive], h.Installations[PeerRevoking] = prov, act, rev
	if !s.On() {
		return h, nil
	}
	nodes, err := FleetEligibleNodes(ctx, pool, FleetOptions{})
	if err != nil || len(nodes) == 0 {
		return h, err
	}
	nodeIDs := make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		nodeIDs[i] = n.NodeID
	}
	if err := pool.QueryRow(ctx, coverageSQL(), s.EffectiveMode(), nodeIDs, DefaultEngineID).Scan(&h.Missing, &h.CoverageGap); err != nil {
		return h, fmt.Errorf("provisioning: count fleet coverage: %w", err)
	}
	return h, nil
}

// StoreFleetHealth writes h, measured under s's mode, as the fleet health
// snapshot (vpn_fleet_health, migration 00065) on the database clock.
func StoreFleetHealth(ctx context.Context, db database.DBTX, s FleetSettings, h FleetHealth) error {
	if _, err := db.Exec(ctx, `INSERT INTO vpn_fleet_health (id, mode, missing, coverage_gap, renewal_late, measured_at)
		VALUES (1, $1, $2, $3, $4, now())
		ON CONFLICT (id) DO UPDATE SET mode = EXCLUDED.mode, missing = EXCLUDED.missing, coverage_gap = EXCLUDED.coverage_gap,
			renewal_late = EXCLUDED.renewal_late, measured_at = EXCLUDED.measured_at`,
		s.EffectiveMode(), h.Missing, h.CoverageGap, h.RenewalLate); err != nil {
		return fmt.Errorf("provisioning: store fleet health: %w", err)
	}
	return nil
}

// StoredFleetHealth is the last stored fleet health snapshot.
type StoredFleetHealth struct {
	Mode                              string
	Missing, CoverageGap, RenewalLate int64
	MeasuredAt                        time.Time
}

// ReadStoredFleetHealth returns the last stored fleet health snapshot
// (nil before the first vpn_fleet_health run).
func ReadStoredFleetHealth(ctx context.Context, db database.DBTX) (*StoredFleetHealth, error) {
	var out StoredFleetHealth
	err := db.QueryRow(ctx, `SELECT mode, missing, coverage_gap, renewal_late, measured_at FROM vpn_fleet_health WHERE id = 1`).
		Scan(&out.Mode, &out.Missing, &out.CoverageGap, &out.RenewalLate, &out.MeasuredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // no snapshot yet
	}
	if err != nil {
		return nil, fmt.Errorf("provisioning: read fleet health: %w", err)
	}
	return &out, nil
}

// fleetRenewalDueSQL counts the live installations of the devices
// eligible under mode $1 whose not_after differs from their
// subscription's ends_at (FleetRenewalDue).
func fleetRenewalDueSQL() string {
	return `SELECT count(*) FROM vpn_peers p
		JOIN (SELECT d.id AS device_id, k.id AS key_id, s.ends_at` + fleetDevicesFrom(1) + `) e
		  ON e.device_id = p.device_id AND e.key_id = p.device_key_id
		WHERE p.scope = 'fleet' AND p.status IN ('provisioning', 'active') AND p.not_after IS DISTINCT FROM e.ends_at`
}

// FleetRenewalDue counts the live installations of eligible devices whose
// not_after differs from their subscription's ends_at.
func FleetRenewalDue(ctx context.Context, pool *pgxpool.Pool, s FleetSettings) (int64, error) {
	var n int64
	if err := pool.QueryRow(ctx, fleetRenewalDueSQL(), s.EffectiveMode()).Scan(&n); err != nil {
		return 0, fmt.Errorf("provisioning: count due renewals: %w", err)
	}
	return n, nil
}
