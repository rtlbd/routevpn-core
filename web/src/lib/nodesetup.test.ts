import { describe, expect, it } from "vitest";
import type { Schemas } from "@/api/client";
import { FLEET_SETUP_STEPS, SETUP_STEPS, inSetup, setupKind, setupProgress } from "./nodesetup";

type Node = Schemas["Node"];
type Probe = NonNullable<Schemas["NodeProbe"]["last"]>;

const engine = { engine_id: "default" } as Node["engine"];

function node(over: Partial<Node> = {}): Node {
  return {
    enrolment_status: "pending",
    setup_kind: "standard",
    fleet_enabled: false,
    system: null,
    health: "unknown",
    admin_state: "disabled",
    auto_enable: true,
    engine: null,
    probe: { requested_at: null, next_at: null, consecutive_failures: 0, last: null, failing: false, peer_installed: false },
    ...over,
  } as Node;
}

const probe = (ok: boolean): Probe => ({
  at: "2026-12-10T10:00:00Z",
  ok,
  stage: ok ? "done" : "handshake",
  error: ok ? null : "no handshake within 30s",
  duration_ms: 1200,
});

describe("setupProgress", () => {
  it("waits for the command", () => {
    const p = setupProgress(node());
    expect(p.steps).toEqual({ install: "active", connect: "waiting", probe: "waiting", enable: "waiting" });
    expect(p.complete).toBe(false);
  });

  it("waits for the Agent to connect", () => {
    expect(setupProgress(node({ enrolment_status: "enrolled" })).steps).toEqual({
      install: "done", connect: "active", probe: "waiting", enable: "waiting",
    });
  });

  it("tests the connection once the Agent is healthy", () => {
    expect(setupProgress(node({ enrolment_status: "enrolled", health: "healthy", engine })).steps).toEqual({
      install: "done", connect: "done", probe: "active", enable: "waiting",
    });
  });

  it("reports a failed probe", () => {
    const last = probe(false);
    const p = setupProgress(node({ enrolment_status: "enrolled", health: "healthy", engine, probe: { requested_at: null, next_at: null, consecutive_failures: 1, last, failing: false, peer_installed: false } }));
    expect(p.steps.probe).toBe("failed");
    expect(p.failure).toEqual(last);
  });

  it("waits for staff after a probe without auto-enable", () => {
    const p = setupProgress(node({ enrolment_status: "enrolled", health: "healthy", engine, auto_enable: false, probe: { requested_at: null, next_at: null, consecutive_failures: 0, last: probe(true), failing: false, peer_installed: false } }));
    expect(p.steps).toEqual({ install: "done", connect: "done", probe: "done", enable: "active" });
  });

  it("is complete once enabled, whatever happened before", () => {
    const p = setupProgress(node({ enrolment_status: "enrolled", health: "healthy", engine, admin_state: "enabled", auto_enable: false, probe: { requested_at: null, next_at: null, consecutive_failures: 0, last: probe(false), failing: false, peer_installed: false } }));
    expect(p.complete).toBe(true);
    expect(p.failure).toBeUndefined();
    expect(p.steps.enable).toBe("done");
  });
});

describe("setupProgress for a standard node", () => {
  it("keeps the four steps, also for a node set up before kinds existed", () => {
    for (const setup_kind of ["standard", null] as const) {
      const p = setupProgress(node({ setup_kind, enrolment_status: "enrolled", health: "healthy", engine, admin_state: "enabled" }));
      expect(p.kind).toBe("standard");
      expect(p.order).toEqual(SETUP_STEPS);
      expect(p.steps).toEqual({ install: "done", connect: "done", probe: "done", enable: "done" });
      expect(p.devices).toBeUndefined();
      expect(p.complete).toBe(true);
      expect(p.settled).toBe(true);
    }
  });

  it("does not wait for the fleet even when the node is allowed in it", () => {
    const p = setupProgress(node({ enrolment_status: "enrolled", health: "healthy", engine, admin_state: "enabled", fleet_enabled: false, fleet: undefined }));
    expect(p.complete).toBe(true);
  });
});

