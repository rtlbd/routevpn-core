import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { NO_PLAN, call, fail, ok, renewal, show, topup } from "../wallet/testing";
import { TopupNumbers, Topups } from "./Topups";
import { WalletPanel } from "./user/WalletPanel";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), PUT: vi.fn(), perms: new Set<string>() }));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p), profile: { id: "me" } }) }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ to, params, children }: { to: string; params?: { userId: string }; children: React.ReactNode }) => <a href={to.replace("$userId", params?.userId ?? "")}>{children}</a>,
}));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET, POST: m.POST, PUT: m.PUT } }));

const admin = (over: Record<string, unknown> = {}) => topup({ user_id: "u1", user_email: "rahim@example.com", user_card_last4: null, balance_minor: 55_000, recorded_by: null, decided_by: null, ...over });
let auto: unknown, topups: unknown[], settings: Record<string, unknown>;
const get = (path: string) => {
  if (path === "/api/v1/admin/wallet/summary") return ok({ pending_topups: 1, pending_minor: 50_000, balance_minor: 12_455_000, topped_up_today_minor: 250_000, topped_up_month_minor: 7_830_000, currency: "BDT" });
  if (path === "/api/v1/admin/wallet/topups") return ok(topups);
  if (path === "/api/v1/admin/wallet/settings") return ok(settings);
  if (path === "/api/v1/admin/users/{userID}/wallet") return ok({ balance_minor: 55_000, currency: "BDT" });
  if (path === "/api/v1/admin/users/{userID}/wallet/auto-renew") return auto === null ? fail(500, "internal_error") : ok(auto);
  if (path === "/api/v1/admin/users/{userID}/wallet/transactions")
    return ok([
      { id: 3, kind: "purchase", amount_minor: -30_000, balance_after: 0, currency: "BDT", method: null, plan_name: "Standard", invoice_id: "i2", automatic: true, created_at: "2026-12-24T06:00:00Z", description: "Standard", reference: null, actor_id: null, actor_email: null },
      { id: 2, kind: "adjustment", amount_minor: -5000, balance_after: 0, currency: "BDT", method: null, plan_name: null, invoice_id: null, created_at: "2026-12-23T06:00:00Z", description: "Adjustment: দুবার যোগ হয়েছিল", reference: null, actor_id: "a", actor_email: "support@example.com" },
      { id: 1, kind: "purchase", amount_minor: -30_000, balance_after: 0, currency: "BDT", method: null, plan_name: "Standard", invoice_id: "i", created_at: "2026-11-25T06:00:00Z", description: "Standard", reference: null, actor_id: "u1", actor_email: null },
    ]);
  return fail(404, "not_found");
};
beforeEach(async () => {
  auto = NO_PLAN;
  topups = [admin()];
  settings = { bkash_number: "01712345678", nagad_number: null, updated_at: "2026-12-20T06:00:00Z", updated_by: null };
  m.GET.mockReset().mockImplementation(get);
  m.POST.mockReset();
  m.PUT.mockReset();
  m.perms = new Set(["payments:read", "payments:write"]);
  await i18n.changeLanguage("bn");
});
afterEach(async () => {
  cleanup();
  await i18n.changeLanguage("en");
});

const review = async () => {
  fireEvent.click(await screen.findByRole("cell", { name: /9KD3XY71QA/ }));
  return screen.findByRole("dialog", { name: "টপআপ রিকোয়েস্ট" });
};

