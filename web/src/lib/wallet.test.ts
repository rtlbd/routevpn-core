import { describe, expect, it } from "vitest";
import { ApiError } from "@/api/client";
import { RequestKey, latinDigits, mobileNumber, planPrice, recentRejected, showMobile, takaDecimalInput, takaInput, topupFor, trxId, validMobile, validTrxId } from "./wallet";

const LIMITS = { min_minor: 1000, max_minor: 1_000_000 };

describe("what is typed", () => {
  it("accepts Bangla digits", () => {
    expect(latinDigits("০১২৩৪৫৬৭৮৯")).toBe("0123456789");
    expect(takaInput("৫০০")).toBe("500");
  });
  it("keeps whole taka", () => {
    expect(takaInput("1,000 tk")).toBe("1000");
    expect(takaInput("007")).toBe("7");
    expect(takaInput("0")).toBe("0");
    expect(takaInput("abc")).toBe("");
  });
  it("keeps at most two decimals for a correction", () => {
    expect(takaDecimalInput("12.345")).toBe("12.34");
    expect(takaDecimalInput("১২.৫")).toBe("12.5");
    expect(takaDecimalInput("1.2.3")).toBe("1.23");
    expect(takaDecimalInput("-50")).toBe("50");
  });
  it("normalises a TrxID as the API does", () => {
    expect(trxId(" 9kd3 xy71qa ")).toBe("9KD3XY71QA");
    expect(validTrxId("9kd3 xy71qa")).toBe(true);
    expect(validTrxId("72QF0")).toBe(false);
    expect(validTrxId("9KD3-XY71")).toBe(false);
  });
  it("reads a mobile number in its usual forms", () => {
    for (const s of ["01712345678", "01712-345678", "+88 01712 345678", "8801712345678", "০১৭১২৩৪৫৬৭৮"]) expect(mobileNumber(s)).toBe("01712345678");
    expect(validMobile("01212345678")).toBe(false);
    expect(validMobile("0171234567")).toBe(false);
    expect(showMobile("01712345678")).toBe("01712-345678");
  });
});

describe("topupFor", () => {
  it("rounds up to whole taka and keeps the limits", () => {
    expect(topupFor(15_000, LIMITS)).toBe(15_000);
    expect(topupFor(15_001, LIMITS)).toBe(15_100);
    expect(topupFor(250, LIMITS)).toBe(1000);
    expect(topupFor(2_000_000, LIMITS)).toBe(1_000_000);
  });
});

describe("planPrice", () => {
  const plan = { id: "p", prices: [{ currency: "USD", amount_minor: 300 }, { currency: "BDT", amount_minor: 30_000 }] };
  it("is the plan's price in taka", () => {
    expect(planPrice(plan, [])).toEqual({ minor: 30_000 });
    expect(planPrice({ id: "p", prices: [{ currency: "USD", amount_minor: 300 }] }, [])).toBeNull();
  });
  it("is the customer's own price where there is one", () => {
    expect(planPrice(plan, [{ plan_id: "p", currency: "BDT", amount_minor: 25_000 }])).toEqual({ minor: 25_000, list: 30_000 });
    expect(planPrice(plan, [{ plan_id: "q", currency: "BDT", amount_minor: 1 }, { plan_id: "p", currency: "USD", amount_minor: 1 }])).toEqual({ minor: 30_000 });
    expect(planPrice({ id: "p", prices: [] }, [{ plan_id: "p", currency: "BDT", amount_minor: 25_000 }])).toEqual({ minor: 25_000 });
  });
});

describe("recentRejected", () => {
  const now = Date.parse("2026-12-24T00:00:00Z");
  it("is news for seven days", () => {
    const at = (decided_at: string | null) => recentRejected({ decided_at }, now);
    expect(at("2026-12-18T00:00:00Z")).toBeTruthy();
    expect(at("2026-12-16T00:00:00Z")).toBeUndefined();
    expect(at(null)).toBeUndefined();
    expect(recentRejected(undefined, now)).toBeUndefined();
  });
});

describe("RequestKey", () => {
  const err = (status: number, code: string) => new ApiError(status, status ? { error: { code, message: code } } : undefined);
  const key = (k: RequestKey, body: unknown = { a: 1 }) => k.header(body)["Idempotency-Key"];
  it("keeps the key while the outcome is unknown, also after closing", () => {
    const k = new RequestKey();
    const first = key(k);
    expect(k.unsure).toBe(true);
    k.failed(err(0, ""));
    expect(k.unsure).toBe(true);
    expect(key(k)).toBe(first);
    k.failed(err(503, "service_unavailable"));
    expect(key(k)).toBe(first);
    k.failed(err(409, "conflict"));
    k.closed();
    expect(key(k)).toBe(first);
  });
  it("takes a new key for another request, after a refusal and after success", () => {
    const k = new RequestKey();
    const first = key(k);
    expect(key(k, { a: 2 })).not.toBe(first);
    const second = key(k);
    k.failed(err(409, "insufficient_balance"));
    expect(k.unsure).toBe(false);
    const third = key(k);
    expect(third).not.toBe(second);
    k.done();
    expect(key(k)).not.toBe(third);
  });
  it("forgets a refused conflict when the form closes, not a running request", () => {
    const k = new RequestKey();
    const first = key(k);
    k.closed();
    expect(key(k)).toBe(first);
    const other = new RequestKey();
    const a = key(other);
    other.failed(err(409, "conflict"));
    other.closed();
    expect(key(other)).not.toBe(a);
  });
});
