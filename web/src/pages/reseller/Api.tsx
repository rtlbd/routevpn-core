import { useQuery } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { money, num } from "@/lib/format";
import { RESELLER_API_TABS, validateResellerApiSearch } from "@/lib/search";
import { Button, Empty, ErrorNote, PageHeader, Panel, Stat, StatRow, cx } from "@/ui";
import { API_KEYS, NewKey } from "../apikeys/NewKey";
import { Keys } from "../apikeys/keys";
import { ApiDocs } from "./ApiDocs";
import { useAccount } from "./data";

const route = getRouteApi("/authed/reseller/api");

/** The reseller's API keys and the guide to the API (ADR-0052). */
export default function ResellerApi() {
  const { t } = useTranslation();
  const { profile } = useAuth();
  const { tab = "keys", page = "start" } = route.useSearch();
  const navigate = route.useNavigate();
  const [make, setMake] = useState(false);
  const q = useQuery({ queryKey: API_KEYS, queryFn: () => unwrap(api.GET("/api/v1/reseller/api-keys")).then((r) => r.data) });
  const wallet = useAccount();
  const d = q.data;

  if (!d)
    return (
      <>
        <PageHeader title={t("nav.api")} />
        {q.isLoading && <p className="text-sm text-muted" role="status">{t("common.loading")}</p>}
        {q.error && (
          <div className="flex flex-col items-start gap-2">
            <ErrorNote error={q.error} className="w-full" />
            {!(q.error instanceof ApiError && q.error.status >= 400 && q.error.status < 500) && <Button size="sm" onClick={() => void q.refetch()}>{t("common.retry")}</Button>}
          </div>
        )}
      </>
    );
  if (!d.enabled)
    return (
      <>
        <PageHeader title={t("nav.api")} />
        <Panel flush>
          <Empty title={t("apiKeys.disabled")}>{d.keys.some((k) => !k.revoked_at) ? t("apiKeys.disabledKeys") : t("apiKeys.disabledBody")}</Empty>
        </Panel>
      </>
    );

  const live = d.keys.filter((k) => !k.revoked_at).length;
  const full = live >= d.max_keys;
  const newKey = (
    <Button variant="primary" onClick={() => setMake(true)} disabled={full || !profile}>
      <Plus size={16} />
      {t("apiKeys.new")}
    </Button>
  );
  return (
    <>
      <PageHeader title={t("nav.api")} actions={tab === "keys" && d.keys.length > 0 && newKey} />
      <div className="mb-4 flex gap-1 border-b border-line" role="tablist" aria-label={t("nav.api")}>
        {RESELLER_API_TABS.map((x) => (
          <button
            key={x}
            id={`api-tab-${x}`}
            type="button"
            role="tab"
            aria-selected={tab === x}
            aria-controls="api-panel"
            onClick={() => void navigate({ search: validateResellerApiSearch({ tab: x }), replace: true })}
            className={cx("-mb-px h-11 border-b-2 px-3 text-sm font-medium -outline-offset-2", tab === x ? "border-ink text-ink" : "border-transparent text-muted hover:text-ink")}
          >
            {t(`apiKeys.tab.${x}`)}
          </button>
        ))}
      </div>
      <div id="api-panel" role="tabpanel" aria-labelledby={`api-tab-${tab}`}>
        {tab === "docs" ? (
          <ApiDocs base={d.base_url ?? `${window.location.origin}/api/v1`} page={page} onPage={(p) => void navigate({ search: validateResellerApiSearch({ tab: "docs", page: p }) })} />
        ) : (
          <>
            <StatRow>
              <Stat label={t("apiKeys.spent24h")} value={money(d.spent_24h_minor, d.currency)} sub={d.daily_limit_minor != null && t("apiKeys.ofLimit", { max: money(d.daily_limit_minor, d.currency) })} />
              <Stat label={t("nav.wallet")} value={wallet.data ? money(wallet.data.balance_minor, wallet.data.currency) : "—"} />
              <Stat label={t("apiKeys.live")} value={num(live)} sub={t("apiKeys.maxKeys", { n: num(d.max_keys) })} />
            </StatRow>
            <Panel flush className="mt-4">
              <Keys data={d} queryKey={API_KEYS} canRevoke emptyAction={newKey} />
            </Panel>
          </>
        )}
      </div>
      {make && profile && <NewKey settings={d} profile={profile} onClose={() => setMake(false)} />}
    </>
  );
}
