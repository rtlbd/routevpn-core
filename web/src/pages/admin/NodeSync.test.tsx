import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { Schemas } from "@/api/client";
import type { NodeSync } from "@/lib/nodesync";
import { NodeSyncPanel, SyncAlerts } from "./NodeSync";

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: () => true }) }));

const NOW = Date.parse("2026-12-20T12:00:00Z");

const node = (over: Partial<NodeSync>): Schemas["Node"] =>
  ({
    enrolment_status: "enrolled",
    decommissioned_at: null,
    sync: {
      state: "catching_up",
      desired_revision: 12,
      durable_revision: 10,
      behind: 2,
      last_ack_at: null,
      last_full_at: null,
      last_full_reason: null,
      oldest_unstored_seconds: null,
      failed_peers: 0,
      ...over,
    },
  }) as unknown as Schemas["Node"];

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  void i18n.changeLanguage("en");
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("NodeSyncPanel", () => {
  it("ages the oldest unstored change from when the node was read", () => {
    // Read 200 s ago, when the change was 100 s old: it is 300 s old now.
    render(<NodeSyncPanel node={node({ oldest_unstored_seconds: 100 })} readAt={NOW - 200_000} />);
    expect(screen.getByText("5 minutes ago")).toBeTruthy();
  });

  it("keeps the same moment across renders", () => {
    const n = node({ oldest_unstored_seconds: 100 });
    const { rerender } = render(<NodeSyncPanel node={n} readAt={NOW} />);
    expect(screen.getByText("2 minutes ago")).toBeTruthy();
    vi.setSystemTime(NOW + 180_000);
    rerender(<NodeSyncPanel node={n} readAt={NOW} />);
    expect(screen.getByText("5 minutes ago")).toBeTruthy();
  });
});

describe("SyncAlerts", () => {
  it("says peer or peers by count", () => {
    const { rerender } = render(<SyncAlerts n={node({ state: "in_sync", behind: 0, failed_peers: 1 })} />);
    expect(screen.getByText("1 peer failed")).toBeTruthy();
    rerender(<SyncAlerts n={node({ state: "in_sync", behind: 0, failed_peers: 3 })} />);
    expect(screen.getByText("3 peers failed")).toBeTruthy();
  });
});
