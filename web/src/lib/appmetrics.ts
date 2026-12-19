import type { Schemas } from "@/api/client";
import { num } from "./format";

export type AppMetrics = Schemas["AppMetrics"];
export type AppMetricsRange = AppMetrics["range"];
export const APP_METRICS_RANGES = ["1h", "24h", "7d"] as const satisfies readonly AppMetricsRange[];

/**
 * One row of the Application charts on the System page. Latencies are in
 * milliseconds (the API sends seconds), the oldest waiting job in seconds,
 * traffic in bytes per second; null is a gap.
 */
export type AppMetricRow = {
  t: number;
  req: number | null;
  err: number | null;
  p95: number | null;
  p50: number | null;
  waiting: number | null;
  running: number | null;
  failed: number | null;
  oldest: number | null;
  agents: number | null;
  cmdFailed: number | null;
  sessions: number | null;
  down: number | null;
  up: number | null;
  signins: number | null;
  signinsFailed: number | null;
  limited: number | null;
  payments: number | null;
  paymentsFailed: number | null;
  notifyFailed: number | null;
};

/** Seconds to milliseconds, keeping null. */
export const secondsToMs = (s: number | null): number | null => (s == null ? null : s * 1000);

/** A share (0..1) as a percentage, keeping null. */
export const ratioToPercent = (r: number | null): number | null => (r == null ? null : r * 100);

const gap = (t: number): AppMetricRow => ({
  t,
  req: null,
  err: null,
  p95: null,
  p50: null,
  waiting: null,
  running: null,
  failed: null,
  oldest: null,
  agents: null,
  cmdFailed: null,
  sessions: null,
  down: null,
  up: null,
  signins: null,
  signinsFailed: null,
  limited: null,
  payments: null,
  paymentsFailed: null,
  notifyFailed: null,
});

/**
 * Turns the API's points into chart rows. A null figure stays null so the
 * line breaks there; should a step be missing from the answer, a row of
 * nulls goes in its place so lines do not join across it.
 */
export function appMetricRows(points: Schemas["AppMetricsPoint"][], stepSeconds: number): AppMetricRow[] {
  const rows: AppMetricRow[] = [];
  const step = stepSeconds * 1000;
  let prev: number | null = null;
  for (const p of points) {
    const t = Date.parse(p.at);
    if (Number.isNaN(t)) continue;
    if (prev != null && step > 0 && t - prev > step) rows.push(gap(prev + step));
    rows.push({
      t,
      req: p.requests_per_minute,
      err: p.server_errors_per_minute,
      p95: secondsToMs(p.latency_p95_seconds),
      p50: secondsToMs(p.latency_p50_seconds),
      waiting: p.jobs_waiting,
      running: p.jobs_running,
      failed: p.jobs_failed_per_hour,
      oldest: p.oldest_waiting_seconds,
      agents: p.agents_connected,
      cmdFailed: p.agent_commands_failed_per_hour,
      sessions: p.sessions_open,
      down: p.traffic_tx_bytes_per_second,
      up: p.traffic_rx_bytes_per_second,
      signins: p.signins_succeeded_per_hour,
      signinsFailed: p.signins_failed_per_hour,
      limited: p.rate_limited_per_minute,
      payments: p.payments_succeeded_per_hour,
      paymentsFailed: p.payments_failed_per_hour,
      notifyFailed: p.notifications_failed_per_hour,
    });
    prev = t;
  }
  return rows;
}

const round = (v: number, digits: number) => Math.round(v * 10 ** digits) / 10 ** digits;

/** A rate or count in the reader's digits: one decimal below 10 (0.4 per hour), whole numbers above. */
export const rateText = (v: number): string => num(round(v, v > 0 && v < 10 ? 1 : 0));

/** A percentage: two decimals below 1 %, one below 10 %, whole above ("0.12%", "3.4%", "27%"). */
export function percentText(p: number): string {
  const digits = p === 0 ? 0 : p < 1 ? 2 : p < 10 ? 1 : 0;
  return `${num(round(p, digits))}%`;
}

/** Milliseconds: one decimal below 10 ms, whole above. */
export const msText = (ms: number): string => `${num(round(ms, ms > 0 && ms < 10 ? 1 : 0))} ms`;
