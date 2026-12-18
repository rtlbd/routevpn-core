import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { useAuth } from "@/auth/session";
import { systemIssues } from "@/lib/system";
import { APP_VERSION, releasesDiffer } from "@/lib/version";
import { Badge, Button, DefList, ErrorNote, Panel } from "@/ui";
import { retryable, useSystemOverview } from "../systemData";
import { SkeletonRows } from "./AttentionPanel";

/** The admin overview's System panel: whether the Core needs attention and its version (system:read only). */
export function SystemPanel() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const allowed = can("system:read");
  const q = useSystemOverview(allowed);
  if (!allowed) return null;
  const s = q.data;
  const mono = "num font-mono text-[13px]";
  const issues = s ? systemIssues(s) : [];
  return (
    <Panel
      title={t("system.title")}
      flush={!s}
      actions={
        <Link to="/admin/system">
          <Button size="sm" variant="ghost">
            {t("system.open")}
          </Button>
        </Link>
      }
    >
      {s ? (
        <DefList
          items={[
            [
              t("common.status"),
              issues.length ? <Badge tone="warn">{t("system.issuesCount", { count: issues.length })}</Badge> : <Badge tone="ok">{t("system.ok")}</Badge>,
            ],
            [
              t("system.core"),
              <span className="flex flex-wrap items-center gap-x-2">
                <span className={mono}>{s.build.version}</span>
                {s.build.commit && (
                  <span className="font-mono text-[12.5px] text-muted" title={s.build.commit}>
                    {s.build.commit.slice(0, 7)}
                  </span>
                )}
              </span>,
            ],
            [
              t("system.dashboard"),
              <span className="flex flex-wrap items-center gap-2">
                <span className={mono}>{APP_VERSION}</span>
                {releasesDiffer(APP_VERSION, s.build.version) && <Badge tone="warn">{t("system.differs")}</Badge>}
              </span>,
            ],
          ]}
        />
      ) : q.error ? (
        <div className="flex flex-col items-start gap-3 px-4 py-4">
          <ErrorNote error={q.error} className="w-full" />
          {retryable(q.error) && (
            <Button size="sm" onClick={() => void q.refetch()}>
              {t("common.retry")}
            </Button>
          )}
        </div>
      ) : (
        <div aria-busy="true">
          <span className="sr-only" role="status">
            {t("common.loading")}
          </span>
          <ul className="divide-y divide-line">
            <SkeletonRows rows={2} />
          </ul>
        </div>
      )}
    </Panel>
  );
}
