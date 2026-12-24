import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { ToastProvider } from "@/ui";
import { CreateUser, type PeopleMode } from "./CreateUser";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), navigate: vi.fn(), perms: new Set<string>() }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p) }) }));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => m.navigate }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, POST: m.POST } };
});

const ok = (data: unknown, status = 200) => Promise.resolve({ data: { data }, response: new Response(null, { status }) });
const fail = (status: number, code: string, details: { field: string; reason: string }[] = []) =>
  Promise.resolve({ error: { error: { code, message: code, details, request_id: "req-1" } }, response: new Response(null, { status }) });

const PLANS = [
  { id: "p1", name: "Monthly", status: "active", duration_days: 30, prices: [{ currency: "BDT", amount_minor: 30000 }, { currency: "USD", amount_minor: 300 }] },
  { id: "p2", name: "Staff only", status: "active", duration_days: 90, prices: [] },
  { id: "p3", name: "Old", status: "archived", duration_days: 30, prices: [{ currency: "BDT", amount_minor: 10000 }] },
];
const OFFERED = [{ plan_id: "r1", plan_name: "Monthly", plan_status: "active", duration_days: 30, wholesale_minor: 25000, retail_minor: 30000 }];

function get(path: string) {
  if (path === "/api/v1/admin/plans") return ok(PLANS);
  if (path === "/api/v1/reseller/plans") return ok(OFFERED);
  if (path === "/api/v1/reseller/account") return ok({ currency: "BDT", balance_minor: 20000 });
  return fail(404, "not_found");
}

function show(mode: PeopleMode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const onClose = vi.fn();
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <CreateUser mode={mode} open onClose={onClose} />
      </ToastProvider>
    </QueryClientProvider>,
  );
  return onClose;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const keyOf = (call: number) => (m.POST.mock.calls[call]![1] as { params: { header: Record<string, string> } }).params.header["Idempotency-Key"];
const bodyOf = (call: number) => (m.POST.mock.calls[call]![1] as { body: unknown }).body;
const fill = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

