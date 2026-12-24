import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import i18n from "i18next";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import { ToastProvider } from "@/ui";
import CardManager from "./CardManager";
import { autoBatchName } from "./manager/Generate";
import type { Batch, Card, Mode } from "./manager/shared";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), perms: new Set<string>(), save: vi.fn() }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p), profile: { id: "me" } }) }));
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  Link: ({ children, params }: { children: ReactNode; params?: { userId?: string } }) => <a href={`/user/${params?.userId ?? ""}`}>{children}</a>,
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, POST: m.POST } };
});
vi.mock("./manager/shared", async (importOriginal) => {
  const real = await importOriginal<typeof import("./manager/shared")>();
  return { ...real, saveSheet: m.save };
});

const AT = "2026-12-23T08:35:00Z";
const counts = (c: Partial<Batch["counts"]> = {}) => ({ not_active: 0, active: 0, expired: 0, pending: 0, suspended: 0, removed: 0, ...c });
const batch = (o: Partial<Batch> = {}): Batch =>
  ({
    id: "b1", name: "December", plan_id: "p1", plan_name: "Standard", plan_duration_days: 30, reseller_id: null, reseller_name: null, count: 100,
    status: "active", counts: counts({ not_active: 62, active: 30, expired: 8 }), created_by: "me", created_at: AT, approved_at: AT, approved_by: "me",
    self_approved: true, suspended_at: null, suspend_reason: null, removed_at: null, remove_reason: null, ...o,
  }) as Batch;
const card = (serial: number, o: Partial<Card> = {}): Card =>
  ({
    id: `c${serial}`, serial, hint: String(1000 + serial), batch_id: "b1", batch_name: "December", reseller_id: null, status: "not_active", activated_at: null,
    account_id: null, subscription_id: null, subscription_ends_at: null, reset_count: 0, rebind_pending: false, suspended_at: null, suspend_reason: null,
    number_kept: true, revealed_at: null, revealed_by: null, reveal_count: 0, account: null, ...o,
  }) as Card;

let batches: Batch[];
let cards: Card[];
let balance: number;
const ok = (data: unknown, status = 200) => Promise.resolve({ data: { data }, response: new Response(null, { status }) });

function get(path: string, opts?: { params?: { query?: { status?: string } } }) {
  const p = path.replace(/^\/api\/v1\/(admin|reseller)/, "");
  if (p === "/card-stats") return ok({ batches: 1, cards: 100, not_active: 62, active: 30, expired: 8, pending: 0, suspended: 0 });
  if (p === "/card-batches") return ok(batches);
  if (p === "/card-batches/{batchID}") return ok(batches[0]);
  if (p === "/cards") return ok(cards.filter((c) => !opts?.params?.query?.status || c.status === opts.params.query.status));
  if (path === "/api/v1/admin/plans") return ok([{ id: "p1", name: "Standard", status: "active", duration_days: 30 }]);
  if (path === "/api/v1/admin/resellers") return ok([{ id: "r1", name: "Karim Telecom", status: "active", balance_minor: 500000, currency: "BDT" }]);
  if (path === "/api/v1/reseller/plans") return ok([{ plan_id: "p1", plan_name: "Standard", plan_status: "active", duration_days: 30, wholesale_minor: 8000 }]);
  if (path === "/api/v1/reseller/account") return ok({ currency: "BDT", balance_minor: balance });
  return ok([]);
}

