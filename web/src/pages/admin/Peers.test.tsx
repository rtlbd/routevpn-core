import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { Schemas } from "@/api/client";
import type { PeersSearch } from "@/lib/search";
import { ToastProvider } from "@/ui";
import Peers from "./Peers";

const m = vi.hoisted(() => ({ GET: vi.fn(), navigate: vi.fn(), search: {} as Record<string, unknown> }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: () => true }) }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="#">{children}</a>,
  getRouteApi: () => ({ useSearch: () => m.search, useNavigate: () => m.navigate }),
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET } };
});

type Peer = Schemas["AdminPeer"];
type RevokeReason = NonNullable<Peer["revoke_reason"]>;

// Every revoke reason of the contract: the compiler fails when one is added.
const REVOKE_REASONS: Record<RevokeReason, true> = {
  disconnected: true,
  moved: true,
  admin: true,
  device_revoked: true,
  key_rotated: true,
  subscription_suspended: true,
  subscription_ended: true,
  account_suspended: true,
  account_deleted: true,
  bandwidth_exceeded: true,
  idle: true,
  node_decommissioned: true,
  node_drained: true,
  fleet_disabled: true,
};

const NODE = "22222222-2222-4222-8222-222222222222";

const peer = (id: string, over: Partial<Peer> = {}): Peer =>
  ({
    id,
    user_id: "33333333-3333-4333-8333-333333333333",
    node_id: NODE,
    address: `10.200.0.${id}`,
    address_v6: null,
    scope: "session",
    status: "active",
    revoke_reason: null,
    last_error: null,
    generation: 1,
    applied_generation: 1,
    activated_at: "2026-12-20T10:00:00Z",
    created_at: "2026-12-20T10:00:00Z",
    ...over,
  }) as Peer;

let rows: Peer[] = [];

beforeEach(() => {
  m.search = {};
  m.navigate.mockReset();
  rows = [peer("1"), peer("2", { scope: "fleet" })];
  m.GET.mockReset().mockImplementation((path: string) =>
    Promise.resolve({
      data: { data: path === "/api/v1/admin/nodes" ? [{ id: NODE, name: "sg-1" }] : rows },
      response: new Response(null, { status: 200 }),
    }),
  );
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <Peers />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

const peerQueries = () => m.GET.mock.calls.filter((c) => c[0] === "/api/v1/admin/peers").map((c) => (c[1] as { params: { query: Record<string, unknown> } }).params.query);

describe("Peers scope", () => {
  it("sends no scope by default", async () => {
    show();
    await screen.findByRole("table");
    expect(peerQueries()).toEqual([{ status: "live", limit: 200 }]);
  });

  it("sends the scope from the URL", async () => {
    m.search = { node: NODE, scope: "fleet" };
    show();
    await screen.findByRole("table");
    expect(peerQueries()).toEqual([{ status: "live", limit: 200, node_id: NODE, scope: "fleet" }]);
  });

  it("writes the chosen scope to the URL, replacing the entry, and drops it for both", async () => {
    show();
    const select = await screen.findByRole("combobox", { name: "Scope" });
    expect(within(select).getAllByRole("option").map((o) => o.textContent)).toEqual(["Connections and fleet", "Connection", "Fleet"]);
    fireEvent.change(select, { target: { value: "fleet" } });
    const call = m.navigate.mock.calls.at(-1)![0] as { search: (prev: PeersSearch) => PeersSearch; replace: boolean };
    expect(call.replace).toBe(true);
    expect(call.search({ node: NODE })).toEqual({ status: undefined, node: NODE, user: undefined, scope: "fleet" });
    expect(call.search({ scope: "fleet" }).scope).toBe("fleet");
    m.search = { scope: "fleet" };
    cleanup();
    show();
    fireEvent.change(await screen.findByRole("combobox", { name: "Scope" }), { target: { value: "" } });
    const clear = m.navigate.mock.calls.at(-1)![0] as { search: (prev: PeersSearch) => PeersSearch };
    expect(clear.search({ scope: "fleet" }).scope).toBeUndefined();
  });

  it("shows each peer's scope after the node", async () => {
    show();
    const table = within(await screen.findByRole("table"));
    const headers = table.getAllByRole("columnheader").map((h) => h.textContent);
    expect(headers.indexOf("Scope")).toBe(headers.indexOf("Node") + 1);
    expect(within(table.getByText("10.200.0.1").closest("tr")!).getByText("Connection")).toBeTruthy();
    expect(within(table.getByText("10.200.0.2").closest("tr")!).getByText("Fleet")).toBeTruthy();
  });

  it("explains that a revoked fleet installation comes back", async () => {
    show();
    const table = within(await screen.findByRole("table"));
    fireEvent.click(within(table.getByText("10.200.0.2").closest("tr")!).getByRole("button", { name: "Revoke" }));
    expect(await screen.findByText(/The fleet installs it again within minutes/)).toBeTruthy();
    cleanup();
    show();
    const again = within(await screen.findByRole("table"));
    fireEvent.click(within(again.getByText("10.200.0.1").closest("tr")!).getByRole("button", { name: "Revoke" }));
    expect(await screen.findByText(/The device disconnects/)).toBeTruthy();
  });
});

describe("Peers revoke reasons", () => {
  it.each(["en", "bn"])("translates every reason in %s", (lng) => {
    for (const r of Object.keys(REVOKE_REASONS)) {
      expect(i18n.getResource(lng, "translation", `peers.reason.${r}`), `${lng} ${r}`).toEqual(expect.any(String));
    }
  });

  it("shows the fleet reasons, and an unknown one as its raw value", async () => {
    rows = [
      peer("1", { status: "revoked", revoke_reason: "node_drained" }),
      peer("2", { status: "revoked", scope: "fleet", revoke_reason: "fleet_disabled" }),
      peer("3", { status: "revoked", revoke_reason: "node_exploded" as RevokeReason }),
    ];
    show();
    await screen.findByRole("table");
    await waitFor(() => expect(screen.getAllByText("Node left the fleet or no longer serves the plan").length).toBeGreaterThan(0));
    expect(screen.getAllByText("Fleet turned off").length).toBeGreaterThan(0);
    expect(screen.getAllByText("node exploded").length).toBeGreaterThan(0);
  });
});
