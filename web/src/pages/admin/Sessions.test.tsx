import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { ApiError, type Schemas } from "@/api/client";
import type { SessionsSearch } from "@/lib/search";
import Sessions from "./Sessions";

const m = vi.hoisted(() => ({ GET: vi.fn(), navigate: vi.fn(), search: {} as Record<string, unknown>, perms: [] as string[] }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.includes(p) }) }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, params, className }: { children: ReactNode; params: { userId: string }; className?: string }) => (
    <a href={`/admin/users/${params.userId}`} className={className}>
      {children}
    </a>
  ),
  getRouteApi: () => ({ useSearch: () => m.search, useNavigate: () => m.navigate }),
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET } };
});

type Session = Schemas["AdminVPNSession"];

const NODE = "22222222-2222-4222-8222-222222222222";
const USER = "33333333-3333-4333-8333-333333333333";
const DEVICE = "44444444-4444-4444-8444-444444444444";

const session = (over: Partial<Session> = {}): Session => ({
  id: "1",
  connection_id: "55555555-5555-4555-8555-555555555555",
  device_id: DEVICE,
  user_id: USER,
  node_id: NODE,
  user_kind: "email",
  user_email: "rahim@example.com",
  device_name: "Samsung A54",
  status: "connected",
  started_at: "2026-12-20T10:00:00Z",
  last_handshake_at: "2026-12-20T10:10:00Z",
  ended_at: null,
  end_reason: null,
  ip: "203.0.113.24",
  country: "BD",
  first_ip: "203.0.113.24",
  first_country: "BD",
  ...over,
});

let rows: Session[] = [];

beforeEach(() => {
  m.search = {};
  m.perms = ["peers:read", "users:read", "devices:read"];
  m.navigate.mockReset();
  rows = [session()];
  m.GET.mockReset().mockImplementation((path: string) =>
    Promise.resolve({
      data: { data: path === "/api/v1/admin/nodes" ? [{ id: NODE, name: "sg-1" }] : rows },
      response: new Response(null, { status: 200 }),
    }),
  );
  document.documentElement.lang = "en";
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <Sessions />
    </QueryClientProvider>,
  );
}

const table = async () => within(await screen.findByRole("table"));
const headers = async () => (await table()).getAllByRole("columnheader").map((h) => h.textContent);
const queries = () => m.GET.mock.calls.filter((c) => c[0] === "/api/v1/admin/vpn-sessions").map((c) => (c[1] as { params: { query: Record<string, unknown> } }).params.query);

describe("Sessions rows", () => {
  it("names the account and the device, and shows where the connection comes from", async () => {
    show();
    const tb = await table();
    const link = tb.getByRole("link", { name: "rahim@example.com" });
    expect(link.getAttribute("href")).toBe(`/admin/users/${USER}`);
    const row = within(link.closest("tr")!);
    expect(row.getByText("Samsung A54")).toBeTruthy();
    expect(row.getByText("Bangladesh")).toBeTruthy();
    expect(row.getByText("203.0.113.24")).toBeTruthy();
    expect(row.getByText("sg-1")).toBeTruthy();
    expect(screen.getByRole("link", { name: "IP data by DB-IP" })).toBeTruthy();
  });

  it("names card and deleted accounts in words, still linked", async () => {
    rows = [session({ id: "1", user_kind: "card", user_email: null }), session({ id: "2", user_kind: "deleted", user_email: null, ip: null, country: null, first_ip: null, first_country: null })];
    show();
    const tb = await table();
    expect(tb.getByRole("link", { name: "Card account" }).getAttribute("href")).toBe(`/admin/users/${USER}`);
    expect(within(tb.getByRole("link", { name: "Deleted account" }).closest("tr")!).getAllByText("—").length).toBe(1);
  });

  it("falls back to short IDs for what the caller may not read", async () => {
    m.perms = ["peers:read"];
    rows = [session({ user_email: null, device_name: null, ip: null, country: null, first_ip: null, first_country: null })];
    show();
    const tb = await table();
    expect(tb.getByRole("link", { name: "33333333" }).getAttribute("href")).toBe(`/admin/users/${USER}`);
    expect(tb.getByText("44444444")).toBeTruthy();
  });

  it("has the ended column only when ended sessions are listed", async () => {
    show();
    expect(await headers()).toEqual(["User", "From", "Node", "Status", "Started", "Last handshake"]);
    cleanup();
    m.search = { status: "all" };
    show();
    expect((await headers()).at(-1)).toBe("Ended");
  });

  it("keeps the DB-IP link when it says that only the newest are shown", async () => {
    rows = Array.from({ length: 200 }, (_, i) => session({ id: String(i) }));
    show();
    expect(await screen.findByText(/Showing the newest 200 sessions/)).toBeTruthy();
    expect(screen.getByRole("link", { name: "IP data by DB-IP" })).toBeTruthy();
  });

  it("shows the API's error in place of an empty list", async () => {
    m.GET.mockRejectedValue(new ApiError(403, { error: { code: "forbidden", message: "no" } }));
    show();
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.queryByText("No sessions match.")).toBeNull();
  });
});

describe("Sessions search", () => {
  it("asks for the open sessions without an email by default", async () => {
    show();
    await table();
    expect(queries()).toEqual([{ limit: 200, open: true }]);
  });

  it("sends the email from the URL with the other filters", async () => {
    m.search = { q: "Rahim@", node: NODE, status: "all" };
    show();
    await table();
    expect(queries()).toEqual([{ limit: 200, node_id: NODE, email: "rahim@" }]);
    expect((screen.getByRole("searchbox", { name: "Find an email" }) as HTMLInputElement).value).toBe("Rahim@");
  });

  it("writes what was typed to the URL once typing pauses", async () => {
    show();
    const box = screen.getByRole("searchbox", { name: "Find an email" });
    fireEvent.change(box, { target: { value: "ra" } });
    fireEvent.change(box, { target: { value: " rahim " } });
    expect(m.navigate).not.toHaveBeenCalled();
    await waitFor(() => expect(m.navigate).toHaveBeenCalledTimes(1));
    const call = m.navigate.mock.calls[0]![0] as { search: (prev: SessionsSearch) => SessionsSearch; replace: boolean };
    expect(call.replace).toBe(true);
    expect(call.search({ node: NODE })).toEqual({ status: undefined, node: NODE, q: "rahim" });
  });

  it("is hidden without users:read, and a link's email is not sent", async () => {
    m.perms = ["peers:read"];
    m.search = { q: "rahim" };
    show();
    await table();
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(queries()).toEqual([{ limit: 200, open: true }]);
  });
});
