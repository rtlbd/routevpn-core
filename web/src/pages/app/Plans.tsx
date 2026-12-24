import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, idem, unwrap, type Schemas } from "@/api/client";
import { CARD_DIGITS, cardDigits, formatCard } from "@/lib/card";
import { bytes, moneyShort, num, regionName } from "@/lib/format";
import { RequestKey, WALLET_CURRENCY, planPrice, topupFor } from "@/lib/wallet";
import { Button, Dialog, DialogActions, ErrorNote, Field, Input, PageHeader, Panel, useToast } from "@/ui";
import { AutoRenew } from "../wallet/AutoRenew";
import { TopUpDialog } from "../wallet/TopUpDialog";
import { autoRenewKey, useWallet } from "../wallet/data";
import { Failed, Line } from "../wallet/parts";
import { useCurrent } from "./Overview";

type Plan = Schemas["CataloguePlan"];
type Price = NonNullable<ReturnType<typeof planPrice>>;
const taka = (minor: number) => moneyShort(minor, WALLET_CURRENCY);

export default function Plans() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const plans = useQuery({ queryKey: ["catalogue"], queryFn: () => unwrap(api.GET("/api/v1/plans")).then((r) => r.data) });
  const current = useCurrent();
  // Staff may give a customer their own price for a plan (docs/modules/pricing.md).
  const own = useQuery({ queryKey: ["catalogue", "own"], queryFn: () => unwrap(api.GET("/api/v1/profile/prices")).then((r) => r.data) });
  const { wallet } = useWallet();
  const [buying, setBuying] = useState<string | null>(null);
  const [endsAt, setEndsAt] = useState<string>();
  const [adding, setAdding] = useState<number | null>(null);
  // Kept here, not in the dialog: closing it must not lose the key of a purchase whose outcome is unknown.
  const [requestKey] = useState(() => new RequestKey());
  const w = wallet.data;
  const cur = current.data?.plan.id;
  const suspended = current.data?.status === "suspended";
  const plan = plans.data?.find((p) => p.id === buying);
  const open = (planId: string) => {
    // A retry of a purchase whose outcome is unknown stays the same request, also when it did extend the plan.
    if (!requestKey.unsure) setEndsAt(current.data?.ends_at);
    setBuying(planId);
  };
  const price = plan && planPrice(plan, own.data ?? []);
  return (
    <>
      <PageHeader
        title={t("nav.plans")}
        actions={
          w && (
            <Link to="/app/billing" className="num text-sm text-ink-2">
              {t("wallet.balance")} <b className="text-ink">{moneyShort(w.balance_minor, w.currency)}</b>
            </Link>
          )
        }
      />
      {plans.isLoading && <p className="text-sm text-muted">{t("common.loading")}</p>}
      {plans.error && !plans.data && <Failed error={plans.error} retry={plans.refetch} />}
      {plans.data?.length === 0 && <p className="text-sm text-muted">{t("plans.none")}</p>}
      {!w && wallet.error && <Failed error={wallet.error} retry={wallet.refetch} />}
      {current.data === undefined && current.error && <Failed error={current.error} retry={current.refetch} />}
      <AutoRenew offer={w?.topup} onTopUp={setAdding} className="mb-3" />
      <div className="grid gap-3 sm:grid-cols-3">
        {plans.data?.map((p) => (
          <PlanCard
            key={p.id}
            plan={p}
            price={planPrice(p, own.data ?? [])}
            current={cur === p.id}
            blocked={suspended ? t("plans.suspended") : cur && cur !== p.id ? t("plans.changeNotSupported") : undefined}
            ready={!!w && current.data !== undefined && !own.isLoading}
            onBuy={() => open(p.id)}
          />
        ))}
      </div>
      {suspended ? (
        <p className="mt-3 text-[13px] text-warn">{t("plans.suspended")}</p>
      ) : (
        cur && plans.data?.some((p) => p.id !== cur) && <p className="mt-3 text-[13px] text-muted">{t("plans.changeNotSupported")}</p>
      )}
      <Redeem />
      {w && plan && price && (
        <BuyDialog
          plan={plan}
          price={price}
          balance={w.balance_minor}
          renew={cur === plan.id}
          endsAt={endsAt}
          offer={w.topup}
          requestKey={requestKey}
          onClose={() => {
            requestKey.closed();
            setBuying(null);
          }}
          onTopUp={(minor) => {
            setBuying(null);
            setAdding(minor);
          }}
        />
      )}
      {w && adding !== null && <TopUpDialog open onClose={() => setAdding(null)} offer={w.topup} startMinor={adding} onSent={() => void navigate({ to: "/app/billing" })} />}
    </>
  );
}

