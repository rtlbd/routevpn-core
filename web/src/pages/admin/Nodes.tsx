import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, useNavigate } from "@tanstack/react-router";
import { AlertTriangle, SlidersHorizontal } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { bytes, decimal2, num, regionName, relative } from "@/lib/format";
import { fleetAttention, fleetRank, isFleetNode } from "@/lib/nodefleet";
import { diskPercent, isDiskHigh, isLoadHigh } from "@/lib/nodemetrics";
import { syncApplies, syncAttention, syncRank } from "@/lib/nodesync";
import { coordinate, coordinateText } from "@/lib/position";
import { NODE_HEALTH, NODE_STATES, validateNodesSearch } from "@/lib/search";
import { Badge, Button, cx, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, Select, Stat, StatRow } from "@/ui";
import { Status } from "../status";
import { Filters } from "./common";
import { PositionFields } from "./NodePosition";
import { SetupForm } from "./NodeSetup";
import { FleetCell } from "./NodeFleet";
import { SyncCell } from "./NodeSync";

export const nodesQuery = (filter: { health?: string; admin_state?: string; include_decommissioned?: boolean } = {}) => ({
  queryKey: ["admin", "nodes", filter],
  queryFn: () =>
    unwrap(
      api.GET("/api/v1/admin/nodes", {
        params: {
          query: {
            ...(filter.health ? { health: filter.health as (typeof NODE_HEALTH)[number] } : {}),
            ...(filter.admin_state ? { admin_state: filter.admin_state as (typeof NODE_STATES)[number] } : {}),
            ...(filter.include_decommissioned ? { include_decommissioned: true } : {}),
          },
        },
      }),
    ).then((r) => r.data),
  refetchInterval: 30_000,
});

/** Above this share of `max_peers` a node counts as highly loaded. */
const HIGH_LOAD_PCT = 85;

/**
 * Table cells shown only on wide screens: at 1280 px the node table has no
 * room for the Agent column (its version stays on the node page). Same
 * breakpoint as the load bar in `NodeLoad`.
 */
export const WIDE_ONLY = "hidden min-[1440px]:table-cell";

/** Above this round trip to the Core a node's latency is shown as high. */
export const HIGH_LATENCY_MS = 500;

/**
 * The node's latency to the Core from its latest heartbeat (the Agent's
 * previous heartbeat round trip); null when not reported, or when the node
 * stopped reporting and the figure is history.
 */
export function latencyOf(n: Schemas["Node"]): number | null {
  return currentBeat(n)?.round_trip_ms ?? null;
}

/**
 * The node's latest heartbeat while it is current: null when the node
 * stopped reporting (its figures are history) or never reported.
 */
export function currentBeat(n: Schemas["Node"]): Schemas["NodeHeartbeat"] | null {
  if (n.decommissioned_at || n.health_reason === "heartbeat_missed" || n.health === "unknown") return null;
  return n.latest_heartbeat;
}

/**
 * CPU, memory, load and disk of a reporting node in one line; load and disk
 * read "—" until its Agent reports them (0.1.3). High values carry a
 * warning sign with a text equivalent.
 */
export function HostFigures({ n }: { n: Schemas["Node"] }) {
  const { t } = useTranslation();
  const hb = currentBeat(n);
  if (!hb) return <span className="text-muted">—</span>;
  const mem = hb.memory_total_bytes ? Math.round((hb.memory_used_bytes / hb.memory_total_bytes) * 100) : null;
  const disk = diskPercent(hb.host?.disk_used_bytes, hb.host?.disk_total_bytes);
  const items: { label: string; value: string; high: boolean }[] = [
    { label: t("nodes.hostShort.cpu"), value: `${num(Math.round(hb.cpu_percent))}%`, high: false },
    { label: t("nodes.hostShort.ram"), value: mem == null ? "—" : `${num(mem)}%`, high: false },
    { label: t("nodes.hostShort.load"), value: hb.host ? decimal2(hb.host.load_1m) : "—", high: isLoadHigh(hb.host?.load_1m, n.system?.cpu_cores) },
    { label: t("nodes.hostShort.disk"), value: disk == null ? "—" : `${num(Math.round(disk))}%`, high: isDiskHigh(disk) },
  ];
  return (
    <span className="inline-flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[12.5px] text-muted">
      {items.map((i) => (
        <span key={i.label} className={cx("inline-flex items-center gap-1 whitespace-nowrap", i.high && "text-warn")} title={i.high ? t("nodes.hostWarn") : undefined}>
          {i.high && <AlertTriangle className="size-3 shrink-0" aria-hidden />}
          {i.label} <span className={cx("num font-medium", !i.high && "text-ink-2")}>{i.value}</span>
          {i.high && <span className="sr-only">({t("nodes.hostWarn")})</span>}
        </span>
      ))}
    </span>
  );
}

