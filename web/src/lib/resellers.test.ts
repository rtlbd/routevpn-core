import { describe, expect, it } from "vitest";
import {
  accountSearchPrefix,
  createResellerBody,
  currencyOptions,
  hasDeposit,
  margin,
  pickable,
  priceSourceKey,
  priceSourceTone,
  type NewResellerForm,
} from "./resellers";

const FORM: NewResellerForm = {
  who: "new",
  name: " Karim Uddin ",
  email: " karim.shop@example.com ",
  password: " correct horse battery ",
  userId: "0f8fad5b-d9cb-469f-a165-70867728950e",
  shop: " Karim Telecom ",
  currency: "BDT",
  deposit: "",
  reason: "",
};

describe("price source", () => {
  it("marks only the reseller's own price", () => {
    expect(priceSourceTone("custom")).toBe("info");
    expect(priceSourceTone("default")).toBe("neutral");
    expect(priceSourceTone("retail")).toBe("warn");
  });
  it("has a translation key per source", () => {
    expect(priceSourceKey("custom")).toBe("resellerPrice.custom");
    expect(priceSourceKey("default")).toBe("resellerPrice.default");
    expect(priceSourceKey("retail")).toBe("resellerPrice.retail");
  });
});

describe("margin", () => {
  it("is retail less wholesale", () => {
    expect(margin({ wholesale_minor: 25000, retail_minor: 30000 })).toBe(5000);
    expect(margin({ wholesale_minor: 30000, retail_minor: 30000 })).toBe(0);
    // A wholesale above the suggested retail is a loss, shown as such.
    expect(margin({ wholesale_minor: 31000, retail_minor: 30000 })).toBe(-1000);
  });
  it("is unknown without a suggested retail price", () => {
    expect(margin({ wholesale_minor: 25000, retail_minor: null })).toBeNull();
  });
});

describe("currencyOptions", () => {
  it("collects the plans' currencies with the home currency, sorted and unique", () => {
    const plans = [
      { prices: [{ currency: "USD", amount_minor: 500 }], reseller_prices: [] },
      { prices: [{ currency: "BDT", amount_minor: 30000 }], reseller_prices: [{ currency: "EUR", wholesale_minor: 400, retail_minor: null }] },
    ];
    expect(currencyOptions(plans)).toEqual(["BDT", "EUR", "USD"]);
  });
  it("keeps a chosen currency and drops malformed ones", () => {
    expect(currencyOptions(undefined, "INR", undefined, "usd", "")).toEqual(["BDT", "INR"]);
  });
});

describe("account search", () => {
  it("starts at two characters, lower-cased and trimmed", () => {
    expect(accountSearchPrefix("k")).toBeUndefined();
    expect(accountSearchPrefix("  k ")).toBeUndefined();
    expect(accountSearchPrefix(" Ka ")).toBe("ka");
    expect(accountSearchPrefix("x".repeat(400))).toHaveLength(320);
  });
  it("offers only active accounts", () => {
    expect(pickable({ status: "active" })).toBe(true);
    expect(pickable({ status: "suspended" })).toBe(false);
    expect(pickable({ status: "pending_verification" })).toBe(false);
    expect(pickable({ status: "deleted" })).toBe(false);
  });
});

describe("createResellerBody", () => {
  it("creates a new account, trimming everything but the password", () => {
    expect(createResellerBody(FORM)).toEqual({
      account: { email: "karim.shop@example.com", password: " correct horse battery ", name: "Karim Uddin" },
      name: "Karim Telecom",
      currency: "BDT",
    });
  });
  it("leaves out an empty display name", () => {
    expect(createResellerBody({ ...FORM, name: "  " })).toEqual({
      account: { email: "karim.shop@example.com", password: " correct horse battery " },
      name: "Karim Telecom",
      currency: "BDT",
    });
  });
  it("uses an existing account by id, never with account fields", () => {
    const body = createResellerBody({ ...FORM, who: "existing" });
    expect(body).toEqual({ user_id: FORM.userId, name: "Karim Telecom", currency: "BDT" });
    expect(body).not.toHaveProperty("account");
  });
  it("adds an opening deposit in minor units with its reason", () => {
    expect(createResellerBody({ ...FORM, who: "existing", deposit: "5000", reason: " BK-7Q2M9X " })).toEqual({
      user_id: FORM.userId,
      name: "Karim Telecom",
      currency: "BDT",
      deposit: { amount_minor: 500000, reason: "BK-7Q2M9X" },
    });
    expect(createResellerBody({ ...FORM, currency: "JPY", deposit: "1200", reason: "cash" }).deposit).toEqual({ amount_minor: 1200, reason: "cash" });
  });
  it("leaves out an empty or zero deposit", () => {
    expect(createResellerBody({ ...FORM, deposit: "0", reason: "x" })).not.toHaveProperty("deposit");
    expect(createResellerBody({ ...FORM, deposit: " ", reason: "x" })).not.toHaveProperty("deposit");
    expect(hasDeposit({ deposit: "0.001", currency: "BDT" })).toBe(false);
    expect(hasDeposit({ deposit: "0.01", currency: "BDT" })).toBe(true);
    expect(hasDeposit({ deposit: "10", currency: "" })).toBe(false);
  });
});