function PlanCard({ plan, price, current, blocked, ready, onBuy }: { plan: Plan; price: Price | null; current: boolean; /** Why it cannot be bought now. */ blocked?: string; ready: boolean; onBuy: () => void }) {
  const { t } = useTranslation();
  return (
    <article className="flex items-center justify-between gap-3 rounded-[var(--radius-md)] border border-line bg-surface p-4 sm:flex-col sm:items-stretch">
      <div className="min-w-0">
        <h3 className="flex flex-wrap items-center gap-x-2 font-semibold">
          {plan.name}
          {current && <span className="rounded-[var(--radius-sm)] bg-signal-soft px-1.5 py-0.5 text-[11.5px] font-medium text-signal">{t("plans.current")}</span>}
        </h3>
        {price && (
          <p className="num mt-0.5 text-xl font-semibold">
            {price.minor === 0 ? t("plans.free") : taka(price.minor)}
            {price.list !== undefined && (
              <>
                <span className="ml-2 text-sm font-normal text-muted line-through">{taka(price.list)}</span>
                <span className="ml-2 text-[12px] font-normal text-signal">{t("plans.yourPrice")}</span>
              </>
            )}
          </p>
        )}
        <p className="num mt-0.5 text-[13px] text-muted">
          {t("plans.term", { count: plan.duration_days, n: num(plan.duration_days) })} · {t("plans.deviceCount", { count: plan.device_limit, n: num(plan.device_limit) })}
        </p>
        <p className="num mt-0.5 text-[13px] text-muted">
          {plan.bandwidth_limit_bytes ? t("plans.data", { size: bytes(plan.bandwidth_limit_bytes) }) : t("plans.unlimitedData")} ·{" "}
          {plan.allowed_regions.length ? plan.allowed_regions.map((r) => regionName(r.slice(0, 2))).join(", ") : t("plans.allRegions")}
        </p>
        {!price && <p className="mt-1 text-[13px] text-ink-2">{t("plans.notOnSale")}</p>}
      </div>
      {!!price?.minor && (
        <Button variant="primary" className="h-11 shrink-0 px-6" disabled={!!blocked || !ready} title={blocked} onClick={onBuy}>
          {current ? t("plans.renew") : t("plans.buy")}
        </Button>
      )}
    </article>
  );
}

/** The conflict is with an earlier try of the same purchase, not finished yet (ADR-0015). */
const stillRuns = (e: unknown) => e instanceof ApiError && e.retryAfter !== undefined;

/**
 * Pays a term from the wallet. The price sent is the one shown: when it
 * changed meanwhile nothing is bought, and the dialog shows the new one.
 */
