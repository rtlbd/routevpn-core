import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { UserRound } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, num } from "@/lib/format";
import { Button, Copy, Dialog, DialogActions, ErrorNote } from "@/ui";
import { ActionButton } from "../../admin/common";
import { serialText } from "../export";
import { ownerLabel, ownerRoute, type Card, type Mode } from "./shared";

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

function revealCard(mode: Mode, id: string) {
  const req = { params: { path: { cardID: id } } };
  return mode === "admin"
    ? unwrap(api.POST("/api/v1/admin/cards/{cardID}/reveal", req))
    : unwrap(api.POST("/api/v1/reseller/cards/{cardID}/reveal", req));
}

/**
 * Shows one card's full number in one click (ADR-0041, amended): staff
 * with cards:reveal for any card, a reseller for one of their own unused
 * cards. The click opens the dialog and asks at once; no reason is needed.
 * The number lives only in this dialog's mutation state: never in the
 * query cache (gcTime 0), storage or logs, and it is forgotten when the
 * dialog closes.
 */
export function RevealNumber({ mode, card, size = "sm", invalidate }: { mode: Mode; card: Card; size?: "sm" | "md"; invalidate?: unknown[][] }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  // How often the number was shown before this click: the listing is
  // refetched after the reveal and would then count this one too.
  const [before, setBefore] = useState<Pick<Card, "reveal_count" | "revealed_at">>(card);
  const m = useMutation({
    mutationFn: () => revealCard(mode, card.id).then((r) => r.data),
    gcTime: 0,
    onSuccess: () => {
      for (const key of [[mode, "cards"], ...(invalidate ?? [])]) void qc.invalidateQueries({ queryKey: key });
    },
  });
  const show = () => {
    setBefore({ reveal_count: card.reveal_count, revealed_at: card.revealed_at });
    setOpen(true);
    m.mutate();
  };
  const close = () => {
    setOpen(false);
    m.reset();
  };
  const shown = m.data;
  return (
    <>
      <Button size={size} onClick={show}>
        {t("cards.reveal")}
      </Button>
      <Dialog open={open} onOpenChange={(o) => (o ? setOpen(true) : close())} title={t("cards.revealTitle", { serial: serialText(card.serial) })}>
        <div className="flex flex-col gap-3">
          {!m.isError && (
            <div className="grid min-h-[60px] place-items-center rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-3 text-center" role="status" aria-live="polite">
              {shown ? (
                <Copy value={shown.number} display={groupNumber(shown.number)} className="text-[20px] tracking-wide" />
              ) : (
                <span className="text-sm text-muted">{t("common.loading")}</span>
              )}
            </div>
          )}
          <ErrorNote error={m.error} />
          {shown && before.reveal_count > 0 && before.revealed_at && (
            <p className="text-[12.5px] text-muted">{t("cards.revealedBefore", { when: dateTime(before.revealed_at), count: before.reveal_count, n: num(before.reveal_count) })}</p>
          )}
          {!m.isError && <p className="text-[12.5px] text-muted">{t("cards.revealKeep")}</p>}
          <DialogActions>
            <Button variant="primary" onClick={close}>
              {t("common.close")}
            </Button>
          </DialogActions>
        </div>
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
      {admin && can("cards:reveal") && card.number_kept && <RevealNumber mode={mode} card={card} size={size} invalidate={invalidate} />}
      {!admin && card.status === "not_active" && card.number_kept && <RevealNumber mode={mode} card={card} size={size} invalidate={invalidate} />}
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

/**
 * Who owns the card, under its number (ADR-0041, amended): the account's
 * address, "Card account" or "Deleted account". A link to the account when
 * the API gave its id; otherwise muted text (a reseller's card used by
 * someone who is not their customer, whose address is partly hidden).
 */
export function OwnerLine({ mode, card }: { mode: Mode; card: Card }) {
  const { t } = useTranslation();
  const owner = card.account;
  if (!owner) return null;
  const label = ownerLabel(owner, t);
  if (!label) return null;
  const body = (
    <>
      <UserRound className="size-3.5 shrink-0" aria-hidden />
      <span className="truncate">{label}</span>
    </>
  );
  const route = ownerRoute(mode, owner);
  if (!route) {
    return (
      <span className="flex min-w-0 items-center gap-1 text-[13px] text-muted" title={owner.kind === "email" ? t("cards.ownerNotCustomer") : t("cards.ownerNotCustomerNoAddress")}>
        {body}
      </span>
    );
  }
  return (
    <Link
      to={route.to}
      params={{ userId: route.userId }}
      className="flex min-w-0 items-center gap-1 text-[13px] text-info underline-offset-2 hover:underline"
      onClick={(e) => e.stopPropagation()}
    >
      {body}
    </Link>
  );
}