describe("top-ups for staff", () => {
  it("lists the pending ones by default, with the figures and a link to the user", async () => {
    const onStatus = vi.fn();
    show(<Topups status={undefined} onStatus={onStatus} />);
    await screen.findByRole("cell", { name: /9KD3XY71QA/ });
    expect(m.GET.mock.calls.find(([p]) => p === "/api/v1/admin/wallet/topups")![1].params.query).toMatchObject({ status: "pending" });
    expect(screen.getByRole("link", { name: "rahim@example.com" }).getAttribute("href")).toBe("/admin/users/u1");
    expect(await screen.findByText("১,২৪,৫৫০৳")).toBeTruthy();
    fireEvent.change(screen.getByLabelText("অবস্থা"), { target: { value: "any" } });
    expect(onStatus).toHaveBeenCalledWith("any");
  });

  it("asks for every status with no filter", async () => {
    show(<Topups status="any" onStatus={() => {}} />);
    await screen.findByRole("cell", { name: /9KD3XY71QA/ });
    expect(m.GET.mock.calls.find(([p]) => p === "/api/v1/admin/wallet/topups")![1].params.query).not.toHaveProperty("status");
  });

  it("approves after showing the new balance", async () => {
    m.POST.mockImplementation(() => ok(admin({ status: "approved" })));
    show(<Topups status={undefined} onStatus={() => {}} />);
    const d = await review();
    expect(d.textContent).toContain("৫৫০৳ → ১,০৫০৳");
    fireEvent.click(within(d).getByRole("button", { name: "অনুমোদন করুন" }));
    expect(await screen.findByText("৫০০৳ যোগ হয়েছে।")).toBeTruthy();
    expect(call(m.POST)).toMatchObject({ path: "/api/v1/admin/wallet/topups/{topupID}/approve", params: { path: { topupID: "t1" } } });
  });

  it("rejects with a reason, filled in for the usual case", async () => {
    m.POST.mockImplementation(() => ok(admin({ status: "rejected" })));
    show(<Topups status={undefined} onStatus={() => {}} />);
    const d = await review();
    fireEvent.click(within(d).getByRole("button", { name: "বাতিল করুন" }));
    expect(m.POST).not.toHaveBeenCalled();
    expect((within(d).getByLabelText("কারণ") as HTMLTextAreaElement).value).toBe("টাকা পাওয়া যায়নি");
    fireEvent.click(within(d).getByRole("button", { name: "বাতিল করুন" }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(1));
    expect(call(m.POST)).toMatchObject({ path: "/api/v1/admin/wallet/topups/{topupID}/reject", body: { reason: "টাকা পাওয়া যায়নি" } });
  });

  it("explains a conflict", async () => {
    topups = [admin()];
    m.POST.mockImplementation(() => fail(409, "conflict"));
    show(<Topups status={undefined} onStatus={() => {}} />);
    const d = await review();
    fireEvent.click(within(d).getByRole("button", { name: "অনুমোদন করুন" }));
    expect((await within(d).findByRole("alert")).textContent).toBe("টপআপটা আর পেন্ডিং নেই।");
  });

  it.each([
    ["without payments:write", () => (m.perms = new Set(["payments:read"])), {}],
    ["for one's own top-up", () => {}, { user_id: "me" }],
    ["for a decided one", () => {}, { status: "rejected", reject_reason: "x", decided_at: "2026-12-23T06:00:00Z" }],
  ])("only shows a top-up %s", async (_, prepare, over) => {
    prepare();
    topups = [admin(over)];
    show(<Topups status="any" onStatus={() => {}} />);
    const d = await review();
    expect(within(d).queryByRole("button", { name: "অনুমোদন করুন" })).toBeNull();
    expect(within(d).queryByRole("button", { name: "বাতিল করুন" })).toBeNull();
  });

  it("names a card account by its card", async () => {
    topups = [admin({ user_email: null, user_card_last4: "5803" })];
    show(<Topups status={undefined} onStatus={() => {}} />);
    expect(await screen.findByRole("link", { name: "কার্ড •••• 5803" })).toBeTruthy();
  });

  const numbers = async () => {
    fireEvent.click(screen.getByRole("button", { name: "টপআপ নম্বর" }));
    const d = await screen.findByRole("dialog");
    const bkash = (await within(d).findByLabelText("bKash")) as HTMLInputElement;
    const type = (label: string, value: string) => fireEvent.change(within(d).getByLabelText(label), { target: { value } });
    const save = () => within(d).getByRole("button", { name: "সেভ করুন" }) as HTMLButtonElement;
    return { d, bkash, type, save };
  };

  it("sets the numbers with the password and a code; an empty one turns the method off", async () => {
    m.PUT.mockImplementation(() => ok({}));
    show(<TopupNumbers />);
    const { d, type, save } = await numbers();
    type("bKash", "");
    type("Nagad", "01212345678");
    expect(within(d).getByText("১১ সংখ্যার মোবাইল নম্বর দিন।")).toBeTruthy();
    expect(save().disabled).toBe(true);
    type("Nagad", "+88 01812-345678");
    fireEvent.click(save());
    expect(m.PUT).not.toHaveBeenCalled();
    type("আপনার পাসওয়ার্ড", "a long passphrase");
    type("অথেনটিকেটর কোড", "123456");
    fireEvent.click(save());
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(call(m.PUT).body).toEqual({ bkash_number: null, nagad_number: "01812345678", updated_at: "2026-12-20T06:00:00Z", password: "a long passphrase", code: "123456" });
  });

  it("reads the numbers again each time, and shows none until they are here", async () => {
    show(<TopupNumbers />);
    const first = await numbers();
    expect(first.bkash.value).toBe("01712345678");
    fireEvent.keyDown(first.d, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    let answer = () => {};
    m.GET.mockImplementation(() => new Promise((r) => (answer = () => r(ok({ ...settings, bkash_number: "01999999999" })))));
    fireEvent.click(screen.getByRole("button", { name: "টপআপ নম্বর" }));
    const d = await screen.findByRole("dialog");
    expect(within(d).queryByLabelText("bKash")).toBeNull();
    answer();
    expect(((await within(d).findByLabelText("bKash")) as HTMLInputElement).value).toBe("01999999999");
  });

  it("puts a wrong password and a wrong code on their fields", async () => {
    m.PUT.mockImplementationOnce(() => fail(401, "invalid_credentials")).mockImplementation(() => fail(401, "invalid_mfa_code"));
    show(<TopupNumbers />);
    const { d, type, save } = await numbers();
    type("আপনার পাসওয়ার্ড", "wrong");
    type("অথেনটিকেটর কোড", "123456");
    fireEvent.click(save());
    expect(await within(d).findByText("পাসওয়ার্ড ভুল।")).toBeTruthy();
    expect(within(d).getByLabelText("আপনার পাসওয়ার্ড").getAttribute("aria-invalid")).toBe("true");
    fireEvent.click(save());
    expect(await within(d).findByText(/কোডটা ঠিক নয়/)).toBeTruthy();
    expect(within(d).getByLabelText("অথেনটিকেটর কোড").getAttribute("aria-invalid")).toBe("true");
    expect(within(d).queryByRole("alert")).toBeNull();
  });

  it("shows the new numbers when they were changed meanwhile", async () => {
    m.PUT.mockImplementationOnce(() => {
      settings = { ...settings, bkash_number: "01999999999", updated_at: "2026-12-24T06:00:00Z" };
      return fail(409, "conflict");
    }).mockImplementation(() => ok({}));
    show(<TopupNumbers />);
    const { d, type, save } = await numbers();
    type("Nagad", "01812345678");
    const confirm = () => (type("আপনার পাসওয়ার্ড", "a long passphrase"), type("অথেনটিকেটর কোড", "123456"), fireEvent.click(save()));
    confirm();
    expect(await within(d).findByText("এর মধ্যে নম্বর বদলানো হয়েছে। দেখে নিয়ে সেভ করুন।")).toBeTruthy();
    expect((within(d).getByLabelText("bKash") as HTMLInputElement).value).toBe("01999999999");
    expect((within(d).getByLabelText("Nagad") as HTMLInputElement).value).toBe("");
    confirm();
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(2));
    expect(call(m.PUT, 1).body).toMatchObject({ bkash_number: "01999999999", nagad_number: null, updated_at: "2026-12-24T06:00:00Z" });
  });
});

describe("a user's wallet for staff", () => {
  it("shows who acted, and the reason of a correction", async () => {
    show(<WalletPanel userId="u1" closed={false} />);
    const rows = await screen.findAllByRole("listitem");
    expect(rows[0]!.textContent).toMatch(/^অটো-রিনিউStandard · .* · সিস্টেম−৩০০৳$/);
    expect(rows[1]!.textContent).toMatch(/^সংশোধনদুবার যোগ হয়েছিল · .* · support−৫০৳$/);
    expect(rows[2]!.textContent).toMatch(/Standard · .* · গ্রাহক−৩০০৳$/);
  });

  it.each([
    ["scheduled", renewal(), /^১৯ ফেব্রুয়ারি.* · ৩০০৳$/],
    ["due now", renewal({ renews_at: "2020-01-01T00:00:00Z" }), /^আজ · ৩০০৳$/],
    ["without enough money", renewal({ status: "needs_money", missing_minor: 25_000 }), /^২৫০৳ কম আছে$/],
    ["waiting for the customer", renewal({ status: "needs_agreement", amount_minor: 35_000 }), /^গ্রাহকের সম্মতি বাকি$/],
    ["off", renewal({ enabled: false, status: "off" }), /^বন্ধ$/],
    ["of a plan that cannot renew", renewal({ status: "unavailable" }), /^রিনিউ হবে না$/],
    ["without a plan", { ...NO_PLAN, enabled: true }, /^প্ল্যান নেই$/],
    ["unread", null, /^লোড করা যায়নি।$/],
  ])("tells the automatic renewal, %s, without a way to change it", async (_, state, want) => {
    auto = state;
    show(<WalletPanel userId="u1" closed={false} />);
    const line = await screen.findByText("অটো-রিনিউ", { selector: "dt" });
    expect(line.nextElementSibling!.textContent).toMatch(want);
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(await screen.findByText("৫৫০৳")).toBeTruthy();
    expect(await screen.findAllByRole("listitem")).toHaveLength(3);
  });

  it("leaves the renewal out when it is off and there is nothing to renew", async () => {
    show(<WalletPanel userId="u1" closed={false} />);
    await screen.findAllByRole("listitem");
    expect(m.GET).toHaveBeenCalledWith("/api/v1/admin/users/{userID}/wallet/auto-renew", { params: { path: { userID: "u1" } } });
    expect(screen.queryByText("অটো-রিনিউ", { selector: "dt" })).toBeNull();
  });

  it("adds money staff received", async () => {
    m.POST.mockImplementationOnce(() => fail(409, "reference_already_used")).mockImplementation(() => ok(admin(), 201));
    show(<WalletPanel userId="u1" closed={false} />);
    fireEvent.click(await screen.findByRole("button", { name: "টাকা যোগ করুন" }));
    const d = await screen.findByRole("dialog", { name: "টাকা যোগ করুন" });
    fireEvent.change(within(d).getByLabelText("টাকার পরিমাণ"), { target: { value: "500" } });
    fireEvent.click(within(d).getByRole("button", { name: "নগদ" }));
    fireEvent.change(within(d).getByLabelText("TrxID বা রসিদ নম্বর"), { target: { value: "r-1024" } });
    expect(d.textContent).toContain("৫৫০৳ → ১,০৫০৳");
    fireEvent.click(within(d).getByRole("button", { name: "৫০০৳ যোগ করুন" }));
    expect(await within(d).findByText("এই নম্বর আগে ব্যবহার হয়েছে।")).toBeTruthy();
    fireEvent.change(within(d).getByLabelText("TrxID বা রসিদ নম্বর"), { target: { value: "R-1025" } });
    fireEvent.click(within(d).getByRole("button", { name: "৫০০৳ যোগ করুন" }));
    expect(await screen.findByText("৫০০৳ যোগ হয়েছে।")).toBeTruthy();
    expect(call(m.POST, 1)).toMatchObject({ path: "/api/v1/admin/users/{userID}/wallet/topups", body: { method: "cash", amount_minor: 50_000, reference: "R-1025" } });
    expect(call(m.POST, 1).key).not.toBe(call(m.POST, 0).key);
  });

  it("corrects the balance, never below zero", async () => {
    m.POST.mockImplementation(() => ok({}, 201));
    show(<WalletPanel userId="u1" closed={false} />);
    fireEvent.click(await screen.findByRole("button", { name: "সংশোধন" }));
    const d = await screen.findByRole("dialog", { name: "ব্যালেন্স সংশোধন" });
    const amount = within(d).getByLabelText("টাকার পরিমাণ");
    const save = within(d).getByRole("button", { name: "সেভ করুন" }) as HTMLButtonElement;
    fireEvent.change(within(d).getByLabelText("কারণ"), { target: { value: "ভুল" } });
    fireEvent.change(amount, { target: { value: "551" } });
    expect(within(d).getByText("ব্যালেন্সে এত টাকা নেই।")).toBeTruthy();
    expect(save.disabled).toBe(true);
    fireEvent.change(amount, { target: { value: "50.25" } });
    fireEvent.click(save);
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(1));
    expect(call(m.POST)).toMatchObject({ path: "/api/v1/admin/users/{userID}/wallet/adjust", body: { amount_minor: -5025, reason: "ভুল" } });
  });

  it("keeps the key of a correction without an answer, also from a reopened dialog", async () => {
    m.POST.mockImplementationOnce(() => Promise.reject(new TypeError("network"))).mockImplementation(() => ok({}, 201));
    show(<WalletPanel userId="u1" closed={false} />);
    const line = "হয়তো সেভ হয়ে গেছে। আবার চেষ্টার আগে তালিকা দেখুন।";
    const correct = async () => {
      fireEvent.click(await screen.findByRole("button", { name: "সংশোধন" }));
      const d = await screen.findByRole("dialog", { name: "ব্যালেন্স সংশোধন" });
      fireEvent.change(within(d).getByLabelText("টাকার পরিমাণ"), { target: { value: "50" } });
      fireEvent.change(within(d).getByLabelText("কারণ"), { target: { value: "ভুল" } });
      return d;
    };
    const ledgerReads = () => m.GET.mock.calls.filter(([p]) => p === "/api/v1/admin/users/{userID}/wallet/transactions").length;
    let d = await correct();
    expect(within(d).queryByText(line)).toBeNull();
    const reads = ledgerReads();
    fireEvent.click(within(d).getByRole("button", { name: "সেভ করুন" }));
    expect((await within(d).findByRole("alert")).textContent).toBe(line);
    await waitFor(() => expect(ledgerReads()).toBeGreaterThan(reads));
    fireEvent.keyDown(d, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    d = await correct();
    expect(within(d).getByText(line)).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "সেভ করুন" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(call(m.POST, 1)).toEqual(call(m.POST, 0));
    // The outcome is known now: the same correction once more is a new one.
    d = await correct();
    expect(within(d).queryByText(line)).toBeNull();
    fireEvent.click(within(d).getByRole("button", { name: "সেভ করুন" }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(3));
    expect(call(m.POST, 2).key).not.toBe(call(m.POST, 0).key);
  });

  it.each([
    ["for one's own or a deleted account", true, ["payments:read", "payments:write"]],
    ["without payments:write", false, ["payments:read"]],
  ])("changes nothing %s", async (_, closed, perms) => {
    m.perms = new Set(perms);
    show(<WalletPanel userId="u1" closed={closed} />);
    expect(await screen.findByText("৫৫০৳")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "টাকা যোগ করুন" })).toBeNull();
    expect(screen.queryByRole("button", { name: "সংশোধন" })).toBeNull();
  });
});
