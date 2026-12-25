import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, money, toMinor } from "@/lib/format";
import { DataTable, Empty } from "@/ui";
import { Status } from "../../status";
import { ActionButton, NumberField } from "../common";

/** Payments with approve and refund actions; shared with the payments page. */
export function PaymentTable({
  rows,
  loading,
  error,
  onRetry,
  invalidate,
}: {
  rows: Schemas["Payment"][] | undefined;
  loading?: boolean;
  error?: unknown;
  onRetry?: () => void;
  invalidate: unknown[][];
}) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [amount, setAmount] = useState("");
  return (
    <DataTable
      rows={rows}
      loading={loading}
      error={error}
      onRetry={onRetry}
      rowKey={(p) => p.id}
      columns={[
        { key: "amt", header: t("billing.amount"), primary: true, cell: (p) => <span className="num font-medium">{money(p.amount_minor, p.currency)}</span> },
        { key: "when", header: t("common.date"), cell: (p) => dateTime(p.created_at) },
        { key: "prov", header: t("admin.provider"), cell: (p) => (p.provider === "wallet" || p.provider === "manual" ? t(`admin.providers.${p.provider}`) : p.provider) },
        { key: "s", header: t("common.status"), cell: (p) => <span className="flex flex-col items-end gap-0.5 md:items-start"><Status value={p.status} />{p.refunded_minor > 0 && <span className="text-[12px] text-muted">{t("admin.refundedAmount", { amount: money(p.refunded_minor, p.currency) })}</span>}</span> },
        {
          key: "x",
          header: <span className="sr-only">{t("common.actions")}</span>,
          cell: (p) => (
            <span className="flex justify-end gap-1.5">
              {p.status === "review" && can("payments:write") && (
                <ActionButton size="sm" label={t("admin.approve")} title={t("admin.approvePayment")} body={t("admin.approveBody")} reason
                  action={(reason) => unwrap(api.POST("/api/v1/admin/payments/{paymentID}/approve", { params: { path: { paymentID: p.id } }, body: { reason } }))} invalidate={invalidate} />
              )}
              {(p.status === "succeeded" || p.status === "review") && can("payments:refund") && p.refunded_minor < p.amount_minor && (
                <ActionButton size="sm" variant="danger" label={p.status === "review" ? t("admin.return") : t("admin.refund")} title={t("admin.refundPayment")} body={t("admin.refundBody")} reason
                  action={(reason, key) => {
                    const body = { amount_minor: amount ? toMinor(amount, p.currency) : p.amount_minor - p.refunded_minor, reason };
                    return key.send(body, (header) => api.POST("/api/v1/admin/payments/{paymentID}/refund", { params: { path: { paymentID: p.id }, header }, body }));
                  }}
                  invalidate={invalidate}
                >
                  <NumberField label={t("admin.refundAmount")} hint={t("admin.refundAmountHint", { max: money(p.amount_minor - p.refunded_minor, p.currency) })} value={amount} onChange={setAmount} min={0} step="0.01" />
                </ActionButton>
              )}
            </span>
          ),
        },
      ]}
      empty={<Empty title={t("admin.noPayments")} />}
    />
  );
}
