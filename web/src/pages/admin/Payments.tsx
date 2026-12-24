import { getRouteApi } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, money, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { PAYMENT_STATUSES, PAYMENT_TABS, enumParam, validatePaymentsSearch } from "@/lib/search";
import { DataTable, Empty, LoadMore, PageHeader, Panel, Select } from "@/ui";
import { Status } from "../status";
import { useWalletSummary } from "../wallet/adminData";
import { TopupNumbers, Topups } from "./Topups";
import { PaymentTable } from "./User";

const route = getRouteApi("/authed/admin/payments");

export default function Payments() {
  const { t } = useTranslation();
  const search = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validatePaymentsSearch({ ...prev, ...patch }), replace: true });
  const { can } = useAuth();
  const tab = search.tab ?? "topups";
  const filter = enumParam(search.status, PAYMENT_STATUSES);
  const status = filter ?? "";
  const waiting = useWalletSummary().data?.pending_topups;
  const payments = useBeforePages<Schemas["Payment"], string>(
    ["admin", "payments", status],
    (before, limit) => unwrap(api.GET("/api/v1/admin/payments", { params: { query: { before, limit, ...(filter ? { status: filter } : {}) } } })).then((r) => r.data),
    50,
    tab === "payments",
  );
  const invoices = useBeforePages<Schemas["Invoice"], string>(
    ["admin", "invoices"],
    (before, limit) => unwrap(api.GET("/api/v1/admin/invoices", { params: { query: { before, limit } } })).then((r) => r.data),
    50,
    tab === "invoices",
  );
  return (
    <>
      <PageHeader title={t("nav.payments")} description={t("adminPay.lead")} actions={can("payments:write") && <TopupNumbers />} />
      <div className="mb-3 inline-flex rounded-[var(--radius)] border border-line bg-surface p-0.5" role="tablist">
        {PAYMENT_TABS.map((x) => (
          <button key={x} type="button" role="tab" aria-selected={tab === x} onClick={() => update({ tab: x })}
            className={`rounded-[var(--radius-sm)] px-3 py-1.5 text-sm ${tab === x ? "bg-ink text-bg" : "text-muted hover:text-ink"}`}>
            {x === "topups" && waiting ? t("adminPay.topupsWaiting", { n: num(waiting) }) : t(`adminPay.${x}`)}
          </button>
        ))}
      </div>
      {tab === "topups" ? (
        <Topups status={search.status} onStatus={(x) => update({ status: x })} />
      ) : tab === "payments" ? (
        <Panel
          flush
          actions={
            <Select value={status} onChange={(e) => update({ status: e.target.value })} className="h-9 w-auto" aria-label={t("common.status")}>
              <option value="">{t("admin.anyStatus")}</option>
              {PAYMENT_STATUSES.map((s) => (
                <option key={s} value={s}>
                  {t(`status.${s}`)}
                </option>
              ))}
            </Select>
          }
        >
          <PaymentTable rows={payments.rows} loading={payments.isLoading} error={payments.error} onRetry={() => void payments.refetch()} invalidate={[["admin", "payments"]]} />
          <LoadMore hasMore={!!payments.hasNextPage} loading={payments.isFetchingNextPage} onClick={() => void payments.fetchNextPage()} />
        </Panel>
      ) : (
        <Panel flush>
          <DataTable
            rows={invoices.rows}
            loading={invoices.isLoading}
            error={invoices.error}
            onRetry={() => void invoices.refetch()}
            rowKey={(i) => i.id}
            columns={[
              { key: "no", header: t("billing.number"), primary: true, cell: (i) => <span className="num font-mono">#{i.number}</span> },
              { key: "d", header: t("common.date"), cell: (i) => date(i.created_at) },
              { key: "what", header: t("billing.item"), cell: (i) => i.lines[0]?.description ?? "—" },
              { key: "u", header: t("admin.user"), cell: (i) => <span className="font-mono text-[12.5px]">{i.user_id.slice(0, 8)}</span> },
              { key: "s", header: t("common.status"), cell: (i) => <Status value={i.status} /> },
              { key: "t", header: t("billing.total"), numeric: true, cell: (i) => money(i.total_minor, i.currency) },
            ]}
            empty={<Empty title={t("billing.noInvoices")} />}
            footer={<LoadMore hasMore={!!invoices.hasNextPage} loading={invoices.isFetchingNextPage} onClick={() => void invoices.fetchNextPage()} />}
          />
        </Panel>
      )}
    </>
  );
}
