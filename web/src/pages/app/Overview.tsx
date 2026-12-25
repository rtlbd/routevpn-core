import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { bytes, date, daysUntil, moneyShort, num, relative } from "@/lib/format";
import { WALLET_CURRENCY } from "@/lib/wallet";
import { Button, DataTable, Empty, PageHeader, Panel, Stat, StatRow } from "@/ui";
import { Status } from "../status";
import { useAutoRenew } from "../wallet/data";
import { UsageChart } from "./UsageChart";

export const useCurrent = () =>
  useQuery({ queryKey: ["subscription", "current"], queryFn: () => unwrap(api.GET("/api/v1/subscriptions/current")).then((r) => r.data) });
export const useUsage = () => useQuery({ queryKey: ["usage"], queryFn: () => unwrap(api.GET("/api/v1/usage")).then((r) => r.data) });

export default function Overview() {
  const { t } = useTranslation();
  const { profile } = useAuth();
  const sub = useCurrent();
  const usage = useUsage();
  const devices = useQuery({
    queryKey: ["devices"],
    queryFn: () => unwrap(api.GET("/api/v1/devices", { params: { query: { status: "active" } } })).then((r) => r.data),
  });

  const s = sub.data;
  const term = usage.data?.current_term;
  const left = s ? daysUntil(s.ends_at) : 0;
  const ending = !!s && left <= 7 && s.status === "active" && !s.cancel_at_period_end;
  const auto = useAutoRenew(ending);
  const renewal = auto.data?.status;
  const taka = (minor: number) => moneyShort(minor, auto.data?.currency ?? WALLET_CURRENCY);
  const waiting = renewal === "needs_money" ? auto.data!.pending_minor : 0;
  // What is missing beside the top-ups that wait for approval.
  const rest = renewal === "needs_money" ? auto.data!.missing_minor - waiting : 0;

  return (
    <>
      <PageHeader title={profile?.display_name ? t("overview.titleNamed", { name: profile.display_name }) : t("overview.title")} />

      {profile?.kind === "email" && !profile.email_verified && (
        <p className="mb-4 rounded-[var(--radius)] border border-info/30 bg-info-soft px-3 py-2.5 text-sm text-info">{t("overview.verifyEmail")}</p>
      )}

      {sub.isSuccess && !s ? (
        <Panel>
          <Empty
            title={t("overview.noPlan")}
            action={
              <Link to="/app/plans">
                <Button variant="primary">{t("overview.choosePlan")}</Button>
              </Link>
            }
          >
            {t("overview.noPlanBody")}
          </Empty>
        </Panel>
      ) : (
        <>
          {ending && !auto.isPending && renewal !== "scheduled" && (
            <p className="mb-4 rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
              {t("overview.endingSoon", { count: left, n: num(left), date: date(s.ends_at) })}{" "}
              {waiting > 0 && t("wallet.auto.waiting", { amount: taka(waiting) })} {rest > 0 && t("overview.autoShort", { missing: taka(rest) })}
              {renewal === "needs_agreement" && t("overview.autoAgree")}
              {renewal === "needs_devices" && t("wallet.auto.devices", { plan: auto.data!.plan_name, count: auto.data!.excess_devices, n: num(auto.data!.excess_devices) })}{" "}
              {renewal === "needs_devices" ? (
                <Link to="/app/devices" className="font-medium underline underline-offset-2">
                  {t("nav.devices")}
                </Link>
              ) : rest > 0 || renewal === "needs_agreement" ? (
                <Link to="/app/billing" className="font-medium underline underline-offset-2">
                  {rest > 0 ? t("wallet.add") : t("overview.autoCheck")}
                </Link>
              ) : (
                !waiting && (
                  <Link to="/app/plans" className="font-medium underline underline-offset-2">
                    {t("overview.renew")}
                  </Link>
                )
              )}
            </p>
          )}
          {term?.limit_reached && (
            <p className="mb-4 rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger">{t("overview.limitReached")}</p>
          )}

          <StatRow>
            <Stat
              label={t("overview.plan")}
              value={s?.plan.name ?? "—"}
              sub={s ? <Status value={s.status} /> : undefined}
            />
            <Stat label={t("overview.ends")} value={s ? date(s.ends_at) : "—"} sub={s ? relative(s.ends_at) : undefined} tone={s && left <= 3 ? "warn" : undefined} />
            <Stat
              label={t("overview.devices")}
              value={s ? `${s.devices_used} / ${s.device_limit}` : "—"}
            />
            <Stat
              label={t("overview.dataThisTerm")}
              value={term ? bytes(term.bytes) : "—"}
              sub={term ? (term.limit_bytes ? t("overview.ofLimit", { limit: bytes(term.limit_bytes) }) : t("overview.unlimited")) : undefined}
              tone={term?.limit_reached ? "danger" : undefined}
            />
          </StatRow>
          {term?.limit_bytes ? <Meter value={term.bytes} max={term.limit_bytes} /> : null}
        </>
      )}

      <div className="mt-5 grid gap-5 lg:grid-cols-[3fr_2fr]">
        <Panel title={t("overview.traffic30")}>
          <UsageChart days={usage.data?.daily} loading={usage.isLoading} error={usage.error} onRetry={() => void usage.refetch()} />
        </Panel>
        <Panel
          title={t("nav.devices")}
          flush
          actions={
            <Link to="/app/devices">
              <Button size="sm" variant="ghost">
                {t("common.manage")}
              </Button>
            </Link>
          }
        >
          <DataTable
            rows={devices.data?.slice(0, 5)}
            loading={devices.isLoading}
            error={devices.error}
            onRetry={() => void devices.refetch()}
            rowKey={(d) => d.id}
            columns={[
              { key: "name", header: t("devices.name"), cell: (d) => d.name, primary: true },
              { key: "seen", header: t("devices.lastSeen"), cell: (d) => (d.last_seen_at ? relative(d.last_seen_at) : t("devices.never")) },
            ]}
            empty={
              <Empty
                title={t("devices.none")}
                action={
                  s && (
                    <Link to="/app/devices" search={{ add: true }}>
                      <Button variant="primary">{t("devices.add")}</Button>
                    </Link>
                  )
                }
              >
                {t("devices.noneBody")}
              </Empty>
            }
          />
        </Panel>
      </div>
    </>
  );
}

function Meter({ value, max }: { value: number; max: number }) {
  const pct = Math.min(100, (value / max) * 100);
  return (
    <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-surface-2" role="meter" aria-valuenow={Math.round(pct)} aria-valuemin={0} aria-valuemax={100}>
      <div className={`h-full ${pct >= 90 ? "bg-danger" : pct >= 75 ? "bg-warn" : "bg-ink"}`} style={{ width: `${pct}%` }} />
    </div>
  );
}
