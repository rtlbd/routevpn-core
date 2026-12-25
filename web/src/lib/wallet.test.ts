import { describe, expect, it } from "vitest";
import { ApiError } from "@/api/client";
import { RequestKey, isRepeated, latinDigits, mobileNumber, planPrice, recentRejected, showMobile, takaDecimalInput, takaInput, topupFor, trxId, validMobile, validTrxId } from "./wallet";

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
  type Answer = { data?: { id: number }; error?: unknown; response: Response };
  const ok = (replayed = false): Answer => ({ data: { id: 1 }, response: new Response(null, { status: 200, headers: replayed ? { "Idempotent-Replayed": "true" } : {} }) });
  const err = (status: number, code: string, headers: Record<string, string> = {}): Answer => ({ error: { error: { code, message: code } }, response: new Response(null, { status, headers }) });
  /** Sends and returns the key it was sent with; `null` is no answer. */
  const send = async (k: RequestKey, answer: Answer | null, body: unknown = { a: 1 }) => {
    let key = "";
    let code = "";
    const sent = await k
      .send(body, (h) => {
        key = h["Idempotency-Key"];
        return answer ? Promise.resolve(answer) : Promise.reject(new TypeError("offline"));
      })
      .catch((e: unknown) => void (code = e instanceof ApiError ? e.code : "?"));
    return { key, code, sent };
  };
  it("keeps the key while the outcome is unknown, also after closing", async () => {
    const k = new RequestKey();
    const { key, code } = await send(k, null);
    expect(code).toBe("network_error");
    expect(k.unsure).toBe(true);
    // Being refused at the door, or a first try that still runs, says nothing about it.
    for (const a of [err(503, "service_unavailable"), err(429, "rate_limited"), err(401, "unauthenticated"), err(409, "conflict", { "Retry-After": "1" })]) {
      expect((await send(k, a)).key).toBe(key);
      expect(k.unsure).toBe(true);
      k.closed();
    }
    expect((await send(k, ok())).key).toBe(key);
    expect(k.unsure).toBe(false);
    expect((await send(k, ok())).key).not.toBe(key);
  });
  it("resolves when the earlier try was carried out", async () => {
    const k = new RequestKey();
    const { key } = await send(k, null);
    const again = await send(k, err(409, "already_done"));
    expect(again).toMatchObject({ key, sent: { repeated: true } });
    expect(isRepeated(again.sent)).toBe(true);
    expect((again.sent as { data?: unknown }).data).toBeUndefined();
    const next = await send(k, null);
    expect(next.key).not.toBe(key);
    expect(await send(k, ok(true))).toMatchObject({ key: next.key, sent: { data: { id: 1 }, repeated: true } });
    expect((await send(k, ok())).sent).toMatchObject({ repeated: false });
  });
  it("takes a new key for another request and after a refusal", async () => {
    const k = new RequestKey();
    const first = await send(k, null);
    const other = await send(k, err(409, "insufficient_balance"), { a: 2 });
    expect(other).toMatchObject({ code: "insufficient_balance" });
    expect(other.key).not.toBe(first.key);
    expect(k.unsure).toBe(false);
    const third = await send(k, null, { a: 2 });
    expect(third.key).not.toBe(other.key);
    // A refusal that was stored for the first try is its answer.
    expect((await send(k, err(409, "conflict", { "Idempotent-Replayed": "true" }), { a: 2 })).key).toBe(third.key);
    expect((await send(k, null, { a: 2 })).key).not.toBe(third.key);
  });
  it("is not changed by the answer to a request that another one replaced", async () => {
    const k = new RequestKey();
    let answer: (a: Answer) => void = () => {};
    const first = k.send({ a: 1 }, () => new Promise<Answer>((r) => (answer = r)));
    const second = await send(k, null, { a: 2 });
    answer(ok());
    await first;
    expect(k.unsure).toBe(true);
    expect((await send(k, ok(), { a: 2 })).key).toBe(second.key);
  });
  it("forgets a refused conflict when the form closes, not a running request", async () => {
    const k = new RequestKey();
    let answer: (a: Answer) => void = () => {};
    let running = "";
    const first = k.send({ a: 1 }, (h) => ((running = h["Idempotency-Key"]), new Promise<Answer>((r) => (answer = r))));
    k.closed();
    expect((await send(k, null)).key).toBe(running);
    answer(ok());
    await first;
    const other = new RequestKey();
    const { key } = await send(other, err(409, "conflict"));
    other.closed();
    expect((await send(other, ok())).key).not.toBe(key);
  });
});
