import { describe, expect, it } from "vitest";
import { groupNumber } from "./CardActions";
import { ownerLabel, ownerRoute, parseCardSearch, type CardOwner } from "./shared";

describe("parseCardSearch", () => {
  it("reads numbers, last digits and serials", () => {
    expect(parseCardSearch("")).toEqual({});
    expect(parseCardSearch(" 431448376033 ")).toEqual({ q: "431448376033" });
    expect(parseCardSearch("1234")).toEqual({ q: "1234" });
    expect(parseCardSearch("#42")).toEqual({ serial: 42 });
    expect(parseCardSearch("#00042")).toEqual({ serial: 42 });
  });
  it("reads a serial and last digits together", () => {
    expect(parseCardSearch("#42 1234")).toEqual({ serial: 42, q: "1234" });
    expect(parseCardSearch("#00042   34")).toEqual({ serial: 42, q: "34" });
  });
  it("refuses anything else", () => {
    for (const bad of ["#0", "#10001", "12345", "#42 12345", "abc", "#", "42 1234", "1234 #42"]) {
      expect(parseCardSearch(bad)).toBeNull();
    }
  });
});

describe("groupNumber", () => {
  it("groups a card number in fours, as printed", () => {
    expect(groupNumber("431448376033")).toBe("4314 4837 6033");
  });
});

describe("owner line", () => {
  const t = (k: string) => `[${k}]`;
  const id = "0b9c6a52-3f1e-4c55-9d3a-6f2a3c1b7e10";
  it("names the owner by address, or by kind when there is none", () => {
    expect(ownerLabel({ id, kind: "email", email: "rahim@example.com" }, t)).toBe("rahim@example.com");
    expect(ownerLabel({ id: null, kind: "email", email: "ra•••@gmail.com" }, t)).toBe("ra•••@gmail.com");
    expect(ownerLabel({ id, kind: "card", email: null }, t)).toBe("[cards.ownerCard]");
    expect(ownerLabel({ id, kind: "deleted", email: null }, t)).toBe("[cards.ownerDeleted]");
    expect(ownerLabel({ id: null, kind: "email", email: null }, t)).toBe("");
  });
  it("links to the account page of the caller's area only with an id", () => {
    const owner: CardOwner = { id, kind: "email", email: "rahim@example.com" };
    expect(ownerRoute("admin", owner)).toEqual({ to: "/admin/users/$userId", userId: id });
    expect(ownerRoute("reseller", owner)).toEqual({ to: "/reseller/customers/$userId", userId: id });
    expect(ownerRoute("admin", { ...owner, kind: "deleted", email: null })).toEqual({ to: "/admin/users/$userId", userId: id });
    expect(ownerRoute("reseller", { id: null, kind: "email", email: "ra•••@gmail.com" })).toBeNull();
    expect(ownerRoute("reseller", { id: null, kind: "card", email: null })).toBeNull();
  });
});
