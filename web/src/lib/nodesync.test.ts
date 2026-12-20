import { describe, expect, it } from "vitest";
import type { Schemas } from "@/api/client";
import { syncApplies, syncAttention, syncRank, type NodeSync } from "./nodesync";

type Node = Schemas["Node"];

function sync(over: Partial<NodeSync> = {}): NodeSync {
  return {
    state: "in_sync",
    desired_revision: 10,
    durable_revision: 10,
    behind: 0,
    last_ack_at: "2026-12-20T10:00:00Z",
    last_full_at: null,
    last_full_reason: null,
    oldest_unstored_seconds: null,
    failed_peers: 0,
    ...over,
  };
}

function node(over: Partial<Node> = {}): Node {
  return {
    enrolment_status: "enrolled",
    decommissioned_at: null,
    health: "healthy",
    admin_state: "enabled",
    sync: sync(),
    ...over,
  } as Node;
}

describe("syncApplies", () => {
  it("applies to an enrolled live node, with or without revision sync", () => {
    expect(syncApplies(node())).toBe(true);
    expect(syncApplies(node({ sync: null }))).toBe(true);
  });

  it("does not apply to a decommissioned node", () => {
    expect(syncApplies(node({ decommissioned_at: "2026-12-01T00:00:00Z" }))).toBe(false);
  });

  it("does not apply to a node that has not enrolled", () => {
    expect(syncApplies(node({ enrolment_status: "pending" }))).toBe(false);
  });

  it("does not apply when the response has no sync field", () => {
    const n = node();
    delete (n as Partial<Node>).sync;
    expect(syncApplies(n)).toBe(false);
  });
});

describe("syncAttention", () => {
  it("is false for a mailbox node or a missing value", () => {
    expect(syncAttention(null)).toBe(false);
    expect(syncAttention(undefined)).toBe(false);
  });

  it("is true when lagging", () => {
    expect(syncAttention(sync({ state: "lagging", behind: 4, oldest_unstored_seconds: 90 }))).toBe(true);
  });

  it("is true for an in-sync node with failed peers", () => {
    expect(syncAttention(sync({ failed_peers: 2 }))).toBe(true);
  });

  it("is false while syncing normally", () => {
    for (const state of ["in_sync", "catching_up", "snapshot"] as const) expect(syncAttention(sync({ state }))).toBe(false);
  });

  it("is false for a state this dashboard does not know", () => {
    expect(syncAttention(sync({ state: "resyncing" as NodeSync["state"] }))).toBe(false);
  });
});

describe("syncRank", () => {
  it("is null where sync does not apply, even when lagging", () => {
    expect(syncRank(node({ decommissioned_at: "2026-12-01T00:00:00Z", sync: sync({ state: "lagging" }) }))).toBeNull();
    expect(syncRank(node({ enrolment_status: "pending", sync: sync({ state: "lagging" }) }))).toBeNull();
  });

  it("orders the most urgent first", () => {
    expect(syncRank(node({ sync: sync({ state: "lagging", failed_peers: 3 }) }))).toBe(0);
    expect(syncRank(node({ sync: sync({ failed_peers: 1 }) }))).toBe(1);
    expect(syncRank(node({ sync: sync({ state: "snapshot", failed_peers: 1 }) }))).toBe(1);
    expect(syncRank(node({ sync: sync({ state: "snapshot" }) }))).toBe(2);
    expect(syncRank(node({ sync: sync({ state: "catching_up", behind: 2 }) }))).toBe(3);
    expect(syncRank(node({ sync: sync() }))).toBe(4);
    expect(syncRank(node({ sync: null }))).toBe(5);
  });

  it("ranks an unknown state with catching up", () => {
    expect(syncRank(node({ sync: sync({ state: "resyncing" as NodeSync["state"] }) }))).toBe(3);
  });
});
