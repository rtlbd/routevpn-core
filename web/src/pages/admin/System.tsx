import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { bytes, dateTime, decimal2, num, relative } from "@/lib/format";
import { isDiskHigh } from "@/lib/nodemetrics";
import { newestAgent, percentOf, schemaPending, systemChartRows, systemIssues, systemIssueTab, SYSTEM_TABS as TABS, type SystemChartRow, type SystemIssue, type SystemOverview, type SystemTab } from "@/lib/system";
import { APP_VERSION, releasesDiffer, sameVersion } from "@/lib/version";
import { Badge, Button, Copy, cx, DefList, Empty, ErrorNote, PageHeader, Panel, Stat, StatRow } from "@/ui";
import { MetricChart, RangeSwitch, useChartTime, type ChartSeries } from "./MetricChart";
import { AppSection } from "./SystemApp";
import { retryable, useSpan, useSystemOverview } from "./systemData";

const RANGES = ["1h", "24h", "7d", "30d"] as const;

type Tab = SystemTab;

type Range = (typeof RANGES)[number];

const mono = "num font-mono text-[13px]";
const dash = <span className="text-muted">—</span>;

/**
 * The Core itself for admins (system:read, ADR-0044): what needs attention,
 * the build, the server's load over time, every process, the database,
 * Valkey, the Agent versions of the nodes and the application's own
 * metrics from Prometheus.
 */
export default function System() {
  const { t } = useTranslation();
  const q = useSystemOverview();
  const s = q.data;
  return (
    <>
      <PageHeader title={t("system.title")} description={t("system.lead")} />
      {q.isLoading && (
        <p className="text-sm text-muted" role="status">
          {t("common.loading")}
        </p>
      )}
      {q.error && !s && (
        <div className="flex flex-col items-start gap-2">
          <ErrorNote error={q.error} className="w-full" reason />
          {retryable(q.error) && (
            <Button size="sm" onClick={() => void q.refetch()}>
              {t("common.retry")}
            </Button>
          )}
        </div>
      )}
      {s && (
        <>
          {q.error && <p className="mb-3 text-[13px] text-warn">{t("system.refreshFailed", { when: dateTime(s.checked_at) })}</p>}
          <Body s={s} />
        </>
      )}
    </>
  );
}

function Body({ s }: { s: SystemOverview }) {
  const { t } = useTranslation();
  const span = useSpan();
  // Durations use the API's clock, so a wrong clock on the phone does not skew them.
  const now = Date.parse(s.checked_at);
  const h = s.host;
  const mem = h ? percentOf(h.memory_used_bytes, h.memory_total_bytes) : null;
  const disk = h ? percentOf(h.disk_used_bytes, h.disk_total_bytes) : null;
  const pct = (v: number) => `${num(Math.round(v))}%`;
  const issues = systemIssues(s);
  const flagged = new Set(issues.map(systemIssueTab));
  const [tab, setTab] = useState<Tab>("summary");
  const section = (name: Tab) => (tab === name ? "" : "hidden md:block");
  return (
    <>
      <StatusBox issues={issues} now={now} />
      {h && (
        <StatRow>
          <Stat label={t("system.cpu")} value={pct(h.cpu_percent)} sub={t("system.cores", { count: h.cpu_cores, n: num(h.cpu_cores) })} />
          {mem != null && <Stat label={t("system.memory")} value={pct(mem)} sub={t("system.ofTotal", { v: bytes(h.memory_total_bytes) })} />}
          {disk != null && <Stat label={t("system.disk")} value={pct(disk)} sub={t("system.ofTotal", { v: bytes(h.disk_total_bytes) })} tone={isDiskHigh(disk) ? "warn" : undefined} />}
          <Stat label={t("system.uptime")} value={span(now - Date.parse(h.booted_at))} />
        </StatRow>
      )}
      <SectionTabs tab={tab} onChange={setTab} flagged={flagged} />
      <div className="mt-5 grid items-start gap-5 lg:grid-cols-2">
        <BuildPanel b={s.build} className={section("summary")} />
        <SystemCharts cores={h?.cpu_cores ?? null} className={cx("lg:row-span-2", section("charts"))} />
        <ServerPanel h={h} now={now} className={section("server")} />
        <ProcessesPanel processes={s.processes} core={s.build.version} now={now} className={section("processes")} />
        <DatabasePanel db={s.database} className={section("services")} />
        <ValkeyPanel v={s.valkey} className={section("services")} />
        <AgentsPanel agents={s.agents} className={section("services")} />
      </div>
      <AppSection className={cx("md:mt-8", section("application"))} />
    </>
  );
}

