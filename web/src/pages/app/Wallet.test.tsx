import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { NO_PLAN, OFFER, call, fail, ok, renewal, show, topup } from "../wallet/testing";
import Wallet from "./Wallet";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn() }));
vi.mock("@tanstack/react-router", () => ({ Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a> }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET, POST: m.POST } }));

let auto: unknown, wallet: unknown, pending: unknown[], rejected: unknown[], moves: unknown[];
const get = (path: string, o?: { params?: { query?: { status?: string } } }) => {
  if (path === "/api/v1/wallet") return wallet === null ? fail(500, "internal_error") : ok(wallet);
  if (path === "/api/v1/wallet/topups") return ok(o?.params?.query?.status === "pending" ? pending : rejected);
  if (path === "/api/v1/wallet/auto-renew") return auto === null ? fail(500, "internal_error") : ok(auto);
  if (path === "/api/v1/wallet/transactions") return ok(moves);
  return fail(404, "not_found");
};

beforeEach(async () => {
  wallet = { balance_minor: 55_000, currency: "BDT", topup: OFFER };
  auto = NO_PLAN;
  pending = [];
  rejected = [];
  moves = [];
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset();
  await i18n.changeLanguage("bn");
});
afterEach(async () => {
  cleanup();
  vi.useRealTimers();
  await i18n.changeLanguage("en");
});

