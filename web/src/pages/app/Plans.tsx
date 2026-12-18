import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, idem, unwrap, type Schemas } from "@/api/client";
import { CARD_DIGITS, cardDigits, formatCard } from "@/lib/card";
import { bytes, money, regionName } from "@/lib/format";
import { Button, ErrorNote, Field, Input, PageHeader, Panel, useToast } from "@/ui";
import { useCurrent } from "./Overview";

export default function Plans() {
  const { t } = useTranslation();
  const plans = useQuery({ queryKey: ["catalogue"], queryFn: () => unwrap(api.GET("/api/v1/plans")).then((r) => r.data) });
  const current = useCurrent();
  // Staff may give a customer their own price for a plan (docs/modules/pricing.md).
  const own = useQuery({ queryKey: ["catalogue", "own"], queryFn: () => unwrap(api.GET("/api/v1/profile/prices")).then((r) => r.data) });
  return (
    <>
      <PageHeader title={t("nav.plans")} description={t("plans.lead")} />
      <div className="grid gap-5 lg:grid-cols-[1fr_20rem]">
        <div className="grid gap-3">
          {plans.isLoading && <p className="text-sm text-muted">{t("common.loading")}</p>}
          {plans.data?.map((p) => (
            <PlanRow key={p.id} plan={p} own={own.data?.filter((x) => x.plan_id === p.id) ?? []} current={current.data?.plan.id === p.id} hasOther={!!current.data && current.data.plan.id !== p.id} />
          ))}
          {plans.data?.length === 0 && <p className="text-sm text-muted">{t("plans.none")}</p>}
        </div>
        <Redeem />
      </div>
    </>
  );
}

function PlanRow({ plan, own, current, hasOther }: { plan: Schemas["CataloguePlan"]; own: Schemas["CustomerPrice"][]; current: boolean; hasOther: boolean }) {
  const { t } = useTranslation();
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const price = plan.prices[0];
  async function buy() {
    if (!price) return;
    setBusy(true);
    setErr(null);
    try {
      const p = (await unwrap(api.POST("/api/v1/payments", { params: { header: idem() }, body: { plan_id: plan.id, currency: price.currency } }))).data;
      if (p.checkout_url) location.assign(p.checkout_url);
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  }
  const unavailable = err instanceof ApiError && err.code === "payment_provider_unavailable";
  return (
    <article className="rounded-[var(--radius-md)] border border-line bg-surface">
      <div className="flex flex-col gap-4 p-4 sm:flex-row sm:items-start sm:justify-between">
        <div className="min-w-0">
          <h3 className="flex items-center gap-2 font-semibold">
            {plan.name}
            {current && <span className="rounded-[var(--radius-sm)] bg-signal-soft px-1.5 py-0.5 text-[11.5px] font-medium text-signal">{t("plans.current")}</span>}
          </h3>
          {plan.description && <p className="mt-1 max-w-prose text-sm text-muted">{plan.description}</p>}
          <ul className="mt-3 flex flex-wrap gap-x-5 gap-y-1 text-[13.5px] text-ink-2">
            <li>{t("plans.days", { count: plan.duration_days })}</li>
            <li>{t("plans.devices", { count: plan.device_limit })}</li>
            <li>{plan.bandwidth_limit_bytes ? t("plans.data", { size: bytes(plan.bandwidth_limit_bytes) }) : t("plans.unlimitedData")}</li>
            <li>{plan.allowed_regions.length ? plan.allowed_regions.map((r) => regionName(r.slice(0, 2))).join(", ") : t("plans.allRegions")}</li>
          </ul>
        </div>
        <div className="flex shrink-0 flex-row items-center justify-between gap-3 border-t border-line pt-3 sm:flex-col sm:items-end sm:border-0 sm:pt-0">
          <div className="text-right">
            {plan.prices.map((p) => {
              const mine = own.find((x) => x.currency === p.currency);
              return (
                <div key={p.currency} className="num text-lg font-semibold first:text-xl">
                  {mine ? (
                    <>
                      <span className="mr-2 text-sm font-normal text-muted line-through">{money(p.amount_minor, p.currency)}</span>
                      {money(mine.amount_minor, p.currency)}
                      <span className="block text-[12px] font-normal text-signal">{t("plans.yourPrice")}</span>
                    </>
                  ) : (
                    money(p.amount_minor, p.currency)
                  )}
                </div>
              );
            })}
          </div>
          <Button variant={current ? "secondary" : "primary"} busy={busy} disabled={!price || hasOther} title={hasOther ? t("plans.changeNotSupported") : undefined} onClick={() => void buy()}>
            {current ? t("plans.renew") : t("plans.buy")}
          </Button>
        </div>
      </div>
      {(err || hasOther) && (
        <div className="border-t border-line px-4 py-3 text-sm">
          {unavailable ? <p className="text-ink-2">{t("plans.noProvider")}</p> : err ? <ErrorNote error={err} /> : <p className="text-muted">{t("plans.changeNotSupported")}</p>}
        </div>
      )}
    </article>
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
    },
  });
  return (
    <Panel title={t("plans.card")} className="self-start">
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
