import { useMutation, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap, type Schemas } from "@/api/client";
import { dayMonth, moneyShort, num } from "@/lib/format";
import { topupFor } from "@/lib/wallet";
import { Button, Switch, cx, useErrorText, useToast } from "@/ui";
import { autoRenewKey, renewalDue, useAutoRenew } from "./data";

type Auto = Schemas["AutoRenew"];

const HOUR_MS = 3_600_000;
/** It renews one day before the end; a short term renews later (ADR-0055). */
const dayBefore = (a: Auto) => !!a.renews_at && !!a.ends_at && Math.abs(Date.parse(a.ends_at) - Date.parse(a.renews_at) - 24 * HOUR_MS) <= HOUR_MS;

/** What the setting means now, in one sentence. */
function sentence(a: Auto): string {
  const due = renewalDue(a);
  if (a.changes_plan)
    switch (a.status) {
      case "scheduled":
        return due ? "wallet.auto.nextToday" : "wallet.auto.next";
      case "needs_money":
        return "wallet.auto.nextShort";
      case "needs_agreement":
        return "wallet.auto.nextAgree";
      case "unavailable":
        return "wallet.auto.nextCannot";
    }
  switch (a.status) {
    case "off":
      return due ? "wallet.auto.offNow" : dayBefore(a) ? "wallet.auto.off" : "wallet.auto.offOn";
    case "scheduled":
      return due ? "wallet.auto.onToday" : "wallet.auto.on";
    case "needs_money":
      return due ? "wallet.auto.shortNow" : "wallet.auto.short";
    case "needs_agreement":
      if (a.agreed_minor === null) return "wallet.auto.otherPlan";
      // A changed term is always named, with the price: the customer agrees to both.
      if (a.duration_days === a.agreed_days) return "wallet.auto.dearer";
      return (a.duration_days ?? 0) < (a.agreed_days ?? 0) ? "wallet.auto.shorterTerm" : "wallet.auto.otherPlan";
    case "needs_devices":
      return "wallet.auto.devices";
    case "unavailable":
      return "wallet.auto.cannot";
  }
}

/**
 * Automatic renewal of the customer's plan (ADR-0055): the switch, what
 * happens next and what is missing for it. Nothing without a plan.
 */
