import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { bytes, date, relative } from "@/lib/format";
import { Badge, Checkbox, DefList, Empty, Field, Panel, Select } from "@/ui";
import { userWalletKey } from "../../wallet/adminData";
import { Status } from "../../status";
import { ActionButton, NumberField } from "../common";

export function SubscriptionPanel({ userId, self }: { userId: string; self: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "subscriptions"];
  const subs = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/api/v1/admin/subscriptions", { params: { query: { user_id: userId, limit: 20 } } })).then((r) => r.data),
  });
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data), enabled: can("plans:read") });
  const cur = subs.data?.find((s) => s.status === "active" || s.status === "suspended");
  const [planId, setPlanId] = useState("");
  const [days, setDays] = useState("30");
  const [atEnd, setAtEnd] = useState(true);
  const write = can("subscriptions:write") && !self;
  const path = cur ? { subscriptionID: cur.id } : { subscriptionID: "" };
  const inv = [key, ["admin", "subscriptions"], userWalletKey(userId)];
  return (
    <Panel title={t("reseller.currentPlan")}>
      {cur ? (
        <>
          <DefList
            items={[
              [t("overview.plan"), cur.plan.name],
              [t("common.status"), <span className="flex flex-wrap gap-2"><Status value={cur.status} />{cur.cancel_at_period_end && <Badge tone="warn">{t("admin.endsAtPeriodEnd")}</Badge>}</span>],
              [t("billing.from"), date(cur.starts_at)],
              [t("overview.ends"), `${date(cur.ends_at)} (${relative(cur.ends_at)})`],
              [t("overview.devices"), String(cur.device_limit)],
              [t("admin.data"), cur.bandwidth_limit_bytes ? bytes(cur.bandwidth_limit_bytes) : t("overview.unlimited")],
            ]}
          />
          {write && (
            <div className="mt-4 flex flex-wrap gap-2 border-t border-line pt-4">
              <ActionButton
                size="sm"
                label={t("admin.extend")}
                title={t("admin.extend")}
                reason
                reasonRequired={false}
                action={(reason, key) => {
                  const body = { days: Number(days), ...(reason ? { reason } : {}) };
                  return key.send(body, (header) => api.POST("/api/v1/admin/subscriptions/{subscriptionID}/extend", { params: { path, header }, body }));
                }}
                invalidate={inv}
              >
                <NumberField label={t("admin.days")} value={days} onChange={setDays} min={1} />
              </ActionButton>
              {cur.status === "active" ? (
                <ActionButton size="sm" label={t("admin.suspend")} title={t("admin.suspendSub")} body={t("admin.suspendSubBody")} reason variant="danger"
                  action={(reason) => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/suspend", { params: { path }, body: { reason } }))} invalidate={inv} />
              ) : (
                <ActionButton size="sm" label={t("admin.reactivate")} title={t("admin.reactivate")}
                  action={() => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/reactivate", { params: { path } }))} invalidate={inv} />
              )}
              {cur.cancel_at_period_end ? (
                <ActionButton size="sm" label={t("admin.withdrawCancel")} title={t("admin.withdrawCancel")}
                  action={() => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/withdraw-cancellation", { params: { path } }))} invalidate={inv} />
              ) : (
                <ActionButton size="sm" label={t("admin.cancel")} title={t("admin.cancelSub")} reason reasonRequired={false} variant="danger"
                  action={(reason) => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/cancel", { params: { path }, body: { at_period_end: atEnd, ...(reason ? { reason } : {}) } }))} invalidate={inv}>
                  <Checkbox label={t("admin.atPeriodEnd")} checked={atEnd} onChange={(e) => setAtEnd(e.target.checked)} />
                </ActionButton>
              )}
            </div>
          )}
        </>
      ) : (
        <>
          <Empty title={t("reseller.noPlanYet")} />
          {write && plans.data && (
            <div className="flex justify-center pb-2">
              <ActionButton
                variant="primary"
                label={t("admin.grant")}
                title={t("admin.grant")}
                body={t("admin.grantBody")}
                reason
                reasonRequired={false}
                action={(reason, key) => {
                  const body = { user_id: userId, plan_id: planId || plans.data[0]!.id, ...(reason ? { reason } : {}) };
                  return key.send(body, (header) => api.POST("/api/v1/admin/subscriptions", { params: { header }, body }));
                }}
                invalidate={inv}
              >
                <Field label={t("overview.plan")}>
                  {(p) => (
                    <Select {...p} value={planId} onChange={(e) => setPlanId(e.target.value)}>
                      {plans.data.filter((x) => x.status === "active").map((x) => (
                        <option key={x.id} value={x.id}>
                          {x.name} · {t("plans.days", { count: x.duration_days })}
                        </option>
                      ))}
                    </Select>
                  )}
                </Field>
              </ActionButton>
            </div>
          )}
        </>
      )}
    </Panel>
  );
}
