import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime, money, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { margin as planMargin } from "@/lib/resellers";
import { Badge, DataTable, Empty, LoadMore, PageHeader, Panel, Stat, StatRow, cx } from "@/ui";
import { useAccount, useCustomers, usePlans } from "./data";
import { Margin } from "./Margin";

export default function Wallet() {
  const { t } = useTranslation();
  const acct = useAccount();
  const plans = usePlans();
  const customers = useCustomers();
  const ledger = useBeforePages<Schemas["WalletTransaction"], number>(["reseller", "ledger"], (before, limit) =>
    unwrap(api.GET("/api/v1/reseller/transactions", { params: { query: { before, limit } } })).then((r) => r.data),
  );
  const a = acct.data;
  const cur = a?.currency ?? "BDT";
  // This month's figures from the loaded ledger pages (newest first).
  const monthStart = new Date(new Date().getFullYear(), new Date().getMonth(), 1).getTime();
  const thisMonth = (ledger.rows ?? []).filter((x) => Date.parse(x.created_at) >= monthStart);
  const spent = thisMonth.filter((x) => x.kind === "subscription" || x.kind === "card_batch" || x.kind === "voucher_batch").reduce((s, x) => s - x.amount_minor, 0);
  const margin = thisMonth.reduce((s, x) => s + (x.margin_minor ?? 0), 0);

  return (
    <>
      <PageHeader
        title={a?.name ?? t("nav.wallet")}
        description={a?.status === "suspended" ? undefined : t("reseller.walletLead")}
        actions={a && a.status !== "active" && <Badge tone="warn">{t("status.suspended")}</Badge>}
      />
      {a?.status === "suspended" && (
        <p className="mb-4 rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
          {t("reseller.suspended")} {a.suspend_reason}
        </p>
      )}
      <StatRow>
        <Stat label={t("reseller.balance")} value={a ? money(a.balance_minor, cur) : "—"} sub={t("reseller.topUpHint")} />
        <Stat label={t("reseller.spentMonth")} value={money(spent, cur)} />
        <Stat label={t("reseller.marginMonth")} value={money(margin, cur)} sub={t("reseller.marginHint")} />
        <Stat label={t("nav.customers")} value={customers.data ? num(customers.data.length) : "—"} />
      </StatRow>

      <div className="mt-5 grid gap-5 lg:grid-cols-[2fr_3fr]">
        <Panel title={t("reseller.yourPrices")} flush>
          <DataTable
            rows={plans.data}
            loading={plans.isLoading}
            error={plans.error}
            onRetry={() => void plans.refetch()}
            rowKey={(p) => p.plan_id}
            columns={[
              {
                key: "plan",
                header: t("overview.plan"),
                primary: true,
                cell: (p) => (
                  <span className="flex flex-col">
                    <span className="font-medium">{p.plan_name}</span>
                    <span className="text-[12.5px] text-muted">{t("plans.days", { count: p.duration_days })}</span>
                  </span>
                ),
              },
              { key: "w", header: t("reseller.wholesale"), numeric: true, cell: (p) => money(p.wholesale_minor, cur) },
              { key: "r", header: t("reseller.retail"), numeric: true, cell: (p) => (p.retail_minor != null ? money(p.retail_minor, cur) : "—") },
              { key: "m", header: t("reseller.margin"), numeric: true, cell: (p) => <Margin minor={planMargin(p)} currency={cur} /> },
            ]}
            empty={<Empty title={t("reseller.noPlans")}>{t("reseller.noPlansBody")}</Empty>}
          />
        </Panel>
        <Panel title={t("reseller.ledger")} flush>
          <DataTable
            rows={ledger.rows}
            loading={ledger.isLoading}
            error={ledger.error}
            onRetry={() => void ledger.refetch()}
            rowKey={(x) => String(x.id)}
            columns={[
              {
                key: "what",
                header: t("reseller.entry"),
                primary: true,
                cell: (x) => (
                  <span className="flex flex-col">
                    <span>{t(`reseller.kind.${x.kind}`)}</span>
                    <span className="text-[12.5px] text-muted">{x.description}</span>
                  </span>
                ),
              },
              { key: "when", header: t("common.date"), cell: (x) => dateTime(x.created_at) },
              {
                key: "amt",
                header: t("billing.amount"),
                numeric: true,
                cell: (x) => <span className={cx(x.amount_minor > 0 && "text-signal")}>{(x.amount_minor > 0 ? "+" : "") + money(x.amount_minor, x.currency)}</span>,
              },
              { key: "bal", header: t("reseller.balanceAfter"), numeric: true, cell: (x) => money(x.balance_after, x.currency) },
            ]}
            empty={<Empty title={t("reseller.noLedger")} />}
            footer={<LoadMore hasMore={!!ledger.hasNextPage} loading={ledger.isFetchingNextPage} onClick={() => void ledger.fetchNextPage()} />}
          />
        </Panel>
      </div>
    </>
  );
}
