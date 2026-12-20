import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { bytes, date, dateTime, decimal2, num, regionName, relative } from "@/lib/format";
import { isFleetNode } from "@/lib/nodefleet";
import { diskPercent, isDiskHigh, isLoadHigh } from "@/lib/nodemetrics";
import { inSetup } from "@/lib/nodesetup";
import { Badge, Button, Copy, cx, DataTable, DefList, Dialog, DialogActions, Empty, ErrorNote, Field, Input, PageHeader, Panel, Stat, StatRow, useToast } from "@/ui";
import { BackLink } from "../reseller/Customer";
import { Status } from "../status";
import { ActionButton } from "./common";
import { NodeCharts } from "./NodeCharts";
import { FleetAlerts, NodeFleetPanel, useAlsoRemoved } from "./NodeFleet";
import { Latency, latencyOf, NodeForm } from "./Nodes";
import { ProbeDetails, SetupPanel } from "./NodeSetup";
import { NodeSyncPanel, SyncAlerts } from "./NodeSync";
import { NodeSystem, uptime } from "./NodeSystem";
import { PeerTable } from "./Peers";

const TABS = ["summary", "charts", "system", "peers", "heartbeats", "certificates"] as const;

export default function Node() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const navigate = useNavigate();
  const { nodeId } = useParams({ strict: false }) as { nodeId: string };
  const [editing, setEditing] = useState(false);
  // Phones show one section at a time; wide screens show them all.
  const [tab, setTab] = useState<(typeof TABS)[number]>("summary");
  const section = (name: typeof tab) => (tab === name ? "" : "hidden md:block");
  const q = useQuery({
    queryKey: ["admin", "node", nodeId],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}", { params: { path: { nodeID: nodeId } } })).then((r) => r.data),
    refetchInterval: 30_000,
  });
  const n = q.data;
  const path = { params: { path: { nodeID: nodeId } } };
  // Draining or disabling a fleet node removes its installations too.
  const alsoRemoved = useAlsoRemoved(n);
  const withFleet = (body: string) =>
    alsoRemoved ? (
      <>
        <p>{body}</p>
        <p className="mt-2">{alsoRemoved}</p>
      </>
    ) : (
      body
    );
  const fleetNode = n != null && isFleetNode(n);
  const inv = [["admin", "node", nodeId], ["admin", "nodes"]];
  const hb = n?.latest_heartbeat;
  const host = hb?.host ?? null;
  const cores = n?.system?.cpu_cores ?? null;
  const disk = diskPercent(host?.disk_used_bytes, host?.disk_total_bytes);
  // A decommissioned node is kept for history only: no actions.
  const gone = n?.decommissioned_at != null;
  const states = n && !gone && can("nodes:write") && (
    <>
      {n.admin_state !== "enabled" && (
        <ActionButton label={t("nodes.enable")} title={t("nodes.enableTitle", { name: n.name })} body={t("nodes.enableBody")} reason reasonRequired={false} variant="primary"
          action={(reason) => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/enable", { ...path, body: reason ? { reason } : {} }))} invalidate={inv} />
      )}
      {n.admin_state === "enabled" && (
        <ActionButton label={t("nodes.drain")} title={t("nodes.drainTitle", { name: n.name })} body={withFleet(t("nodes.drainBody"))} reason reasonRequired={false}
          action={(reason) => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/drain", { ...path, body: reason ? { reason } : {} }))} invalidate={inv} />
      )}
      {n.admin_state !== "maintenance" && (
        <ActionButton label={t("nodes.maintenance")} title={t("nodes.maintenanceTitle", { name: n.name })} body={t("nodes.maintenanceBody")} reason reasonRequired={false}
          action={(reason) => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/maintenance", { ...path, body: reason ? { reason } : {} }))} invalidate={inv} />
      )}
      {n.admin_state !== "disabled" && (
        <ActionButton label={t("nodes.disable")} variant="danger" title={t("nodes.disableTitle", { name: n.name })} body={withFleet(t("nodes.disableBody"))} reason reasonRequired={false}
          action={(reason) => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/disable", { ...path, body: reason ? { reason } : {} }))} invalidate={inv} />
      )}
    </>
  );
  const decommission = n && !gone && can("nodes:write") && can("nodes:enrol") && (n.admin_state !== "enabled" ? (
    <ActionButton label={t("decommission.action")} variant="danger" title={t("decommission.title", { name: n.name })}
      body={<p className="rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-danger">{t("decommission.body")}</p>}
      reason confirm={t("decommission.confirm")} done={t("decommission.done")}
      action={(reason) => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/decommission", { ...path, body: { reason } }))} invalidate={inv} />
  ) : (
    <p className="basis-full text-sm text-muted">{t("decommission.enabledHint")}</p>
  ));
  // Only a node no customer used can be deleted: one that never enrolled, or
  // a decommissioned one, without any connection. The API decides; the
  // connection list only hides a button that would be refused.
  const mayDelete = n != null && can("nodes:write") && can("nodes:enrol") && (gone || n.enrolment_status === "pending");
  const peers = useQuery({
    queryKey: ["admin", "peers", { node_id: nodeId, any: true }],
    queryFn: () => unwrap(api.GET("/api/v1/admin/peers", { params: { query: { node_id: nodeId, limit: 1 } } })).then((r) => r.data),
    enabled: mayDelete && can("peers:read"),
  });
  const remove = mayDelete && !(peers.data && peers.data.length > 0) && (
    <ActionButton label={t("nodeDelete.action")} variant="danger" title={t("nodeDelete.title", { name: n.name })}
      body={<p className="rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-danger">{t(gone ? "nodeDelete.bodyRetired" : "nodeDelete.bodyPending")}</p>}
      confirm={t("nodeDelete.confirm")} done={t("nodeDelete.done")}
      action={() => unwrap(api.DELETE("/api/v1/admin/nodes/{nodeID}", path))} invalidate={[["admin", "nodes"]]}
      onDone={() => void navigate({ to: "/admin/nodes" })} />
  );
  return (
    <>
      <PageHeader
        back={<BackLink to="/admin/nodes" label={t("nav.nodes")} />}
        title={n?.name ?? "…"}
        description={n && `${n.city}, ${regionName(n.country_code)} · ${n.public_host}:${n.vpn_port}`}
        actions={n && !gone && can("nodes:write") && <Button onClick={() => setEditing(true)}>{t("common.edit")}</Button>}
      />
      {n && (
        <>
          <div className="mb-4 flex flex-wrap items-center gap-2">
            {n.enrolment_status === "pending" ? <Badge tone="info">{t("nodes.notEnrolled")}</Badge> : <Status value={n.health} />}
            {n.decommissioned_at ? <Badge tone="neutral">{t("decommission.badge")}</Badge> : <Status value={n.admin_state} />}
            <SyncAlerts n={n} />
            <FleetAlerts n={n} />
            {n.health_reason && <span className="text-sm text-muted">{t(`admin.healthReason.${n.health_reason}`)}</span>}
            {n.decommissioned_at ? (
              <span className="text-sm text-muted">
                {t("decommission.since", { when: dateTime(n.decommissioned_at) })}
                {n.decommission_reason && ` · ${n.decommission_reason}`}
              </span>
            ) : (
              n.admin_state_reason && <span className="text-sm text-muted">· {n.admin_state_reason}</span>
            )}
          </div>
          {!gone && (inSetup(n) ? <SetupPanel node={n} /> : n.enrolment_status === "pending" && can("nodes:enrol") && <Enrol node={n} />)}
          <StatRow cols={4}>
            {fleetNode ? (
              <Stat label={t("nodes.peers")} value={hb ? num(hb.active_peers) : "—"} sub={t("nodes.fleet.peersSub")} />
            ) : (
              <Stat label={t("nodes.peers")} value={hb ? `${num(hb.active_peers)} / ${num(n.max_peers)}` : "—"} />
            )}
            <Stat label={t("nodes.cpu")} value={hb ? `${num(Math.round(hb.cpu_percent))}%` : "—"} sub={cores ? t("nodes.cores", { count: cores, n: num(cores) }) : undefined} />
            <Stat
              label={t("nodes.memoryStat")}
              value={hb && hb.memory_total_bytes ? `${num(Math.round((hb.memory_used_bytes / hb.memory_total_bytes) * 100))}%` : "—"}
              sub={hb ? t("nodes.usedOf", { used: bytes(hb.memory_used_bytes), total: bytes(hb.memory_total_bytes) }) : undefined}
            />
            <Stat label={t("nodes.throughput")} value={hb ? `${bytes(hb.tx_bytes_per_second)}/s` : "—"} sub={hb ? t("nodes.inbound", { v: `${bytes(hb.rx_bytes_per_second)}/s` }) : undefined} />
            <Stat label={t("nodes.lastSeen")} value={n.last_heartbeat_at ? relative(n.last_heartbeat_at) : t("nodes.never")} sub={hb ? t("nodes.uptime", { v: uptime(hb.uptime_seconds) }) : undefined} />
            <Stat label={t("nodes.latency")} value={<Latency ms={latencyOf(n)} />} sub={t("nodes.toCore")} />
            <Stat
              label={t("nodes.load")}
              value={host ? decimal2(host.load_1m) : "—"}
              tone={isLoadHigh(host?.load_1m, cores) ? "warn" : undefined}
              sub={host ? t("nodes.loadSub", { m5: decimal2(host.load_5m), m15: decimal2(host.load_15m) }) : undefined}
            />
            <Stat
              label={t("nodes.disk")}
              value={disk == null ? "—" : `${num(Math.round(disk))}%`}
              tone={isDiskHigh(disk) ? "warn" : undefined}
              sub={host ? t("nodes.usedSlash", { used: bytes(host.disk_used_bytes), total: bytes(host.disk_total_bytes) }) : undefined}
            />
          </StatRow>
          {(states || decommission || remove) && (
            <div className="mt-4 hidden flex-wrap gap-2 md:flex">
              {states}
              {decommission}
              {remove}
            </div>
          )}
          {states && <div className="mt-4 grid grid-cols-2 gap-2 md:hidden [&>button]:w-full">{states}</div>}

          <div className="sticky top-13 z-20 -mx-4 mt-5 border-b border-line bg-bg px-4 sm:-mx-6 sm:px-6 md:hidden" role="tablist" aria-label={t("nodes.sections")}>
            <div className="-mb-px flex gap-1 overflow-x-auto">
              {TABS.map((name) => (
                <button
                  key={name}
                  type="button"
                  role="tab"
                  aria-selected={tab === name}
                  onClick={() => setTab(name)}
                  className={cx(
                    "h-11 shrink-0 border-b-2 px-3 text-[14px]",
                    tab === name ? "border-ink font-medium text-ink" : "border-transparent text-muted",
                  )}
                >
                  {t(`nodes.tab.${name}`)}
                </button>
              ))}
            </div>
          </div>

          <div className="mt-5 grid gap-5 xl:grid-cols-[3fr_2fr] xl:items-start">
            <NodeCharts nodeId={n.id} cores={cores} className={section("charts")} />
            <NodeSystem node={n} className={section("system")} />
          </div>

          <div className={cx("mt-5 grid gap-5 lg:grid-cols-2", tab !== "summary" && "hidden md:grid")}>
            <Panel title={t("nodes.details")}>
              <DefList
                items={[
                  [t("nodes.region"), <span className="font-mono">{n.region_code}</span>],
                  [t("adminPlans.tier"), n.tiers.join(", ") || "—"],
                  [t("nodes.bandwidth"), num(n.bandwidth_mbps)],
                  [t("nodes.agent"), n.agent_version ?? "—"],
                  [t("nodes.enrolled"), n.enrolled_at ? date(n.enrolled_at) : "—"],
                  [t("nodes.engine"), n.engine ? <span className="font-mono text-[12.5px]">{n.engine.kind} · {n.engine.listen_port}</span> : "—"],
                  ...(n.engine ? [[t("nodes.serverKey"), <Copy value={n.engine.server_public_key} display={n.engine.server_public_key.slice(0, 16) + "…"} />] as [string, ReactNode]] : []),
                ]}
              />
              {n.enrolment_status === "enrolled" && <ProbeDetails node={n} />}
              {!gone && can("nodes:write") && n.enrolment_status === "enrolled" && (
                <div className="mt-4 flex flex-wrap gap-2">
                  <ActionButton size="sm" label={t("nodes.reconcile")} title={t("nodes.reconcile")} body={n.sync ? t("nodes.reconcileBodySync") : t("nodes.reconcileBody")}
                    action={() => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/reconcile", path))} invalidate={[]} done={n.sync ? t("nodes.reconcileQueuedSync") : t("nodes.reconcileQueued")} />
                  {can("nodes:enrol") && <Enrol node={n} again />}
                </div>
              )}
            </Panel>
            <div className="flex flex-col gap-5">
              <NodeSyncPanel node={n} readAt={q.dataUpdatedAt} />
              <NodeFleetPanel node={n} />
              <Pools node={n} readOnly={gone} fleet={fleetNode} />
            </div>
          </div>
          {(decommission || remove) && (
            <Panel title={t("nodes.danger")} className={cx("mt-5 md:hidden", tab !== "summary" && "hidden")}>
              <div className="flex flex-col gap-2 [&>button]:w-full">
                {decommission}
                {remove}
              </div>
            </Panel>
          )}
          <div className={section("heartbeats")}>
            <Heartbeats nodeId={n.id} />
          </div>
          <Panel title={t("nav.peers")} flush className={cx("mt-5", section("peers"))}>
            <NodePeers nodeId={n.id} />
          </Panel>
          <div className={section("certificates")}>
            <Certificates nodeId={n.id} />
          </div>
        </>
      )}
      {q.error && <ErrorNote error={q.error} />}
      {editing && n && <NodeForm node={n} onClose={() => setEditing(false)} />}
    </>
  );
}

function Enrol({ node, again }: { node: Schemas["Node"]; again?: boolean }) {
  const { t } = useTranslation();
  const [tok, setTok] = useState<Schemas["NodeEnrolmentToken"] | null>(null);
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/enrolment-token", { params: { path: { nodeID: node.id } } })).then((r) => r.data),
    onSuccess: setTok,
  });
  const cmd = tok && `routevpn-agent enrol --token ${tok.token}`;
  const button = (
    <Button size={again ? "sm" : "md"} variant={again ? "secondary" : "primary"} busy={m.isPending} onClick={() => m.mutate()}>
      {again ? t("nodes.reEnrol") : t("nodes.issueToken")}
    </Button>
  );
  return (
    <>
      {again ? button : (
        <Panel className="mb-4">
          <p className="text-sm text-ink-2">{t("nodes.enrolLead")}</p>
          <div className="mt-3">{button}</div>
          <ErrorNote error={m.error} />
        </Panel>
      )}
      {tok && cmd && (
        <Dialog open onOpenChange={(o) => !o && setTok(null)} title={t("nodes.tokenTitle")}>
          <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("nodes.tokenOnce", { when: dateTime(tok.expires_at) })}</p>
          <pre className="mt-3 overflow-x-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[12.5px] whitespace-pre-wrap break-all">{cmd}</pre>
          <div className="mt-3"><Copy value={cmd} display={t("nodes.copyCommand")} className="font-sans text-sm" /></div>
          <DialogActions><Button onClick={() => setTok(null)}>{t("common.done")}</Button></DialogActions>
        </Dialog>
      )}
    </>
  );
}

/**
 * The node's own address pools. A fleet node takes its addresses from the
 * fleet range (VPN settings), so it gets no pool of its own here.
 */
function Pools({ node, readOnly, fleet }: { node: Schemas["Node"]; readOnly?: boolean; fleet?: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const pools = useQuery({
    queryKey: ["admin", "node", node.id, "pools"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}/ip-pools", { params: { path: { nodeID: node.id } } })).then((r) => r.data),
  });
  const engine = node.engine?.engine_id;
  return (
    <Panel title={t("nodes.pools")} flush actions={engine && !readOnly && !fleet && can("nodes:write") && <SetPool nodeId={node.id} engineId={engine} />}>
      <DataTable
        rows={pools.data}
        loading={pools.isLoading}
        error={pools.error}
        onRetry={() => void pools.refetch()}
        rowKey={(p) => `${p.engine_id}/${p.family}`}
        columns={[
          { key: "c", header: "CIDR", primary: true, cell: (p) => <span className="font-mono">{p.cidr}</span> },
          { key: "f", header: t("nodes.family"), cell: (p) => `IPv${p.family}` },
          { key: "u", header: t("nodes.inUse"), numeric: true, cell: (p) => `${num(p.live)} / ${num(p.size)}` },
          { key: "q", header: t("nodes.quarantined"), numeric: true, cell: (p) => num(p.quarantined) },
        ]}
        empty={<Empty title={t("nodes.noPools")}>{fleet ? t("nodes.fleet.poolsBody") : engine ? t("nodes.noPoolsBody") : t("nodes.noEngine")}</Empty>}
      />
    </Panel>
  );
}

function SetPool({ nodeId, engineId }: { nodeId: string; engineId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [family, setFamily] = useState<"ipv4" | "ipv6">("ipv4");
  const [cidr, setCidr] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.PUT("/api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}", { params: { path: { nodeID: nodeId, engineID: engineId, family } }, body: { cidr: cidr.trim() } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["admin", "node", nodeId, "pools"] });
      toast(t("common.saved"));
      setOpen(false);
    },
  });
  return (
    <>
      <Button size="sm" onClick={() => setOpen(true)}>{t("nodes.setPool")}</Button>
      <Dialog open={open} onOpenChange={setOpen} title={t("nodes.setPool")}>
        <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); m.mutate(); }}>
          <div className="grid grid-cols-[7rem_1fr] gap-3">
            <Field label={t("nodes.family")}>
              {(p) => (
                <select {...p} value={family} onChange={(e) => setFamily(e.target.value as "ipv4" | "ipv6")} className="h-10 rounded-[var(--radius)] border border-line-strong bg-surface px-2 text-sm">
                  <option value="ipv4">IPv4</option>
                  <option value="ipv6">IPv6</option>
                </select>
              )}
            </Field>
            <Field label="CIDR" hint={t("nodes.cidrHint")}>{(p) => <Input {...p} value={cidr} onChange={(e) => setCidr(e.target.value)} required className="font-mono" placeholder={family === "ipv4" ? "10.8.0.0/22" : "fd86:ea04::/112"} />}</Field>
          </div>
          <ErrorNote error={m.error} />
          <DialogActions>
            <Button onClick={() => setOpen(false)}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={m.isPending}>{t("common.save")}</Button>
          </DialogActions>
        </form>
      </Dialog>
    </>
  );
}

