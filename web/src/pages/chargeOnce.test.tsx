import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { ToastProvider } from "@/ui";
import { autoBatchName, Generate } from "./cards/manager/Generate";
import Customer from "./reseller/Customer";
import Reseller from "./admin/Reseller";

// An answer that was lost must not lead to a second charge: the next click
// sends the same request (ADR-0057).

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), params: {} as Record<string, string> }));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: () => true }) }));
vi.mock("@tanstack/react-router", () => ({ useParams: () => m.params, useNavigate: () => vi.fn(), Link: ({ children }: { children: ReactNode }) => <a href="#x">{children}</a> }));
vi.mock("./admin/resellers/ApiPanel", () => ({ ApiPanel: () => null }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, POST: m.POST } };
});

const ok = (data: unknown, status = 201, headers = {}) => Promise.resolve({ data: { data }, response: new Response(null, { status, headers }) });
const fail = (status: number, code: string) => Promise.resolve({ error: { error: { code, message: code, request_id: "r" } }, response: new Response(null, { status }) });
const lost = () => Promise.reject(new TypeError("offline"));

const ACCOUNT = { id: "s1", user_id: "u1", name: "Shop", email: "shop@example.com", currency: "BDT", balance_minor: 100000, status: "active", created_at: "2026-12-01T00:00:00Z" };
const OFFER = { plan_id: "p1", plan_name: "Monthly", plan_status: "active", duration_days: 30, wholesale_minor: 20000, retail_minor: 30000 };
const batch = (name: string) => ({ id: "b1", name, plan_name: "Monthly", plan_duration_days: 30, count: 1, status: "active", self_approved: false });

function get(path: string) {
  switch (path) {
    case "/api/v1/reseller/account":
    case "/api/v1/admin/resellers/{resellerID}":
      return ok(ACCOUNT, 200);
    case "/api/v1/admin/resellers":
      return ok([ACCOUNT], 200);
    case "/api/v1/reseller/plans":
    case "/api/v1/admin/resellers/{resellerID}/plans":
      return ok([OFFER], 200);
    case "/api/v1/admin/plans":
      return ok([{ id: "p1", name: "Monthly", status: "active", duration_days: 30, prices: [] }], 200);
    case "/api/v1/reseller/customers/{userID}":
      return ok({ customer: { user_id: "u2", email: "c@example.com", status: "active", created_at: "2026-12-01T00:00:00Z" }, subscription: null }, 200);
    case "/api/v1/admin/resellers/{resellerID}/business":
      return ok({ currency: "BDT", customers: { total: 0, ending: 0, without_plan: 0 } }, 200);
    default:
      return ok([], 200);
  }
}
type Call = { params?: { header: Record<string, string> }; body: Record<string, unknown> };
const sent = (i: number) => m.POST.mock.calls[i]![1] as Call;
const keyOf = (i: number) => sent(i).params?.header["Idempotency-Key"];
const DONE = "It already went through the first time. Nothing was charged again.";

function show(page: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>{page}</ToastProvider>
    </QueryClientProvider>,
  );
}
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const enabled = async (name: string | RegExp) => {
  await waitFor(() => expect((button(name) as HTMLButtonElement).disabled).toBe(false));
  return button(name);
};

