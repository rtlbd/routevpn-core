package provisioning

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Fleet nodes (ADR-0048 Phase 3, plan section 1; decisions 29, 33, 34 and
// 39).
//
// A node may hold fleet installations when it is fleet-eligible: it syncs
// by revision (a vpn_node_sync row: fleet rows are delivered only through
// the change log), its Agent reports fleet_address.v1 (with
// FleetCapabilityHysteresis), it drives the awg backend with exactly one
// reported engine, named "default", whose IPv4 subnet is the IPv4 fleet range and which has
// no IPv6 subnet (IPv6 installations stay off until the engine's IPv6 path
// is verified, decision 33; the Agent requires a /128 for every peer of an
// engine that has one), its admin state is enabled or maintenance
// (disabled and draining remove installations, decision 34), an operator
// has opted it into the fleet (vpn_nodes.fleet_enabled, migration 00062:
// an Agent cannot make its node a fleet node on its own; turning it off
// removes the installations like draining), it is enrolled and not
// decommissioned, and it holds no live session peer (a
// fleet node is fleet-only, decision 39). Health does not matter: it gates
// only the profile's node list, so a flapping node does not churn its
// installations. Tiers and regions are a device's matter (its
// subscription), not the node's, and are decided per installation.
//
// The fleet reconciler (fleet.go, Phase 3D) installs on, and only on,
// the eligible nodes, and creates nothing on a node that joined revision
// sync less than FleetSyncHold ago (fleetNodeGate).

// FleetCapabilityHysteresis is how long a node stays fleet-capable after
// the first heartbeat that no longer reports fleet_address.v1 (migration
// 00057), so that a capability that disappears for a moment does not
// remove up to 65,532 installations.
const FleetCapabilityHysteresis = 10 * time.Minute

// FleetSyncHold is how long a node must have been in revision sync without
// a break (its vpn_node_sync row is deleted when it leaves, so the row's
// created_at is the start of the current membership) before fleet
// installations are created on it or it is offered to clients (security
// review S2). Leaving sync revokes every installation of the node, so a
// node that keeps leaving and joining would otherwise churn up to 65,532
// installations per cycle; the hold also gives an operator time to notice
// (routevpn_nodegw_sync_cycles_total).
const FleetSyncHold = 10 * time.Minute

// Reasons a node is not fleet-eligible (FleetNodeState.Ineligible), in
// the order they are checked.
const (
	FleetNotEnrolled    = "not_enrolled"
	FleetDecommissioned = "decommissioned"
	FleetAdminState     = "admin_state"
	// FleetNotEnabled: no operator has opted the node into the fleet
	// (vpn_nodes.fleet_enabled).
	FleetNotEnabled   = "not_enabled"
	FleetNotSynced    = "not_synced"
	FleetNoCapability = "no_capability"
	FleetNotAWG       = "not_awg"
	FleetEngineCount  = "engine_count"
	// FleetEngineNotDefault: the one engine is not named "default". The
	// Agent reports fleet_address.v1 only for a single awg engine called
	// "default", and fleet installations and the probe peer are placed on
	// that engine only.
	FleetEngineNotDefault = "engine_not_default"
	FleetEngineSubnet     = "engine_subnet"
	FleetEngineIPv6       = "engine_ipv6"
	FleetHasSessionPeers  = "session_peers"
)

// FleetNodeState is what decides a node's fleet eligibility.
type FleetNodeState struct {
	NodeID         uuid.UUID
	Enrolled       bool
	Decommissioned bool
	AdminState     string
	// FleetEnabled: an operator opted the node into the fleet.
	FleetEnabled bool
	// Syncs: the node has a vpn_node_sync row.
	Syncs bool
	// SyncHeld: the node's sync row is older than FleetSyncHold (database
	// clock). It gates creation (fleetNodeGate), not eligibility: a node in
	// its hold keeps what it has (nothing, after a leave).
	SyncHeld bool
	// Backend is the latest heartbeat's engine backend ("" if none).
	Backend string
	// CapabilityReported: the latest heartbeat reports fleet_address.v1.
	CapabilityReported bool
	// CapableSince and CapabilityLostAt are the capability period
	// (migration 00057).
	CapableSince     *time.Time
	CapabilityLostAt *time.Time
	// CapabilityHeld: the capability is reported, or was lost less than
	// FleetCapabilityHysteresis ago (database clock).
	CapabilityHeld bool
	// Engines counts the node's reported (not withdrawn) engines; EngineID,
	// IPv4Subnet and IPv6Subnet describe the first of them by ID (zero
	// prefixes when unknown).
	Engines    int
	EngineID   string
	IPv4Subnet netip.Prefix
	IPv6Subnet netip.Prefix
	// SubnetIsFleet: the engine's IPv4 subnet is the IPv4 fleet range;
	// IPv6IsFleet: its IPv6 subnet is the stored IPv6 fleet range.
	SubnetIsFleet bool
	IPv6IsFleet   bool
	// SessionPeers: the node holds a provisioning, active or revoking
	// session peer.
	SessionPeers bool
}

// FleetOptions are the deployment's fleet settings that eligibility
// depends on.
type FleetOptions struct {
	// IPv6 allows an engine whose IPv6 subnet is the IPv6 fleet range.
	// Off (decision 33, until the Debian 13 nodes verify the engine's
	// IPv6 path), an engine with any IPv6 subnet is not eligible.
	IPv6 bool
}

// Ineligible returns why the node is not fleet-eligible (the first failed
// condition, one of the Fleet* reasons), or "" if it is.
func (s FleetNodeState) Ineligible(o FleetOptions) string {
	switch {
	case !s.Enrolled:
		return FleetNotEnrolled
	case s.Decommissioned:
		return FleetDecommissioned
	case s.AdminState != "enabled" && s.AdminState != "maintenance":
		return FleetAdminState
	case !s.FleetEnabled:
		return FleetNotEnabled
	case !s.Syncs:
		return FleetNotSynced
	case !s.CapabilityHeld:
		return FleetNoCapability
	case s.Backend != EngineBackendAWG:
		return FleetNotAWG
	case s.Engines != 1:
		return FleetEngineCount
	case s.EngineID != DefaultEngineID:
		return FleetEngineNotDefault
	case !s.SubnetIsFleet:
		return FleetEngineSubnet
	case s.IPv6Subnet.IsValid() && (!o.IPv6 || !s.IPv6IsFleet):
		return FleetEngineIPv6
	case s.SessionPeers:
		return FleetHasSessionPeers
	}
	return ""
}

// Eligible reports whether the node may hold fleet installations.
func (s FleetNodeState) Eligible(o FleetOptions) bool { return s.Ineligible(o) == "" }

const fleetNodeQuery = `
	SELECT n.id, n.enrolment_status = 'enrolled', n.decommissioned_at IS NOT NULL, n.admin_state, n.fleet_enabled,
	       EXISTS (SELECT 1 FROM vpn_node_sync y WHERE y.node_id = n.id),
	       EXISTS (SELECT 1 FROM vpn_node_sync y WHERE y.node_id = n.id AND y.created_at <= now() - make_interval(secs => $3)),
	       COALESCE(s.engine_backend, ''), COALESCE($1 = ANY(s.capabilities), false),
	       s.fleet_capable_since, s.fleet_capable_lost_at,
	       COALESCE(s.fleet_capable_since IS NOT NULL
	                AND (s.fleet_capable_lost_at IS NULL OR s.fleet_capable_lost_at > now() - make_interval(secs => $2)), false),
	       (SELECT count(*) FROM vpn_node_engines e WHERE e.node_id = n.id AND e.withdrawn_at IS NULL),
	       COALESCE(e1.engine_id, ''), e1.ipv4_subnet, e1.ipv6_subnet,
	       COALESCE(e1.ipv4_subnet = f4.cidr, false), COALESCE(e1.ipv6_subnet = f6.cidr, false),
	       -- vpn_peers_session_live_idx (the predicate matches it).
	       EXISTS (SELECT 1 FROM vpn_peers v WHERE v.node_id = n.id
	               AND v.scope = 'session' AND v.status IN ('provisioning', 'active', 'revoking'))
	FROM vpn_nodes n
	JOIN vpn_node_status s ON s.node_id = n.id
	LEFT JOIN LATERAL (SELECT e.engine_id, e.ipv4_subnet, e.ipv6_subnet FROM vpn_node_engines e
	                   WHERE e.node_id = n.id AND e.withdrawn_at IS NULL ORDER BY e.engine_id LIMIT 1) e1 ON true
	LEFT JOIN vpn_fleet_pools f4 ON f4.family = 4
	LEFT JOIN vpn_fleet_pools f6 ON f6.family = 6`

// FleetNodeStates reads the fleet eligibility state of the given nodes
// (every node when ids is empty), ordered by node ID; unknown IDs are left
// out.
func FleetNodeStates(ctx context.Context, db database.DBTX, ids ...uuid.UUID) ([]FleetNodeState, error) {
	q := fleetNodeQuery + ` WHERE n.decommissioned_at IS NULL ORDER BY n.id`
	args := []any{ipam.CapabilityFleetAddress, FleetCapabilityHysteresis.Seconds(), FleetSyncHold.Seconds()}
	if len(ids) > 0 {
		q = fleetNodeQuery + ` WHERE n.id = ANY($4) ORDER BY n.id`
		args = append(args, ids)
	}
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("provisioning: read fleet node states: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (FleetNodeState, error) {
		var s FleetNodeState
		var v4, v6 *netip.Prefix
		err := r.Scan(&s.NodeID, &s.Enrolled, &s.Decommissioned, &s.AdminState, &s.FleetEnabled, &s.Syncs, &s.SyncHeld, &s.Backend,
			&s.CapabilityReported,
			&s.CapableSince, &s.CapabilityLostAt, &s.CapabilityHeld, &s.Engines, &s.EngineID, &v4, &v6,
			&s.SubnetIsFleet, &s.IPv6IsFleet, &s.SessionPeers)
		if v4 != nil {
			s.IPv4Subnet = *v4
		}
		if v6 != nil {
			s.IPv6Subnet = *v6
		}
		return s, err
	})
	if err != nil {
		return nil, fmt.Errorf("provisioning: read fleet node states: %w", err)
	}
	return out, nil
}

// FleetEligibleNodes returns the states of the fleet-eligible nodes (not
// decommissioned), ordered by node ID.
func FleetEligibleNodes(ctx context.Context, db database.DBTX, o FleetOptions) ([]FleetNodeState, error) {
	all, err := FleetNodeStates(ctx, db)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, s := range all {
		if s.Eligible(o) {
			out = append(out, s)
		}
	}
	return out, nil
}

// Node classes of routevpn_nodegw_sync_cycles_total.
const (
	NodeClassFleet    = "fleet"
	NodeClassStandard = "standard"
)

// NodeSyncClass is the node's class for the revision sync metrics:
// NodeClassFleet when an operator opted it into the fleet, else
// NodeClassStandard (also on an error, which it returns).
func NodeSyncClass(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (string, error) {
	var fleet bool
	if err := db.QueryRow(ctx, `SELECT COALESCE((SELECT fleet_enabled FROM vpn_nodes WHERE id = $1), false)`, nodeID).Scan(&fleet); err != nil {
		return NodeClassStandard, fmt.Errorf("provisioning: read node class: %w", err)
	}
	if fleet {
		return NodeClassFleet, nil
	}
	return NodeClassStandard, nil
}
