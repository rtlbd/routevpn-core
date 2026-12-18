import { getRouteApi, useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, relative } from "@/lib/format";
import { useCursorPages } from "@/lib/paging";
import { EMAIL_PREFIX_MAX, USER_STATUSES, useDebouncedParam, validateUsersSearch } from "@/lib/search";
import { Button, DataTable, Empty, Input, LoadMore, PageHeader, Panel, Select } from "@/ui";
import { CreateUser } from "../people/CreateUser";
import { Status } from "../status";
import { Filters } from "./common";
import { cardAccountName } from "./user/CardPanel";

const route = getRouteApi("/authed/admin/users");

export default function Users() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const navigate = useNavigate();
  const search = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validateUsersSearch({ ...prev, ...patch }), replace: true });
  const [q, setQ] = useDebouncedParam(search.q ?? "", (v) => update({ q: v }), EMAIL_PREFIX_MAX);
  const status = search.status;
  const [creating, setCreating] = useState(false);
  const prefix = (search.q ?? "").toLowerCase();
  const list = useCursorPages(["admin", "users", prefix, status ?? ""], (cursor) =>
    unwrap(
      api.GET("/api/v1/admin/users", {
        params: { query: { cursor, limit: 50, ...(prefix ? { email_prefix: prefix } : {}), ...(status ? { status } : {}) } },
      }),
    ),
  );
  return (
    <>
      <PageHeader
        title={t("nav.users")}
        actions={
          can("users:create") && (
            <Button variant="primary" onClick={() => setCreating(true)}>
              {t("people.createUser")}
            </Button>
          )
        }
      />
      <Panel
        flush
        actions={
          <Filters>
            <Input type="search" placeholder={t("admin.emailStarts")} aria-label={t("admin.emailStarts")} value={q} onChange={(e) => setQ(e.target.value)} maxLength={EMAIL_PREFIX_MAX} className="h-9 min-w-0 flex-1 sm:w-64" />
            <Select value={status ?? ""} onChange={(e) => update({ status: e.target.value })} className="h-9 w-auto" aria-label={t("common.status")}>
              <option value="">{t("admin.anyStatus")}</option>
              {USER_STATUSES.map((s) => (
                <option key={s} value={s}>
                  {t(`status.${s}`)}
                </option>
              ))}
            </Select>
          </Filters>
        }
      >
        <DataTable
          rows={list.rows}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(u) => u.id}
          onRowClick={(u) => void navigate({ to: "/admin/users/$userId", params: { userId: u.id } })}
          columns={[
            {
              key: "email",
              header: t("auth.email"),
              primary: true,
              cell: (u) => (
                <span className="flex flex-col">
                  {u.kind === "card" ? (
                    <>
                      <span className="font-medium">{u.card ? t("cards.accountTitle", { name: cardAccountName(u.card) }) : t("cards.accountKindValue")}</span>
                      {u.card && <span className="text-[12.5px] text-muted">{u.card.batch_name}</span>}
                    </>
                  ) : (
                    <span className="font-medium">{u.email}</span>
                  )}
                  {u.display_name && <span className="text-[12.5px] text-muted">{u.display_name}</span>}
                </span>
              ),
            },
            { key: "status", header: t("common.status"), cell: (u) => <Status value={u.status} /> },
            { key: "login", header: t("admin.lastLogin"), cell: (u) => (u.last_login_at ? relative(u.last_login_at) : t("devices.never")) },
            { key: "created", header: t("admin.created"), cell: (u) => date(u.created_at) },
          ]}
          empty={<Empty title={t("admin.noUsers")} />}
          footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
        />
      </Panel>
      <CreateUser mode="admin" open={creating} onClose={() => setCreating(false)} />
    </>
  );
}
