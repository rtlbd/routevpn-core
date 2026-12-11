import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download, Search } from "lucide-react";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, dateTime, money, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import {
  Badge,
  Button,
  DataTable,
  DefList,
  Dialog,
  DialogActions,
  Empty,
  ErrorNote,
  Field,
  fieldErrors,
  Input,
  LoadMore,
  PageHeader,
  Panel,
  Select,
  Stat,
  StatRow,
  useToast,
  type Tone,
} from "@/ui";
import { ActionButton } from "../admin/common";
import { savePdf, saveCsv, serialText, type CardSheet, type ExportFormat } from "./export";

// The card manager (ADR-0032), for staff (every batch, every reseller) and
// for a reseller (its own batches, paid from its wallet).

type Mode = "admin" | "reseller";
type Batch = Schemas["CardBatch"];
type Card = Schemas["Card"];
type CardStatus = Card["status"];
type BatchStatus = Batch["status"];

const cardTone: Record<CardStatus, Tone> = { not_active: "neutral", active: "ok", expired: "warn", pending: "warn", suspended: "danger", removed: "neutral" };
const batchTone: Record<BatchStatus, Tone> = { pending: "warn", active: "ok", suspended: "danger", removed: "neutral" };

export function CardBadge({ status }: { status: CardStatus }) {
  const { t } = useTranslation();
  return <Badge tone={cardTone[status]}>{t(`cards.status.${status}`)}</Badge>;
}

export function BatchBadge({ status }: { status: BatchStatus }) {
  const { t } = useTranslation();
  return <Badge tone={batchTone[status]}>{t(`cards.batchStatus.${status}`)}</Badge>;
}

/** Debounces a search box so typing does not fire a request per key. */
function useDebounced<T>(value: T, ms = 300): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const id = setTimeout(() => setV(value), ms);
    return () => clearTimeout(id);
  }, [value, ms]);
  return v;
}

function SearchBox({ value, onChange, placeholder, label }: { value: string; onChange: (v: string) => void; placeholder: string; label: string }) {
  return (
    <label className="relative flex min-w-0 flex-1 items-center sm:max-w-xs">
      <span className="sr-only">{label}</span>
      <Search className="pointer-events-none absolute left-2.5 size-4 text-muted" aria-hidden />
      <Input value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} className="pl-8" type="search" />
    </label>
  );
}

function FilterSelect({ label, value, onChange, children }: { label: string; value: string; onChange: (v: string) => void; children: ReactNode }) {
  return (
    <label className="flex min-w-0 items-center gap-2 text-sm">
      <span className="shrink-0 text-muted">{label}</span>
      <Select value={value} onChange={(e) => onChange(e.target.value)} className="min-w-0" aria-label={label}>
        {children}
      </Select>
    </label>
  );
}

const statsKey = (mode: Mode, reseller: string) => [mode, "cards", "stats", reseller];

