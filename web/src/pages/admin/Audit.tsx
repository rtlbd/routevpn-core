import type { TFunction } from "i18next";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime } from "@/lib/format";
import { useCursorPages } from "@/lib/paging";
import { DataTable, Dialog, Empty, Input, LoadMore, PageHeader, Panel } from "@/ui";
import { Filters } from "./common";

/** "admin.reseller_wallet_credit" → "Admin · reseller wallet credit". */
export function auditLabel(t: TFunction, action: string): string {
  const [scope, ...rest] = action.split(".");
  const key = `audit.scope.${scope}`;
  const s = t(key, { defaultValue: scope });
  return `${s} · ${rest.join(" ").replace(/_/g, " ")}`;
}

export default function Audit() {
  const { t } = useTranslation();
  const [action, setAction] = useState("");
  const [target, setTarget] = useState("");
  const [open, setOpen] = useState<Schemas["AuditEntry"] | null>(null);
  const a = action.trim();
  const tid = target.trim();
  const list = useCursorPages(["admin", "audit", a, tid], (cursor) =>
    unwrap(api.GET("/api/v1/admin/audit-logs", { params: { query: { cursor, limit: 50, ...(a ? { action: a } : {}), ...(/^[0-9a-f-]{36}$/i.test(tid) ? { target_id: tid } : {}) } } })),
  );
  return (
    <>
      <PageHeader title={t("nav.audit")} description={t("audit.lead")} />
      <Panel
        flush
        actions={
          <Filters>
            <Input placeholder={t("audit.action")} aria-label={t("audit.action")} value={action} onChange={(e) => setAction(e.target.value)} className="h-9 min-w-0 flex-1 font-mono text-[13px] sm:w-56" />
            <Input placeholder={t("audit.targetId")} aria-label={t("audit.targetId")} value={target} onChange={(e) => setTarget(e.target.value)} className="h-9 min-w-0 flex-1 font-mono text-[13px] sm:w-72" />
          </Filters>
        }
      >
        <DataTable
          rows={list.rows}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(e) => String(e.id)}
          onRowClick={setOpen}
          columns={[
            { key: "a", header: t("audit.event"), primary: true, cell: (e) => <span className="font-mono text-[13px]">{e.action}</span> },
            { key: "when", header: t("common.date"), cell: (e) => dateTime(e.occurred_at) },
            { key: "actor", header: t("audit.actor"), cell: (e) => (e.actor_id ? <span className="font-mono text-[12.5px]">{e.actor_id.slice(0, 8)}</span> : t(`audit.actorType.${e.actor_type}`)) },
            { key: "target", header: t("audit.target"), cell: (e) => (e.target_type ? `${e.target_type} ${e.target_id?.slice(0, 8) ?? ""}` : "—") },
            { key: "ip", header: "IP", desktopOnly: true, cell: (e) => <span className="font-mono text-[12.5px]">{e.client_ip ?? "—"}</span> },
          ]}
          empty={<Empty title={t("audit.none")} />}
          footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
        />
      </Panel>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(null)} title={open?.action ?? ""} wide>
        {open && <pre className="max-h-[60vh] overflow-auto rounded-[var(--radius)] bg-surface-2 p-3 font-mono text-[12px] leading-relaxed">{JSON.stringify(open, null, 2)}</pre>}
      </Dialog>
    </>
  );
}
