import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { bytes, decimal2, num } from "@/lib/format";
import { chartRows, type ChartRow } from "@/lib/nodemetrics";
import { Button, cx, Empty, ErrorNote, Panel } from "@/ui";
import { MetricChart, RangeSwitch, useChartTime, type ChartSeries } from "./MetricChart";
import { HIGH_LATENCY_MS } from "./Nodes";

const RANGES = ["1h", "24h", "7d"] as const;
type Range = (typeof RANGES)[number];

type Series = ChartSeries<ChartRow>;

/**
 * The node's heartbeats over time, averaged per bucket by the API
 * (GET /admin/nodes/{id}/metrics). One small chart per figure; lines break
 * where the node did not report.
 */
export function NodeCharts({ nodeId, cores, className }: { nodeId: string; cores: number | null; className?: string }) {
  const { t } = useTranslation();
  const [range, setRange] = useState<Range>("24h");
  const q = useQuery({
    queryKey: ["admin", "node", nodeId, "metrics", range],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}/metrics", { params: { path: { nodeID: nodeId }, query: { range } } })).then((r) => r.data),
    refetchInterval: 60_000,
  });
  const d = q.data;
  const rows = d ? chartRows(d.points, d.step_seconds) : [];
  const { tick, at } = useChartTime(range === "7d");
  const memMax = Math.max(0, ...rows.map((r) => r.memTotal ?? 0));
  const pct = (v: number) => `${num(Math.round(v))}%`;
  const series: Series[] = [
    { key: "cpu", title: t("nodes.charts.cpu"), fmt: pct, max: 100 },
    { key: "mem", title: t("nodes.charts.memory"), fmt: (v) => bytes(v), max: memMax || undefined, wide: true },
    { key: "tx", title: t("nodes.charts.throughput"), fmt: (v) => `${bytes(v)}/s`, firstLabel: t("nodes.charts.sent"), second: { key: "rx", label: t("nodes.charts.received") }, wide: true },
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
        <RangeSwitch ranges={RANGES} value={range} onChange={setRange} label={t("nodes.charts.period")} text={(r) => t(`nodes.charts.range.${r}`)} />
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
              <MetricChart
                key={s.key}
                series={s}
                rows={rows}
                domain={[Date.parse(d.from), Date.parse(d.to)]}
                tick={tick}
                at={at}
                missing={t("nodes.charts.notReported")}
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
