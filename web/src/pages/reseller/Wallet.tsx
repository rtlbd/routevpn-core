import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { date, moneyShort, num } from "@/lib/format";
import { byDay } from "@/lib/ledger";
import { useBeforePages } from "@/lib/paging";
import { margin } from "@/lib/resellers";
import { Badge, Button, Empty, ErrorNote, LoadMore, PageHeader, Panel, Stat, StatRow, cx } from "@/ui";
import { TimeLeft } from "../people/CustomerTable";
import { useAccount, useBusiness, usePlans } from "./data";

type Transaction = Schemas["WalletTransaction"];
type Months = Pick<Schemas["ResellerBusiness"], "month" | "last_month">;

const TH = "px-4 py-2.5 text-[12px] font-medium tracking-[0.06em] text-muted uppercase";

/**
 * The reseller's first page: the balance and the customers in four figures;
 * what they spent and earn, whose plan ends next, the ledger by day and the
 * prices. Phones show them in that order, wide screens in two columns.
 */
export default function Wallet() {
  const { t } = useTranslation();
  const account = useAccount();
  const business = useBusiness();
  const a = account.data;
  const b = business.data;
  const cur = a?.currency ?? b?.currency ?? "BDT";
  const count = (n: number | undefined) => (n === undefined ? "—" : num(n));
  return (
    <>
      <PageHeader inline title={a?.name ?? t("nav.wallet")} actions={a && a.status !== "active" && <Badge tone="warn">{t("status.suspended")}</Badge>} />
      {a?.status === "suspended" && (
        <p className="mb-4 rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
          {t("reseller.suspended")} {a.suspend_reason}
        </p>
      )}
      <ErrorNote error={account.error} className="mb-4" />
      <StatRow>
        <Stat label={t("reseller.balance")} value={a ? moneyShort(a.balance_minor, cur) : "—"} />
        <Stat label={t("customers.total")} value={count(b?.customers.total)} />
        <Stat label={t("customers.term.ending")} value={count(b?.customers.ending)} tone={b?.customers.ending ? "warn" : undefined} />
        <Stat label={t("customers.term.none")} value={count(b?.customers.without_plan)} />
      </StatRow>
      {/* On phones the columns dissolve (contents) and `order` arranges the panels. */}
      <div className="mt-5 grid gap-5 lg:grid-cols-2 lg:items-start">
        <div className="contents lg:flex lg:min-w-0 lg:flex-col lg:gap-5">
          <Panel title={t("reseller.spending")} flush className="order-1 min-w-0">
            <State query={business}>{b && <Spending months={b} currency={cur} />}</State>
          </Panel>
          <Prices currency={cur} />
        </div>
        <div className="contents lg:flex lg:min-w-0 lg:flex-col lg:gap-5">
          <EndingSoon />
          <Ledger />
        </div>
      </div>
    </>
  );
}

/** Loading, or the error with a retry, until there is something to show. */
function State({ query: q, children }: { query: { isLoading: boolean; error: unknown; refetch: () => unknown }; children: ReactNode }) {
  const { t } = useTranslation();
  if (q.isLoading)
    return (
      <div role="status" className="flex flex-col gap-3 p-4">
        <span className="sr-only">{t("common.loading")}</span>
        {["w-3/4", "w-1/2", "w-2/3"].map((w) => (
          <span key={w} aria-hidden className={cx("block h-3 rounded-[var(--radius-sm)] bg-surface-2 motion-safe:animate-pulse", w)} />
        ))}
      </div>
    );
  return (
    <>
      {!!q.error && (
        <div className="flex flex-col items-start gap-3 p-4">
          <ErrorNote error={q.error} className="w-full" />
          <Button size="sm" onClick={() => void q.refetch()}>
            {t("common.retry")}
          </Button>
        </div>
      )}
      {children}
    </>
  );
}

function Spending({ months, currency }: { months: Months; currency: string }) {
  const { t } = useTranslation();
  const row = (label: ReactNode, k: keyof Schemas["ResellerMonth"], strong?: boolean) => {
    const now = months.month[k];
    const tone = k === "margin_minor" && now > 0 ? "text-signal" : now < 0 ? "text-danger" : "";
    return (
      <tr className="border-t border-line">
        <th scope="row" className={cx("px-4 py-2.5 text-left", strong ? "font-semibold" : "font-normal")}>
          {label}
        </th>
        <td className={cx("num px-4 py-2.5 text-right", strong && "font-semibold", tone)}>{moneyShort(now, currency)}</td>
        <td className="num px-4 py-2.5 text-right text-muted">{moneyShort(months.last_month[k], currency)}</td>
      </tr>
    );
  };
  return (
    <table className="w-full text-sm">
      <thead>
        <tr>
          <td />
          <th scope="col" className={cx(TH, "text-right")}>
            {t("reseller.thisMonth")}
          </th>
          <th scope="col" className={cx(TH, "text-right")}>
            {t("reseller.lastMonth")}
          </th>
        </tr>
      </thead>
      <tbody>
        {row(t("reseller.onPlans"), "plans_minor")}
        {row(t("reseller.onCards"), "cards_minor")}
        {row(t("reseller.totalSpent"), "spent_minor", true)}
        {row(
          <>
            {t("reseller.profit")} <span className="text-[12.5px] font-normal text-muted">{t("reseller.atRetail")}</span>
          </>,
          "margin_minor",
          true,
        )}
      </tbody>
    </table>
  );
}