function Heartbeats({ nodeId }: { nodeId: string }) {
  const { t } = useTranslation();
  const q = useQuery({
    queryKey: ["admin", "node", nodeId, "heartbeats"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}/heartbeats", { params: { path: { nodeID: nodeId }, query: { limit: 10 } } })).then((r) => r.data),
    refetchInterval: 30_000,
  });
  return (
    <Panel title={t("nodes.heartbeats")} flush className="mt-5">
      <DataTable
        rows={q.data}
        loading={q.isLoading}
        error={q.error}
        onRetry={() => void q.refetch()}
        rowKey={(h) => h.received_at}
        columns={[
          { key: "at", header: t("common.date"), primary: true, cell: (h) => dateTime(h.received_at) },
          { key: "e", header: t("nodes.engine"), cell: (h) => <span className="flex flex-col"><Status value={h.engine_status} />{h.engine_message && <span className="text-[12.5px] text-muted">{h.engine_message}</span>}</span> },
          { key: "p", header: t("nodes.peers"), numeric: true, cell: (h) => num(h.active_peers) },
          { key: "c", header: t("nodes.cpu"), numeric: true, cell: (h) => `${Math.round(h.cpu_percent)}%` },
          { key: "l", header: t("nodes.latency"), numeric: true, cell: (h) => <Latency ms={h.round_trip_ms} /> },
          { key: "t", header: t("nodes.throughput"), numeric: true, desktopOnly: true, cell: (h) => `${bytes(h.tx_bytes_per_second)}/s` },
        ]}
        empty={<Empty title={t("nodes.noHeartbeats")} />}
      />
    </Panel>
  );
}

