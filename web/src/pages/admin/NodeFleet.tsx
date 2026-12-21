import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { num } from "@/lib/format";
import { fleetApplies, fleetAttention, fleetLive, type NodeFleet } from "@/lib/nodefleet";
import { Badge, DefList, Panel } from "@/ui";
import { ActionButton } from "./common";

type Node = Schemas["Node"];

/**
 * Why a node is not fleet-eligible: a short label and an explanation. A
 * reason this dashboard does not know yet shows its raw value (and no
 * explanation), like the sync reasons.
 */
export function useFleetReason() {
  const { t, i18n } = useTranslation();
  return {
    short: (reason: string): string => {
      const key = `nodes.fleet.reason.${reason}`;
      return i18n.exists(key) ? t(key) : reason.replace(/_/g, " ");
    },
    body: (reason: string): string | undefined => {
      const key = `nodes.fleet.reasonBody.${reason}`;
      return i18n.exists(key) ? t(key) : undefined;
    },
  };
}

/** Active, setting up and removing in one line. */
function useBreakdown() {
  const { t } = useTranslation();
  return (f: NodeFleet) => t("fleet.installationsValue", { active: num(f.installations), provisioning: num(f.provisioning), revoking: num(f.revoking) });
}

/**
 * The node list's fleet cell: off, eligible with its installations, or not
 * eligible with the reason; "—" where the fleet does not apply. Failed
 * installations are not repeated here: the peer sync column counts them.
 */
export function FleetCell({ n }: { n: Node }) {
  const { t } = useTranslation();
  const reason = useFleetReason();
  const breakdown = useBreakdown();
  const f = n.fleet;
  if (!fleetApplies(n) || !f) return <span className="text-muted">—</span>;
  const live = fleetLive(f);
  const removing = live > 0 && <span className="num text-[12.5px] text-muted">{t("nodes.fleet.removing", { n: num(live) })}</span>;
  if (n.fleet_enabled === false) {
    return (
      <span className="text-[12.5px] text-muted">
        {t("nodes.fleet.off")}
        {live > 0 && <span className="num"> · {t("nodes.fleet.removing", { n: num(live) })}</span>}
      </span>
    );
  }
  if (f.eligible) {
    const text = breakdown(f);
    const busy = f.provisioning + f.revoking > 0;
    return (
      <span className="inline-flex flex-wrap items-center gap-1.5">
        <Badge tone="ok">{t("nodes.fleet.eligible")}</Badge>
        <span className="num text-[12.5px] text-muted" title={text}>
          {num(f.installations)}
          <span className="sr-only">
            {" "}
            {t("nodes.fleet.activeSr")}
            {busy && ` (${text})`}
          </span>
        </span>
      </span>
    );
  }
  return (
    <span className="flex flex-col items-start gap-0.5">
      <Badge tone={fleetAttention(n) ? "warn" : "neutral"}>{t("nodes.fleet.notEligible")}</Badge>
      {f.reason && <span className="text-[12.5px] text-muted">{reason.short(f.reason)}</span>}
      {removing}
    </span>
  );
}

/** A badge for the node page's status line, only when an allowed node is not eligible. */
export function FleetAlerts({ n }: { n: Node }) {
  const { t } = useTranslation();
  const reason = useFleetReason();
  if (!fleetAttention(n)) return null;
  return (
    <span title={n.fleet?.reason ? reason.short(n.fleet.reason) : undefined}>
      <Badge tone="warn">{t("nodes.fleet.statusBadge")}</Badge>
    </span>
  );
}

/**
 * The extra paragraph of the drain and disable dialogs on a node with fleet
 * installations that are not already being removed; null otherwise.
 */
export function useAlsoRemoved(n: Node | undefined): string | null {
  const { t } = useTranslation();
  const f = n?.fleet;
  const kept = f ? fleetLive(f) - f.revoking : 0;
  return kept > 0 ? t("nodes.fleet.alsoRemoved", { count: kept, n: num(kept) }) : null;
}

/**
 * The node's fleet state (ADR-0048 Phase 3): whether an operator allows the
 * fleet here (with the switch), whether the node is eligible and why not,
 * and its installations. On a decommissioned node only while installations
 * remain, without actions.
 */
