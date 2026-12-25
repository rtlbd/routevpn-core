import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { AutoRenew } from "./AutoRenew";
import { NO_PLAN, OFFER, call, fail, ok, renewal, show } from "./testing";

const m = vi.hoisted(() => ({ GET: vi.fn(), PUT: vi.fn() }));
vi.mock("@tanstack/react-router", () => ({ Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a> }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET, PUT: m.PUT } }));

const off = renewal({ enabled: false, status: "off", agreed_minor: null, agreed_days: null });
const past = "2027-02-13T05:00:00Z";
const next = (over = {}) => renewal({ changes_plan: true, plan_id: "n", plan_name: "Small", ...over });
let auto: unknown;
const onTopUp = vi.fn();

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["Date"], now: new Date("2027-02-14T05:00:00Z") });
  auto = renewal();
  m.GET.mockReset().mockImplementation(() => ok(auto));
  m.PUT.mockReset();
  onTopUp.mockReset();
  await i18n.changeLanguage("bn");
});
afterEach(async () => {
  cleanup();
  vi.useRealTimers();
  await i18n.changeLanguage("en");
});

const render = (offer: typeof OFFER | undefined = OFFER) => show(<AutoRenew offer={offer as never} onTopUp={onTopUp} />);
const toggle = () => screen.findByRole("switch", { name: /অটো-রিনিউ|Auto-renew/ });
const hint = (el: HTMLElement) => document.getElementById(el.getAttribute("aria-describedby")!)!.textContent;
const isOn = (el: HTMLElement) => el.getAttribute("aria-checked") === "true";

