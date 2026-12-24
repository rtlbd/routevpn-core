import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import i18n from "i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import { ToastProvider } from "@/ui";
import { ApiPanel } from "../admin/resellers/ApiPanel";
import ResellerApi from "./Api";

const m = vi.hoisted(() => ({
  GET: vi.fn(), POST: vi.fn(), PUT: vi.fn(), navigate: vi.fn(),
  search: {} as Record<string, string>, perms: new Set<string>(), profile: { mfa_enabled: false, passkey_session: false },
}));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p), profile: m.profile }) }));
vi.mock("@tanstack/react-router", () => ({ getRouteApi: () => ({ useSearch: () => m.search, useNavigate: () => m.navigate }) }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, POST: m.POST, PUT: m.PUT } };
});

const ok = (data: unknown, status = 200) => Promise.resolve({ data: { data }, response: new Response(null, { status }) });
const fail = (status: number, code: string, details: { field: string; reason: string }[] = []) =>
  Promise.resolve({ error: { error: { code, message: code, details, request_id: "req-1" } }, response: new Response(null, { status }) });

const KEY = { id: "k1", name: "Website", hint: "a91c", scopes: ["cards"], daily_limit_minor: 500000, spent_24h_minor: 176000, allowed_ips: ["203.0.113.24/32"], created_at: "2026-12-12T06:00:00Z", last_used_at: "2026-12-24T06:00:00Z", last_used_ip: "203.0.113.24", revoked_at: null };
const READER = { ...KEY, id: "k2", name: "Sheet", hint: "03be", scopes: [], daily_limit_minor: null, spent_24h_minor: 0, allowed_ips: [], last_used_at: null, last_used_ip: null };
const API = { enabled: true, base_url: "https://api.shop.test/api/v1", daily_limit_minor: 1000000, spent_24h_minor: 176000, currency: "BDT", max_keys: 10, keys: [KEY, READER] };
const FULL_KEY = "rvk_" + "x".repeat(43);
const RESELLER = { id: "r1", user_id: "u1", email: "a@example.com", name: "Karim Telecom", status: "active", currency: "BDT", balance_minor: 600000, suspended_at: null, suspend_reason: null, created_at: "", updated_at: "" } as const;

let settings: unknown;
function show(node = <ResellerApi />) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(<QueryClientProvider client={qc}><ToastProvider>{node}</ToastProvider></QueryClientProvider>);
  return qc;
}
const fill = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));

