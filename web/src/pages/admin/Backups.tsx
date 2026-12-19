import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, idem, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { archiveFailing, DAILY_LIMIT_MS, isActive, isRestore, newest, VERIFY_LIMIT_MS, verifyResult, WAL_LIMIT_MS, type Operation, type RestoreDraft, type VerifyTarget } from "@/lib/backups";
import { bytes, dateTime, num, relative } from "@/lib/format";
import { Badge, Button, Copy, DataTable, DefList, Empty, ErrorNote, PageHeader, Panel, useToast } from "@/ui";
import { ActivePanel, History, useOperation } from "./backups/Operation";
import { Destinations } from "./backups/Destinations";
import { RunnerSetup } from "./backups/RunnerSetup";
import { RestoreWizard } from "./backups/RestoreWizard";
import { Schedule } from "./backups/Schedule";
import { VerifyDialog } from "./backups/VerifyDialog";
import { isOutage, KEY, Note, opKey, When, type Overview } from "./backups/shared";

const load = () => unwrap(api.GET("/api/v1/admin/backups")).then((r) => r.data);

/**
 * Backups (ADR-0042): the backup runner on the database host, the state of
 * WAL archiving and of each kind of backup, off-host destinations, the
 * schedule, the operations, and restoring the database. The runner does
 * the work; this page queues it and follows it.
 */
export default function Backups() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: KEY, queryFn: load, refetchInterval: 15_000 });
  const o = q.data;

  // The operation this page follows: the active one, or the one just
  // started; it stays after it ends to show how it ended.
  const [follow, setFollow] = useState<string | null>(null);
  const activeId = o?.active?.id;
  useEffect(() => {
    if (activeId) setFollow(activeId);
  }, [activeId]);
  const fq = useOperation(follow, o?.active ?? undefined);
  const followed = fq.data;
  // A restore stops the API for minutes; the page waits for it calmly.
  const restoring = !!followed && isRestore(followed.kind) && isActive(followed.status);

  const panel = useRef<HTMLDivElement>(null);
  const [focusTick, setFocusTick] = useState(0);
  useEffect(() => {
    if (focusTick === 0 || !panel.current) return;
    panel.current.focus();
    panel.current.scrollIntoView({ block: "start", behavior: "smooth" });
  }, [focusTick]);
  const started = (op: Operation) => {
    qc.setQueryData(opKey(op.id), op);
    setFollow(op.id);
    setFocusTick((n) => n + 1);
    void qc.invalidateQueries({ queryKey: KEY });
  };

  const [restore, setRestore] = useState<Partial<RestoreDraft> | null>(null);
  const online = !!o?.runner?.online;
  const canRestore = can("backups:restore");
  const openRestore = canRestore && online && !restoring ? (d: Partial<RestoreDraft>) => setRestore(d) : undefined;
  const [verify, setVerify] = useState<VerifyTarget | null>(null);
  const openVerify = canRestore && online && !restoring ? (v: VerifyTarget) => setVerify(v) : undefined;

  return (
    <>
      <PageHeader
        title={t("backups.title")}
        description={t("backups.lead")}
        actions={o && canRestore && (
          <Button variant="danger" disabled={!openRestore} onClick={() => setRestore({})}>{t("backups.restoreDb")}</Button>
        )}
      />
      {restoring && (
        <div className="mb-5">
          <Note tone="info" role="status">{q.error && isOutage(q.error) ? t("backups.restoreBannerOutage") : t("backups.restoreBanner")}</Note>
        </div>
      )}
      {q.isLoading && <p className="text-sm text-muted" role="status">{t("common.loading")}</p>}
      {q.error && !(restoring && isOutage(q.error)) && (
        <div className="mb-5 flex flex-col items-start gap-2">
          <ErrorNote error={q.error} className="w-full" reason />
          {isOutage(q.error) && <p className="text-[13px] text-muted">{t("backups.outageHint")}</p>}
          {/* 403 and other client errors do not change on a second try. */}
          {!(q.error instanceof ApiError && q.error.status >= 400 && q.error.status < 500) && (
            <Button size="sm" onClick={() => void q.refetch()}>{t("common.retry")}</Button>
          )}
        </div>
      )}
      {o && (
        <>
          <div className="grid gap-5 lg:grid-cols-2">
            <RunnerPanel o={o} />
            <StatusPanel o={o} />
          </div>
          {follow && (
            <ActivePanel q={fq} destinations={o.destinations} onDismiss={() => setFollow(null)} onRestore={openRestore} onVerify={openVerify} panelRef={panel} />
          )}
          <BackUpNow online={online} busy={restoring} hasDestinations={o.destinations.some((d) => d.enabled)} onStarted={started} />
          <Destinations destinations={o.destinations} online={online} busy={restoring} onStarted={started} />
          <LocalBackups o={o} onRestore={openRestore} onVerify={openVerify} />
          <Schedule settings={o.settings} busy={restoring} />
          <History destinations={o.destinations} onRestore={openRestore} onVerify={openVerify} />
        </>
      )}
      {restore && o && (
        <RestoreWizard
          database={o.database}
          dumps={o.runner?.inventory.logical ?? []}
          destinations={o.destinations}
          initial={restore}
          onClose={() => setRestore(null)}
          onStarted={started}
        />
      )}
      {verify && o && (
        <VerifyDialog
          target={verify}
          dumps={o.runner?.inventory.logical ?? []}
          destinations={o.destinations}
          onClose={() => setVerify(null)}
          onStarted={started}
        />
      )}
    </>
  );
}

