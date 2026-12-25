import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { validateCustomersSearch } from "@/lib/search";
import { ToastProvider } from "@/ui";
import Customers from "./Customers";
import Wallet from "./Wallet";
import AdminReseller from "../admin/Reseller";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn() }));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: () => true }) }));
vi.mock("../admin/resellers/ApiPanel", () => ({ ApiPanel: () => null }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, POST: m.POST } };
});

type Query = { term?: string; q?: string; cursor?: string; limit?: number; before?: number };
const answer = (body: object, status = 200) => Promise.resolve({ data: body, response: new Response(null, { status }) });
const ok = (data: unknown) => answer({ data });
const fail = (status: number, code: string) => Promise.resolve({ error: { error: { code, message: code, request_id: "r" } }, response: new Response(null, { status }) });

const DAY = 86_400_000;
const ago = (d: number) => new Date(Date.now() - d * DAY).toISOString();
const ACCOUNT = { id: "s1", user_id: "u1", name: "Karim Telecom", email: "shop@example.com", currency: "BDT", balance_minor: 684000, status: "active", created_at: ago(90) };
const OFFER = { plan_id: "p1", plan_name: "Standard", plan_status: "active", duration_days: 30, wholesale_minor: 20000, retail_minor: 25000 };
const BUSINESS = {
  currency: "BDT",
  customers: { total: 1248, ending: 17, without_plan: 0 },
  month: { plans_minor: 120000, cards_minor: 80050, spent_minor: 200050, margin_minor: 50000 },
  last_month: { plans_minor: 0, cards_minor: 0, spent_minor: 0, margin_minor: 0 },
};
const person = (id: string, over: object = {}) => ({
  user_id: id, email: `${id}@example.com`, status: "active", created_at: ago(40),
  subscription: { plan_id: "p1", plan_name: "Standard", status: "active", ends_at: ago(-2.5) }, last_ended_at: null, ...over,
});
const row = (id: number, over: object) => ({
  id, kind: "subscription", amount_minor: -20000, balance_after: 684000, currency: "BDT", quantity: 1, description: "note", created_at: ago(0),
  plan_name: "Standard", customer_email: null, card_batch_name: null, ...over,
});

let account: object, customers: (q: Query) => Promise<unknown>, business: () => Promise<unknown>, ledger: object[];
const asked = () => m.GET.mock.calls.filter((c) => String(c[0]).endsWith("/customers")).map((c) => (c[1] as { params: { query: Query } }).params.query);

beforeEach(async () => {
  await i18n.changeLanguage("en");
  account = ACCOUNT;
  customers = () => ok([]);
  business = () => ok(BUSINESS);
  ledger = [];
  m.GET.mockImplementation((path: string, o?: { params?: { query?: Query } }) => {
    if (path.endsWith("/customers")) return customers(o?.params?.query ?? {});
    if (path.endsWith("/business")) return business();
    if (path.endsWith("/transactions")) return ok(ledger);
    if (path.endsWith("/plans")) return ok([OFFER]);
    return ok(account);
  });
});
afterEach(() => (cleanup(), vi.clearAllMocks()));

