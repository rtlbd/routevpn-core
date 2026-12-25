import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  activePreset,
  currencyParam,
  enumParam,
  hasResellerFilters,
  presetSearch,
  resellersQuery,
  omitDefault,
  textParam,
  useDebouncedParam,
  uuidParam,
  validateAppInfoSearch,
  validateAuditSearch,
  validateNodesSearch,
  validatePaymentsSearch,
  validatePeersSearch,
  validateResellersSearch,
  validateSessionsSearch,
  validateSubscriptionsSearch,
  validateUsersSearch,
} from "./search";

const ID = "0f8fad5b-d9cb-469f-a165-70867728950e";

describe("textParam", () => {
  it.each([
    ["  ann@ ", 10, "ann@"],
    ["", 10, undefined],
    ["   ", 10, undefined],
    ["abcdefghij-more", 10, "abcdefghij"],
    ["abc    def", 5, "abc"],
    [123, 10, "123"],
    [true, 10, "true"],
    [Number.NaN, 10, undefined],
    [null, 10, undefined],
    [undefined, 10, undefined],
    [{ a: 1 }, 10, undefined],
    [["a"], 10, undefined],
  ])("%j (max %i) → %j", (raw, max, want) => {
    expect(textParam(raw, max)).toBe(want);
  });
});

describe("enumParam", () => {
  const allowed = ["a", "b"] as const;
  it("accepts only listed strings", () => {
    expect(enumParam("a", allowed)).toBe("a");
    expect(enumParam("c", allowed)).toBeUndefined();
    expect(enumParam("A", allowed)).toBeUndefined();
    expect(enumParam(1, allowed)).toBeUndefined();
    expect(enumParam(["a"], allowed)).toBeUndefined();
    expect(enumParam(undefined, allowed)).toBeUndefined();
  });
});

describe("uuidParam", () => {
  it("accepts a UUID, trimmed and lower-cased", () => {
    expect(uuidParam(ID)).toBe(ID);
    expect(uuidParam(` ${ID.toUpperCase()} `)).toBe(ID);
  });
  it("rejects anything else", () => {
    expect(uuidParam("0f8fad5b")).toBeUndefined();
    expect(uuidParam(`${ID}x`)).toBeUndefined();
    expect(uuidParam(42)).toBeUndefined();
  });
});

describe("omitDefault", () => {
  it("drops the default only", () => {
    expect(omitDefault("live", "live")).toBeUndefined();
    expect(omitDefault("all", "live")).toBe("all");
    expect(omitDefault(undefined, "live")).toBeUndefined();
  });
});

describe("route validators", () => {
  it("never throw and fall back to defaults", () => {
    const junk = { q: { x: 1 }, status: "nope", health: 7, state: null, node: "x", user: [], tab: "other", action: false, target: "" };
    expect(validateUsersSearch(junk)).toEqual({ q: undefined, status: undefined });
    expect(validateNodesSearch(junk)).toEqual({ health: undefined, state: undefined, gone: undefined });
    expect(validatePeersSearch(junk)).toEqual({ status: undefined, node: undefined, user: undefined, scope: undefined });
    expect(validateSessionsSearch(junk)).toEqual({ status: undefined, node: undefined, q: undefined });
    expect(validateSubscriptionsSearch(junk)).toEqual({ status: undefined });
    expect(validatePaymentsSearch(junk)).toEqual({ status: undefined, tab: undefined });
    expect(validateAuditSearch(junk)).toEqual({ action: "false", target: undefined });
    expect(validateUsersSearch({})).toEqual({ q: undefined, status: undefined });
  });

  it("keep valid values", () => {
    expect(validateUsersSearch({ q: " Ann ", status: "suspended" })).toEqual({ q: "Ann", status: "suspended" });
    expect(validateNodesSearch({ health: "unhealthy", state: "draining" })).toEqual({ health: "unhealthy", state: "draining", gone: undefined });
    expect(validateNodesSearch({ gone: true }).gone).toBe(true);
    expect(validateNodesSearch({ gone: "true" }).gone).toBe(true);
    expect(validateNodesSearch({ gone: false }).gone).toBeUndefined();
    expect(validateNodesSearch({ gone: "yes" }).gone).toBeUndefined();
    expect(validatePeersSearch({ status: "all", node: ID, user: "0f8f" })).toEqual({ status: "all", node: ID, user: "0f8f", scope: undefined });
    expect(validateSessionsSearch({ status: "all", node: ID, q: " rahim@ " })).toEqual({ status: "all", node: ID, q: "rahim@" });
    expect(validateSubscriptionsSearch({ status: "expired" })).toEqual({ status: "expired" });
    expect(validateSubscriptionsSearch({ status: "any" })).toEqual({ status: "any" });
    expect(validatePaymentsSearch({ status: "review", tab: "invoices" })).toEqual({ status: "review", tab: "invoices" });
    expect(validateAuditSearch({ action: "auth.login_failed", target: ID })).toEqual({ action: "auth.login_failed", target: ID });
  });

  it("omit default values so URLs stay clean", () => {
    expect(validatePeersSearch({ status: "live" }).status).toBeUndefined();
    expect(validateSessionsSearch({ status: "open" }).status).toBeUndefined();
    expect(validateSubscriptionsSearch({ status: "active" }).status).toBeUndefined();
    expect(validatePaymentsSearch({ tab: "topups", status: "pending" })).toEqual({ status: undefined, tab: undefined });
    expect(validateUsersSearch({ q: "  ", status: "" })).toEqual({ q: undefined, status: undefined });
  });

  it("round-trip the peer scope, dropping an unknown one", () => {
    for (const scope of ["session", "fleet"] as const) {
      const once = validatePeersSearch({ node: ID, scope });
      expect(once).toEqual({ status: undefined, node: ID, user: undefined, scope });
      expect(validatePeersSearch(once)).toEqual(once);
    }
    expect(validatePeersSearch({ scope: "Fleet" }).scope).toBeUndefined();
    expect(validatePeersSearch({ scope: "" }).scope).toBeUndefined();
  });

  it("cap free text at the API limits", () => {
    expect(validateUsersSearch({ q: "a".repeat(400) }).q).toHaveLength(320);
    expect(validateAuditSearch({ action: "a".repeat(150), target: "b".repeat(250) })).toEqual({ action: "a".repeat(100), target: "b".repeat(200) });
    expect(validatePeersSearch({ user: "c".repeat(100) }).user).toHaveLength(64);
  });

  it("drop unknown keys", () => {
    expect(Object.keys(validateUsersSearch({ q: "a", evil: "<script>" }))).toEqual(["q", "status"]);
  });
});