export default function CardManager({ mode }: { mode: Mode }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const admin = mode === "admin";
  const canWrite = admin ? can("cards:write") : true;
  const [tab, setTab] = useState<"batches" | "cards">("batches");
  const [reseller, setReseller] = useState(""); // "" all, "staff", or a reseller ID
  const [open, setOpen] = useState<Batch | null>(null);

  const resellers = useQuery({
    queryKey: ["admin", "resellers"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers", { params: { query: { limit: 200 } } })).then((r) => r.data),
    enabled: admin && can("resellers:read"),
  });
  const stats = useQuery({
    queryKey: statsKey(mode, reseller),
    queryFn: () =>
      admin
        ? unwrap(api.GET("/api/v1/admin/card-stats", { params: { query: reseller ? { reseller_id: reseller } : {} } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/card-stats")).then((r) => r.data),
  });
  const s = stats.data;
  const tile = (v: number | undefined) => (s ? num(v ?? 0) : "—");

  return (
    <>
      <PageHeader title={t("cards.title")} description={admin ? t("cards.leadAdmin") : t("cards.leadReseller")} actions={canWrite && <ResetByNumber mode={mode} />} />
      {admin && resellers.data && (
        <div className="mb-4 flex flex-wrap items-center gap-3">
          <FilterSelect label={t("cards.reseller")} value={reseller} onChange={setReseller}>
            <option value="">{t("cards.allIssuers")}</option>
            <option value="staff">{t("cards.staffOnly")}</option>
            {resellers.data.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </FilterSelect>
        </div>
      )}
      <StatRow>
        <Stat label={t("cards.stat.batches")} value={tile(s?.batches)} />
        <Stat label={t("cards.stat.cards")} value={tile(s?.cards)} />
        <Stat
          label={t("cards.status.not_active")}
          value={tile(s?.not_active)}
          sub={
            [s?.pending ? t("cards.stat.pendingSub", { n: num(s.pending) }) : "", s?.suspended ? t("cards.stat.suspendedSub", { n: num(s.suspended) }) : ""]
              .filter(Boolean)
              .join(" · ") || undefined
          }
        />
        <Stat label={t("cards.status.active")} value={tile(s?.active)} />
        <Stat label={t("cards.status.expired")} value={tile(s?.expired)} tone={s?.expired ? "warn" : undefined} />
      </StatRow>
      <ErrorNote error={stats.error} className="mt-3" />

      {canWrite && <Generate mode={mode} defaultReseller={reseller !== "staff" ? reseller : ""} />}

      <div className="mt-5 mb-3 flex gap-1 border-b border-line" role="tablist">
        {(["batches", "cards"] as const).map((k) => (
          <button
            key={k}
            role="tab"
            aria-selected={tab === k}
            onClick={() => setTab(k)}
            className={`-mb-px border-b-2 px-3 py-2 text-sm font-medium ${tab === k ? "border-ink text-ink" : "border-transparent text-muted hover:text-ink"}`}
          >
            {t(`cards.tab.${k}`)}
          </button>
        ))}
      </div>
      {tab === "batches" ? <Batches mode={mode} reseller={reseller} onOpen={setOpen} /> : <Cards mode={mode} reseller={reseller} />}
      {open && <BatchDetail mode={mode} batch={open} onClose={() => setOpen(null)} />}
    </>
  );
}

async function saveSheet(f: ExportFormat, sheet: CardSheet, id: string) {
  if (f === "pdf") await savePdf(sheet, id);
  else saveCsv(sheet, id);
}

// --- generation -----------------------------------------------------------------------------

function Generate({ mode, defaultReseller }: { mode: Mode; defaultReseller: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const admin = mode === "admin";
  const [name, setName] = useState("");
  const [count, setCount] = useState("100");
  const [planId, setPlanId] = useState("");
  const [resellerId, setResellerId] = useState(defaultReseller);
  const [format, setFormat] = useState<ExportFormat>("pdf");
  const [result, setResult] = useState<{ sheet: CardSheet; id: string; pending: boolean } | null>(null);
  const [exporting, setExporting] = useState(false);
  useEffect(() => setResellerId(defaultReseller), [defaultReseller]);

  const canIssueToReseller = admin && can("resellers:write") && can("resellers:read");
  // Staff: the plans; a reseller (or staff issuing to one): the reseller's offered plans with wholesale prices.
  const adminPlans = useQuery({
    queryKey: ["admin", "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data),
    enabled: admin,
  });
  const resellers = useQuery({
    queryKey: ["admin", "resellers"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers", { params: { query: { limit: 200 } } })).then((r) => r.data),
    enabled: canIssueToReseller,
  });
  const offered = useQuery({
    queryKey: admin ? ["admin", "resellers", resellerId, "plans"] : ["reseller", "plans"],
    queryFn: () =>
      admin
        ? unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/plans", { params: { path: { resellerID: resellerId } } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/plans")).then((r) => r.data),
    enabled: !admin || !!resellerId,
  });
  const account = useQuery({
    queryKey: ["reseller", "account"],
    queryFn: () => unwrap(api.GET("/api/v1/reseller/account")).then((r) => r.data),
    enabled: !admin,
  });

  const wallet = admin ? resellers.data?.find((r) => r.id === resellerId) : account.data;
  const paid = !admin || !!resellerId; // a reseller batch is paid from the wallet
  type Option = { id: string; name: string; days: number; unit?: number };
  const options: Option[] = useMemo(
    () =>
      paid
        ? (offered.data ?? []).filter((p) => p.plan_status === "active").map((p) => ({ id: p.plan_id, name: p.plan_name, days: p.duration_days, unit: p.wholesale_minor }))
        : (adminPlans.data ?? []).filter((p) => p.status === "active").map((p) => ({ id: p.id, name: p.name, days: p.duration_days })),
    [paid, offered.data, adminPlans.data],
  );
  const plan = options.find((p) => p.id === planId) ?? options[0];
  const n = Math.max(0, Math.floor(Number(count) || 0));
  const cost = plan?.unit !== undefined ? plan.unit * n : undefined;
  const before = wallet?.balance_minor;
  const after = cost !== undefined && before !== undefined ? before - cost : undefined;
  const currency = wallet?.currency ?? "BDT";
  const short = after !== undefined && after < 0;

  const m = useMutation({
    mutationFn: async () => {
      const body = { name: name.trim(), plan_id: plan!.id, count: n };
      return admin
        ? unwrap(api.POST("/api/v1/admin/card-batches", { body: resellerId ? { ...body, reseller_id: resellerId } : body })).then((r) => r.data)
        : unwrap(api.POST("/api/v1/reseller/card-batches", { body })).then((r) => r.data);
    },
    onSuccess: async (d) => {
      void qc.invalidateQueries({ queryKey: [mode, "cards"] });
      void qc.invalidateQueries({ queryKey: admin ? ["admin", "resellers"] : ["reseller"] });
      const sheet: CardSheet = { cards: d.numbers.map((number, i) => ({ serial: i + 1, number })), batchName: d.batch.name, planName: d.batch.plan_name, planDays: d.batch.plan_duration_days };
      setResult({ sheet, id: d.batch.id, pending: d.batch.status === "pending" });
      toast(t("cards.created", { count: d.numbers.length }));
      setName("");
      await exportAs(format, sheet, d.batch.id);
    },
  });
  async function exportAs(f: ExportFormat, sheet: CardSheet, id: string) {
    setExporting(true);
    try {
      await saveSheet(f, sheet, id);
    } catch {
      toast(t("cards.exportFailed"), "danger");
    } finally {
      setExporting(false);
    }
  }
  const fe = fieldErrors(m.error);

  return (
    <Panel title={t("cards.generate")} className="mt-5">
      <form
        className="grid gap-4 lg:grid-cols-[1fr_280px]"
        onSubmit={(e) => {
          e.preventDefault();
          if (!m.isPending) m.mutate();
        }}
      >
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t("cards.batchName")} hint={t("cards.batchNameHint")} error={fe.name}>
            {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={100} required />}
          </Field>
          <Field label={t("cards.quantity")} hint={t("cards.quantityHint")} error={fe.count}>
            {(p) => <Input {...p} type="number" inputMode="numeric" min={1} max={10000} value={count} onChange={(e) => setCount(e.target.value)} required />}
          </Field>
          {canIssueToReseller && (
            <Field label={t("cards.issueTo")} error={fe.reseller_id}>
              {(p) => (
                <Select {...p} value={resellerId} onChange={(e) => (setResellerId(e.target.value), setPlanId(""))}>
                  <option value="">{t("cards.staffBatch")}</option>
                  {(resellers.data ?? [])
                    .filter((r) => r.status === "active")
                    .map((r) => (
                      <option key={r.id} value={r.id}>
                        {r.name} · {money(r.balance_minor, r.currency)}
                      </option>
                    ))}
                </Select>
              )}
            </Field>
          )}
          <Field label={t("overview.plan")} error={fe.plan_id}>
            {(p) => (
              <Select {...p} value={plan?.id ?? ""} onChange={(e) => setPlanId(e.target.value)} required>
                {options.length === 0 && <option value="">{t("cards.noPlans")}</option>}
                {options.map((x) => (
                  <option key={x.id} value={x.id}>
                    {x.name} · {t("cards.days", { count: x.days })}
                    {x.unit !== undefined ? ` · ${money(x.unit, currency)}` : ""}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label={t("cards.format")}>
            {(p) => (
              <Select {...p} value={format} onChange={(e) => setFormat(e.target.value as ExportFormat)}>
                <option value="pdf">{t("cards.pdf")}</option>
                <option value="csv">{t("cards.csv")}</option>
              </Select>
            )}
          </Field>
          <p className="text-[12.5px] text-muted sm:col-span-2">{t("cards.noExpiry")}</p>
        </div>

        <div className="flex flex-col gap-3 rounded-[var(--radius)] border border-line bg-surface-2 p-3.5">
          <h3 className="text-[12px] font-semibold uppercase tracking-[0.06em] text-ink-2">{t("cards.summary")}</h3>
          <DefList
            items={[
              [t("cards.cardsToMake"), num(n)],
              [t("cards.unitPrice"), paid ? (plan?.unit !== undefined ? money(plan.unit, currency) : "—") : t("cards.free")],
              [t("cards.cost"), paid ? (cost !== undefined ? money(cost, currency) : "—") : t("cards.free")],
              ...(paid
                ? ([
                    [t("cards.balanceBefore"), before !== undefined ? money(before, currency) : "—"],
                    [t("cards.balanceAfter"), after !== undefined ? <span className={short ? "font-semibold text-danger" : "font-semibold"}>{money(after, currency)}</span> : "—"],
                  ] as [ReactNode, ReactNode][])
                : []),
            ]}
          />
          {short && <p className="text-[12.5px] text-danger">{t("cards.notEnough")}</p>}
          {!Object.keys(fe).length && <ErrorNote error={m.error} />}
          <Button type="submit" variant="primary" busy={m.isPending || exporting} disabled={!plan || n < 1 || n > 10000 || !name.trim() || short}>
            {t("cards.create")}
          </Button>
        </div>
      </form>
      {result && (
        <Dialog open onOpenChange={(o) => !o && setResult(null)} title={t("cards.readyTitle", { count: result.sheet.cards.length })} wide>
          <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("cards.onceOnly")}</p>
          {result.pending && <p className="mt-2 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm">{t("cards.pendingNote")}</p>}
          <ol className="mt-3 grid max-h-64 grid-cols-2 gap-y-1 overflow-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[13px] sm:grid-cols-3">
            {result.sheet.cards.slice(0, 300).map((c) => (
              <li key={c.number}>
                <span className="text-muted">{serialText(c.serial)}</span> {c.number}
              </li>
            ))}
            {result.sheet.cards.length > 300 && <li className="col-span-full text-muted">{t("cards.more", { n: num(result.sheet.cards.length - 300) })}</li>}
          </ol>
          <div className="mt-3 flex flex-wrap gap-2">
            <Button variant="primary" busy={exporting} onClick={() => void exportAs("pdf", result.sheet, result.id)}>
              <Download className="size-4" aria-hidden /> {t("cards.downloadPdf")}
            </Button>
            <Button onClick={() => void exportAs("csv", result.sheet, result.id)}>
              <Download className="size-4" aria-hidden /> {t("cards.downloadCsv")}
            </Button>
          </div>
          <DialogActions>
            <Button onClick={() => setResult(null)}>{t("cards.saved")}</Button>
          </DialogActions>
        </Dialog>
      )}
    </Panel>
  );
}

// --- batches ---------------------------------------------------------------------------------

function batchAction(id: string, action: "approve" | "suspend" | "reactivate" | "remove", reason: string) {
  const path = { params: { path: { batchID: id } }, body: { reason } };
  switch (action) {
    case "approve":
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/approve", path));
    case "suspend":
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/suspend", path));
    case "reactivate":
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/reactivate", path));
    default:
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/remove", path));
  }
}

function BatchActions({ batch, size = "sm" }: { batch: Batch; size?: "sm" | "md" }) {
  const { t } = useTranslation();
  const { profile } = useAuth();
  if (batch.status === "removed") return null;
  const inv = [["admin", "cards"]];
  return (
    <span className="flex flex-wrap items-center gap-1.5" onClick={(e) => e.stopPropagation()}>
      {batch.status === "pending" ? (
        // A second administrator approves a staff batch; its creator cannot.
        profile && batch.created_by !== profile.id ? (
          <ActionButton size={size} variant="primary" label={t("cards.approve")} title={t("cards.approveTitle", { name: batch.name })}
            body={t("cards.approveBody", { n: num(batch.counts.pending) })} reason action={(r) => batchAction(batch.id, "approve", r)} invalidate={inv}
            done={t("cards.approved")} />
        ) : (
          <span className="text-[12.5px] text-muted">{t("cards.awaitingOther")}</span>
        )
      ) : batch.status === "active" ? (
        <ActionButton size={size} label={t("cards.suspend")} title={t("cards.suspendTitle", { name: batch.name })} body={t("cards.suspendBody")} reason
          action={(r) => batchAction(batch.id, "suspend", r)} invalidate={inv} done={t("cards.suspended")} />
      ) : (
        <ActionButton size={size} label={t("cards.reactivate")} title={t("cards.reactivateTitle", { name: batch.name })} body={t("cards.reactivateBody")} reason
          action={(r) => batchAction(batch.id, "reactivate", r)} invalidate={inv} done={t("cards.reactivated")} />
      )}
      <ActionButton size={size} variant="danger" label={t("cards.remove")} title={t("cards.removeTitle", { name: batch.name })} body={t("cards.removeBody", { n: num(batch.counts.not_active + batch.counts.pending + batch.counts.suspended) })}
        reason confirm={t("cards.removeConfirm")} action={(r) => batchAction(batch.id, "remove", r)} invalidate={inv} done={t("cards.removed")} />
    </span>
  );
}

function Batches({ mode, reseller, onOpen }: { mode: Mode; reseller: string; onOpen: (b: Batch) => void }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const admin = mode === "admin";
  const [q, setQ] = useState("");
  const [status, setStatus] = useState<"" | BatchStatus>("");
  const query = useDebounced(q.trim());
  const list = useBeforePages<Batch, string>([mode, "cards", "batches", reseller, status, query], (before, limit) => {
    const qp = { before, limit, ...(status ? { status } : {}), ...(query ? { q: query } : {}) };
    return admin
      ? unwrap(api.GET("/api/v1/admin/card-batches", { params: { query: { ...qp, ...(reseller ? { reseller_id: reseller } : {}) } } })).then((r) => r.data)
      : unwrap(api.GET("/api/v1/reseller/card-batches", { params: { query: qp } })).then((r) => r.data);
  });
  return (
    <Panel flush>
      <div className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-3">
        <SearchBox value={q} onChange={setQ} placeholder={t("cards.searchBatches")} label={t("cards.searchBatches")} />
        <FilterSelect label={t("cards.batchStatusLabel")} value={status} onChange={(v) => setStatus(v as "" | BatchStatus)}>
          <option value="">{t("cards.liveBatches")}</option>
          {mode === "admin" && <option value="pending">{t("cards.batchStatus.pending")}</option>}
          <option value="active">{t("cards.batchStatus.active")}</option>
          <option value="suspended">{t("cards.batchStatus.suspended")}</option>
          <option value="removed">{t("cards.batchStatus.removed")}</option>
        </FilterSelect>
      </div>
      <DataTable
        rows={list.rows}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(b) => b.id}
        onRowClick={onOpen}
        columns={[
          {
            key: "name",
            header: t("cards.batch"),
            primary: true,
            cell: (b) => (
              <span className="flex flex-col">
                <span className="font-medium">{b.name}</span>
                <span className="text-[12.5px] text-muted">
                  {b.plan_name} · {t("cards.days", { count: b.plan_duration_days })}
                </span>
              </span>
            ),
          },
          ...(admin ? [{ key: "issuer", header: t("cards.reseller"), cell: (b: Batch) => b.reseller_name ?? t("cards.staff") }] : []),
          { key: "count", header: t("cards.stat.cards"), numeric: true, cell: (b) => num(b.count) },
          { key: "na", header: t("cards.status.not_active"), numeric: true, cell: (b) => num(b.counts.not_active + b.counts.pending + b.counts.suspended) },
          { key: "act", header: t("cards.status.active"), numeric: true, cell: (b) => num(b.counts.active) },
          { key: "exp", header: t("cards.status.expired"), numeric: true, cell: (b) => num(b.counts.expired) },
          { key: "st", header: t("cards.batchStatusLabel"), cell: (b) => <BatchBadge status={b.status} /> },
          { key: "at", header: t("cards.createdAt"), cell: (b) => date(b.created_at), desktopOnly: true },
          ...(admin && can("cards:write") ? [{ key: "x", header: <span className="sr-only">{t("common.actions")}</span>, cell: (b: Batch) => <BatchActions batch={b} /> }] : []),
        ]}
        empty={<Empty title={query || status ? t("cards.noMatch") : t("cards.noBatches")}>{!query && !status ? t("cards.noBatchesBody") : undefined}</Empty>}
        footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
      />
      <ErrorNote error={list.error} className="m-4" />
    </Panel>
  );
}

function BatchDetail({ mode, batch: initial, onClose }: { mode: Mode; batch: Batch; onClose: () => void }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const admin = mode === "admin";
  const b = useQuery({
    queryKey: [mode, "cards", "batch", initial.id],
    queryFn: () =>
      admin
        ? unwrap(api.GET("/api/v1/admin/card-batches/{batchID}", { params: { path: { batchID: initial.id } } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/card-batches/{batchID}", { params: { path: { batchID: initial.id } } })).then((r) => r.data),
    initialData: initial,
  });
  const x = b.data;
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={x.name} wide>
      <div className="flex flex-wrap items-center gap-2">
        <BatchBadge status={x.status} />
        {admin && can("cards:write") && <BatchActions batch={x} size="sm" />}
      </div>
      <div className="mt-3 grid gap-4 sm:grid-cols-2">
        <DefList
          items={[
            [t("overview.plan"), `${x.plan_name} · ${t("cards.days", { count: x.plan_duration_days })}`],
            [t("cards.reseller"), x.reseller_name ?? t("cards.staff")],
            [t("cards.createdAt"), dateTime(x.created_at)],
            ...(x.approved_at && !x.reseller_id ? ([[t("cards.approvedAt"), dateTime(x.approved_at)]] as [ReactNode, ReactNode][]) : []),
            ...(x.suspended_at ? ([[t("cards.suspendedAt"), `${dateTime(x.suspended_at)} · ${x.suspend_reason ?? ""}`]] as [ReactNode, ReactNode][]) : []),
            ...(x.removed_at ? ([[t("cards.removedAt"), `${dateTime(x.removed_at)} · ${x.remove_reason ?? ""}`]] as [ReactNode, ReactNode][]) : []),
          ]}
        />
        <DefList
          items={[
            [t("cards.stat.cards"), num(x.count)],
            [t("cards.status.not_active"), num(x.counts.not_active)],
            ...(x.counts.pending ? ([[t("cards.status.pending"), num(x.counts.pending)]] as [ReactNode, ReactNode][]) : []),
            [t("cards.status.suspended"), num(x.counts.suspended)],
            [t("cards.status.active"), num(x.counts.active)],
            [t("cards.status.expired"), num(x.counts.expired)],
          ]}
        />
      </div>
      {(admin ? can("cards:write") : true) && x.status === "active" && x.counts.not_active > 0 && <ExportUnused mode={mode} batch={x} />}
      <div className="mt-4 max-h-[50vh] overflow-auto rounded-[var(--radius)] border border-line">
        <Cards mode={mode} reseller="" batchId={x.id} compact />
      </div>
      <DialogActions>
        <Button onClick={onClose}>{t("common.close")}</Button>
      </DialogActions>
    </Dialog>
  );
}

/** Downloads a batch's unused cards again, for a lost export. */
function ExportUnused({ mode, batch }: { mode: Mode; batch: Batch }) {
  const { t } = useTranslation();
  const toast = useToast();
  const [unavailable, setUnavailable] = useState(0);
  const m = useMutation({
    mutationFn: async (f: ExportFormat) => {
      const req = { params: { path: { batchID: batch.id } } };
      const d =
        mode === "admin"
          ? (await unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/export", req))).data
          : (await unwrap(api.POST("/api/v1/reseller/card-batches/{batchID}/export", req))).data;
      setUnavailable(d.unavailable);
      if (d.cards.length === 0) return 0;
      await saveSheet(f, { cards: d.cards, batchName: d.batch.name, planName: d.batch.plan_name, planDays: d.batch.plan_duration_days }, `${d.batch.id}-unused`);
      return d.cards.length;
    },
    onSuccess: (n) => n > 0 && toast(t("cards.exported", { count: n })),
  });
  return (
    <div className="mt-4 flex flex-col gap-2 rounded-[var(--radius)] border border-line bg-surface-2 p-3">
      <p className="text-sm">{t("cards.exportUnusedLead", { n: num(batch.counts.not_active) })}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" busy={m.isPending && m.variables === "pdf"} disabled={m.isPending} onClick={() => m.mutate("pdf")}>
          <Download className="size-4" aria-hidden /> {t("cards.exportUnusedPdf")}
        </Button>
        <Button size="sm" busy={m.isPending && m.variables === "csv"} disabled={m.isPending} onClick={() => m.mutate("csv")}>
          <Download className="size-4" aria-hidden /> {t("cards.exportUnusedCsv")}
        </Button>
      </div>
      {unavailable > 0 && <p className="text-[12.5px] text-warn">{t("cards.exportUnavailable", { n: num(unavailable) })}</p>}
      <ErrorNote error={m.error} />
    </div>
  );
}

// --- cards -----------------------------------------------------------------------------------

function resetCard(mode: Mode, id: string, reason: string) {
  const req = { params: { path: { cardID: id } }, body: { reason } };
  return mode === "admin"
    ? unwrap(api.POST("/api/v1/admin/cards/{cardID}/reset", req))
    : unwrap(api.POST("/api/v1/reseller/cards/{cardID}/reset", req));
}

function Cards({ mode, reseller, batchId, compact }: { mode: Mode; reseller: string; batchId?: string; compact?: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const admin = mode === "admin";
  const canReset = admin ? can("cards:write") : true;
  const [q, setQ] = useState("");
  const [status, setStatus] = useState<"" | CardStatus>("");
  const query = useDebounced(q.trim());
  // "#42" or "#00042" is a serial, as printed on the card.
  const serial = /^#\d{1,5}$/.test(query) ? Number(query.slice(1)) : 0;
  const valid = query === "" || /^\d{1,4}$/.test(query) || /^\d{12}$/.test(query) || (serial >= 1 && serial <= 10000);
  const list = useBeforePages<Card, string>(
    [mode, "cards", "list", reseller, batchId ?? "", status, query],
    (before, limit) => {
      const search = serial ? { serial } : query ? { q: query } : {};
      const qp = { before, limit, ...(status ? { status } : {}), ...search, ...(batchId ? { batch_id: batchId } : {}) };
      return admin
        ? unwrap(api.GET("/api/v1/admin/cards", { params: { query: { ...qp, ...(reseller ? { reseller_id: reseller } : {}) } } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/cards", { params: { query: qp } })).then((r) => r.data);
    },
    50,
    valid,
  );
  const body = (
    <>
      <div className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-3">
        <SearchBox value={q} onChange={setQ} placeholder={t("cards.searchCards")} label={t("cards.searchCards")} />
        <FilterSelect label={t("cards.cardStatus")} value={status} onChange={(v) => setStatus(v as "" | CardStatus)}>
          <option value="">{t("cards.allStates")}</option>
          {(["not_active", "active", "expired", ...(mode === "admin" ? (["pending"] as const) : []), "suspended", "removed"] as const).map((k) => (
            <option key={k} value={k}>
              {t(`cards.status.${k}`)}
            </option>
          ))}
        </FilterSelect>
      </div>
      {!valid && <p className="px-4 py-3 text-sm text-danger">{t("cards.searchHint")}</p>}
      <DataTable
        rows={valid ? list.rows : []}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(c) => c.id}
        columns={[
          { key: "serial", header: t("cards.serial"), cell: (c) => <span className="font-mono text-muted">{serialText(c.serial)}</span> },
          { key: "hint", header: t("cards.number"), primary: true, cell: (c) => <span className="whitespace-nowrap font-mono">•••• •••• {c.hint}</span> },
          ...(batchId ? [] : [{ key: "batch", header: t("cards.batch"), cell: (c: Card) => c.batch_name }]),
          { key: "st", header: t("cards.cardStatus"), cell: (c) => <CardBadge status={c.status} /> },
          { key: "act", header: t("cards.activatedAt"), cell: (c) => date(c.activated_at) },
          { key: "end", header: t("cards.endsAt"), cell: (c) => date(c.subscription_ends_at) },
          { key: "rs", header: t("cards.resets"), numeric: true, desktopOnly: compact, cell: (c) => (c.rebind_pending ? <Badge tone="info">{t("cards.waiting")}</Badge> : num(c.reset_count)) },
          ...(canReset
            ? [
                {
                  key: "x",
                  header: <span className="sr-only">{t("common.actions")}</span>,
                  cell: (c: Card) =>
                    c.activated_at && !c.rebind_pending ? (
                      <ActionButton size="sm" label={t("cards.resetShort")} title={t("cards.resetTitle")} body={t("cards.resetLead")} reason confirm={t("cards.resetConfirm")}
                        action={(r) => resetCard(mode, c.id, r)} invalidate={[[mode, "cards"]]} done={t("cards.resetDone")} />
                    ) : null,
                },
              ]
            : []),
        ]}
        empty={<Empty title={query || status ? t("cards.noMatch") : t("cards.noCards")} />}
        footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
      />
      <ErrorNote error={list.error} className="m-4" />
    </>
  );
  return compact ? body : <Panel flush>{body}</Panel>;
}

/** Reset by number, for a customer who has the card in hand. */
function ResetByNumber({ mode }: { mode: Mode }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [code, setCode] = useState("");
  const [reason, setReason] = useState("");
  const m = useMutation({
    mutationFn: () => {
      const body = { code: code.trim(), reason: reason.trim() };
      return mode === "admin" ? unwrap(api.POST("/api/v1/admin/cards/reset", { body })) : unwrap(api.POST("/api/v1/reseller/cards/reset", { body }));
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [mode, "cards"] });
      toast(t("cards.resetDone"));
      close();
    },
  });
  const fe = fieldErrors(m.error);
  function close() {
    setOpen(false);
    setCode("");
    setReason("");
    m.reset();
  }
  return (
    <>
      <Button onClick={() => setOpen(true)}>{t("cards.reset")}</Button>
      {open && (
        <Dialog open onOpenChange={(o) => !o && close()} title={t("cards.resetTitle")} description={t("cards.resetLead")}>
          <form className="flex flex-col gap-4" onSubmit={(e) => (e.preventDefault(), m.mutate())}>
            <Field label={t("cards.number")} hint={t("cards.numberHint")} error={fe.code}>
              {(p) => <Input {...p} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 12))} inputMode="numeric" pattern="[0-9]{12}" placeholder="431448376033" required autoComplete="off" />}
            </Field>
            <Field label={t("admin.reason")} hint={t("cards.reasonHint")} error={fe.reason}>
              {(p) => <Input {...p} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} required />}
            </Field>
            {!Object.keys(fe).length && <ErrorNote error={m.error} />}
            <DialogActions>
              <Button onClick={close}>{t("common.cancel")}</Button>
              <Button type="submit" variant="danger" busy={m.isPending}>
                {t("cards.resetConfirm")}
              </Button>
            </DialogActions>
          </form>
        </Dialog>
      )}
    </>
  );
}
