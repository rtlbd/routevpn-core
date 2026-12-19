import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import "@/i18n";
import i18n from "i18next";
import { ToastProvider } from "@/ui";
import { NewReseller } from "./NewReseller";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), navigate: vi.fn(), perms: new Set<string>() }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p) }) }));
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => m.navigate,
  Link: ({ to, children, className }: { to: string; children: ReactNode; className?: string }) => (
    <a href={to} className={className}>
      {children}
    </a>
  ),
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, POST: m.POST } };
});

const ok = (data: unknown, status = 200) => Promise.resolve({ data: { data }, response: new Response(null, { status }) });
const fail = (status: number, code: string, details: { field: string; reason: string }[] = []) =>
  Promise.resolve({ error: { error: { code, message: code, details, request_id: "req-1" } }, response: new Response(null, { status }) });

const PLANS = [
  { id: "p1", name: "Monthly", status: "active", prices: [{ currency: "BDT", amount_minor: 30000 }], reseller_prices: [{ currency: "BDT", wholesale_minor: 25000, retail_minor: 30000 }] },
  { id: "p2", name: "Weekly", status: "active", prices: [{ currency: "USD", amount_minor: 300 }], reseller_prices: [] },
];
const OFFERS = [
  { plan_id: "p1", plan_code: "m", plan_name: "Monthly", duration_days: 30, plan_status: "active", wholesale_minor: 25000, retail_minor: 30000, custom: false, price_source: "default", default_wholesale_minor: 25000, default_retail_minor: 30000 },
  { plan_id: "p3", plan_code: "y", plan_name: "Yearly", duration_days: 365, plan_status: "active", wholesale_minor: 280000, retail_minor: 280000, custom: false, price_source: "retail", default_wholesale_minor: null, default_retail_minor: null },
];
const USERS = [
  { id: "u-1", email: "karim.shop@example.com", display_name: "Karim Uddin", status: "active" },
  { id: "u-2", email: "karima@example.com", display_name: null, status: "suspended" },
];
const RESELLER = { id: "r-1", user_id: "u-9", email: "karim.shop@example.com", name: "Karim Telecom", status: "active", currency: "BDT", balance_minor: 500000 };

function get(path: string, init?: { params?: { query?: Record<string, unknown> } }) {
  if (path === "/api/v1/admin/plans") return ok(PLANS);
  if (path === "/api/v1/admin/resellers/default-plans") return ok(init?.params?.query?.currency === "BDT" ? OFFERS : []);
  if (path === "/api/v1/admin/users") return ok(USERS.filter((u) => u.email.startsWith(String(init?.params?.query?.email_prefix))));
  return fail(404, "not_found");
}

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const onClose = vi.fn();
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <NewReseller open onClose={onClose} />
      </ToastProvider>
    </QueryClientProvider>,
  );
  return onClose;
}

const keyOf = (call: number) => (m.POST.mock.calls[call]![1] as { params: { header: Record<string, string> } }).params.header["Idempotency-Key"];
const bodyOf = (call: number) => (m.POST.mock.calls[call]![1] as { body: unknown }).body;
const fill = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const flat = { normalizer: (s: string) => s.replace(/\s+/g, " ").trim() };

