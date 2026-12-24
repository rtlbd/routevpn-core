import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { num, relative } from "@/lib/format";
import { Button, ErrorNote, PageHeader, Panel, Stat, StatRow } from "@/ui";
import { useWalletSummary } from "../wallet/adminData";
import { auditLabel } from "./Audit";
import { buildAttention, type AttentionSource } from "./overview/attention";
import { AttentionPanel, SkeletonRows } from "./overview/AttentionPanel";
import { SystemPanel } from "./overview/SystemPanel";

/** Payments in review fetched for the overview; a full page means "at least this many". */
const REVIEW_LIMIT = 100;

export default function Overview() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const nodes = useQuery({
    queryKey: ["admin", "nodes"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/nodes")).then((r) => r.data),
    enabled: can("nodes:read"),
    refetchInterval: 30_000,
  });
  // Not ["admin", "payments", "review"]: the payments page keeps an infinite query under that key.
  const review = useQuery({
    queryKey: ["admin", "payments", { status: "review", limit: REVIEW_LIMIT }],
    queryFn: () => unwrap(api.GET("/api/v1/admin/payments", { params: { query: { status: "review", limit: REVIEW_LIMIT } } })).then((r) => r.data),
    enabled: can("payments:read"),
  });
  const topups = useWalletSummary(can("payments:read"));
  const audit = useQuery({
    queryKey: ["admin", "audit", "recent"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/audit-logs", { params: { query: { limit: 8 } } })).then((r) => r.data),
    enabled: can("audit:read"),
  });

  const n = nodes.data ?? [];
  const healthy = n.filter((x) => x.health === "healthy" && x.admin_state === "enabled").length;
  const unhealthy = n.filter((x) => x.health === "unhealthy").length;
  const peers = n.reduce((s, x) => s + (x.latest_heartbeat?.active_peers ?? 0), 0);
  const capacity = n.filter((x) => x.admin_state === "enabled").reduce((s, x) => s + x.max_peers, 0);
  const reviewCount = review.data ? (review.data.length >= REVIEW_LIMIT ? `${num(REVIEW_LIMIT)}+` : num(review.data.length)) : "—";

  const attention = buildAttention({
    nodes: { allowed: can("nodes:read"), error: nodes.error, data: nodes.data },
    payments: { allowed: can("payments:read"), error: review.error, data: review.data },
    topups: { allowed: can("payments:read"), error: topups.error, data: topups.data },
    paymentsPageSize: REVIEW_LIMIT,
  });
  const retry = (s: AttentionSource) => void (s === "nodes" ? nodes : s === "topups" ? topups : review).refetch();

  return (
    <>
      <PageHeader title={t("admin.overview")} description={t("admin.overviewLead")} />
      {can("nodes:read") && (
        <StatRow>
          <Stat label={t("admin.nodesServing")} value={nodes.data ? `${num(healthy)} / ${num(n.length)}` : "—"} sub={t("admin.healthyEnabled")} />
          <Stat label={t("admin.nodesUnhealthy")} value={nodes.data ? num(unhealthy) : "—"} tone={unhealthy ? "danger" : undefined} />
          <Stat label={t("admin.activePeers")} value={nodes.data ? num(peers) : "—"} sub={capacity ? t("admin.ofCapacity", { n: num(capacity) }) : undefined} />
          <Stat label={t("admin.paymentsReview")} value={can("payments:read") ? reviewCount : "—"} tone={review.data?.length ? "warn" : undefined} />
        </StatRow>
      )}

      <div className="mt-5 grid items-start gap-5 lg:grid-cols-2">
        <AttentionPanel attention={attention} onRetry={retry} />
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
            {audit.data ? (
              audit.data.length ? (
                <ul className="divide-y divide-line">
                  {audit.data.map((e) => (
                    <li key={e.id} className="flex items-baseline justify-between gap-3 px-4 py-2.5 text-sm">
                      <span className="min-w-0 truncate">{auditLabel(t, e.action)}</span>
                      <span className="shrink-0 text-[12.5px] text-muted">{relative(e.occurred_at)}</span>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="px-4 py-8 text-sm text-muted">{t("common.none")}</p>
              )
            ) : audit.error ? (
              <div className="flex flex-col items-start gap-3 px-4 py-4">
                <ErrorNote error={audit.error} className="w-full" />
                <Button size="sm" onClick={() => void audit.refetch()}>
                  {t("common.retry")}
                </Button>
              </div>
            ) : (
              <div aria-busy="true">
                <span className="sr-only" role="status">
                  {t("common.loading")}
                </span>
                <ul className="divide-y divide-line">
                  <SkeletonRows rows={3} />
                </ul>
              </div>
            )}
          </Panel>
        )}
        <SystemPanel />
      </div>
    </>
  );
}
