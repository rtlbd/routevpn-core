import type { Schemas } from "@/api/client";
import { isDiskHigh } from "./nodemetrics";
import { sameVersion } from "./version";

export type SystemOverview = Schemas["SystemOverview"];

/** Something on the System page an operator should look at. */
export type SystemIssue =
  | { kind: "noSample" }
  | { kind: "schemaBehind"; pending: number }
  | { kind: "stale"; component: string; instance: string; lastSeenAt: string }
  | { kind: "versionDiffers"; component: string; instance: string; version: string; core: string }
  | { kind: "diskHigh"; percent: number }
  | { kind: "valkeyDown" };

/** Migrations this build knows that the database has not applied (0 when none). */
export const schemaPending = (db: Pick<Schemas["SystemDatabase"], "schema_current" | "schema_latest">): number =>
  Math.max(0, db.schema_latest - db.schema_current);

/** A percentage of a total, or null when the total is unknown. */
export function percentOf(used: number | null | undefined, total: number | null | undefined): number | null {
  if (used == null || total == null || total <= 0) return null;
  return Math.min(100, Math.max(0, (used / total) * 100));
}

/** The System page's sections: one at a time on a phone (tabs), all at once from md up. */
export const SYSTEM_TABS = ["summary", "charts", "application", "server", "processes", "services"] as const;
export type SystemTab = (typeof SYSTEM_TABS)[number];

/** The section that shows what an issue is about (the tab that gets a dot). */
export function systemIssueTab(i: SystemIssue): SystemTab {
  switch (i.kind) {
    case "noSample":
    case "diskHigh":
      return "server";
    case "stale":
    case "versionDiffers":
      return "processes";
    case "schemaBehind":
    case "valkeyDown":
      return "services";
  }
}

/**
 * What needs attention, most serious first: the server not sampled yet,
 * migrations not applied, processes that stopped reporting, processes on a
 * version other than the API's, a nearly full disk, Valkey not answering.
 * An empty list means everything is running.
 */
export function systemIssues(s: SystemOverview): SystemIssue[] {
  const out: SystemIssue[] = [];
  if (!s.host) out.push({ kind: "noSample" });
  const pending = schemaPending(s.database);
  if (pending > 0) out.push({ kind: "schemaBehind", pending });
  for (const p of s.processes) {
    if (p.stale) out.push({ kind: "stale", component: p.component, instance: p.instance, lastSeenAt: p.last_seen_at });
  }
  for (const p of s.processes) {
    if (!p.stale && !sameVersion(p.version, s.build.version)) {
      out.push({ kind: "versionDiffers", component: p.component, instance: p.instance, version: p.version, core: s.build.version });
    }
  }
  const disk = s.host ? percentOf(s.host.disk_used_bytes, s.host.disk_total_bytes) : null;
  if (disk != null && isDiskHigh(disk)) out.push({ kind: "diskHigh", percent: disk });
  if (!s.valkey) out.push({ kind: "valkeyDown" });
  return out;
}

/** A length of time in whole days, hours and minutes (never negative). */
export function durationParts(ms: number): { d: number; h: number; m: number } {
  const total = Math.max(0, Math.floor(ms / 60_000));
  return { d: Math.floor(total / 1440), h: Math.floor((total % 1440) / 60), m: total % 60 };
}

/** The newest Agent version in the API's list (newest first), skipping nodes that never reported one. */
export const newestAgent = (agents: SystemOverview["agents"]): string | null => agents.find((a) => a.version != null)?.version ?? null;

/** One row of the System page's charts: a bucket, or a gap where the worker did not sample. */
export type SystemChartRow = {
  t: number;
  cpu: number | null;
  mem: number | null;
  memTotal: number | null;
  load: number | null;
  disk: number | null;
  diskTotal: number | null;
};

/**
 * Turns the API's buckets into chart rows. Buckets without samples are
 * missing from the answer; a row of nulls goes in each such gap, so lines
 * break there instead of joining across it.
 */
export function systemChartRows(points: Schemas["SystemMetricsPoint"][], stepSeconds: number): SystemChartRow[] {
  const rows: SystemChartRow[] = [];
  const step = stepSeconds * 1000;
  let prev: number | null = null;
  for (const p of points) {
    const t = Date.parse(p.at);
    if (prev != null && t - prev > step) {
      rows.push({ t: prev + step, cpu: null, mem: null, memTotal: null, load: null, disk: null, diskTotal: null });
    }
    rows.push({
      t,
      cpu: p.cpu_percent,
      mem: p.memory_used_bytes,
      memTotal: p.memory_total_bytes,
      load: p.load_1m,
      disk: p.disk_used_bytes,
      diskTotal: p.disk_total_bytes,
    });
    prev = t;
  }
  return rows;
}
