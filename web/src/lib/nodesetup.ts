import type { Schemas } from "@/api/client";

/** The steps of a one-command node setup (ADR-0030), in order. */
export const SETUP_STEPS = ["install", "connect", "probe", "enable"] as const;
/** A fleet node's setup (ADR-0048) ends with its devices installed. */
export const FLEET_SETUP_STEPS = [...SETUP_STEPS, "devices"] as const;
export type SetupStep = (typeof FLEET_SETUP_STEPS)[number];
export type StepState = "done" | "active" | "waiting" | "failed";
export type SetupKind = "standard" | "fleet";

/** The IPv4 fleet range every fleet node's engine gets (the API's `NodeSetup.ipv4_pool` for `fleet`). */
export const FLEET_RANGE = "10.200.0.0/16";
/** The port a fleet node cannot use (the API refuses it too). */
export const FLEET_REFUSED_PORT = 51820;

/** Why a fleet node's devices step waits or failed. */
export type DevicesBlock = { mode: "off" } | { reason: string };

export interface SetupProgress {
  kind: SetupKind;
  /** The steps to show, in order: four for a standard node, five for a fleet node. */
  order: readonly SetupStep[];
  /** The state of each step in `order`. */
  steps: Partial<Record<SetupStep, StepState>>;
  /** The last failed probe, while the node is not enabled. */
  failure?: NonNullable<Schemas["NodeProbe"]["last"]>;
  /** For a fleet node whose devices step is reached: why no device is installed yet. */
  devices?: DevicesBlock;
  /** The node takes customers: enabled, and for a fleet node also allowed in the fleet. */
  complete: boolean;
  /** Nothing is left to watch: complete, and a fleet node's devices are installed. */
  settled: boolean;
}

/** The kind of setup a node had; a node without one (created by hand, or before kinds) is standard. */
export function setupKind(n: Schemas["Node"]): SetupKind {
  return n.setup_kind === "fleet" ? "fleet" : "standard";
}

/**
 * Where a node is in its setup:
 *  install: the setup command ran and the Agent enrolled;
 *  connect: the Agent is connected, healthy and reported its inbound
 *           (a fleet node: its AmneziaWG engine);
 *  probe:   a real VPN connection through the node worked;
 *  enable:  the node takes customers (a fleet node: and is allowed in the fleet);
 *  devices: (fleet only) the fleet's devices are installed on the node.
 * The devices step does not hold up `complete`: it follows on its own
 * about ten minutes after the node joins revision sync.
 */
export function setupProgress(n: Schemas["Node"]): SetupProgress {
  const kind = setupKind(n);
  const fleet = kind === "fleet";
  const enrolled = n.enrolment_status === "enrolled";
  const engine = n.engine != null && (!fleet || n.system?.engine_backend === "awg");
  const connected = enrolled && n.health === "healthy" && engine;
  const last = n.probe.last ?? undefined;
  const probed = last?.ok === true;
  const enabled = n.admin_state === "enabled";
  const failed = !enabled && last != null && !last.ok;
  const live = fleet ? enabled && n.fleet_enabled : enabled;

  const steps: Partial<Record<SetupStep, StepState>> = {
    install: enrolled ? "done" : "active",
    connect: connected || (enrolled && probed) ? "done" : enrolled ? "active" : "waiting",
    probe: probed || enabled ? "done" : failed ? "failed" : connected ? "active" : "waiting",
    // After a probe that passed, a node without auto-enable waits for staff.
    enable: live ? "done" : probed || enabled ? "active" : "waiting",
  };
  let devices: DevicesBlock | undefined;
  if (fleet) {
    const f = n.fleet;
    if (!live) steps.devices = "waiting";
    else if (!f) {
      // The node's answer carries no fleet state while the fleet mode is off.
      steps.devices = "waiting";
      devices = { mode: "off" };
    } else if (f.installations > 0) steps.devices = "done";
    else if (f.eligible) steps.devices = "active";
    else {
      // Revision sync follows shortly after the node joins; anything else needs staff.
      steps.devices = f.reason == null || f.reason === "not_synced" ? "active" : "failed";
      if (f.reason) devices = { reason: f.reason };
    }
  }
  return {
    kind,
    order: fleet ? FLEET_SETUP_STEPS : SETUP_STEPS,
    steps,
    failure: failed ? last : undefined,
    devices,
    complete: live,
    settled: live && (!fleet || steps.devices === "done"),
  };
}

/** Whether the setup tracker belongs on a node's page. */
export function inSetup(n: Schemas["Node"]): boolean {
  return !setupProgress(n).complete && (n.auto_enable || n.enrolment_status === "pending");
}
