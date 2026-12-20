import type { Schemas } from "@/api/client";

/**
 * Fleet installations of a node (ADR-0048 Phase 3). The backend decides
 * eligibility and its reason; these helpers only read them.
 */
export type NodeFleet = Schemas["NodeFleet"];
export type FleetReason = NonNullable<NodeFleet["reason"]>;
type Node = Schemas["Node"];

/**
 * Every reason the API documents, in the order it checks them. A record so
 * that a value added to the contract fails the compiler until it is listed
 * (and translated).
 */
const REASONS: Record<FleetReason, true> = {
  not_enrolled: true,
  decommissioned: true,
  admin_state: true,
  not_enabled: true,
  not_synced: true,
  no_capability: true,
  not_awg: true,
  engine_count: true,
  engine_not_default: true,
  engine_subnet: true,
  engine_ipv6: true,
  session_peers: true,
};
export const FLEET_REASONS = Object.keys(REASONS) as FleetReason[];

/** Installations the node holds or still has to apply: active, setting up and removing. */
export function fleetLive(f: NodeFleet): number {
  return f.installations + f.provisioning + f.revoking;
}

/**
 * Whether the node's fleet state means anything: for an enrolled, live node
 * whose answer carries it (the fleet mode is on), or for any node that
 * still holds installations.
 */
export function fleetApplies(n: Node): boolean {
  if (n.fleet && fleetLive(n.fleet) > 0) return true;
  return n.fleet !== undefined && !n.decommissioned_at && n.enrolment_status === "enrolled";
}

/**
 * A node that serves the fleet: eligible, or still holding installations.
 * Its engine's peer count is not limited by `max_peers` (fleet
 * installations do not count against it), so it shows no load share.
 */
export function isFleetNode(n: Node): boolean {
  return !!n.fleet && (n.fleet.eligible || fleetLive(n.fleet) > 0);
}

/**
 * An operator allowed the fleet on this node but it is not eligible. Only
 * for enrolled, live nodes: a retired or not yet enrolled node keeps its
 * opt-in, which needs no attention.
 */
export function fleetAttention(n: Node): boolean {
  return n.fleet_enabled === true && !!n.fleet && !n.fleet.eligible && !n.decommissioned_at && n.enrolment_status === "enrolled";
}

/**
 * Sort rank for the node list, most urgent first: allowed but not
 * eligible, eligible, not eligible, off. Null when the fleet does not apply.
 */
export function fleetRank(n: Node): number | null {
  if (!fleetApplies(n) || !n.fleet) return null;
  if (n.fleet_enabled === false) return 3;
  if (n.fleet.eligible) return 1;
  if (fleetAttention(n)) return 0;
  return 2;
}

/** Above this share in use or in quarantine a fleet pool runs low (alert RouteVPNFleetAddressesLow). */
export const POOL_HIGH = 0.9;

/** The fleet address pool is nearly used up. */
export function poolHigh(p: Schemas["FleetPool"]): boolean {
  return p.capacity > 0 && (p.live + p.quarantined) / p.capacity > POOL_HIGH;
}

/** Addresses still free in the pool. */
export function poolFree(p: Schemas["FleetPool"]): number {
  return Math.max(0, p.capacity - p.live - p.quarantined);
}
