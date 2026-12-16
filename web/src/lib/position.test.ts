import { describe, expect, it } from "vitest";
import { coordinate, coordinateText } from "./position";

describe("coordinate", () => {
  it("is null when empty", () => {
    expect(coordinate("")).toBeNull();
    expect(coordinate("   ")).toBeNull();
  });
  it("parses numbers, negative and at the bounds", () => {
    expect(coordinate(" 23.8103 ")).toBe(23.8103);
    expect(coordinate("-90")).toBe(-90);
    expect(coordinate("180")).toBe(180);
    expect(coordinate("0")).toBe(0);
  });
});

describe("coordinateText", () => {
  it("round-trips a stored value", () => {
    expect(coordinateText(null)).toBe("");
    expect(coordinateText(undefined)).toBe("");
    expect(coordinateText(0)).toBe("0");
    expect(coordinate(coordinateText(-33.8688))).toBe(-33.8688);
  });
});
