# Scratch Cards

- **Status:** Implemented, in `internal/cards`
  ([ADR-0031](../architecture/architecture-decisions/0031-scratch-cards-and-email-sign-in-codes.md),
  [ADR-0032](../architecture/architecture-decisions/0032-card-manager-replaces-vouchers.md)).
  Scratch cards replaced the legacy 26-character vouchers (migration 00030).
- **Purpose:** Prepaid 12-digit card numbers that give one term of a plan,
  activated from the app without an account and bound to one device; and
  the card manager for staff and resellers.

## Numbers

- **Format.** Exactly 12 digits, with no separators: `431448376033`. Eleven
  digits come from `crypto/rand`; the twelfth is a Damm check digit, which
  catches every single-digit typo and every swap of adjacent digits before
  the database is queried (tested exhaustively). Input may have white space
  around it; hyphens or spaces inside are refused.
- **Storage.** `HMAC-SHA-256(card key, number)`, where the card key is
  derived with HKDF from `AUTH_TOTP_ENCRYPTION_KEY`. The hash column has a
  unique index, so a number exists once; a new number that repeats an
  existing card is replaced while the batch is created. The hint is the last
  four digits.
- **Sealed copy** (migration 00031). Each number is also stored sealed:
  AES-256-GCM under a second key derived (HKDF, label `routevpn card numbers
  sealed v1`) from the card key, with the card's ID as additional data, so a
  sealed number cannot be copied to another card. Never in the clear. Cards
  made before 00031 have no sealed copy.
- **Serial.** Each card has a serial, its place in the batch from 1
  (`cards.serial`, unique per batch). The PDF prints it (`#00042`), the CSV
  has it, and the dashboard shows it and searches by it (`?serial=42`, or
  `#42` in the search box), so a printed card can be matched to its state.
- **Export.** The creation response has the numbers (in serial order); the
  dashboard turns it into the PDF or CSV in the browser. The creation routes
  do not accept `Idempotency-Key`, so no replay store ever holds numbers.
- **Export again.** `POST /api/v1/admin/card-batches/{batchID}/export`
  (`cards:write`) and `POST /api/v1/reseller/card-batches/{batchID}/export`
  (an active reseller, own batches) answer `{batch, cards: [{serial,
  number}], unavailable}`: the numbers of the cards that are `not_active`
  (never activated, batch approved and neither suspended nor removed).
  Activated, pending, suspended and removed cards are never exported; `unavailable` counts unused
  cards made before 00031. Each export is audited
  (`cards.numbers_exported`, with the count) and limited to 30 per hour per
  caller.

## Batches

- **Create** (one transaction: every card or none):
  - `POST /api/v1/admin/card-batches {name, plan_id, count, reseller_id?}`
    needs `cards:write`. Without `reseller_id` it is a staff batch (free).
    With it, the batch is the reseller's and its wholesale price is debited
    from the reseller's wallet (also `resellers:write`).
  - `POST /api/v1/reseller/card-batches {name, plan_id, count}`: a reseller
    buys a batch from its wallet. The answer has `balance_before_minor` and
    the wallet transaction (`balance_after`).
  - `name`: 1-100 characters. `count`: 1-10 000. The plan must be active (for
    a reseller: offered to it).
  - **No expiry.** Cards never expire with their batch; a card's term starts
    when it is activated or redeemed.
- **Approval (two people, migration 00032).** A card number is a bearer
  token and activation needs no account, so whoever makes a staff batch
  could activate its cards for themselves. A staff batch is therefore
  created **`pending`**: its cards can be neither activated nor redeemed
  (`422 invalid_card`, as for any unusable number) until a second
  administrator approves it: `POST /api/v1/admin/card-batches/{batchID}/approve
  {reason}` (`cards:write`). The creator gets `403 forbidden`; an approved
  batch `409`; a removed one `409`. The database refuses a self-approval too
  (`card_batches_not_self_approved`). To reject a pending batch, remove it.
  A pending batch cannot be suspended (`409`) and its numbers cannot be
  exported again. A reseller's batch, bought from or charged to its wallet,
  is approved when it is made; batches made before 00032 count as approved.
  Audited as `admin.card_batch_approved` (`approved_at`, `approved_by` on
  the batch).
  - **What it does not prevent:** the creator still sees the numbers once
    (to print them), so after approval they could activate one; and two
    administrators acting together can. Approval makes one person unable to
    mint working cards alone, and leaves both names in the audit log.
