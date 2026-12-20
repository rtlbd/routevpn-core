import { describe, expect, it } from "vitest";
import { chartRows, diskPercent, engineBackend, isDiskHigh, isLoadHigh, summarize } from "./nodemetrics";
import type { Schemas } from "@/api/client";

const point = (at: string, cpu: number, extra: Partial<Schemas["NodeMetricsPoint"]> = {}): Schemas["NodeMetricsPoint"] => ({
  at,
  samples: 4,
  cpu_percent: cpu,
  memory_used_bytes: 100,
  memory_total_bytes: 400,
  rx_bytes_per_second: 10,
  tx_bytes_per_second: 20,
  active_peers: 3,
  round_trip_ms: null,
  load_1m: null,
  disk_used_bytes: null,
  disk_total_bytes: null,
  ...extra,
});

describe("chartRows", () => {
  it("keeps consecutive buckets and breaks the lines at a gap", () => {
    const rows = chartRows(
      [point("2026-12-16T10:00:00Z", 10), point("2026-12-16T10:05:00Z", 20, { round_trip_ms: 48 }), point("2026-12-16T10:30:00Z", 30)],
      300,
    );
    expect(rows.map((r) => r.cpu)).toEqual([10, 20, null, 30]);
    expect(rows[2]!.t).toBe(Date.parse("2026-12-16T10:10:00Z"));
    expect(rows[1]!.rtt).toBe(48);
    expect(rows[0]!.rtt).toBeNull();
  });
  it("is empty without points", () => {
    expect(chartRows([], 60)).toEqual([]);
  });
});

describe("summarize", () => {
  it("ignores gaps", () => {
    expect(summarize([2, null, 4, 6])).toEqual({ now: 6, avg: 4, max: 6 });
    expect(summarize([null, null])).toBeNull();
  });
});

describe("thresholds", () => {
  it("disk", () => {
    expect(diskPercent(86, 100)).toBe(86);
    expect(diskPercent(1, 0)).toBeNull();
    expect(diskPercent(null, 100)).toBeNull();
    expect(isDiskHigh(85)).toBe(true);
    expect(isDiskHigh(84.9)).toBe(false);
    expect(isDiskHigh(null)).toBe(false);
  });
  it("load", () => {
    expect(isLoadHigh(4.1, 4)).toBe(true);
    expect(isLoadHigh(4, 4)).toBe(false);
    expect(isLoadHigh(9, null)).toBe(false);
    expect(isLoadHigh(null, 4)).toBe(false);
  });
});

describe("engineBackend", () => {
  it("names the known backends", () => {
    expect(engineBackend("xui", null)).toEqual({ kind: "xui" });
    expect(engineBackend("xui", "3.1.20261116")).toEqual({ kind: "xui" });
    expect(engineBackend("awg", "3.1.20261116")).toEqual({ kind: "awg", version: "3.1.20261116" });
    expect(engineBackend("awg", null)).toEqual({ kind: "awg", version: null });
    expect(engineBackend("awg", " ")).toEqual({ kind: "awg", version: null });
  });
  it("passes a newer Agent's value through", () => {
    expect(engineBackend("sing-box", null)).toEqual({ kind: "other", value: "sing-box" });
  });
  it("is null when not reported", () => {
    expect(engineBackend(null, "3.1.20261116")).toBeNull();
    expect(engineBackend(undefined, undefined)).toBeNull();
    expect(engineBackend("", null)).toBeNull();
  });
});