beforeEach(() => {
  settings = API;
  m.search = {};
  m.profile = { mfa_enabled: false, passkey_session: false };
  m.perms.clear();
  for (const f of [m.GET, m.POST, m.PUT, m.navigate]) f.mockReset();
  m.GET.mockImplementation((path: string) =>
    path.endsWith("/api-keys") || path.endsWith("/api") ? ok(settings)
    : path.endsWith("/account") ? ok(RESELLER)
    : path.endsWith("/transactions") ? ok([{ id: 9, kind: "card_batch", quantity: 10, amount_minor: -80000, currency: "BDT", created_at: "2026-12-24T06:21:00Z" }])
    : fail(404, "not_found"));
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: vi.fn(() => Promise.resolve()) } });
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("the reseller's API page", () => {
  it("says when the API is off, and offers no key", async () => {
    settings = { ...API, enabled: false, keys: [] };
    show();
    expect(await screen.findByText("The API is not turned on")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "New key" })).toBeNull();
    expect(screen.queryByRole("tab")).toBeNull();
  });

  it("shows the API's error, not an empty page", async () => {
    m.GET.mockImplementation(() => fail(403, "forbidden"));
    show();
    expect(await screen.findByRole("alert")).toBeTruthy();
  });

  it("opens a key with its last purchases and turns it off after a question", async () => {
    m.POST.mockImplementation(() => ok({ ...KEY, revoked_at: "2026-12-24T07:00:00Z" }));
    show();
    fireEvent.click((await screen.findAllByText("Website"))[0]!);
    const d = await screen.findByRole("dialog", { name: "Website" });
    expect(await within(d).findByText("10 cards")).toBeTruthy();
    expect(within(d).getAllByText(/203\.0\.113\.24/)).toHaveLength(2);
    expect(m.GET).toHaveBeenCalledWith("/api/v1/reseller/transactions", { params: { query: { api_key_id: "k1", limit: 5 } } });
    fireEvent.click(within(d).getByRole("button", { name: "Turn key off" }));
    expect(m.POST).not.toHaveBeenCalled();
    fireEvent.click(within(await screen.findByRole("dialog", { name: 'Turn off "Website"?' })).getByRole("button", { name: "Turn key off" }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledWith("/api/v1/reseller/api-keys/{keyID}/revoke", { params: { path: { keyID: "k1" } } }));
  });

  it("stops at the most keys that can be in use", async () => {
    settings = { ...API, max_keys: 2 };
    show();
    expect(((await screen.findByRole("button", { name: "New key" })) as HTMLButtonElement).disabled).toBe(true);
  });

  it("makes a key, shows it once and keeps it out of the caches", async () => {
    m.POST.mockImplementation(() => ok({ key: FULL_KEY, api_key: KEY }, 201));
    const qc = show();
    fireEvent.click(await screen.findByRole("button", { name: "New key" }));
    fill("Name", "Shop");
    fill(/Most it may spend/, "20000"); // over the reseller's 10,000
    fill("Your password", "my password 1");
    press("Make key");
    expect(m.POST).not.toHaveBeenCalled();
    fill(/Most it may spend/, "2000");
    fill(/only from this IP/, "203.0.113.24");
    press("Make key");
    expect((await screen.findByTestId("api-key")).textContent).toBe(FULL_KEY);
    expect(m.POST).toHaveBeenCalledWith("/api/v1/reseller/api-keys", { body: { name: "Shop", scopes: ["cards"], daily_limit_minor: 200000, allowed_ips: ["203.0.113.24"], password: "my password 1" } });
    const cached = JSON.stringify([qc.getQueryCache().getAll().map((q) => q.state), qc.getMutationCache().getAll().map((x) => x.state)]);
    expect(cached).not.toContain(FULL_KEY);
    expect(cached).not.toContain("my password 1");
    // Closing without a copy asks once.
    press("I have kept it");
    expect(screen.getByText("You have not copied the key.")).toBeTruthy();
    press("Copy key");
    await screen.findByText("Copied");
    press("I have kept it");
    await waitFor(() => expect(screen.queryByTestId("api-key")).toBeNull());
  });

  it.each([[true, false, true], [true, true, false], [false, false, false]])("asks for a code only when it is needed (2FA %s, passkey session %s)", async (mfa_enabled, passkey_session, asks) => {
    m.profile = { mfa_enabled, passkey_session };
    show();
    fireEvent.click(await screen.findByRole("button", { name: "New key" }));
    expect(!!screen.queryByLabelText("Code")).toBe(asks);
  });

  it("puts a wrong password and a wrong address under their fields", async () => {
    show();
    fireEvent.click(await screen.findByRole("button", { name: "New key" }));
    fill("Name", "Shop");
    fill(/Most it may spend/, "20");
    fill("Your password", "nope");
    m.POST.mockImplementation(() => fail(401, "invalid_credentials"));
    press("Make key");
    await waitFor(() => expect(screen.getByLabelText("Your password").getAttribute("aria-invalid")).toBe("true"));
    m.POST.mockImplementation(() => fail(422, "validation_failed", [{ field: "allowed_ips", reason: "must be IP addresses" }]));
    press("Make key");
    await waitFor(() => expect(screen.getByLabelText(/only from this IP/).getAttribute("aria-invalid")).toBe("true"));
  });

  it("shows the guide with the API's own address", async () => {
    m.search = { tab: "docs", page: "make" };
    show();
    expect((await screen.findByTestId("api-sample")).textContent).toContain('curl --max-time 30 -X POST "https://api.shop.test/api/v1/reseller/card-batches"');
    press("Python");
    expect(screen.getByTestId("api-sample").textContent).toContain("import os, requests");
    fireEvent.click(screen.getByRole("button", { name: "Sell a plan" }));
    expect(m.navigate).toHaveBeenCalledWith({ search: { tab: "docs", page: "sell" } });
  });

  it("falls back to the dashboard's address without a public one", async () => {
    settings = { ...API, base_url: null };
    m.search = { tab: "docs" };
    show();
    expect(await screen.findByText(`${window.location.origin}/api/v1`)).toBeTruthy();
  });
});

describe("the staff panel", () => {
  it("turns the API on with a limit and a reason", async () => {
    m.perms.add("resellers:write");
    settings = { ...API, enabled: false, daily_limit_minor: null, keys: [] };
    m.PUT.mockImplementation(() => ok(API));
    show(<ApiPanel reseller={RESELLER} />);
    fireEvent.click(await screen.findByRole("button", { name: "Turn API on" }));
    const d = await screen.findByRole("dialog", { name: "API of Karim Telecom" });
    fill(/Most it may spend/, "10000");
    fill(/Reason/, "Has a website");
    fireEvent.click(within(d).getByRole("button", { name: "Turn API on" }));
    await waitFor(() =>
      expect(m.PUT).toHaveBeenCalledWith("/api/v1/admin/resellers/{resellerID}/api", { params: { path: { resellerID: "r1" } }, body: { enabled: true, reason: "Has a website", daily_limit_minor: 1000000 } }));
    expect((await screen.findAllByText("Website")).length).toBeGreaterThan(0);
  });

  it("turns it off without touching the limit", async () => {
    m.perms.add("resellers:write");
    m.PUT.mockImplementation(() => ok({ ...API, enabled: false }));
    show(<ApiPanel reseller={RESELLER} />);
    fireEvent.click(await screen.findByRole("button", { name: "Change" }));
    fireEvent.click(await screen.findByLabelText("May use the API"));
    fill(/Reason/, "Abuse");
    press("Turn API off");
    await waitFor(() => expect(m.PUT.mock.calls[0]![1]).toMatchObject({ body: { enabled: false, reason: "Abuse" } }));
    expect((m.PUT.mock.calls[0]![1] as { body: object }).body).not.toHaveProperty("daily_limit_minor");
  });

  it("lets a role that only reads look, not change", async () => {
    show(<ApiPanel reseller={RESELLER} />);
    fireEvent.click((await screen.findAllByText("Website"))[0]!);
    const d = await screen.findByRole("dialog", { name: "Website" });
    expect(screen.queryByRole("button", { name: "Change" })).toBeNull();
    expect(within(d).queryByRole("button", { name: "Turn key off" })).toBeNull();
    expect(m.GET).toHaveBeenCalledWith("/api/v1/admin/resellers/{resellerID}/transactions", { params: { path: { resellerID: "r1" }, query: { api_key_id: "k1", limit: 5 } } });
  });
});
