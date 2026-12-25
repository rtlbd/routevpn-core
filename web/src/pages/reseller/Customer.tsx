import { useQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { date, dateTime } from "@/lib/format";
import { keptRequestKey } from "@/lib/wallet";
import { Button, DefList, Empty, ErrorNote, PageHeader, Panel } from "@/ui";
import { BackLink } from "../BackLink";
import { Status } from "../status";
import { Sell } from "./Sell";

export default function Customer() {
  const { t } = useTranslation();
  const { userId } = useParams({ strict: false }) as { userId: string };
  const [selling, setSelling] = useState(false);
  // Neither closing the dialog nor leaving the page loses the key of a sale whose outcome is unknown.
  const requestKey = keptRequestKey(`sale:${userId}`);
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
      {selling && c && <Sell customer={c} currentPlanId={s?.plan.id} requestKey={requestKey} onClose={() => (requestKey.closed(), setSelling(false))} />}
    </>
  );
}
