import { afterEach, describe, expect, it } from "vitest";
import i18n from "@/i18n";
import { decimal2, regionName } from "./format";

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
