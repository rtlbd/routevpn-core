import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { num, relative } from "@/lib/format";
import { Button, cx, Empty, ErrorNote, Panel } from "@/ui";
import { Status, TopupStatus } from "../../status";
import type { Attention, AttentionItem, AttentionSection, AttentionSource } from "./attention";

// Same bars as DataTable's skeleton.
const bar = "block h-3 rounded-[var(--radius-sm)] bg-surface-2 motion-safe:animate-pulse";
const row = "flex min-h-11 items-start justify-between gap-3 px-4 py-3 text-sm hover:bg-surface-2";

/** Hairline rows shaped like the items, while a source loads. */
export function SkeletonRows({ rows = 2 }: { rows?: number }) {
  return (
    <>
      {Array.from({ length: rows }, (_, i) => (
        <li key={i} aria-hidden className="flex items-start justify-between gap-3 px-4 py-3.5">
          <span className="flex min-w-0 flex-1 flex-col gap-2.5">
            <span className={cx(bar, "h-3.5", i % 2 ? "w-32" : "w-40")} />
            <span className={cx(bar, i % 2 ? "w-20" : "w-28")} />
          </span>
          <span className={cx(bar, "w-16 shrink-0")} />
        </li>
      ))}
    </>
  );
}

function Item({ item }: { item: AttentionItem }) {
  const { t } = useTranslation();
  switch (item.kind) {
    case "node":
      return (
        <Link to="/admin/nodes/$nodeId" params={{ nodeId: item.nodeId }} className={row}>
          <span className="min-w-0">
            <span className="flex flex-wrap items-center gap-2">
              <Status value="unhealthy" />
              <span className="min-w-0 truncate font-medium">{item.name}</span>
            </span>
            {item.reason && <span className="mt-0.5 block text-[13px] text-muted">{t(`admin.healthReason.${item.reason}`)}</span>}
          </span>
          <span className="shrink-0 text-[12.5px] text-muted">{relative(item.since)}</span>
        </Link>
      );
    case "nodesMore":
      return (
        <Link to="/admin/nodes" search={{ health: "unhealthy" }} className={row}>
          <span className="font-medium">{t("attention.moreNodes", { count: item.count, n: num(item.count) })}</span>
        </Link>
      );
    case "payments":
      return (
        <Link to="/admin/payments" search={{ status: "review" }} className={row}>
          <span className="min-w-0">
            <span className="flex flex-wrap items-center gap-2">
              <Status value="review" />
              <span className="font-medium">
                {item.more
                  ? t("attention.paymentsWaitingMore", { n: num(item.count) })
                  : t("attention.paymentsWaiting", { count: item.count, n: num(item.count) })}
              </span>
            </span>
          </span>
          {item.oldest && <span className="shrink-0 text-[12.5px] text-muted">{t("attention.oldest", { when: relative(item.oldest) })}</span>}
        </Link>
      );
    case "topups":
      return (
        <Link to="/admin/payments" search={{ tab: "topups" }} className={row}>
          <span className="flex min-w-0 flex-wrap items-center gap-2">
            <TopupStatus value="pending" />
            <span className="font-medium">{t("attention.topupsWaiting", { count: item.count, n: num(item.count) })}</span>
          </span>
        </Link>
      );
  }
}

const failed: Record<AttentionSource, "attention.nodesFailed" | "attention.paymentsFailed" | "attention.topupsFailed"> = {
  nodes: "attention.nodesFailed",
  payments: "attention.paymentsFailed",
  topups: "attention.topupsFailed",
};

function Section({ section, onRetry }: { section: AttentionSection; onRetry: (s: AttentionSource) => void }) {
  const { t } = useTranslation();
  if (section.state === "loading") return <SkeletonRows />;
  if (section.state === "error") {
    return (
      <li className="flex flex-col items-start gap-3 px-4 py-4">
        <p className="text-sm font-medium">{t(failed[section.source])}</p>
        <ErrorNote error={section.error} className="w-full" />
        <Button size="sm" onClick={() => onRetry(section.source)}>
          {t("common.retry")}
        </Button>
      </li>
    );
  }
  return (
    <>
      {section.items.map((it) => (
        <li key={it.key}>
          <Item item={it} />
        </li>
      ))}
    </>
  );
}

/**
 * One compact list of what is waiting on staff: unhealthy nodes by name,
 * payments in review and pending top-ups. Each source shows its own loading and error state.
 */
export function AttentionPanel({ attention, onRetry, className }: { attention: Attention; onRetry: (s: AttentionSource) => void; className?: string }) {
  const { t } = useTranslation();
  if (!attention.visible) return null;
  const loading = attention.sections.some((s) => s.state === "loading");
  return (
    <Panel title={t("admin.needsAttention")} className={className} flush>
      {attention.allClear ? (
        <Empty title={t("attention.allClear")}>{t("attention.allClearBody")}</Empty>
      ) : (
        <div aria-busy={loading ? "true" : undefined}>
          {loading && (
            <span className="sr-only" role="status">
              {t("common.loading")}
            </span>
          )}
          <ul className="divide-y divide-line">
            {attention.sections.map((s) => (
              <Section key={s.source} section={s} onRetry={onRetry} />
            ))}
          </ul>
        </div>
      )}
    </Panel>
  );
}