function show(at: string) {
  const root = createRootRoute();
  const authed = createRoute({ getParentRoute: () => root, id: "authed", component: Outlet });
  const reseller = createRoute({ getParentRoute: () => authed, path: "/reseller", component: Outlet });
  const page = (path: string, component: () => React.ReactNode) => createRoute({ getParentRoute: () => reseller, path, component });
  const list = createRoute({ getParentRoute: () => reseller, path: "/customers", validateSearch: validateCustomersSearch, component: Customers });
  const admin = createRoute({ getParentRoute: () => authed, path: "/admin/resellers/$resellerId", component: AdminReseller });
  const user = createRoute({ getParentRoute: () => authed, path: "/admin/users/$userId", component: () => <p>account page</p> });
  const router = createRouter({
    routeTree: root.addChildren([authed.addChildren([reseller.addChildren([page("/", Wallet), list, page("/customers/$userId", () => <p>customer page</p>)]), admin, user])]),
    history: createMemoryHistory({ initialEntries: [at] }),
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <RouterProvider router={router as never} />
      </ToastProvider>
    </QueryClientProvider>,
  );
  return router;
}
const panel = async (name: string) => (await screen.findByRole("heading", { name })).closest("section")!;

describe("a reseller's customers", () => {
  it("counts on the server, lists every page, and searches over all of them", async () => {
    customers = (q) => {
      if (q.q) return ok(q.q === "zara" ? [person("zara")] : []);
      return q.cursor ? ok([person("second")]) : answer({ data: [person("first")], meta: { pagination: { next_cursor: "c2", limit: 50 } } });
    };
    const router = show("/reseller/customers");
    await screen.findByRole("button", { name: /^All 1,248$/ });
    await screen.findAllByText("first@example.com");
    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
    await screen.findAllByText("second@example.com");
    expect(asked()).toEqual([{ term: "any", limit: 50 }, { term: "any", cursor: "c2", limit: 50 }]);
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();

    const search = screen.getByRole("searchbox", { name: "Find an email" });
    fireEvent.change(search, { target: { value: " zara " } });
    await screen.findAllByText("zara@example.com");
    expect(router.state.location.search).toEqual({ q: "zara" });
    fireEvent.change(search, { target: { value: "nobody" } });
    await screen.findByText("Nobody found");
  });

  it("opens the list in the address and switches between the lists", async () => {
    const router = show("/reseller/customers?term=ending");
    await screen.findByText("Nobody's plan ends in the next 7 days.");
    expect(screen.getByRole("button", { name: /^Ending in 7 days/ }).getAttribute("aria-pressed")).toBe("true");
    fireEvent.click(screen.getByRole("button", { name: /^No plan now/ }));
    await screen.findByText("Everybody has a plan.");
    expect(router.state.location.search).toEqual({ term: "none" });
    expect(asked().map((q) => q.term)).toEqual(["ending", "none"]);
  });

  it("says how long each has, and sells from the list", async () => {
    customers = () => ok([
      person("soon"),
      person("ended", { subscription: null, last_ended_at: ago(3) }),
      person("new", { subscription: null }),
      person("invited", { status: "pending", subscription: null }),
      person("paused", { subscription: { plan_id: "p1", plan_name: "Standard", status: "suspended", ends_at: ago(-20) } }),
    ]);
    m.POST.mockImplementation(() => answer({ data: {} }, 201));
    const router = show("/reseller/customers");
    const table = await screen.findByRole("table");
    const line = (id: string) => within(within(table).getByText(`${id}@example.com`).closest("tr")!);
    line("soon").getByText("3 days left");
    line("ended").getByText("Ended");
    line("new").getByText("—");
    line("paused").getByText("Suspended");
    // Someone who has not accepted the invitation cannot be sold to.
    expect(line("invited").queryByRole("button")).toBeNull();
    line("new").getByRole("button", { name: "Sell a plan" });

    fireEvent.click(line("soon").getByRole("button", { name: "Add a term" }));
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.click(await dialog.findByRole("button", { name: /^Pay / }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(1));
    expect(m.POST.mock.calls[0]).toMatchObject(["/api/v1/reseller/customers/{userID}/subscriptions", { params: { path: { userID: "soon" } }, body: { plan_id: "p1" } }]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    // The button did not open the customer; the row does.
    expect(router.state.location.pathname).toBe("/reseller/customers");
    fireEvent.click(within(screen.getByRole("table")).getByText("soon@example.com"));
    await screen.findByText("customer page");
  });

  it("a late answer closes only its own customer's dialog, and names the customer", async () => {
    customers = () => ok([person("slow"), person("next")]);
    let arrive = (_: unknown) => {};
    m.POST.mockImplementation(() => new Promise((r) => (arrive = r)));
    show("/reseller/customers");
    const table = await screen.findByRole("table");
    const sell = (id: string) => fireEvent.click(within(within(table).getByText(`${id}@example.com`).closest("tr")!).getByRole("button", { name: "Add a term" }));
    sell("slow");
    const dialog = () => within(screen.getByRole("dialog"));
    fireEvent.click(await dialog().findByRole("button", { name: /^Pay / }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(1));
    fireEvent.click(dialog().getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    sell("next");
    await dialog().findByText("next@example.com");
    arrive(await answer({ data: {} }, 201));
    await screen.findByText("Done. slow@example.com has the plan.");
    dialog().getByText("next@example.com");
    expect(m.POST).toHaveBeenCalledTimes(1);
  });
});

describe("a reseller's first page", () => {
  it("shows the server's figures, who ends next, and the ledger by day", async () => {
    customers = () => ok([person("rahim")]);
    ledger = [
      row(5, { customer_email: "rahim@example.com" }),
      row(4, { kind: "card_batch", quantity: 20, amount_minor: -300000, plan_name: "Basic", card_batch_name: "Shop A", created_at: ago(1) }),
      row(3, { kind: "credit", quantity: null, plan_name: null, amount_minor: 1000000, description: "bKash 8N7A", created_at: ago(1) }),
    ];
    show("/reseller");
    await screen.findByRole("heading", { name: "Karim Telecom" });
    expect((await screen.findByText("Customers")).parentElement!.textContent).toContain("1,248");
    const spending = within(await panel("Spending and profit"));
    const cells = (await spending.findAllByRole("row")).slice(1).map((r) => within(r).getAllByRole("cell").map((c) => c.textContent));
    expect(cells).toEqual([["৳1,200", "৳0"], ["৳800.50", "৳0"], ["৳2,000.50", "৳0"], ["৳500", "৳0"]].map((r) => r.map((s) => expect.stringContaining(s.slice(1)) as string)));

    const soon = within(await panel("Ending soon"));
    expect((await soon.findByRole("link", { name: /rahim@example.com/ })).getAttribute("href")).toBe("/reseller/customers/rahim");
    expect(soon.getByRole("link", { name: "See all" }).getAttribute("href")).toBe("/reseller/customers?term=ending");
    expect(asked()).toEqual([{ term: "ending", limit: 4 }]);

    const book = within(await panel("Transactions"));
    await book.findByRole("heading", { name: "Today" });
    const [today, yesterday] = [book.getByRole("heading", { name: "Today" }), book.getByRole("heading", { name: "Yesterday" })].map((h) => within(h.closest("section")!).getAllByRole("listitem").map((x) => x.textContent!));
    expect(today).toEqual([expect.stringMatching(/^Plan sold · Standard.*rahim@example.com.*-.*200.*Balance .*6,840$/)]);
    expect(yesterday).toEqual([expect.stringMatching(/^20 cards · Basic.*Shop A/), expect.stringMatching(/^Top-up.*bKash 8N7A.*\+.*10,000/)]);
  });

  it("says when the figures cannot be loaded, and when the shop is suspended", async () => {
    account = { ...ACCOUNT, status: "suspended", suspend_reason: "Unpaid" };
    business = () => fail(503, "service_unavailable");
    show("/reseller");
    await screen.findByText(/This reseller account is suspended.*Unpaid/);
    const spending = within(await panel("Spending and profit"));
    await spending.findByRole("alert");
    expect(screen.getByText("Customers").parentElement!.textContent).toContain("—");
    business = () => ok(BUSINESS);
    fireEvent.click(spending.getByRole("button", { name: "Try again" }));
    await spending.findByText("Total spent");
  });
});

describe("staff on a reseller's page", () => {
  it("see the real number of customers and their plans, and open the account", async () => {
    customers = () => ok([person("rahim")]);
    show("/admin/resellers/s1");
    const list = within(await screen.findByRole("region", { name: "Customers" }));
    await list.findByRole("button", { name: /^All 1,248$/ });
    const table = within(await list.findByRole("table"));
    table.getByText("Standard");
    expect(table.queryByRole("button")).toBeNull();
    expect(asked()).toEqual([{ term: "any", limit: 25 }]);
    fireEvent.click(table.getByText("rahim@example.com"));
    await screen.findByText("account page");
  });
});