/** A latency in milliseconds; high values in the warning tone. */
export function Latency({ ms }: { ms: number | null | undefined }) {
  const { t } = useTranslation();
  if (ms == null) return <span className="text-muted">—</span>;
  const high = ms > HIGH_LATENCY_MS;
  return (
    <span className={cx("num", high && "text-warn")}>
      {ms < 1 ? "<1" : num(ms)} ms{high && <span className="sr-only"> ({t("nodes.latencyHigh")})</span>}
    </span>
  );
}

/**
 * Active peers of `max_peers`, with a bar. In the node table the bar shows only
 * on wide screens: at 1280 px the table has no room for it (the figures say
 * the same). A fleet node shows only the engine's peer count: fleet
 * installations do not count against `max_peers` (ADR-0048), so a share
 * of it would read as false high load.
 */
export function NodeLoad({ n, inTable }: { n: Schemas["Node"]; inTable?: boolean }) {
  const { t } = useTranslation();
  const peers = n.latest_heartbeat?.active_peers ?? 0;
  if (isFleetNode(n)) return <span className="num">{num(peers)}</span>;
  const pct = n.max_peers ? Math.min(100, Math.round((peers / n.max_peers) * 100)) : 0;
  const high = pct > HIGH_LOAD_PCT;
  return (
    <span className="inline-flex items-center gap-2">
      {high && (
        <span className="inline-flex items-center text-warn" title={t("filters.highLoadHint", { pct: num(HIGH_LOAD_PCT) })}>
          <AlertTriangle className="size-3.5 shrink-0" aria-hidden />
          <span className="sr-only">{t("filters.highLoad")}</span>
        </span>
      )}
      <span className="num">
        {num(peers)}
        <span className="text-muted">/{num(n.max_peers)}</span>
      </span>
      <span className={cx("hidden h-1.5 w-14 overflow-hidden rounded-full bg-line", inTable ? "min-[1440px]:block" : "sm:block")} aria-hidden>
        <span className={`block h-full ${high ? "bg-warn" : "bg-ink"}`} style={{ width: `${pct}%` }} />
      </span>
    </span>
  );
}

/** "Tunnel failing": the routine connection probe keeps failing (ADR-0039). */
export function TunnelFailing() {
  const { t } = useTranslation();
  return (
    <span title={t("nodes.tunnelFailingHint")}>
      <Badge tone="danger">{t("nodes.tunnelFailing")}</Badge>
    </span>
  );
}

/** The node's health, and "tunnel failing" next to it when its probes fail. */
function NodeHealth({ n }: { n: Schemas["Node"] }) {
  if (n.enrolment_status === "pending") return <Status value="pending" />;
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <Status value={n.health} />
      {n.probe.failing && <TunnelFailing />}
    </span>
  );
}

/** A node as a phone card: name and health, where and when last seen, load and state. */
function NodeCard({ n }: { n: Schemas["Node"] }) {
  const { t } = useTranslation();
  // A fleet node's peer count is no load share: its last line shows the fleet instead.
  const fleet = isFleetNode(n);
  return (
    <span className="flex flex-col gap-1.5">
      <span className="flex items-center justify-between gap-3">
        <span className="min-w-0 truncate font-medium">{n.name}</span>
        <NodeHealth n={n} />
      </span>
      <span className="truncate text-[13px] text-muted">
        {n.city} · <span className="font-mono">{n.region_code}</span> · {n.last_heartbeat_at ? relative(n.last_heartbeat_at) : t("nodes.never")}
        {latencyOf(n) != null && (
          <>
            {" · "}
            <Latency ms={latencyOf(n)} />
          </>
        )}
      </span>
      {currentBeat(n) && <HostFigures n={n} />}
      {syncApplies(n) && n.sync && (n.sync.state !== "in_sync" || n.sync.failed_peers > 0) && (
        <span className="flex flex-wrap items-center gap-1.5">
          <span className="text-[12.5px] text-muted">{t("nodes.sync.column")}</span>
          <SyncCell n={n} />
        </span>
      )}
      {fleetAttention(n) && !fleet && (
        <span className="flex flex-wrap items-center gap-1.5">
          <span className="text-[12.5px] text-muted">{t("nodes.fleet.column")}</span>
          <FleetCell n={n} />
        </span>
      )}
      <span className="flex items-center justify-between gap-3 text-[13.5px]">
        {fleet ? <FleetCell n={n} /> : <NodeLoad n={n} />}
        {n.decommissioned_at ? <Badge tone="neutral">{t("decommission.badge")}</Badge> : <Status value={n.admin_state} />}
      </span>
    </span>
  );
}