beforeEach(() => {
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset();
  m.navigate.mockReset();
  m.perms.clear();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("New reseller", () => {
  it("creates a new account with an opening deposit and shows the sign-in details once", async () => {
    m.perms.add("users:create").add("users:read").add("plans:read");
    m.POST.mockImplementation(() => ok(RESELLER, 201));
    const onClose = show();
    expect(screen.getByRole("radio", { name: "New account" }).getAttribute("aria-checked")).toBe("true");
    fill("Name (optional)", "Karim Uddin");
    fill("Email", " karim.shop@example.com ");
    fireEvent.click(screen.getByRole("button", { name: "Generate a password" }));
    const pw = (screen.getByLabelText("Password") as HTMLInputElement).value;
    expect(pw).toHaveLength(16);
    fill("Shop name", "Karim Telecom");
    // The plans a new BDT reseller could sell, with where each price comes from.
    const plans = await screen.findByRole("region", { name: /Plans they can sell/ });
    await within(plans).findByText("Monthly", { exact: false });
    expect(within(plans).getByText("Reseller price")).toBeTruthy();
    expect(within(plans).getByText("Plan price, no margin")).toBeTruthy();
    expect(within(plans).getByRole("link", { name: "Open the Price manager" }).getAttribute("href")).toBe("/admin/pricing");
    fill("Amount (BDT)", "5000");
    fill("Reference", "BK-7Q2M9X");
    fireEvent.click(screen.getByRole("button", { name: /^Create reseller · .*5,000\.00 deposit$/ }));

    const done = await screen.findByRole("dialog", { name: "Reseller created" });
    expect(m.POST).toHaveBeenCalledTimes(1);
    expect(m.POST.mock.calls[0]![0]).toBe("/api/v1/admin/resellers");
    expect(keyOf(0)).toMatch(/^[0-9a-f-]{36}$/);
    expect(bodyOf(0)).toEqual({
      account: { email: "karim.shop@example.com", password: pw, name: "Karim Uddin" },
      name: "Karim Telecom",
      currency: "BDT",
      deposit: { amount_minor: 500000, reason: "BK-7Q2M9X" },
    });
    expect(onClose).toHaveBeenCalled();
    expect(within(done).getByText(/Karim Telecom is active · wallet .*5,000\.00 · can sell 2 plans/)).toBeTruthy();
    expect(
      within(done).getByText(`RouteVPN reseller account Email: karim.shop@example.com Password: ${pw} Sign in: ${window.location.origin}/login`, flat),
    ).toBeTruthy();
    expect(within(done).getByText(/Two-factor is optional/)).toBeTruthy();
    fireEvent.click(within(done).getByRole("button", { name: "Reseller's page" }));
    expect(m.navigate).toHaveBeenCalledWith({ to: "/admin/resellers/$resellerId", params: { resellerId: "r-1" } });
  });

  it("puts a taken address on the e-mail field and retries with a new key", async () => {
    m.perms.add("users:create");
    m.POST.mockImplementationOnce(() => fail(409, "conflict"));
    show();
    fill("Email", "taken@example.com");
    fill("Password", "a-long-password-1");
    fill("Shop name", "Shop");
    fireEvent.click(screen.getByRole("button", { name: "Create reseller" }));
    expect(await screen.findByText("An account with this address already exists.")).toBeTruthy();
    expect(screen.getByLabelText("Email").getAttribute("aria-invalid")).toBe("true");
    // Without plans:read the currency is typed.
    expect((screen.getByLabelText("Currency") as HTMLInputElement).value).toBe("BDT");
    m.POST.mockImplementationOnce(() => fail(422, "validation_failed", [{ field: "account.password", reason: "is too common" }]));
    fireEvent.click(screen.getByRole("button", { name: "Create reseller" }));
    expect(await screen.findByText("is too common")).toBeTruthy();
    expect(keyOf(1)).not.toBe(keyOf(0));
  });

  it("makes an existing account a reseller, found by the start of its address", async () => {
    m.perms.add("users:read");
    m.POST.mockImplementation(() => ok({ ...RESELLER, balance_minor: 0 }, 201));
    show();
    // Without users:create there is no choice to make.
    expect(screen.queryByRole("radio", { name: "New account" })).toBeNull();
    const create = screen.getByRole("button", { name: "Create reseller" }) as HTMLButtonElement;
    expect(create.disabled).toBe(true);
    fill("Find the account", "k");
    await new Promise((r) => setTimeout(r, 350));
    expect(m.GET.mock.calls.some((c) => c[0] === "/api/v1/admin/users")).toBe(false);
    fill("Find the account", "Kari");
    const found = await screen.findByRole("list", { name: "Accounts found" });
    const call = m.GET.mock.calls.find((c) => c[0] === "/api/v1/admin/users")!;
    expect(call[1]).toEqual({ params: { query: { email_prefix: "kari", limit: 5 } } });
    // A suspended account cannot be picked.
    expect((within(found).getByRole("button", { name: /karima@example.com/ }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(within(found).getByRole("button", { name: /karim.shop@example.com/ }));
    expect(screen.getByRole("button", { name: /^Change: karim.shop@example.com$/ })).toBeTruthy();
    fill("Shop name", "Karim Telecom");
    await waitFor(() => expect(create.disabled).toBe(false));
    fireEvent.click(create);
    const done = await screen.findByRole("dialog", { name: "Reseller created" });
    expect(bodyOf(0)).toEqual({ user_id: "u-1", name: "Karim Telecom", currency: "BDT" });
    expect(within(done).queryByText(/Password:/)).toBeNull();
    expect(within(done).getByText(/reseller area appears in their menu/)).toBeTruthy();
  });

  it("explains a conflict for an existing account on the account field", async () => {
    m.perms.add("users:read");
    m.POST.mockImplementation(() => fail(409, "conflict"));
    show();
    fill("Find the account", "karim.shop");
    const found = await screen.findByRole("list", { name: "Accounts found" });
    fireEvent.click(within(found).getByRole("button", { name: /karim.shop@example.com/ }));
    fill("Shop name", "Karim Telecom");
    fireEvent.click(screen.getByRole("button", { name: "Create reseller" }));
    expect(await screen.findByText(/cannot become a reseller/)).toBeTruthy();
  });

  it("says so when the role can neither create nor look up accounts", () => {
    show();
    expect(screen.getByText(/neither create accounts nor look them up/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Create reseller" })).toBeNull();
  });
});
