import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { Schemas } from "@/api/client";
import type { NodeSync } from "@/lib/nodesync";
import { ToastProvider } from "@/ui";
import Nodes from "./Nodes";

const m = vi.hoisted(() => ({ GET: vi.fn(), navigate: vi.fn() }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: () => true }) }));
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => m.navigate,
  getRouteApi: () => ({ useSearch: () => ({}), useNavigate: () => m.navigate }),
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET } };
});

const sync = (over: Partial<NodeSync> = {}): NodeSync => ({
  state: "in_sync",
  desired_revision: 10,
  durable_revision: 10,
  behind: 0,
  last_ack_at: null,
  last_full_at: null,
  last_full_reason: null,
  oldest_unstored_seconds: null,
  failed_peers: 0,
  ...over,
});

const node = (id: string, s: NodeSync | null): Schemas["Node"] =>
  ({
    id,
    name: `node-${id}`,
    city: "Dhaka",
    country_code: "BD",
    region_code: "bd-dac",
    enrolment_status: "enrolled",
    admin_state: "enabled",
    health: "healthy",
    health_reason: null,
    decommissioned_at: null,
    last_heartbeat_at: null,
    latest_heartbeat: null,
    system: null,
    agent_version: "0.2.0",
    max_peers: 100,
    probe: { requested_at: null, next_at: null, consecutive_failures: 0, last: null, failing: false, peer_installed: false },
    sync: s,
  }) as unknown as Schemas["Node"];

const NODES = [node("a", sync({ state: "lagging", behind: 4 })), node("b", sync({ failed_peers: 2 })), node("c", sync()), node("d", null)];

beforeEach(() => {
  m.GET.mockReset().mockImplementation(() => Promise.resolve({ data: { data: NODES }, response: new Response(null, { status: 200 }) }));
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <Nodes />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe("Nodes table", () => {
  // At 1280 px the nine columns do not fit; the Agent column and the load bar
  // wait for a wide screen so the table does not scroll sideways.
  it("shows the Agent column and the load bar only on wide screens", async () => {
    show();
    const table = within(await screen.findByRole("table"));
    const agent = table.getByRole("columnheader", { name: "Agent" });
    expect(agent.className).toMatch(/(^| )hidden( |$)/);
    expect(agent.className).toContain("min-[1440px]:table-cell");
    const cells = table.getAllByRole("cell").filter((c) => c.textContent === "0.2.0");
    expect(cells).toHaveLength(NODES.length);
    for (const c of cells) expect(c.className).toContain("min-[1440px]:table-cell");
    const bars = table.getAllByRole("row").slice(1).map((r) => r.querySelector("td span[aria-hidden].w-14"));
    for (const b of bars) {
      expect(b?.className).toContain("min-[1440px]:block");
      expect(b?.className).not.toContain("sm:block");
    }
  });

  it("puts the peer sync column after State", async () => {
    show();
    const table = within(await screen.findByRole("table"));
    const headers = table.getAllByRole("columnheader").map((h) => h.textContent);
    expect(headers.indexOf("Peer sync")).toBe(headers.indexOf("State") + 1);
  });

  it("counts sync problems once per node, in plural", async () => {
    show();
    expect(await screen.findByText(/2 sync problems/)).toBeTruthy();
  });

  it("has no fleet column while no node has the fleet", async () => {
    show();
    const table = within(await screen.findByRole("table"));
    expect(table.queryByRole("columnheader", { name: /^Fleet/ })).toBeNull();
    expect(table.getByRole("columnheader", { name: /Latency/ }).className).not.toContain("min-[1440px]:table-cell");
  });
});

describe("Nodes with the fleet (ADR-0048)", () => {
  const beat = (active_peers: number) => ({
    active_peers,
    cpu_percent: 10,
    memory_used_bytes: 1,
    memory_total_bytes: 4,
    host: null,
    round_trip_ms: 20,
    tx_bytes_per_second: 0,
    rx_bytes_per_second: 0,
  });
  const fleetNode = { ...node("f", sync()), name: "fleet-1", latest_heartbeat: beat(950), fleet_enabled: true, fleet: { eligible: true, reason: null, installations: 940, provisioning: 0, revoking: 0, failed: 0 } };
  const sessionNode = { ...node("s", sync()), name: "session-1", latest_heartbeat: beat(40), fleet_enabled: false, fleet: { eligible: false, reason: "not_enabled", installations: 0, provisioning: 0, revoking: 0, failed: 0 } };

  beforeEach(() => {
    m.GET.mockImplementation(() => Promise.resolve({ data: { data: [fleetNode, sessionNode] }, response: new Response(null, { status: 200 }) }));
  });

  it("puts the fleet column after peer sync and keeps latency for wide screens", async () => {
    show();
    const table = within(await screen.findByRole("table"));
    const headers = table.getAllByRole("columnheader").map((h) => h.textContent);
    expect(headers.indexOf("Fleet")).toBe(headers.indexOf("Peer sync") + 1);
    expect(table.getByRole("columnheader", { name: /Latency/ }).className).toContain("min-[1440px]:table-cell");
  });

  it("shows a fleet node's peers without a share of max_peers or a high-load sign", async () => {
    show();
    const table = within(await screen.findByRole("table"));
    const row = within(table.getByText("fleet-1").closest("tr")!);
    expect(row.getByText("950")).toBeTruthy();
    expect(row.queryByText("/100")).toBeNull();
    expect(row.queryByText("High load")).toBeNull();
    expect(row.getByText("Eligible")).toBeTruthy();
    const other = within(table.getByText("session-1").closest("tr")!);
    expect(other.getByText("/100")).toBeTruthy();
    expect(other.getByText("Off")).toBeTruthy();
  });

  it("leaves fleet nodes out of the peer total and says so", async () => {
    show();
    expect(await screen.findByText("of 100 · 40%, fleet nodes excluded")).toBeTruthy();
  });
});