beforeEach(() => {
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset();
  void i18n.changeLanguage("en");
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("after a lost answer", () => {
  it("a sale is sent as the same request, also from the page opened again", async () => {
    m.params = { userId: "u2" };
    m.POST.mockImplementationOnce(lost).mockImplementationOnce(() => fail(409, "already_done")).mockImplementation(() => ok({ id: "sub" }));
    show(<Customer />);
    fireEvent.click(await screen.findByRole("button", { name: "Sell a plan" }));
    fireEvent.click(await enabled(/^Pay /));
    await screen.findByRole("alert");
    // Also after the page was left.
    cleanup();
    show(<Customer />);
    fireEvent.click(await screen.findByRole("button", { name: "Sell a plan" }));
    fireEvent.click(await enabled(/^Pay /));
    await screen.findByText(DONE);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(keyOf(1)).toBe(keyOf(0));
    // The next sale is another one.
    fireEvent.click(button("Sell a plan"));
    fireEvent.click(await enabled(/^Pay /));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(3));
    expect(keyOf(2)).not.toBe(keyOf(0));
  });

  it("a reseller's cards are asked for again with their reference and name", async () => {
    vi.useFakeTimers({ toFake: ["Date"], now: new Date("2026-12-24T10:00:30Z") });
    const name = autoBatchName(1);
    m.POST.mockImplementationOnce(lost).mockImplementation((_: string, o: Call) => ok({ batch: batch(String(o.body.name)), numbers: ["123456789012"] }, 200, { "Idempotent-Replayed": "true" }));
    show(<Generate mode="reseller" defaultReseller="" />);
    fireEvent.click(button(/Make cards|Generate/));
    fireEvent.change(await screen.findByRole("spinbutton"), { target: { value: "1" } });
    fireEvent.submit((await enabled(/1 card/)).closest("form")!);
    await screen.findByRole("alert");
    vi.setSystemTime(new Date("2026-12-24T10:02:00Z"));
    expect(autoBatchName(1)).not.toBe(name);
    fireEvent.submit(button(/1 card/).closest("form")!);
    await screen.findByText("1234 5678 9012");
    screen.getByText(DONE);
    expect(sent(0).body).toMatchObject({ name, plan_id: "p1", count: 1 });
    expect(sent(0).body.reference).toMatch(/^[0-9a-f-]{36}$/);
    expect(sent(1).body).toEqual(sent(0).body);
  });

  it("only a batch that somebody pays for has a reference", async () => {
    m.POST.mockImplementation(() => ok({ batch: batch("x"), numbers: ["123456789012"] }));
    show(<Generate mode="admin" defaultReseller="" />);
    fireEvent.click(button(/Make cards|Generate/));
    fireEvent.change(await screen.findByRole("spinbutton"), { target: { value: "1" } });
    fireEvent.submit((await enabled(/1 card/)).closest("form")!);
    await screen.findByText("1234 5678 9012");
    expect(sent(0).body).not.toHaveProperty("reference");
    cleanup();
    show(<Generate mode="admin" defaultReseller="s1" />);
    fireEvent.click(button(/Make cards|Generate/));
    fireEvent.change(await screen.findByRole("spinbutton"), { target: { value: "1" } });
    fireEvent.submit((await enabled(/1 card/)).closest("form")!);
    await screen.findByText("1234 5678 9012");
    expect(sent(1).body).toMatchObject({ reseller_id: "s1", reference: expect.stringMatching(/^[0-9a-f-]{36}$/) as string });
  });

  it("money added to a reseller's wallet by staff is sent as the same request", async () => {
    m.params = { resellerId: "s1" };
    m.POST.mockImplementationOnce(lost).mockImplementationOnce(() => fail(409, "already_done")).mockImplementation(() => ok({}));
    show(<Reseller />);
    const open = async () => {
      fireEvent.click(await screen.findByRole("button", { name: "Top up" }));
      return within(await screen.findByRole("dialog"));
    };
    let d = await open();
    fireEvent.change(d.getByRole("spinbutton"), { target: { value: "500" } });
    fireEvent.change(d.getByLabelText(/^Reason/), { target: { value: "deposit" } });
    fireEvent.submit(d.getByRole("spinbutton").closest("form")!);
    await d.findByRole("alert");
    // Changing it now would make it another request.
    expect((d.getByRole("spinbutton") as HTMLInputElement).matches(":disabled")).toBe(true);
    expect(d.getByLabelText(/^Reason/).matches(":disabled")).toBe(true);
    fireEvent.click(d.getByRole("button", { name: "Cancel" }));
    d = await open();
    expect(d.getByRole("alert").textContent).toContain("Check the list");
    fireEvent.submit(d.getByRole("spinbutton").closest("form")!);
    await screen.findByText(DONE);
    expect(sent(0).body).toEqual({ amount_minor: 50000, reason: "deposit" });
    expect(sent(1).body).toEqual(sent(0).body);
    expect(keyOf(1)).toBe(keyOf(0));
    // The form is empty again.
    d = await open();
    expect((d.getByRole("spinbutton") as HTMLInputElement).value).toBe("");
    expect(d.queryByRole("alert")).toBeNull();
  });
});
