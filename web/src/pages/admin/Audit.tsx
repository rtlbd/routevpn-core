import { getRouteApi } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime } from "@/lib/format";
import { useCursorPages } from "@/lib/paging";
import { AUDIT_ACTION_MAX, AUDIT_TARGET_MAX, useDebouncedParam, validateAuditSearch } from "@/lib/search";
import { DataTable, Dialog, Empty, Input, LoadMore, PageHeader, Panel } from "@/ui";
import { LocationNote, Origin } from "../location";
import { AuditDetail } from "./AuditDetail";
import { Filters } from "./common";

export { auditLabel } from "./AuditDetail";

const route = getRouteApi("/authed/admin/audit");

export default function Audit() {
  const { t } = useTranslation();
  const search = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validateAuditSearch({ ...prev, ...patch }), replace: true });
  const [action, setAction] = useDebouncedParam(search.action ?? "", (v) => update({ action: v }), AUDIT_ACTION_MAX);
  const [target, setTarget] = useDebouncedParam(search.target ?? "", (v) => update({ target: v }), AUDIT_TARGET_MAX);
  const [open, setOpen] = useState<Schemas["AuditEntry"] | null>(null);
  const a = search.action ?? "";
  const tid = search.target ?? "";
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
            <Input placeholder={t("audit.action")} aria-label={t("audit.action")} value={action} onChange={(e) => setAction(e.target.value)} maxLength={AUDIT_ACTION_MAX} className="h-9 min-w-0 flex-1 font-mono text-[13px] sm:w-56" />
            <Input placeholder={t("audit.targetId")} aria-label={t("audit.targetId")} value={target} onChange={(e) => setTarget(e.target.value)} maxLength={AUDIT_TARGET_MAX} className="h-9 min-w-0 flex-1 font-mono text-[13px] sm:w-72" />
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
            { key: "from", header: t("audit.from"), cell: (e) => <Origin ip={e.client_ip} country={e.client_country} city={e.client_city} /> },
          ]}
          empty={<Empty title={t("audit.none")} />}
          footer={
            <>
              <LocationNote />
              <LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />
            </>
          }
        />
      </Panel>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(null)} title={open?.action ?? ""} wide>
        {open && <AuditDetail entry={open} />}
      </Dialog>
    </>
  );
}
