import { describe, expect, it } from "vitest";
import { buildAttention, MAX_NODES_LISTED, type AttentionInput, type AttentionNode, type AttentionPayment } from "./attention";

const node = (id: string, health: AttentionNode["health"], since = "2026-12-01T00:00:00Z"): AttentionNode => ({
  id,
  name: `node-${id}`,
  health,
  health_reason: health === "unhealthy" ? "heartbeat_missed" : null,
  health_changed_at: since,
});
const pay = (id: string, at: string): AttentionPayment => ({ id, created_at: at });

const ready = <T>(data: T) => ({ allowed: true, error: null, data });
const off = { allowed: false, error: null, data: undefined };

function input(over: Partial<AttentionInput>): AttentionInput {
  return { nodes: ready<AttentionNode[]>([]), payments: ready<AttentionPayment[]>([]), topups: ready({ pending_topups: 0 }), paymentsPageSize: 100, ...over };
}

describe("buildAttention", () => {
  it("is hidden when no source is permitted", () => {
    const a = buildAttention(input({ nodes: off, payments: off, topups: off }));
    expect(a.visible).toBe(false);
    expect(a.allClear).toBe(false);
    expect(a.sections).toEqual([]);
  });

  it("is all clear only when every permitted source answered with nothing", () => {
    expect(buildAttention(input({ nodes: ready([node("a", "healthy")]) })).allClear).toBe(true);
    expect(buildAttention(input({ payments: off })).allClear).toBe(true);
    const loading = buildAttention(input({ payments: { allowed: true, error: null, data: undefined } }));
    expect(loading.allClear).toBe(false);
    expect(loading.sections[1]).toEqual({ source: "payments", state: "loading" });
  });

  it("reports an error per source and keeps the other source's items", () => {
    const err = new Error("boom");
    const a = buildAttention(input({ nodes: ready([node("a", "unhealthy")]), payments: { allowed: true, error: err, data: undefined } }));
    expect(a.allClear).toBe(false);
    expect(a.sections[0]).toMatchObject({ source: "nodes", state: "ready", items: [{ kind: "node", nodeId: "a" }] });
    expect(a.sections[1]).toEqual({ source: "payments", state: "error", error: err });
  });

  it("keeps showing loaded data when a refetch fails", () => {
    const a = buildAttention(input({ nodes: { allowed: true, error: new Error("x"), data: [node("a", "unhealthy")] } }));
    expect(a.sections[0]).toMatchObject({ state: "ready" });
  });

  it("lists only unhealthy nodes, longest-unhealthy first, then summarises the rest", () => {
    const nodes = [
      node("ok", "healthy"),
      node("unk", "unknown"),
      ...Array.from({ length: MAX_NODES_LISTED + 2 }, (_, i) => node(`n${i}`, "unhealthy", `2026-12-0${9 - i}T00:00:00Z`)),
    ];
    const s = buildAttention(input({ nodes: ready(nodes) })).sections[0];
    if (s?.state !== "ready") throw new Error("not ready");
    expect(s.items).toHaveLength(MAX_NODES_LISTED + 1);
    expect(s.items[0]).toMatchObject({ kind: "node", nodeId: `n${MAX_NODES_LISTED + 1}` });
    expect(s.items.at(-1)).toEqual({ kind: "nodesMore", key: "nodes:more", count: 2 });
  });

  it("summarises payments in review with the oldest when the list is complete", () => {
    const s = buildAttention(input({ payments: ready([pay("2", "2026-12-10T00:00:00Z"), pay("1", "2026-12-08T00:00:00Z")]) })).sections[1];
    expect(s).toEqual({
      source: "payments",
      state: "ready",
      items: [{ kind: "payments", key: "payments:review", count: 2, more: false, oldest: "2026-12-08T00:00:00Z" }],
    });
  });

  it("marks a full page of payments as possibly more and claims no oldest", () => {
    const s = buildAttention(input({ paymentsPageSize: 2, payments: ready([pay("2", "2026-12-10T00:00:00Z"), pay("1", "2026-12-08T00:00:00Z")]) })).sections[1];
    expect(s).toMatchObject({ state: "ready", items: [{ count: 2, more: true, oldest: null }] });
  });

  it("shows pending top-ups as one line, and nothing when none wait", () => {
    expect(buildAttention(input({ topups: ready({ pending_topups: 3 }) })).sections[2]).toEqual({ source: "topups", state: "ready", items: [{ kind: "topups", key: "topups:pending", count: 3 }] });
    expect(buildAttention(input({})).sections[2]).toEqual({ source: "topups", state: "ready", items: [] });
    expect(buildAttention(input({ topups: ready({ pending_topups: 1 }) })).allClear).toBe(false);
  });
});