/**
 * The fleet at a glance, from the complete (never paginated) node list.
 * Load and traffic add up only nodes whose last heartbeat is current: a silent
 * node's last report is history, not load. Peers and capacity leave out
 * fleet nodes (ADR-0048): their engines count fleet installations, which
 * `max_peers` does not limit.
 */
function FleetOverview({ nodes }: { nodes: Schemas["Node"][] }) {
  const { t } = useTranslation();
  const live = nodes.filter((n) => !n.decommissioned_at);
  const enrolled = live.filter((n) => n.enrolment_status === "enrolled");
  const enabled = enrolled.filter((n) => n.admin_state === "enabled").length;
  const pending = live.length - enrolled.length;
  const failing = enrolled.filter((n) => n.probe.failing).length;
  const syncing = enrolled.filter((n) => syncAttention(n.sync)).length;
  // A node counts once, whether unhealthy, failing its connection tests, behind on its peers or all of them.
  const problems = enrolled.filter((n) => n.health === "unhealthy" || n.probe.failing || syncAttention(n.sync)).length;
  const silent = enrolled.filter((n) => n.health_reason === "heartbeat_missed").length;
  const reporting = enrolled.filter((n) => n.latest_heartbeat && n.health_reason !== "heartbeat_missed" && n.health !== "unknown");
  const sum = (f: (hb: Schemas["NodeHeartbeat"]) => number) => reporting.reduce((a, n) => a + (n.latest_heartbeat ? f(n.latest_heartbeat) : 0), 0);
  const peers = reporting.reduce((a, n) => a + (n.latest_heartbeat && !isFleetNode(n) ? n.latest_heartbeat.active_peers : 0), 0);
  const capacity = enrolled.filter((n) => n.admin_state === "enabled" && !isFleetNode(n)).reduce((a, n) => a + n.max_peers, 0);
  const pct = capacity ? Math.round((peers / capacity) * 100) : 0;
  const fleetLeftOut = enrolled.some(isFleetNode);
  const timed = enrolled.map((n) => ({ n, ms: latencyOf(n) })).filter((x): x is { n: Schemas["Node"]; ms: number } => x.ms != null);
  const average = timed.length ? Math.round(timed.reduce((a, x) => a + x.ms, 0) / timed.length) : null;
  const slowest = timed.reduce<(typeof timed)[number] | undefined>((a, x) => (!a || x.ms > a.ms ? x : a), undefined);
  return (
    <StatRow>
      <Stat label={t("nodes.overview.nodes")} value={num(live.length)} sub={t("nodes.overview.nodesSub", { enabled: num(enabled), pending: num(pending) })} />
      <Stat
        label={t("nodes.overview.problems")}
        value={num(problems)}
        tone={problems ? "danger" : undefined}
        sub={
          [
            failing && t("nodes.overview.failing", { n: num(failing) }),
            silent && t("nodes.overview.silent", { n: num(silent) }),
            syncing && t("nodes.overview.syncProblems", { count: syncing, n: num(syncing) }),
          ].filter(Boolean).join(" · ") ||
          t("nodes.overview.allReporting")
        }
      />
      <Stat
        label={t("nodes.peers")}
        value={num(peers)}
        sub={fleetLeftOut ? t("nodes.overview.capacityNoFleet", { total: num(capacity), pct: num(pct) }) : t("nodes.overview.capacity", { total: num(capacity), pct: num(pct) })}
      />
      <Stat
        label={t("nodes.throughput")}
        value={`${bytes(sum((hb) => hb.tx_bytes_per_second))}/s`}
        sub={t("nodes.inbound", { v: `${bytes(sum((hb) => hb.rx_bytes_per_second))}/s` })}
      />
      <Stat
        label={t("nodes.latency")}
        value={<Latency ms={average} />}
        sub={slowest && timed.length > 1 ? t("nodes.overview.slowest", { name: slowest.n.name, ms: num(slowest.ms) }) : average == null ? t("nodes.overview.noLatency") : t("nodes.toCore")}
      />
    </StatRow>
  );
}

