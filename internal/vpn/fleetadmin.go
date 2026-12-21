package vpn

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// Administrators' fleet views (ADR-0048 Phase 3, step 3E).

// FleetNodeCounts are a node's live fleet installations by status, and
// those of them whose latest apply the Agent reported as failed.
type FleetNodeCounts struct {
	Provisioning, Active, Revoking, Failed int64
}

// Live is the number of live installations.
func (c FleetNodeCounts) Live() int64 { return c.Provisioning + c.Active + c.Revoking }

// NodeFleet is a node's fleet state as the admin node views show it.
type NodeFleet struct {
	Eligible bool
	// Reason is why the node is not fleet-eligible (a provisioning.Fleet*
	// reason); empty when it is.
	Reason string
	FleetNodeCounts
}

// fleetNodeInstallations counts the live fleet installations of the given
// nodes (vpn_peers_node_live_idx); nodes without any are left out.
func (s *Service) fleetNodeInstallations(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]FleetNodeCounts, error) {
	out := map[uuid.UUID]FleetNodeCounts{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT node_id,
			count(*) FILTER (WHERE status = 'provisioning'), count(*) FILTER (WHERE status = 'active'),
			count(*) FILTER (WHERE status = 'revoking'), count(*) FILTER (WHERE last_apply_error IS NOT NULL)
		FROM vpn_peers WHERE node_id = ANY($1) AND status IN ('provisioning', 'active', 'revoking') AND scope = 'fleet'
		GROUP BY node_id`, ids)
	if err != nil {
		return nil, fmt.Errorf("vpn: count fleet installations per node: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var c FleetNodeCounts
		if err := rows.Scan(&id, &c.Provisioning, &c.Active, &c.Revoking, &c.Failed); err != nil {
			return nil, fmt.Errorf("vpn: count fleet installations per node: %w", err)
		}
		out[id] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("vpn: count fleet installations per node: %w", err)
	}
	return out, nil
}

// AdminNodeFleet returns the fleet state of the given nodes (nodes:read):
// every node while the fleet mode is on, else only the nodes that still
// hold live fleet installations (being revoked after the mode was turned
// off). A node without a status row is not eligible (not_enrolled).
func (s *Service) AdminNodeFleet(ctx context.Context, actor *authctx.Principal, ids []uuid.UUID) (map[uuid.UUID]NodeFleet, error) {
	if !actor.Has(PermNodesRead) {
		return nil, ErrForbidden
	}
	out := map[uuid.UUID]NodeFleet{}
	counts, err := s.fleetNodeInstallations(ctx, ids)
	if err != nil {
		return nil, err
	}
	show := ids
	if !s.fleet.On() {
		show = show[:0:0]
		for _, id := range ids {
			if counts[id].Live() > 0 {
				show = append(show, id)
			}
		}
	}
	if len(show) == 0 {
		return out, nil
	}
	states, err := provisioning.FleetNodeStates(ctx, s.pool, show...)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]provisioning.FleetNodeState, len(states))
	for _, st := range states {
		byID[st.NodeID] = st
	}
	o := provisioning.FleetOptions{IPv6: s.fleet.IPv6}
	for _, id := range show {
		nf := NodeFleet{Reason: provisioning.FleetNotEnrolled, FleetNodeCounts: counts[id]}
		if st, ok := byID[id]; ok {
			nf.Reason = st.Ineligible(o)
		}
		nf.Eligible = nf.Reason == ""
		out[id] = nf
	}
	return out, nil
}

// FleetPoolUsage is one fleet address pool's usage.
type FleetPoolUsage struct {
	Family                      int
	Prefix                      netip.Prefix
	Capacity, Live, Quarantined int64
}

// FleetOverview is the fleet's state for administrators.
type FleetOverview struct {
	// Mode is the effective VPN_FLEET_MODE (off, staff or all).
	Mode          string
	Pools         []FleetPoolUsage
	EligibleNodes int
	Installations map[provisioning.PeerStatus]int64
	// Missing and CoverageGap are as in provisioning.FleetHealth, from the
	// worker's last vpn_fleet_health run (CoverageMeasuredAt): 0 while the
	// mode is off, nil when no run under the current mode is stored or the
	// last one is older than FleetHealthStale.
	Missing, CoverageGap *int64
	// CoverageMeasuredAt is when the stored counts were measured (nil
	// without a stored run).
	CoverageMeasuredAt *time.Time
	// RenewalLate: live installations whose not_after is within
	// provisioning.FleetRenewalWarning while their active subscription
	// ends later.
	RenewalLate int64
	// KeySharedDevices counts the devices that count as sharing their key
	// across nodes now (decision 46).
	KeySharedDevices int
}

// FleetHealthStale: stored coverage counts older than this are not shown
// (the worker's vpn_fleet_health task writes them every minute; the
// routevpn_periodic_last_success_timestamp_seconds alert reports a task
// that stops).
const FleetHealthStale = 10 * time.Minute

// AdminFleet reads the fleet's state (nodes:read). Pools, installations,
// late renewals and key sharing are index-backed counts read on request;
// the coverage counts are the worker's last vpn_fleet_health measurement
// (security review B2), so a request never counts coverage itself.
func (s *Service) AdminFleet(ctx context.Context, actor *authctx.Principal) (*FleetOverview, error) {
	if !actor.Has(PermNodesRead) {
		return nil, ErrForbidden
	}
	out := &FleetOverview{Mode: s.fleet.EffectiveMode(), Pools: []FleetPoolUsage{},
		Installations: map[provisioning.PeerStatus]int64{}}
	pools, err := ipam.FleetPools(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	for _, fp := range pools {
		live, q, err := ipam.FleetUsage(ctx, s.pool, fp)
		if err != nil {
			return nil, err
		}
		out.Pools = append(out.Pools, FleetPoolUsage{Family: fp.Family, Prefix: fp.Prefix, Capacity: fp.Usable(), Live: live,
			Quarantined: q})
	}
	eligible, err := provisioning.FleetEligibleNodes(ctx, s.pool, provisioning.FleetOptions{IPv6: s.fleet.IPv6})
	if err != nil {
		return nil, err
	}
	out.EligibleNodes = len(eligible)
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM vpn_peers WHERE scope = 'fleet'
		AND status IN ('provisioning', 'active', 'revoking') GROUP BY status`)
	if err != nil {
		return nil, fmt.Errorf("vpn: count fleet installations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var st provisioning.PeerStatus
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			return nil, fmt.Errorf("vpn: count fleet installations: %w", err)
		}
		out.Installations[st] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("vpn: count fleet installations: %w", err)
	}
	// vpn_peers_fleet_not_after_idx (00060), as routevpn_vpn_fleet_renewal_late.
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peers p
		JOIN subscriptions s ON s.user_id = p.user_id AND s.status = 'active'
		WHERE p.scope = 'fleet' AND p.status IN ('provisioning', 'active') AND p.not_after < now() + make_interval(secs => $1)
		  AND s.ends_at > p.not_after`, provisioning.FleetRenewalWarning.Seconds()).Scan(&out.RenewalLate); err != nil {
		return nil, fmt.Errorf("vpn: count late renewals: %w", err)
	}
	if out.KeySharedDevices, err = provisioning.KeyShareDevices(ctx, s.pool); err != nil {
		return nil, err
	}
	var zero int64
	stored, err := provisioning.ReadStoredFleetHealth(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	if stored != nil {
		at := stored.MeasuredAt.UTC()
		out.CoverageMeasuredAt = &at
	}
	if !s.fleet.On() {
		out.Missing, out.CoverageGap = &zero, &zero
		return out, nil
	}
	var fresh bool
	if stored != nil && stored.Mode == out.Mode {
		if err := s.pool.QueryRow(ctx, `SELECT $1::timestamptz > now() - make_interval(secs => $2)`, stored.MeasuredAt,
			FleetHealthStale.Seconds()).Scan(&fresh); err != nil {
			return nil, fmt.Errorf("vpn: read the clock: %w", err)
		}
	}
	if fresh {
		out.Missing, out.CoverageGap = &stored.Missing, &stored.CoverageGap
	}
	return out, nil
}

// LocalSwitchingForAll reports whether every account may use the fleet
// profile (VPN_FLEET_MODE=all): what the public app configuration tells.
func (s *Service) LocalSwitchingForAll() bool {
	return s.fleet.EffectiveMode() == provisioning.FleetModeAll
}
