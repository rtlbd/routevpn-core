import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime, num } from "@/lib/format";
import { DefList, ErrorNote, Panel } from "@/ui";
import { CardBadge } from "../../cards/manager/controls";
import { CardActions } from "../../cards/manager/CardActions";
import { serialText } from "../../cards/export";

type AccountCard = NonNullable<Schemas["AdminUser"]["card"]>;

/** "#00042 · •••• 1234", how support names a card account (ADR-0041). */
export function cardAccountName(c: AccountCard): string {
  return `${serialText(c.serial)} · •••• ${c.hint}`;
}

/**
 * The card that created a card account, with its state and the actions on
 * it (show number, suspend, reactivate, reset), for support (ADR-0041).
 */
export function CardPanel({ userId, card }: { userId: string; card: AccountCard }) {
  const { t } = useTranslation();
  const q = useQuery({
    queryKey: ["admin", "cards", "account", card.batch_id, card.serial],
    queryFn: () =>
      unwrap(api.GET("/api/v1/admin/cards", { params: { query: { batch_id: card.batch_id, serial: card.serial, limit: 1 } } })).then((r) => r.data[0] ?? null),
  });
  const c = q.data;
  return (
    <Panel title={t("cards.accountCard")} actions={c && <CardActions mode="admin" card={c} invalidate={[["admin", "user", userId]]} />}>
      <DefList
        items={[
          [t("cards.number"), <span className="font-mono">{cardAccountName(card)}</span>],
          [t("cards.batch"), card.batch_name],
          [t("cards.cardStatus"), c ? <CardBadge status={c.status} /> : "…"],
          ...(c?.suspended_at ? ([[t("cards.suspendedAt"), `${dateTime(c.suspended_at)} · ${c.suspend_reason ?? ""}`]] as [string, string][]) : []),
          ...(c ? ([[t("cards.activatedAt"), dateTime(c.activated_at)], [t("cards.endsAt"), dateTime(c.subscription_ends_at)], [t("cards.resets"), num(c.reset_count)]] as [string, string][]) : []),
          ...(c && c.reveal_count > 0 && c.revealed_at
            ? ([[t("cards.lastRevealed"), t("cards.lastRevealedValue", { when: dateTime(c.revealed_at), count: c.reveal_count, n: num(c.reveal_count) })]] as [string, string][])
            : []),
          ...(c && !c.number_kept ? ([[t("cards.fullNumber"), t("cards.numberNotKept")]] as [string, string][]) : []),
        ]}
      />
      <ErrorNote error={q.error} className="mt-3" />
    </Panel>
  );
}
