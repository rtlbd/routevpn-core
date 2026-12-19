import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { ChevronLeft } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap, type Schemas } from "@/api/client";
import { date, dateTime, money } from "@/lib/format";
import { margin } from "@/lib/resellers";
import { Button, DefList, Dialog, DialogActions, Empty, ErrorNote, PageHeader, Panel, cx, useToast } from "@/ui";
import { Status } from "../status";
import { useAccount, usePlans } from "./data";
import { Margin } from "./Margin";

export function BackLink({ to, label }: { to: string; label: string }) {
  return (
    <Link to={to} className="mb-2 inline-flex items-center gap-0.5 text-sm text-muted hover:text-ink">
      <ChevronLeft size={16} />
      {label}
    </Link>
  );
}

export default function Customer() {
  const { t } = useTranslation();
  const { userId } = useParams({ strict: false }) as { userId: string };
  const [selling, setSelling] = useState(false);
  const q = useQuery({
    queryKey: ["reseller", "customer", userId],
    queryFn: () => unwrap(api.GET("/api/v1/reseller/customers/{userID}", { params: { path: { userID: userId } } })).then((r) => r.data),
  });
  const c = q.data?.customer;
  const s = q.data?.subscription;
  return (
    <>
      <PageHeader
        back={<BackLink to="/reseller/customers" label={t("nav.customers")} />}
        title={c?.email ?? "…"}
        actions={
          c && (
            <Button variant="primary" onClick={() => setSelling(true)} disabled={c.status !== "active"}>
              {s ? t("reseller.extend") : t("reseller.sell")}
            </Button>
          )
        }
      />
      <ErrorNote error={q.error} />
      <div className="grid gap-5 lg:grid-cols-2">
        <Panel title={t("reseller.account")}>
          {c && (
            <DefList
              items={[
                [t("auth.email"), c.email],
                [t("common.status"), <Status value={c.status} />],
                [t("reseller.since"), dateTime(c.created_at)],
              ]}
            />
          )}
        </Panel>
        <Panel title={t("reseller.currentPlan")}>
          {s ? (
            <DefList
              items={[
                [t("overview.plan"), s.plan.name],
                [t("common.status"), <Status value={s.status} />],
                [t("billing.from"), date(s.starts_at)],
                [t("overview.ends"), date(s.ends_at)],
                [t("overview.devices"), String(s.device_limit)],
              ]}
            />
          ) : (
            <Empty title={t("reseller.noPlanYet")} />
          )}
        </Panel>
      </div>
      {selling && c && <Sell customer={c} current={s ?? null} onClose={() => setSelling(false)} />}
    </>
  );
}

function Sell({ customer, current, onClose }: { customer: Schemas["Customer"]; current: Schemas["Subscription"] | null; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const plans = usePlans();
  const acct = useAccount();
  const available = (plans.data ?? []).filter((p) => p.plan_status === "active" && (!current || p.plan_id === current.plan.id));
  const [planId, setPlanId] = useState<string>("");
  const chosen = available.find((p) => p.plan_id === (planId || available[0]?.plan_id));
  const cur = acct.data?.currency ?? "BDT";
  const after = acct.data && chosen ? acct.data.balance_minor - chosen.wholesale_minor : null;
  const m = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/api/v1/reseller/customers/{userID}/subscriptions", {
          params: { path: { userID: customer.user_id }, header: idem() },
          body: { plan_id: chosen!.plan_id },
        }),
      ),
    onSuccess: () => {
      toast(t("reseller.sold"));
      void qc.invalidateQueries({ queryKey: ["reseller"] });
      onClose();
    },
  });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={current ? t("reseller.extend") : t("reseller.sell")} description={customer.email}>
      {available.length === 0 ? (
        <p className="text-sm text-muted">{current ? t("reseller.planNotOffered") : t("reseller.noPlans")}</p>
      ) : (
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-2 text-[13px] font-medium text-ink-2">{t("overview.plan")}</legend>
          {available.map((p) => (
            <label
              key={p.plan_id}
              className={cx(
                "flex cursor-pointer items-center justify-between gap-3 rounded-[var(--radius)] border px-3 py-2.5",
                chosen?.plan_id === p.plan_id ? "border-ink bg-surface-2" : "border-line hover:bg-surface-2",
              )}
            >
              <span className="flex items-center gap-2.5">
                <input type="radio" name="plan" className="accent-[var(--ink)]" checked={chosen?.plan_id === p.plan_id} onChange={() => setPlanId(p.plan_id)} />
                <span>
                  <span className="font-medium">{p.plan_name}</span>
                  <span className="block text-[12.5px] text-muted">{t("plans.days", { count: p.duration_days })}</span>
                </span>
              </span>
              <span className="num text-right text-sm">
                {money(p.wholesale_minor, cur)}
                {p.retail_minor != null && <span className="block text-[12px] text-muted">{t("reseller.retailShort", { price: money(p.retail_minor, cur) })}</span>}
                {margin(p) != null && (
                  <span className="block text-[12px]">
                    <Margin minor={margin(p)} currency={cur} label />
                  </span>
                )}
              </span>
            </label>
          ))}
        </fieldset>
      )}
      {after != null && (
        <p className={cx("mt-4 text-sm", after < 0 ? "text-danger" : "text-ink-2")}>
          {after < 0 ? t("reseller.notEnough") : t("reseller.balanceWillBe", { amount: money(after, cur) })}
        </p>
      )}
      <ErrorNote error={m.error} className="mt-3" />
      <DialogActions>
        <Button onClick={onClose}>{t("common.cancel")}</Button>
        <Button variant="primary" busy={m.isPending} disabled={!chosen || (after ?? 0) < 0} onClick={() => m.mutate()}>
          {chosen ? t("reseller.payFromWallet", { amount: money(chosen.wholesale_minor, cur) }) : t("reseller.sell")}
        </Button>
      </DialogActions>
    </Dialog>
  );
}
