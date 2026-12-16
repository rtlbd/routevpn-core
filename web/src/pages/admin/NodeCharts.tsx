import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Area, AreaChart, CartesianGrid, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { api, unwrap } from "@/api/client";
import { bytes, decimal2, num } from "@/lib/format";
import { chartRows, summarize, type ChartRow } from "@/lib/nodemetrics";
import { Button, cx, Empty, ErrorNote, Panel } from "@/ui";
import { HIGH_LATENCY_MS } from "./Nodes";

const RANGES = ["1h", "24h", "7d"] as const;
type Range = (typeof RANGES)[number];

type Series = {
  key: keyof Omit<ChartRow, "t">;
  title: string;
  fmt: (v: number) => string;
  /** Upper bound of the y axis; the data's maximum when not given. */
  max?: number;
  /** A dashed warning line with its label. */
  line?: { at: number; label: string };
  /** A second, lighter series drawn under the first (throughput in). */
  second?: { key: keyof Omit<ChartRow, "t">; label: string };
  firstLabel?: string;
};

/**
 * The node's heartbeats over time, averaged per bucket by the API
 * (GET /admin/nodes/{id}/metrics). One small chart per figure; lines break
 * where the node did not report.
 */
export function NodeCharts({ nodeId, cores, className }: { nodeId: string; cores: number | null; className?: string }) {
  const { t, i18n } = useTranslation();
  const [range, setRange] = useState<Range>("24h");
  const q = useQuery({
    queryKey: ["admin", "node", nodeId, "metrics", range],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}/metrics", { params: { path: { nodeID: nodeId }, query: { range } } })).then((r) => r.data),
    refetchInterval: 60_000,
  });
  const d = q.data;
  const rows = d ? chartRows(d.points, d.step_seconds) : [];
  const locale = i18n.language === "bn" ? "bn-BD" : "en-GB";
  const tick = (ms: number) =>
    new Intl.DateTimeFormat(locale, range === "7d" ? { day: "numeric", month: "short" } : { hour: "2-digit", minute: "2-digit" }).format(new Date(ms));
  const at = (ms: number) => new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }).format(new Date(ms));
  const memMax = Math.max(0, ...rows.map((r) => r.memTotal ?? 0));
  const pct = (v: number) => `${num(Math.round(v))}%`;
  const series: Series[] = [
    { key: "cpu", title: t("nodes.charts.cpu"), fmt: pct, max: 100 },
    { key: "mem", title: t("nodes.charts.memory"), fmt: (v) => bytes(v), max: memMax || undefined },
    { key: "tx", title: t("nodes.charts.throughput"), fmt: (v) => `${bytes(v)}/s`, firstLabel: t("nodes.charts.sent"), second: { key: "rx", label: t("nodes.charts.received") } },
    { key: "peers", title: t("nodes.charts.peers"), fmt: (v) => num(Math.round(v)) },
    { key: "rtt", title: t("nodes.charts.latency"), fmt: (v) => `${num(Math.round(v))} ms`, line: { at: HIGH_LATENCY_MS, label: `${num(HIGH_LATENCY_MS)} ms` } },
    {
      key: "load",
      title: t("nodes.charts.load"),
      fmt: (v) => decimal2(v),
      ...(cores ? { line: { at: cores, label: t("nodes.charts.coresLine", { count: cores, n: num(cores) }) } } : {}),
    },
  ];
  return (
    <Panel
      title={t("nodes.charts.title")}
      flush
      className={className}
      actions={
        <div role="group" aria-label={t("nodes.charts.period")} className="inline-flex overflow-hidden rounded-[var(--radius)] border border-line-strong">
          {RANGES.map((r) => (
            <button
              key={r}
              type="button"
              aria-pressed={range === r}
              onClick={() => setRange(r)}
              className={cx("h-8 min-w-11 px-3 text-[13px] [&+&]:border-l [&+&]:border-line-strong", range === r ? "bg-ink text-surface" : "text-ink-2 hover:bg-surface-2")}
            >
              {t(`nodes.charts.range.${r}`)}
            </button>
          ))}
        </div>
      }
    >
      {q.isLoading && !d ? (
        <div className="grid h-40 place-items-center text-sm text-muted" aria-busy="true">
          <span role="status">{t("common.loading")}</span>
        </div>
      ) : !d ? (
        <div className="flex flex-col items-start gap-3 p-4">
          <ErrorNote error={q.error ?? new Error("metrics unavailable")} className="w-full" />
          <Button size="sm" onClick={() => void q.refetch()}>
            {t("common.retry")}
          </Button>
        </div>
      ) : rows.length === 0 ? (
        <Empty title={t("nodes.charts.noData")} />
      ) : (
        <>
          <div className="grid lg:grid-cols-2">
            {series.map((s, i) => (
              <Chart
                key={s.key}
                series={s}
                rows={rows}
                domain={[Date.parse(d.from), Date.parse(d.to)]}
                tick={tick}
                at={at}
                className={cx(i > 0 && "border-t border-line", i === 1 && "lg:border-t-0", i % 2 === 1 && "lg:border-l lg:border-line")}
              />
            ))}
          </div>
          <p className="border-t border-line px-4 py-2.5 text-[12.5px] text-muted">
            {t("nodes.charts.foot", { step: t(`nodes.charts.step.${d.step_seconds}`, { defaultValue: `${d.step_seconds} s` }) })}
          </p>
        </>
      )}
    </Panel>
  );
}

