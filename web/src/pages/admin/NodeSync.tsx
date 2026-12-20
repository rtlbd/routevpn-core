import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, num, relative } from "@/lib/format";
import { syncApplies, syncAttention, type NodeSync } from "@/lib/nodesync";
import { Badge, cx, DefList, Panel } from "@/ui";
import { Status } from "../status";

/**
 * The explanation of a sync state, or undefined for a state this dashboard
 * does not know yet (the badge then shows the raw value, like `Status`).
 */
function useStateBody() {
  const { t, i18n } = useTranslation();
  return (state: string): string | undefined => {
    const key = `nodes.sync.stateBody.${state}`;
    return i18n.exists(key) ? t(key) : undefined;
  };
}

/** Why the last full sync was sent; an unknown reason as its raw value. */
function useReason() {
  const { t, i18n } = useTranslation();
  return (reason: string): string => {
    const key = `nodes.sync.reason.${reason}`;
    return i18n.exists(key) ? t(key) : reason.replace(/_/g, " ");
  };
}

/** A past moment as relative text, with the full date as its title. */
function When({ iso }: { iso: string }) {
  return (
    <time dateTime={iso} title={dateTime(iso)}>
      {relative(iso)}
    </time>
  );
}

/**
 * The node list's peer sync cell: the state, how many revisions behind and
 * failed peers; "Mailbox" for a node without revision sync, "—" where sync
 * does not apply (decommissioned or not enrolled).
 */
export function SyncCell({ n }: { n: Schemas["Node"] }) {
  const { t } = useTranslation();
  const stateBody = useStateBody();
  if (!syncApplies(n)) return <span className="text-muted">—</span>;
  const s = n.sync;
  if (!s) return <span className="text-[12.5px] text-muted">{t("nodes.sync.modeMailbox")}</span>;
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <span title={stateBody(s.state)}>
        <Status value={s.state} />
      </span>
      {s.behind > 0 && <span className="num text-[12.5px] text-muted">{t("nodes.sync.behind", { n: num(s.behind) })}</span>}
      {s.failed_peers > 0 && (
        <span title={t("nodes.sync.failedTitle")}>
          <Badge tone="danger">{t("nodes.sync.failedCount", { n: num(s.failed_peers) })}</Badge>
        </span>
      )}
    </span>
  );
}

/** Badges for the node page's status line, only when sync needs an operator. */
export function SyncAlerts({ n }: { n: Schemas["Node"] }) {
  const { t } = useTranslation();
  const s = n.sync;
  if (!syncApplies(n) || !s || !syncAttention(s)) return null;
  return (
    <>
      {s.state === "lagging" && <Badge tone="danger">{t("nodes.sync.laggingBadge")}</Badge>}
      {s.failed_peers > 0 && <Badge tone="danger">{t("nodes.sync.failedBadge", { count: s.failed_peers, n: num(s.failed_peers) })}</Badge>}
    </>
  );
}

/**
 * How the node receives its peers (ADR-0048): revision sync with its state,
 * revisions, receipts and failed peers, or mailbox commands. Not rendered
 * where sync does not apply. `readAt` is when the node was fetched (the
 * query's `dataUpdatedAt`): ages the API reports in seconds count from then.
 */
export function NodeSyncPanel({ node: n, readAt, className }: { node: Schemas["Node"]; readAt: number; className?: string }) {
  const { t } = useTranslation();
  if (!syncApplies(n)) return null;
  const s = n.sync;
  return (
    <Panel title={t("nodes.sync.title")} className={className}>
      {s ? (
        <SyncDetails s={s} readAt={readAt} />
      ) : (
        <>
          <DefList items={[[t("nodes.sync.mode"), t("nodes.sync.modeMailbox")]]} />
          <p className="mt-3 text-[13px] text-muted">{t("nodes.sync.mailboxBody")}</p>
        </>
      )}
    </Panel>
  );
}

function SyncDetails({ s, readAt }: { s: NodeSync; readAt: number }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const stateBody = useStateBody();
  const reason = useReason();
  const body = stateBody(s.state);
  const none = <span className="text-muted">{t("nodes.sync.none")}</span>;
  return (
    <DefList
      items={[
        [t("nodes.sync.mode"), t("nodes.sync.modeSync")],
        [
          t("nodes.sync.state"),
          <span className="flex flex-col items-start gap-1">
            <Status value={s.state} />
            {body && <span className={cx("text-[13px]", s.state === "lagging" ? "text-danger" : "text-muted")}>{body}</span>}
          </span>,
        ],
        [
          t("nodes.sync.revision"),
          <span>
            <span className="num">
              {num(s.durable_revision)} / {num(s.desired_revision)}
            </span>
            {s.behind > 0 && <span className="num text-muted"> · {t("nodes.sync.behind", { n: num(s.behind) })}</span>}
          </span>,
        ],
        [t("nodes.sync.lastAck"), s.last_ack_at ? <When iso={s.last_ack_at} /> : t("nodes.never")],
        [
          t("nodes.sync.lastFull"),
          s.last_full_at ? (
            <span className="flex flex-col items-start">
              <When iso={s.last_full_at} />
              {s.last_full_reason && <span className="text-[13px] text-muted">{reason(s.last_full_reason)}</span>}
            </span>
          ) : (
            t("nodes.never")
          ),
        ],
        [
          t("nodes.sync.oldest"),
          s.oldest_unstored_seconds == null ? none : <span className="num">{relative(new Date(readAt - s.oldest_unstored_seconds * 1000).toISOString())}</span>,
        ],
        [
          t("nodes.sync.failed"),
          s.failed_peers > 0 ? (
            <span className="flex flex-col items-start gap-1">
              <Badge tone="danger">{t("nodes.sync.failedCount", { n: num(s.failed_peers) })}</Badge>
              <span className="text-[13px] text-muted">
                {t("nodes.sync.failedHint")}
                {can("nodes:write") && ` ${t("nodes.sync.failedHintAction")}`}
              </span>
            </span>
          ) : (
            none
          ),
        ],
      ]}
    />
  );
}
