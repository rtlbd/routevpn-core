import { useMutation, useQuery } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, num } from "@/lib/format";
import { Button, DefList, Dialog, DialogActions, ErrorNote, useToast } from "@/ui";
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
            ...(x.approved_at && !x.reseller_id
              ? ([[t("cards.approvedAt"), x.self_approved ? `${dateTime(x.approved_at)} · ${t("cards.selfApproved")}` : dateTime(x.approved_at)]] as [ReactNode, ReactNode][])
              : []),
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
