import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime, regionName, shortId } from "@/lib/format";
import { useCursorPages } from "@/lib/paging";
import { DataTable, Dialog, Empty, LoadMore, type Column } from "@/ui";
import { LocationNote, Origin } from "./location";

type Row = Schemas["DeviceConnection"] & Partial<Pick<Schemas["AdminDeviceConnection"], "node_id" | "node_name">>;
type Page = { data: Row[]; meta?: Schemas["Meta"] };

const PAGE = 25;

/**
 * A device's successful connects (ADR-0049), newest first, for staff
 * (`admin`, with the node that answered) or for the device's owner.
 */
export function ConnectHistory({ device, admin, onClose }: { device: { id: string; name: string } | null; admin?: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const id = device?.id ?? "";
  const list = useCursorPages<Row>(
    admin ? ["admin", "device", id, "connections"] : ["device-connections", id],
    (cursor): Promise<Page> => {
      const params = { params: { path: { deviceID: id }, query: { cursor, limit: PAGE } } };
      return admin ? unwrap(api.GET("/api/v1/admin/devices/{deviceID}/connections", params)) : unwrap(api.GET("/api/v1/devices/{deviceID}/connections", params));
    },
    !!device,
  );

  const region = (code: string | null): ReactNode => {
    if (!code) return null;
    return admin ? <span className="font-mono text-[13px]">{code}</span> : regionName(code.slice(0, 2));
  };
  const asked = (c: Row): ReactNode => region(c.requested_region) ?? t("connect.auto");
  const server = (c: Row): ReactNode => {
    if (!c.region_code) return <span className="text-muted">—</span>;
    if (admin) return region(c.region_code);
    return (
      <>
        <span>{regionName(c.region_code.slice(0, 2))}</span>{" "}
        <span className="font-mono text-[12px] text-muted">{c.region_code}</span>
      </>
    );
  };
  const node = (c: Row): ReactNode =>
    c.node_id ? (
      <Link
        to="/admin/nodes/$nodeId"
        params={{ nodeId: c.node_id }}
        className={`whitespace-nowrap underline decoration-line-strong underline-offset-2 hover:decoration-ink ${c.node_name ? "" : "font-mono text-[12.5px]"}`}
      >
        {c.node_name ?? shortId(c.node_id)}
      </Link>
    ) : (
      <span className="text-muted">{t("location.nodeGone")}</span>
    );
  const ip = (c: Row): ReactNode =>
    c.client_ip ? (
      <span className="font-mono text-[12.5px]" translate="no">
        {c.client_ip}
      </span>
    ) : (
      "—"
    );

  const columns: Column<Row>[] = [
    { key: "when", header: t("location.time"), primary: true, className: "num whitespace-nowrap", cell: (c) => dateTime(c.connected_at) },
    { key: "ip", header: t("account.ip"), cell: ip },
    { key: "from", header: t("location.label"), cell: (c) => <Origin viaNode={c.via_node} country={c.country} city={c.city} showIp={false} /> },
    { key: "asked", header: t("location.requested"), cell: asked },
    { key: "server", header: t("devices.server"), cell: server },
    ...(admin
      ? [
          { key: "node", header: t("admin.node"), cell: node },
          { key: "scope", header: t("peers.scope"), desktopOnly: true, cell: (c: Row) => t(`peers.scopeValue.${c.scope}`) },
        ]
      : []),
  ];

  const card = (c: Row) => (
    <div className="flex flex-col gap-0.5">
      <span className="num font-medium">{dateTime(c.connected_at)}</span>
      <Origin viaNode={c.via_node} country={c.country} city={c.city} showIp={false} />
      <span className="text-[13px] text-muted">
        {c.client_ip ? <span className="font-mono" translate="no">{c.client_ip}</span> : "—"}
        {" · "}
        {server(c)}
        {admin && (
          <>
            {" · "}
            {node(c)}
          </>
        )}
      </span>
      <span className="text-[12.5px] text-muted">
        {t("location.requested")}: {asked(c)}
      </span>
    </div>
  );

  return (
    <Dialog
      wide
      open={!!device}
      onOpenChange={(o) => !o && onClose()}
      title={t("location.historyTitle", { name: device?.name ?? "" })}
      description={admin ? t("location.historyLeadStaff") : t("location.historyLeadMine")}
    >
      <div className="-m-4">
        <DataTable
          rows={list.rows}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(c) => String(c.id)}
          columns={columns}
          card={card}
          empty={<Empty title={t("location.historyNone")}>{admin ? t("location.historyNoneStaff") : t("location.historyNoneMine")}</Empty>}
          footer={
            <>
              <LocationNote mine={!admin} />
              <LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />
            </>
          }
        />
      </div>
    </Dialog>
  );
}
