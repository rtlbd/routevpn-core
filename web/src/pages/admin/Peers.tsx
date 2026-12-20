import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { relative, shortId } from "@/lib/format";
import { isUuid, PEER_SCOPES, PEER_STATUS_DEFAULT, PEER_USER_MAX, useDebouncedParam, validatePeersSearch } from "@/lib/search";
import { DataTable, Empty, Input, PageHeader, Panel, Select } from "@/ui";
import { Status } from "../status";
import { ActionButton, Filters } from "./common";
import { nodesQuery } from "./Nodes";

/** Why a peer was removed; a reason this dashboard does not know yet as its raw value. */
function useRevokeReason() {
  const { t, i18n } = useTranslation();
  return (reason: string): string => {
    const key = `peers.reason.${reason}`;
    return i18n.exists(key) ? t(key) : reason.replace(/_/g, " ");
  };
}

/**
 * Peers as a table: connection peers and fleet installations (ADR-0048),
 * told apart by the Scope column, after the node (or the user when the
 * table belongs to one node).
 */
export function PeerTable({
  rows,
  loading,
  error,
  onRetry,
  nodeName,
}: {
  rows: Schemas["AdminPeer"][] | undefined;
  loading: boolean;
  error?: unknown;
  onRetry?: () => void;
  nodeName?: (id: string) => string;
}) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const revokeReason = useRevokeReason();
  const scope = { key: "scope", header: t("peers.scope"), cell: (p: Schemas["AdminPeer"]) => <span className="text-[13px]">{t(`peers.scopeValue.${p.scope}`)}</span> };
  return (
    <DataTable
      rows={rows}
      loading={loading}
      error={error}
      onRetry={onRetry}
      rowKey={(p) => p.id}
      columns={[
        {
          key: "a",
          header: t("peers.address"),
          primary: true,
          cell: (p) => (
            <span className="flex flex-col">
              <span className="font-mono text-[13px]">{p.address}</span>
              {p.address_v6 && <span className="font-mono text-[12px] text-muted">{p.address_v6}</span>}
            </span>
          ),
        },
        {
          key: "u",
          header: t("admin.user"),
          cell: (p) => (
            <Link to="/admin/users/$userId" params={{ userId: p.user_id }} className="font-mono text-[12.5px] underline decoration-line-strong underline-offset-2 hover:decoration-ink">
              {p.user_id.slice(0, 8)}
            </Link>
          ),
        },
        ...(nodeName ? [{ key: "n", header: t("nodes.node"), cell: (p: Schemas["AdminPeer"]) => nodeName(p.node_id) }] : []),
        scope,
        {
          key: "s",
          header: t("common.status"),
          cell: (p) => (
            <span className="flex flex-col items-start gap-0.5">
              <Status value={p.status} />
              {p.revoke_reason && <span className="text-[12px] text-muted">{revokeReason(p.revoke_reason)}</span>}
              {p.last_error && <span className="text-[12px] text-danger">{p.last_error}</span>}
            </span>
          ),
        },
        { key: "sync", header: t("peers.sync"), desktopOnly: true, cell: (p) => (p.applied_generation >= p.generation ? t("peers.inSync") : t("peers.behind", { n: p.generation - p.applied_generation })) },
        { key: "c", header: t("peers.since"), desktopOnly: true, cell: (p) => relative(p.activated_at ?? p.created_at) },
        {
          key: "x",
          header: <span className="sr-only">{t("common.actions")}</span>,
          cell: (p) =>
            (p.status === "active" || p.status === "provisioning" || p.status === "failed") &&
            can("peers:revoke") && (
              <ActionButton size="sm" variant="danger" label={t("admin.revoke")} title={t("peers.revoke")} body={p.scope === "fleet" ? t("peers.revokeFleetBody") : t("peers.revokeBody")}
                action={() => unwrap(api.POST("/api/v1/admin/peers/{peerID}/revoke", { params: { path: { peerID: p.id } } }))}
                invalidate={[["admin", "peers"]]} />
            ),
        },
      ]}
      empty={<Empty title={t("peers.none")} />}
    />
  );
}

const route = getRouteApi("/authed/admin/peers");

export default function Peers() {
  const { t } = useTranslation();
  const search = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validatePeersSearch({ ...prev, ...patch }), replace: true });
  const status = search.status ?? PEER_STATUS_DEFAULT;
  const node = search.node ?? "";
  const scope = search.scope ?? "";
  const [user, setUser] = useDebouncedParam(search.user ?? "", (v) => update({ user: v }), PEER_USER_MAX);
  const userId = search.user && isUuid(search.user) ? search.user.toLowerCase() : undefined;
  const nodes = useQuery(nodesQuery());
  const peers = useQuery({
    queryKey: ["admin", "peers", { status, node, userId, scope }],
    queryFn: () =>
      unwrap(
        api.GET("/api/v1/admin/peers", {
          params: { query: { status, limit: 200, ...(node ? { node_id: node } : {}), ...(userId ? { user_id: userId } : {}), ...(search.scope ? { scope: search.scope } : {}) } },
        }),
      ).then((r) => r.data),
    refetchInterval: 30_000,
  });
  const nodeName = (id: string) => nodes.data?.find((n) => n.id === id)?.name ?? id.slice(0, 8);
  return (
    <>
      <PageHeader title={t("nav.peers")} description={t("peers.lead")} />
      <Panel
        flush
        actions={
          <Filters>
            <Input value={user} onChange={(e) => setUser(e.target.value)} maxLength={PEER_USER_MAX} placeholder={t("peers.userId")} aria-label={t("peers.userId")} className="h-9 w-full font-mono text-[13px] sm:w-72" />
            <Select value={node} onChange={(e) => update({ node: e.target.value })} className="h-9 w-auto" aria-label={t("nodes.node")}>
              <option value="">{t("peers.anyNode")}</option>
              {nodes.data?.map((n) => <option key={n.id} value={n.id}>{n.name}</option>)}
              {node && nodes.data && !nodes.data.some((n) => n.id === node) && <option value={node}>{shortId(node)}</option>}
            </Select>
            <Select value={status} onChange={(e) => update({ status: e.target.value })} className="h-9 w-auto" aria-label={t("common.status")}>
              <option value="live">{t("peers.live")}</option>
              <option value="all">{t("peers.all")}</option>
            </Select>
            <Select value={scope} onChange={(e) => update({ scope: e.target.value })} className="h-9 w-auto" aria-label={t("peers.scope")}>
              <option value="">{t("peers.anyScope")}</option>
              {PEER_SCOPES.map((s) => <option key={s} value={s}>{t(`peers.scopeValue.${s}`)}</option>)}
            </Select>
          </Filters>
        }
      >
        <PeerTable rows={peers.data} loading={peers.isLoading} error={peers.error} onRetry={() => void peers.refetch()} nodeName={nodeName} />
      </Panel>
    </>
  );
}