beforeEach(() => {
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset();
  m.navigate.mockReset();
  m.perms.clear();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("Create user (staff)", () => {
  it("creates with a password and a paid plan, then shows the sign-in details once", async () => {
    m.perms.add("plans:read").add("payments:write").add("subscriptions:write");
    m.POST.mockImplementation(() => ok({ id: "u-1" }, 201));
    const onClose = show("admin");
    fill("Name (optional)", "Rafiq Hasan");
    fill("Email", " rafiq@example.com ");
    // The plan needs a password first.
    expect((screen.getByLabelText("Plan (optional)") as HTMLSelectElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Generate a password" }));
    const pw = (screen.getByLabelText("Password") as HTMLInputElement).value;
    expect(pw).toHaveLength(16);
    expect(screen.getByLabelText("Password").getAttribute("type")).toBe("text");
    await waitFor(() => expect((screen.getByLabelText("Plan (optional)") as HTMLSelectElement).disabled).toBe(false));
    // Archived plans are not offered.
    expect(screen.queryByRole("option", { name: /Old/ })).toBeNull();
    fireEvent.change(screen.getByLabelText("Plan (optional)"), { target: { value: "p1" } });
    expect(screen.getByRole("radio", { name: /Paid/ }).getAttribute("aria-checked")).toBe("true");
    fireEvent.change(screen.getByLabelText("Currency"), { target: { value: "USD" } });
    // Never filled in: staff type the real one, and it is required.
    const ref = screen.getByLabelText("TrxID or receipt number") as HTMLInputElement;
    expect(ref.value).toBe("");
    fireEvent.click(screen.getByRole("button", { name: "Create and start plan" }));
    expect(m.POST).not.toHaveBeenCalled();
    fireEvent.change(ref, { target: { value: "9KD3XY71QA" } });
    fireEvent.click(screen.getByRole("button", { name: "Create and start plan" }));

    const done = await screen.findByRole("dialog", { name: "User created" });
    expect(m.POST).toHaveBeenCalledTimes(1);
    expect(m.POST.mock.calls[0]![0]).toBe("/api/v1/admin/users");
    expect(keyOf(0)).toMatch(UUID);
    expect(bodyOf(0)).toEqual({ email: "rafiq@example.com", name: "Rafiq Hasan", password: pw, plan: { plan_id: "p1", sale: "paid", currency: "USD", reference: "9KD3XY71QA" } });
    expect(onClose).toHaveBeenCalled();
    expect(within(done).getByText(/Monthly is active until/)).toBeTruthy();
    expect(within(done).getByText(`RouteVPN account Email: rafiq@example.com Password: ${pw} Sign in: ${window.location.origin}/login`, { normalizer: (s) => s.replace(/\s+/g, " ").trim() })).toBeTruthy();

    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    fireEvent.click(within(done).getByRole("button", { name: "Copy sign-in details" }));
    await within(done).findByText("Copied. Send it to them.");
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining(`Password: ${pw}`));

    fireEvent.click(within(done).getByRole("button", { name: "Open profile" }));
    expect(m.navigate).toHaveBeenCalledWith({ to: "/admin/users/$userId", params: { userId: "u-1" } });
    await waitFor(() => expect(screen.queryByText(pw, { exact: false })).toBeNull());
  });

  it("grants a free plan, and offers only the sale the staff member may record", async () => {
    m.perms.add("plans:read").add("subscriptions:write");
    m.POST.mockImplementation(() => ok({ id: "u-2" }, 201));
    show("admin");
    fill("Email", "a@example.com");
    fill("Password", "correct horse battery");
    await screen.findByRole("option", { name: /Staff only/ });
    fireEvent.change(screen.getByLabelText("Plan (optional)"), { target: { value: "p2" } });
    expect(screen.queryByRole("radio")).toBeNull();
    fill("Reason (optional)", "office staff");
    fireEvent.click(screen.getByRole("button", { name: "Create and start plan" }));
    await screen.findByRole("dialog", { name: "User created" });
    expect(bodyOf(0)).toEqual({ email: "a@example.com", password: "correct horse battery", plan: { plan_id: "p2", sale: "free", reason: "office staff" } });
  });

  it("hides the plan without permission to sell one", () => {
    show("admin");
    expect(screen.queryByLabelText("Plan (optional)")).toBeNull();
    expect(m.GET).not.toHaveBeenCalled();
  });

  it("invites without a password and says so", async () => {
    m.POST.mockImplementation(() => ok({ id: "u-3" }, 201));
    const onClose = show("admin");
    fill("Email", "b@example.com");
    fireEvent.click(screen.getByRole("button", { name: "Create and send invitation" }));
    expect(await screen.findByText("Invitation sent to b@example.com.")).toBeTruthy();
    expect(bodyOf(0)).toEqual({ email: "b@example.com" });
    expect(onClose).toHaveBeenCalled();
    expect(screen.queryByRole("dialog", { name: "User created" })).toBeNull();
  });

  it("keeps the key after an unknown outcome and takes a new one after an answer", async () => {
    m.POST.mockImplementationOnce(() => Promise.reject(new TypeError("network")))
      .mockImplementationOnce(() => fail(422, "validation_failed", [{ field: "password", reason: "too common" }]))
      .mockImplementation(() => ok({ id: "u-4" }, 201));
    show("admin");
    fill("Email", "c@example.com");
    fill("Password", "password1234");
    const create = () => fireEvent.click(screen.getByRole("button", { name: "Create" }));
    create();
    expect(await screen.findByText(/Can't reach the server/)).toBeTruthy();
    create();
    expect(await screen.findByText("too common")).toBeTruthy();
    expect(screen.getByLabelText("Password").getAttribute("aria-invalid")).toBe("true");
    expect(keyOf(1)).toBe(keyOf(0));
    create();
    await screen.findByRole("dialog", { name: "User created" });
    expect(keyOf(2)).not.toBe(keyOf(1));
  });

  it("shows a taken address on the e-mail field", async () => {
    m.POST.mockImplementation(() => fail(409, "conflict"));
    show("admin");
    fill("Email", "taken@example.com");
    fireEvent.click(screen.getByRole("button", { name: "Create and send invitation" }));
    expect(await screen.findByText("An account with this address already exists.")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("shows a used TrxID on its field", async () => {
    m.perms.add("plans:read").add("payments:write");
    m.POST.mockImplementation(() => fail(409, "reference_already_used"));
    show("admin");
    fill("Email", "g@example.com");
    fill("Password", "a long passphrase");
    await screen.findByRole("option", { name: /Monthly/ });
    fill("Plan (optional)", "p1");
    fill("TrxID or receipt number", "9KD3XY71QA");
    fireEvent.click(screen.getByRole("button", { name: "Create and start plan" }));
    expect(await screen.findByText("This TrxID was already used.")).toBeTruthy();
    expect(screen.getByLabelText("TrxID or receipt number").getAttribute("aria-invalid")).toBe("true");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("shows a missing permission as a note", async () => {
    m.POST.mockImplementation(() => fail(403, "forbidden"));
    show("admin");
    fill("Email", "d@example.com");
    fireEvent.click(screen.getByRole("button", { name: "Create and send invitation" }));
    expect((await screen.findByRole("alert")).textContent).toContain("You don't have permission to do that.");
  });
});

describe("Create customer (reseller)", () => {
  it("shows the wallet debit, warns when the balance is short, and still sends", async () => {
    m.POST.mockImplementation(() => fail(409, "insufficient_balance"));
    show("reseller");
    fill("Email", "e@example.com");
    fill("Password", "a long passphrase");
    await screen.findByRole("option", { name: /Monthly/ });
    fireEvent.change(screen.getByLabelText("Plan (optional)"), { target: { value: "r1" } });
    expect(screen.getByText("From your wallet")).toBeTruthy();
    expect(screen.getByText(/Your balance is too low for this plan, so the sale will be refused/)).toBeTruthy();
    const create = screen.getByRole("button", { name: /^Create · / });
    expect((create as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(create);
    expect(await screen.findByText("Your wallet balance is too low for this plan. Nothing was created.")).toBeTruthy();
    expect(m.POST.mock.calls[0]![0]).toBe("/api/v1/reseller/customers");
    expect(keyOf(0)).toMatch(UUID);
    expect(bodyOf(0)).toEqual({ email: "e@example.com", password: "a long passphrase", plan_id: "r1" });
    expect(screen.getByLabelText("Plan (optional)").getAttribute("aria-invalid")).toBe("true");
  });

  it("creates a customer and links to the customer's page", async () => {
    m.POST.mockImplementation(() => ok({ user_id: "c-1", email: "f@example.com", status: "active", created_at: "2026-12-18T00:00:00Z" }, 201));
    show("reseller");
    fill("Email", "f@example.com");
    fill("Password", "a long passphrase");
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    const done = await screen.findByRole("dialog", { name: "Customer created" });
    expect(bodyOf(0)).toEqual({ email: "f@example.com", password: "a long passphrase" });
    expect(within(done).queryByText(/is active until/)).toBeNull();
    fireEvent.click(within(done).getByRole("button", { name: "Open profile" }));
    expect(m.navigate).toHaveBeenCalledWith({ to: "/reseller/customers/$userId", params: { userId: "c-1" } });
  });
});
