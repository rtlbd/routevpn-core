import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { Badge, DataTable, Empty, ErrorNote, LoadMore, Panel } from "@/ui";
import { ActionButton } from "../../admin/common";
import { serialText } from "../export";
import { CardBadge, FilterSelect, SearchBox } from "./controls";
import { useDebounced, type Card, type CardStatus, type Mode } from "./shared";

function resetCard(mode: Mode, id: string, reason: string) {
  const req = { params: { path: { cardID: id } }, body: { reason } };
  return mode === "admin"
    ? unwrap(api.POST("/api/v1/admin/cards/{cardID}/reset", req))
    : unwrap(api.POST("/api/v1/reseller/cards/{cardID}/reset", req));
}

export function Cards({ mode, reseller, batchId, compact }: { mode: Mode; reseller: string; batchId?: string; compact?: boolean }) {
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