describe("payments search", () => {
  it("opens the top-ups, and the payments for a payment status without a tab", () => {
    expect(validatePaymentsSearch({}).tab).toBeUndefined();
    expect(validatePaymentsSearch({ status: "review" })).toEqual({ status: "review", tab: "payments" });
    expect(validatePaymentsSearch({ status: "pending" })).toEqual({ status: "pending", tab: "payments" });
    expect(validatePaymentsSearch({ tab: "payments" })).toEqual({ status: undefined, tab: "payments" });
    expect(validatePaymentsSearch({ tab: "invoices" }).tab).toBe("invoices");
  });
  it("keeps only the statuses of the tab, and is stable", () => {
    expect(validatePaymentsSearch({ tab: "topups", status: "review" })).toEqual({ status: undefined, tab: undefined });
    expect(validatePaymentsSearch({ tab: "payments", status: "approved" })).toEqual({ status: undefined, tab: "payments" });
    for (const raw of [{ status: "review" }, { tab: "topups", status: "approved" }, { status: "any" }, { tab: "invoices" }, { tab: "payments", status: "pending" }]) {
      const once = validatePaymentsSearch(raw);
      expect(validatePaymentsSearch(once)).toEqual(once);
    }
  });
});

describe("app info search", () => {
  it("keeps a known tab and falls back to the links", () => {
    expect(validateAppInfoSearch({ tab: "login" })).toEqual({ tab: "login" });
    expect(validateAppInfoSearch({ tab: "home" })).toEqual({ tab: "home" });
    expect(validateAppInfoSearch({ tab: "pages", page: "terms" })).toEqual({ tab: "pages", page: "terms" });
    for (const raw of [{ tab: "pages", page: "faq" }, { tab: "pages", page: "about" }, { tab: "home", page: "terms" }]) expect(validateAppInfoSearch(raw).page).toBeUndefined();
    for (const raw of [{}, { tab: "links" }, { tab: "vpn" }, { tab: 3 }]) expect(validateAppInfoSearch(raw).tab).toBeUndefined();
  });
});