/** Phone-only tabs under the header (as on the node page); a dot marks a tab with an issue. */
function SectionTabs({ tab, onChange, flagged }: { tab: Tab; onChange: (t: Tab) => void; flagged: Set<Tab> }) {
  const { t } = useTranslation();
  return (
    <div className="sticky top-13 z-20 -mx-4 mt-5 border-b border-line bg-bg px-4 sm:-mx-6 sm:px-6 md:hidden" role="tablist" aria-label={t("system.sections")}>
      <div className="-mb-px flex gap-1 overflow-x-auto">
        {TABS.map((name) => (
          <button
            key={name}
            type="button"
            role="tab"
            aria-selected={tab === name}
            onClick={() => onChange(name)}
            className={cx("flex h-11 shrink-0 items-center gap-1.5 border-b-2 px-3 text-[14px]", tab === name ? "border-ink font-medium text-ink" : "border-transparent text-muted")}
          >
            {t(`system.tab.${name}`)}
            {flagged.has(name) && (
              <span className="size-1.5 rounded-full bg-warn" aria-label={t("system.tabFlagged")} />
            )}
          </button>
        ))}
      </div>
    </div>
  );
}

function StatusBox({ issues, now }: { issues: SystemIssue[]; now: number }) {
  const { t } = useTranslation();
  const span = useSpan();
  const text = (i: SystemIssue): string => {
    switch (i.kind) {
      case "noSample":
        return t("system.issue.noSample");
      case "schemaBehind":
        return t("system.issue.schemaBehind", { count: i.pending, n: num(i.pending) });
      case "stale":
        return t("system.issue.stale", { c: i.component, i: i.instance, t: span(now - Date.parse(i.lastSeenAt)) });
      case "versionDiffers":
        return t("system.issue.versionDiffers", { c: i.component, i: i.instance, v: i.version, core: i.core });
      case "diskHigh":
        return t("system.issue.diskHigh", { p: `${num(Math.round(i.percent))}%` });
      case "valkeyDown":
        return t("system.issue.valkeyDown");
    }
  };
  return (
    <div role="status" className={cx("mb-5 rounded-[var(--radius-md)] border bg-surface px-4 py-3", issues.length ? "border-warn" : "border-line")}>
      {issues.length ? (
        <>
          <Badge tone="warn">{t("system.issues")}</Badge>
          <ul className="mt-2 flex list-disc flex-col gap-1 pl-5 text-sm">
            {issues.map((i, n) => (
              <li key={`${i.kind}-${n}`}>{text(i)}</li>
            ))}
          </ul>
        </>
      ) : (
        <Badge tone="ok">{t("system.ok")}</Badge>
      )}
    </div>
  );
}

function BuildPanel({ b, className }: { b: Schemas["SystemBuild"]; className?: string }) {
  const { t } = useTranslation();
  return (
    <Panel title={t("system.build")} className={className}>
      <DefList
        items={[
          [t("system.core"), <span className={mono}>{b.version}</span>],
          [t("system.commit"), b.commit ? <Copy value={b.commit} display={b.commit.slice(0, 12)} /> : dash],
          [
            t("system.built"),
            b.build_time ? (
              <span>
                {dateTime(b.build_time)} <span className="text-muted">· {relative(b.build_time)}</span>
              </span>
            ) : (
              dash
            ),
          ],
          [t("system.goVersion"), <span className={mono}>{b.go_version}</span>],
          [
            t("system.dashboard"),
            <span className="flex flex-wrap items-center gap-2">
              <span className={mono}>{APP_VERSION}</span>
              {releasesDiffer(APP_VERSION, b.version) && <Badge tone="warn">{t("system.differs")}</Badge>}
            </span>,
          ],
        ]}
      />
    </Panel>
  );
}

