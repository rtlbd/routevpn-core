import { afterEach, describe, expect, it } from "vitest";
import type { Schemas } from "@/api/client";
import i18n from "@/i18n";
import { appMetricRows, msText, percentText, rateText, ratioToPercent, secondsToMs } from "./appmetrics";

const point = (at: string, extra: Partial<Schemas["AppMetricsPoint"]> = {}): Schemas["AppMetricsPoint"] => ({
  at,
  requests_per_minute: 612,
  server_errors_per_minute: 0.5,
  latency_p95_seconds: 0.096,
  latency_p50_seconds: 0.021,
  jobs_waiting: 1,
  jobs_running: 2,
  jobs_failed_per_hour: 0,
  oldest_waiting_seconds: 4,
  agents_connected: 6,
  agent_commands_failed_per_hour: 0,
  sessions_open: 812,
  traffic_rx_bytes_per_second: 6_000_000,
  traffic_tx_bytes_per_second: 51_000_000,
  signins_succeeded_per_hour: 58,
  signins_failed_per_hour: 2,
  rate_limited_per_minute: 0,
  payments_succeeded_per_hour: 7,
  payments_failed_per_hour: 0,
  notifications_failed_per_hour: null,
  ...extra,
});

afterEach(() => void i18n.changeLanguage("en"));

describe("appMetricRows", () => {
  it("maps every figure, latencies in milliseconds, download = tx and upload = rx", () => {
    const [r] = appMetricRows([point("2026-12-19T09:00:00Z")], 300);
    expect(r).toEqual({
      t: Date.parse("2026-12-19T09:00:00Z"),
      req: 612,
      err: 0.5,
      p95: 96,
      p50: 21,
      waiting: 1,
      running: 2,
      failed: 0,
      oldest: 4,
      agents: 6,
      cmdFailed: 0,
      sessions: 812,
      down: 51_000_000,
      up: 6_000_000,
      signins: 58,
      signinsFailed: 2,
      limited: 0,
      payments: 7,
      paymentsFailed: 0,
      notifyFailed: null,
    });
  });

  it("keeps nulls as gaps", () => {
    const rows = appMetricRows([point("2026-12-19T09:00:00Z", { requests_per_minute: null, latency_p95_seconds: null })], 300);
    expect(rows[0]?.req).toBeNull();
    expect(rows[0]?.p95).toBeNull();
  });

  it("puts a row of nulls where a step is missing", () => {
    const rows = appMetricRows([point("2026-12-19T09:00:00Z"), point("2026-12-19T09:15:00Z")], 300);
    expect(rows.map((r) => r.t)).toEqual([Date.parse("2026-12-19T09:00:00Z"), Date.parse("2026-12-19T09:05:00Z"), Date.parse("2026-12-19T09:15:00Z")]);
    expect(Object.entries(rows[1]!).filter(([k, v]) => k !== "t" && v !== null)).toEqual([]);
  });

  it("returns no rows for no points", () => {
    expect(appMetricRows([], 60)).toEqual([]);
  });
});

describe("conversions", () => {
  it("converts seconds and ratios, keeping null", () => {
    expect(secondsToMs(0.25)).toBe(250);
    expect(secondsToMs(null)).toBeNull();
    expect(ratioToPercent(0.001)).toBeCloseTo(0.1);
    expect(ratioToPercent(null)).toBeNull();
  });
});

describe("formatting", () => {
  it("writes percentages with sensible precision", () => {
    expect(percentText(0)).toBe("0%");
    expect(percentText(0.1)).toBe("0.1%");
    expect(percentText(0.123)).toBe("0.12%");
    expect(percentText(3.45)).toBe("3.5%");
    expect(percentText(27.4)).toBe("27%");
  });

  it("writes rates and milliseconds", () => {
    expect(rateText(0)).toBe("0");
    expect(rateText(0.44)).toBe("0.4");
    expect(rateText(612.4)).toBe("612");
    expect(rateText(1234)).toBe("1,234");
    expect(msText(96.4)).toBe("96 ms");
    expect(msText(2.46)).toBe("2.5 ms");
  });

  it("uses the reader's digits", async () => {
    await i18n.changeLanguage("bn");
    expect(percentText(0.1)).toBe("০.১%");
    expect(msText(96)).toBe("৯৬ ms");
  });
});
