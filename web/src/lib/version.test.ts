import { describe, expect, it } from "vitest";
import { compareVersions, isRelease, normVersion, releasesDiffer, sameVersion, servedVersion } from "./version";

describe("versions", () => {
  it("tells releases from local builds", () => {
    expect(isRelease("v0.2.7")).toBe(true);
    expect(isRelease("0.2.7")).toBe(true);
    expect(isRelease("v1.0.0-rc.1")).toBe(true);
    expect(isRelease("dev")).toBe(false);
    expect(isRelease("")).toBe(false);
    expect(isRelease(null)).toBe(false);
    expect(isRelease("v0.2")).toBe(false);
  });

  it("ignores a leading v", () => {
    expect(normVersion("v0.2.7")).toBe("0.2.7");
    expect(normVersion("dev")).toBe("dev");
    expect(sameVersion("v0.2.7", "0.2.7")).toBe(true);
    expect(sameVersion("v0.2.7", "v0.2.8")).toBe(false);
  });

  it("orders by number, a pre-release before its release", () => {
    expect(compareVersions("0.1.10", "0.1.9")).toBeGreaterThan(0);
    expect(compareVersions("v0.1.2", "0.1.3")).toBeLessThan(0);
    expect(compareVersions("v1.0.0", "1.0.0")).toBe(0);
    expect(compareVersions("1.0.0-rc.1", "1.0.0")).toBeLessThan(0);
  });

  it("reports a difference only between two releases", () => {
    expect(releasesDiffer("v0.2.7", "v0.2.8")).toBe(true);
    expect(releasesDiffer("v0.2.7", "0.2.7")).toBe(false);
    expect(releasesDiffer("dev", "v0.2.8")).toBe(false);
    expect(releasesDiffer("v0.2.7", "dev")).toBe(false);
    expect(releasesDiffer(null, "v0.2.7")).toBe(false);
  });

  it("reads /version.json defensively", () => {
    expect(servedVersion({ version: "v0.2.8" })).toBe("v0.2.8");
    expect(servedVersion({ version: " " })).toBeNull();
    expect(servedVersion({ version: 3 })).toBeNull();
    expect(servedVersion(null)).toBeNull();
    expect(servedVersion("v0.2.8")).toBeNull();
  });
});