describe("setupProgress for a fleet node", () => {
  const awg = { engine_backend: "awg" } as Node["system"];
  const ok = { requested_at: null, next_at: null, consecutive_failures: 0, last: probe(true), failing: false, peer_installed: true };
  const fleetState = (over: Partial<NonNullable<Node["fleet"]>> = {}): Node["fleet"] => ({
    eligible: true, reason: null, installations: 0, provisioning: 0, revoking: 0, failed: 0, ...over,
  });
  const fleetNode = (over: Partial<Node> = {}) => node({ setup_kind: "fleet", ...over });
  const live = (over: Partial<Node> = {}) =>
    fleetNode({ enrolment_status: "enrolled", health: "healthy", engine, system: awg, probe: ok, admin_state: "enabled", fleet_enabled: true, ...over });

  it("has five steps and waits for the command", () => {
    const p = setupProgress(fleetNode());
    expect(setupKind(fleetNode())).toBe("fleet");
    expect(p.order).toEqual(FLEET_SETUP_STEPS);
    expect(p.steps).toEqual({ install: "active", connect: "waiting", probe: "waiting", enable: "waiting", devices: "waiting" });
    expect(p.complete).toBe(false);
  });

  it("connects only once the AmneziaWG engine is reported", () => {
    const base = { enrolment_status: "enrolled", health: "healthy", engine } as const;
    expect(setupProgress(fleetNode({ ...base, system: { engine_backend: "xui" } as Node["system"] })).steps.connect).toBe("active");
    expect(setupProgress(fleetNode({ ...base, system: null })).steps.connect).toBe("active");
    expect(setupProgress(fleetNode({ ...base, system: awg })).steps).toMatchObject({ connect: "done", probe: "active" });
  });

  it("is not complete while enabled but not allowed in the fleet", () => {
    const p = setupProgress(live({ fleet_enabled: false, auto_enable: false }));
    expect(p.steps).toMatchObject({ probe: "done", enable: "active", devices: "waiting" });
    expect(p.complete).toBe(false);
    expect(inSetup(live({ fleet_enabled: false, auto_enable: true }))).toBe(true);
  });

  it("waits for staff after a probe without auto-enable", () => {
    const p = setupProgress(fleetNode({ enrolment_status: "enrolled", health: "healthy", engine, system: awg, probe: ok, auto_enable: false }));
    expect(p.steps).toMatchObject({ enable: "active", devices: "waiting" });
  });

  it("is complete once enabled and allowed, while the devices follow", () => {
    const p = setupProgress(live({ fleet: fleetState() }));
    expect(p.steps).toEqual({ install: "done", connect: "done", probe: "done", enable: "done", devices: "active" });
    expect(p.devices).toBeUndefined();
    expect(p.complete).toBe(true);
    expect(p.settled).toBe(false);
    expect(inSetup(live({ fleet: fleetState() }))).toBe(false);
  });

  it("is settled once devices are installed", () => {
    const p = setupProgress(live({ fleet: fleetState({ installations: 12 }) }));
    expect(p.steps.devices).toBe("done");
    expect(p.settled).toBe(true);
  });

  it("says when the fleet mode is off", () => {
    const p = setupProgress(live({ fleet: undefined }));
    expect(p.steps.devices).toBe("waiting");
    expect(p.devices).toEqual({ mode: "off" });
    expect(p.complete).toBe(true);
    expect(p.settled).toBe(false);
  });

  it("gives the reason a node is not eligible", () => {
    const waiting = setupProgress(live({ fleet: fleetState({ eligible: false, reason: "not_synced" }) }));
    expect(waiting.steps.devices).toBe("active");
    expect(waiting.devices).toEqual({ reason: "not_synced" });
    const broken = setupProgress(live({ fleet: fleetState({ eligible: false, reason: "engine_subnet" }) }));
    expect(broken.steps.devices).toBe("failed");
    expect(broken.devices).toEqual({ reason: "engine_subnet" });
  });

  it("does not claim the fleet mode is off before the node is enabled", () => {
    expect(setupProgress(fleetNode({ fleet: undefined })).devices).toBeUndefined();
  });
});

describe("inSetup", () => {
  it("shows the tracker for new and waiting nodes only", () => {
    expect(inSetup(node())).toBe(true);
    expect(inSetup(node({ enrolment_status: "enrolled", auto_enable: false }))).toBe(false);
    expect(inSetup(node({ enrolment_status: "enrolled", admin_state: "enabled", auto_enable: false }))).toBe(false);
  });
});
