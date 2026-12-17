import { useMutation } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, num } from "@/lib/format";
import { Button, Copy, Dialog, DialogActions, ErrorNote, Field, Textarea } from "@/ui";
import { ActionButton } from "../../admin/common";
import { serialText } from "../export";
import type { Card, Mode } from "./shared";

/** 431448376033 → "4314 4837 6033", as printed. */
export function groupNumber(n: string): string {
  return n.replace(/(\d{4})(?=\d)/g, "$1 ");
}

function resetCard(mode: Mode, id: string, reason: string) {
  const req = { params: { path: { cardID: id } }, body: { reason } };
  return mode === "admin"
    ? unwrap(api.POST("/api/v1/admin/cards/{cardID}/reset", req))
    : unwrap(api.POST("/api/v1/reseller/cards/{cardID}/reset", req));
}

function cardAction(id: string, action: "suspend" | "reactivate", reason: string) {
  const req = { params: { path: { cardID: id } }, body: { reason } };
  return action === "suspend"
    ? unwrap(api.POST("/api/v1/admin/cards/{cardID}/suspend", req))
    : unwrap(api.POST("/api/v1/admin/cards/{cardID}/reactivate", req));
}

/**
 * Shows one card's full number to a holder of cards:reveal (ADR-0041),
 * after a reason. The number lives only in this dialog's mutation state:
 * never in the query cache (gcTime 0), storage or logs, and it is
 * forgotten when the dialog closes.
 */
export function RevealNumber({ card, size = "sm" }: { card: Card; size?: "sm" | "md" }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [why, setWhy] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/admin/cards/{cardID}/reveal", { params: { path: { cardID: card.id } }, body: { reason: why.trim() } })).then((r) => r.data),
    gcTime: 0,
  });
  const close = () => {
    setOpen(false);
    setWhy("");
    m.reset();
  };
  const shown = m.data;
  const last = shown?.card ?? card;
  return (
    <>
      <Button size={size} onClick={() => setOpen(true)}>
        {t("cards.reveal")}
      </Button>
      <Dialog open={open} onOpenChange={(o) => (o ? setOpen(true) : close())} title={t("cards.revealTitle", { serial: serialText(card.serial) })}>
        {shown ? (
          <div className="flex flex-col gap-3">
            <div className="rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-3 text-center">
              <Copy value={shown.number} display={groupNumber(shown.number)} className="text-[20px] tracking-wide" />
            </div>
            <p className="text-[12.5px] text-muted">{t("cards.revealKeep")}</p>
            <DialogActions>
              <Button variant="primary" onClick={close}>
                {t("common.close")}
              </Button>
            </DialogActions>
          </div>
        ) : (
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault();
              m.mutate();
            }}
          >
            <p className="text-sm text-ink-2">{t("cards.revealLead")}</p>
            {last.reveal_count > 0 && last.revealed_at && (
              <p className="text-[12.5px] text-muted">{t("cards.revealedBefore", { when: dateTime(last.revealed_at), count: last.reveal_count, n: num(last.reveal_count) })}</p>
            )}
            <Field label={t("admin.reason")} hint={t("cards.reasonHint")}>
              {(p) => <Textarea {...p} value={why} onChange={(e) => setWhy(e.target.value)} maxLength={500} required rows={2} />}
            </Field>
            <ErrorNote error={m.error} />
            <DialogActions>
              <Button onClick={close}>{t("common.cancel")}</Button>
              <Button type="submit" variant="primary" busy={m.isPending} disabled={!why.trim()}>
                {t("cards.revealConfirm")}
              </Button>
            </DialogActions>
          </form>
        )}
      </Dialog>
    </>
  );
}

/** Actions on one card, for the card list and the account page. */
export function CardActions({ mode, card, size = "sm", invalidate }: { mode: Mode; card: Card; size?: "sm" | "md"; invalidate?: unknown[][] }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const admin = mode === "admin";
  const inv = [[mode, "cards"], ...(invalidate ?? [])];
  const canWrite = admin ? can("cards:write") : true;
  const suspendedItself = card.suspended_at !== null;
  return (
    <span className="flex flex-wrap items-center justify-end gap-1.5" onClick={(e) => e.stopPropagation()}>
      {admin && can("cards:reveal") && card.number_kept && <RevealNumber card={card} size={size} />}
      {canWrite && card.activated_at && !card.rebind_pending && !suspendedItself && (
        <ActionButton size={size} label={t("cards.resetShort")} title={t("cards.resetTitle")} body={t("cards.resetLead")} reason confirm={t("cards.resetConfirm")}
          action={(r) => resetCard(mode, card.id, r)} invalidate={inv} done={t("cards.resetDone")} />
      )}
      {admin && canWrite && suspendedItself && (
        <ActionButton size={size} label={t("cards.reactivate")} title={t("cards.reactivateCardTitle", { serial: serialText(card.serial) })}
          body={card.activated_at ? t("cards.reactivateCardBodyActive") : t("cards.reactivateCardBody")} reason
          action={(r) => cardAction(card.id, "reactivate", r)} invalidate={inv} done={t("cards.cardReactivated")} />
      )}
      {admin && canWrite && !suspendedItself && card.status !== "removed" && (
        <ActionButton size={size} variant="danger" label={t("cards.suspend")} title={t("cards.suspendCardTitle", { serial: serialText(card.serial) })}
          body={card.activated_at ? t("cards.suspendCardBodyActive") : t("cards.suspendCardBody")} reason confirm={t("cards.suspendCardConfirm")}
          action={(r) => cardAction(card.id, "suspend", r)} invalidate={inv} done={t("cards.cardSuspended")} />
      )}
    </span>
  );
}

/** Link from a card to the account it was activated or redeemed on. */
export function AccountLink({ card }: { card: Card }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  if (!card.account_id || !can("users:read")) return null;
  return (
    <Link to="/admin/users/$userId" params={{ userId: card.account_id }} className="text-[13px] text-info underline-offset-2 hover:underline" onClick={(e) => e.stopPropagation()}>
      {t("cards.openAccount")}
    </Link>
  );
}