/** The worker's samples of the server over time (GET /admin/system/metrics). */
function SystemCharts({ cores, className }: { cores: number | null; className?: string }) {
  const { t } = useTranslation();
  const [range, setRange] = useState<Range>("24h");
  const q = useQuery({
    queryKey: ["admin", "system", "metrics", range],
    queryFn: () => unwrap(api.GET("/api/v1/admin/system/metrics", { params: { query: { range } } })).then((r) => r.data),
    refetchInterval: 60_000,
  });
  const d = q.data;
  const rows = d ? systemChartRows(d.points, d.step_seconds) : [];
  const { tick, at } = useChartTime(range === "7d" || range === "30d");
  const memMax = Math.max(0, ...rows.map((r) => r.memTotal ?? 0));
  const diskMax = Math.max(0, ...rows.map((r) => r.diskTotal ?? 0));
  const pct = (v: number) => `${num(Math.round(v))}%`;
  const series: ChartSeries<SystemChartRow>[] = [
    { key: "cpu", title: t("system.cpu"), fmt: pct, max: 100 },
    { key: "mem", title: t("system.memory"), fmt: (v) => bytes(v), max: memMax || undefined, wide: true },
    {
      key: "load",
      title: t("system.charts.load"),
      fmt: (v) => decimal2(v),
      ...(cores ? { line: { at: cores, label: t("system.charts.coresLine", { count: cores, n: num(cores) }) } } : {}),
    },
    { key: "disk", title: t("system.disk"), fmt: (v) => bytes(v), max: diskMax || undefined, wide: true },
  ];
  return (
    <Panel
      title={t("system.charts.title")}
      flush
      className={className}
      actions={<RangeSwitch ranges={RANGES} value={range} onChange={setRange} label={t("system.charts.period")} text={(r) => t(`system.charts.range.${r}`)} />}
    >
      {q.isLoading && !d ? (
        <div className="grid h-40 place-items-center text-sm text-muted" aria-busy="true">
          <span role="status">{t("common.loading")}</span>
        </div>
      ) : !d ? (
        <div className="flex flex-col items-start gap-3 p-4">
          <ErrorNote error={q.error ?? new Error("metrics unavailable")} className="w-full" />
          {retryable(q.error) && (
            <Button size="sm" onClick={() => void q.refetch()}>
              {t("common.retry")}
            </Button>
          )}
        </div>
      ) : rows.length === 0 ? (
        <Empty title={t("system.charts.noData")} />
      ) : (
        <>
          {series.map((s, i) => (
            <MetricChart
              key={s.key}
              series={s}
              rows={rows}
              domain={[Date.parse(d.from), Date.parse(d.to)]}
              tick={tick}
              at={at}
              missing={t("system.charts.notMeasured")}
              className={cx(i > 0 && "border-t border-line")}
            />
          ))}
          <p className="border-t border-line px-4 py-2.5 text-[12.5px] text-muted">
            {t("system.charts.foot", { step: t(`system.charts.step.${d.step_seconds}`, { defaultValue: `${d.step_seconds} s` }) })}
          </p>
        </>
      )}
    </Panel>
  );
}

function ServerPanel({ h, now, className }: { h: Schemas["SystemHost"] | null; now: number; className?: string }) {
  const { t } = useTranslation();
  if (!h) {
    return (
      <Panel title={t("system.server")} className={className}>
        <p className="text-sm text-muted">{t("system.notSampled")}</p>
      </Panel>
    );
  }
  const disk = percentOf(h.disk_used_bytes, h.disk_total_bytes);
  const high = isDiskHigh(disk);
  return (
    <Panel title={t("system.server")} className={className} actions={<span className="text-[12.5px] text-muted">{t("system.sampled", { when: relative(h.sampled_at, now) })}</span>}>
      <DefList
        items={[
          [t("system.os"), h.os_name ?? dash],
          [t("system.kernel"), <span className={mono}>{h.kernel}</span>],
          [t("system.arch"), <span className={mono}>{h.architecture}</span>],
          [
            t("system.cpuModel"),
            <span>
              {h.cpu_model && <>{h.cpu_model} <span className="text-muted">· </span></>}
              <span className={cx(h.cpu_model && "text-muted")}>{t("system.cores", { count: h.cpu_cores, n: num(h.cpu_cores) })}</span>
            </span>,
          ],
          [t("system.ram"), <span className="num">{bytes(h.memory_used_bytes)} / {bytes(h.memory_total_bytes)}</span>],
          [t("system.swap"), h.swap_total_bytes ? <span className="num">{bytes(h.swap_used_bytes)} / {bytes(h.swap_total_bytes)}</span> : <span className="text-muted">{t("system.noSwap")}</span>],
          [
            t("system.disk"),
            disk != null ? (
              <span className={cx("num", high && "text-warn")}>
                {bytes(h.disk_used_bytes)} / {bytes(h.disk_total_bytes)} ({num(Math.round(disk))}%)
              </span>
            ) : (
              <span className="text-muted">{t("system.notMeasured")}</span>
            ),
          ],
          [t("system.load"), <span className="num">{t("system.loadValue", { m1: decimal2(h.load_1m), m5: decimal2(h.load_5m), m15: decimal2(h.load_15m) })}</span>],
          [t("system.bootedAt"), dateTime(h.booted_at)],
        ]}
      />
    </Panel>
  );
}

