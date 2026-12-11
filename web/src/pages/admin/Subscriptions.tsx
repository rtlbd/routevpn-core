import { useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { date, relative } from "@/lib/format";
import { useCursorPages } from "@/lib/paging";
import { DataTable, Empty, LoadMore, PageHeader, Panel, Select } from "@/ui";
import { Status } from "../status";

const STATUSES = ["active", "suspended", "expired", "cancelled"] as const;

export default function Subscriptions() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [status, setStatus] = useState<string>("active");
  const list = useCursorPages(["admin", "subscriptions", status], (cursor) =>
    unwrap(api.GET("/api/v1/admin/subscriptions", { params: { query: { cursor, limit: 50, ...(status ? { status: status as (typeof STATUSES)[number] } : {}) } } })),
  );
  return (
    <>
      <PageHeader title={t("nav.subscriptions")} description={t("adminSubs.lead")} />
      <Panel
        flush
        actions={
          <Select value={status} onChange={(e) => setStatus(e.target.value)} className="h-9 w-auto" aria-label={t("common.status")}>
            <option value="">{t("admin.anyStatus")}</option>
            {STATUSES.map((s) => (
              <option key={s} value={s}>
                {t(`status.${s}`)}
              </option>
            ))}
          </Select>
        }
      >
        <DataTable
          rows={list.rows}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(s) => s.id}
          onRowClick={(s) => void navigate({ to: "/admin/users/$userId", params: { userId: s.user_id } })}
          columns={[
            { key: "plan", header: t("overview.plan"), primary: true, cell: (s) => <span className="font-medium">{s.plan.name}</span> },
            { key: "user", header: t("admin.user"), cell: (s) => <span className="font-mono text-[12.5px]">{s.user_id.slice(0, 8)}</span> },
            { key: "src", header: t("adminSubs.source"), cell: (s) => t(`adminSubs.src.${s.source}`, { defaultValue: s.source }) },
            { key: "from", header: t("billing.from"), cell: (s) => date(s.starts_at) },
            { key: "ends", header: t("overview.ends"), cell: (s) => <span title={relative(s.ends_at)}>{date(s.ends_at)}</span> },
            { key: "s", header: t("common.status"), cell: (s) => <Status value={s.status} /> },
          ]}
          empty={<Empty title={t("adminSubs.none")} />}
          footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
        />
      </Panel>
    </>
  );
}
