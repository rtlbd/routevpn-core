import { useQuery } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import type { KeyboardEvent } from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "@/api/client";
import { useAuth } from "@/auth/session";
import type { AppInfo } from "@/lib/appinfo";
import { isShown } from "@/lib/appscreens";
import { APP_INFO_TABS as TABS, validateAppInfoSearch, type AppInfoTab } from "@/lib/search";
import { Button, cx, ErrorNote, PageHeader } from "@/ui";
import { appInfoQuery, type TabProps } from "./appinfo/editor";
import { HomeTab, LoginTab } from "./appinfo/screens";
import { AboutTab, LinksTab } from "./appinfo/texts";

const route = getRouteApi("/authed/admin/app-info");

const EDITORS: Record<AppInfoTab, (p: TabProps) => React.JSX.Element> = { links: LinksTab, about: AboutTab, login: LoginTab, home: HomeTab };

/**
 * What the mobile apps show, served publicly by GET /api/v1/app/config: the
 * links and texts (ADR-0038), the login screen's notice and banner
 * (ADR-0050) and the banner of the VPN screen (ADR-0051). Anyone with
 * app:read sees them; app:write may change them. Each tab edits and saves
 * its own part of the one record; the tab is in the URL.
 */
export default function AppInfoPage() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const tab = search.tab ?? "links";
  const q = useQuery(appInfoQuery);
  const info = q.data;
  const write = can("app:write");
  const Editor = EDITORS[tab];
  return (
    <>
      <PageHeader title={t("appInfo.title")} description={t("appInfo.lead")} />
      {/* An unsaved change asks before the tab changes: see the blocker in EditorCard. */}
      <Tabs tab={tab} info={info} onChange={(x) => void navigate({ search: validateAppInfoSearch({ tab: x }), replace: true })} />
      <div id="appinfo-panel" role="tabpanel" aria-labelledby={`appinfo-tab-${tab}`} className="mt-5">
        {q.isLoading && <p className="text-sm text-muted" role="status">{t("common.loading")}</p>}
        {q.error && !info && (
          <div className="flex flex-col items-start gap-2">
            <ErrorNote error={q.error} className="w-full" />
            {/* 403 and other client errors do not change on a second try. */}
            {!(q.error instanceof ApiError && q.error.status >= 400 && q.error.status < 500) && (
              <Button size="sm" onClick={() => void q.refetch()}>{t("common.retry")}</Button>
            )}
          </div>
        )}
        {info && (
          <>
            {!write && <p className="mb-4 text-[13px] text-muted">{t("appInfo.readOnly")}</p>}
            <Editor key={tab} info={info} write={write} />
          </>
        )}
      </div>
    </>
  );
}

/** The tab bar; a green dot marks a screen that shows something now. Arrow keys move, Enter opens. */
function Tabs({ tab, info, onChange }: { tab: AppInfoTab; info?: AppInfo; onChange: (t: AppInfoTab) => void }) {
  const { t } = useTranslation();
  const live: Partial<Record<AppInfoTab, boolean>> = info
    ? { login: isShown(info.login.notice) || isShown(info.login.banner), home: isShown(info.home.banner) }
    : {};
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const all = [...e.currentTarget.querySelectorAll<HTMLElement>('[role="tab"]')];
    const at = all.indexOf(e.target as HTMLElement);
    const next = { ArrowRight: at + 1, ArrowLeft: at - 1, Home: 0, End: all.length - 1 }[e.key];
    if (at < 0 || next === undefined) return;
    e.preventDefault();
    all[(next + all.length) % all.length]?.focus();
  };
  return (
    <div className="sticky top-13 z-20 -mx-4 border-b border-line bg-bg px-4 sm:-mx-6 sm:px-6 md:static md:mx-0 md:px-0">
      <div className="-mb-px flex gap-1 overflow-x-auto" role="tablist" aria-label={t("appInfo.sections")} onKeyDown={onKeyDown}>
        {TABS.map((name) => (
          <button
            key={name}
            id={`appinfo-tab-${name}`}
            type="button"
            role="tab"
            aria-selected={tab === name}
            aria-controls="appinfo-panel"
            tabIndex={tab === name ? 0 : -1}
            onClick={() => tab !== name && onChange(name)}
            className={cx(
              "flex h-11 shrink-0 items-center gap-1.5 border-b-2 px-3 text-[14px] -outline-offset-2",
              tab === name ? "border-ink font-medium text-ink" : "border-transparent text-muted hover:text-ink",
            )}
          >
            {t(`appInfo.tab.${name}`)}
            {live[name] && (
              <>
                {" "}
                <span className="size-1.5 rounded-full bg-signal" aria-hidden />
                <span className="sr-only">({t("appInfo.showingNow")})</span>
              </>
            )}
          </button>
        ))}
      </div>
    </div>
  );
}
