import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { isActive, isRestore, listResult, needsRestorePermission, testResult, verifyResult, type Operation, type RestoreDraft, type VerifyResult, type VerifyTarget } from "@/lib/backups";
import { bytes, dateTime, decimal2, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { Button, DataTable, DefList, Dialog, Empty, ErrorNote, LoadMore, Panel, useToast } from "@/ui";
import { HISTORY_KEY, isOutage, KEY, Note, OpStatus, opKey, useKindLabel, type Destination } from "./shared";

const load = (id: string) =>
  unwrap(api.GET("/api/v1/admin/backups/operations/{operationID}", { params: { path: { operationID: id } } })).then((r) => r.data);

/**
 * One operation, polled while it is queued or running: every 3 s, and
 * every 5 s for a running restore or while the API does not answer (a
 * restore stops the service for minutes), every 15 s after a client error.
 */
export function useOperation(id: string | null, initial?: Operation): UseQueryResult<Operation> {
  return useQuery({
    queryKey: opKey(id ?? ""),
    queryFn: () => load(id!),
    enabled: !!id,
    placeholderData: initial && initial.id === id ? initial : undefined,
    refetchInterval: (q) => {
      const d = q.state.data ?? (initial?.id === id ? initial : undefined);
      if (d && !isActive(d.status)) return false;
      // Right after a restore the operation may briefly be unknown (404)
      // until the runner records it again in the restored database.
      if (q.state.error && !isOutage(q.state.error)) return 15_000;
      if (q.state.error || (d && isRestore(d.kind))) return 5_000;
      return 3_000;
    },
  });
}

/** Who may cancel a queued operation (the API checks the same). */
function useCanCancel() {
  const { can } = useAuth();
  return (op: Operation) => op.status === "queued" && (needsRestorePermission(op.kind) ? can("backups:restore") : can("backups:manage"));
}

export function CancelButton({ op }: { op: Operation }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/admin/backups/operations/{operationID}/cancel", { params: { path: { operationID: op.id } } })).then((r) => r.data),
    onSuccess: (d) => {
      qc.setQueryData(opKey(d.id), d);
      void qc.invalidateQueries({ queryKey: KEY });
      toast(t("backups.op.cancelled"));
    },
  });
  return (
    <div className="flex flex-col items-start gap-2">
      <Button size="sm" variant="danger" busy={m.isPending} onClick={() => m.mutate()}>
        {t("backups.op.cancel")}
      </Button>
      <ErrorNote error={m.error} reason />
    </div>
  );
}

/** Details of an operation: what, who, when, its result and the end of its log. */
export function OperationView({
  op,
  destinations,
  onRestore,
  onVerify,
}: {
  op: Operation;
  destinations: Destination[];
  /** Offered on a listing's backups. */
  onRestore?: (d: Partial<RestoreDraft>) => void;
  onVerify?: (v: VerifyTarget) => void;
}) {
  const { t } = useTranslation();
  const kind = useKindLabel();
  const dest = op.params.destination_id ? destinations.find((d) => d.id === op.params.destination_id) : undefined;
  const items: [ReactNode, ReactNode][] = [
    [t("backups.op.kind"), kind(op.kind)],
    [t("common.status"), <OpStatus value={op.status} />],
  ];
  if (op.step) items.push([t("backups.op.step"), op.step]);
  if (op.params.destination_id) items.push([t("backups.op.destination"), dest?.name ?? <span className="font-mono text-[12.5px]">{op.params.destination_id}</span>]);
  if (op.params.source) items.push([t("backups.op.source"), t(`backups.source.${op.params.source}`)]);
  if (op.params.dump) items.push([t("backups.op.dump"), <span className="font-mono text-[13px] break-all">{op.params.dump}</span>]);
  if (op.params.target) items.push([t("backups.op.target"), op.params.target === "latest" ? t("backups.restore.latest") : dateTime(op.params.target_time)]);
  if (op.params.pre_backup) items.push([t("backups.op.preBackup"), t("common.yes")]);
  items.push([t("backups.op.requestedBy"), op.requested_by_email ?? "—"]);
  items.push([t("backups.op.requested"), dateTime(op.created_at)]);
  if (op.started_at) items.push([t("backups.op.started"), dateTime(op.started_at)]);
  if (op.finished_at) items.push([t("backups.op.finished"), dateTime(op.finished_at)]);
  if (op.reason) items.push([t("backups.op.reason"), <span className="break-words">{op.reason}</span>]);
  const tested = op.kind === "destination_test" ? testResult(op.result) : null;
  const listed = op.kind === "destination_list" ? listResult(op.result) : null;
  const verified = op.kind === "verify_logical" && op.status === "succeeded" ? verifyResult(op.result) : null;
  return (
    <div className="flex flex-col gap-4">
      <DefList items={items} />
      {op.error && <Note tone="danger" role="alert"><span className="break-words">{op.error}</span></Note>}
      {tested && <Note tone="neutral">{t("backups.op.tested", { bytes: bytes(tested.bytes), seconds: decimal2(tested.seconds) })}</Note>}
      {verified && <Verified r={verified} />}
      {listed && <Listing listed={listed} destinationId={op.params.destination_id} onRestore={onRestore} onVerify={onVerify} />}
      <Log text={op.log_tail} />
    </div>
  );
}

