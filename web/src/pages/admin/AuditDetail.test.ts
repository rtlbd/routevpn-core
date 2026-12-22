import { describe, expect, it } from "vitest";
import { metaValue } from "./AuditDetail";

describe("metaValue", () => {
  it("shows scalars as they are", () => {
    expect(metaValue("password")).toBe("password");
    expect(metaValue(3)).toBe("3");
    expect(metaValue(false)).toBe("false");
  });
  it("shows a dash for nothing", () => {
    expect(metaValue(null)).toBe("—");
    expect(metaValue(undefined)).toBe("—");
    expect(metaValue("")).toBe("—");
  });
  it("shows nested values as compact JSON", () => {
    expect(metaValue({ from: "active", to: "suspended" })).toBe('{"from":"active","to":"suspended"}');
    expect(metaValue(["a", 1])).toBe('["a",1]');
  });
});
