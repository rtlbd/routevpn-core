import { Bar, BarChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { bytes } from "@/lib/format";

/**
 * Daily download and upload, summed over devices, for the last 30 days.
 * Days without traffic are shown as zero so gaps read as gaps.
 */
export function UsageChart({ days, loading }: { days: Schemas["UsageDay"][] | undefined; loading?: boolean }) {
  const { t, i18n } = useTranslation();
  if (loading) return <div className="h-48 text-sm text-muted">{t("common.loading")}</div>;
  const byDay = new Map<string, { rx: number; tx: number }>();
  for (const d of days ?? []) {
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