- **Read:** `GET /api/v1/admin/card-batches` (`cards:read`), filtered by
  `reseller_id` (a UUID, or `staff`), `status` (`pending`, `active`,
  `suspended`, `removed`; default every batch that was not removed) and `q`
  (part of the name).
  `GET .../card-batches/{batchID}`. Each batch has its plan (name and
  duration), its reseller, and its cards counted by state. Resellers see
  their own: `GET /api/v1/reseller/card-batches[/{batchID}]`.
- **Approve:** `POST .../{batchID}/approve {reason}` (`cards:write`, not
  the creator); see Approval above.
- **Suspend / reactivate:** `POST .../{batchID}/suspend {reason}` and
  `.../reactivate {reason}` (`cards:write`). A suspended batch's unused
  cards cannot be activated or redeemed; activated cards keep working.
  Only an approved batch can be suspended.
- **Remove:** `POST .../{batchID}/remove {reason}` (`cards:write`). Soft
  removal: unused cards stop working for good, the batch leaves the default
  listings and the statistics, and every record stays (cards, redemptions,
  subscriptions, wallet purchases). Not reversible from the API; a
  reseller's batch is not refunded. Removing a pending batch rejects it.

## Card states

Derived from the card, its batch and the subscription it started:

| State | Meaning |
|---|---|
| `not_active` | Not activated; it can be. |
| `pending` | Not activated; its staff batch waits for approval. |
| `active` | Activated, and its subscription is current. |
| `expired` | Activated, and its subscription has ended. |
| `suspended` | Not activated; its batch is suspended. |
| `removed` | Not activated; its batch was removed (or a legacy voucher). |

- **Cards:** `GET /api/v1/admin/cards` (`cards:read`) and `GET
  /api/v1/reseller/cards`, filtered by `reseller_id` (admin), `batch_id`,
  `status` and `q` (the full number, or its last 1-4 digits). Each card has
  its state, when it was activated, the account and subscription, and its
  resets. Never the number.
- **Statistics:** `GET /api/v1/admin/card-stats[?reseller_id=]` and `GET
  /api/v1/reseller/card-stats`: batches, cards, and cards by state, over
  batches that were not removed.

## Activation and renewal

- **Activation:** `POST /api/v1/cards/activate {code, device}`, without an
  account (rate limits `cards.activate.ip`, 10 per hour per address, and
  the fleet-wide budget of failed attempts below; both fail closed). The
  device is validated first.

  | Card | Result |
  |---|---|
  | unused, batch active | **201**: a card account, one term of the plan **starting now**, the device registered, tokens |
  | reset (`rebind_allowed_at` set) | **200** `rebound: true`: the device registered on the same account, tokens; the subscription is kept |
  | redeemed by an active card account | **200** `rebound: true`: the account signs in on this device; its previous device is revoked and its sessions end (see below) |
  | redeemed by an e-mail account | **409 `card_in_use`** |
  | redeemed by a deleted or suspended card account | **422 `invalid_card`** |
  | anything else (unknown, bad check digit, pending, suspended or removed batch) | **422 `invalid_card`** |

  A used card whose account's term has ended (after a reset or not) still
  signs the account in, but registers no device: `device` and
  `subscription` are `null`. The customer renews with another card
  (`POST /api/v1/cards/redeem`) and then registers the phone (`POST
  /api/v1/devices`), keeping the account. Before the amendment of
  2026-12-12 this was `403 subscription_required`.
- **Card accounts** (`users.kind = 'card'`) have no address (a placeholder
  in `.invalid`), no password and **one device at most**, whatever the
  plan's device limit. They receive no e-mail.
- **Renewal:** `POST /api/v1/cards/redeem {code}` (signed in; rate limits
  10 per hour per account, 30 per address; accepts `Idempotency-Key`) adds
  a new subscription or one more term of the current one to the same plan.
  An e-mail account can redeem a card too; that card is not bound to a
  device. A staff batch cannot be redeemed by the administrator who created
  it. An inactive account is refused before the number is looked up.

