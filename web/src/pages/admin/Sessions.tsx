import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime, relative, shortId } from "@/lib/format";
import { DataTable, Empty, Input, PageHeader, Panel, Select } from "@/ui";
import { Status } from "../status";
import { Filters } from "./common";
import { nodesQuery } from "./Nodes";

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
/** The API's maximum page (`GET /admin/vpn-sessions`, newest first). */
const LIMIT = 200;

type Session = Schemas["AdminVPNSession"];

/**
 * VPN sessions across the fleet, from the handshakes Agents report
 * (permission `peers:read`). The API returns the newest sessions only, so
 * the list is not sortable and no totals are derived from it.
 */
export default function Sessions() {
  const { t } = useTranslation();
  const [open, setOpen] = useState<"open" | "all">("open");
  const [node, setNode] = useState("");
  const [user, setUser] = useState("");
  const userId = UUID.test(user.trim()) ? user.trim() : undefined;
  const nodes = useQuery(nodesQuery());
  const sessions = useQuery({
    queryKey: ["admin", "vpn-sessions", { open, node, userId }],
    queryFn: () =>
      unwrap(
        api.GET("/api/v1/admin/vpn-sessions", {
          params: {
            query: {
              limit: LIMIT,
              ...(open === "open" ? { open: true } : {}),
              ...(node ? { node_id: node } : {}),
              ...(userId ? { user_id: userId } : {}),
            },
          },
        }),
      ).then((r) => r.data),
    refetchInterval: 30_000,
  });
  const nodeName = (id: string) => nodes.data?.find((n) => n.id === id)?.name ?? shortId(id);
  const full = sessions.data?.length === LIMIT;

  return (
    <>
      <PageHeader title={t("nav.sessions")} description={t("vpnSessions.lead")} />
      <Panel
        flush
        actions={
          <Filters>
            <Input
              value={user}
              onChange={(e) => setUser(e.target.value)}
              placeholder={t("peers.userId")}
              aria-label={t("peers.userId")}
              aria-invalid={user.trim() !== "" && !userId ? true : undefined}
              className="h-9 w-full font-mono text-[13px] sm:w-72"
            />
            <Select value={node} onChange={(e) => setNode(e.target.value)} className="h-9 w-auto" aria-label={t("nodes.node")}>
              <option value="">{t("peers.anyNode")}</option>
              {nodes.data?.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
            </Select>
            <Select value={open} onChange={(e) => setOpen(e.target.value as "open" | "all")} className="h-9 w-auto" aria-label={t("common.status")}>
              <option value="open">{t("vpnSessions.open")}</option>
              <option value="all">{t("vpnSessions.all")}</option>
            </Select>
          </Filters>
        }
      >
        <DataTable<Session>
          rows={sessions.data}
          loading={sessions.isLoading}
          error={sessions.error}
          onRetry={() => void sessions.refetch()}
          rowKey={(s) => s.id}
          columns={[
            {
              key: "user",
              header: t("admin.user"),
              primary: true,
              cell: (s) => (
                <span className="flex flex-col">
                  <Link
                    to="/admin/users/$userId"
                    params={{ userId: s.user_id }}
                    className="font-mono text-[13px] underline decoration-line-strong underline-offset-2 hover:decoration-ink"
                  >
                    {shortId(s.user_id)}
                  </Link>
                  <span className="text-[12px] font-normal text-muted">
                    {t("servers.device")} <span className="font-mono">{shortId(s.device_id)}</span>
                  </span>
                </span>
              ),
            },
            { key: "node", header: t("nodes.node"), cell: (s) => nodeName(s.node_id) },
            {
              key: "status",
              header: t("common.status"),
              cell: (s) => (
                <span className="flex flex-col items-end gap-0.5 md:items-start">
                  <Status value={s.status} />
                  {s.end_reason && <span className="text-[12px] text-muted">{t(`vpnSessions.endReason.${s.end_reason}`)}</span>}
                </span>
              ),
            },
            { key: "start", header: t("servers.started"), cell: (s) => dateTime(s.started_at) },
            { key: "hs", header: t("servers.lastHandshake"), cell: (s) => relative(s.last_handshake_at) },
            { key: "end", header: t("vpnSessions.ended"), desktopOnly: true, cell: (s) => (s.ended_at ? dateTime(s.ended_at) : "—") },
          ]}
          empty={<Empty title={t("vpnSessions.none")}>{open === "open" ? t("vpnSessions.noneOpen") : undefined}</Empty>}
          footer={full ? <p className="border-t border-line px-4 py-2.5 text-[13px] text-muted">{t("vpnSessions.newestOnly", { n: LIMIT })}</p> : undefined}
        />
      </Panel>
    </>
  );
}
