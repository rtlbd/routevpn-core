import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { NO_PLAN, OFFER, call, fail, ok, renewal, show, topup } from "../wallet/testing";
import Plans from "./Plans";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), DELETE: vi.fn(), navigate: vi.fn() }));
vi.mock("@tanstack/react-router", () => ({ Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a>, useNavigate: () => m.navigate }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET, POST: m.POST, DELETE: m.DELETE } }));

const plan = (id: string, name: string, minor: number | null, currency = "BDT") => ({
  id, code: id, name, description: "", duration_days: 30, device_limit: 3, bandwidth_limit_bytes: null, tier: "standard", allowed_regions: [], prices: minor === null ? [] : [{ currency, amount_minor: minor }],
});
let auto: unknown, plans: unknown[], own: unknown[], current: unknown, balance: number, changes: unknown[] | undefined, devices: unknown[];
const END = "2027-02-20T05:00:00.123456Z", NEXT = "2027-03-22T05:00:00.123456Z";
const sub = (ends_at: string) => ({ id: "x", status: "active", ends_at, plan: { id: "s", name: "Standard" } });
const get = (path: string) => {
  if (path === "/api/v1/plans") return ok(plans);
  if (path === "/api/v1/profile/prices") return ok(own);
  if (path === "/api/v1/subscriptions/current") return current === undefined ? fail(500, "internal_error") : ok(current);
  if (path === "/api/v1/wallet") return ok({ balance_minor: balance, currency: "BDT", topup: OFFER });
  if (path === "/api/v1/wallet/auto-renew") return ok(auto);
  if (path === "/api/v1/wallet/plan-changes") return changes ? ok(changes) : fail(500, "internal_error");
  if (path === "/api/v1/devices") return ok(devices);
  return ok([]);
};
beforeEach(async () => {
  plans = [plan("s", "Standard", 30_000), plan("p", "Premium", 70_050)];
  auto = NO_PLAN;
  own = [];
  current = null;
  changes = [];
  devices = [];
  balance = 55_000;
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset();
  m.DELETE.mockReset();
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

  it("renews the current plan at the customer's own price and blocks what it cannot change to", async () => {
    current = { id: "x", plan: { id: "s", name: "Standard" } };
    own = [{ plan_id: "s", currency: "BDT", amount_minor: 25_000 }];
    m.POST.mockImplementation(() => ok({}, 201));
    show(<Plans />);
    await screen.findByText("এই প্ল্যান শেষ হলে অন্যটা কিনতে পারবেন।");
    expect((within(await card("Premium")).getByRole("button", { name: "বদলান" }) as HTMLButtonElement).disabled).toBe(true);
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

  it("counts what waits for approval in the money the renewal needs", async () => {
    current = { id: "x", plan: { id: "s", name: "Standard" } };
    auto = renewal({ status: "needs_money", missing_minor: 25_000, pending_minor: 20_000 });
    show(<Plans />);
    expect(await screen.findByRole("button", { name: "৫০৳ যোগ করুন" })).toBeTruthy();
    expect(screen.getByText("২০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।")).toBeTruthy();
  });

  it("extends the term it showed, exactly as it was read", async () => {
    current = sub(END);
    m.POST.mockImplementation(() => ok({}, 201));
    show(<Plans />);
    const d = await buy("Standard", "মেয়াদ বাড়ান");
    fireEvent.click(within(d).getByRole("button", { name: "মেয়াদ বাড়ান" }));
    await screen.findByText("মেয়াদ বেড়েছে।");
    expect(call(m.POST).body).toEqual({ plan_id: "s", amount_minor: 30_000, expected_ends_at: END });
  });

  it("buys nothing when the plan was renewed meanwhile, and says so", async () => {
    current = sub(END);
    m.POST.mockImplementationOnce(() => {
      current = sub(NEXT);
      balance = 35_000;
      return fail(409, "conflict");
    }).mockImplementation(() => ok({}, 201));
    show(<Plans />);
    const d = await buy("Standard", "মেয়াদ বাড়ান");
    m.GET.mockClear();
    fireEvent.click(within(d).getByRole("button", { name: "মেয়াদ বাড়ান" }));
    expect(await screen.findByText("এর মধ্যে প্ল্যান রিনিউ হয়েছে বা বদলেছে, তাই কিছু কেনা হয়নি।")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    for (const p of ["/api/v1/subscriptions/current", "/api/v1/wallet", "/api/v1/wallet/auto-renew"]) await waitFor(() => expect(m.GET.mock.calls.some(([c]) => c === p)).toBe(true));
    await screen.findByText("৩৫০৳");
    // Asked again, it is a new purchase, of the term after the new end.
    fireEvent.click(within(await buy("Standard", "মেয়াদ বাড়ান")).getByRole("button", { name: "মেয়াদ বাড়ান" }));
    await screen.findByText("মেয়াদ বেড়েছে।");
    expect(call(m.POST, 1).body).toMatchObject({ expected_ends_at: NEXT });
    expect(call(m.POST, 1).key).not.toBe(call(m.POST, 0).key);
  });

  it("stays the same purchase after a lost answer, also when it did extend the plan", async () => {
    current = sub(END);
    m.POST.mockImplementationOnce(() => {
      current = sub(NEXT);
      return Promise.reject(new TypeError("network"));
    }).mockImplementationOnce(() => fail(409, "conflict", [], { "Retry-After": "1" })).mockImplementation(() => ok({}, 201));
    show(<Plans />);
    let d = await buy("Standard", "মেয়াদ বাড়ান");
    fireEvent.click(within(d).getByRole("button", { name: "মেয়াদ বাড়ান" }));
    await within(d).findByText(/সার্ভারে পৌঁছানো যাচ্ছে না/);
    fireEvent.click(within(d).getByRole("button", { name: "বাতিল" }));
    d = await buy("Standard", "মেয়াদ বাড়ান");
    fireEvent.click(within(d).getByRole("button", { name: "মেয়াদ বাড়ান" }));
    // The first try still runs: nobody knows yet whether it buys.
    expect(await within(d).findByText(/সার্ভিস এখন ব্যস্ত/)).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "মেয়াদ বাড়ান" }));
    await screen.findByText("মেয়াদ বেড়েছে।");
    for (const n of [1, 2]) expect(call(m.POST, n)).toEqual(call(m.POST, 0));
  });

  it("sells nothing while it is not known whether there is a plan", async () => {
    current = undefined;
    show(<Plans />);
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect((within(await card("Standard")).getByRole("button", { name: "কিনুন" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("does not renew a suspended plan", async () => {
    current = { id: "x", status: "suspended", plan: { id: "s", name: "Standard" } };
    show(<Plans />);
    expect(await screen.findByText("আপনার প্ল্যান স্থগিত। সাপোর্টে যোগাযোগ করুন।")).toBeTruthy();
    expect(screen.queryByText(/অন্যটা কিনতে পারবেন/)).toBeNull();
    await waitFor(() => expect(m.GET).toHaveBeenCalledWith("/api/v1/wallet"));
    expect((within(await card("Standard")).getByRole("button", { name: "মেয়াদ বাড়ান" }) as HTMLButtonElement).disabled).toBe(true);
    expect((within(await card("Premium")).getByRole("button", { name: "বদলান" }) as HTMLButtonElement).disabled).toBe(true);
    expect(m.GET.mock.calls.some(([p]) => p === "/api/v1/wallet/plan-changes")).toBe(false);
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

const change = (over: Record<string, unknown> = {}) => ({
  plan_id: "p", starts: "now", amount_minor: 24_000, price_minor: 70_000, duration_days: 30, days_left: 18, extra_bytes: null, currency: "BDT", ends_at: END, renews_at: null, excess_devices: 0, scheduled: false, ...over,
});
const later = (over: Record<string, unknown> = {}) => change({ starts: "next_term", amount_minor: 0, price_minor: 20_000, renews_at: "2027-02-20T04:00:00Z", ...over });
const CHANGE = "/api/v1/wallet/plan-changes";

describe("changing the plan", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"], now: new Date("2027-02-02T10:00:00Z") });
    current = sub(END);
    changes = [change()];
  });
  afterEach(() => vi.useRealTimers());
  const press = (d: HTMLElement) => fireEvent.click(within(d).getByRole("button", { name: "বদলান" }));

  it("switches to a dearer plan now, for the difference", async () => {
    m.POST.mockImplementation(() => ok({}, 201));
    show(<Plans />);
    const d = await buy("Premium", "বদলান");
    expect(within(d).getByRole("heading", { name: "Premium প্ল্যানে যাবেন?" })).toBeTruthy();
    expect(d.textContent).toMatch(/শুরুআজইমেয়াদ শেষ২০ ফেব্রুয়ারি \(আগের মতোই\)বাকি ১৮ দিনের বাড়তি দাম২৪০৳বর্তমান ব্যালেন্স৫৫০৳বদলানোর পর ব্যালেন্স৩১০৳/);
    expect(d.textContent).not.toContain("রিনিউ হবে");
    press(d);
    expect(await screen.findByText("এখন Premium চলছে।")).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(call(m.POST)).toMatchObject({ path: CHANGE, body: { plan_id: "p", starts: "now", amount_minor: 24_000, price_minor: 70_000, duration_days: 30, extra_bytes: null, expected_ends_at: END, renews: false } });
    expect(call(m.POST).key).toBeTruthy();
  });

  it("names the price of the next renewal when that is on, and tops up what is missing", async () => {
    changes = [change({ renews_at: "2027-02-19T05:00:00Z", extra_bytes: 240 * 2 ** 30 })];
    balance = 10_050;
    show(<Plans />);
    const d = await buy("Premium", "বদলান");
    expect(d.textContent).toMatch(/১৯ ফেব্রুয়ারি রিনিউ হবে৭০০৳/);
    expect(d.textContent).toContain("বাড়তি ডেটা+২৪০ GB");
    expect(within(d).queryByRole("button", { name: "বদলান" })).toBeNull();
    fireEvent.click(within(d).getByRole("button", { name: "১৪০৳ যোগ করুন" }));
    const add = await screen.findByRole("dialog", { name: "টাকা যোগ করুন" });
    expect((within(add).getByLabelText("টাকার পরিমাণ") as HTMLInputElement).value).toBe("140");
  });

  it("switches to a cheaper plan after this term, and takes it back", async () => {
    changes = [later()];
    balance = 0;
    m.POST.mockImplementation(() => {
      changes = [later({ scheduled: true })];
      return ok({}, 201);
    });
    m.DELETE.mockImplementation(() => {
      changes = [later()];
      return ok({});
    });
    show(<Plans />);
    const d = await buy("Premium", "বদলান");
    expect(d.textContent).toMatch(/শুরু২০ ফেব্রুয়ারিতার আগেStandard চলবেআজ দিতে হবে০৳২০ ফেব্রুয়ারি কাটবে২০০৳অটো-রিনিউচালু থাকবে/);
    press(d);
    expect(await screen.findByText("২০ ফেব্রুয়ারি থেকে Premium চলবে।")).toBeTruthy();
    expect(call(m.POST).body).toMatchObject({ starts: "next_term", amount_minor: 0, price_minor: 20_000 });
    const c = await card("Premium");
    expect(await within(c).findByText("২০ ফেব্রুয়ারি থেকে")).toBeTruthy();
    fireEvent.click(within(c).getByRole("button", { name: "বাতিল" }));
    expect(await screen.findByText("প্ল্যান বদলানো বাতিল হয়েছে।")).toBeTruthy();
    expect(m.DELETE.mock.calls).toEqual([[CHANGE]]);
    expect(await within(c).findByRole("button", { name: "বদলান" })).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("has devices removed first, then goes on", async () => {
    changes = [later({ excess_devices: 1 })];
    devices = [{ id: "d1", name: "Phone", platform: "android" }, { id: "d2", name: "Laptop", platform: "windows" }];
    m.DELETE.mockImplementation(() => {
      changes = [later()];
      devices = devices.slice(1);
      return ok(null);
    });
    show(<Plans />);
    const d = await buy("Premium", "বদলান");
    expect(within(d).getByRole("heading", { name: "আগে ১টি ডিভাইস সরান" })).toBeTruthy();
    expect(within(d).getByText("Premium প্ল্যানে ৩টি ডিভাইস চলে।")).toBeTruthy();
    fireEvent.click(await within(d).findByRole("button", { name: "সরান Phone" }));
    expect(await screen.findByRole("heading", { name: "Premium প্ল্যানে যাবেন?" })).toBeTruthy();
    expect(call(m.DELETE)).toMatchObject({ path: "/api/v1/devices/{deviceID}", params: { path: { deviceID: "d1" } } });
    expect(m.DELETE).toHaveBeenCalledTimes(1);
  });

  it("shows the new amount when it changed, and sends that", async () => {
    m.POST.mockImplementationOnce(() => {
      changes = [change({ amount_minor: 22_700, days_left: 17 })];
      return fail(409, "price_changed");
    }).mockImplementation(() => ok({}, 201));
    show(<Plans />);
    const d = await buy("Premium", "বদলান");
    press(d);
    expect(await within(d).findByText("দাম বদলেছে। নতুন দাম দেখে নিন।")).toBeTruthy();
    expect(d.textContent).toContain("বাকি ১৭ দিনের বাড়তি দাম২২৭৳");
    press(d);
    await screen.findByText("এখন Premium চলছে।");
    expect(call(m.POST, 1).body).toMatchObject({ amount_minor: 22_700 });
  });

  it("says when the new plan renews today", async () => {
    changes = [change({ renews_at: "2027-02-01T04:00:00Z" })];
    m.POST.mockImplementation(() => ok({}, 201));
    show(<Plans />);
    const d = await buy("Premium", "বদলান");
    expect(d.textContent).toContain("আজ রিনিউ হবে৭০০৳");
    press(d);
    await screen.findByText("এখন Premium চলছে।");
    expect(call(m.POST).body).toMatchObject({ renews: true });
  });

  it("does nothing when the plan was renewed meanwhile", async () => {
    m.POST.mockImplementation(() => fail(409, "conflict"));
    show(<Plans />);
    press(await buy("Premium", "বদলান"));
    expect(await screen.findByText("এর মধ্যে প্ল্যানে কিছু বদলেছে। দেখে নিয়ে আবার চেষ্টা করুন।")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("keeps the key for a retry after a lost answer", async () => {
    m.POST.mockImplementationOnce(() => Promise.reject(new TypeError("network"))).mockImplementation(() => ok({}, 201));
    show(<Plans />);
    const d = await buy("Premium", "বদলান");
    press(d);
    await within(d).findByText(/সার্ভারে পৌঁছানো যাচ্ছে না/);
    press(d);
    await screen.findByText("এখন Premium চলছে।");
    expect(call(m.POST, 1)).toEqual(call(m.POST, 0));
  });

  it("changes nothing while it is not known what it costs", async () => {
    changes = undefined;
    show(<Plans />);
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect((within(await card("Premium")).getByRole("button", { name: "বদলান" }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.queryByText(/অন্যটা কিনতে পারবেন/)).toBeNull();
  });
});
