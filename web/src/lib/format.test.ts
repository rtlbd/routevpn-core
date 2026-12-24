import { afterEach, describe, expect, it } from "vitest";
import i18n from "@/i18n";
import { dayMonth, decimal2, money, moneyShort, place, regionName } from "./format";

afterEach(() => {
  document.documentElement.lang = "en";
});

describe("regionName", () => {
  it("names a country in the page's language", () => {
    document.documentElement.lang = "en";
    expect(regionName("sg")).toBe("Singapore");
    document.documentElement.lang = "bn";
    expect(regionName("SG")).not.toBe("Singapore");
  });

  it("falls back to the code when it is not a region", () => {
    expect(regionName("not a code")).toBe("not a code");
  });
});

describe("place", () => {
  it("joins the city and the country's name", () => {
    expect(place("BD", "Dhaka")).toBe("Dhaka, Bangladesh");
  });

  it("names the country alone when the city is unknown", () => {
    expect(place("bd", null)).toBe("Bangladesh");
  });

  it("shows the city alone when the country is unknown", () => {
    expect(place(null, "Dhaka")).toBe("Dhaka");
  });

  it("is null when neither is known", () => {
    expect(place(null, null)).toBeNull();
    expect(place(undefined, "")).toBeNull();
  });

  it("names the country in Bangla and keeps the city as reported", () => {
    document.documentElement.lang = "bn";
    const bd = regionName("BD");
    expect(bd).not.toBe("Bangladesh");
    expect(place("BD", "Dhaka")).toBe(`Dhaka, ${bd}`);
  });
});

describe("decimal2", () => {
  it("writes two decimals in the reader's digits", async () => {
    await i18n.changeLanguage("en");
    expect(decimal2(1.1)).toBe("1.10");
    expect(decimal2(0)).toBe("0.00");
    await i18n.changeLanguage("bn");
    expect(decimal2(1.1)).toBe("১.১০");
    await i18n.changeLanguage("en");
  });
});

describe("moneyShort", () => {
  it("leaves out the decimals of a whole amount only", async () => {
    await i18n.changeLanguage("en");
    expect(moneyShort(55000, "BDT")).toBe("৳550");
    expect(moneyShort(100000, "BDT")).toBe("৳1,000");
    expect(moneyShort(25050, "BDT")).toBe(money(25050, "BDT"));
    await i18n.changeLanguage("bn");
    expect(moneyShort(55000, "BDT").replace(/\s/g, "")).toBe("৫৫০৳");
    expect(moneyShort(0, "BDT").replace(/\s/g, "")).toBe("০৳");
    await i18n.changeLanguage("en");
  });
});

describe("dayMonth", () => {
  it("names the year only when it is another one", async () => {
    await i18n.changeLanguage("en");
    const now = Date.parse("2026-12-24T12:00:00Z");
    expect(dayMonth("2026-12-22T12:00:00Z", now)).toBe("22 December");
    expect(dayMonth("2025-12-22T12:00:00Z", now)).toBe("22 December 2025");
  });
});
