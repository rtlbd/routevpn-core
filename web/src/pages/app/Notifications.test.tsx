import { cleanup, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { ok, show } from "../wallet/testing";
import Notifications from "./Notifications";

const m = vi.hoisted(() => ({ GET: vi.fn() }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET } }));
afterEach(async () => {
  cleanup();
  await i18n.changeLanguage("en");
});

const day = "2027-02-19T05:00:00Z";
it.each([
  ["subscription_renewed", { invoice_number: "7", amount_minor: "30000", ends_at: "2027-03-22T05:00:00Z" }, "Standard রিনিউ হয়েছে, ৩০০৳ কেটেছে। চলবে ২২ মার্চ, ২০২৭ পর্যন্ত।", "Standard was renewed for ৳300. It runs until 22 Mar 2027."],
  ["renewal_needs_money", { missing_minor: "25000", renews_at: day }, "Standard রিনিউ হতে আরো ২৫০৳ লাগবে। ১৯ ফেব, ২০২৭ তারিখের আগে যোগ করুন।", "৳250 more is needed to renew Standard. Add it before 19 Feb 2027."],
  ["renewal_needs_money", { missing_minor: "25000", ends_at: day }, "Standard রিনিউ হতে আরো ২৫০৳ লাগবে। ১৯ ফেব, ২০২৭ তারিখের আগে যোগ করুন।", "৳250 more is needed to renew Standard. Add it before 19 Feb 2027."],
  ["renewal_needs_agreement", { amount_minor: "35000", ends_at: day }, "Standard রিনিউ হতে আপনার সম্মতি লাগবে। দাম ৩৫০৳, ওয়ালেট পাতায় দেখে নিন।", "Standard renews only if you agree. The price is ৳350. Check it on the wallet page."],
  ["renewal_needs_money", { missing_minor: "25000", pending_minor: "10000", ends_at: day }, "১০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে। Standard রিনিউ হতে আরো ১৫০৳ লাগবে। ১৯ ফেব, ২০২৭ তারিখের আগে যোগ করুন।", "Your ৳100 top-up is waiting for approval. ৳150 more is needed to renew Standard. Add it before 19 Feb 2027."],
  ["renewal_needs_money", { missing_minor: "25000", pending_minor: "30000", ends_at: day }, "৩০০৳ টপআপ অনুমোদনের অপেক্ষায় আছে। অনুমোদন হলে Standard নিজেই রিনিউ হবে।", "Your ৳300 top-up is waiting for approval. Once it is approved, Standard renews by itself."],
])("tells about the renewal: %s", async (template, data, bn, en) => {
  m.GET.mockImplementation(() => ok([{ id: "n", channel: "email", template, data: { plan_name: "Standard", currency: "BDT", ...data }, status: "sent", created_at: day, read_at: day }]));
  await i18n.changeLanguage("bn");
  show(<Notifications />);
  expect(await screen.findByText(bn)).toBeTruthy();
  await i18n.changeLanguage("en");
  expect(await screen.findByText(en)).toBeTruthy();
});
