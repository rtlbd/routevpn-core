import { describe, expect, it } from "vitest";
import type { Schemas } from "@/api/client";
import { durationParts, newestAgent, percentOf, schemaPending, systemChartRows, systemIssues, systemIssueTab, type SystemOverview } from "./system";

const host = (extra: Partial<Schemas["SystemHost"]> = {}): Schemas["SystemHost"] => ({
  sampled_at: "2026-12-18T10:00:00Z",
  os_name: "Ubuntu 26.04 LTS",
  kernel: "6.14.0-24-generic",
  architecture: "x86_64",
  cpu_model: "AMD EPYC 9354P",
  cpu_cores: 4,
  booted_at: "2026-11-07T08:08:00Z",
  cpu_percent: 18,
  load_1m: 0.42,
  load_5m: 0.51,
  load_15m: 0.47,
  memory_used_bytes: 3 * 2 ** 30,
  memory_total_bytes: 8 * 2 ** 30,
  swap_used_bytes: 0,
  swap_total_bytes: 2 * 2 ** 30,
  disk_used_bytes: 30 * 2 ** 30,
  disk_total_bytes: 80 * 2 ** 30,
  ...extra,
});

const proc = (component: Schemas["SystemProcess"]["component"], extra: Partial<Schemas["SystemProcess"]> = {}): Schemas["SystemProcess"] => ({
  component,
  instance: `${component}-1`,
  version: "v0.2.7",
  commit: "6958538a41c2",
  started_at: "2026-12-16T08:00:00Z",
  last_seen_at: "2026-12-18T09:59:45Z",
  stale: false,
  memory_rss_bytes: 64 * 2 ** 20,
  goroutines: 41,
  ...extra,
});

const overview = (extra: Partial<SystemOverview> = {}): SystemOverview => ({
  checked_at: "2026-12-18T10:00:00Z",
  build: { version: "v0.2.7", commit: "6958538a41c2", build_time: "2026-12-16T10:08:00Z", go_version: "go1.27.5" },
  host: host(),
  processes: [proc("api"), proc("worker"), proc("nodegw")],
  database: { version: "19.0", size_bytes: 412 * 2 ** 20, connections: 23, max_connections: 200, schema_current: 45, schema_latest: 45, largest_tables: [] },
  valkey: { version: "9.2.1", used_memory_bytes: 18 * 2 ** 20, max_memory_bytes: null, keys: 1342, connected_clients: 9 },
  agents: [{ version: "0.1.3", nodes: 3 }],
  ...extra,
});

describe("systemIssues", () => {
  it("is empty when everything runs", () => {
    expect(systemIssues(overview())).toEqual([]);
  });

  it("ignores a leading v when comparing process versions", () => {
    expect(systemIssues(overview({ processes: [proc("worker", { version: "0.2.7" })] }))).toEqual([]);
  });

  it("lists each problem, most serious first", () => {
    const s = overview({
      host: host({ disk_used_bytes: 70 * 2 ** 30 }),
      database: { ...overview().database, schema_current: 44 },
      processes: [proc("api"), proc("worker", { version: "v0.2.6" }), proc("nodegw", { stale: true, version: "v0.2.5", last_seen_at: "2026-12-18T07:55:00Z" })],
      valkey: null,
    });
    expect(systemIssues(s)).toEqual([
      { kind: "schemaBehind", pending: 1 },
      { kind: "stale", component: "nodegw", instance: "nodegw-1", lastSeenAt: "2026-12-18T07:55:00Z" },
      { kind: "versionDiffers", component: "worker", instance: "worker-1", version: "v0.2.6", core: "v0.2.7" },
      { kind: "diskHigh", percent: 87.5 },
      { kind: "valkeyDown" },
    ]);
  });

  it("says the server has not been sampled and does not guess its disk", () => {
    expect(systemIssues(overview({ host: null }))).toEqual([{ kind: "noSample" }]);
  });

  it("does not flag an unmeasured disk or a database ahead of the build", () => {
    const s = overview({ host: host({ disk_used_bytes: null, disk_total_bytes: null }), database: { ...overview().database, schema_current: 46 } });
    expect(systemIssues(s)).toEqual([]);
  });

  it("flags the disk from 85 %", () => {
    expect(systemIssues(overview({ host: host({ disk_used_bytes: 85, disk_total_bytes: 100 }) }))).toEqual([{ kind: "diskHigh", percent: 85 }]);
    expect(systemIssues(overview({ host: host({ disk_used_bytes: 84, disk_total_bytes: 100 }) }))).toEqual([]);
  });
});