const route = getRouteApi("/authed/admin/nodes");

export default function Nodes() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const navigate = useNavigate();
  const { health = "", state = "", gone = false } = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validateNodesSearch({ ...prev, ...patch }), replace: true });
  const [creating, setCreating] = useState(false);
  const nodes = useQuery(nodesQuery({ health, admin_state: state, include_decommissioned: gone }));
  // Counts for the phone's health chips come from the unfiltered list (the
  // node list is never paginated, so they are complete).
  const all = useQuery(nodesQuery({ include_decommissioned: gone }));
  const [filtering, setFiltering] = useState(false);
  const healthOf = (n: Schemas["Node"]) => (n.enrolment_status === "pending" ? "pending" : n.health);
  const count = (h: string) => all.data?.filter((n) => (h === "unknown" ? n.health === "unknown" : healthOf(n) === h)).length;
  const chips: [string, number | undefined][] = [["", all.data?.length], ["healthy", count("healthy")], ["unhealthy", count("unhealthy")], ["unknown", count("unknown")]];
  const extra = (state ? 1 : 0) + (gone ? 1 : 0);
  // The fleet column only once the fleet means something here: the mode is
  // on (nodes carry their fleet state) or an operator allowed a node.
  const fleetColumn = !!all.data?.some((n) => n.fleet !== undefined || n.fleet_enabled === true);
  return (
    <>
      <PageHeader title={t("nav.nodes")} description={<span className="hidden sm:inline">{t("nodes.lead")}</span>} actions={can("nodes:write") && <Button variant="primary" onClick={() => setCreating(true)}>{t("nodes.add")}</Button>} />
      {all.data && all.data.length > 0 && (
        <div className="mb-5">
          <FleetOverview nodes={all.data} />
        </div>
      )}
      <Panel flush>
        <div className="hidden min-h-12 flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2.5 md:flex">
          <div className="flex flex-wrap items-center gap-2">
          <Filters>
            <Select value={health} onChange={(e) => update({ health: e.target.value })} className="h-9 w-auto" aria-label={t("nodes.health")}>
              <option value="">{t("nodes.anyHealth")}</option>
              {NODE_HEALTH.map((s) => <option key={s} value={s}>{t(`status.${s}`)}</option>)}
            </Select>
            <Select value={state} onChange={(e) => update({ state: e.target.value })} className="h-9 w-auto" aria-label={t("nodes.state")}>
              <option value="">{t("nodes.anyState")}</option>
              {NODE_STATES.map((s) => <option key={s} value={s}>{t(`status.${s}`)}</option>)}
            </Select>
            <label className="flex items-center gap-2 text-[13px] text-ink-2">
              <input type="checkbox" checked={gone} onChange={(e) => update({ gone: e.target.checked || undefined })} />
              {t("decommission.show")}
            </label>
          </Filters>
          </div>
        </div>
        <div className="flex items-center gap-2 border-b border-line px-3 py-2 md:hidden">
          <div className="-my-1 flex min-w-0 flex-1 gap-1.5 overflow-x-auto py-1" role="group" aria-label={t("nodes.health")}>
            {chips.map(([h, c]) => (
              <button
                key={h || "all"}
                type="button"
                aria-pressed={health === h}
                onClick={() => update({ health: h })}
                className={cx(
                  "inline-flex h-10 shrink-0 items-center gap-1.5 rounded-full border px-3 text-[13.5px]",
                  health === h ? "border-ink bg-ink text-bg" : "border-line-strong bg-surface text-ink-2",
                )}
              >
                {h ? t(`status.${h}`) : t("nodes.all")}
                {c !== undefined && <span className="num opacity-70">{num(c)}</span>}
              </button>
            ))}
          </div>
          <Button onClick={() => setFiltering(true)} aria-label={t("nodes.filters")} className="shrink-0">
            <SlidersHorizontal size={15} aria-hidden />
            {extra > 0 && <span className="num">{num(extra)}</span>}
          </Button>
        </div>
        <DataTable
          card={(n) => <NodeCard n={n} />}
          rows={nodes.data}
          loading={nodes.isLoading}
          error={nodes.error}
          onRetry={() => void nodes.refetch()}
          rowKey={(n) => n.id}
          onRowClick={(n) => void navigate({ to: "/admin/nodes/$nodeId", params: { nodeId: n.id } })}
          columns={[
            {
              key: "name",
              header: t("nodes.node"),
              primary: true,
              sort: (n) => n.name,
              cell: (n) => (
                <span className="flex flex-col">
                  <span className="font-medium">{n.name}</span>
                  <span className="text-[12.5px] text-muted">
                    {n.city}, {regionName(n.country_code)} · <span className="font-mono">{n.region_code}</span>
                  </span>
                </span>
              ),
            },
            { key: "h", header: t("nodes.health"), sort: (n) => (n.enrolment_status === "pending" ? "pending" : n.health), cell: (n) => <NodeHealth n={n} /> },
            {
              key: "s",
              header: t("nodes.state"),
              sort: (n) => (n.decommissioned_at ? "~decommissioned" : n.admin_state),
              cell: (n) => (n.decommissioned_at ? <Badge tone="neutral">{t("decommission.badge")}</Badge> : <Status value={n.admin_state} />),
            },
            { key: "sync", header: t("nodes.sync.column"), desktopOnly: true, sort: (n) => syncRank(n), cell: (n) => <SyncCell n={n} /> },
            ...(fleetColumn ? [{ key: "fleet", header: t("nodes.fleet.column"), desktopOnly: true, sort: fleetRank, cell: (n: Schemas["Node"]) => <FleetCell n={n} /> }] : []),
            {
              key: "load",
              header: t("nodes.peers"),
              numeric: true,
              sort: (n) => (isFleetNode(n) ? null : n.max_peers ? (n.latest_heartbeat?.active_peers ?? 0) / n.max_peers : 0),
              cell: (n) => <NodeLoad n={n} inTable />,
            },
            { key: "hb", header: t("nodes.lastSeen"), desktopOnly: true, sort: (n) => (n.last_heartbeat_at ? Date.parse(n.last_heartbeat_at) : null), cell: (n) => (n.last_heartbeat_at ? relative(n.last_heartbeat_at) : t("nodes.never")) },
            // With the fleet column the table has no room at 1280 px for latency either (the overview and the node page show it).
            { key: "rtt", header: t("nodes.latency"), numeric: true, desktopOnly: true, className: fleetColumn ? WIDE_ONLY : undefined, sort: (n) => latencyOf(n), cell: (n) => <Latency ms={latencyOf(n)} /> },
            { key: "sys", header: t("nodes.tab.system"), desktopOnly: true, cell: (n) => <HostFigures n={n} /> },
            { key: "v", header: t("nodes.agent"), desktopOnly: true, className: WIDE_ONLY, cell: (n) => <span className="font-mono text-[12.5px]">{n.agent_version ?? "—"}</span> },
          ]}
          empty={<Empty title={t("nodes.none")}>{can("nodes:write") && t("nodes.noneBody")}</Empty>}
        />
      </Panel>
      <Dialog open={filtering} onOpenChange={setFiltering} title={t("nodes.filters")}>
        <div className="flex flex-col gap-4">
          <Field label={t("nodes.state")}>
            {(p) => (
              <Select {...p} value={state} onChange={(e) => update({ state: e.target.value })}>
                <option value="">{t("nodes.anyState")}</option>
                {NODE_STATES.map((s) => <option key={s} value={s}>{t(`status.${s}`)}</option>)}
              </Select>
            )}
          </Field>
          <label className="flex min-h-10 items-center gap-3 text-[15px]">
            <input type="checkbox" className="size-5" checked={gone} onChange={(e) => update({ gone: e.target.checked || undefined })} />
            {t("decommission.show")}
          </label>
          <DialogActions>
            {extra > 0 && <Button onClick={() => update({ state: "", gone: undefined })}>{t("nodes.clearFilters")}</Button>}
            <Button variant="primary" onClick={() => setFiltering(false)}>{t("nodes.showNodes")}</Button>
          </DialogActions>
        </div>
      </Dialog>
      {creating && (can("nodes:enrol")
        ? <SetupForm onClose={() => setCreating(false)} onCreated={(id) => void navigate({ to: "/admin/nodes/$nodeId", params: { nodeId: id } })} />
        : <NodeForm onClose={() => setCreating(false)} onCreated={(id) => void navigate({ to: "/admin/nodes/$nodeId", params: { nodeId: id } })} />)}
    </>
  );
}

