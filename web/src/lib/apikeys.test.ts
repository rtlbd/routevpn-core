import { describe, expect, it } from "vitest";
import { newKeyBody, plainIP, usedPercent, type NewKeyForm } from "./apikeys";
import { toMajor, toMinor } from "./format";
import { validateResellerApiSearch } from "./search";

const FORM: NewKeyForm = { name: " Website ", cards: true, customers: false, limit: "2000", ips: "", password: " spaces kept ", code: "" };

describe("newKeyBody", () => {
  it("sends the permissions, the limit in minor units and the password as typed", () => {
    expect(newKeyBody(FORM, "BDT")).toEqual({ name: "Website", scopes: ["cards"], daily_limit_minor: 200000, password: " spaces kept " });
    expect(newKeyBody({ ...FORM, customers: true, code: " 123456 " }, "BDT")).toMatchObject({ scopes: ["cards", "customers"], code: "123456" });
  });
  it("leaves the limit out for a key that only reads", () => {
    expect(newKeyBody({ ...FORM, cards: false }, "BDT")).toEqual({ name: "Website", password: " spaces kept " });
  });
  it("splits addresses on commas, spaces and lines", () => {
    expect(newKeyBody({ ...FORM, ips: " 203.0.113.7, 198.51.100.0/24\n2001:db8::1 " }, "BDT").allowed_ips).toEqual(["203.0.113.7", "198.51.100.0/24", "2001:db8::1"]);
  });
});

it("shows one address without its prefix length", () => {
  expect(["203.0.113.7/32", "2001:db8::1/128", "203.0.113.0/24", "2001:db8::/32"].map(plainIP)).toEqual(["203.0.113.7", "2001:db8::1", "203.0.113.0/24", "2001:db8::/32"]);
});
it("keeps the bar within its box", () => expect([usedPercent(50, 200), usedPercent(300, 200), usedPercent(5, 0)]).toEqual([25, 100, 0]));
it("turns minor units into form text and back", () => {
  expect([toMajor(200000, "BDT"), toMajor(1250, "BDT"), toMajor(500, "JPY")]).toEqual(["2000", "12.5", "500"]);
  expect(toMinor(toMajor(1999, "BDT"), "BDT")).toBe(1999);
});
it("reads the page's address forgivingly", () => {
  expect(validateResellerApiSearch({})).toEqual({ tab: undefined, page: undefined });
  expect(validateResellerApiSearch({ tab: "docs", page: "sell" })).toEqual({ tab: "docs", page: "sell" });
  expect(validateResellerApiSearch({ tab: "docs", page: "nope" })).toEqual({ tab: "docs", page: undefined });
  expect(validateResellerApiSearch({ tab: "x", page: "sell" })).toEqual({ tab: undefined, page: undefined });
});