function show(mode: Mode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <CardManager mode={mode} />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

async function openForm(count: string) {
  fireEvent.click(screen.getByRole("button", { name: "Make cards" }));
  const form = await screen.findByRole("dialog", { name: "Make cards" });
  await within(form).findByRole("option", { name: /Standard/ });
  fireEvent.change(within(form).getByLabelText("Quantity"), { target: { value: count } });
  return form;
}

const row = (text: string) => screen.findAllByText(text).then((x) => x[0]!);

beforeEach(() => {
  batches = [batch()];
  cards = [card(1), card(2, { status: "active", activated_at: AT, subscription_ends_at: "2027-01-22T08:35:00Z", account: { id: "u1", kind: "card", email: null } })];
  balance = 500000;
  m.perms = new Set(["cards:read", "cards:write", "cards:reveal", "resellers:read", "resellers:write"]);
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset().mockImplementation((_: string, o: { body: { name: string; count: number } }) =>
    ok({ batch: batch({ name: o.body.name, count: o.body.count }), numbers: Array.from({ length: o.body.count }, (_x, i) => String(431448376033 + i)) }, 201),
  );
  m.save.mockReset().mockResolvedValue(undefined);
  void i18n.changeLanguage("en");
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("autoBatchName", () => {
  it("is English, says what it is and fits on a card", async () => {
    await i18n.changeLanguage("bn");
    const at = new Date(2026, 11, 3, 0, 5);
    expect(autoBatchName(1, at)).toBe("Single 3 Dec 2026 00:05");
    expect(autoBatchName(20, at)).toBe("Batch 3 Dec 2026 00:05");
  });
});

describe("Make cards", () => {
  it("makes one card without a name, shows its number and saves no file", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    show("admin");
    const form = await openForm("1");
    expect(within(form).queryByLabelText("Export format")).toBeNull();
    fireEvent.click(within(form).getByRole("button", { name: "Make 1 card" }));

    const done = await screen.findByRole("dialog", { name: "1 card ready" });
    expect(m.POST).toHaveBeenCalledTimes(1);
    expect(m.POST.mock.calls[0]![0]).toBe("/api/v1/admin/card-batches");
    expect((m.POST.mock.calls[0]![1] as { body: unknown }).body).toEqual({ name: expect.stringMatching(/^Single \d{1,2} \w+ \d{4} \d{2}:\d{2}$/), plan_id: "p1", count: 1 });
    expect(within(done).getByText("4314 4837 6033")).toBeTruthy();
    expect(m.save).not.toHaveBeenCalled();
    fireEvent.click(within(done).getByRole("button", { name: "Copy number" }));
    await within(done).findByRole("button", { name: "Copied" });
    expect(writeText).toHaveBeenCalledWith("431448376033");
    fireEvent.click(within(done).getByRole("button", { name: "Download PDF" }));
    await waitFor(() => expect(m.save).toHaveBeenCalledTimes(1));
  });

  it("says so when the browser cannot copy", async () => {
    vi.stubGlobal("navigator", { ...navigator, clipboard: undefined });
    show("admin");
    fireEvent.click(within(await openForm("1")).getByRole("button", { name: "Make 1 card" }));
    const done = await screen.findByRole("dialog", { name: "1 card ready" });
    fireEvent.click(within(done).getByRole("button", { name: "Copy number" }));
    expect(await within(done).findByText(i18n.t("people.copyFailed"))).toBeTruthy();
  });

  it("keeps a typed name and saves several cards as a file at once", async () => {
    show("admin");
    const form = await openForm("3");
    fireEvent.change(within(form).getByLabelText("Batch name (optional)"), { target: { value: "  Dhanmondi " } });
    fireEvent.change(within(form).getByLabelText("Export format"), { target: { value: "csv" } });
    fireEvent.click(within(form).getByRole("button", { name: "Make 3 cards" }));
    const done = await screen.findByRole("dialog", { name: "3 cards ready" });
    expect((m.POST.mock.calls[0]![1] as { body: { name: string } }).body.name).toBe("Dhanmondi");
    expect(m.save).toHaveBeenCalledWith("csv", expect.objectContaining({ batchName: "Dhanmondi" }), "b1");
    expect(within(done).getAllByRole("listitem")).toHaveLength(3);
  });

  it("stops a reseller whose wallet is too low, and shows the balance they have", async () => {
    show("reseller");
    const form = await openForm("100");
    expect(await within(form).findByText("Balance now")).toBeTruthy();
    expect(within(form).queryByText("Balance after")).toBeNull();
    expect((within(form).getByRole("button", { name: "Make 100 cards" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(within(form).getByLabelText("Quantity"), { target: { value: "20" } });
    expect(await within(form).findByText("Balance after")).toBeTruthy();
    fireEvent.click(within(form).getByRole("button", { name: "Make 20 cards" }));
    await screen.findByRole("dialog", { name: "20 cards ready" });
    expect(m.POST.mock.calls[0]![0]).toBe("/api/v1/reseller/card-batches");
  });

  it("is not offered to staff who may only read", async () => {
    m.perms = new Set(["cards:read"]);
    show("admin");
    await row("December");
    expect(screen.queryByRole("button", { name: "Make cards" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Reset a card" })).toBeNull();
  });
});

describe("A batch", () => {
  it("counts used cards, and says who approved a self-approved batch", async () => {
    show("admin");
    fireEvent.click(await row("December"));
    const d = await screen.findByRole("dialog", { name: "December" });
    expect(screen.getAllByText("38", { exact: false }).length).toBeGreaterThan(0);
    expect(within(d).getByText(/approved by its creator/i)).toBeTruthy();
    expect(within(d).getByRole("button", { name: "Suspend" })).toBeTruthy();
    expect(within(d).getByRole("button", { name: "Remove" })).toBeTruthy();
  });

  it("gives a reseller no staff actions and no approval line", async () => {
    batches = [batch({ reseller_id: "r1", reseller_name: "Karim Telecom", self_approved: false })];
    show("reseller");
    fireEvent.click(await row("December"));
    const d = await screen.findByRole("dialog", { name: "December" });
    expect(within(d).queryByRole("button", { name: "Suspend" })).toBeNull();
    expect(within(d).queryByRole("button", { name: "Remove" })).toBeNull();
    expect(within(d).queryByText(/Approved/)).toBeNull();
    expect(within(d).getByRole("button", { name: "CSV" })).toBeTruthy();
    expect(m.GET.mock.calls.every(([p]) => String(p).startsWith("/api/v1/reseller/"))).toBe(true);
  });

  it("offers Approve in the list only for a pending batch", async () => {
    batches = [batch({ status: "pending", created_by: "someone", self_approved: false, approved_at: null, counts: counts({ pending: 100 }) }), batch({ id: "b2", name: "November" })];
    show("admin");
    await row("November");
    expect(screen.getAllByRole("button", { name: "Approve" })).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
  });
});

describe("A card", () => {
  const openCard = async (hint: string, serial: string) => {
    fireEvent.click(screen.getByRole("tab", { name: "Cards" }));
    fireEvent.click(await row(`•••• •••• ${hint}`));
    return screen.findByRole("dialog", { name: `Card ${serial}` });
  };

  it("lets a reseller show an unused card's number, and only reset a used one", async () => {
    show("reseller");
    let d = await openCard("1001", "#00001");
    expect(within(d).getByRole("button", { name: "Show number" })).toBeTruthy();
    expect(within(d).queryByRole("button", { name: "Reset" })).toBeNull();
    fireEvent.click(within(d).getAllByRole("button", { name: "Close" }).at(-1)!);
    d = await openCard("1002", "#00002");
    expect(within(d).queryByRole("button", { name: "Show number" })).toBeNull();
    expect(within(d).getByRole("button", { name: "Reset" })).toBeTruthy();
    expect(within(d).queryByRole("button", { name: "Suspend" })).toBeNull();
  });

  it("closes when an action takes the card out of the filtered list", async () => {
    m.POST.mockImplementation(() => {
      cards = cards.map((c) => (c.serial === 2 ? { ...c, status: "suspended", suspended_at: AT, suspend_reason: "lost" } : c));
      return ok({});
    });
    show("admin");
    fireEvent.click(screen.getByRole("tab", { name: "Cards" }));
    fireEvent.change(await screen.findByLabelText("Card status"), { target: { value: "active" } });
    const d = await openCard("1002", "#00002");
    fireEvent.click(within(d).getByRole("button", { name: "Suspend" }));
    const confirm = await screen.findByRole("dialog", { name: "Suspend card #00002?" });
    fireEvent.change(within(confirm).getByLabelText("Reason"), { target: { value: "lost" } });
    fireEvent.click(within(confirm).getByRole("button", { name: "Suspend card" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(m.POST.mock.calls[0]![0]).toBe("/api/v1/admin/cards/{cardID}/suspend");
  });
});