describe("automatic renewal", () => {
  it.each([
    ["another plan next", next(), "১৯ ফেব্রুয়ারি Small চালু হবে, ৩০০৳ কাটবে।", "Small starts on 19 February for ৳300."],
    ["another plan today", next({ renews_at: past }), "আজ Small চালু হবে, ৩০০৳ কাটবে।", "Small starts today for ৳300."],
    ["another plan, short of money", next({ status: "needs_money", missing_minor: 5_000 }), "Small চালু হতে আরো ৫০৳ লাগবে।", "৳50 more is needed for Small to start."],
    ["another plan, dearer", next({ status: "needs_agreement", amount_minor: 35_000 }), "Small এখন ৩০ দিনে ৩৫০৳।", "Small is now ৳350 for 30 days."],
    ["another plan, too many devices", next({ status: "needs_devices", excess_devices: 2 }), "Small চালু হতে আগে ২টি ডিভাইস সরান।", "Remove 2 devices for Small to start."],
    ["another plan, off sale", next({ status: "unavailable", renews_at: null }), "Small এখন আর চালু করা যাবে না।", "Small is no longer available."],
    ["off", off, "মেয়াদ শেষের ১ দিন আগে ব্যালেন্স থেকে ৩০০৳ কেটে ৩০ দিন রিনিউ হবে।", "One day before the end, ৳300 is taken from your balance to renew for 30 days."],
    ["off, a short term now, a long one next", { ...off, renews_at: "2027-02-19T11:00:00Z" }, "১৯ ফেব্রুয়ারি ব্যালেন্স থেকে ৩০০৳ কেটে ৩০ দিন রিনিউ হবে।", "On 19 February, ৳300 is taken from your balance to renew for 30 days."],
    ["off, a long term now, a short one next", { ...off, duration_days: 3 }, "মেয়াদ শেষের ১ দিন আগে ব্যালেন্স থেকে ৩০০৳ কেটে ৩ দিন রিনিউ হবে।", "One day before the end, ৳300 is taken from your balance to renew for 3 days."],
    ["off, a day before to the minute", { ...off, renews_at: "2027-02-19T05:01:00Z" }, "মেয়াদ শেষের ১ দিন আগে ব্যালেন্স থেকে ৩০০৳ কেটে ৩০ দিন রিনিউ হবে।", "One day before the end, ৳300 is taken from your balance to renew for 30 days."],
    ["off, on the last day", { ...off, renews_at: past }, "চালু করলে আজই ব্যালেন্স থেকে ৩০০৳ কেটে ৩০ দিন রিনিউ হবে।", "If you turn it on, ৳300 is taken from your balance today to renew for 30 days."],
    ["scheduled", renewal(), "১৯ ফেব্রুয়ারি Standard রিনিউ হবে, ৩০০৳ কাটবে।", "Standard renews on 19 February for ৳300."],
    ["scheduled, due", renewal({ renews_at: past }), "আজ Standard রিনিউ হবে, ৩০০৳ কাটবে।", "Standard renews today for ৳300."],
    ["short of money", renewal({ status: "needs_money", missing_minor: 25_000 }), "১৯ ফেব্রুয়ারি রিনিউ হতে আরো ২৫০৳ লাগবে।", "৳250 more is needed to renew on 19 February."],
    ["short of money, due", renewal({ status: "needs_money", missing_minor: 25_000, renews_at: past }), "আরো ২৫০৳ যোগ করলেই রিনিউ হবে।", "It renews as soon as you add ৳250 more."],
    ["dearer", renewal({ status: "needs_agreement", amount_minor: 35_000 }), "দাম ৩০০৳ থেকে বেড়ে ৩৫০৳ হয়েছে।", "The price went from ৳300 to ৳350. It renews once you agree."],
    ["another plan", renewal({ status: "needs_agreement", agreed_minor: null, agreed_days: null, plan_name: "Basic", duration_days: 7 }), "আপনার প্ল্যান এখন Basic। ৭ দিনের দাম ৩০০৳।", "Your plan is now Basic: ৳300 for 7 days."],
    ["a shorter term", renewal({ status: "needs_agreement", duration_days: 15 }), "মেয়াদ কমে ১৫ দিন হয়েছে, দাম ৩০০৳।", "The term is now only 15 days, for ৳300."],
    ["a shorter term at a higher price", renewal({ status: "needs_agreement", duration_days: 15, amount_minor: 35_000 }), "মেয়াদ কমে ১৫ দিন হয়েছে, দাম ৩৫০৳।", "The term is now only 15 days, for ৳350."],
    ["a longer term at a higher price", renewal({ status: "needs_agreement", duration_days: 60, amount_minor: 35_000 }), "আপনার প্ল্যান এখন Standard। ৬০ দিনের দাম ৩৫০৳।", "Your plan is now Standard: ৳350 for 60 days."],
    ["on, but the plan cannot renew", { ...NO_PLAN, enabled: true, plan_name: "Standard" }, "এই প্ল্যান রিনিউ হবে না।", "This plan will not renew."],
  ])("says what happens: %s", async (_, state, bn, en) => {
    auto = state;
    render();
    const s = await toggle();
    expect(isOn(s)).toBe(state.enabled);
    expect(hint(s)).toBe(bn);
    await i18n.changeLanguage("en");
    await waitFor(() => expect(hint(s)).toBe(en));
  });

  it.each([
    ["no plan", NO_PLAN],
    ["no plan, still on", { ...NO_PLAN, enabled: true }],
    ["off, and the plan cannot renew", renewal({ enabled: false, status: "unavailable" })],
  ])("is not shown with %s", async (_, state) => {
    auto = state;
    const { container } = render();
    await waitFor(() => expect(m.GET).toHaveBeenCalledWith("/api/v1/wallet/auto-renew"));
    await new Promise((r) => setTimeout(r, 20));
    expect(container.querySelector("section")).toBeNull();
  });

  it("turns on at the plan and price shown, once the server says so", async () => {
    auto = off;
    let answer = () => {};
    m.PUT.mockImplementation(() => new Promise((r) => (answer = () => void ok(renewal()).then(r))));
    render();
    const s = await toggle();
    fireEvent.click(s);
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(1));
    expect(call(m.PUT)).toMatchObject({ path: "/api/v1/wallet/auto-renew", body: { enabled: true, plan_id: "s", amount_minor: 30_000, duration_days: 30 } });
    await waitFor(() => expect(s.getAttribute("aria-disabled")).toBe("true"));
    expect(isOn(s)).toBe(false);
    fireEvent.click(s);
    answer();
    await waitFor(() => expect(isOn(s)).toBe(true));
    expect(s.getAttribute("aria-disabled")).toBeNull();
    expect(m.PUT).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["scheduled", renewal(), off],
    ["for a plan that cannot renew", renewal({ status: "unavailable" }), null],
  ])("turns off with one tap, %s", async (_, state, after) => {
    auto = state;
    m.PUT.mockImplementation(() => ok(after ?? renewal({ enabled: false, status: "unavailable" })));
    render();
    fireEvent.click(await toggle());
    if (after) await waitFor(async () => expect(isOn(await toggle())).toBe(false));
    else await waitFor(() => expect(screen.queryByRole("switch")).toBeNull());
    expect(call(m.PUT).body).toEqual({ enabled: false });
  });

  it.each([
    ["price_changed", "bn", "দাম বা মেয়াদ বদলেছে। দেখে নিন।"],
    ["price_changed", "en", "The price or the term changed. Please check it."],
    ["conflict", "bn", "এর মধ্যে প্ল্যানে কিছু বদলেছে। দেখে নিয়ে আবার চেষ্টা করুন।"],
    ["conflict", "en", "Your plan changed meanwhile. Check it and try again."],
  ])("stays off after %s (%s) and shows the new price", async (code, lang, message) => {
    await i18n.changeLanguage(lang);
    auto = off;
    m.PUT.mockImplementationOnce(() => {
      auto = { ...off, amount_minor: 35_000 };
      return fail(409, code);
    }).mockImplementation(() => ok(renewal({ amount_minor: 35_000 })));
    render();
    const s = await toggle();
    fireEvent.click(s);
    expect(await screen.findByText(message)).toBeTruthy();
    await waitFor(() => expect(hint(s)).toContain(lang === "bn" ? "৩৫০৳" : "৳350"));
    expect(isOn(s)).toBe(false);
    await waitFor(() => expect(s.getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(s);
    await waitFor(() => expect(isOn(s)).toBe(true));
    expect(call(m.PUT, 1).body).toEqual({ enabled: true, plan_id: "s", amount_minor: 35_000, duration_days: 30 });
  });

  it("reads the setting again after a lost answer", async () => {
    auto = off;
    m.PUT.mockImplementation(() => {
      auto = renewal();
      return Promise.reject(new TypeError("network"));
    });
    render();
    fireEvent.click(await toggle());
    expect(await screen.findByText(/সার্ভারে পৌঁছানো যাচ্ছে না/)).toBeTruthy();
    await waitFor(async () => expect(isOn(await toggle())).toBe(true));
  });

  it("agrees to a higher price", async () => {
    auto = renewal({ status: "needs_agreement", amount_minor: 35_000 });
    m.PUT.mockImplementation(() => ok(renewal({ amount_minor: 35_000, agreed_minor: 35_000 })));
    render();
    fireEvent.click(await screen.findByRole("button", { name: "৩৫০৳-তে চালু রাখুন" }));
    await waitFor(() => expect(screen.queryByRole("button")).toBeNull());
    expect(call(m.PUT).body).toEqual({ enabled: true, plan_id: "s", amount_minor: 35_000, duration_days: 30 });
    expect(hint(await toggle())).toBe("১৯ ফেব্রুয়ারি Standard রিনিউ হবে, ৩৫০৳ কাটবে।");
  });

  it("offers the missing money in whole taka, when top-ups are on offer", async () => {
    auto = renewal({ status: "needs_money", missing_minor: 25_050 });
    render();
    fireEvent.click(await screen.findByRole("button", { name: "২৫১৳ যোগ করুন" }));
    expect(onTopUp).toHaveBeenCalledWith(25_100);
    cleanup();
    render({ ...OFFER, methods: [] });
    expect(await screen.findByText("এখন টপআপ করা যাচ্ছে না।")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    expect(isOn(await toggle())).toBe(true);
  });

  it("agrees to the new term after it changed, not to the old one", async () => {
    auto = off;
    m.PUT.mockImplementationOnce(() => {
      auto = { ...off, duration_days: 15 };
      return fail(409, "price_changed");
    }).mockImplementation(() => ok(renewal({ duration_days: 15 })));
    render();
    const s = await toggle();
    fireEvent.click(s);
    await waitFor(() => expect(hint(s)).toContain("কেটে ১৫ দিন রিনিউ হবে।"));
    await waitFor(() => expect(s.getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(s);
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(2));
    expect(call(m.PUT, 1).body).toEqual({ enabled: true, plan_id: "s", amount_minor: 30_000, duration_days: 15 });
  });

  it.each([
    ["all of it", 25_000, null, "২৫০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।"],
    ["more", 30_000, null, "৩০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।"],
    ["a part", 10_000, 15_000, "১০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।"],
  ])("does not ask again for money that waits for approval: %s", async (_, pending_minor, rest, line) => {
    auto = renewal({ status: "needs_money", missing_minor: 25_000, pending_minor });
    render();
    expect(await screen.findByText(line)).toBeTruthy();
    if (rest === null) return expect(screen.queryByRole("button")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "১৫০৳ যোগ করুন" }));
    expect(onTopUp).toHaveBeenCalledWith(rest);
  });
});
