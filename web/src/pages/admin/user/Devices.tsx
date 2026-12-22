import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { relative } from "@/lib/format";
import { Button, DataTable, Empty, Panel } from "@/ui";
import { ConnectHistory } from "../../ConnectHistory";
import { LocationNote, Origin } from "../../location";
import { Status } from "../../status";
import { ActionButton } from "../common";

export function Devices({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "devices"];
  const [history, setHistory] = useState<Schemas["AdminDevice"] | null>(null);
  const list = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/devices", { params: { path: { userID: userId }, query: { status: "all" } } })).then((r) => r.data),
  });
  return (
    <Panel title={t("nav.devices")} flush>
      <DataTable
        rows={list.data}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(d) => d.id}
        columns={[
          { key: "name", header: t("devices.name"), primary: true, cell: (d) => <span className="font-medium">{d.name}</span> },
          { key: "p", header: t("devices.platform"), cell: (d) => t(`platform.${d.platform}`) },
          {
            key: "from",
            header: t("location.lastConnectFrom"),
            cell: (d) =>
              d.last_ip == null && d.last_country == null && d.last_city == null ? (
                <span className="text-muted">{t("location.noConnect")}</span>
              ) : (
                <Origin ip={d.last_ip} country={d.last_country} city={d.last_city} viaNode={d.last_via_node} at={d.last_location_at} />
              ),
          },
          { key: "seen", header: t("devices.lastSeen"), cell: (d) => (d.last_seen_at ? relative(d.last_seen_at) : t("devices.never")) },
          { key: "s", header: t("common.status"), cell: (d) => <Status value={d.status} /> },
          {
            key: "x",
            header: <span className="sr-only">{t("common.actions")}</span>,
            cell: (d) => (
              <div className="flex justify-end gap-2">
                <Button size="sm" variant="ghost" aria-label={t("location.historyTitle", { name: d.name })} onClick={() => setHistory(d)}>
                  {t("location.history")}
                </Button>
                {d.status === "active" && can("devices:revoke") && (
                  <ActionButton size="sm" variant="danger" label={t("admin.revoke")} title={t("admin.revokeDevice", { name: d.name })} body={t("devices.removeBody")}
                    action={() => unwrap(api.POST("/api/v1/admin/devices/{deviceID}/revoke", { params: { path: { deviceID: d.id } } }))} invalidate={[key]} />
                )}
              </div>
            ),
          },
        ]}
        empty={<Empty title={t("devices.none")} />}
        footer={<LocationNote />}
      />
      <ConnectHistory admin device={history} onClose={() => setHistory(null)} />
    </Panel>
  );
}
