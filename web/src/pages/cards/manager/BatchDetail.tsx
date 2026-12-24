import { useMutation, useQuery } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, dateTime, num } from "@/lib/format";
import { Button, Dialog, ErrorNote, useToast } from "@/ui";
import type { ExportFormat } from "../export";
import { BatchActions } from "./BatchActions";
import { Cards } from "./Cards";
import { BatchBadge } from "./controls";
import { saveSheet, type Batch, type Mode } from "./shared";

export function BatchDetail({ mode, batch: initial, onClose }: { mode: Mode; batch: Batch; onClose: () => void }) {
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
      <div className="flex items-start justify-between gap-3">
        <p className="text-sm text-ink-2">
          {[x.plan_name, t("cards.days", { count: x.plan_duration_days }), ...(admin ? [x.reseller_name ?? t("cards.staff")] : []), date(x.created_at)].join(" · ")}
        </p>
        <BatchBadge status={x.status} />
      </div>
      <dl className="mt-3 grid grid-cols-4 divide-x divide-line rounded-[var(--radius)] border border-line text-center">
        {(
          [
            [t("cards.stat.cards"), x.count],
            [t("cards.status.not_active"), x.counts.not_active + x.counts.pending],
            [t("cards.status.active"), x.counts.active],
            [t("cards.status.expired"), x.counts.expired],
          ] as const
        ).map(([label, v]) => (
          <div key={label} className="flex flex-col-reverse px-1 py-2.5">
            <dt className="text-[12.5px] text-muted">{label}</dt>
            <dd className="num text-[18px] font-semibold">{num(v)}</dd>
          </div>
        ))}
      </dl>
      {/* Staff batches only: a reseller's batch needs no approval. */}
      {admin && x.approved_at && !x.reseller_id && (
        <p className="mt-2 text-[13px] text-ink-2">
          {[`${t("cards.approvedAt")}: ${dateTime(x.approved_at)}`, ...(x.self_approved ? [t("cards.selfApproved")] : [])].join(" · ")}
        </p>
      )}
      {x.counts.suspended > 0 && <p className="mt-2 text-[13px] text-danger">{`${t("cards.status.suspended")}: ${num(x.counts.suspended)}`}</p>}
      {x.suspended_at && <p className="mt-2 text-[13px] text-ink-2">{`${t("cards.suspendedAt")}: ${dateTime(x.suspended_at)} · ${x.suspend_reason ?? ""}`}</p>}
      {x.removed_at && <p className="mt-2 text-[13px] text-ink-2">{`${t("cards.removedAt")}: ${dateTime(x.removed_at)} · ${x.remove_reason ?? ""}`}</p>}
      {(admin ? can("cards:write") : true) && x.status === "active" && x.counts.not_active > 0 && <ExportUnused mode={mode} batch={x} />}
      <div className="mt-4 max-h-[42vh] overflow-auto rounded-[var(--radius)] border border-line">
        <Cards mode={mode} reseller="" batchId={x.id} compact />
      </div>
      <div className="mt-4 flex flex-wrap items-center justify-between gap-2">
        {admin && can("cards:write") ? <BatchActions batch={x} size="md" /> : <span />}
        <Button onClick={onClose}>{t("common.close")}</Button>
      </div>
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
    onSuccess: (n) => n > 0 && toast(t("cards.exported", { count: n, n: num(n) })),
  });
  return (
    <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5">
      <p className="text-sm">{t("cards.exportUnusedShort", { count: batch.counts.not_active, n: num(batch.counts.not_active) })}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" busy={m.isPending && m.variables === "pdf"} disabled={m.isPending} onClick={() => m.mutate("pdf")}>
          <Download className="size-4" aria-hidden /> PDF
        </Button>
        <Button size="sm" busy={m.isPending && m.variables === "csv"} disabled={m.isPending} onClick={() => m.mutate("csv")}>
          <Download className="size-4" aria-hidden /> CSV
        </Button>
      </div>
      {unavailable > 0 && <p className="text-[12.5px] text-warn">{t("cards.exportUnavailable", { n: num(unavailable) })}</p>}
      <ErrorNote error={m.error} />
    </div>
  );
}
