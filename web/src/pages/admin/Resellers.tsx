import { useQuery } from "@tanstack/react-query";
import { getRouteApi, useNavigate } from "@tanstack/react-router";
import { Search, Store } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, money, num } from "@/lib/format";
import { useCursorPages } from "@/lib/paging";
import { currencyOptions } from "@/lib/resellers";
import {
  activePreset,
  hasResellerFilters,
  presetSearch,
  RESELLER_Q_MAX,
  RESELLER_SORTS,
  RESELLER_STATUSES,
  resellersQuery,
  useDebouncedParam,
  validateResellersSearch,
  type ResellerPreset,
} from "@/lib/search";
import { Button, DataTable, Empty, ErrorNote, Input, LoadMore, PageHeader, Panel, Select, cx } from "@/ui";
import { Status } from "../status";
import { NewReseller } from "./resellers/NewReseller";

const route = getRouteApi("/authed/admin/resellers");

/**
 * Resellers (ADR-0046): four counts over every reseller, each a filter;
 * the filters (in the URL) and the list, a page at a time. No count is
 * ever made from the loaded pages: only the summary endpoint counts.
 */
export default function Resellers() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const navigate = useNavigate();
  const search = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validateResellersSearch({ ...prev, ...patch }), replace: true });
  const [q, setQ] = useDebouncedParam(search.q ?? "", (v) => update({ q: v }), RESELLER_Q_MAX);
  const [creating, setCreating] = useState(false);

  const query = resellersQuery(search);
  const list = useCursorPages(["admin", "resellers", "list", query], (cursor) =>
    unwrap(api.GET("/api/v1/admin/resellers", { params: { query: { ...query, cursor, limit: 50 } } })),
  );
  const plans = useQuery({
    queryKey: ["admin", "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data),
    enabled: can("plans:read"),
  });
  const currencies = currencyOptions(plans.data, search.currency);
  const filtered = hasResellerFilters(search);
  const write = can("resellers:write");
  const newButton = (
    <Button variant="primary" onClick={() => setCreating(true)}>
      <Store className="size-4" aria-hidden />
      {t("adminRes.new")}
    </Button>
  );

  return (
    <>
      <PageHeader title={t("nav.resellers")} description={t("adminRes.lead")} actions={write && newButton} />
      <Overview active={activePreset(search)} onPick={(p) => void setSearch({ search: presetSearch(p, search), replace: true })} />
      <Panel flush className="mt-4">
        <div className="flex flex-col gap-2 border-b border-line p-3 md:flex-row md:flex-wrap md:items-center">
          <div className="relative md:w-64">
            <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" aria-hidden />
            <Input
              type="search"
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder={t("adminRes.searchPlaceholder")}
              aria-label={t("adminRes.search")}
              maxLength={RESELLER_Q_MAX}
              className="h-10 pl-9 md:h-9"
            />
          </div>
          <div className="grid grid-cols-2 gap-2 md:flex [&>select]:h-10 md:[&>select]:h-9 md:[&>select]:w-auto">
            <Select value={search.status ?? ""} onChange={(e) => update({ status: e.target.value })} aria-label={t("common.status")}>
              <option value="">{t("admin.anyStatus")}</option>
              {RESELLER_STATUSES.map((s) => (
                <option key={s} value={s}>
                  {t(`status.${s}`)}
                </option>
              ))}
            </Select>
            <Select value={search.balance ?? ""} onChange={(e) => update({ balance: e.target.value })} aria-label={t("reseller.balance")}>
              <option value="">{t("adminRes.anyBalance")}</option>
              <option value="zero">{t("adminRes.zeroBalance")}</option>
            </Select>
            <Select value={search.currency ?? ""} onChange={(e) => update({ currency: e.target.value })} aria-label={t("adminPlans.currency")}>
              <option value="">{t("adminRes.anyCurrency")}</option>
              {currencies.map((c) => (
                <option key={c} value={c}>
                  {c}
                </option>
              ))}
            </Select>
            <Select value={search.sort ?? "name"} onChange={(e) => update({ sort: e.target.value })} aria-label={t("adminRes.sort")}>
              {RESELLER_SORTS.map((s) => (
                <option key={s} value={s}>
                  {t(`adminRes.sortBy.${s}`)}
                </option>
              ))}
            </Select>
          </div>
          {filtered && (
            <button
              type="button"
              className="min-h-10 self-start text-left text-[13px] text-ink-2 underline decoration-line-strong underline-offset-2 hover:text-ink md:ml-auto md:min-h-9 md:self-center"
              onClick={() => void setSearch({ search: { sort: search.sort }, replace: true })}
            >
              {t("adminRes.clearFilters")}
            </button>
          )}
        </div>
        <DataTable
          rows={list.rows}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(r) => r.id}
          onRowClick={(r) => void navigate({ to: "/admin/resellers/$resellerId", params: { resellerId: r.id } })}
          columns={[
            {
              key: "n",
              header: t("roles.name"),
              primary: true,
              cell: (r) => (
                <span className="flex min-w-0 flex-col">
                  <span className="font-medium">{r.name}</span>
                  <span className="truncate text-[12.5px] text-muted">{r.email}</span>
                </span>
              ),
            },
            { key: "b", header: t("reseller.balance"), numeric: true, cell: (r) => <span className={r.balance_minor <= 0 ? "text-warn" : ""}>{money(r.balance_minor, r.currency)}</span> },
            { key: "s", header: t("common.status"), cell: (r) => <Status value={r.status} /> },
            { key: "c", header: t("adminRes.since"), desktopOnly: true, cell: (r) => date(r.created_at) },
          ]}
          empty={
            filtered ? (
              <Empty
                title={t("adminRes.noMatch")}
                action={<Button onClick={() => void setSearch({ search: { sort: search.sort }, replace: true })}>{t("adminRes.clearFilters")}</Button>}
              />
            ) : (
              <Empty title={t("adminRes.none")} action={write && newButton}>
                {t("adminRes.noneBody")}
              </Empty>
            )
          }
          footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
        />
      </Panel>
      {write && <NewReseller open={creating} onClose={() => setCreating(false)} />}
    </>
  );
}

