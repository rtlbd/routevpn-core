import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Area, AreaChart, CartesianGrid, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { summarize } from "@/lib/nodemetrics";
import { cx } from "@/ui";

/** A chart row: the bucket's start (ms) and its figures, null in a gap. */
export type MetricRow = { t: number };
type NumKey<R> = { [K in keyof R]: R[K] extends number | null ? (K extends "t" ? never : K) : never }[keyof R] & string;

export type ChartSeries<R extends MetricRow> = {
  key: NumKey<R>;
  title: string;
  fmt: (v: number) => string;
  /** Upper bound of the y axis; the data's maximum when not given. */
  max?: number;
  /** A dashed warning line with its label. */
  line?: { at: number; label: string };
  /** A second, lighter series drawn under the first. */
  second?: { key: NumKey<R>; label: string };
  firstLabel?: string;
  /** A wider y axis, for byte figures. */
  wide?: boolean;
};

/** Axis ticks (time of day, or the date for ranges of days) and tooltip times in the reader's language. */
export function useChartTime(byDay: boolean) {
  const { i18n } = useTranslation();
  const locale = i18n.language === "bn" ? "bn-BD" : "en-GB";
  const tick = (ms: number) =>
    new Intl.DateTimeFormat(locale, byDay ? { day: "numeric", month: "short" } : { hour: "2-digit", minute: "2-digit" }).format(new Date(ms));
  const at = (ms: number) => new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }).format(new Date(ms));
  return { tick, at };
}

/** The period buttons in a charts panel's header. */
export function RangeSwitch<T extends string>({ ranges, value, onChange, label, text }: { ranges: readonly T[]; value: T; onChange: (r: T) => void; label: string; text: (r: T) => string }) {
  return (
    <div role="group" aria-label={label} className="inline-flex overflow-hidden rounded-[var(--radius)] border border-line-strong">
      {ranges.map((r) => (
        <button
          key={r}
          type="button"
          aria-pressed={value === r}
          onClick={() => onChange(r)}
          className={cx("h-8 min-w-11 px-3 text-[13px] [&+&]:border-l [&+&]:border-line-strong", value === r ? "bg-ink text-surface" : "text-ink-2 hover:bg-surface-2")}
        >
          {text(r)}
        </button>
      ))}
    </div>
  );
}

/**
 * One small area chart with its latest, average and highest value; lines
 * break at gaps (rows of nulls). Shared by the node and System pages.
 */
export function MetricChart<R extends MetricRow>({
  series: s,
  rows,
  domain,
  tick,
  at,
  missing,
  className,
}: {
  series: ChartSeries<R>;
  rows: R[];
  domain: [number, number];
  tick: (ms: number) => string;
  at: (ms: number) => string;
  /** Said in place of the figures when the series has no value. */
  missing: string;
  className?: string;
}) {
  const { t } = useTranslation();
  const values = rows.map((r) => r[s.key] as number | null);
  const sum = summarize(values);
  const high = s.line && sum && sum.max > s.line.at;
  let header: ReactNode = <span className="text-muted">{missing}</span>;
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
                width={s.wide ? 64 : 44}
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
