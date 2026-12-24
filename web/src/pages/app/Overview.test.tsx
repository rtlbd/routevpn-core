import { cleanup, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { fail, ok, renewal, show } from "../wallet/testing";
import Overview from "./Overview";

const m = vi.hoisted(() => ({ GET: vi.fn() }));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ profile: { kind: "email", email_verified: true, display_name: "Rahim" } }) }));
vi.mock("./UsageChart", () => ({ UsageChart: () => null }));
vi.mock("@tanstack/react-router", () => ({ Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a> }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET } }));

const AUTO = "/api/v1/wallet/auto-renew";
let auto: () => Promise<unknown>, sub: Record<string, unknown>;
const inDays = (n: number) => new Date(Date.now() + n * 86_400_000 - 60_000).toISOString();

beforeEach(async () => {
  sub = { id: "x", plan: { id: "s", name: "Standard" }, status: "active", ends_at: inDays(3), devices_used: 1, device_limit: 3, cancel_at_period_end: false };
  m.GET.mockReset().mockImplementation((path: string) => {
    if (path === AUTO) return auto();
    if (path === "/api/v1/subscriptions/current") return ok(sub);
    if (path === "/api/v1/usage") return ok({ current_term: null, daily: [] });
    return ok([]);
  });
  await i18n.changeLanguage("bn");
});
afterEach(async () => {
  cleanup();
  await i18n.changeLanguage("en");
});

const WARNING = /আপনার প্ল্যান ৩ দিন পর .* শেষ হবে।/;
const ready = () => screen.findByText("Standard");

describe("a plan that ends soon", () => {
  it.each([
    ["off", () => ok(renewal({ enabled: false, status: "off" })), "/app/plans", "নবায়ন করুন"],
    ["not possible", () => ok(renewal({ status: "unavailable" })), "/app/plans", "নবায়ন করুন"],
    ["unread", () => fail(500, "internal_error"), "/app/plans", "নবায়ন করুন"],
    ["short of money", () => ok(renewal({ status: "needs_money", missing_minor: 25_000 })), "/app/billing", "টাকা যোগ করুন"],
    ["short beside a top-up", () => ok(renewal({ status: "needs_money", missing_minor: 35_000, pending_minor: 10_000 })), "/app/billing", "টাকা যোগ করুন"],
    ["not agreed", () => ok(renewal({ status: "needs_agreement", amount_minor: 35_000 })), "/app/billing", "দেখে নিন"],
  ])("warns when the renewal is %s", async (state, answer, href, link) => {
    auto = answer;
    show(<Overview />);
    const warning = await screen.findByText(WARNING);
    expect(screen.getByRole("link", { name: link }).getAttribute("href")).toBe(href);
    expect(warning.textContent!.includes("রিনিউ হতে আরো ২৫০৳ লাগবে।")).toBe(state.startsWith("short"));
    expect(warning.textContent!.includes("১০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।")).toBe(state === "short beside a top-up");
    expect(warning.textContent!.includes("রিনিউ চালু রাখতে আপনার সম্মতি লাগবে।")).toBe(state === "not agreed");
  });

  it("asks for nothing when the money waits for approval", async () => {
    auto = () => ok(renewal({ status: "needs_money", missing_minor: 25_000, pending_minor: 25_000 }));
    show(<Overview />);
    const warning = await screen.findByText(WARNING);
    expect(warning.textContent).toContain("২৫০৳ টপআপ অনুমোদনের অপেক্ষায় আছে।");
    expect(warning.textContent).not.toContain("লাগবে");
    expect(warning.querySelector("a")).toBeNull();
  });

  it("does not warn when it renews by itself, nor before that is known", async () => {
    let answer = () => {};
    auto = () => new Promise((r) => (answer = () => void ok(renewal()).then(r)));
    show(<Overview />);
    await ready();
    await waitFor(() => expect(m.GET).toHaveBeenCalledWith(AUTO));
    expect(screen.queryByText(WARNING)).toBeNull();
    answer();
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByText(WARNING)).toBeNull();
  });

  it.each([
    ["with weeks left", { ends_at: inDays(20) }],
    ["set to end", { cancel_at_period_end: true }],
  ])("neither warns nor asks for a plan %s", async (_, over) => {
    Object.assign(sub, over);
    show(<Overview />);
    await ready();
    expect(m.GET).not.toHaveBeenCalledWith(AUTO);
    expect(screen.queryByRole("link", { name: "নবায়ন করুন" })).toBeNull();
  });
});
