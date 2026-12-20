import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { AlertTriangle } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime, num, relative } from "@/lib/format";
import { poolFree, poolHigh } from "@/lib/nodefleet";
import { Badge, Button, DataTable, DefList, Empty, ErrorNote, Panel, type Tone } from "@/ui";

type Fleet = Schemas["FleetOverview"];

/**
 * The fleet overview (ADR-0048 Phase 3). It changes slowly and its coverage
 * counts come from the worker's snapshot (every minute), so it is read once
 * a minute and not again on focus. Not under ["admin", "vpn-settings"]: a
 * settings save must not read it again.
 */
export const vpnFleetQuery = {
  queryKey: ["admin", "vpn-fleet"],
  queryFn: () => unwrap(api.GET("/api/v1/admin/vpn/fleet")).then((r) => r.data),
  refetchInterval: 60_000,
  staleTime: 60_000,
  refetchOnWindowFocus: false,
};

const MODE_TONE: Record<Fleet["mode"], Tone> = { off: "neutral", staff: "info", all: "ok" };

/** A placeholder for the metric name inside a translated sentence. */
const SLOT = "\uE000";

/** A past moment as relative text, with the full date as its title. */
function When({ iso, children }: { iso: string; children: ReactNode }) {
  return (
    <time dateTime={iso} title={dateTime(iso)}>
      {children}
    </time>
  );
}

/**
 * The fleet panels of the VPN settings page: the fleet's mode, eligible
 * nodes, installations and health counts, and its address pools. The
 * figures are the API's; nothing is computed from partial lists.
 */
export function VpnFleet() {
  const { t } = useTranslation();
  const q = useQuery(vpnFleetQuery);
  const d = q.data;
  // The coverage counts' snapshot time when there is one, else when the answer was read.
  const counted = d ? (d.coverage_measured_at ?? (q.dataUpdatedAt ? new Date(q.dataUpdatedAt).toISOString() : null)) : null;
  return (
    <div className="mt-5 grid gap-5 lg:grid-cols-2 lg:items-start">
      <Panel
        title={t("fleet.title")}
        actions={
          counted && (
            <span className="text-[12.5px] text-muted">
              <When iso={counted}>{t("fleet.counted", { when: relative(counted) })}</When>
            </span>
          )
        }
      >
        <p className="mb-3 text-[13px] text-muted">{t("fleet.lead")}</p>
        {q.isLoading && (
          <p role="status" className="text-sm text-muted">
            {t("common.loading")}
          </p>
        )}
        {q.error && (
          <div className="mb-3 flex flex-col items-start gap-3">
            <ErrorNote error={q.error} className="w-full" />
            {!d && (
              <Button size="sm" onClick={() => void q.refetch()} disabled={q.isFetching}>
                {t("common.retry")}
              </Button>
            )}
          </div>
        )}
        {d && <FleetFigures d={d} />}
      </Panel>
      {(d || q.isLoading) && <FleetPools pools={d?.pools} loading={q.isLoading} />}
    </div>
  );
}

/** A value with its explanation below it. */
function Stack({ children }: { children: ReactNode }) {
  return <span className="flex flex-col items-start gap-1">{children}</span>;
}

/** "Not counted yet" with the Grafana metric that has the figure. */
function NotCounted({ metric }: { metric: string }) {
  const { t } = useTranslation();
  const [before, after] = t("fleet.notCountedHint", { metric: SLOT }).split(SLOT);
  return (
    <Stack>
      <span className="text-ink-2">{t("fleet.notCounted")}</span>
      <span className="text-[13px] text-muted">
        {before}
        <code className="font-mono text-[12.5px] break-all">{metric}</code>
        {after}
      </span>
    </Stack>
  );
}

/** A count with a muted explanation, or "not counted" when the snapshot is missing or old. */
function Coverage({ value, body, metric }: { value: number | null; body: string; metric: string }) {
  if (value == null) return <NotCounted metric={metric} />;
  return (
    <Stack>
      <span className="num">{num(value)}</span>
      <span className="text-[13px] text-muted">{body}</span>
    </Stack>
  );
}