export function AutoRenew({
  offer,
  onTopUp,
  noted,
  className,
}: {
  /** The top-ups on offer, once known. */
  offer?: Schemas["Wallet"]["topup"];
  onTopUp: (minor: number) => void;
  /** The page itself says when top-ups are not available. */
  noted?: boolean;
  className?: string;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const text = useErrorText();
  const auto = useAutoRenew();
  const m = useMutation({
    mutationFn: async (body: { enabled: boolean; plan_id?: string; amount_minor?: number; duration_days?: number }) => {
      // An older answer must not replace the one to this change.
      await qc.cancelQueries({ queryKey: autoRenewKey });
      return unwrap(api.PUT("/api/v1/wallet/auto-renew", { body }));
    },
    onSuccess: (r) => {
      qc.setQueryData(autoRenewKey, r.data);
      void qc.invalidateQueries({ queryKey: ["wallet", "plan-changes"] });
    },
    onError: async (e) => {
      const code = e instanceof ApiError ? e.code : undefined;
      toast(code === "conflict" ? t("wallet.auto.changed") : code === "price_changed" ? t("wallet.auto.repriced") : text(e), "danger");
      // Busy until the new price and term are here: a second tap must not agree to the old ones.
      await Promise.all([autoRenewKey, ["catalogue"], ["subscription"]].map((queryKey) => qc.invalidateQueries({ queryKey })));
    },
  });

  const box = (warn: boolean, on: boolean, children: ReactNode, below?: ReactNode) => (
    <section className={cx("rounded-[var(--radius-md)] border border-line bg-surface px-4 py-3", className)} aria-busy={auto.isPending || undefined}>
      <div className="flex items-center gap-3">
        <span className={cx("grid size-8 shrink-0 place-items-center rounded-full", warn ? "bg-warn-soft text-warn" : on ? "bg-signal-soft text-signal" : "bg-surface-2 text-ink-2")} aria-hidden>
          <RefreshCw size={16} />
        </span>
        {children}
      </div>
      {below}
    </section>
  );
  const plain = (line: string) => (
    <div className="min-w-0 flex-1">
      <p className="text-sm font-medium">{t("wallet.auto.title")}</p>
      <p className="text-[12.5px] text-muted">{line}</p>
    </div>
  );

  const a = auto.data;
  if (!a) {
    if (auto.error)
      return box(
        false,
        false,
        <>
          {plain(t("wallet.auto.failed"))}
          <Button size="sm" busy={auto.isFetching} onClick={() => void auto.refetch()}>
            {t("common.retry")}
          </Button>
        </>,
      );
    // Keeps the place when another page has read already that there is a plan.
    return qc.getQueryData(["subscription", "current"]) ? box(false, false, plain("…")) : null;
  }

  const { plan_id, amount_minor, duration_days } = a;
  const stuck = a.status === "unavailable";
  // A plan without a price has a name only.
  if (stuck ? !a.enabled || !a.plan_name : !plan_id || amount_minor === null || duration_days === null || !a.renews_at) return null;

  const taka = (minor: number) => moneyShort(minor, a.currency);
  const days = duration_days ?? 0;
  const v = {
    plan: a.plan_name,
    date: a.renews_at && dayMonth(a.renews_at),
    amount: taka(amount_minor ?? 0),
    old: taka(a.agreed_minor ?? 0),
    missing: taka(a.missing_minor),
    days: num(days),
    count: a.excess_devices,
    n: num(a.excess_devices),
    term: t("plans.term", { count: days, n: num(days) }),
  };
  const warn = stuck || a.status === "needs_money" || a.status === "needs_agreement" || a.status === "needs_devices";
  // The plan, the price and the term on the screen are what the customer agrees to.
  const agree = () => plan_id && amount_minor !== null && duration_days !== null && m.mutate({ enabled: true, plan_id, amount_minor, duration_days });
  const wide = "num mt-3 h-10 w-full sm:w-auto";
  let action: ReactNode;
  if (a.status === "needs_agreement")
    action = (
      <Button variant="primary" className={wide} busy={m.isPending} onClick={agree}>
        {t("wallet.auto.accept", v)}
      </Button>
    );
  else if (a.status === "needs_devices")
    action = (
      <Link to="/app/devices" className="mt-2 inline-block text-[13px] font-medium underline underline-offset-2">
        {t("nav.devices")}
      </Link>
    );
  else if (a.status === "needs_money" && offer) {
    // Money already sent is not asked for again.
    const waiting = a.pending_minor;
    const rest = a.missing_minor - waiting;
    const add = topupFor(rest, offer);
    const note = "num mt-2 text-[13px] text-muted";
    action = (
      <>
        {waiting > 0 && <p className={note}>{t("wallet.auto.waiting", { amount: taka(waiting) })}</p>}
        {rest > 0 && offer.methods.length > 0 && (
          // Not while a top-up just sent or approved is being read.
          <Button variant="primary" className={wide} disabled={auto.isFetching} onClick={() => onTopUp(add)}>
            {t("wallet.addAmount", { amount: taka(add) })}
          </Button>
        )}
        {rest > 0 && !offer.methods.length && !noted && <p className={note}>{t("wallet.unavailable")}</p>}
      </>
    );
  }
  return box(
    warn,
    a.enabled,
    <Switch
      className="min-w-0 flex-1"
      label={t("wallet.auto.title")}
      hint={<span className={warn ? "text-warn" : undefined}>{t(sentence(a), v)}</span>}
      checked={a.enabled}
      busy={m.isPending}
      onChange={(on) => (on ? agree() : m.mutate({ enabled: false }))}
    />,
    action,
  );
}
