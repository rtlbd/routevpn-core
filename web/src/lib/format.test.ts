import { afterEach, describe, expect, it } from "vitest";
import { regionName } from "./format";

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
