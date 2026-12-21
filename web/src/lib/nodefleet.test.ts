import { describe, expect, it } from "vitest";
import type { Schemas } from "@/api/client";
import { FLEET_REASONS, fleetApplies, fleetAttention, fleetLive, fleetRank, isFleetNode, poolFree, poolHigh, type NodeFleet } from "./nodefleet";

type Node = Schemas["Node"];

function fleet(over: Partial<NodeFleet> = {}): NodeFleet {
  return { eligible: true, reason: null, installations: 0, provisioning: 0, revoking: 0, failed: 0, ...over };
}

function node(over: Partial<Node> = {}): Node {
  return {
    enrolment_status: "enrolled",
    decommissioned_at: null,
    admin_state: "enabled",
    fleet_enabled: true,
    fleet: fleet(),
    ...over,
  } as Node;
}

const ineligible = (reason: NodeFleet["reason"], over: Partial<NodeFleet> = {}) => fleet({ eligible: false, reason, ...over });

describe("fleetLive", () => {
  it("adds active, setting up and removing", () => {
    expect(fleetLive(fleet({ installations: 3, provisioning: 2, revoking: 1, failed: 4 }))).toBe(6);
  });
});

describe("fleetApplies", () => {
  it("applies to an enrolled live node whose answer has the fleet", () => {
    expect(fleetApplies(node())).toBe(true);
    expect(fleetApplies(node({ fleet_enabled: false, fleet: ineligible("not_enabled") }))).toBe(true);
  });

  it("does not apply without the fleet field (mode off, nothing left)", () => {
    expect(fleetApplies(node({ fleet: undefined }))).toBe(false);
  });

  it("does not apply to a decommissioned or pending node without installations", () => {
    expect(fleetApplies(node({ decommissioned_at: "2026-12-01T00:00:00Z", fleet: ineligible("decommissioned") }))).toBe(false);
    expect(fleetApplies(node({ enrolment_status: "pending", fleet: ineligible("not_enrolled") }))).toBe(false);
  });

  it("applies to any node that still holds installations", () => {
    expect(fleetApplies(node({ decommissioned_at: "2026-12-01T00:00:00Z", fleet: ineligible("decommissioned", { revoking: 2 }) }))).toBe(true);
  });
});

describe("isFleetNode", () => {
  it("is true when eligible, even without installations", () => {
    expect(isFleetNode(node())).toBe(true);
  });

  it("is true while a node that is no longer eligible holds installations", () => {
    expect(isFleetNode(node({ fleet_enabled: false, fleet: ineligible("not_enabled", { installations: 4 }) }))).toBe(true);
  });

  it("is false for a node that is not eligible and holds nothing, or has no fleet field", () => {
    expect(isFleetNode(node({ fleet: ineligible("session_peers") }))).toBe(false);
    expect(isFleetNode(node({ fleet: undefined }))).toBe(false);
  });
});

describe("fleetAttention", () => {
  it("fires when allowed but not eligible", () => {
    expect(fleetAttention(node({ fleet: ineligible("not_synced") }))).toBe(true);
  });

  it("does not fire for a node an operator has not allowed", () => {
    expect(fleetAttention(node({ fleet_enabled: false, fleet: ineligible("not_enabled") }))).toBe(false);
  });

  it("does not fire when eligible, without the fleet field, or for retired and pending nodes", () => {
    expect(fleetAttention(node())).toBe(false);
    expect(fleetAttention(node({ fleet: undefined }))).toBe(false);
    expect(fleetAttention(node({ decommissioned_at: "2026-12-01T00:00:00Z", fleet: ineligible("decommissioned") }))).toBe(false);
    expect(fleetAttention(node({ enrolment_status: "pending", fleet: ineligible("not_enrolled") }))).toBe(false);
  });
});

describe("fleetRank", () => {
  it("is null where the fleet does not apply", () => {
    expect(fleetRank(node({ fleet: undefined }))).toBeNull();
    expect(fleetRank(node({ enrolment_status: "pending", fleet: ineligible("not_enrolled") }))).toBeNull();
  });

  it("orders allowed-but-not-eligible, eligible, not eligible, off", () => {
    expect(fleetRank(node({ fleet: ineligible("engine_subnet") }))).toBe(0);
    expect(fleetRank(node())).toBe(1);
    expect(fleetRank(node({ decommissioned_at: "2026-12-01T00:00:00Z", fleet: ineligible("decommissioned", { revoking: 1 }) }))).toBe(2);
    expect(fleetRank(node({ fleet_enabled: false, fleet: ineligible("not_enabled") }))).toBe(3);
  });
});

describe("fleet pools", () => {
  const pool = (live: number, quarantined: number, capacity = 100): Schemas["FleetPool"] => ({ family: 4, cidr: "10.200.0.0/16", capacity, live, quarantined });

  it("is high above 90% in use or in quarantine", () => {
    expect(poolHigh(pool(85, 5))).toBe(false);
    expect(poolHigh(pool(85, 6))).toBe(true);
    expect(poolHigh(pool(0, 0, 0))).toBe(false);
  });

  it("never counts fewer than zero free addresses", () => {
    expect(poolFree(pool(60, 10))).toBe(30);
    expect(poolFree(pool(95, 10))).toBe(0);
  });
});

describe("FLEET_REASONS", () => {
  it("lists every reason once, not_enabled after admin_state", () => {
    expect(new Set(FLEET_REASONS).size).toBe(FLEET_REASONS.length);
    expect(FLEET_REASONS.indexOf("not_enabled")).toBe(FLEET_REASONS.indexOf("admin_state") + 1);
  });
});
