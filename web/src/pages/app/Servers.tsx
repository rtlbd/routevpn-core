import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { dateTime, regionName, relative } from "@/lib/format";
import { Badge, Button, Copy, DataTable, Empty, PageHeader, Panel, useToast } from "@/ui";
import { VpnOrigin, VpnOriginNote } from "../location";
import { Status } from "../status";

export default function Servers() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => unwrap(api.GET("/api/v1/vpn/servers")).then((r) => r.data) });
  const conns = useQuery({ queryKey: ["connections"], queryFn: () => unwrap(api.GET("/api/v1/vpn/connections")).then((r) => r.data) });
  const sessions = useQuery({
    queryKey: ["vpn-sessions"],
    queryFn: () => unwrap(api.GET("/api/v1/vpn/sessions")).then((r) => r.data),
    refetchInterval: 30_000,
  });
  const devices = useQuery({ queryKey: ["devices", true], queryFn: () => unwrap(api.GET("/api/v1/devices")).then((r) => r.data) });
  const deviceName = (id: string) => devices.data?.find((d) => d.id === id)?.name ?? id.slice(0, 8);

  const disconnect = useMutation({
    mutationFn: (deviceId: string) => unwrap(api.POST("/api/v1/vpn/disconnect", { body: { device_id: deviceId } })),
    onSuccess: () => {
      toast(t("servers.disconnected"));
      void qc.invalidateQueries({ queryKey: ["connections"] });
      void qc.invalidateQueries({ queryKey: ["vpn-sessions"] });
    },
    onError: () => toast(t("errors.internal_error"), "danger"),
  });

  const live = conns.data?.filter((c) => c.status !== "revoked");
  const loadTone = { low: "ok", medium: "warn", high: "danger" } as const;

  return (
    <>
      <PageHeader title={t("nav.servers")} description={t("servers.lead")} />
      <div className="grid gap-5">
        <Panel title={t("servers.connections")} flush>
          <DataTable
            rows={live}
            loading={conns.isLoading}
            error={conns.error}
            onRetry={() => void conns.refetch()}
            rowKey={(c) => c.id}
            columns={[
              { key: "device", header: t("servers.device"), primary: true, cell: (c) => <span className="font-medium">{deviceName(c.device_id)}</span> },
              {
                key: "server",
                header: t("servers.server"),
                cell: (c) => (c.server ? `${regionName(c.server.country_code)} · ${c.server.city}` : "—"),
              },
              {
                key: "addr",
                header: t("servers.address"),
                cell: (c) => (
                  <span className="flex flex-col items-end gap-0.5 md:items-start">
                    <Copy value={c.address} />
                    {c.address_v6 && <Copy value={c.address_v6} className="text-muted" />}
                  </span>
                ),
              },
              { key: "status", header: t("common.status"), cell: (c) => <Status value={c.status} /> },
              {
                key: "act",
                header: <span className="sr-only">{t("common.actions")}</span>,
                cell: (c) =>
                  c.status === "active" && (
                    <Button size="sm" variant="ghost" busy={disconnect.isPending && disconnect.variables === c.device_id} onClick={() => disconnect.mutate(c.device_id)}>
                      {t("servers.disconnect")}
                    </Button>
                  ),
              },
            ]}
            empty={<Empty title={t("servers.noConnections")}>{t("servers.noConnectionsBody")}</Empty>}
          />
        </Panel>

        <Panel title={t("servers.regions")} flush>
          <DataTable
            rows={servers.data}
            loading={servers.isLoading}
            error={servers.error}
            onRetry={() => void servers.refetch()}
            rowKey={(s) => s.region_code}
            columns={[
              {
                key: "region",
                header: t("servers.region"),
                primary: true,
                cell: (s) => (
                  <span className="inline-flex items-baseline gap-2">
                    <span className="font-medium">{regionName(s.country_code)}</span>
                    <span className="font-mono text-[12px] text-muted">{s.region_code}</span>
                  </span>
                ),
              },
              { key: "cities", header: t("servers.cities"), cell: (s) => s.cities.join(", ") },
              { key: "load", header: t("servers.load"), cell: (s) => <Badge tone={loadTone[s.load]}>{t(`servers.load_${s.load}`)}</Badge> },
              {
                key: "allowed",
                header: t("servers.inPlan"),
                cell: (s) => (s.allowed ? t("common.yes") : <span className="text-muted">{t("servers.notInPlan")}</span>),
              },
            ]}
          />
        </Panel>

        <Panel title={t("servers.sessions")} flush>
          <DataTable
            rows={sessions.data}
            loading={sessions.isLoading}
            error={sessions.error}
            onRetry={() => void sessions.refetch()}
            rowKey={(s) => s.id}
            columns={[
              { key: "device", header: t("servers.device"), primary: true, cell: (s) => deviceName(s.device_id) },
              { key: "from", header: t("location.from"), cell: (s) => <VpnOrigin ip={s.ip} country={s.country} firstIp={s.first_ip} firstCountry={s.first_country} /> },
              { key: "start", header: t("servers.started"), cell: (s) => dateTime(s.started_at) },
              { key: "hs", header: t("servers.lastHandshake"), cell: (s) => relative(s.last_handshake_at) },
              { key: "status", header: t("common.status"), cell: (s) => <Status value={s.status} /> },
            ]}
            empty={<Empty title={t("servers.noSessions")} />}
            footer={<VpnOriginNote />}
          />
        </Panel>
      </div>
    </>
  );
}
