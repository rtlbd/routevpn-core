import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { Schemas } from "@/api/client";
import { ConnectHistory } from "./ConnectHistory";

const m = vi.hoisted(() => ({ GET: vi.fn() }));

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="#">{children}</a>,
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET } };
});

const DEVICE = { id: "11111111-1111-4111-8111-111111111111", name: "Office laptop" };
const NODE = "22222222-2222-4222-8222-222222222222";
const ADMIN_PATH = "/api/v1/admin/devices/{deviceID}/connections";
const MINE_PATH = "/api/v1/devices/{deviceID}/connections";

const conn = (id: number, over: Partial<Schemas["AdminDeviceConnection"]> = {}): Schemas["AdminDeviceConnection"] => ({
  id,
  connected_at: "2026-12-20T10:00:00Z",
  client_ip: `203.0.113.${id}`,
  via_node: false,
  country: "BD",
  city: "Dhaka",
  requested_region: "sg-sin",
  region_code: "sg-sin",
  scope: "session",
  node_id: NODE,
  node_name: "sg-1",
  ...over,
});

type Pages = Record<string, { data: Schemas["AdminDeviceConnection"][]; next?: string }>;
let pages: Pages = {};

const ok = (body: unknown) => Promise.resolve({ data: body, response: new Response(null, { status: 200 }) });

beforeEach(() => {
  pages = { first: { data: [conn(1)] } };
  m.GET.mockReset().mockImplementation((_path: string, init: { params: { query: { cursor?: string } } }) => {
    const p = pages[init.params.query.cursor ?? "first"] ?? { data: [] };
    return ok({ data: p.data, meta: { pagination: { limit: 25, ...(p.next ? { next_cursor: p.next } : {}) } } });
  });
  document.documentElement.lang = "en";
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

function show(admin?: boolean) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ConnectHistory device={DEVICE} admin={admin} onClose={() => {}} />
    </QueryClientProvider>,
  );
}

const headers = async () => within(await screen.findByRole("table")).getAllByRole("columnheader").map((h) => h.textContent);

describe("ConnectHistory", () => {
  it("asks the staff endpoint and shows the node that answered", async () => {
    show(true);
    expect(await headers()).toContain("Node");
    expect(m.GET).toHaveBeenCalledWith(ADMIN_PATH, { params: { path: { deviceID: DEVICE.id }, query: { cursor: undefined, limit: 25 } } });
    expect(m.GET.mock.calls.every((c) => c[0] === ADMIN_PATH)).toBe(true);
    const row = within(screen.getByRole("table")).getByText("203.0.113.1").closest("tr")!;
    expect(within(row).getByText("sg-1")).toBeTruthy();
    expect(within(row).getByText("Connection")).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Connect history: Office laptop" })).toBeTruthy();
  });

  it("says a node is deleted when the connect has none", async () => {
    pages = { first: { data: [conn(1, { node_id: null, node_name: null })] } };
    show(true);
    const row = within(await screen.findByRole("table")).getByText("203.0.113.1").closest("tr")!;
    expect(within(row).getByText("Deleted node")).toBeTruthy();
  });

  it("asks the customer's endpoint and has no node column", async () => {
    const mine: Schemas["DeviceConnection"] = conn(1);
    delete (mine as Partial<Schemas["AdminDeviceConnection"]>).node_id;
    delete (mine as Partial<Schemas["AdminDeviceConnection"]>).node_name;
    pages = { first: { data: [mine as Schemas["AdminDeviceConnection"]] } };
    show();
    const h = await headers();
    expect(h).not.toContain("Node");
    expect(h).not.toContain("Scope");
    expect(m.GET).toHaveBeenCalledWith(MINE_PATH, { params: { path: { deviceID: DEVICE.id }, query: { cursor: undefined, limit: 25 } } });
    expect(m.GET.mock.calls.every((c) => c[0] === MINE_PATH)).toBe(true);
    const row = within(screen.getByRole("table")).getByText("203.0.113.1").closest("tr")!;
    expect(within(row).getAllByText("Singapore").length).toBe(2);
  });

  it("shows Automatic when no region was asked for", async () => {
    pages = { first: { data: [conn(1, { requested_region: null })] } };
    show(true);
    const row = within(await screen.findByRole("table")).getByText("203.0.113.1").closest("tr")!;
    expect(within(row).getByText("Automatic")).toBeTruthy();
  });

  it("marks a connect through a node", async () => {
    pages = { first: { data: [conn(1, { via_node: true, country: null, city: null })] } };
    show(true);
    const row = within(await screen.findByRole("table")).getByText("203.0.113.1").closest("tr")!;
    expect(within(row).getByText("Through VPN")).toBeTruthy();
    expect(within(row).getByText("Location not recorded")).toBeTruthy();
  });

  it("loads the next page with the cursor from the last one", async () => {
    pages = { first: { data: [conn(1)], next: "c2" }, c2: { data: [conn(2)] } };
    show(true);
    await screen.findByRole("table");
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(within(screen.getByRole("table")).getByText("203.0.113.2")).toBeTruthy());
    expect(m.GET).toHaveBeenLastCalledWith(ADMIN_PATH, { params: { path: { deviceID: DEVICE.id }, query: { cursor: "c2", limit: 25 } } });
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("explains an empty history", async () => {
    pages = { first: { data: [] } };
    show();
    expect(await screen.findByText("No connects recorded")).toBeTruthy();
    expect(screen.getByText(/when you create a configuration/)).toBeTruthy();
  });
});
