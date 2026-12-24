import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { money } from "@/lib/format";
import { Field, Input, Panel, Select } from "@/ui";
import { userWalletKey } from "../../wallet/adminData";
import { ActionButton } from "../common";
import { PaymentTable } from "./PaymentTable";

export function Payments({ userId, self }: { userId: string; self: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "payments"];
  const list = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/api/v1/admin/payments", { params: { query: { user_id: userId, limit: 50 } } })).then((r) => r.data),
  });
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data), enabled: can("plans:read") });
  const [planId, setPlanId] = useState("");
  const [ref, setRef] = useState("");
  const plan = plans.data?.find((p) => p.id === (planId || plans.data?.filter((x) => x.status === "active")[0]?.id));
  return (
    <Panel
      title={t("nav.payments")}
      flush
      actions={
        can("payments:write") &&
        !self &&
        plans.data && (
          <ActionButton
            size="sm"
            label={t("admin.recordPayment")}
            title={t("admin.recordPayment")}
            body={t("admin.recordPaymentBody")}
            reason
            reasonRequired={false}
            action={(note) =>
              unwrap(
                api.POST("/api/v1/admin/payments", {
                  params: { header: idem() },
                  body: { user_id: userId, plan_id: plan!.id, currency: plan!.prices[0]!.currency, reference: ref.trim(), ...(note ? { note } : {}) },
                }),
              )
            }
            invalidate={[key, ["admin", "user", userId, "subscriptions"], userWalletKey(userId)]}
          >
            <Field label={t("overview.plan")}>
              {(p) => (
                <Select {...p} value={plan?.id ?? ""} onChange={(e) => setPlanId(e.target.value)}>
                  {plans.data.filter((x) => x.status === "active" && x.prices.length).map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.name} · {money(x.prices[0]!.amount_minor, x.prices[0]!.currency)}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <Field label={t("admin.reference")} hint={t("admin.referenceHint")}>
              {(p) => <Input {...p} value={ref} onChange={(e) => setRef(e.target.value)} maxLength={200} required />}
            </Field>
          </ActionButton>
        )
      }
    >
      <PaymentTable rows={list.data} loading={list.isLoading} error={list.error} onRetry={() => void list.refetch()} invalidate={[key, userWalletKey(userId)]} />
    </Panel>
  );
}
