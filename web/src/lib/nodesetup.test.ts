import { describe, expect, it } from "vitest";
import type { Schemas } from "@/api/client";
import { inSetup, setupProgress } from "./nodesetup";

type Node = Schemas["Node"];
type Probe = NonNullable<Schemas["NodeProbe"]["last"]>;

const engine = { engine_id: "default" } as Node["engine"];

function node(over: Partial<Node> = {}): Node {
  return {
    enrolment_status: "pending",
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

describe("inSetup", () => {
  it("shows the tracker for new and waiting nodes only", () => {
    expect(inSetup(node())).toBe(true);
    expect(inSetup(node({ enrolment_status: "enrolled", auto_enable: false }))).toBe(false);
    expect(inSetup(node({ enrolment_status: "enrolled", admin_state: "enabled", auto_enable: false }))).toBe(false);
  });
});
