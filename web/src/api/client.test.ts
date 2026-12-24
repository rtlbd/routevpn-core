import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, idem, randomUUID, refreshAccess, retryQuery, retryQueryDelay, session } from "./client";

const UUID_V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("randomUUID", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("uses crypto.randomUUID where it exists", () => {
    expect(randomUUID()).toMatch(UUID_V4);
    expect(idem()["Idempotency-Key"]).toMatch(UUID_V4);
  });

  it("works without crypto.randomUUID, as over plain HTTP by another name than localhost", () => {
    const { getRandomValues } = crypto;
    vi.stubGlobal("crypto", { getRandomValues: getRandomValues.bind(crypto) });
    const a = randomUUID();
    expect(a).toMatch(UUID_V4);
    expect(randomUUID()).not.toBe(a);
    expect(idem()["Idempotency-Key"]).toMatch(UUID_V4);
  });
});

describe("retryQuery", () => {
  const limited = (after: string | null) => new ApiError(429, { error: { code: "rate_limited", message: "", request_id: "" } }, after);

  it("reads again after the edge's limit, as late as it asks", () => {
    expect(retryQuery(0, limited("1"))).toBe(true);
    expect(retryQuery(1, limited("1"))).toBe(true);
    expect(retryQuery(2, limited("1"))).toBe(false);
    for (let i = 0; i < 20; i++) {
      const ms = retryQueryDelay(0, limited("1"));
      expect(ms).toBeGreaterThanOrEqual(1000);
      expect(ms).toBeLessThan(2000);
    }
  });

  it("shows a limit that lasts, or that does not say how long", () => {
    for (const after of ["6", "900", "0", "-1", "soon", null]) expect(retryQuery(0, limited(after))).toBe(false);
  });

  it("keeps the rules for other errors", () => {
    for (const status of [0, 500, 503]) expect(retryQuery(0, new ApiError(status, undefined))).toBe(true);
    expect(retryQuery(0, new Error("bug"))).toBe(true);
    for (const status of [400, 401, 403, 404, 409, 422]) expect(retryQuery(0, new ApiError(status, undefined))).toBe(false);
    expect(retryQuery(2, new ApiError(503, undefined))).toBe(false);
    expect([0, 1].map((n) => retryQueryDelay(n, new ApiError(503, undefined)))).toEqual([1000, 2000]);
  });
});

describe("refreshAccess", () => {
  const limited = (after: string) => new Response("{}", { status: 429, headers: { "Retry-After": after } });
  const tokens = () => new Response(JSON.stringify({ data: { access_token: "new", access_token_expires_at: "2100-01-01T00:00:00Z" } }), { status: 200 });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    session.clear();
  });

  it("waits when the edge takes no more requests, and keeps the session", async () => {
    vi.useFakeTimers();
    const fetch = vi.fn().mockResolvedValueOnce(limited("1")).mockResolvedValueOnce(tokens());
    vi.stubGlobal("fetch", fetch);
    const ok = refreshAccess();
    await vi.advanceTimersByTimeAsync(900);
    expect(fetch).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1200);
    expect(await ok).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("does not sign out when the limit lasts", async () => {
    session.set("old", "2100-01-01T00:00:00Z");
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(limited("60")));
    expect(await refreshAccess()).toBe(true);
    expect(session.has()).toBe(true);
    expect(session.mayResume()).toBe(true);
  });

  it("signs out when the refresh is refused", async () => {
    session.set("old", "2100-01-01T00:00:00Z");
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("{}", { status: 401 })));
    expect(await refreshAccess()).toBe(false);
    expect(session.has()).toBe(false);
  });
});
