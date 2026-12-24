import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { date, dateTime, money } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { DataTable, DefList, Dialog, Empty, LoadMore, PageHeader, Panel } from "@/ui";
import { BackLink } from "../BackLink";
import { Status } from "../status";

export default function BillingHistory() {
  const { t } = useTranslation();
  const [open, setOpen] = useState<Schemas["Invoice"] | null>(null);
  const subs = useQuery({ queryKey: ["subscriptions"], queryFn: () => unwrap(api.GET("/api/v1/subscriptions")).then((r) => r.data) });
  const invoices = useBeforePages<Schemas["Invoice"], string>(["invoices"], (before, limit) =>
    unwrap(api.GET("/api/v1/invoices", { params: { query: { before, limit } } })).then((r) => r.data),
  );
  return (
    <>
      <PageHeader back={<BackLink to="/app/billing" label={t("nav.wallet")} />} title={t("wallet.history")} />
      <div className="grid gap-5">
        <Panel title={t("billing.invoices")} flush>
          <DataTable
            rows={invoices.rows}
            loading={invoices.isLoading}
            error={invoices.error}
            onRetry={() => void invoices.refetch()}
            rowKey={(i) => i.id}
            onRowClick={setOpen}
            columns={[
              { key: "no", header: t("billing.number"), primary: true, cell: (i) => <span className="num font-mono">#{i.number}</span> },
              { key: "date", header: t("common.date"), cell: (i) => date(i.created_at) },
              { key: "what", header: t("billing.item"), cell: (i) => i.lines[0]?.description ?? "—" },
              { key: "status", header: t("common.status"), cell: (i) => <Status value={i.status} /> },
              { key: "total", header: t("billing.total"), numeric: true, cell: (i) => money(i.total_minor, i.currency) },
            ]}
            empty={<Empty title={t("billing.noInvoices")} />}
            footer={<LoadMore hasMore={!!invoices.hasNextPage} loading={invoices.isFetchingNextPage} onClick={() => void invoices.fetchNextPage()} />}
          />
        </Panel>
        <Panel title={t("billing.history")} flush>
          <DataTable
            rows={subs.data}
            loading={subs.isLoading}
            error={subs.error}
            onRetry={() => void subs.refetch()}
            rowKey={(s) => s.id}
            columns={[
              { key: "plan", header: t("overview.plan"), primary: true, cell: (s) => s.plan.name },
              { key: "from", header: t("billing.from"), cell: (s) => date(s.starts_at) },
              { key: "to", header: t("billing.to"), cell: (s) => date(s.ended_at ?? s.ends_at) },
              { key: "status", header: t("common.status"), cell: (s) => <Status value={s.status} /> },
            ]}
            empty={<Empty title={t("billing.noSubscriptions")} />}
          />
        </Panel>
      </div>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(null)} title={open ? t("billing.invoiceTitle", { n: open.number }) : ""} wide>
        {open && (
          <>
            <DefList
              items={[
                [t("common.status"), <Status value={open.status} />],
                [t("common.date"), dateTime(open.created_at)],
                ...(open.paid_at ? ([[t("billing.paidAt"), dateTime(open.paid_at)]] as [string, string][]) : []),
                ...(open.refunded_at ? ([[t("billing.refundedAt"), dateTime(open.refunded_at)]] as [string, string][]) : []),
              ]}
            />
            <table className="mt-4 w-full text-sm">
              <thead>
                <tr className="border-b border-line text-left text-[12px] uppercase tracking-[0.06em] text-muted">
                  <th className="py-2 font-medium">{t("billing.item")}</th>
                  <th className="py-2 text-right font-medium">{t("billing.qty")}</th>
                  <th className="py-2 text-right font-medium">{t("billing.amount")}</th>
                </tr>
              </thead>
              <tbody>
                {open.lines.map((l, i) => (
                  <tr key={i} className="border-b border-line">
                    <td className="py-2">{l.description}</td>
                    <td className="num py-2 text-right">{l.quantity}</td>
                    <td className="num py-2 text-right">{money(l.amount_minor, open.currency)}</td>
                  </tr>
                ))}
              </tbody>
              <tfoot>
                <tr>
                  <td className="py-2 font-semibold" colSpan={2}>
                    {t("billing.total")}
                  </td>
                  <td className="num py-2 text-right font-semibold">{money(open.total_minor, open.currency)}</td>
                </tr>
              </tfoot>
            </table>
            <p className="mt-3 text-[12.5px] text-muted">{t("billing.notTaxInvoice")}</p>
          </>
        )}
      </Dialog>
    </>
  );
}
