import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap, type Schemas } from "@/api/client";
import { bytes, dayMonth, moneyShort, num } from "@/lib/format";
import { topupFor, type RequestKey } from "@/lib/wallet";
import { Button, Dialog, DialogActions, ErrorNote, useToast } from "@/ui";
import { Line } from "../wallet/parts";

type Quote = Schemas["PlanChange"];

/** Everything a change of plan moves. */
const CHANGED = ["wallet", "subscription", "subscriptions", "invoices", "usage", "notifications"];

/**
 * Changes the plan (ADR-0056): a dearer one starts now for the difference,
 * another one after this term. What is sent is what the dialog shows: when
 * it changed meanwhile nothing happens, and the dialog shows it anew.
 */
export function ChangeDialog({
  quote: q,
  plan,
  from,
  balance,
  offer,
  requestKey,
  onClose,
  onTopUp,
}: {
  quote: Quote;
  plan: Schemas["CataloguePlan"];
  /** The name of the current plan. */
  from: string;
  balance: number;
  offer: Schemas["Wallet"]["topup"];
  requestKey: RequestKey;
  onClose: () => void;
  onTopUp: (minor: number) => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const now = q.starts === "now";
  const day = dayMonth(q.renews_at ?? q.ends_at);
  const taka = (minor: number) => moneyShort(minor, q.currency);
  const m = useMutation({
    mutationFn: () => {
      const body = { plan_id: q.plan_id, starts: q.starts, amount_minor: q.amount_minor, price_minor: q.price_minor, duration_days: q.duration_days, extra_bytes: q.extra_bytes, expected_ends_at: q.ends_at, renews: q.renews_at !== null };
      return unwrap(api.POST("/api/v1/wallet/plan-changes", { params: { header: requestKey.header(body) }, body }));
    },
    onSuccess: () => {
      requestKey.done();
      for (const k of CHANGED) void qc.invalidateQueries({ queryKey: [k] });
      toast(now ? t("plans.changed", { plan: plan.name }) : t("plans.scheduled", { plan: plan.name, date: day }));
      onClose();
    },
    onError: async (e) => {
      requestKey.failed(e);
      if (e instanceof ApiError && e.code === "conflict" && e.retryAfter === undefined) {
        requestKey.done();
        toast(t("wallet.auto.changed"), "danger");
        onClose();
      }
      await Promise.all([["wallet"], ["subscription"], ["catalogue"], ["devices"]].map((queryKey) => qc.invalidateQueries({ queryKey })));
    },
  });
  if (q.excess_devices > 0) return <TooMany quote={q} plan={plan} onClose={onClose} />;

  const short = q.amount_minor - balance;
  const code = m.error instanceof ApiError ? m.error.code : undefined;
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("plans.changeTitle", { plan: plan.name })}>
      <dl className="divide-y divide-line">
        <Line k={t("plans.starts")}>{now ? t("plans.today") : day}</Line>
        {now ? (
          <>
            <Line k={t("plans.ends")}>{t("plans.same", { date: dayMonth(q.ends_at) })}</Line>
            <Line k={t("plans.extra", { count: q.days_left, days: num(q.days_left) })}>{taka(q.amount_minor)}</Line>
            {!!q.extra_bytes && <Line k={t("plans.extraData")}>+{bytes(q.extra_bytes)}</Line>}
            <Line k={t("wallet.balanceNow")}>{taka(balance)}</Line>
            {short > 0 ? (
              <Line k={t("wallet.needed")}>
                <span className="text-warn">{taka(short)}</span>
              </Line>
            ) : (
              <Line k={t("plans.after")}>{taka(-short)}</Line>
            )}
            {q.renews_at && <Line k={Date.parse(q.renews_at) > Date.now() ? t("plans.nextRenewal", { date: day }) : t("plans.renewsToday")}>{taka(q.price_minor)}</Line>}
          </>
        ) : (
          <>
            <Line k={t("plans.until")}>{t("plans.oldStays", { old: from })}</Line>
            <Line k={t("plans.payNow")}>{taka(0)}</Line>
            <Line k={t("plans.payOn", { date: day })}>{taka(q.price_minor)}</Line>
            <Line k={t("wallet.auto.title")}>{t("plans.staysOn")}</Line>
          </>
        )}
      </dl>
      {code === "price_changed" ? (
        <p role="alert" className="mt-3 text-sm text-warn">
          {t("errors.price_changed")}
        </p>
      ) : (
        !(code === "insufficient_balance" && short > 0) && <ErrorNote error={m.error} className="mt-3" />
      )}
      <DialogActions>
        <Button onClick={onClose}>{t("common.cancel")}</Button>
        {now && short > 0 ? (
          <Button variant="primary" onClick={() => onTopUp(topupFor(short, offer))}>
            {t("wallet.addAmount", { amount: taka(topupFor(short, offer)) })}
          </Button>
        ) : (
          <Button variant="primary" busy={m.isPending} onClick={() => m.mutate()}>
            {t("plans.change")}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  );
}

/** The devices, to remove as many as the plan does not allow. */
function TooMany({ quote, plan, onClose }: { quote: Quote; plan: Schemas["CataloguePlan"]; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const devices = useQuery({
    queryKey: ["devices"],
    queryFn: () => unwrap(api.GET("/api/v1/devices", { params: { query: { status: "active" } } })).then((r) => r.data),
  });
  const m = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/api/v1/devices/{deviceID}", { params: { path: { deviceID: id } } })),
    // Busy until the new count is here: one tap must not remove a device too many.
    onSettled: () => Promise.all([["devices"], ["wallet", "plan-changes"], ["subscription"]].map((queryKey) => qc.invalidateQueries({ queryKey }))),
    onSuccess: () => toast(t("devices.removed")),
  });
  const n = quote.excess_devices;
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("plans.tooMany", { count: n, n: num(n) })}>
      <p className="num text-sm text-ink-2">{t("plans.tooManyHint", { plan: plan.name, count: plan.device_limit, limit: num(plan.device_limit) })}</p>
      {devices.data ? (
        <ul className="mt-3 divide-y divide-line border-y border-line">
          {devices.data.map((d) => (
            <li key={d.id} className="flex items-center justify-between gap-3 py-2">
              <span className="min-w-0">
                <span className="block truncate text-sm font-medium">{d.name}</span>
                <span className="block text-[12.5px] text-muted">{t(`platform.${d.platform}`)}</span>
              </span>
              <Button aria-label={`${t("devices.remove")} ${d.name}`} busy={m.isPending && m.variables === d.id} disabled={m.isPending} onClick={() => m.mutate(d.id)}>
                {t("devices.remove")}
              </Button>
            </li>
          ))}
        </ul>
      ) : (
        !devices.error && <p className="mt-3 text-sm text-muted">{t("common.loading")}</p>
      )}
      <ErrorNote error={devices.error ?? m.error} className="mt-3" />
      <DialogActions>
        <Button onClick={onClose}>{t("common.cancel")}</Button>
      </DialogActions>
    </Dialog>
  );
}
