import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Circle, LoaderCircle, X } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, relative } from "@/lib/format";
import { SETUP_STEPS, setupProgress, type StepState } from "@/lib/nodesetup";
import { coordinate } from "@/lib/position";
import { Button, Checkbox, Copy, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, Panel, cx } from "@/ui";
import { PositionFields } from "./NodePosition";

// One-command node setup (ADR-0030): the form that creates a node with a
// subnet the Core picks, the command to paste on the server, and the
// progress of the setup until the node is enabled.

type Setup = Schemas["NodeSetup"];

/** Create a node for the one-command setup, then show its command. */
export function SetupForm({ onClose, onCreated }: { onClose: () => void; onCreated: (id: string) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [advanced, setAdvanced] = useState(false);
  const [setup, setSetup] = useState<Setup | null>(null);
  const [f, setF] = useState({
    name: "",
    public_host: "",
    city: "",
    country_code: "",
    region_code: "",
    vpn_port: "443",
    max_peers: "1000",
    bandwidth_mbps: "1000",
    tiers: "standard",
    latitude: "",
    longitude: "",
    auto_enable: true,
  });
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const m = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/api/v1/admin/nodes/setup", {
          body: {
            name: f.name.trim(),
            public_host: f.public_host.trim(),
            city: f.city.trim(),
            country_code: f.country_code.trim().toUpperCase(),
            region_code: f.region_code.trim().toLowerCase(),
            vpn_port: Number(f.vpn_port),
            max_peers: Number(f.max_peers),
            bandwidth_mbps: Number(f.bandwidth_mbps),
            tiers: f.tiers.split(/[\s,]+/).filter(Boolean),
            latitude: coordinate(f.latitude),
            longitude: coordinate(f.longitude),
            auto_enable: f.auto_enable,
          },
        }),
      ).then((r) => r.data),
    onSuccess: (s) => {
      void qc.invalidateQueries({ queryKey: ["admin", "nodes"] });
      setSetup(s);
    },
  });
  if (setup) return <SetupCommand setup={setup} onClose={() => { onClose(); onCreated(setup.node.id); }} />;
  const fe = fieldErrors(m.error);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("nodeSetup.title")} wide>
      <p className="mb-4 text-sm text-ink-2">{t("nodeSetup.lead")}</p>
      <form className="grid gap-4 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); m.mutate(); }}>
        <Field label={t("roles.name")} error={fe.name}>{(p) => <Input {...p} value={f.name} onChange={set("name")} required placeholder="de-1" />}</Field>
        <Field label={t("nodes.host")} hint={t("nodeSetup.hostHint")} error={fe.public_host}>{(p) => <Input {...p} value={f.public_host} onChange={set("public_host")} required className="font-mono" placeholder="203.0.113.10" />}</Field>
        <Field label={t("nodes.city")} error={fe.city}>{(p) => <Input {...p} value={f.city} onChange={set("city")} required placeholder="Frankfurt" />}</Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("nodes.country")} error={fe.country_code}>{(p) => <Input {...p} value={f.country_code} onChange={set("country_code")} required maxLength={2} className="font-mono uppercase" placeholder="DE" />}</Field>
          <Field label={t("nodes.region")} error={fe.region_code}>{(p) => <Input {...p} value={f.region_code} onChange={set("region_code")} required className="font-mono" placeholder="eu" />}</Field>
        </div>
        {advanced ? (
          <>
            <Field label={t("nodes.port")} hint={t("nodeSetup.portHint")} error={fe.vpn_port}>{(p) => <Input {...p} type="number" min={1} max={65535} value={f.vpn_port} onChange={set("vpn_port")} required />}</Field>
            <Field label={t("nodes.maxPeers")} error={fe.max_peers}>{(p) => <Input {...p} type="number" min={1} value={f.max_peers} onChange={set("max_peers")} required />}</Field>
            <Field label={t("nodes.bandwidth")} error={fe.bandwidth_mbps}>{(p) => <Input {...p} type="number" min={1} value={f.bandwidth_mbps} onChange={set("bandwidth_mbps")} required />}</Field>
            <Field label={t("adminPlans.tier")} hint={t("nodes.tiersHint")} error={fe.tiers}>{(p) => <Input {...p} value={f.tiers} onChange={set("tiers")} className="font-mono" />}</Field>
            <PositionFields latitude={f.latitude} longitude={f.longitude} onLatitude={set("latitude")} onLongitude={set("longitude")} errors={fe} />
          </>
        ) : (
          <div className="sm:col-span-2">
            <button type="button" className="text-sm text-ink-2 underline underline-offset-2 hover:text-ink" onClick={() => setAdvanced(true)}>
              {t("nodeSetup.advanced", { port: f.vpn_port, peers: f.max_peers })}
            </button>
          </div>
        )}
        <div className="sm:col-span-2">
          <Checkbox label={t("nodeSetup.autoEnable")} checked={f.auto_enable} onChange={(e) => setF({ ...f, auto_enable: e.target.checked })} />
          <p className="mt-1 pl-6 text-[12.5px] text-muted">{t("nodeSetup.autoEnableHint")}</p>
        </div>
        <div className="sm:col-span-2">
          {!Object.keys(fe).length && <ErrorNote error={m.error} reason />}
          <DialogActions>
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={m.isPending}>{t("nodeSetup.create")}</Button>
          </DialogActions>
        </div>
      </form>
    </Dialog>
  );
}

