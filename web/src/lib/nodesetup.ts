import type { Schemas } from "@/api/client";

/** The steps of a one-command node setup (ADR-0030), in order. */
export const SETUP_STEPS = ["install", "connect", "probe", "enable"] as const;
export type SetupStep = (typeof SETUP_STEPS)[number];
export type StepState = "done" | "active" | "waiting" | "failed";

export interface SetupProgress {
  steps: Record<SetupStep, StepState>;
  /** The last failed probe, while the node is not enabled. */
  failure?: NonNullable<Schemas["NodeProbe"]["last"]>;
  /** Every step is done. */
  complete: boolean;
}

/**
 * Where a node is in its setup:
 *  install: the setup command ran and the Agent enrolled;
 *  connect: the Agent is connected, healthy and reported its inbound;
 *  probe:   a real VPN connection through the node worked;
 *  enable:  the node takes customers.
 */
export function setupProgress(n: Schemas["Node"]): SetupProgress {
  const enrolled = n.enrolment_status === "enrolled";
  const connected = enrolled && n.health === "healthy" && n.engine != null;
  const last = n.probe.last ?? undefined;
  const probed = last?.ok === true;
  const enabled = n.admin_state === "enabled";
  const failed = !enabled && last != null && !last.ok;

  const steps: Record<SetupStep, StepState> = {
    install: enrolled ? "done" : "active",
    connect: connected || (enrolled && probed) ? "done" : enrolled ? "active" : "waiting",
    probe: probed || enabled ? "done" : failed ? "failed" : connected ? "active" : "waiting",
    // After a probe that passed, a node without auto-enable waits for staff.
    enable: enabled ? "done" : probed ? "active" : "waiting",
  };
  return { steps, failure: failed ? last : undefined, complete: enabled };
}

/** Whether the setup tracker belongs on a node's page. */
export function inSetup(n: Schemas["Node"]): boolean {
  return n.admin_state !== "enabled" && (n.auto_enable || n.enrolment_status === "pending");
}