function Prices({ currency }: { currency: string }) {
  const { t } = useTranslation();
  const plans = usePlans();
  const show = (n: number | null) => (n == null ? "—" : moneyShort(n, currency));
  return (
    <Panel title={t("reseller.yourPrices")} flush className="order-4 min-w-0">
      <State query={plans}>
        {plans.data?.length === 0 && <Empty title={t("reseller.noPlans")}>{t("reseller.noPlansBody")}</Empty>}
        {!!plans.data?.length && (
          <table className="w-full text-sm">
            <thead>
              <tr>
                <th scope="col" className={cx(TH, "text-left")}>
                  {t("overview.plan")}
                </th>
                {[t("reseller.wholesale"), t("reseller.retailColumn"), t("reseller.profit")].map((h) => (
                  <th key={h} scope="col" className={cx(TH, "pl-0 text-right")}>
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {plans.data.map((p) => {
                const m = margin(p);
                return (
                  <tr key={p.plan_id} className="border-t border-line">
                    <th scope="row" className="px-4 py-2.5 text-left font-medium">
                      {p.plan_name}
                    </th>
                    <td className="num py-2.5 pr-4 text-right">{show(p.wholesale_minor)}</td>
                    <td className="num py-2.5 pr-4 text-right">{show(p.retail_minor)}</td>
                    <td className={cx("num py-2.5 pr-4 text-right", m == null || m === 0 ? "text-muted" : m > 0 ? "text-signal" : "text-danger")}>{show(m)}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </State>
    </Panel>
  );
}

function EndingSoon() {
  const { t } = useTranslation();
  const q = useQuery({
    queryKey: ["reseller", "customers", "ending-first"],
    queryFn: () => unwrap(api.GET("/api/v1/reseller/customers", { params: { query: { term: "ending", limit: 4 } } })).then((r) => r.data),
  });
  return (
    <Panel
      title={t("reseller.endingSoon")}
      flush
      className="order-2 min-w-0"
      actions={
        !!q.data?.length && (
          <Link to="/reseller/customers" search={{ term: "ending" }} className="text-[13px] text-ink-2 underline decoration-line-strong underline-offset-2 hover:text-ink">
            {t("reseller.seeAll")}
          </Link>
        )
      }
    >
      <State query={q}>
        {q.data?.length === 0 && <p className="px-4 py-5 text-sm text-muted">{t("customers.empty.ending")}</p>}
        <ul className="divide-y divide-line">
          {q.data?.map((c) => (
            <li key={c.user_id}>
              <Link
                to="/reseller/customers/$userId"
                params={{ userId: c.user_id }}
                className="flex items-center justify-between gap-4 px-4 py-2.5 text-sm hover:bg-surface-2 focus-visible:-outline-offset-2"
              >
                <span className="min-w-0">
                  <span className="block truncate font-medium">{c.email}</span>
                  <span className="block truncate text-[12.5px] text-muted">{c.subscription?.plan_name}</span>
                </span>
                <span className="shrink-0 text-right">
                  <TimeLeft customer={c} />
                  <span className="block text-[12.5px] text-muted">{date(c.subscription?.ends_at)}</span>
                </span>
              </Link>
            </li>
          ))}
        </ul>
      </State>
    </Panel>
  );
}

function Ledger() {
  const { t } = useTranslation();
  const q = useBeforePages<Transaction, number>(["reseller", "ledger"], (before, limit) =>
    unwrap(api.GET("/api/v1/reseller/transactions", { params: { query: { before, limit } } })).then((r) => r.data),
    20,
  );
  const title = (x: Transaction) => {
    const n = x.quantity ?? 0;
    const what = x.kind === "card_batch" || x.kind === "voucher_batch" ? t("reseller.cardsBought", { count: n, n: num(n) }) : x.kind === "subscription" ? t("reseller.planSold") : t(`reseller.kind.${x.kind}`);
    return x.plan_name ? `${what} · ${x.plan_name}` : what;
  };
  return (
    <Panel title={t("reseller.transactions")} flush className="order-3 min-w-0">
      <State query={q}>
        {q.rows?.length === 0 && <Empty title={t("reseller.noLedger")} />}
        {byDay(q.rows ?? []).map((d, i) => (
          <section key={d.key}>
            <h3 className={cx("border-b border-line bg-surface-2 px-4 py-1.5 text-[12.5px] font-medium text-ink-2", i > 0 && "border-t")}>
              {d.day === "date" ? d.label : t(`reseller.${d.day}`)}
            </h3>
            <ul className="divide-y divide-line">
              {d.rows.map((x) => (
                <li key={x.id} className="flex items-center justify-between gap-4 px-4 py-2.5 text-sm">
                  <span className="min-w-0">
                    <span className="block truncate font-medium">{title(x)}</span>
                    <span className="block truncate text-[12.5px] text-muted">{x.customer_email ?? x.card_batch_name ?? x.description}</span>
                  </span>
                  <span className="num shrink-0 text-right">
                    <span className={cx("font-medium", x.amount_minor > 0 && "text-signal")}>{(x.amount_minor > 0 ? "+" : "") + moneyShort(x.amount_minor, x.currency)}</span>
                    <span className="block text-[12.5px] text-muted">{t("reseller.balanceThen", { amount: moneyShort(x.balance_after, x.currency) })}</span>
                  </span>
                </li>
              ))}
            </ul>
          </section>
        ))}
      </State>
      <LoadMore hasMore={!!q.hasNextPage} loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()} />
    </Panel>
  );
}
