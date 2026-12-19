import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { appMetricRows, APP_METRICS_RANGES, msText, percentText, rateText, ratioToPercent, secondsToMs, type AppMetricRow, type AppMetrics, type AppMetricsRange } from "@/lib/appmetrics";
import { bytes, num } from "@/lib/format";
import { Button, cx, Empty, ErrorNote, Panel, Stat, StatRow } from "@/ui";
import { MetricChart, RangeSwitch, useChartTime, type ChartSeries } from "./MetricChart";
import { retryable, useSpan } from "./systemData";

/** The query of the Application section (GET /admin/system/app-metrics, system:read). */
export function useAppMetrics(range: AppMetricsRange) {
  return useQuery({
    queryKey: ["admin", "system", "app-metrics", range],
    queryFn: () => unwrap(api.GET("/api/v1/admin/system/app-metrics", { params: { query: { range } } })).then((r) => r.data),
    refetchInterval: 60_000,
    // Keep the figures on screen while another period loads.
    placeholderData: keepPreviousData,
  });
}

/**
 * The application's own metrics from Prometheus (ADR-0044 System page):
 * the API, the job queue, nodes and Agents, sign-ins and payments.
 */
export function AppSection({ className }: { className?: string }) {
  const { t } = useTranslation();
  const [range, setRange] = useState<AppMetricsRange>("24h");
  const q = useAppMetrics(range);
  const d = q.data;
  let body: ReactNode;
  if (q.isLoading && !d) {
    body = (
      <div className="grid h-40 place-items-center rounded-[var(--radius-md)] border border-line bg-surface text-sm text-muted" aria-busy="true">
        <span role="status">{t("common.loading")}</span>
      </div>
    );
  } else if (!d) {
    body = (
      <div className="flex flex-col items-start gap-3">
        <ErrorNote error={q.error ?? new Error("metrics unavailable")} className="w-full" />
        {retryable(q.error) && (
          <Button size="sm" onClick={() => void q.refetch()}>
            {t("common.retry")}
          </Button>
        )}
      </div>
    );
  } else if (d.prometheus !== "ok") {
    body = (
      <Panel title={t("system.app.title")}>
        <Empty title={t("system.app.downTitle")}>{t(d.prometheus === "not_configured" ? "system.app.notConfigured" : "system.app.unreachable")}</Empty>
      </Panel>
    );
  } else {
    body = <AppBody d={d} range={range} onRange={setRange} busy={q.isPlaceholderData} />;
  }
  return (
    <section className={className} aria-labelledby="system-app-title">
      <div className="mb-3">
        <h2 id="system-app-title" className="text-[15px] font-semibold">
          {t("system.app.title")}
        </h2>
        <p className="text-[13px] text-muted">{t("system.app.lead")}</p>
      </div>
      {body}
    </section>
  );
}

