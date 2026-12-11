import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { money, num, relative } from "@/lib/format";
import { Button, DataTable, Empty, PageHeader, Panel, Stat, StatRow } from "@/ui";
import { Status } from "../status";
import { regionName } from "../app/ConfigFlow";
import { auditLabel } from "./Audit";

export default function Overview() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const navigate = useNavigate();
  const nodes = useQuery({
    queryKey: ["admin", "nodes"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes")).then((r) => r.data),
    enabled: can("nodes:read"),
    refetchInterval: 30_000,
  });
  const review = useQuery({
    queryKey: ["admin", "payments", "review"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/payments", { params: { query: { status: "review", limit: 100 } } })).then((r) => r.data),
    enabled: can("payments:read"),
  });
  const audit = useQuery({
    queryKey: ["admin", "audit", "recent"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/audit-logs", { params: { query: { limit: 8 } } })).then((r) => r.data),
    enabled: can("audit:read"),
  });
  const n = nodes.data ?? [];
  const healthy = n.filter((x) => x.health === "healthy" && x.admin_state === "enabled").length;
  const unhealthy = n.filter((x) => x.health === "unhealthy");
  const peers = n.reduce((s, x) => s + (x.latest_heartbeat?.active_peers ?? 0), 0);
  const capacity = n.filter((x) => x.admin_state === "enabled").reduce((s, x) => s + x.max_peers, 0);

  return (
    <>
      <PageHeader title={t("admin.overview")} description={t("admin.overviewLead")} />
      {can("nodes:read") && (
        <StatRow>
          <Stat label={t("admin.nodesServing")} value={`${num(healthy)} / ${num(n.length)}`} sub={t("admin.healthyEnabled")} />
          <Stat label={t("admin.nodesUnhealthy")} value={num(unhealthy.length)} tone={unhealthy.length ? "danger" : undefined} />
          <Stat label={t("admin.activePeers")} value={num(peers)} sub={capacity ? t("admin.ofCapacity", { n: num(capacity) }) : undefined} />
          <Stat label={t("admin.paymentsReview")} value={can("payments:read") ? num(review.data?.length ?? 0) : "—"} tone={review.data?.length ? "warn" : undefined} />
        </StatRow>
      )}

      {unhealthy.length > 0 && (
        <Panel title={t("admin.needsAttention")} className="mt-5" flush>
          <DataTable
            rows={unhealthy}
            rowKey={(x) => x.id}
            onRowClick={(x) => void navigate({ to: "/admin/nodes/$nodeId", params: { nodeId: x.id } })}
            columns={[
              { key: "name", header: t("admin.node"), primary: true, cell: (x) => <span className="font-medium">{x.name}</span> },
              { key: "where", header: t("servers.region"), cell: (x) => `${regionName(x.country_code)} · ${x.city}` },
              { key: "why", header: t("admin.why"), cell: (x) => (x.health_reason ? t(`admin.healthReason.${x.health_reason}`) : "—") },
              { key: "since", header: t("admin.since"), cell: (x) => relative(x.health_changed_at) },
            ]}
          />
        </Panel>
      )}

      <div className="mt-5 grid gap-5 lg:grid-cols-2">
        {can("payments:read") && (
          <Panel
            title={t("admin.paymentsReview")}
            flush
            actions={
              <Link to="/admin/payments">
                <Button size="sm" variant="ghost">
                  {t("common.manage")}
                </Button>
              </Link>
            }
          >
            <DataTable
              rows={review.data?.slice(0, 6)}
              loading={review.isLoading}
              error={review.error}
              onRetry={() => void review.refetch()}
              rowKey={(p) => p.id}
              columns={[
                { key: "amt", header: t("billing.amount"), primary: true, cell: (p) => <span className="num">{money(p.amount_minor, p.currency)}</span> },
                { key: "prov", header: t("admin.provider"), cell: (p) => p.provider },
                { key: "when", header: t("common.date"), cell: (p) => relative(p.created_at) },
              ]}
              empty={<Empty title={t("admin.nothingToReview")} />}
            />
          </Panel>
        )}
        {can("audit:read") && (
          <Panel
            title={t("admin.recentActivity")}
            flush
            actions={
              <Link to="/admin/audit">
                <Button size="sm" variant="ghost">
                  {t("nav.audit")}
                </Button>
              </Link>
            }
          >
            <ul className="divide-y divide-line">
              {audit.data?.map((e) => (
                <li key={e.id} className="flex items-baseline justify-between gap-3 px-4 py-2.5 text-sm">
                  <span className="min-w-0 truncate">{auditLabel(t, e.action)}</span>
                  <span className="shrink-0 text-[12.5px] text-muted">{relative(e.occurred_at)}</span>
                </li>
              ))}
            </ul>
          </Panel>
        )}
      </div>
      {can("nodes:read") && n.length > 0 && (
        <Panel title={t("nav.nodes")} className="mt-5" flush>
          <DataTable
            rows={n}
            rowKey={(x) => x.id}
            onRowClick={(x) => void navigate({ to: "/admin/nodes/$nodeId", params: { nodeId: x.id } })}
            columns={[
              { key: "name", header: t("admin.node"), primary: true, cell: (x) => <span className="font-medium">{x.name}</span> },
              { key: "where", header: t("servers.region"), cell: (x) => `${regionName(x.country_code)} · ${x.city}` },
              { key: "h", header: t("admin.health"), cell: (x) => <Status value={x.health} /> },
              { key: "s", header: t("admin.state"), cell: (x) => <Status value={x.admin_state} /> },
              { key: "p", header: t("admin.peers"), numeric: true, cell: (x) => `${num(x.latest_heartbeat?.active_peers ?? 0)} / ${num(x.max_peers)}` },
            ]}
          />
        </Panel>
      )}
    </>
  );
}