function RunnerPanel({ o }: { o: Overview }) {
  const { t } = useTranslation();
  const r = o.runner;
  const badge = !r ? <Badge tone="warn">{t("backups.runner.never")}</Badge> : r.online ? <Badge tone="ok">{t("backups.runner.online")}</Badge> : <Badge tone="warn">{t("backups.runner.offline")}</Badge>;
  return (
    <Panel title={t("backups.runner.title")} actions={badge}>
      {!r ? (
        <RunnerSetup hint={t("backups.runner.neverHint")} />
      ) : (
        <div className="flex flex-col gap-4">
          {!r.online && <RunnerSetup hint={t("backups.runner.offlineHint")} />}
          <DefList
            items={[
              [t("backups.runner.host"), <span className="font-mono text-[13px] break-all">{r.hostname}</span>],
              [t("backups.runner.heartbeat"), <When iso={r.heartbeat_at} />],
              [t("backups.runner.version"), <span className="font-mono text-[13px]">{r.version}</span>],
              [t("backups.runner.settings"), <Applied o={o} />],
              [
                t("backups.runner.encryption"),
                r.age_recipient ? (
                  <Copy value={r.age_recipient} display={`${r.age_recipient.slice(0, 16)}…${r.age_recipient.slice(-6)}`} />
                ) : (
                  <span className="text-[13.5px] text-warn">{t("backups.runner.notEncrypted")}</span>
                ),
              ],
            ]}
          />
        </div>
      )}
    </Panel>
  );
}

/** Whether the runner has applied the saved schedule to its timers. */
function Applied({ o }: { o: Overview }) {
  const { t } = useTranslation();
  const r = o.runner!;
  const applied = r.settings_version === o.settings.version;
  return (
    <span className="flex flex-col items-start gap-1">
      {applied ? <Badge tone="ok">{t("backups.runner.applied")}</Badge> : <Badge tone="info">{t("backups.runner.pending")}</Badge>}
      <span className="num text-[12.5px] text-muted">
        {t("backups.runner.versions", { applied: r.settings_version == null ? "—" : num(r.settings_version), saved: num(o.settings.version) })}
      </span>
      {r.settings_error && <span className="text-[13px] text-danger break-words" role="alert">{r.settings_error}</span>}
    </span>
  );
}

