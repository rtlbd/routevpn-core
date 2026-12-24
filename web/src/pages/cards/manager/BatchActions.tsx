import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { num } from "@/lib/format";
import { ActionButton } from "../../admin/common";
import type { Batch } from "./shared";

function batchAction(id: string, action: "approve" | "suspend" | "reactivate" | "remove", reason: string) {
  const path = { params: { path: { batchID: id } }, body: { reason } };
  switch (action) {
    case "approve":
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/approve", path));
    case "suspend":
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/suspend", path));
    case "reactivate":
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/reactivate", path));
    default:
      return unwrap(api.POST("/api/v1/admin/card-batches/{batchID}/remove", path));
  }
}

export function BatchActions({ batch, size = "sm", approveOnly }: { batch: Batch; size?: "sm" | "md"; approveOnly?: boolean }) {
  const { t } = useTranslation();
  const { profile, can } = useAuth();
  if (batch.status === "removed") return null;
  const inv = [["admin", "cards"]];
  return (
    <span className="flex flex-wrap items-center gap-1.5" onClick={(e) => e.stopPropagation()}>
      {batch.status === "pending" ? (
        // A second administrator approves a staff batch; its creator cannot,
        // unless they hold cards:approve_own (superadmin, ADR-0041).
        profile && (batch.created_by !== profile.id || can("cards:approve_own")) ? (
          <ActionButton size={size} variant="primary" label={t("cards.approve")} title={t("cards.approveTitle", { name: batch.name })}
            body={t("cards.approveBody", { n: num(batch.counts.pending) })} reason action={(r) => batchAction(batch.id, "approve", r)} invalidate={inv}
            done={t("cards.approved")} />
        ) : (
          <span className="text-[12.5px] text-muted">{t("cards.awaitingOther")}</span>
        )
      ) : batch.status === "active" ? (
        <ActionButton size={size} label={t("cards.suspend")} title={t("cards.suspendTitle", { name: batch.name })} body={t("cards.suspendBody")} reason
          action={(r) => batchAction(batch.id, "suspend", r)} invalidate={inv} done={t("cards.suspended")} />
      ) : (
        <ActionButton size={size} label={t("cards.reactivate")} title={t("cards.reactivateTitle", { name: batch.name })} body={t("cards.reactivateBody")} reason
          action={(r) => batchAction(batch.id, "reactivate", r)} invalidate={inv} done={t("cards.reactivated")} />
      )}
      {!approveOnly && <ActionButton size={size} variant="danger" label={t("cards.remove")} title={t("cards.removeTitle", { name: batch.name })} body={t("cards.removeBody", { n: num(batch.counts.not_active + batch.counts.pending + batch.counts.suspended) })}
        reason confirm={t("cards.removeConfirm")} action={(r) => batchAction(batch.id, "remove", r)} invalidate={inv} done={t("cards.removed")} />}
    </span>
  );
}
