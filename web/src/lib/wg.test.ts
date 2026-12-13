import { describe, expect, it } from "vitest";
import { confFileName } from "./wg";

describe("confFileName", () => {
  it("is short and safe", () => {
    expect(confFileName("Rahim's Laptop (Work)")).toBe("routevpn-rahim-s-laptop.conf");
    expect(confFileName("ফোন")).toBe("routevpn.conf");
  });
});
