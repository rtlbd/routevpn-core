import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, type Schemas } from "@/api/client";
import { freshness, type OperationKind, type OperationStatus } from "@/lib/backups";
import { dateTime, relative } from "@/lib/format";
import { Badge, type Tone } from "@/ui";

export type Overview = Schemas["BackupOverview"];
export type Destination = Schemas["BackupDestination"];

export const KEY = ["admin", "backups"] as const;
export const HISTORY_KEY = ["admin", "backups", "operations"] as const;
export const opKey = (id: string) => ["admin", "backups", "operation", id] as const;

/** The API is down or unreachable (as it is while a restore runs), as opposed to refusing the request. */
export const isOutage = (err: unknown) => err instanceof ApiError && (err.status === 0 || err.status >= 500);

const opTones: Record<OperationStatus, Tone> = { queued: "info", running: "info", succeeded: "ok", failed: "danger", cancelled: "neutral" };

/** An operation's status as a badge (the shared `Status` says "Paid" for `succeeded`). */
export function OpStatus({ value }: { value: OperationStatus }) {
  const { t } = useTranslation();
  return <Badge tone={opTones[value]}>{t(`backups.opStatus.${value}`)}</Badge>;
}

export function useKindLabel() {
  const { t } = useTranslation();
  return (k: OperationKind) => t(`backups.kind.${k}`);
}

/**
 * When something last happened: relative time and the date, and with a
 * `limit` a badge saying whether it is on time (as the Prometheus alerts
 * judge it) or late.
 */
export function When({ iso, limit, now }: { iso: string | null | undefined; limit?: number; now?: number }) {
  const { t } = useTranslation();
  const f = limit === undefined ? null : freshness(iso, limit, now);
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
      {iso ? (
        <>
          <span className="num">{relative(iso)}</span>
          <span className="num text-[12.5px] text-muted">{dateTime(iso)}</span>
        </>
      ) : (
        <span className="text-muted">{t("backups.never")}</span>
      )}
      {f === "stale" && <Badge tone="warn">{t("backups.late")}</Badge>}
      {f === "none" && <Badge tone="warn">{t("backups.missing")}</Badge>}
    </span>
  );
}

/** A note inside a panel, in a tone. */
export function Note({ tone = "neutral", children, role }: { tone?: "neutral" | "warn" | "danger" | "info"; children: ReactNode; role?: "status" | "alert" }) {
  const cls = {
    neutral: "border-line bg-surface-2 text-ink-2",
    warn: "border-warn/30 bg-warn-soft text-warn",
    danger: "border-danger/30 bg-danger-soft text-danger",
    info: "border-info/30 bg-info-soft text-info",
  }[tone];
  return <div role={role} className={`rounded-[var(--radius)] border px-3 py-2.5 text-sm ${cls}`}>{children}</div>;
}