/** The command to paste on the new server, with the setup's progress. */
export function SetupCommand({ setup, onClose }: { setup: Setup; onClose: () => void }) {
  const { t } = useTranslation();
  const node = useNodeWhileSetup(setup.node.id, setup.node);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("nodeSetup.commandTitle", { name: setup.node.name })} wide>
      <ol className="mb-3 list-decimal space-y-1 pl-5 text-sm text-ink-2">
        <li>{t("nodeSetup.step1")}</li>
        <li>{t("nodeSetup.step2")}</li>
      </ol>
      <div className="space-y-4">
        <CommandBlock label={t("nodeSetup.asRoot")} hint={t("nodeSetup.asRootHint")} command={setup.root_command} />
        <CommandBlock label={t("nodeSetup.withSudo")} command={setup.command} />
      </div>
      <p className="mt-2 text-[12.5px] text-muted">{t("nodeSetup.expires", { when: dateTime(setup.expires_at), pool: setup.ipv4_pool })}</p>
      <p className="mt-3 rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
        {t("nodeSetup.firewall", { port: setup.node.vpn_port })}
      </p>
      <div className="mt-4">
        <SetupSteps node={node} />
      </div>
      <DialogActions>
        <Button onClick={onClose}>{node.admin_state === "enabled" ? t("common.done") : t("nodeSetup.close")}</Button>
      </DialogActions>
    </Dialog>
  );
}

/** One way to run the setup command, with its own copy button. */
function CommandBlock({ label, hint, command }: { label: string; hint?: string; command: string }) {
  const { t } = useTranslation();
  return (
    <section>
      <div className="mb-1.5 flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="text-sm font-medium text-ink">
          {label}
          {hint && <span className="ml-2 text-[12.5px] font-normal text-muted">{hint}</span>}
        </h3>
        <Copy value={command} display={t("nodes.copyCommand")} className="font-sans text-sm" />
      </div>
      <pre className="overflow-x-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[12.5px] break-all whitespace-pre-wrap">{command}</pre>
    </section>
  );
}

/** Polls a node every few seconds until its setup is complete. */
function useNodeWhileSetup(nodeId: string, initial: Schemas["Node"]) {
  const q = useQuery({
    queryKey: ["admin", "node", nodeId],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}", { params: { path: { nodeID: nodeId } } })).then((r) => r.data),
    initialData: initial,
    refetchInterval: (query) => (query.state.data && setupProgress(query.state.data).complete ? false : 4_000),
  });
  return q.data ?? initial;
}

const icon = (s: StepState) =>
  s === "done" ? <Check size={15} className="text-signal" aria-hidden />
  : s === "failed" ? <X size={15} className="text-danger" aria-hidden />
  : s === "active" ? <LoaderCircle size={15} className="animate-spin text-info" aria-hidden />
  : <Circle size={15} className="text-line-strong" aria-hidden />;

/** The setup's steps, live. */
export function SetupSteps({ node }: { node: Schemas["Node"] }) {
  const { t } = useTranslation();
  const p = setupProgress(node);
  return (
    <div>
      <ol className="flex flex-col gap-2" aria-live="polite">
        {SETUP_STEPS.map((s) => (
          <li key={s} className={cx("flex items-start gap-2.5 text-sm", p.steps[s] === "waiting" && "text-muted")}>
            <span className="mt-0.5">{icon(p.steps[s])}</span>
            <span className="flex flex-col">
              <span className={cx(p.steps[s] === "active" && "font-medium")}>{t(`nodeSetup.steps.${s}`)}</span>
              {p.steps[s] === "active" && <span className="text-[12.5px] text-muted">{t(`nodeSetup.stepsActive.${s}`)}</span>}
            </span>
          </li>
        ))}
      </ol>
      {p.failure && (
        <div className="mt-3 rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger">
          <p className="font-medium">{t("nodeSetup.probeFailed", { stage: t(`nodeSetup.stage.${p.failure.stage}`) })}</p>
          {p.failure.error && <p className="mt-1 font-mono text-[12.5px] break-words">{p.failure.error}</p>}
          <p className="mt-1 text-[12.5px]">
            {node.probe.next_at ? t("nodeSetup.retry", { when: relative(node.probe.next_at) }) : t("nodeSetup.noRetry")}
          </p>
        </div>
      )}
    </div>
  );
}