/** What a successful test restore found. */
function Verified({ r }: { r: VerifyResult }) {
  const { t } = useTranslation();
  const items: [ReactNode, ReactNode][] = [];
  if (r.schemaVersion != null && r.migratedTo != null) {
    items.push([t("backups.verify.schema"), <span className="num">{t("backups.verify.schemaFromTo", { from: num(r.schemaVersion), to: num(r.migratedTo) })}</span>]);
  }
  if (r.auditEntries != null) items.push([t("backups.verify.audit"), <span className="num">{t("backups.verify.auditIntact", { n: num(r.auditEntries) })}</span>]);
  for (const [table, rows] of r.rows) items.push([<span className="font-mono text-[13px]">{table}</span>, <span className="num">{num(rows)}</span>]);
  if (r.seconds != null) items.push([t("backups.verify.took"), <span className="num">{t("backups.verify.seconds", { n: num(r.seconds) })}</span>]);
  return (
    <div className="flex flex-col gap-3">
      <Note tone="neutral">{t("backups.verify.passed")}</Note>
      <DefList items={items} />
    </div>
  );
}

function Listing({
  listed,
  destinationId,
  onRestore,
  onVerify,
}: {
  listed: { logical: string[]; base: string[] };
  destinationId?: string;
  onRestore?: (d: Partial<RestoreDraft>) => void;
  onVerify?: (v: VerifyTarget) => void;
}) {
  const { t } = useTranslation();
  const from = destinationId && onRestore ? (d: Partial<RestoreDraft>) => onRestore({ source: "destination", destinationId, ...d }) : undefined;
  const check = destinationId && onVerify ? (dump: string) => onVerify({ source: "destination", destinationId, dump }) : undefined;
  return (
    <div className="flex flex-col gap-3">
      <div>
        <h3 className="mb-1.5 text-[13px] font-medium text-ink-2">{t("backups.op.listedDumps", { n: num(listed.logical.length) })}</h3>
        {listed.logical.length === 0 ? (
          <p className="text-sm text-muted">{t("backups.op.listedNone")}</p>
        ) : (
          <ul className="max-h-64 divide-y divide-line overflow-y-auto rounded-[var(--radius)] border border-line">
            {listed.logical.map((name) => (
              <li key={name} className="flex min-h-11 items-center justify-between gap-2 px-3 py-1.5">
                <span className="min-w-0 font-mono text-[13px] break-all">{name}</span>
                {(check || from) && (
                  <span className="flex shrink-0 flex-wrap justify-end gap-2">
                    {check && <Button size="sm" onClick={() => check(name)}>{t("backups.verify.action")}</Button>}
                    {from && (
                      <Button size="sm" variant="danger" onClick={() => from({ method: "logical", dump: name })}>
                        {t("backups.restoreThis")}
                      </Button>
                    )}
                  </span>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
      <div>
        <h3 className="mb-1.5 text-[13px] font-medium text-ink-2">{t("backups.op.listedBase", { n: num(listed.base.length) })}</h3>
        {listed.base.length === 0 ? (
          <p className="text-sm text-muted">{t("backups.op.listedNone")}</p>
        ) : (
          <>
            <ul className="max-h-48 divide-y divide-line overflow-y-auto rounded-[var(--radius)] border border-line">
              {listed.base.map((id) => (
                <li key={id} className="px-3 py-2 font-mono text-[13px] break-all">{id}</li>
              ))}
            </ul>
            {from && (
              <Button size="sm" variant="danger" className="mt-2" onClick={() => from({ method: "pitr", target: "latest" })}>
                {t("backups.restorePitrHere")}
              </Button>
            )}
          </>
        )}
      </div>
    </div>
  );
}

/** The end of the scripts' output, kept scrolled to the newest line. */
function Log({ text }: { text: string | null }) {
  const { t } = useTranslation();
  const ref = useRef<HTMLPreElement>(null);
  useEffect(() => {
    if (ref.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [text]);
  if (!text) return null;
  return (
    <div>
      <h3 className="mb-1.5 text-[13px] font-medium text-ink-2">{t("backups.op.log")}</h3>
      <pre
        ref={ref}
        tabIndex={0}
        aria-label={t("backups.op.log")}
        className="max-h-72 overflow-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[12.5px] leading-relaxed whitespace-pre-wrap break-all"
      >
        {text}
      </pre>
    </div>
  );
}

/**
 * The operation being followed: the overview's active one or the one just
 * started. Stays after it ends to show the outcome until dismissed.
 */
export function ActivePanel({
  q,
  destinations,
  onDismiss,
  onRestore,
  onVerify,
  panelRef,
}: {
  q: UseQueryResult<Operation>;
  destinations: Destination[];
  onDismiss: () => void;
  onRestore?: (d: Partial<RestoreDraft>) => void;
  onVerify?: (v: VerifyTarget) => void;
  panelRef: Ref<HTMLDivElement>;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const canCancel = useCanCancel();
  const kind = useKindLabel();
  const op = q.data;
  const running = op ? isActive(op.status) : true;
  const restoring = !!op && isRestore(op.kind) && running;

  // When it ends, everything it touched is out of date: after a restore,
  // the whole database is.
  const was = useRef<Operation["status"] | undefined>(undefined);
  useEffect(() => {
    if (!op) return;
    const before = was.current;
    was.current = op.status;
    if (before && isActive(before) && !isActive(op.status)) {
      if (isRestore(op.kind)) void qc.invalidateQueries();
      else void qc.invalidateQueries({ queryKey: KEY });
      toast(t("backups.op.ended", { kind: kind(op.kind), status: t(`backups.opStatus.${op.status}`) }), op.status === "failed" ? "danger" : "ok");
    }
  }, [op, qc, toast, t, kind]);

  return (
    <div ref={panelRef} tabIndex={-1} className="mt-5 focus:outline-none">
      <Panel
        title={running ? t("backups.op.active") : t("backups.op.last")}
        actions={!running && <Button size="sm" variant="ghost" onClick={onDismiss}>{t("backups.op.dismiss")}</Button>}
      >
        <div className="flex flex-col gap-4" aria-live="polite">
          {restoring && (
            <Note tone="info" role="status">
              {q.error && isOutage(q.error) ? t("backups.op.waiting") : t("backups.op.restoreRunning")}
            </Note>
          )}
          {q.error && !(restoring && isOutage(q.error)) && <ErrorNote error={q.error} reason />}
          {!op && q.isLoading && <p className="text-sm text-muted" role="status">{t("common.loading")}</p>}
          {op && canCancel(op) && <CancelButton op={op} />}
          {op && <OperationView op={op} destinations={destinations} onRestore={onRestore} onVerify={onVerify} />}
        </div>
      </Panel>
    </div>
  );
}

/** Every operation, newest first, paged with `before`. */
export function History({
  destinations,
  onRestore,
  onVerify,
}: {
  destinations: Destination[];
  onRestore?: (d: Partial<RestoreDraft>) => void;
  onVerify?: (v: VerifyTarget) => void;
}) {
  const { t } = useTranslation();
  const kind = useKindLabel();
  const [open, setOpen] = useState<Operation | null>(null);
  const list = useBeforePages<Operation, string>(
    HISTORY_KEY,
    (before, limit) => unwrap(api.GET("/api/v1/admin/backups/operations", { params: { query: { before, limit } } })).then((r) => r.data),
    20,
  );
  return (
    <Panel title={t("backups.history.title")} flush className="mt-5">
      <DataTable
        rows={list.rows}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(o) => o.id}
        onRowClick={(o) => setOpen(o)}
        columns={[
          { key: "k", header: t("backups.op.kind"), primary: true, cell: (o) => <span className="font-medium">{kind(o.kind)}</span> },
          { key: "s", header: t("common.status"), cell: (o) => <OpStatus value={o.status} /> },
          { key: "w", header: t("backups.op.requested"), cell: (o) => <span className="num whitespace-nowrap">{dateTime(o.created_at)}</span> },
          { key: "b", header: t("backups.op.requestedBy"), desktopOnly: true, cell: (o) => <span className="break-all">{o.requested_by_email ?? "—"}</span> },
          { key: "f", header: t("backups.op.finished"), desktopOnly: true, cell: (o) => <span className="num whitespace-nowrap">{dateTime(o.finished_at)}</span> },
        ]}
        empty={<Empty title={t("backups.history.none")}>{t("backups.history.noneBody")}</Empty>}
        footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
      />
      {open && (
        <Detail
          initial={open}
          destinations={destinations}
          onClose={() => setOpen(null)}
          onRestore={onRestore && ((d) => (setOpen(null), onRestore(d)))}
          onVerify={onVerify && ((v) => (setOpen(null), onVerify(v)))}
        />
      )}
    </Panel>
  );
}

function Detail({
  initial,
  destinations,
  onClose,
  onRestore,
  onVerify,
}: {
  initial: Operation;
  destinations: Destination[];
  onClose: () => void;
  onRestore?: (d: Partial<RestoreDraft>) => void;
  onVerify?: (v: VerifyTarget) => void;
}) {
  const kind = useKindLabel();
  const canCancel = useCanCancel();
  const q = useOperation(initial.id, initial);
  const op = q.data ?? initial;
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={kind(op.kind)} description={dateTime(op.created_at)} wide>
      <div className="flex flex-col gap-4">
        {q.error && <ErrorNote error={q.error} reason />}
        {canCancel(op) && <CancelButton op={op} />}
        <OperationView op={op} destinations={destinations} onRestore={onRestore} onVerify={onVerify} />
      </div>
    </Dialog>
  );
}
