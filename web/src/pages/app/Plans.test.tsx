import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { NO_PLAN, OFFER, call, fail, ok, renewal, show, topup } from "../wallet/testing";
import Plans from "./Plans";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), navigate: vi.fn() }));
vi.mock("@tanstack/react-router", () => ({ Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a>, useNavigate: () => m.navigate }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET, POST: m.POST } }));

const plan = (id: string, name: string, minor: number | null, currency = "BDT") => ({
  id, code: id, name, description: "", duration_days: 30, device_limit: 3, bandwidth_limit_bytes: null, tier: "standard", allowed_regions: [], prices: minor === null ? [] : [{ currency, amount_minor: minor }],
});
let auto: unknown, pending: unknown, plans: unknown[], own: unknown[], current: unknown, balance: number;
const get = (path: string) => {
  if (path === "/api/v1/plans") return ok(plans);
  if (path === "/api/v1/profile/prices") return ok(own);
  if (path === "/api/v1/subscriptions/current") return ok(current);
  if (path === "/api/v1/wallet") return ok({ balance_minor: balance, currency: "BDT", topup: OFFER });
  if (path === "/api/v1/wallet/auto-renew") return ok(auto);
  if (path === "/api/v1/wallet/topups") return pending === null ? fail(500, "internal_error") : ok(pending);
  return ok([]);
};
beforeEach(async () => {
  plans = [plan("s", "Standard", 30_000), plan("p", "Premium", 70_050)];
  auto = NO_PLAN;
  pending = [];
  own = [];
  current = null;
  balance = 55_000;
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset();
  m.navigate.mockReset();
  await i18n.changeLanguage("bn");
});
afterEach(async () => {
  cleanup();
  await i18n.changeLanguage("en");
});

