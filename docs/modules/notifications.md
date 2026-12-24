# Notifications

- **Status:** Implemented (Phase 6), in `internal/notifications`.
  E-mail delivery only. Push is an interface (`PushSender`) with no
  provider, and nothing queues push notifications yet.
- **Purpose:** Tell customers about payments, scratch cards, limits, expiring
  subscriptions and security changes.

## Recording

- **`Notify`.** `notifications.Notify(ctx, tx, userID, template, dedupKey,
  data)` runs **in the caller's transaction**. A notification therefore
  exists exactly when the business change commits.
- **Deduplication.** The unique key `(user_id, template, dedup_key)`
  makes repeats no-ops. The dedup key is the payment ID, or the
  subscription, term end and window for reminders.
- **Delivery job.** `Notify` also queues the `notifications.send` job.
- **Data.** Template data is a flat string map, at most 4 KiB, and holds
  no secrets. A value is cut after 200 characters.

| Template | Sent when |
|---|---|
| `payment_receipt` | a payment is settled |
| `payment_refunded` | a refund is recorded |
| `card_redeemed` | a scratch card is redeemed on an e-mail account (`voucher_redeemed` before migration 00030) |
| `bandwidth_limit_reached` | a term reaches its limit |
| `subscription_expiring` | 7 days and 1 day before the end, except with a scheduled cancellation or when the plan renews by itself ([below](#reminders)) |
| `password_changed` | password change, or reset with a reset link (not an invitation) |
| `mfa_enabled`, `mfa_disabled` | 2FA turned on or off |
| `new_sign_in` | a session starts from a device or network the account has not used in 90 days (00026; [auth.md](auth.md#security-notices)) |
| `refresh_token_reused` | a rotated refresh token is presented again and its session is revoked (00026) |
| `vpn_configuration_changed` | an administrator saves new VPN engine settings and the customer has a live connection on a managed engine whose values change (00035, [engine-settings.md](engine-settings.md#saving-the-settings)); once per settings generation |
| `reseller_api_key_created` | a reseller makes an API key (00073, ADR-0052); names the key, never holds it |
| `wallet_topped_up` | staff approve a wallet top-up or record one (00076, ADR-0054): `amount_minor`, `currency`, `balance_minor` |
| `wallet_topup_rejected` | staff reject a wallet top-up: `amount_minor`, `currency`, `reference`, `reason` |
| `subscription_renewed` | a plan renewed by itself from the wallet, in place of `payment_receipt` (00077, ADR-0055): `invoice_number`, `amount_minor`, `currency`, `plan_name`, `ends_at` |
| `renewal_needs_money` | in place of `subscription_expiring`: the wallet lacks money for the renewal: `plan_name`, `missing_minor`, `currency`, `ends_at`, and `pending_minor` only when top-ups wait for approval: their sum. The e-mail then says not to send that money again, and asks for the rest only, or for nothing when it is enough |
| `renewal_needs_agreement` | in place of `subscription_expiring`: the plan, the price or the term is not what the customer agreed to: `plan_name`, `amount_minor` (the price now), `currency`, `ends_at` |

## Delivery

The `notifications.send` job:

1. **Skips** the notification (`skipped`) when the account is deleted or
   suspended, or when the channel has no provider.
2. **Renders** a plain-text message. The only links are to the
   application (`AUTH_EMAIL_LINK_BASE_URL`), and user input is never inserted as
   HTML.
3. **Sends** it by SMTP.
   - **Success:** `sent`.
   - **Temporary failure:** the job retries.
   - **Permanent failure, or retries exhausted:** `failed`, with the last
     error kept (truncated to 500 characters).

A delivery failure never affects the business transaction, which has
already committed.

## Reminders

The worker task `subscription_reminders` runs every 15 minutes:
- it visits every active subscription ending within 7 days, in keyset
  pages of 1 000;
- it records the 7-day or the 1-day reminder.

For a customer with automatic renewal on
([wallet.md](wallet.md#automatic-renewal)) it depends on the state that
`payments` gives (injected as `notifications.Renewals`):

| State | Message |
|---|---|
| `scheduled` | none; `subscription_expiring` when it is due and lacks nothing for more than an hour (the renewal keeps failing) |
| `needs_money` | `renewal_needs_money` |
| `needs_agreement` | `renewal_needs_agreement` |
| `unavailable` | `subscription_expiring` |

Each message is sent at most once per window. If the state changes within
a window, the customer gets the message for the new one too. The messages
give the end of the term, not the time of the renewal: on the last day that
time is past, and the plan still renews as soon as nothing is missing.

Extending a subscription changes its end, so the next end gets reminders
of its own.

## API

| Endpoint | Effect |
|---|---|
| `GET /api/v1/notifications[?before=&limit=]` | own notifications, newest first, at most 100 |
| `PATCH /api/v1/notifications/{id} {"read": true}` | marks one read; another user's gives `404`; `read: false` is invalid |

## Metrics

| Metric | Labels |
|---|---|
| `routevpn_notifications_deliveries_total` | `template`, `outcome` (`sent`, `retry`, `failed`, `skipped`) |

Alert: `RouteVPNNotificationDeliveryFailing`.

## Tests

`internal/notifications/notifications_test.go`:
- validation and deduplication;
- every delivery outcome: sent, temporary failure → retry, then
  `failed` on the last attempt; permanent failure; skipped accounts;
  push without a provider;
- every template renders;
- reminders: the windows, idempotency, the 1-day follow-up, and paging.

`internal/payments/autorenew_test.go` (`TestRemindersOfRenewals`) covers the
reminders of automatic renewals.

`internal/auth/service_test.go` (`TestSecurityNotices`) covers the security
notices. The e2e test checks real delivery through Mailpit.