function StatusPanel({ o }: { o: Overview }) {
  const { t } = useTranslation();
  const a = o.archive;
  const last = a.last_backup_at;
  const base = newest(last.full, last.incremental);
  const failing = archiveFailing(a.last_archive_at, a.last_failure_at);
  const offsite = o.destinations.some((d) => d.enabled);
  const inv = o.runner?.inventory;
  const items: [ReactNode, ReactNode][] = [
    [
      t("backups.status.archiving"),
      !a.archiving ? <Badge>{t("backups.status.off")}</Badge> : failing ? <Badge tone="danger">{t("backups.status.failing")}</Badge> : <Badge tone="ok">{t("backups.status.on")}</Badge>,
    ],
    [t("backups.status.lastArchive"), <When iso={a.last_archive_at} limit={a.archiving ? WAL_LIMIT_MS : undefined} />],
    [
      t("backups.status.failures"),
      <span className="flex flex-col">
        <span className="num">{num(a.failures)}</span>
        {a.last_failure_at && <span className="num text-[12.5px] text-muted">{t("backups.status.lastFailure", { when: relative(a.last_failure_at) })}</span>}
      </span>,
    ],
    [
      t("backups.status.base"),
      <span className="flex flex-col gap-1">
        <When iso={base} limit={DAILY_LIMIT_MS} />
        <span className="num text-[12.5px] text-muted">
          {t("backups.status.baseDetail", { full: last.full ? relative(last.full) : t("backups.never"), incremental: last.incremental ? relative(last.incremental) : t("backups.never") })}
        </span>
      </span>,
    ],
    [t("backups.status.logical"), <When iso={last.logical} limit={DAILY_LIMIT_MS} />],
    [t("backups.status.verified"), <LastVerified o={o} />],
    [t("backups.status.offsite"), offsite ? <When iso={last.offsite} limit={DAILY_LIMIT_MS} /> : <span className="text-muted">{t("backups.status.noDestination")}</span>],
    [t("backups.status.offsiteWal"), offsite ? <When iso={last.offsite_wal} limit={a.archiving ? WAL_LIMIT_MS : undefined} /> : <span className="text-muted">{t("backups.status.noDestination")}</span>],
  ];
  if (inv?.backup_dir_free_bytes != null) items.push([t("backups.status.freeBackups"), <span className="num">{bytes(inv.backup_dir_free_bytes)}</span>]);
  if (inv?.archive_free_bytes != null) items.push([t("backups.status.freeArchive"), <span className="num">{bytes(inv.archive_free_bytes)}</span>]);
  return (
    <Panel title={t("backups.status.title")}>
      <DefList items={items} />
      <p className="mt-3 text-[12.5px] text-muted">{t("backups.status.limits")}</p>
    </Panel>
  );
}

/**
 * The newest test restore that succeeded: late after 35 days, as the
 * RouteVPNBackupVerifyStale alert; before the first one there is nothing to
 * be late, as long as no dump exists either.
 */
function LastVerified({ o }: { o: Overview }) {
  const { t } = useTranslation();
  const lv = o.last_verified;
  if (!lv) {
    return o.archive.last_backup_at.logical ? (
      <span className="flex flex-col gap-1">
        <span className="flex flex-wrap items-center gap-2">
          <span className="text-muted">{t("backups.never")}</span>
          <Badge tone="warn">{t("backups.missing")}</Badge>
        </span>
        <span className="text-[12.5px] text-muted">{t("backups.status.verifiedNever")}</span>
      </span>
    ) : (
      <span className="text-muted">{t("backups.never")}</span>
    );
  }
  const r = verifyResult(lv.result);
  return (
    <span className="flex flex-col gap-1">
      <When iso={lv.finished_at} limit={VERIFY_LIMIT_MS} />
      {lv.params.dump && (
        <span className="text-[12.5px] text-muted">
          <span className="font-mono break-all">{lv.params.dump}</span>
          {r?.auditEntries != null && <span className="num"> · {t("backups.verify.auditShort", { n: num(r.auditEntries) })}</span>}
        </span>
      )}
    </span>
  );
}

const NOW_KINDS = ["backup_logical", "backup_full", "backup_incremental", "offsite_copy"] as const;

function BackUpNow({ online, busy, hasDestinations, onStarted }: { online: boolean; busy: boolean; hasDestinations: boolean; onStarted: (op: Operation) => void }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const toast = useToast();
  const manage = can("backups:manage");
  const m = useMutation({
    mutationFn: (kind: (typeof NOW_KINDS)[number]) =>
      unwrap(api.POST("/api/v1/admin/backups/operations", { params: { header: idem() }, body: { kind } })).then((r) => r.data),
    onSuccess: (op) => {
      toast(t("backups.queued"));
      onStarted(op);
    },
  });
  const label: Record<(typeof NOW_KINDS)[number], string> = {
    backup_logical: t("backups.now.logical"),
    backup_full: t("backups.now.full"),
    backup_incremental: t("backups.now.incremental"),
    offsite_copy: t("backups.now.offsite"),
  };
  return (
    <Panel title={t("backups.now.title")} className="mt-5">
      <div className="flex flex-col gap-3">
        <div className="grid grid-cols-1 gap-2 min-[420px]:grid-cols-2 sm:flex sm:flex-wrap">
          {NOW_KINDS.map((k) => (
            <Button key={k} disabled={!manage || !online || busy || (k === "offsite_copy" && !hasDestinations)} busy={m.isPending && m.variables === k} onClick={() => m.mutate(k)}>
              {label[k]}
            </Button>
          ))}
        </div>
        <p className="text-[13px] text-muted">
          {!manage ? t("backups.now.noPermission") : !online ? t("backups.needsRunner") : !hasDestinations ? t("backups.now.noDestination") : t("backups.now.hint")}
        </p>
        <ErrorNote error={m.error} reason />
      </div>
    </Panel>
  );
}

