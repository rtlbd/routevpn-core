import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { Badge, type Tone } from "@/ui";

const tones: Record<string, Tone> = {
  // subscriptions, accounts, resellers, nodes
  active: "ok",
  suspended: "warn",
  expired: "neutral",
  cancelled: "neutral",
  deleted: "neutral",
  pending_verification: "info",
  // devices, peers
  revoked: "neutral",
  provisioning: "info",
  revoking: "warn",
  failed: "danger",
  // sessions
  connected: "ok",
  idle: "neutral",
  disconnected: "neutral",
  // payments, invoices
  pending: "info",
  succeeded: "ok",
  review: "warn",
  refunded: "neutral",
  returned: "neutral",
  open: "info",
  paid: "ok",
  void: "neutral",
  // node health / admin state
  healthy: "ok",
  degraded: "warn",
  down: "danger",
  unknown: "neutral",
  unhealthy: "danger",
  ok: "ok",
  live: "ok",
  enabled: "ok",
  disabled: "neutral",
  maintenance: "warn",
  draining: "warn",
  // VPN engines (ADR-0035)
  in_sync: "ok",
  adopting: "info",
  key_mismatch: "danger",
  unmanaged: "neutral",
  // node peer sync (ADR-0048); in_sync above
  catching_up: "info",
  snapshot: "info",
  lagging: "danger",
  // cards
  redeemed: "ok",
  available: "info",
  archived: "neutral",
  // notifications
  sent: "ok",
  skipped: "neutral",
};

/** A status from the API as a translated badge. */
export function Status({ value }: { value: string }) {
  const { t, i18n } = useTranslation();
  const key = `status.${value}`;
  return <Badge tone={tones[value] ?? "neutral"}>{i18n.exists(key) ? t(key) : value.replace(/_/g, " ")}</Badge>;
}

const topupTones: Record<Schemas["WalletTopupStatus"], Tone> = { pending: "warn", approved: "ok", rejected: "danger", cancelled: "neutral" };

/** A top-up's status: a pending one waits for staff, unlike a pending payment. */
export function TopupStatus({ value }: { value: Schemas["WalletTopupStatus"] }) {
  const { t } = useTranslation();
  return <Badge tone={topupTones[value]}>{t(`wallet.status.${value}`)}</Badge>;
}
