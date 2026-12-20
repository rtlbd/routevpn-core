import type { Schemas } from "@/api/client";

/** At or above this share of the root filesystem in use, the disk is shown as nearly full. */
export const HIGH_DISK_PCT = 85;

/** Disk use in percent (0-100), or null when unknown. */
export function diskPercent(used: number | null | undefined, total: number | null | undefined): number | null {
  if (used == null || total == null || total <= 0) return null;
  return Math.min(100, Math.max(0, (used / total) * 100));
}

export const isDiskHigh = (pct: number | null): boolean => pct != null && pct >= HIGH_DISK_PCT;

/** A load average above the number of CPUs means work is waiting for a CPU. */
export const isLoadHigh = (load: number | null | undefined, cores: number | null | undefined): boolean =>
  load != null && cores != null && cores > 0 && load > cores;

/** One row of the node page's charts: a bucket, or a gap where the node did not report. */
export type ChartRow = {
  t: number;
  cpu: number | null;
  mem: number | null;
  memTotal: number | null;
  rx: number | null;
  tx: number | null;
  peers: number | null;
  rtt: number | null;
  load: number | null;
};

/**
 * Turns the API's buckets into chart rows. Buckets without heartbeats are
 * missing from the API's answer; a row of nulls is put in each such gap, so
 * the lines break there instead of joining across it.
 */
export function chartRows(points: Schemas["NodeMetricsPoint"][], stepSeconds: number): ChartRow[] {
  const rows: ChartRow[] = [];
  const step = stepSeconds * 1000;
  let prev: number | null = null;
  for (const p of points) {
    const t = Date.parse(p.at);
    if (prev != null && t - prev > step) {
      rows.push({ t: prev + step, cpu: null, mem: null, memTotal: null, rx: null, tx: null, peers: null, rtt: null, load: null });
    }
    rows.push({
      t,
      cpu: p.cpu_percent,
      mem: p.memory_used_bytes,
      memTotal: p.memory_total_bytes,
      rx: p.rx_bytes_per_second,
      tx: p.tx_bytes_per_second,
      peers: p.active_peers,
      rtt: p.round_trip_ms,
      load: p.load_1m,
    });
    prev = t;
  }
  return rows;
}

/** The latest, average and highest of a series, ignoring gaps; null without values. */
export function summarize(values: (number | null)[]): { now: number; avg: number; max: number } | null {
  const v = values.filter((x): x is number => x != null && Number.isFinite(x));
  const last = v[v.length - 1];
  if (last === undefined) return null;
  return { now: last, avg: v.reduce((a, b) => a + b, 0) / v.length, max: Math.max(...v) };
}

/**
 * The engine backend a node's Agent reports, for display: 3x-ui, AmneziaWG
 * (with its pinned amneziawg-go release when known), or a value from a newer
 * Agent shown as it came. Null when the Agent does not report it.
 */
export type EngineBackend = { kind: "xui" } | { kind: "awg"; version: string | null } | { kind: "other"; value: string };

export function engineBackend(backend: string | null | undefined, awgVersion: string | null | undefined): EngineBackend | null {
  const b = backend?.trim();
  if (!b) return null;
  if (b === "xui") return { kind: "xui" };
  if (b === "awg") return { kind: "awg", version: awgVersion?.trim() || null };
  return { kind: "other", value: b };
}