/** The four counts, from GET /admin/resellers/summary; pressing one filters the list. */
function Overview({ active, onPick }: { active: ResellerPreset | undefined; onPick: (p: ResellerPreset) => void }) {
  const { t } = useTranslation();
  const summary = useQuery({
    queryKey: ["admin", "resellers", "summary"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/summary")).then((r) => r.data),
  });
  if (summary.error) return <ErrorNote error={summary.error} />;
  const s = summary.data;
  const items: { p: ResellerPreset; label: string; value: number | undefined; tone?: "warn" | "danger" }[] = [
    { p: "total", label: t("adminRes.count.total"), value: s?.total },
    { p: "active", label: t("adminRes.count.active"), value: s?.active },
    { p: "suspended", label: t("adminRes.count.suspended"), value: s?.suspended, tone: s?.suspended ? "danger" : undefined },
    { p: "zero", label: t("adminRes.count.zero"), value: s?.zero_balance, tone: s?.zero_balance ? "warn" : undefined },
  ];
  return (
    <div
      role="group"
      aria-label={t("adminRes.overview")}
      className="grid grid-cols-2 overflow-hidden rounded-[var(--radius-md)] border border-line bg-surface md:grid-cols-4 [&>*:nth-child(even)]:border-l [&>*:nth-child(n+3)]:border-t [&>*]:border-line md:[&>*:nth-child(3)]:border-l md:[&>*:nth-child(n+3)]:border-t-0"
    >
      {items.map((x) => (
        <button
          key={x.p}
          type="button"
          aria-pressed={active === x.p}
          onClick={() => onPick(x.p)}
          className={cx("relative min-w-0 px-4 py-3 text-left focus-visible:z-10", active === x.p ? "bg-surface-2" : "hover:bg-surface-2")}
        >
          <span className="block text-[12px] font-medium tracking-[0.06em] text-muted uppercase">{x.label}</span>
          <span
            className={cx("num mt-1 block text-[22px] leading-tight font-semibold", x.tone === "warn" && "text-warn", x.tone === "danger" && "text-danger")}
            aria-busy={summary.isLoading || undefined}
          >
            {x.value != null ? num(x.value) : "—"}
          </span>
          {active === x.p && <span className="absolute inset-x-0 bottom-0 h-0.5 bg-ink" aria-hidden />}
        </button>
      ))}
    </div>
  );
}
