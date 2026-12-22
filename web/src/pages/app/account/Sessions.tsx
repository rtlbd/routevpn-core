import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { dateTime, relative } from "@/lib/format";
import { Badge, Button, DataTable, Panel } from "@/ui";
import { LocationNote, Origin } from "../../location";
import { describeAgent } from "./agent";

export function Sessions() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ["my-sessions"], queryFn: () => unwrap(api.GET("/api/v1/profile/sessions")).then((r) => r.data) });
  const revoke = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/api/v1/profile/sessions/{sessionID}", { params: { path: { sessionID: id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-sessions"] }),
  });
  return (
    <Panel title={t("account.sessions")} flush>
      <DataTable
        rows={list.data}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(s) => s.id}
        columns={[
          {
            key: "agent",
            header: t("account.browser"),
            primary: true,
            cell: (s) => (
              <span className="flex items-center gap-2">
                <span className="truncate">{describeAgent(s.user_agent)}</span>
                {s.current && <Badge tone="ok">{t("account.thisOne")}</Badge>}
              </span>
            ),
          },
          {
            key: "from",
            header: t("location.label"),
            cell: (s) => (
              <Origin
                ip={s.last_ip ?? s.ip}
                {...(s.last_location_at ? { country: s.last_country, city: s.last_city } : { country: s.country, city: s.city })}
              />
            ),
          },
          { key: "seen", header: t("account.lastActive"), cell: (s) => <span title={dateTime(s.last_seen_at)}>{relative(s.last_seen_at)}</span> },
          { key: "since", header: t("account.signedIn"), cell: (s) => dateTime(s.created_at) },
          {
            key: "x",
            header: <span className="sr-only">{t("common.actions")}</span>,
            cell: (s) =>
              !s.current && (
                <Button size="sm" variant="ghost" busy={revoke.isPending && revoke.variables === s.id} onClick={() => revoke.mutate(s.id)}>
                  {t("account.signOutSession")}
                </Button>
              ),
          },
        ]}
        footer={<LocationNote mine />}
      />
    </Panel>
  );
}