function BuyDialog({
  plan,
  price,
  balance,
  renew,
  endsAt,
  offer,
  requestKey,
  onClose,
  onTopUp,
}: {
  plan: Plan;
  price: Price;
  balance: number;
  renew: boolean;
  /** When the plan to extend ended, as it was read when the dialog opened. */
  endsAt?: string;
  offer: Schemas["Wallet"]["topup"];
  requestKey: RequestKey;
  onClose: () => void;
  onTopUp: (minor: number) => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const m = useMutation({
    mutationFn: () => {
      const body = { plan_id: plan.id, amount_minor: price.minor, ...(endsAt && { expected_ends_at: endsAt }) };
      return unwrap(api.POST("/api/v1/wallet/purchases", { params: { header: requestKey.header(body) }, body }));
    },
    onSuccess: () => {
      requestKey.done();
      for (const k of ["wallet", "subscription", "subscriptions", "invoices", "usage", "notifications"]) void qc.invalidateQueries({ queryKey: [k] });
      toast(renew ? t("plans.renewed") : t("plans.bought"));
      onClose();
    },
    onError: async (e) => {
      requestKey.failed(e);
      const code = e instanceof ApiError ? e.code : undefined;
      if (renew && code === "conflict" && !stillRuns(e)) {
        // It was renewed meanwhile, by itself or elsewhere: nothing was bought.
        requestKey.done();
        toast(t("plans.changedMeanwhile"), "danger");
        onClose();
      }
      if (code === "price_changed") await Promise.all([qc.invalidateQueries({ queryKey: ["catalogue"] }), qc.invalidateQueries({ queryKey: autoRenewKey })]);
      else await Promise.all([qc.invalidateQueries({ queryKey: ["wallet"] }), qc.invalidateQueries({ queryKey: ["subscription"] })]);
    },
  });
  const short = price.minor - balance;
  const missing = topupFor(short, offer);
  const code = m.error instanceof ApiError ? m.error.code : undefined;
  const title = short > 0 ? t("wallet.short") : renew ? t("plans.renewTitle", { name: plan.name }) : t("plans.buyTitle", { name: plan.name });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={title}>
      <dl className="divide-y divide-line">
        <Line k={`${plan.name}, ${t("plans.term", { count: plan.duration_days, n: num(plan.duration_days) })}`}>{taka(price.minor)}</Line>
        <Line k={t("wallet.balanceNow")}>{taka(balance)}</Line>
        {short > 0 ? (
          <Line k={t("wallet.needed")}>
            <span className="text-warn">{taka(short)}</span>
          </Line>
        ) : (
          <Line k={t("wallet.balanceAfter")}>{taka(-short)}</Line>
        )}
      </dl>
      {code === "price_changed" ? (
        <p role="alert" className="mt-3 text-sm text-warn">
          {t("errors.price_changed")}
        </p>
      ) : code === "conflict" && stillRuns(m.error) ? (
        <p role="alert" className="mt-3 text-sm text-warn">
          {t("errors.service_unavailable")}
        </p>
      ) : code === "conflict" ? (
        <p role="alert" className="mt-3 text-sm text-danger">
          {t("plans.cannotBuy")}
        </p>
      ) : (
        !(code === "insufficient_balance" && short > 0) && <ErrorNote error={m.error} className="mt-3" />
      )}
      <DialogActions>
        <Button onClick={onClose}>
          {t("common.cancel")}
        </Button>
        {short > 0 ? (
          <Button variant="primary" onClick={() => onTopUp(missing)}>
            {t("wallet.addAmount", { amount: taka(missing) })}
          </Button>
        ) : (
          <Button variant="primary" busy={m.isPending} onClick={() => m.mutate()}>
            {renew ? t("plans.renew") : t("plans.buy")}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  );
}

function Redeem() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [code, setCode] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/cards/redeem", { params: { header: idem() }, body: { code: cardDigits(code) } })),
    onSuccess: (r) => {
      setCode("");
      toast(r.data.created ? t("plans.redeemedNew") : t("plans.redeemedExtended"));
      void qc.invalidateQueries({ queryKey: ["subscription"] });
      void qc.invalidateQueries({ queryKey: ["usage"] });
      void qc.invalidateQueries({ queryKey: autoRenewKey });
    },
  });
  return (
    <Panel title={t("plans.card")} className="mt-5 max-w-md">
      <form
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("plans.cardNumber")} hint={t("plans.cardHint")}>
          {(p) => (
            <Input
              {...p}
              value={formatCard(code)}
              onChange={(e) => setCode(cardDigits(e.target.value))}
              className="num font-mono tracking-[0.12em]"
              inputMode="numeric"
              placeholder="0000 0000 0000"
              autoComplete="off"
              spellCheck={false}
              required
            />
          )}
        </Field>
        <ErrorNote error={m.error} />
        <Button type="submit" variant="primary" busy={m.isPending} disabled={cardDigits(code).length !== CARD_DIGITS}>
          {t("plans.redeem")}
        </Button>
      </form>
    </Panel>
  );
}
