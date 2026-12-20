import type { Schemas } from "@/api/client";

/**
 * Revision sync of a node (ADR-0048). The backend decides each state,
 * including "lagging"; these helpers only read it and hold no thresholds.
 */
export type NodeSync = Schemas["NodeSync"];

/**
 * Whether the node's peer sync means anything: not for a decommissioned or
 * not yet enrolled node, nor for a response without the field.
 */
export function syncApplies(n: Schemas["Node"]): boolean {
  if (n.decommissioned_at || n.enrolment_status === "pending") return false;
  return n.sync !== undefined;
}

/** A sync node that needs an operator: lagging, or with peers that failed to apply. */
export function syncAttention(s: NodeSync | null | undefined): boolean {
  return s != null && (s.state === "lagging" || s.failed_peers > 0);
}

/**
 * Sort rank for the node list, most urgent first: lagging, failed peers,
 * full sync, catching up (and states this dashboard does not know yet), in
 * sync, mailbox. Null when sync does not apply.
 */
export function syncRank(n: Schemas["Node"]): number | null {
  if (!syncApplies(n)) return null;
  const s = n.sync;
  if (!s) return 5;
  if (s.state === "lagging") return 0;
  if (s.failed_peers > 0) return 1;
  if (s.state === "snapshot") return 2;
  if (s.state === "in_sync") return 4;
  return 3;
}