function ProcessesPanel({ processes, core, now, className }: { processes: Schemas["SystemProcess"][]; core: string; now: number; className?: string }) {
  const { t } = useTranslation();
  const span = useSpan();
  return (
    <Panel title={t("system.processes")} flush className={className}>
      {processes.length === 0 ? (
        <p className="px-4 py-6 text-sm text-muted">{t("system.noProcesses")}</p>
      ) : (
        <ul className="divide-y divide-line">
          {processes.map((p) => (
            <li key={`${p.component}/${p.instance}`} className="px-4 py-3 text-sm">
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                <span className="font-medium">{p.component}</span>
                <span className="min-w-0 truncate font-mono text-[12px] text-muted">{p.instance}</span>
                <span className={cx(mono, "ml-auto")} title={p.commit || undefined}>
                  {p.version}
                </span>
              </div>
              <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px] text-muted">
                {p.stale ? (
                  <Badge tone="danger">{t("system.notSeen", { t: span(now - Date.parse(p.last_seen_at)) })}</Badge>
                ) : (
                  <span>{t("system.seen", { t: relative(p.last_seen_at, now) })}</span>
                )}
                {!p.stale && !sameVersion(p.version, core) && <Badge tone="warn">{t("system.differs")}</Badge>}
                <span>{t("system.procUp", { t: span(now - Date.parse(p.started_at)) })}</span>
                {p.memory_rss_bytes != null && <span className="num">{t("system.procMem", { v: bytes(p.memory_rss_bytes) })}</span>}
                <span className="num">{t("system.goroutines", { count: p.goroutines, n: num(p.goroutines) })}</span>
              </div>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

function DatabasePanel({ db, className }: { db: Schemas["SystemDatabase"]; className?: string }) {
  const { t } = useTranslation();
  const pending = schemaPending(db);
  let schemaBadge: ReactNode = <Badge tone="ok">{t("system.upToDate")}</Badge>;
  if (pending > 0) schemaBadge = <Badge tone="danger">{t("system.pending", { count: pending, n: num(pending) })}</Badge>;
  else if (db.schema_current > db.schema_latest) schemaBadge = <Badge tone="info">{t("system.ahead")}</Badge>;
  return (
    <Panel title={t("system.database")} className={className}>
      <DefList
        items={[
          [t("system.pgVersion"), <span className={mono}>{db.version}</span>],
          [t("system.dbSize"), <span className="num">{bytes(db.size_bytes)}</span>],
          [t("system.connections"), <span className="num">{num(db.connections)} / {num(db.max_connections)}</span>],
          [
            t("system.schema"),
            <span className="flex flex-wrap items-center gap-2">
              <span className="num">
                {num(db.schema_current)} / {num(db.schema_latest)}
              </span>
              {schemaBadge}
            </span>,
          ],
          [
            t("system.largest"),
            db.largest_tables.length ? (
              <ul className="flex flex-col gap-1">
                {db.largest_tables.map((x) => (
                  <li key={x.name} className="flex justify-between gap-3">
                    <span className="truncate font-mono text-[12.5px]" title={x.name}>
                      {x.name}
                    </span>
                    <span className="num shrink-0 text-muted">{bytes(x.bytes)}</span>
                  </li>
                ))}
              </ul>
            ) : (
              dash
            ),
          ],
        ]}
      />
    </Panel>
  );
}

function ValkeyPanel({ v, className }: { v: Schemas["SystemValkey"] | null; className?: string }) {
  const { t } = useTranslation();
  return (
    <Panel title={t("system.valkey")} className={className}>
      {v ? (
        <DefList
          items={[
            [t("system.ver"), <span className={mono}>{v.version}</span>],
            [
              t("system.vkMemory"),
              <span className="num">
                {bytes(v.used_memory_bytes)}
                {v.max_memory_bytes != null ? ` / ${bytes(v.max_memory_bytes)}` : <span className="text-muted"> · {t("system.noLimit")}</span>}
              </span>,
            ],
            [t("system.keys"), <span className="num">{num(v.keys)}</span>],
            [t("system.clients"), <span className="num">{num(v.connected_clients)}</span>],
          ]}
        />
      ) : (
        <p className="text-sm text-warn">{t("system.valkeyDown")}</p>
      )}
    </Panel>
  );
}

function AgentsPanel({ agents, className }: { agents: SystemOverview["agents"]; className?: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const newest = newestAgent(agents);
  return (
    <Panel
      title={t("system.agents")}
      className={className}
      actions={
        can("nodes:read") && (
          <Link to="/admin/nodes">
            <Button size="sm" variant="ghost">
              {t("system.allNodes")}
            </Button>
          </Link>
        )
      }
    >
      {agents.length === 0 ? (
        <p className="text-sm text-muted">{t("system.noAgents")}</p>
      ) : (
        <ul className="flex flex-col gap-2 text-sm">
          {agents.map((a) => (
            <li key={a.version ?? ""} className="flex flex-wrap items-center gap-2">
              {a.version ? <span className={mono}>{a.version}</span> : <span className="text-muted">{t("system.agentUnknown")}</span>}
              <span className="text-muted">{t("system.nodes", { count: a.nodes, n: num(a.nodes) })}</span>
              {a.version && newest && !sameVersion(a.version, newest) && <Badge tone="warn">{t("system.older")}</Badge>}
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}
