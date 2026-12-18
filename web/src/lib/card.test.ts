import { describe, expect, it } from "vitest";
import { CARD_DIGITS, cardDigits, formatCard } from "./card";

describe("card numbers", () => {
  it("keeps only the digits, at most twelve", () => {
    expect(cardDigits("4829-1503 9012")).toBe("482915039012");
    expect(cardDigits(" 4829 1503 9012 77")).toBe("482915039012");
    expect(cardDigits("abc")).toBe("");
    expect(cardDigits("482915039012")).toHaveLength(CARD_DIGITS);
  });

  it("groups by four for reading", () => {
    expect(formatCard("482915039012")).toBe("4829 1503 9012");
    expect(formatCard("48291")).toBe("4829 1");
    expect(formatCard("4829")).toBe("4829");
    expect(formatCard("")).toBe("");
  });

  it("formatting is stable while typing over a formatted value", () => {
    const once = formatCard("4829 1503 90");
    expect(formatCard(once + "1")).toBe("4829 1503 901");
  });
});
