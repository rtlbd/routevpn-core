import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { date, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { Button, DataTable, DefList, Dialog, DialogActions, Empty, ErrorNote, LoadMore, Panel } from "@/ui";
import { serialText } from "../export";
import { CardActions, OwnerLine } from "./CardActions";
import { CardBadge, FilterSelect, SearchBox } from "./controls";
import { ownerLabel, parseCardSearch, useDebounced, type Card, type CardStatus, type Mode } from "./shared";

export function Cards({ mode, reseller, batchId, compact }: { mode: Mode; reseller: string; batchId?: string; compact?: boolean }) {
  const { t } = useTranslation();
  const admin = mode === "admin";
  const [openId, setOpenId] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [status, setStatus] = useState<"" | CardStatus>("");
  const query = useDebounced(q.trim());
  const search = parseCardSearch(query);
  const valid = search !== null;
  const list = useBeforePages<Card, string>(
    [mode, "cards", "list", reseller, batchId ?? "", status, query],
    (before, limit) => {
      const qp = { before, limit, ...(status ? { status } : {}), ...(search ?? {}), ...(batchId ? { batch_id: batchId } : {}) };
      return admin
        ? unwrap(api.GET("/api/v1/admin/cards", { params: { query: { ...qp, ...(reseller ? { reseller_id: reseller } : {}) } } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/cards", { params: { query: qp } })).then((r) => r.data);
    },
    50,
    valid,
  );
  // Read from the list, so it is never older than the row: a card that an
  // action takes out of the filtered list closes with it.
  const open = list.rows?.find((c) => c.id === openId);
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
        onRowClick={(c) => setOpenId(c.id)}
        columns={[
          { key: "serial", header: t("cards.serial"), cell: (c) => <span className="font-mono text-muted">{serialText(c.serial)}</span> },
          {
            key: "hint",
            header: t("cards.number"),
            primary: true,
            cell: (c) => <span className="whitespace-nowrap font-mono">•••• •••• {c.hint}</span>,
          },
          ...(batchId ? [] : [{ key: "batch", header: t("cards.batch"), cell: (c: Card) => c.batch_name }]),
          ...(compact ? [] : [{ key: "own", header: t("cards.owner"), cell: (c: Card) => (c.account ? ownerLabel(c.account, t) : "—") }]),
          {
            key: "st",
            header: t("cards.cardStatus"),
            cell: (c) => (
              <span className="flex flex-col items-start gap-0.5">
                <CardBadge status={c.status} />
                {c.suspend_reason && <span className="text-[12.5px] text-muted">{c.suspend_reason}</span>}
              </span>
            ),
          },
          ...(compact ? [] : [{ key: "act", header: t("cards.activatedAt"), cell: (c: Card) => date(c.activated_at) }]),
          { key: "end", header: t("cards.endsAt"), cell: (c) => date(c.subscription_ends_at) },
        ]}
        card={(c) => (
          <span className="flex items-center justify-between gap-3">
            <span className="min-w-0">
              <span className="block font-mono">•••• {c.hint}</span>
              <span className="block truncate text-[12.5px] text-muted">
                {serialText(c.serial)}
                {batchId ? "" : ` · ${c.batch_name}`}
              </span>
            </span>
            <span className="flex shrink-0 flex-col items-end gap-1">
              <CardBadge status={c.status} />
              {c.subscription_ends_at && <span className="text-[12.5px] text-muted">{date(c.subscription_ends_at)}</span>}
            </span>
          </span>
        )}
        empty={<Empty title={query || status ? t("cards.noMatch") : t("cards.noCards")} />}
        footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
      />
      <ErrorNote error={list.error} className="m-4" />
      {open && <CardDetail mode={mode} card={open} onClose={() => setOpenId(null)} />}
    </>
  );
  return compact ? body : <Panel flush>{body}</Panel>;
}

/** One card: its state, its owner and what can be done with it. */
function CardDetail({ mode, card: c, onClose }: { mode: Mode; card: Card; onClose: () => void }) {
  const { t } = useTranslation();
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={`${t("cards.card")} ${serialText(c.serial)}`}>
      <div className="mb-3 flex items-center justify-between gap-3">
        <span className="font-mono text-[17px]">•••• •••• {c.hint}</span>
        <CardBadge status={c.status} />
      </div>
      <DefList
        items={[
          [t("cards.batch"), c.batch_name],
          ...(c.account ? ([[t("cards.owner"), <OwnerLine key="o" mode={mode} card={c} />]] as [ReactNode, ReactNode][]) : []),
          [t("cards.activatedAt"), date(c.activated_at)],
          [t("cards.endsAt"), date(c.subscription_ends_at)],
          [t("cards.resets"), c.rebind_pending ? t("cards.waiting") : num(c.reset_count)],
          ...(c.suspend_reason ? ([[t("cards.status.suspended"), c.suspend_reason]] as [ReactNode, ReactNode][]) : []),
        ]}
      />
      <div className="mt-4 flex">
        <CardActions mode={mode} card={c} size="md" />
      </div>
      <DialogActions>
        <Button onClick={onClose}>{t("common.close")}</Button>
      </DialogActions>
    </Dialog>
  );
}