const openForm = async () => {
  const add = await screen.findByRole("button", { name: "টাকা যোগ করুন" });
  await waitFor(() => expect((add as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(add);
  return screen.findByRole("dialog", { name: "টাকা যোগ করুন" });
};

describe("the customer's wallet", () => {
  it("shows the balance, the ledger and the way to invoices", async () => {
    moves = [
      { id: 2, kind: "purchase", amount_minor: -30_000, balance_after: 0, currency: "BDT", method: null, plan_name: "Standard", invoice_id: "i", created_at: "2026-11-25T06:00:00Z" },
      { id: 1, kind: "topup", amount_minor: 50_000, balance_after: 0, currency: "BDT", method: "nagad", plan_name: null, invoice_id: null, created_at: "2026-11-20T06:00:00Z" },
    ];
    show(<Wallet />);
    await waitFor(() => expect(screen.getByTestId("balance").textContent).toBe("৫৫০৳"));
    const rows = await screen.findAllByRole("listitem");
    expect(rows[0]!.textContent).toMatch(/প্ল্যান কেনাStandard · .*−৩০০৳/);
    expect(rows[1]!.textContent).toMatch(/টপআপNagad · .*\+৫০০৳/);
    expect(screen.getByRole("link", { name: "ইনভয়েস ও প্ল্যান হিস্ট্রি" }).getAttribute("href")).toBe("/app/billing/history");
  });

  it("calls what the renewal bought by its name", async () => {
    const buy = { kind: "purchase", amount_minor: -30_000, balance_after: 0, currency: "BDT", method: null, plan_name: "Standard", invoice_id: "i", created_at: "2026-11-25T06:00:00Z" };
    moves = [{ id: 2, ...buy, automatic: true }, { id: 1, ...buy, automatic: false }];
    show(<Wallet />);
    const rows = await screen.findAllByRole("listitem");
    expect(rows[0]!.textContent).toMatch(/^অটো-রিনিউStandard · .*−৩০০৳$/);
    expect(rows[1]!.textContent).toMatch(/^প্ল্যান কেনাStandard/);
  });

  it("opens the top-up with what the renewal lacks, and empties it for the next one", async () => {
    auto = renewal({ status: "needs_money", missing_minor: 25_050 });
    show(<Wallet />);
    fireEvent.click(await screen.findByRole("button", { name: "২৫১৳ যোগ করুন" }));
    let d = await screen.findByRole("dialog", { name: "টাকা যোগ করুন" });
    expect((within(d).getByLabelText("টাকার পরিমাণ") as HTMLInputElement).value).toBe("251");
    fireEvent.click(within(d).getByRole("button", { name: "বন্ধ করুন" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    d = await openForm();
    expect((within(d).getByLabelText("টাকার পরিমাণ") as HTMLInputElement).value).toBe("500");
  });

  it("stops asking for the money once it is sent", async () => {
    auto = renewal({ status: "needs_money", missing_minor: 25_000 });
    m.POST.mockImplementation(() => {
      pending = [topup({ amount_minor: 25_000 })];
      auto = renewal({ status: "needs_money", missing_minor: 25_000, pending_minor: 25_000 });
      return ok(pending[0], 201);
    });
    show(<Wallet />);
    const add = await screen.findByRole("button", { name: "২৫০৳ যোগ করুন" });
    await waitFor(() => expect((add as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(add);
    const d = await screen.findByRole("dialog", { name: "টাকা যোগ করুন" });
    fireEvent.change(within(d).getByLabelText("TrxID"), { target: { value: "9KD3XY71QA" } });
    fireEvent.click(within(d).getByRole("button", { name: "সাবমিট করুন" }));
    expect(await screen.findByText("২৫০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "২৫০৳ যোগ করুন" })).toBeNull();
  });

  it("says once that top-ups are not available when the renewal needs one", async () => {
    auto = renewal({ status: "needs_money", missing_minor: 25_000 });
    wallet = { balance_minor: 5000, currency: "BDT", topup: { ...OFFER, methods: [] } };
    show(<Wallet />);
    await screen.findByRole("switch");
    expect(await screen.findAllByText("এখন টপআপ করা যাচ্ছে না।")).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "২৫০৳ যোগ করুন" })).toBeNull();
  });

  it("works without the renewal, which can be read again", async () => {
    auto = null;
    moves = [{ id: 1, kind: "topup", amount_minor: 50_000, balance_after: 0, currency: "BDT", method: "nagad", plan_name: null, invoice_id: null, automatic: false, created_at: "2026-11-20T06:00:00Z" }];
    show(<Wallet />);
    expect(await screen.findByText("লোড করা যায়নি।")).toBeTruthy();
    await waitFor(() => expect(screen.getByTestId("balance").textContent).toBe("৫৫০৳"));
    expect(await screen.findAllByRole("listitem")).toHaveLength(1);
    expect(screen.queryByRole("alert")).toBeNull();
    auto = renewal();
    fireEvent.click(screen.getByRole("button", { name: "আবার চেষ্টা করুন" }));
    expect(await screen.findByRole("switch")).toBeTruthy();
  });

  it("submits a top-up with the TrxID normalised", async () => {
    m.POST.mockImplementation(() => ok(topup(), 201));
    show(<Wallet />);
    const d = await openForm();
    expect(within(d).getByText("01712-345678")).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "Nagad" }));
    expect(within(d).getByText("01812-345678")).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "৩০০৳" }));
    const send = within(d).getByRole("button", { name: "সাবমিট করুন" }) as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    fireEvent.change(within(d).getByLabelText("TrxID"), { target: { value: "72qf 0mzl" } });
    pending = [topup({ method: "nagad", amount_minor: 30_000 })];
    fireEvent.click(send);
    expect(await screen.findByText("৩০০৳ টপআপ পেন্ডিং")).toBeTruthy();
    expect(screen.getByText("রিকোয়েস্ট পাঠানো হয়েছে।")).toBeTruthy();
    expect(call(m.POST)).toMatchObject({ path: "/api/v1/wallet/topups", body: { method: "nagad", amount_minor: 30_000, reference: "72QF0MZL" } });
    expect(call(m.POST).key).toBeTruthy();
  });

  it("keeps to the limits and says why a TrxID was refused", async () => {
    m.POST.mockImplementationOnce(() => fail(409, "reference_already_used")).mockImplementation(() => fail(409, "conflict"));
    show(<Wallet />);
    const d = await openForm();
    fireEvent.change(within(d).getByLabelText("TrxID"), { target: { value: "9KD3XY71QA" } });
    fireEvent.change(within(d).getByLabelText("টাকার পরিমাণ"), { target: { value: "৫" } });
    expect(within(d).getByText("১০৳ থেকে ১০,০০০৳ পর্যন্ত দেওয়া যায়।")).toBeTruthy();
    const send = within(d).getByRole("button", { name: "সাবমিট করুন" }) as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    fireEvent.change(within(d).getByLabelText("টাকার পরিমাণ"), { target: { value: "10000" } });
    fireEvent.click(send);
    expect(await within(d).findByText("এই TrxID আগে ব্যবহার হয়েছে।")).toBeTruthy();
    fireEvent.click(send);
    expect(await within(d).findByText("৩টা টপআপ পেন্ডিং আছে। আগে সেগুলো যাচাই হোক।")).toBeTruthy();
    expect(within(d).queryByRole("alert")).toBeNull();
  });

  it("offers no top-up while staff have set no number", async () => {
    wallet = { balance_minor: 0, currency: "BDT", topup: { ...OFFER, methods: [] } };
    show(<Wallet />);
    expect(await screen.findByText("এখন টপআপ করা যাচ্ছে না।")).toBeTruthy();
    expect((screen.getByRole("button", { name: "টাকা যোগ করুন" }) as HTMLButtonElement).disabled).toBe(true);
    expect(await screen.findByText("এখনো কোনো লেনদেন নেই।")).toBeTruthy();
  });

  it("offers only the methods the API lists", async () => {
    wallet = { balance_minor: 0, currency: "BDT", topup: { ...OFFER, methods: [OFFER.methods[1]] } };
    show(<Wallet />);
    const d = await openForm();
    expect(within(d).queryByRole("button", { name: "bKash" })).toBeNull();
    expect(within(d).getByText("01812-345678")).toBeTruthy();
  });

  it("cancels a pending top-up", async () => {
    pending = [topup()];
    m.POST.mockImplementation(() => {
      pending = [];
      return ok(topup({ status: "cancelled" }));
    });
    show(<Wallet />);
    fireEvent.click(await screen.findByRole("button", { name: "বাতিল" }));
    await waitFor(() => expect(screen.queryByText("৫০০৳ টপআপ পেন্ডিং")).toBeNull());
    expect(call(m.POST)).toMatchObject({ path: "/api/v1/wallet/topups/{topupID}/cancel", params: { path: { topupID: "t1" } } });
  });

  it("tells why a top-up was refused, for a week", async () => {
    rejected = [topup({ status: "rejected", reject_reason: "টাকা পাওয়া যায়নি", decided_at: new Date(Date.now() - 86_400_000).toISOString() })];
    show(<Wallet />);
    expect((await screen.findByText("৫০০৳ টপআপ বাতিল হয়েছে")).parentElement!.textContent).toContain("bKash · টাকা পাওয়া যায়নি");
    expect(screen.queryByRole("button", { name: "বাতিল" })).toBeNull();
    cleanup();
    rejected = [topup({ status: "rejected", reject_reason: "x", decided_at: new Date(Date.now() - 8 * 86_400_000).toISOString() })];
    show(<Wallet />);
    await waitFor(() => expect(screen.getByTestId("balance").textContent).toBe("৫৫০৳"));
    expect(screen.queryByText("৫০০৳ টপআপ বাতিল হয়েছে")).toBeNull();
  });

  it("reads the balance again every 30 s while a top-up waits, and stops after", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    pending = [topup()];
    auto = renewal({ status: "needs_money", missing_minor: 25_000, pending_minor: 50_000 });
    show(<Wallet />);
    await screen.findByText("৫০০৳ টপআপ পেন্ডিং");
    await waitFor(() => expect(screen.getByTestId("balance").textContent).toBe("৫৫০৳"));
    expect(await screen.findByText("৫০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "২৫০৳ যোগ করুন" })).toBeNull();
    pending = [];
    auto = renewal();
    wallet = { balance_minor: 105_000, currency: "BDT", topup: OFFER };
    await vi.advanceTimersByTimeAsync(30_500);
    await waitFor(() => expect(screen.getByTestId("balance").textContent).toBe("১,০৫০৳"));
    await waitFor(() => expect(screen.queryByText("৫০০৳ টপআপ পেন্ডিং")).toBeNull());
    expect(await screen.findByText(/Standard রিনিউ হবে/)).toBeTruthy();
    await vi.advanceTimersByTimeAsync(1000);
    const n = m.GET.mock.calls.length;
    await vi.advanceTimersByTimeAsync(90_000);
    expect(m.GET.mock.calls.length).toBe(n);
  });

  it("shows an error with a retry instead of a balance", async () => {
    wallet = null;
    show(<Wallet />);
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.queryByTestId("balance")).toBeNull();
    wallet = { balance_minor: 100, currency: "BDT", topup: OFFER };
    fireEvent.click(screen.getByRole("button", { name: "আবার চেষ্টা করুন" }));
    await waitFor(() => expect(screen.getByTestId("balance").textContent).toBe("১৳"));
  });
});
