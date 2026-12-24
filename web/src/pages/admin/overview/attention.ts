import type { Schemas } from "@/api/client";

/**
 * The admin overview's "Needs attention" list, built from the sources the
 * signed-in staff member may read. Pure so that it can be tested without
 * rendering: the page passes each query's state in and renders the result.
 *
 * Every figure comes from a complete answer of the API: the node list is
 * not paginated (at most 1000), and payments in review are fetched as one
 * page whose fullness says whether there may be more. Pending wallet
 * top-ups are counted by the API.
 */

export type AttentionSource = "nodes" | "payments" | "topups";

/** One query as the list needs it. `allowed` is `can(permission)`. */
export interface SourceInput<T> {
  allowed: boolean;
  error: unknown;
  data: T | undefined;
}

export type AttentionNode = Pick<Schemas["Node"], "id" | "name" | "health" | "health_reason" | "health_changed_at">;
export type AttentionPayment = Pick<Schemas["AdminPayment"], "id" | "created_at">;

export interface AttentionInput {
  nodes: SourceInput<AttentionNode[]>;
  payments: SourceInput<AttentionPayment[]>;
  topups: SourceInput<Pick<Schemas["WalletSummary"], "pending_topups">>;
  /** The `limit` the payments query asked for; a full page may have more behind it. */
  paymentsPageSize: number;
}

export type AttentionItem =
  | { kind: "node"; key: string; nodeId: string; name: string; reason: AttentionNode["health_reason"]; since: string }
  /** Unhealthy nodes beyond the ones listed by name. */
  | { kind: "nodesMore"; key: string; count: number }
  /** Payments in review, summarised: `more` when the page was full. `oldest` only when the list is complete. */
  | { kind: "payments"; key: string; count: number; more: boolean; oldest: string | null }
  | { kind: "topups"; key: string; count: number };

export type AttentionSection =
  | { source: AttentionSource; state: "loading" }
  | { source: AttentionSource; state: "error"; error: unknown }
  | { source: AttentionSource; state: "ready"; items: AttentionItem[] };

export interface Attention {
  /** False when the user may read none of the sources: the panel is not shown. */
  visible: boolean;
  sections: AttentionSection[];
  /** Every permitted source answered and none has anything waiting. */
  allClear: boolean;
}

/** Unhealthy nodes listed by name before the rest are summarised. */
export const MAX_NODES_LISTED = 5;

function section<T>(source: AttentionSource, s: SourceInput<T>, items: (data: T) => AttentionItem[]): AttentionSection | null {
  if (!s.allowed) return null;
  // Data already shown stays shown while a background refetch fails.
  if (s.data !== undefined) return { source, state: "ready", items: items(s.data) };
  if (s.error) return { source, state: "error", error: s.error };
  // No data and no error yet: the first load is in flight.
  return { source, state: "loading" };
}

function nodeItems(nodes: AttentionNode[]): AttentionItem[] {
  // Longest-unhealthy first: those have waited longest.
  const bad = nodes
    .filter((n) => n.health === "unhealthy")
    .sort((a, b) => Date.parse(a.health_changed_at) - Date.parse(b.health_changed_at) || a.name.localeCompare(b.name));
  const listed: AttentionItem[] = bad.slice(0, MAX_NODES_LISTED).map((n) => ({
    kind: "node",
    key: `node:${n.id}`,
    nodeId: n.id,
    name: n.name,
    reason: n.health_reason,
    since: n.health_changed_at,
  }));
  if (bad.length > MAX_NODES_LISTED) listed.push({ kind: "nodesMore", key: "nodes:more", count: bad.length - MAX_NODES_LISTED });
  return listed;
}

function paymentItems(payments: AttentionPayment[], pageSize: number): AttentionItem[] {
  if (payments.length === 0) return [];
  const more = payments.length >= pageSize;
  // Newest first from the API; the last one is the oldest only if the list is complete.
  const oldest = more ? null : payments.reduce((o, p) => (Date.parse(p.created_at) < Date.parse(o) ? p.created_at : o), payments[0]!.created_at);
  return [{ kind: "payments", key: "payments:review", count: payments.length, more, oldest }];
}

export function buildAttention(input: AttentionInput): Attention {
  const sections = [
    section("nodes", input.nodes, nodeItems),
    section("payments", input.payments, (d) => paymentItems(d, input.paymentsPageSize)),
    section("topups", input.topups, (d) => (d.pending_topups ? [{ kind: "topups", key: "topups:pending", count: d.pending_topups }] : [])),
  ].filter((s): s is AttentionSection => s !== null);
  return {
    visible: sections.length > 0,
    sections,
    allClear: sections.length > 0 && sections.every((s) => s.state === "ready" && s.items.length === 0),
  };
}
