import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  enumParam,
  omitDefault,
  textParam,
  useDebouncedParam,
  uuidParam,
  validateAuditSearch,
  validateNodesSearch,
  validatePaymentsSearch,
  validatePeersSearch,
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
    expect(validatePeersSearch(junk)).toEqual({ status: undefined, node: undefined, user: undefined });
    expect(validateSessionsSearch(junk)).toEqual({ status: undefined, node: undefined, user: undefined });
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
    expect(validatePeersSearch({ status: "all", node: ID, user: "0f8f" })).toEqual({ status: "all", node: ID, user: "0f8f" });
    expect(validateSessionsSearch({ status: "all", node: ID, user: ID })).toEqual({ status: "all", node: ID, user: ID });
    expect(validateSubscriptionsSearch({ status: "expired" })).toEqual({ status: "expired" });
    expect(validateSubscriptionsSearch({ status: "any" })).toEqual({ status: "any" });
    expect(validatePaymentsSearch({ status: "review", tab: "invoices" })).toEqual({ status: "review", tab: "invoices" });
    expect(validateAuditSearch({ action: "auth.login_failed", target: ID })).toEqual({ action: "auth.login_failed", target: ID });
  });

  it("omit default values so URLs stay clean", () => {
    expect(validatePeersSearch({ status: "live" }).status).toBeUndefined();
    expect(validateSessionsSearch({ status: "open" }).status).toBeUndefined();
    expect(validateSubscriptionsSearch({ status: "active" }).status).toBeUndefined();
    expect(validatePaymentsSearch({ tab: "payments" }).tab).toBeUndefined();
    expect(validateUsersSearch({ q: "  ", status: "" })).toEqual({ q: undefined, status: undefined });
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