export function NodeFleetPanel({ node: n, className }: { node: Node; className?: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const reason = useFleetReason();
  const gone = n.decommissioned_at != null;
  const f = n.fleet;
  const live = f ? fleetLive(f) : 0;
  const shown = gone ? live > 0 : n.enrolment_status === "enrolled" && (f !== undefined || n.fleet_enabled !== undefined);
  if (!shown) return null;
  const none = <span className="text-muted">{t("nodes.sync.none")}</span>;
  const rows: [string, ReactNode][] = [
    [
      t("nodes.fleet.optIn"),
      <span className="flex flex-col items-start gap-2">
        <span>{n.fleet_enabled ? t("nodes.fleet.allowed") : t("nodes.fleet.notAllowed")}</span>
        {!gone && can("nodes:write") && <FleetToggle n={n} />}
      </span>,
    ],
    [
      t("nodes.fleet.eligibility"),
      !f ? (
        <span className="text-muted">{t("nodes.fleet.modeOff")}</span>
      ) : f.eligible ? (
        <Badge tone="ok">{t("nodes.fleet.eligible")}</Badge>
      ) : (
        <span className="flex flex-col items-start gap-1">
          <Badge tone={fleetAttention(n) ? "warn" : "neutral"}>{t("nodes.fleet.notEligible")}</Badge>
          {f.reason && <span className="text-ink-2">{reason.short(f.reason)}</span>}
          {f.reason && reason.body(f.reason) && <span className="text-[13px] text-muted">{reason.body(f.reason)}</span>}
        </span>
      ),
    ],
  ];
  if (f) {
    rows.push(
      [t("nodes.fleet.installations"), <span className="num">{num(f.installations)}</span>],
      [t("nodes.fleet.provisioning"), <span className="num">{num(f.provisioning)}</span>],
      [t("nodes.fleet.revoking"), <span className="num">{num(f.revoking)}</span>],
      [
        t("nodes.fleet.failed"),
        f.failed > 0 ? (
          <span className="flex flex-col items-start gap-1">
            <Badge tone="danger">{t("nodes.sync.failedCount", { n: num(f.failed) })}</Badge>
            <span className="text-[13px] text-muted">
              {t("nodes.fleet.failedHint")}
              {can("nodes:write") && ` ${t("nodes.sync.failedHintAction")}`}
            </span>
          </span>
        ) : (
          none
        ),
      ],
    );
  }
  return (
    <Panel
      title={t("nodes.fleet.title")}
      className={className}
      actions={
        can("peers:read") && (
          <Link to="/admin/peers" search={{ node: n.id, scope: "fleet" }} className="text-[13px] underline decoration-line-strong underline-offset-2 hover:decoration-ink">
            {t("nodes.fleet.showInstallations")}
          </Link>
        )
      }
    >
      <DefList items={rows} />
      <p className="mt-3 text-[13px] text-muted">
        <Link to="/admin/vpn-settings" className="underline decoration-line-strong underline-offset-2 hover:text-ink hover:decoration-ink">
          {t("nodes.fleet.overview")}
        </Link>
      </p>
    </Panel>
  );
}

/**
 * Allow or stop the fleet on the node (PUT /admin/nodes/{id}/fleet, no
 * reason in its body). The write answer has no fleet state, so the node,
 * the list and the fleet overview are read again.
 */
function FleetToggle({ n }: { n: Node }) {
  const { t } = useTranslation();
  const live = n.fleet ? fleetLive(n.fleet) : 0;
  const set = (enabled: boolean) => () => unwrap(api.PUT("/api/v1/admin/nodes/{nodeID}/fleet", { params: { path: { nodeID: n.id } }, body: { enabled } }));
  const invalidate = [["admin", "node", n.id], ["admin", "nodes"], ["admin", "vpn-fleet"]];
  return (
    <div className="w-full [&>button]:w-full sm:[&>button]:w-auto">
      {n.fleet_enabled ? (
        <ActionButton
          size="md"
          variant="danger"
          label={t("nodes.fleet.stop")}
          title={t("nodes.fleet.stopTitle", { name: n.name })}
          body={
            <p className="rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-danger">
              {live > 0 ? t("nodes.fleet.stopBody", { count: live, n: num(live) }) : t("nodes.fleet.stopBodyNone")}
            </p>
          }
          confirm={t("nodes.fleet.stop")}
          done={t("nodes.fleet.stopDone", { name: n.name })}
          action={set(false)}
          invalidate={invalidate}
        />
      ) : (
        <ActionButton
          size="md"
          variant="secondary"
          label={t("nodes.fleet.allow")}
          title={t("nodes.fleet.allowTitle", { name: n.name })}
          body={t("nodes.fleet.allowBody")}
          confirm={t("nodes.fleet.allow")}
          done={t("nodes.fleet.allowDone", { name: n.name })}
          action={set(true)}
          invalidate={invalidate}
        />
      )}
    </div>
  );
}
