import { Bar, BarChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { bytes } from "@/lib/format";
import { Button, ErrorNote } from "@/ui";

// Fixed bar heights (percent) for the skeleton, so it does not jump between renders.
const SKELETON_BARS = [38, 52, 30, 64, 46, 70, 34, 58, 42, 76, 50, 28, 62, 44, 68, 36, 54, 72, 40, 60, 32, 66, 48, 74, 38, 56, 44, 70, 52, 62];

/** The chart's shape (legend, bars, baseline) while usage loads. */
function UsageChartSkeleton() {
  const { t } = useTranslation();
  return (
    <div aria-busy="true">
      <span className="sr-only" role="status">
        {t("common.loading")}
      </span>
      <div aria-hidden>
        <div className="mb-2 flex gap-4">
          <span className="h-3 w-20 rounded-[var(--radius-sm)] bg-surface-2 motion-safe:animate-pulse" />
          <span className="h-3 w-16 rounded-[var(--radius-sm)] bg-surface-2 motion-safe:animate-pulse" />
        </div>
        <div className="flex h-48 items-end gap-[2px] border-b border-line pb-px pl-16">
          {SKELETON_BARS.map((h, i) => (
            <span key={i} className="flex-1 rounded-t-[1px] bg-surface-2 motion-safe:animate-pulse" style={{ height: `${h}%` }} />
          ))}
        </div>
      </div>
    </div>
  );
}

/**
 * Daily download and upload, summed over devices, for the last 30 days.
 * Days without traffic are shown as zero so gaps read as gaps.
 *
 * Pass the query's `error` and `refetch` so a failure shows the API's error
 * with a retry. Without them, missing data after loading still reads as a
 * failure rather than as "no traffic".
 */
export function UsageChart({
  days,
  loading,
  error,
  onRetry,
}: {
  days: Schemas["UsageDay"][] | undefined;
  loading?: boolean;
  error?: unknown;
  onRetry?: () => void;
}) {
  const { t, i18n } = useTranslation();
  if (loading && !days) return <UsageChartSkeleton />;
  if (!days) {
    return (
      <div className="flex flex-col items-start gap-3">
        <ErrorNote error={error ?? new Error("usage unavailable")} className="w-full" />
        {onRetry && (
          <Button size="sm" onClick={onRetry}>
            {t("common.retry")}
          </Button>
        )}
      </div>
    );
  }
  const byDay = new Map<string, { rx: number; tx: number }>();
  for (const d of days) {
    const v = byDay.get(d.day) ?? { rx: 0, tx: 0 };
    v.rx += d.rx_bytes;
    v.tx += d.tx_bytes;
    byDay.set(d.day, v);
  }
  const data: { day: string; rx: number; tx: number }[] = [];
  const today = new Date();
  for (let i = 29; i >= 0; i--) {
    const d = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() - i)).toISOString().slice(0, 10);
    data.push({ day: d, ...(byDay.get(d) ?? { rx: 0, tx: 0 }) });
  }
  const total = data.reduce((a, d) => a + d.rx + d.tx, 0);
  if (total === 0) return <div className="grid h-20 place-items-center text-sm text-muted md:h-48">{t("overview.noTraffic")}</div>;
  const fmtDay = (d: string) =>
    new Intl.DateTimeFormat(i18n.language === "bn" ? "bn-BD" : "en-GB", { day: "numeric", month: "short", timeZone: "UTC" }).format(new Date(d));
  return (
    <div>
      <div className="mb-2 flex gap-4 text-[12.5px] text-muted">
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 rounded-[1px] bg-ink" /> {t("usage.download")}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 rounded-[1px] bg-line-strong" /> {t("usage.upload")}
        </span>
      </div>
      <div className="h-48">
        <ResponsiveContainer width="100%" height="100%">
          <BarChart data={data} margin={{ top: 4, right: 0, bottom: 0, left: 0 }} barCategoryGap={2}>
            <XAxis dataKey="day" tickFormatter={fmtDay} tickLine={false} axisLine={false} interval="preserveStartEnd" minTickGap={24} tick={{ fontSize: 11, fill: "var(--muted)" }} />
            <YAxis tickFormatter={(v: number) => bytes(v)} tickLine={false} axisLine={false} width={64} tick={{ fontSize: 11, fill: "var(--muted)" }} />
            <Tooltip
              cursor={{ fill: "var(--surface-2)" }}
              contentStyle={{ background: "var(--surface)", border: "1px solid var(--line)", borderRadius: 5, fontSize: 12.5 }}
              labelFormatter={(l) => fmtDay(String(l))}
              formatter={(v, name) => [bytes(Number(v)), name === "tx" ? t("usage.download") : t("usage.upload")]}
            />
            {/* tx is what the node sent to the client (its download); rx what it received. */}
            <Bar dataKey="tx" stackId="a" fill="var(--ink)" isAnimationActive={false} />
            <Bar dataKey="rx" stackId="a" fill="var(--line-strong)" isAnimationActive={false} />
          </BarChart>
        </ResponsiveContainer>
      </div>
    </div>
  );
}