describe("helpers", () => {
  it("counts pending migrations, never below zero", () => {
    expect(schemaPending({ schema_current: 43, schema_latest: 45 })).toBe(2);
    expect(schemaPending({ schema_current: 46, schema_latest: 45 })).toBe(0);
  });

  it("computes a share only with a total", () => {
    expect(percentOf(1, 4)).toBe(25);
    expect(percentOf(5, 4)).toBe(100);
    expect(percentOf(1, 0)).toBeNull();
    expect(percentOf(null, 4)).toBeNull();
  });

  it("splits a duration into days, hours and minutes", () => {
    expect(durationParts(((41 * 24 + 7) * 60 + 5) * 60_000 + 59_000)).toEqual({ d: 41, h: 7, m: 5 });
    expect(durationParts(125 * 60_000)).toEqual({ d: 0, h: 2, m: 5 });
    expect(durationParts(-5000)).toEqual({ d: 0, h: 0, m: 0 });
  });

  it("finds the newest reported Agent version", () => {
    expect(newestAgent([{ version: "0.1.3", nodes: 3 }, { version: "0.1.2", nodes: 1 }, { version: null, nodes: 2 }])).toBe("0.1.3");
    expect(newestAgent([{ version: null, nodes: 2 }])).toBeNull();
    expect(newestAgent([])).toBeNull();
  });
});

describe("systemChartRows", () => {
  const point = (at: string, cpu: number, extra: Partial<Schemas["SystemMetricsPoint"]> = {}): Schemas["SystemMetricsPoint"] => ({
    at,
    samples: 5,
    cpu_percent: cpu,
    memory_used_bytes: 100,
    memory_total_bytes: 400,
    load_1m: 0.5,
    disk_used_bytes: null,
    disk_total_bytes: null,
    ...extra,
  });

  it("keeps consecutive buckets and breaks the lines at a gap", () => {
    const rows = systemChartRows(
      [point("2026-12-18T10:00:00Z", 10), point("2026-12-18T10:05:00Z", 20, { disk_used_bytes: 30, disk_total_bytes: 80 }), point("2026-12-18T10:30:00Z", 30)],
      300,
    );
    expect(rows.map((r) => r.cpu)).toEqual([10, 20, null, 30]);
    expect(rows[2]!.t).toBe(Date.parse("2026-12-18T10:10:00Z"));
    expect(rows[1]).toMatchObject({ disk: 30, diskTotal: 80, mem: 100, memTotal: 400, load: 0.5 });
    expect(rows[0]!.disk).toBeNull();
  });

  it("is empty without points", () => {
    expect(systemChartRows([], 60)).toEqual([]);
  });
});

describe("systemIssueTab", () => {
  it("points each issue at the section that shows it", () => {
    expect(systemIssueTab({ kind: "noSample" })).toBe("server");
    expect(systemIssueTab({ kind: "diskHigh", percent: 90 })).toBe("server");
    expect(systemIssueTab({ kind: "stale", component: "nodegw", instance: "n1", lastSeenAt: "2026-12-18T00:00:00Z" })).toBe("processes");
    expect(systemIssueTab({ kind: "versionDiffers", component: "worker", instance: "w1", version: "v0.2.6", core: "v0.2.7" })).toBe("processes");
    expect(systemIssueTab({ kind: "schemaBehind", pending: 1 })).toBe("services");
    expect(systemIssueTab({ kind: "valkeyDown" })).toBe("services");
  });
});