### Fleet-wide budget of failed attempts

The limits per address and per account do not bound a guesser with many
addresses. A second, fleet-wide limit does: every activation or redemption
that answers `422 invalid_card` (malformed, bad check digit, unknown,
pending, suspended or removed batch, already used for a renewal), from any
client, counts against one Valkey counter, `cards.failed.global`, in a
15-minute fixed window. Successes, `card_in_use`, validation errors and
refused requests do not count. The counter has two thresholds:

| Threshold | Refuses | Why |
|---|---|---|
| 250 failures in the window | `POST /api/v1/cards/activate` | Activation needs no account, so nothing else holds a guesser. |
| 1000 failures in the window | `POST /api/v1/cards/redeem` | Redemption needs a signed-in, active account and is held to 10 an hour per account, so it **continues** while activation is refused: card accounts and e-mail accounts can still renew. Refused activations do not count, so anonymous guessing alone stops at 250 (plus requests in flight); reaching 1000 takes about 75 accounts guessing at once. |

When a threshold is reached the request is refused, **before** the number is
looked up (the card is not spent), with the usual `429 rate_limited` and a
`Retry-After` until the window ends (at most 15 minutes). The check does
not use the caller's per-address or per-account allowance. Without Valkey
the request is refused with `503 service_unavailable`, like every card
limit. If the counter cannot be written after a failed attempt, the answer
stays `invalid_card` and a warning is logged (without the number).

**Values.** 250 per 15 minutes is 2.5 times the burst that fires
`RouteVPNCardGuessing` (100 in 15 minutes), so operators are warned before
customers are refused, and far above honest typos. It bounds guessing at
24 000 numbers a day through activation (96 000 with redemption): with
100 000 unused cards among 10^11 numbers, about one card every 40 days (10
days), instead of about two a day for 10 000 addresses at the per-address
limit. The values are constants in `internal/cards/cards.go`, like the
other card limits.

**Trade-off.** While the activation threshold is reached, nobody can
activate a new card: a guesser with many addresses can keep activation
refused for as long as they keep failing. This is preferred over letting
them find cards; `RouteVPNCardGlobalLimitReached` tells the operator (see
the monitoring runbook). Signed-in renewal is not affected until the
higher threshold.

### Card accounts on the mobile app

ADR-0031, amendment of 2026-12-12.

- **Signing in again.** A customer who reinstalls the app or changes phone
  activates the same card (or any card the account renewed with). The
  account's devices are revoked (`card_signin`; their peers are removed
  from the nodes), its sessions end (`card_signin`), the new device is
  registered and signed in, and `rebind_allowed_at` is cleared. Audited
  `cards.signed_in_again` (devices revoked, new device); metric event
  `signed_in_again`. Limited to 5 a day per card (`cards.signin.card`,
  fails closed). A lapsed account is signed in without a device (see the
  table above); its previous device is still revoked.
- **Profile.** `GET /api/v1/profile` gives `kind: card` and `card_last4`,
  the last four digits of the card that created the account.
- **Deletion.** `POST /api/v1/profile/delete {card_code}`: the number of
  any card the account redeemed (5 an hour per account,
  `cards.delete.user`). Another number is `422 invalid_card`; `card_code`
  from an e-mail account is `422 validation_failed`. The account is
  deleted as any other (`users.self_deleted`, method `card`); its cards
  stay redeemed and can no longer sign in.

## Reset

`POST /api/v1/admin/cards/reset {code, reason}` or `.../cards/{cardID}/reset
{reason}` (`cards:write`); `POST /api/v1/reseller/cards/reset` and
`.../cards/{cardID}/reset` (only cards from the reseller's own batches;
active reseller with 2FA). It revokes the card account's devices
(`card_reset`; their peers are removed from the nodes), ends its sessions
(`card_reset`), sets `rebind_allowed_at` and increments `reset_count`. Rate
limit: 60 per hour per caller. An unused, unknown or foreign card is `404`; a
card an e-mail account redeemed is `409`; so is a card whose subscription is
not current (ended or suspended): the reset would sign the card account out
of its only device, and it could neither register a new one nor sign in to
redeem a renewal. Such a card is left as it is; the customer renews on the
device they have, or activates a new card.