const card = async (name: string) => (await screen.findByRole("heading", { name: new RegExp(name) })).closest("article")!;
const buy = async (name: string, label = "কিনুন") => {
  const b = within(await card(name)).getByRole("button", { name: label });
  await waitFor(() => expect((b as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(b);
  return screen.findByRole("dialog");
};

describe("buying a plan from the wallet", () => {
  it("confirms the price and buys at it", async () => {
    m.POST.mockImplementation(() => ok({ balance_minor: 25_000 }, 201));
    show(<Plans />);
    const d = await buy("Standard");
    expect(within(d).getByRole("heading", { name: "Standard প্ল্যান কিনবেন?" })).toBeTruthy();
    expect(d.textContent).toMatch(/Standard, ৩০ দিন৩০০৳বর্তমান ব্যালেন্স৫৫০৳কেনার পর ব্যালেন্স২৫০৳/);
    fireEvent.click(within(d).getByRole("button", { name: "কিনুন" }));
    expect(await screen.findByText("প্ল্যান চালু হয়েছে।")).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(call(m.POST)).toMatchObject({ path: "/api/v1/wallet/purchases", body: { plan_id: "s", amount_minor: 30_000 } });
    expect(call(m.POST).key).toBeTruthy();
  });

  it("keeps the key for a retry after a lost answer, also from a reopened dialog", async () => {
    m.POST.mockImplementationOnce(() => Promise.reject(new TypeError("network"))).mockImplementationOnce(() => fail(503, "service_unavailable")).mockImplementation(() => ok({}, 201));
    show(<Plans />);
    let d = await buy("Standard");
    fireEvent.click(within(d).getByRole("button", { name: "কিনুন" }));
    expect(await within(d).findByText(/সার্ভারে পৌঁছানো যাচ্ছে না/)).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "কিনুন" }));
    expect(await within(d).findByText(/সার্ভিস এখন ব্যস্ত/)).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "বাতিল" }));
    d = await buy("Standard");
    fireEvent.click(within(d).getByRole("button", { name: "কিনুন" }));
    await screen.findByText("প্ল্যান চালু হয়েছে।");
    expect(new Set([0, 1, 2].map((n) => call(m.POST, n).key)).size).toBe(1);
  });

  it("offers to add what is missing, in whole taka", async () => {
    m.POST.mockImplementation(() => ok(topup(), 201));
    show(<Plans />);
    const d = await buy("Premium");
    expect(within(d).getByRole("heading", { name: "পর্যাপ্ত ব্যালেন্স নেই" })).toBeTruthy();
    expect(within(d).queryByRole("button", { name: "কিনুন" })).toBeNull();
    fireEvent.click(within(d).getByRole("button", { name: "১৫১৳ যোগ করুন" }));
    const add = await screen.findByRole("dialog", { name: "টাকা যোগ করুন" });
    expect((within(add).getByLabelText("টাকার পরিমাণ") as HTMLInputElement).value).toBe("151");
    fireEvent.change(within(add).getByLabelText("TrxID"), { target: { value: "9KD3XY71QA" } });
    fireEvent.click(within(add).getByRole("button", { name: "সাবমিট করুন" }));
    await waitFor(() => expect(m.navigate).toHaveBeenCalledWith({ to: "/app/billing" }));
  });

  it("shows the new price when it changed, and buys at that", async () => {
    m.POST.mockImplementationOnce(() => {
      plans = [plan("s", "Standard", 32_000)];
      return fail(409, "price_changed");
    }).mockImplementation(() => ok({}, 201));
    show(<Plans />);
    const d = await buy("Standard");
    fireEvent.click(within(d).getByRole("button", { name: "কিনুন" }));
    expect(await within(d).findByText("দাম বদলেছে। নতুন দাম দেখে নিন।")).toBeTruthy();
    expect(d.textContent).toContain("৩২০৳");
    fireEvent.click(within(d).getByRole("button", { name: "কিনুন" }));
    await screen.findByText("প্ল্যান চালু হয়েছে।");
    expect(call(m.POST, 1).body).toEqual({ plan_id: "s", amount_minor: 32_000 });
    expect(call(m.POST, 1).key).not.toBe(call(m.POST, 0).key);
  });

  it("reads the balance again when the API says it is too low", async () => {
    m.POST.mockImplementation(() => {
      balance = 10_000;
      return fail(409, "insufficient_balance");
    });
    show(<Plans />);
    const d = await buy("Standard");
    fireEvent.click(within(d).getByRole("button", { name: "কিনুন" }));
    expect(await within(d).findByRole("button", { name: "২০০৳ যোগ করুন" })).toBeTruthy();
    expect(within(d).queryByRole("alert")).toBeNull();
  });

  it("renews the current plan at the customer's own price and blocks the others", async () => {
    current = { id: "x", plan: { id: "s", name: "Standard" } };
    own = [{ plan_id: "s", currency: "BDT", amount_minor: 25_000 }];
    m.POST.mockImplementation(() => ok({}, 201));
    show(<Plans />);
    await screen.findByText("প্ল্যান বদলানো এখনো সম্ভব নয়। এই প্ল্যান শেষ হলে অন্যটা কিনতে পারবেন।");
    expect((within(await card("Premium")).getByRole("button", { name: "কিনুন" }) as HTMLButtonElement).disabled).toBe(true);
    expect((await card("Standard")).textContent).toMatch(/আপনার প্ল্যান২৫০৳৩০০৳আপনার দাম/);
    const d = await buy("Standard", "মেয়াদ বাড়ান");
    fireEvent.click(within(d).getByRole("button", { name: "মেয়াদ বাড়ান" }));
    expect(await screen.findByText("মেয়াদ বেড়েছে।")).toBeTruthy();
    expect(call(m.POST).body).toEqual({ plan_id: "s", amount_minor: 25_000 });
  });

  it("shows the automatic renewal above the plans, and tops up for it", async () => {
    current = { id: "x", plan: { id: "s", name: "Standard" } };
    auto = renewal({ status: "needs_money", missing_minor: 500 });
    show(<Plans />);
    const on = await screen.findByRole("switch", { name: "অটো-রিনিউ" });
    expect(on.compareDocumentPosition(await card("Standard")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // The smallest top-up is 10 taka.
    fireEvent.click(await screen.findByRole("button", { name: "১০৳ যোগ করুন" }));
    const add = await screen.findByRole("dialog", { name: "টাকা যোগ করুন" });
    expect((within(add).getByLabelText("টাকার পরিমাণ") as HTMLInputElement).value).toBe("10");
  });

  it.each([
    ["counts what waits for approval", [topup({ amount_minor: 20_000 })], "৫০৳ যোগ করুন"],
    ["asks for all when that cannot be read", null, "২৫০৳ যোগ করুন"],
  ])("%s in the money the renewal needs", async (_, sent, label) => {
    current = { id: "x", plan: { id: "s", name: "Standard" } };
    auto = renewal({ status: "needs_money", missing_minor: 25_000 });
    pending = sent;
    show(<Plans />);
    expect(await screen.findByRole("button", { name: label })).toBeTruthy();
    expect(!!screen.queryByText("২০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।")).toBe(!!sent);
  });

  it("does not renew a suspended plan", async () => {
    current = { id: "x", status: "suspended", plan: { id: "s", name: "Standard" } };
    show(<Plans />);
    expect(await screen.findByText("আপনার প্ল্যান স্থগিত। সাপোর্টে যোগাযোগ করুন।")).toBeTruthy();
    expect(screen.queryByText(/প্ল্যান বদলানো এখনো সম্ভব নয়/)).toBeNull();
    await waitFor(() => expect(m.GET).toHaveBeenCalledWith("/api/v1/wallet"));
    expect((within(await card("Standard")).getByRole("button", { name: "মেয়াদ বাড়ান" }) as HTMLButtonElement).disabled).toBe(true);
    expect((within(await card("Premium")).getByRole("button", { name: "কিনুন" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("sells neither a free plan nor one without a price in taka", async () => {
    plans = [plan("f", "Trial", 0), plan("d", "Dollar", 500, "USD"), plan("n", "Granted", null)];
    show(<Plans />);
    expect(within(await card("Trial")).queryByRole("button")).toBeNull();
    for (const n of ["Dollar", "Granted"]) {
      expect(within(await card(n)).queryByRole("button")).toBeNull();
      expect(within(await card(n)).getByText("এই প্ল্যান এখন কেনা যাবে না।")).toBeTruthy();
    }
    expect(screen.getByRole("button", { name: "রিডিম করুন" })).toBeTruthy();
  });
});