function LocalBackups({ o, onRestore, onVerify }: { o: Overview; onRestore?: (d: Partial<RestoreDraft>) => void; onVerify?: (v: VerifyTarget) => void }) {
  const { t } = useTranslation();
  const inv = o.runner?.inventory;
  const noRunner = <Empty title={t("backups.local.noRunner")}>{t("backups.local.noRunnerBody")}</Empty>;
  return (
    // One above the other: the dump table needs the width (names, an action).
    <div className="mt-5 grid gap-5 2xl:grid-cols-2">
      <Panel title={t("backups.local.dumps")} flush>
        {!inv ? noRunner : (
          <DataTable
            rows={inv.logical}
            rowKey={(d) => d.name}
            defaultSort={{ key: "d", dir: "desc" }}
            columns={[
              { key: "n", header: t("backups.local.name"), primary: true, sort: (d) => d.name, cell: (d) => <span className="font-mono text-[13px] break-all">{d.name}</span> },
              { key: "s", header: t("backups.local.size"), numeric: true, sort: (d) => d.bytes, cell: (d) => bytes(d.bytes) },
              { key: "e", header: t("backups.local.encryption"), cell: (d) => (d.encrypted ? <Badge tone="ok">{t("backups.local.encrypted")}</Badge> : <Badge tone="warn">{t("backups.local.plain")}</Badge>) },
              { key: "d", header: t("common.date"), sort: (d) => d.modified_at, cell: (d) => <span className="num whitespace-nowrap">{dateTime(d.modified_at)}</span> },
              {
                key: "x",
                header: <span className="sr-only">{t("common.actions")}</span>,
                cell: (d) => (onVerify || onRestore) && (
                  <span className="flex flex-wrap justify-end gap-2">
                    {onVerify && <Button size="sm" onClick={() => onVerify({ source: "local", dump: d.name })}>{t("backups.verify.action")}</Button>}
                    {onRestore && <Button size="sm" variant="danger" onClick={() => onRestore({ method: "logical", source: "local", dump: d.name })}>{t("backups.local.restore")}</Button>}
                  </span>
                ),
              },
            ]}
            empty={<Empty title={t("backups.local.noDumps")}>{t("backups.local.noDumpsBody")}</Empty>}
          />
        )}
      </Panel>
      <Panel
        title={t("backups.local.base")}
        flush
        actions={inv && inv.base.length > 0 && onRestore && (
          <Button size="sm" variant="danger" onClick={() => onRestore({ method: "pitr", source: "local", target: "latest" })}>{t("backups.local.restorePitr")}</Button>
        )}
      >
        {!inv ? noRunner : (
          <DataTable
            rows={inv.base}
            rowKey={(b) => b.id}
            defaultSort={{ key: "d", dir: "desc" }}
            columns={[
              { key: "i", header: t("backups.local.id"), primary: true, sort: (b) => b.id, cell: (b) => <span className="font-mono text-[13px] break-all">{b.id}</span> },
              { key: "k", header: t("backups.local.kind"), sort: (b) => b.kind, cell: (b) => t(`backups.local.kind_${b.kind}`) },
              { key: "d", header: t("common.date"), sort: (b) => b.modified_at, cell: (b) => <span className="num whitespace-nowrap">{dateTime(b.modified_at)}</span> },
            ]}
            empty={<Empty title={t("backups.local.noBase")}>{t("backups.local.noBaseBody")}</Empty>}
          />
        )}
      </Panel>
    </div>
  );
}
