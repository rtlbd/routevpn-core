import { describe, expect, it } from "vitest";
import { groupNumber } from "./CardActions";
import { parseCardSearch } from "./shared";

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