## Dashboard

The **Card Manager** (admin sidebar, `cards:read`; reseller sidebar) shows
the statistics, a bulk generation form (batch name, quantity, plan, export
format, and for staff an optional reseller; it shows the cost and the wallet
balance before and after), the batches (search, status and reseller
filters, approve, suspend, reactivate and remove with a confirmation; a
pending batch shows **Approve** to every other administrator with
`cards:write`, and its creator sees that another administrator must approve
it) and the cards
(search, state filter, reset). Exports, made in the browser from the
creation response:

- **PDF:** A4, ten bank-card-sized cards per page with cut guides. Each card
  has the RouteVPN mark, the plan's duration and name, the number inside a
  framed area to be covered with a scratch-off label, how to activate, the
  batch name and a serial.
- **CSV:** `Card Number, Batch Name, Plan, Plan Duration (Days), Status,
  Serial`. The number is written as a text formula (`="012345678901"`), so
  Excel, LibreOffice and Google Sheets keep all 12 digits and a leading
  zero; a program reading the file takes the digits between the quotes. A
  name cell that starts with `=`, `+`, `-`, `@`, a tab or a carriage return
  gets a leading `'`, so a spreadsheet shows it as text instead of running
  it as a formula.

## Audit and metrics

- Audit: `admin.card_batch_created`, `reseller.cards_bought`,
  `admin.card_batch_approved`, `admin.card_batch_suspended`, `admin.card_batch_reactivated`,
  `admin.card_batch_removed`, `cards.activated`, `cards.rebound`,
  `cards.signed_in_again`, `cards.redeemed`, `cards.reset`,
  `auth.registered` with `kind: card`, and `users.self_deleted` with
  `method: card`.
  Numbers are never logged or audited.
- `routevpn_cards_redeemed_total`, `routevpn_cards_rejected_total`
  (activations and redemptions with an unusable number; the alert
  `RouteVPNCardGuessing` fires on bursts) and
  `routevpn_cards_events_total{event}`.
- `routevpn_cards_failed_attempts_total{endpoint="activate|redeem"}`: the
  same failures by endpoint, counted against the fleet-wide budget;
  `routevpn_cards_global_limit_refused_total{endpoint}`: requests refused
  because the budget is used up (the alert
  `RouteVPNCardGlobalLimitReached` fires on any). The limiter's own
  `routevpn_ratelimit_decisions_total{rule="cards.failed.global"}` shows
  checks and backend errors.

## Tests

- `internal/cards/number_test.go`: the format; strict parsing; every
  single-digit typo and adjacent swap is rejected; keyed hashes.
- `internal/cards/failure_budget_test.go` (unit, in-memory limiter): the
  budget's values; activation refused at 250 before the lookup, without
  using the address's allowance; redemption continuing until 1000;
  redemption failures counting for activation; only `invalid_card`
  counting; failing closed; an uncounted failure still answering
  `invalid_card`.
- `internal/cards/activate_test.go` (integration, real auth and devices
  services): numbers and order, activation and its term, one device per
  card account, every rejected number, suspension, no expiry, the address
  limit, **the fleet-wide budget** (`TestFailedAttemptsHaveAFleetWideBudget`,
  `TestRedemptionHasASignedInBudget`), reset and rebind, renewal,
  statistics, **8 parallel activations of
  one card: exactly one wins**, a 10 000-card batch, and
  `TestBatchNeedsASecondAdministrator` (a pending batch's cards neither
  activate nor redeem; the creator, support and a second approval are
  refused; the approval is audited; the database refuses a self-approval).
- `migrations/card_approval_test.go`: batches made before 00032 count as
  approved; the approval constraints; rolling back removes pending batches.
- `internal/reseller/reseller_test.go`: batches, redemption, suspension,
  reactivation and removal, listings, filters and search, wallet purchases
  (also by staff for a reseller), **10 parallel redemptions: one wins**,
  rate limits, reseller-scoped resets.
- `web/src/pages/cards/export.test.ts`: the CSV and the PDF.
- The HTTP flow (`internal/app/api`) and the e2e tests cover the endpoints.