function Chart({
  series: s,
  rows,
  domain,
  tick,
  at,
  className,
}: {
  series: Series;
  rows: ChartRow[];
  domain: [number, number];
  tick: (ms: number) => string;
  at: (ms: number) => string;
  className?: string;
}) {
  const { t } = useTranslation();
  const values = rows.map((r) => r[s.key]);
  const sum = summarize(values);
  const high = s.line && sum && sum.max > s.line.at;
  let header: ReactNode = <span className="text-muted">{t("nodes.charts.notReported")}</span>;
  if (sum) {
    header = (
      <span className="num text-muted">
        {t("nodes.charts.now")} <b className="font-semibold text-ink">{s.fmt(sum.now)}</b> · {t("nodes.charts.avg")} {s.fmt(sum.avg)} ·{" "}
        {t("nodes.charts.max")} <span className={cx(high && "text-warn")}>{s.fmt(sum.max)}</span>
      </span>
    );
  }
  const yMax = Math.max(s.max ?? 0, sum?.max ?? 0, s.line ? s.line.at * 1.1 : 0);
  return (
    <figure className={cx("m-0 px-4 pt-3 pb-1.5", className)}>
      <figcaption className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 text-[12.5px]">
        <span className="text-[13.5px] font-medium text-ink">{s.title}</span>
        {header}
      </figcaption>
      {(s.second || s.line) && sum && (
        <div className="mt-1 flex flex-wrap gap-x-4 gap-y-0.5 text-[12px] text-muted">
          {s.second && (
            <>
              <span className="inline-flex items-center gap-1.5">
                <span className="h-0.5 w-3 bg-ink" aria-hidden /> {s.firstLabel}
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="h-0.5 w-3 bg-line-strong" aria-hidden /> {s.second.label}
              </span>
            </>
          )}
          {s.line && (
            <span className="inline-flex items-center gap-1.5">
              <span className="w-3 border-t border-dashed border-warn" aria-hidden /> {s.line.label}
            </span>
          )}
        </div>
      )}
      <div className="mt-1.5 h-24" aria-hidden={!sum}>
        {sum && (
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={rows} margin={{ top: 10, right: 4, bottom: 0, left: 0 }}>
              <CartesianGrid vertical={false} stroke="var(--line)" />
              <XAxis
                dataKey="t"
                type="number"
                scale="time"
                domain={domain}
                tickFormatter={tick}
                tickLine={false}
                axisLine={false}
                minTickGap={28}
                tick={{ fontSize: 10.5, fill: "var(--muted)" }}
              />
              <YAxis
                domain={[0, yMax || "auto"]}
                tickFormatter={(v: number) => s.fmt(v)}
                tickLine={false}
                axisLine={false}
                width={s.key === "mem" || s.key === "tx" ? 64 : 44}
                tickCount={3}
                tick={{ fontSize: 10.5, fill: "var(--muted)" }}
              />
              <Tooltip
                contentStyle={{ background: "var(--surface)", border: "1px solid var(--line)", borderRadius: 5, fontSize: 12.5 }}
                labelFormatter={(l) => at(Number(l))}
                formatter={(v, name) => [v == null ? "—" : s.fmt(Number(v)), s.second && name === s.second.key ? s.second.label : (s.firstLabel ?? s.title)]}
              />
              {s.line && <ReferenceLine y={s.line.at} stroke="var(--warn)" strokeDasharray="4 3" />}
              {s.second && <Area dataKey={s.second.key} type="linear" stroke="var(--line-strong)" strokeWidth={1.2} fill="none" connectNulls={false} isAnimationActive={false} dot={false} />}
              <Area dataKey={s.key} type="linear" stroke="var(--ink)" strokeWidth={1.4} fill="var(--ink)" fillOpacity={0.06} connectNulls={false} isAnimationActive={false} dot={false} />
            </AreaChart>
          </ResponsiveContainer>
        )}
      </div>
    </figure>
  );
}
