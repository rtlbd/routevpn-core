import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { formatParams, parseParams } from "@/lib/awgparams";
import { dateTime, num, relative } from "@/lib/format";
import { Button, Checkbox, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, PageHeader, Panel, Stat, StatRow, Textarea, useToast } from "@/ui";
import { Status } from "../status";
import { VpnFleet } from "./VpnFleet";

type Overview = Schemas["VPNSettingsOverview"];
type Engine = Schemas["VPNEngineStatus"];
type Impact = Schemas["VPNSettingsImpact"];

const key = ["admin", "vpn-settings"] as const;
// Engines that get no new connections until they run the Core's values.
const blocked: Engine["state"][] = ["key_mismatch", "pending", "failed"];

/**
 * The AmneziaWG settings every managed engine runs (ADR-0035), and where
 * each engine stands. Saving is a two-step flow: check (preview the
 * impact), then confirm the number of connections that stop working.
 */
export default function VpnSettings() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [editing, setEditing] = useState<{ text: string; from?: string } | null>(null);
  const q = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/api/v1/admin/vpn/settings")).then((r) => r.data),
    refetchInterval: 30_000,
  });
  const o = q.data;
  const counts = useMemo(() => {
    const e = o?.engines ?? [];
    return {
      inSync: e.filter((x) => x.state === "in_sync").length,
      blocked: e.filter((x) => blocked.includes(x.state)).length,
      unmanaged: e.filter((x) => x.state === "unmanaged").length,
      managed: e.filter((x) => x.managed).length,
    };
  }, [o]);
  const write = can("nodes:write");
  return (
    <>
      <PageHeader
        title={t("vpnSettings.title")}
        description={t("vpnSettings.lead")}
        actions={o && write && (
          <Button variant="primary" onClick={() => setEditing({ text: o.settings ? formatParams(o.settings.params) : "" })}>
            {o.settings ? t("vpnSettings.edit") : t("vpnSettings.create")}
          </Button>
        )}
      />
      {q.isLoading && <p className="text-sm text-muted" role="status">{t("common.loading")}</p>}
      {q.error && <ErrorNote error={q.error} />}
      {o && (
        <>
          <StatRow>
            <Stat label={t("vpnSettings.generation")} value={o.settings ? num(o.settings.generation) : "—"}
              sub={o.settings ? relative(o.settings.updated_at) : t("vpnSettings.notSaved")} />
            <Stat label={t("vpnSettings.inSync")} value={`${num(counts.inSync)} / ${num(counts.managed)}`} sub={t("vpnSettings.managedEngines")} />
            <Stat label={t("vpnSettings.blocked")} value={num(counts.blocked)} tone={counts.blocked > 0 ? "warn" : undefined} sub={t("vpnSettings.blockedSub")} />
            <Stat label={t("vpnSettings.unmanaged")} value={num(counts.unmanaged)} sub={t("vpnSettings.unmanagedSub")} />
          </StatRow>
          {o.engines.length > 0 && counts.managed === 0 && (
            <p className="mt-4 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm text-ink-2">{t("vpnSettings.noAgent")}</p>
          )}
          <Settings overview={o} />
        </>
      )}
      {/* The fleet (ADR-0048) has its own query: it shows while the settings load or fail. */}
      {can("nodes:read") && <VpnFleet />}
      {o && <Engines overview={o} onUse={write ? (e) => setEditing({ text: formatParams(e.params), from: `${e.node_name} · ${e.engine_id}` }) : undefined} />}
      {editing && o && <Editor overview={o} initial={editing.text} from={editing.from} onClose={() => setEditing(null)} />}
    </>
  );
}

function Settings({ overview }: { overview: Overview }) {
  const { t } = useTranslation();
  const s = overview.settings;
  return (
    <Panel title={t("vpnSettings.current")} className="mt-5">
      {s ? (
        <>
          <pre className="overflow-x-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[12.5px] whitespace-pre-wrap break-all">
            {formatParams(s.params)}
          </pre>
          <p className="mt-2 text-[13px] text-muted">{t("vpnSettings.savedAt", { generation: num(s.generation), when: dateTime(s.updated_at) })}</p>
        </>
      ) : (
        <Empty title={t("vpnSettings.noSettings")}>{t("vpnSettings.noSettingsBody")}</Empty>
      )}
    </Panel>
  );
}

