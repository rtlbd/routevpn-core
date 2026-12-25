import { Search } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { date, daysUntil, num } from "@/lib/format";
import { CUSTOMER_Q_MAX, CUSTOMER_TERMS, type CustomersSearch, type CustomerTerm } from "@/lib/search";
import { DataTable, Empty, Input, LoadMore, Panel, cx } from "@/ui";
import { Status } from "../status";

export type ListedCustomer = Schemas["ListedCustomer"];
type Counts = Schemas["ResellerBusiness"]["customers"];

/** Days left that call for attention: the span of the `ending` list. */
const SOON = 7;

/** The time a customer has left: "3 days left", "Ended", or a dash when they never had a plan. */
export function TimeLeft({ customer: c }: { customer: ListedCustomer }) {
  const { t } = useTranslation();
  const s = c.subscription;
  if (!s) return <span className="text-muted">{c.last_ended_at ? t("customers.ended") : "—"}</span>;
  if (s.status === "suspended") return <Status value="suspended" />;
  const days = daysUntil(s.ends_at);
  return <span className={cx(days <= SOON && "font-medium text-warn")}>{t("customers.daysLeft", { count: days, n: num(days) })}</span>;
}

const countOf = (c: Counts | undefined, term: CustomerTerm) => (term === "any" ? c?.total : term === "ending" ? c?.ending : c?.without_plan);

/**
 * A reseller's customers, for the reseller and for staff: three lists with
 * their counts (from the server, never from the loaded pages), a search
 * over all of them, and a page at a time.
 */
export function CustomerTable({
  list,
  counts,
  search,
  text,
  onText,
  onTerm,
  onOpen,
  action,
  noneYet,
}: {
  list: {
    rows: ListedCustomer[] | undefined;
    isLoading: boolean;
    error: unknown;
    refetch: () => unknown;
    hasNextPage: boolean;
    isFetchingNextPage: boolean;
    fetchNextPage: () => unknown;
  };
  counts: Counts | undefined;
  /** The filters in use, and the search text as typed. */
  search: CustomersSearch;
  text: string;
  onText: (v: string) => void;
  onTerm: (term: CustomerTerm) => void;
  onOpen: (c: ListedCustomer) => void;
  /** What can be done with a customer from the list (wide screens). */
  action?: (c: ListedCustomer) => ReactNode;
  noneYet?: ReactNode;
}) {
  const { t } = useTranslation();
  const term = search.term ?? "any";
  const plan = (c: ListedCustomer) => c.subscription?.plan_name ?? <span className="text-muted">{t("customers.noPlan")}</span>;
  const end = (c: ListedCustomer) => c.subscription?.ends_at ?? c.last_ended_at;
  return (
    <Panel flush>
      <div className="flex flex-col border-b border-line md:flex-row md:items-center md:justify-between md:pr-3">
        <div role="group" aria-label={t("customers.lists")} className="flex border-b border-line md:border-0 md:pl-1">
          {CUSTOMER_TERMS.map((k) => {
            const n = countOf(counts, k);
            return (
              <button
                key={k}
                type="button"
                aria-pressed={term === k}
                onClick={() => onTerm(k)}
                className={cx(
                  "-mb-px flex h-12 flex-auto items-center justify-center gap-1.5 border-b-2 px-2 text-sm whitespace-nowrap focus-visible:-outline-offset-2 md:h-13 md:px-4",
                  term === k ? "border-ink font-medium text-ink" : "border-transparent text-muted hover:text-ink",
                )}
              >
                {t(`customers.term.${k}`)}{" "}
                {n !== undefined && (
                  <span className={cx("num rounded-full px-1.5 text-[12.5px]", k === "ending" && n > 0 ? "bg-warn-soft text-warn" : "bg-surface-2 text-ink-2")}>{num(n)}</span>
                )}
              </button>
            );
          })}
        </div>
        <div className="p-3 md:w-72 md:p-0">
          <div className="relative">
            <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" aria-hidden />
            <Input
              type="search"
              value={text}
              onChange={(e) => onText(e.target.value)}
              placeholder={t("customers.search")}
              aria-label={t("customers.search")}
              maxLength={CUSTOMER_Q_MAX}
              className="h-10 pl-9 md:h-9"
            />
          </div>
        </div>
      </div>
      <DataTable
        rows={list.rows}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(c) => c.user_id}
        onRowClick={onOpen}
        card={(c) => (
          <span className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-0.5">
            <span className="truncate font-medium">{c.email}</span>
            <span className="text-right text-[13.5px]">{c.status !== "active" ? <Status value={c.status} /> : <TimeLeft customer={c} />}</span>
            <span className="truncate text-[13.5px] text-ink-2">{plan(c)}</span>
            <span className="text-right text-[13.5px] text-muted">{end(c) ? date(end(c)) : ""}</span>
          </span>
        )}
        columns={[
          {
            key: "email",
            header: t("customers.customer"),
            primary: true,
            className: "w-[40%]",
            cell: (c) => (
              <span className="flex items-center gap-2.5">
                <span className="font-medium break-all">{c.email}</span>
                {c.status !== "active" && <Status value={c.status} />}
              </span>
            ),
          },
          { key: "plan", header: t("overview.plan"), cell: plan },
          { key: "left", header: t("customers.timeLeft"), cell: (c) => <TimeLeft customer={c} /> },
          { key: "end", header: t("customers.endDate"), cell: (c) => <span className="whitespace-nowrap text-ink-2">{end(c) ? date(end(c)) : ""}</span> },
          ...(action ? [{ key: "do", header: "", className: "w-px whitespace-nowrap", cell: (c: ListedCustomer) => <span onClick={(e) => e.stopPropagation()}>{action(c)}</span> }] : []),
        ]}
        empty={search.q || term !== "any" ? <Empty title={t(search.q ? "customers.notFound" : `customers.empty.${term}`)} /> : <Empty title={t("reseller.noCustomers")}>{noneYet}</Empty>}
        footer={<LoadMore hasMore={list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
      />
    </Panel>
  );
}
