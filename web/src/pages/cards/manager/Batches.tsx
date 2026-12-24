import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { DataTable, Empty, ErrorNote, LoadMore, Panel } from "@/ui";
import { BatchActions } from "./BatchActions";
import { BatchBadge, BatchUse, FilterSelect, SearchBox } from "./controls";
import { useDebounced, type Batch, type BatchStatus, type Mode } from "./shared";

export function Batches({ mode, reseller, onOpen }: { mode: Mode; reseller: string; onOpen: (b: Batch) => void }) {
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
          { key: "use", header: t("cards.used"), cell: (b) => <BatchUse batch={b} /> },
          { key: "st", header: t("cards.batchStatusLabel"), cell: (b) => <BatchBadge status={b.status} /> },
          { key: "at", header: t("cards.createdAt"), cell: (b) => date(b.created_at), desktopOnly: true },
          ...(admin && can("cards:write")
            ? [
                {
                  key: "x",
                  header: <span className="sr-only">{t("common.actions")}</span>,
                  cell: (b: Batch) => b.status === "pending" && <BatchActions batch={b} approveOnly />,
                  desktopOnly: true,
                },
              ]
            : []),
        ]}
        card={(b) => (
          <span className="flex flex-col gap-2">
            <span className="flex items-start justify-between gap-3">
              <span className="min-w-0">
                <span className="block truncate font-medium">{b.name}</span>
                <span className="block text-[12.5px] text-muted">
                  {b.plan_name} · {t("cards.days", { count: b.plan_duration_days })}
                  {admin && b.reseller_name ? ` · ${b.reseller_name}` : ""}
                </span>
              </span>
              <BatchBadge status={b.status} />
            </span>
            <BatchUse batch={b} />
          </span>
        )}
        empty={<Empty title={query || status ? t("cards.noMatch") : t("cards.noBatches")}>{!query && !status ? t("cards.noBatchesBody") : undefined}</Empty>}
        footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
      />
      <ErrorNote error={list.error} className="m-4" />
    </Panel>
  );
}
