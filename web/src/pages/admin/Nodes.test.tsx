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
});