function NodePeers({ nodeId }: { nodeId: string }) {
  const q = useQuery({
    queryKey: ["admin", "peers", { node_id: nodeId }],
    queryFn: () => unwrap(api.GET("/api/v1/admin/peers", { params: { query: { node_id: nodeId, status: "live", limit: 50 } } })).then((r) => r.data),
  });
  return <PeerTable rows={q.data} loading={q.isLoading} error={q.error} onRetry={() => void q.refetch()} />;
}

function Certificates({ nodeId }: { nodeId: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const q = useQuery({
    queryKey: ["admin", "node", nodeId, "certs"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}/certificates", { params: { path: { nodeID: nodeId } } })).then((r) => r.data),
  });
  return (
    <Panel title={t("nodes.certificates")} flush className="mt-5">
      <DataTable
        rows={q.data}
        loading={q.isLoading}
        error={q.error}
        onRetry={() => void q.refetch()}
        rowKey={(c) => c.id}
        columns={[
          { key: "s", header: t("nodes.serial"), primary: true, cell: (c) => <span className="font-mono text-[12.5px]">{c.serial.slice(0, 16)}</span> },
          { key: "v", header: t("nodes.validUntil"), cell: (c) => date(c.not_after) },
          { key: "via", header: t("nodes.issuedVia"), cell: (c) => t(`nodes.via.${c.issued_via}`) },
          { key: "st", header: t("common.status"), cell: (c) => <Status value={c.status} /> },
          {
            key: "x",
            header: <span className="sr-only">{t("common.actions")}</span>,
            cell: (c) =>
              c.status === "active" && can("nodes:enrol") && (
                <ActionButton size="sm" variant="danger" label={t("admin.revoke")} title={t("nodes.revokeCert")} body={t("nodes.revokeCertBody")}
                  action={() => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/certificates/{certificateID}/revoke", { params: { path: { nodeID: nodeId, certificateID: c.id } } }))}
                  invalidate={[["admin", "node", nodeId]]} />
              ),
          },
        ]}
        empty={<Empty title={t("nodes.noCerts")} />}
      />
    </Panel>
  );
}