function Engines({ overview, onUse }: { overview: Overview; onUse?: (e: Engine) => void }) {
  const { t } = useTranslation();
  return (
    <Panel title={t("vpnSettings.engines")} flush className="mt-5">
      <DataTable
        rows={overview.engines}
        rowKey={(e) => `${e.node_id}/${e.engine_id}`}
        defaultSort={{ key: "n", dir: "asc" }}
        columns={[
          {
            key: "n",
            header: t("nodes.node"),
            primary: true,
            sort: (e) => `${e.node_name}/${e.engine_id}`,
            cell: (e) => (
              <span className="flex flex-col">
                <Link to="/admin/nodes/$nodeId" params={{ nodeId: e.node_id }} className="font-medium whitespace-nowrap hover:underline">{e.node_name}</Link>
                <span className="font-mono text-[12.5px] text-muted">{e.engine_id}</span>
              </span>
            ),
          },
          {
            key: "s",
            header: t("common.status"),
            sort: (e) => e.state,
            cell: (e) => (
              <span className="flex flex-col gap-0.5">
                <Status value={e.state} />
                {!e.connected && e.managed && <span className="text-[12.5px] text-muted">{t("vpnSettings.offline")}</span>}
              </span>
            ),
          },
          { key: "p", header: t("vpnSettings.livePeers"), numeric: true, sort: (e) => e.live_peers, cell: (e) => num(e.live_peers) },
          { key: "g", header: t("vpnSettings.applied"), numeric: true, desktopOnly: true, cell: (e) => (e.managed ? num(e.applied_generation) : "—") },
          { key: "k", header: t("vpnSettings.key"), desktopOnly: true, cell: (e) => (e.key_source ? t(`vpnSettings.keySource.${e.key_source}`) : "—") },
          {
            key: "e",
            header: t("vpnSettings.lastError"),
            cell: (e) =>
              e.last_error ? (
                <span className="flex flex-col">
                  <span className="text-[13px] text-danger break-words">{e.last_error}</span>
                  <span className="text-[12.5px] text-muted">{t("vpnSettings.attempts", { n: e.sync_attempts, when: relative(e.last_attempt_at) })}</span>
                </span>
              ) : "—",
          },
          {
            key: "x",
            header: <span className="sr-only">{t("common.actions")}</span>,
            cell: (e) => onUse && e.params.length > 0 && (
              <Button size="sm" onClick={() => onUse(e)}>{t("vpnSettings.useValues")}</Button>
            ),
          },
        ]}
        empty={<Empty title={t("vpnSettings.noEngines")}>{t("vpnSettings.noEnginesBody")}</Empty>}
      />
    </Panel>
  );
}

function Editor({ overview, initial, from, onClose }: { overview: Overview; initial: string; from?: string; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [text, setText] = useState(initial);
  // The preview belongs to the text it was made for.
  const [checked, setChecked] = useState<{ text: string; impact: Impact } | null>(null);
  const [understood, setUnderstood] = useState(false);
  const parsed = useMemo(() => parseParams(text), [text]);
  const impact = checked?.text === text ? checked.impact : null;
  const preview = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/admin/vpn/settings/preview", { body: { params: parsed.params } })).then((r) => r.data),
    onSuccess: (impact) => {
      setChecked({ text, impact });
      setUnderstood(false);
      save.reset();
    },
  });
  const save = useMutation({
    mutationFn: (impact: Impact) =>
      unwrap(api.PUT("/api/v1/admin/vpn/settings", {
        body: { params: impact.params, base_generation: overview.settings?.generation ?? 0, confirm_affected_peers: impact.affected_peers },
      })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: key });
      toast(t("vpnSettings.saved"));
      onClose();
    },
    onError: (err) => {
      // Out of date (409): the impact must be checked again.
      if (err instanceof ApiError && err.status === 409) setChecked(null);
    },
  });
  const errs = fieldErrors(preview.error ?? save.error);
  const affected = impact && !impact.unchanged && impact.affected_peers > 0;
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={overview.settings ? t("vpnSettings.edit") : t("vpnSettings.create")}
      description={from ? t("vpnSettings.startingFrom", { from }) : undefined} wide>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (impact && !impact.unchanged) save.mutate(impact);
          else preview.mutate();
        }}
      >
        <Field label={t("vpnSettings.values")} hint={t("vpnSettings.valuesHint")} error={errs.params}>
          {(p) => (
            <Textarea {...p} value={text} onChange={(e) => setText(e.target.value)} rows={14} spellCheck={false} autoComplete="off"
              className="font-mono text-[13px]" placeholder={"Jc = 4\nJmin = 40\nJmax = 70\nS1 = 52\n…"} />
          )}
        </Field>
        {parsed.ignored.length > 0 && <p className="text-[13px] text-muted">{t("vpnSettings.ignored", { keys: parsed.ignored.join(", ") })}</p>}
        {parsed.repeated.length > 0 && <p className="text-[13px] text-warn">{t("vpnSettings.repeated", { keys: parsed.repeated.join(", ") })}</p>}
        {parsed.invalid.length > 0 && <p className="text-[13px] text-danger" role="alert">{t("vpnSettings.invalidLines", { lines: parsed.invalid.join(", ") })}</p>}

        {impact && (impact.unchanged ? (
          <p className="rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm text-ink-2">{t("vpnSettings.unchanged")}</p>
        ) : affected ? (
          <div className="flex flex-col gap-3 rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger">
            <p>{t("vpnSettings.impact", { engines: num(impact.affected_engines), peers: num(impact.affected_peers), users: num(impact.affected_users) })}</p>
            <Checkbox label={t("vpnSettings.understand", { peers: num(impact.affected_peers) })} checked={understood} onChange={(e) => setUnderstood(e.target.checked)} />
          </div>
        ) : (
          <p className="rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm text-ink-2">{t("vpnSettings.noImpact")}</p>
        ))}
        {!errs.params && <ErrorNote error={preview.error ?? save.error} />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          {impact && !impact.unchanged ? (
            <Button type="submit" variant={affected ? "danger" : "primary"} busy={save.isPending} disabled={Boolean(affected) && !understood}>
              {t("vpnSettings.save")}
            </Button>
          ) : (
            <Button type="submit" variant="primary" busy={preview.isPending} disabled={parsed.params.length === 0 || parsed.invalid.length > 0}>
              {t("vpnSettings.check")}
            </Button>
          )}
        </DialogActions>
      </form>
    </Dialog>
  );
}