function FleetFigures({ d }: { d: Fleet }) {
  const { t } = useTranslation();
  const on = d.mode !== "off";
  const i = d.installations;
  const live = i.active + i.provisioning + i.revoking;
  const zero = <span className="num">{num(0)}</span>;
  const rows: [string, ReactNode][] = [
    [
      t("fleet.mode"),
      <Stack>
        <Badge tone={MODE_TONE[d.mode]}>{t(`fleet.modeValue.${d.mode}`)}</Badge>
        <span className="text-[13px] text-muted">{t(`fleet.modeBody.${d.mode}`)}</span>
      </Stack>,
    ],
    [
      t("fleet.eligibleNodes"),
      <span className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <span className="num">{num(d.eligible_nodes)}</span>
        {on && (
          <Link to="/admin/nodes" className="text-[13px] underline decoration-line-strong underline-offset-2 hover:decoration-ink">
            {t("fleet.eligibleNodesLink")}
          </Link>
        )}
        {on && d.eligible_nodes === 0 && <span className="basis-full text-[13px] text-muted">{t("fleet.noEligible")}</span>}
      </span>,
    ],
  ];
  if (on || live > 0) {
    rows.push([
      t("fleet.installations"),
      <Stack>
        <span className="num">{t("fleet.installationsValue", { active: num(i.active), provisioning: num(i.provisioning), revoking: num(i.revoking) })}</span>
        {!on && <span className="text-[13px] text-muted">{t("fleet.offLeftover", { n: num(live) })}</span>}
      </Stack>,
    ]);
  }
  if (on) {
    rows.push(
      [t("fleet.missing"), <Coverage value={d.missing} body={t("fleet.missingBody")} metric={'routevpn_vpn_fleet_reconcile_backlog{kind="create"}'} />],
      [t("fleet.coverageGap"), <Coverage value={d.coverage_gap} body={t("fleet.coverageGapBody")} metric="routevpn_vpn_fleet_coverage_gap" />],
    );
  }
  if (on || d.renewal_late > 0) {
    rows.push([
      t("fleet.renewalLate"),
      d.renewal_late > 0 ? (
        <Stack>
          <Badge tone="danger">{num(d.renewal_late)}</Badge>
          <span className="text-[13px] text-danger">{t("fleet.renewalLateBody")}</span>
        </Stack>
      ) : (
        zero
      ),
    ]);
  }
  if (on || d.key_shared_devices > 0) {
    rows.push([
      t("fleet.keyShared"),
      d.key_shared_devices > 0 ? (
        <Stack>
          <Badge tone="warn">{num(d.key_shared_devices)}</Badge>
          <span className="text-[13px] text-muted">{t("fleet.keySharedBody")}</span>
        </Stack>
      ) : (
        zero
      ),
    ]);
  }
  return <DefList items={rows} />;
}

function FleetPools({ pools, loading }: { pools: Schemas["FleetPool"][] | undefined; loading: boolean }) {
  const { t } = useTranslation();
  return (
    <Panel title={t("fleet.pools")} flush>
      <DataTable
        rows={pools}
        loading={loading}
        rowKey={(p) => String(p.family)}
        columns={[
          {
            key: "fam",
            header: t("nodes.family"),
            primary: true,
            cell: (p) => (
              <span className="flex flex-col">
                <span className="font-medium">IPv{p.family}</span>
                <span className="font-mono text-[12.5px] text-muted">{p.cidr}</span>
              </span>
            ),
          },
          {
            key: "use",
            header: t("nodes.inUse"),
            numeric: true,
            cell: (p) => {
              const high = poolHigh(p);
              return (
                <span className="inline-flex items-center justify-end gap-1.5" title={high ? t("fleet.poolHigh") : undefined}>
                  {high && <AlertTriangle className="size-3.5 shrink-0 text-warn" aria-hidden />}
                  <span>
                    {num(p.live)} / {num(p.capacity)}
                  </span>
                  {high && <span className="sr-only">({t("fleet.poolHigh")})</span>}
                </span>
              );
            },
          },
          { key: "q", header: t("nodes.quarantined"), numeric: true, cell: (p) => num(p.quarantined) },
          { key: "free", header: t("fleet.free"), numeric: true, cell: (p) => num(poolFree(p)) },
        ]}
        empty={<Empty title={t("fleet.noPools")}>{t("fleet.noPoolsBody")}</Empty>}
      />
    </Panel>
  );
}