/** The setup tracker on a node's page, with a new command when needed. */
export function SetupPanel({ node }: { node: Schemas["Node"] }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [setup, setSetup] = useState<Setup | null>(null);
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/setup-command", { params: { path: { nodeID: node.id } } })).then((r) => r.data),
    onSuccess: setSetup,
  });
  return (
    <Panel title={t("nodeSetup.progress")} className="mb-4">
      <SetupSteps node={node} />
      {node.enrolment_status === "pending" && can("nodes:enrol") && (
        <div className="mt-4">
          <p className="mb-2 text-sm text-ink-2">{t("nodeSetup.newCommandLead")}</p>
          <Button size="sm" busy={m.isPending} onClick={() => m.mutate()}>{t("nodeSetup.newCommand")}</Button>
          <ErrorNote error={m.error} reason />
        </div>
      )}
      {setup && <SetupCommand setup={setup} onClose={() => setSetup(null)} />}
    </Panel>
  );
}

/** The last connection probe, and a button to run one now. */
export function ProbeDetails({ node }: { node: Schemas["Node"] }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const [confirm, setConfirm] = useState(false);
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/admin/nodes/{nodeID}/probe", { params: { path: { nodeID: node.id } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["admin", "node", node.id] });
      setConfirm(false);
    },
  });
  const last = node.probe.last;
  const pending = node.probe.requested_at != null;
  // While a requested probe runs, refresh the node until it is recorded.
  useQuery({
    queryKey: ["admin", "node", node.id],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes/{nodeID}", { params: { path: { nodeID: node.id } } })).then((r) => r.data),
    enabled: pending,
    refetchInterval: pending ? 3_000 : false,
  });
  return (
    <div className="mt-4 border-t border-line pt-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-sm font-medium">{t("nodeSetup.probe")}</span>
        {can("nodes:write") && node.enrolment_status === "enrolled" && (
          <Button size="sm" busy={m.isPending || pending} onClick={() => setConfirm(true)}>{t("nodeSetup.testNow")}</Button>
        )}
      </div>
      <p className={cx("mt-1 text-sm", last && !last.ok ? "text-danger" : "text-ink-2")}>
        {pending ? t("nodeSetup.testing")
          : !last ? t("nodeSetup.neverTested")
          : last.ok ? t("nodeSetup.lastOk", { when: relative(last.at), ms: last.duration_ms })
          : t("nodeSetup.lastFailed", { when: relative(last.at), stage: t(`nodeSetup.stage.${last.stage}`) })}
      </p>
      {last && !last.ok && last.error && <p className="mt-1 font-mono text-[12.5px] break-words text-danger">{last.error}</p>}
      {node.probe.failing && (
        <p role="alert" className="mt-2 rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2 text-sm text-danger">
          <span className="font-medium">{t("nodes.tunnelFailing")}.</span> {t("nodeSetup.failing", { count: node.probe.consecutive_failures })}
        </p>
      )}
      {node.admin_state === "enabled" && !node.decommissioned_at && (
        <p className="mt-1 text-[12.5px] text-muted">{node.probe.peer_installed ? t("nodeSetup.routine") : t("nodeSetup.routineOff")}</p>
      )}
      <Dialog open={confirm} onOpenChange={setConfirm} title={t("nodeSetup.testTitle", { name: node.name })}>
        <p className="text-sm text-ink-2">{node.probe.peer_installed ? t("nodeSetup.testBody") : t("nodeSetup.testBodyFirst")}</p>
        <ErrorNote error={m.error} reason />
        <DialogActions>
          <Button onClick={() => setConfirm(false)}>{t("common.cancel")}</Button>
          <Button variant="primary" busy={m.isPending} onClick={() => m.mutate()}>{t("nodeSetup.testNow")}</Button>
        </DialogActions>
      </Dialog>
    </div>
  );
}
