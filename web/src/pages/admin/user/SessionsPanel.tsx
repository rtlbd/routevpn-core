import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, relative } from "@/lib/format";
import { DataTable, Empty, Panel } from "@/ui";
import { describeAgent } from "../../app/account/agent";
import { LocationNote, Origin, staleLocation } from "../../location";
import { ActionButton } from "../common";

export function SessionsPanel({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "sessions"];
  const list = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/sessions", { params: { path: { userID: userId } } })).then((r) => r.data) });
  return (
    <Panel
      title={t("account.sessions")}
      flush
      actions={
        can("sessions:revoke") &&
        !!list.data?.length && (
          <ActionButton size="sm" variant="danger" label={t("admin.signOutAll")} title={t("admin.signOutAll")} body={t("admin.signOutAllBody")}
            action={() => unwrap(api.DELETE("/api/v1/admin/users/{userID}/sessions", { params: { path: { userID: userId } } }))} invalidate={[key]} />
        )
      }
    >
      <DataTable
        rows={list.data}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(s) => s.id}
        columns={[
          { key: "a", header: t("account.browser"), primary: true, cell: (s) => describeAgent(s.user_agent) },
          { key: "signin", header: t("location.signedInFrom"), cell: (s) => <Origin ip={s.ip} country={s.country} city={s.city} /> },
          { key: "latest", header: t("location.latest"), cell: (s) => <Latest s={s} /> },
          { key: "seen", header: t("account.lastActive"), cell: (s) => relative(s.last_seen_at) },
          { key: "exp", header: t("admin.expires"), cell: (s) => date(s.expires_at) },
        ]}
        empty={<Empty title={t("admin.noSessions")} />}
        footer={<LocationNote />}
      />
    </Panel>
  );
}

/** The session's latest address and place, when it differs from the sign-in. */
function Latest({ s }: { s: Schemas["Session"] }) {
  const { t } = useTranslation();
  if (s.last_ip == null && s.last_country == null && s.last_city == null) return <span className="text-muted">—</span>;
  if (s.last_ip === s.ip && s.last_country === s.country && s.last_city === s.city) return <span className="text-muted">{t("location.sameAsSignIn")}</span>;
  return (
    <Origin ip={s.last_ip} country={s.last_country} city={s.last_city} at={s.last_location_at} stale={staleLocation(s.last_seen_at, s.last_location_at)} />
  );
}