export function NodeForm({ node, onClose, onCreated }: { node?: Schemas["Node"]; onClose: () => void; onCreated?: (id: string) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [f, setF] = useState({
    name: node?.name ?? "",
    country_code: node?.country_code ?? "",
    city: node?.city ?? "",
    region_code: node?.region_code ?? "",
    public_host: node?.public_host ?? "",
    vpn_port: String(node?.vpn_port ?? 443),
    max_peers: String(node?.max_peers ?? 250),
    bandwidth_mbps: String(node?.bandwidth_mbps ?? 1000),
    tiers: node?.tiers.join(", ") ?? "standard",
    latitude: coordinateText(node?.latitude),
    longitude: coordinateText(node?.longitude),
  });
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const body = () => ({
    name: f.name.trim(),
    country_code: f.country_code.trim().toUpperCase(),
    city: f.city.trim(),
    region_code: f.region_code.trim().toLowerCase(),
    public_host: f.public_host.trim(),
    vpn_port: Number(f.vpn_port),
    max_peers: Number(f.max_peers),
    bandwidth_mbps: Number(f.bandwidth_mbps),
    tiers: f.tiers.split(/[\s,]+/).filter(Boolean),
    // Both empty removes the position; one alone is refused by the API.
    latitude: coordinate(f.latitude),
    longitude: coordinate(f.longitude),
  });
  const m = useMutation({
    mutationFn: () =>
      node
        ? unwrap(api.PATCH("/api/v1/admin/nodes/{nodeID}", { params: { path: { nodeID: node.id } }, body: body() })).then((r) => r.data)
        : unwrap(api.POST("/api/v1/admin/nodes", { body: body() })).then((r) => r.data),
    onSuccess: (n) => {
      void qc.invalidateQueries({ queryKey: ["admin", "nodes"] });
      void qc.invalidateQueries({ queryKey: ["admin", "node", n.id] });
      onClose();
      if (!node) onCreated?.(n.id);
    },
  });
  const fe = fieldErrors(m.error);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={node ? node.name : t("nodes.add")} wide>
      <form className="grid gap-4 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); m.mutate(); }}>
        <Field label={t("roles.name")} error={fe.name}>{(p) => <Input {...p} value={f.name} onChange={set("name")} required placeholder="sg-1" />}</Field>
        <Field label={t("nodes.host")} hint={t("nodes.hostHint")} error={fe.public_host}>{(p) => <Input {...p} value={f.public_host} onChange={set("public_host")} required className="font-mono" placeholder="sg1.example.net" />}</Field>
        <Field label={t("nodes.city")} error={fe.city}>{(p) => <Input {...p} value={f.city} onChange={set("city")} required />}</Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("nodes.country")} error={fe.country_code}>{(p) => <Input {...p} value={f.country_code} onChange={set("country_code")} required maxLength={2} className="font-mono uppercase" placeholder="SG" />}</Field>
          <Field label={t("nodes.region")} error={fe.region_code}>{(p) => <Input {...p} value={f.region_code} onChange={set("region_code")} required className="font-mono" placeholder="sg" />}</Field>
        </div>
        <Field label={t("nodes.port")} error={fe.vpn_port}>{(p) => <Input {...p} type="number" min={1} max={65535} value={f.vpn_port} onChange={set("vpn_port")} required />}</Field>
        <Field label={t("nodes.maxPeers")} error={fe.max_peers}>{(p) => <Input {...p} type="number" min={1} value={f.max_peers} onChange={set("max_peers")} required />}</Field>
        <Field label={t("nodes.bandwidth")} error={fe.bandwidth_mbps}>{(p) => <Input {...p} type="number" min={1} value={f.bandwidth_mbps} onChange={set("bandwidth_mbps")} required />}</Field>
        <Field label={t("adminPlans.tier")} hint={t("nodes.tiersHint")} error={fe.tiers}>{(p) => <Input {...p} value={f.tiers} onChange={set("tiers")} className="font-mono" />}</Field>
        <PositionFields latitude={f.latitude} longitude={f.longitude} onLatitude={set("latitude")} onLongitude={set("longitude")} errors={fe} />
        <div className="sm:col-span-2">
          {!Object.keys(fe).length && <ErrorNote error={m.error} />}
          <DialogActions>
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={m.isPending}>{node ? t("common.save") : t("nodes.add")}</Button>
          </DialogActions>
        </div>
      </form>
    </Dialog>
  );
}