describe("resellers search", () => {
  it("falls back to defaults on junk", () => {
    expect(validateResellersSearch({ q: { x: 1 }, status: "pending", balance: "low", currency: "taka", sort: "oldest" })).toEqual({
      q: undefined,
      status: undefined,
      balance: undefined,
      currency: undefined,
      sort: undefined,
    });
    expect(validateResellersSearch({})).toEqual({ q: undefined, status: undefined, balance: undefined, currency: undefined, sort: undefined });
  });

  it("keeps valid values, upper-cases the currency and omits the default sort", () => {
    expect(validateResellersSearch({ q: " Dhaka ", status: "suspended", balance: "zero", currency: " bdt ", sort: "balance" })).toEqual({
      q: "Dhaka",
      status: "suspended",
      balance: "zero",
      currency: "BDT",
      sort: "balance",
    });
    expect(validateResellersSearch({ sort: "name" }).sort).toBeUndefined();
    expect(validateResellersSearch({ sort: "newest" }).sort).toBe("newest");
    expect(validateResellersSearch({ q: "r".repeat(150) }).q).toHaveLength(100);
    expect(currencyParam("US")).toBeUndefined();
    expect(currencyParam("USDT")).toBeUndefined();
    expect(currencyParam(840)).toBeUndefined();
  });

  it("maps to the API query without empty values", () => {
    expect(resellersQuery({})).toEqual({});
    expect(resellersQuery({ q: "dhaka", status: "active", balance: "zero", currency: "USD", sort: "newest" })).toEqual({
      q: "dhaka",
      status: "active",
      balance: "zero",
      currency: "USD",
      sort: "newest",
    });
    expect(resellersQuery(validateResellersSearch({ q: "  ", status: "" }))).toEqual({});
  });

  it("turns a count into exactly the filters it counts, keeping the sort", () => {
    const busy = { q: "dhaka", status: "active", currency: "BDT", sort: "balance" } as const;
    expect(presetSearch("total", busy)).toEqual({ sort: "balance" });
    expect(presetSearch("active", busy)).toEqual({ sort: "balance", status: "active" });
    expect(presetSearch("suspended", busy)).toEqual({ sort: "balance", status: "suspended" });
    expect(presetSearch("zero", busy)).toEqual({ sort: "balance", balance: "zero" });
  });

  it("presses a count only when the list shows exactly what it counts", () => {
    expect(activePreset({})).toBe("total");
    expect(activePreset({ sort: "newest" })).toBe("total");
    expect(activePreset({ status: "active" })).toBe("active");
    expect(activePreset({ status: "suspended" })).toBe("suspended");
    expect(activePreset({ balance: "zero" })).toBe("zero");
    expect(activePreset({ status: "active", balance: "zero" })).toBeUndefined();
    expect(activePreset({ q: "dhaka" })).toBeUndefined();
    expect(activePreset({ currency: "USD", status: "active" })).toBeUndefined();
    for (const p of ["total", "active", "suspended", "zero"] as const) expect(activePreset(presetSearch(p, { sort: "balance" }))).toBe(p);
  });

  it("counts the sort as no filter", () => {
    expect(hasResellerFilters({})).toBe(false);
    expect(hasResellerFilters({ sort: "newest" })).toBe(false);
    expect(hasResellerFilters({ q: "a" })).toBe(true);
    expect(hasResellerFilters({ balance: "zero" })).toBe(true);
    expect(hasResellerFilters({ currency: "USD" })).toBe(true);
  });
});

describe("useDebouncedParam", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("updates the input at once and commits the trimmed value after a pause", () => {
    const commit = vi.fn();
    const { result } = renderHook(() => useDebouncedParam("", commit, 10));
    act(() => result.current[1]("a"));
    act(() => result.current[1]("ab"));
    act(() => result.current[1]("ab  "));
    expect(result.current[0]).toBe("ab  ");
    act(() => vi.advanceTimersByTime(299));
    expect(commit).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(commit).toHaveBeenCalledTimes(1);
    expect(commit).toHaveBeenCalledWith("ab");
  });

  it("caps the committed value", () => {
    const commit = vi.fn();
    const { result } = renderHook(() => useDebouncedParam("", commit, 3));
    act(() => result.current[1]("abcdef"));
    act(() => vi.advanceTimersByTime(300));
    expect(commit).toHaveBeenCalledWith("abc");
  });

  it("keeps the typed text when its own commit comes back from the URL", () => {
    let url = "";
    const commit = vi.fn((v: string) => (url = v));
    const { result, rerender } = renderHook(() => useDebouncedParam(url, commit, 10));
    act(() => result.current[1]("abc"));
    act(() => vi.advanceTimersByTime(300));
    // The user keeps typing before the URL change re-renders the page.
    act(() => result.current[1]("abcd"));
    rerender();
    expect(result.current[0]).toBe("abcd");
  });

  it("follows an outside change of the URL and drops a pending commit", () => {
    let url = "old";
    const commit = vi.fn();
    const { result, rerender } = renderHook(() => useDebouncedParam(url, commit, 10));
    expect(result.current[0]).toBe("old");
    act(() => result.current[1]("typing"));
    url = "from-link";
    rerender();
    expect(result.current[0]).toBe("from-link");
    act(() => vi.advanceTimersByTime(1000));
    expect(commit).not.toHaveBeenCalled();
  });

  it("does not commit after unmount", () => {
    const commit = vi.fn();
    const { result, unmount } = renderHook(() => useDebouncedParam("", commit, 10));
    act(() => result.current[1]("x"));
    unmount();
    act(() => vi.advanceTimersByTime(1000));
    expect(commit).not.toHaveBeenCalled();
  });
});
