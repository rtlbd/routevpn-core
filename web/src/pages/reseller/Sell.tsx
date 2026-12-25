import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas } from "@/api/client";
import { money } from "@/lib/format";
import { margin } from "@/lib/resellers";
import type { RequestKey } from "@/lib/wallet";
import { Button, Dialog, DialogActions, ErrorNote, cx, useToast } from "@/ui";
import { useAccount, usePlans } from "./data";
import { Margin } from "./Margin";

/** Sells a customer one term from the reseller's wallet: of the plan they have, or of any plan without one. */
export function Sell({
  customer,
  currentPlanId,
  requestKey,
  onClose,
}: {
  customer: Pick<Schemas["Customer"], "user_id" | "email">;
  currentPlanId: string | undefined;
  requestKey: RequestKey;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const plans = usePlans();
  const acct = useAccount();
  const available = (plans.data ?? []).filter((p) => p.plan_status === "active" && (!currentPlanId || p.plan_id === currentPlanId));
  const [planId, setPlanId] = useState<string>("");
  const chosen = available.find((p) => p.plan_id === (planId || available[0]?.plan_id));
  const cur = acct.data?.currency ?? "BDT";
  const after = acct.data && chosen ? acct.data.balance_minor - chosen.wholesale_minor : null;
  const m = useMutation({
    mutationFn: () => {
      const body = { plan_id: chosen!.plan_id };
      return requestKey.send(body, (header) => api.POST("/api/v1/reseller/customers/{userID}/subscriptions", { params: { path: { userID: customer.user_id }, header }, body }));
    },
    onSuccess: (r) => {
      toast(r.repeated ? t("errors.already_done") : t("reseller.sold", { email: customer.email }));
      onClose();
    },
    // Also after an error: the sale may have been made.
    onSettled: () => void qc.invalidateQueries({ queryKey: ["reseller"] }),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={currentPlanId ? t("reseller.extend") : t("reseller.sell")} description={customer.email}>
      {available.length === 0 ? (
        <p className="text-sm text-muted">{currentPlanId ? t("reseller.planNotOffered") : t("reseller.noPlans")}</p>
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