function AppBody({ d, range, onRange, busy }: { d: AppMetrics; range: AppMetricsRange; onRange: (r: AppMetricsRange) => void; busy: boolean }) {
  const { t } = useTranslation();
  const span = useSpan();
  const c = d.current;
  const rows = appMetricRows(d.points, d.step_seconds);
  const { tick, at } = useChartTime(range === "7d");
  const domain: [number, number] = [Date.parse(d.from), Date.parse(d.to)];
  const dash = <span className="text-muted">—</span>;
  const fig = (v: number | null, f: (v: number) => string) => (v == null ? dash : f(v));
  const count = (v: number) => num(Math.round(v));
  const secs = (v: number) => t("system.app.seconds", { n: num(Math.round(v)) });
  const age = (s: number) => (s < 60 ? secs(s) : span(s * 1000));
  const bps = (v: number) => `${bytes(v)}/s`;
  const ofNodes = (n: number) => t("system.app.ofNodes", { count: n, n: num(n) });
  const chart = (s: ChartSeries<AppMetricRow>, i: number) => (
    <MetricChart key={s.key} series={s} rows={rows} domain={domain} tick={tick} at={at} missing={t("system.app.noData")} className={cx(i > 0 && "border-t border-line")} />
  );
  const switcher = (
    <RangeSwitch ranges={APP_METRICS_RANGES} value={range} onChange={onRange} label={t("system.charts.period")} text={(r) => t(`system.charts.range.${r}`)} />
  );
  const api: ChartSeries<AppMetricRow>[] = [
    { key: "req", title: t("system.app.requests"), fmt: rateText, second: { key: "err", label: t("system.app.errors") }, firstLabel: t("system.app.all") },
    { key: "p95", title: t("system.app.latency"), fmt: msText, second: { key: "p50", label: "p50" }, firstLabel: "p95", line: { at: 500, label: msText(500) }, wide: true },
  ];
  const jobs: ChartSeries<AppMetricRow>[] = [
    { key: "waiting", title: t("system.app.jobsWaiting"), fmt: rateText, second: { key: "running", label: t("system.app.running") }, firstLabel: t("system.app.waiting") },
    { key: "failed", title: t("system.app.jobsFailed"), fmt: rateText },
    { key: "oldest", title: t("system.app.oldestWaiting"), fmt: secs, line: { at: 300, label: t("system.minutes", { m: num(5) }) }, wide: true },
  ];
  const nodes = c.nodes;
  const fleet: ChartSeries<AppMetricRow>[] = [
    { key: "agents", title: t("system.app.agents"), fmt: count, ...(nodes ? { max: nodes, line: { at: nodes, label: ofNodes(nodes) } } : {}) },
    { key: "cmdFailed", title: t("system.app.commandsFailed"), fmt: rateText },
    { key: "sessions", title: t("system.app.sessions"), fmt: count },
    { key: "down", title: t("system.app.traffic"), fmt: bps, second: { key: "up", label: t("system.app.upload") }, firstLabel: t("system.app.download"), wide: true },
  ];
  const business: ChartSeries<AppMetricRow>[] = [
    { key: "signins", title: t("system.app.signins"), fmt: rateText, second: { key: "signinsFailed", label: t("system.app.failed") }, firstLabel: t("system.app.succeeded") },
    { key: "limited", title: t("system.app.limited"), fmt: rateText },
    { key: "payments", title: t("system.app.payments"), fmt: rateText, second: { key: "paymentsFailed", label: t("system.app.failed") }, firstLabel: t("system.app.succeeded") },
    { key: "notifyFailed", title: t("system.app.notificationsFailed"), fmt: rateText },
  ];
  const errPct = ratioToPercent(c.server_error_ratio);
  const p95 = secondsToMs(c.latency_p95_seconds);
  return (
    <div aria-busy={busy || undefined}>
      <StatRow cols={4}>
        <Stat label={t("system.app.reqMin")} value={fig(c.requests_per_minute, rateText)} sub={t("system.app.last5")} />
        <Stat label={t("system.app.errRatio")} value={fig(errPct, percentText)} sub={t("system.app.last5")} />
        <Stat label={t("system.app.p95")} value={fig(p95, msText)} sub={t("system.app.last5")} />
        <Stat
          label={t("system.app.jobsWaiting")}
          value={fig(c.jobs_waiting, count)}
          sub={c.oldest_waiting_seconds != null ? t("system.app.oldest", { t: age(c.oldest_waiting_seconds) }) : undefined}
        />
        <Stat label={t("system.app.agents")} value={fig(c.agents_connected, count)} sub={nodes != null ? ofNodes(nodes) : undefined} />
        <Stat label={t("system.app.sessions")} value={fig(c.sessions_open, count)} />
        <Stat label={t("system.app.signinsFailed")} value={fig(c.signins_failed_24h, count)} sub={t("system.app.last24")} />
        <Stat label={t("system.app.paymentsFailed")} value={fig(c.payments_failed_24h, count)} sub={t("system.app.last24")} />
      </StatRow>
      <div className="mt-5 grid items-start gap-5 lg:grid-cols-2">
        <Panel title={t("system.app.api")} flush actions={switcher}>
          {api.map(chart)}
        </Panel>
        <Panel title={t("system.app.jobs")} flush>
          {jobs.map(chart)}
        </Panel>
        <Panel title={t("system.app.fleet")} flush>
          {fleet.map(chart)}
        </Panel>
        <Panel title={t("system.app.business")} flush>
          {business.map(chart)}
        </Panel>
      </div>
      <p className="mt-3 text-[12.5px] text-muted">
        {t("system.app.foot", { step: t(`system.charts.step.${d.step_seconds}`, { defaultValue: `${d.step_seconds} s` }) })}
      </p>
    </div>
  );
}
