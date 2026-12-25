import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, relative, shortId } from "@/lib/format";
import { EMAIL_MAX, SESSION_STATUS_DEFAULT, useDebouncedParam, validateSessionsSearch } from "@/lib/search";
import { cx, DataTable, Empty, Input, PageHeader, Panel, Select } from "@/ui";
import { ownerLabel } from "../cards/manager/shared";
import { VpnOrigin, VpnOriginNote } from "../location";
import { Status } from "../status";
import { Filters } from "./common";
import { nodesQuery } from "./Nodes";

/** The API's maximum page (`GET /admin/vpn-sessions`, newest first). */
const LIMIT = 200;

type Session = Schemas["AdminVPNSession"];

const route = getRouteApi("/authed/admin/sessions");

/**
 * VPN sessions across the fleet, from the handshakes Agents report
 * (permission `peers:read`). The API returns the newest sessions only, so
 * the list is not sortable and no totals are derived from it. Searching by
 * email needs `users:read`; without it a row names its account by ID.
 */
export default function Sessions() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const canSearch = can("users:read");
  const search = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validateSessionsSearch({ ...prev, ...patch }), replace: true });
  const open = search.status ?? SESSION_STATUS_DEFAULT;
  const node = search.node ?? "";
  const [q, setQ] = useDebouncedParam(search.q ?? "", (v) => update({ q: v }), EMAIL_MAX);
  const email = canSearch ? (search.q ?? "").toLowerCase() : "";
  const nodes = useQuery(nodesQuery());
  const sessions = useQuery({
    queryKey: ["admin", "vpn-sessions", { open, node, email }],
    queryFn: () =>
      unwrap(
        api.GET("/api/v1/admin/vpn-sessions", {
          params: {
            query: {
              limit: LIMIT,
              ...(open === "open" ? { open: true } : {}),
              ...(node ? { node_id: node } : {}),
              ...(email ? { email } : {}),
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
            {canSearch && (
              <div className="w-full sm:w-72">
                <Input type="search" value={q} onChange={(e) => setQ(e.target.value)} maxLength={EMAIL_MAX} placeholder={t("customers.search")} aria-label={t("customers.search")} className="h-9" />
              </div>
            )}
            <div className="w-full sm:w-40">
              <Select value={node} onChange={(e) => update({ node: e.target.value })} className="h-9" aria-label={t("nodes.node")}>
                <option value="">{t("peers.anyNode")}</option>
                {nodes.data?.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name}
                  </option>
                ))}
                {node && nodes.data && !nodes.data.some((n) => n.id === node) && <option value={node}>{shortId(node)}</option>}
              </Select>
            </div>
            <div className="w-full sm:w-52">
              <Select value={open} onChange={(e) => update({ status: e.target.value })} className="h-9" aria-label={t("common.status")}>
                <option value="open">{t("vpnSessions.open")}</option>
                <option value="all">{t("vpnSessions.all")}</option>
              </Select>
            </div>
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
              cell: (s) => <Account s={s} />,
            },
            { key: "from", header: t("location.from"), cell: (s) => <VpnOrigin ip={s.ip} country={s.country} firstIp={s.first_ip} firstCountry={s.first_country} /> },
            { key: "node", header: t("nodes.node"), className: "whitespace-nowrap", cell: (s) => nodeName(s.node_id) },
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
            { key: "start", header: t("servers.started"), className: "whitespace-nowrap", cell: (s) => dateTime(s.started_at) },
            { key: "hs", header: t("servers.lastHandshake"), cell: (s) => relative(s.last_handshake_at) },
            ...(open === "all"
              ? [{ key: "end", header: t("vpnSessions.ended"), desktopOnly: true, className: "whitespace-nowrap", cell: (s: Session) => (s.ended_at ? dateTime(s.ended_at) : "—") }]
              : []),
          ]}
          empty={<Empty title={t("vpnSessions.none")}>{open === "open" ? t("vpnSessions.noneOpen") : undefined}</Empty>}
          footer={
            <>
              {full && <p className="border-t border-line px-4 py-2.5 text-[13px] text-muted">{t("vpnSessions.newestOnly", { n: LIMIT })}</p>}
              <VpnOriginNote />
            </>
          }
        />
      </Panel>
    </>
  );
}

/** The account (its short ID when the API leaves the email out) and the device. */
function Account({ s }: { s: Session }) {
  const { t } = useTranslation();
  const label = ownerLabel({ id: s.user_id, kind: s.user_kind, email: s.user_email }, t);
  return (
    <span className="flex flex-col md:max-w-72">
      <Link to="/admin/users/$userId" params={{ userId: s.user_id }} className={cx("break-words hover:underline", label ? "font-medium" : "font-mono text-[13px]")}>
        {label || shortId(s.user_id)}
      </Link>
      <span className="text-[12.5px] text-muted">
        {s.device_name ?? (
          <>
            {t("servers.device")} <span className="font-mono">{shortId(s.device_id)}</span>
          </>
        )}
      </span>
    </span>
  );
}
