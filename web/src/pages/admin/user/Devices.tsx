import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { relative } from "@/lib/format";
import { DataTable, Empty, Panel } from "@/ui";
import { Status } from "../../status";
import { ActionButton } from "../common";

export function Devices({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "devices"];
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
          { key: "seen", header: t("devices.lastSeen"), cell: (d) => (d.last_seen_at ? relative(d.last_seen_at) : t("devices.never")) },
          { key: "s", header: t("common.status"), cell: (d) => <Status value={d.status} /> },
          {
            key: "x",
            header: <span className="sr-only">{t("common.actions")}</span>,
            cell: (d) =>
              d.status === "active" &&
              can("devices:revoke") && (
                <ActionButton size="sm" variant="danger" label={t("admin.revoke")} title={t("admin.revokeDevice", { name: d.name })} body={t("devices.removeBody")}
                  action={() => unwrap(api.POST("/api/v1/admin/devices/{deviceID}/revoke", { params: { path: { deviceID: d.id } } }))} invalidate={[key]} />
              ),
          },
        ]}
        empty={<Empty title={t("devices.none")} />}
      />
    </Panel>
  );
}
