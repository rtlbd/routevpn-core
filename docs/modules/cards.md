# Scratch Cards

- **Status:** Implemented, in `internal/cards`
  ([ADR-0031](../architecture/architecture-decisions/0031-scratch-cards-and-email-sign-in-codes.md),
  [ADR-0032](../architecture/architecture-decisions/0032-card-manager-replaces-vouchers.md),
  [ADR-0041](../architecture/architecture-decisions/0041-administrators-control-each-card.md)).
  Scratch cards replaced the legacy 26-character vouchers (migration 00030).
- **Purpose:** Prepaid 12-digit card numbers that give one term of a plan,
  activated from the app or the dashboard without an account and signing
  in like a password, with the plan's device limit; and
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
  `#42` in the search box; `#42 1234` adds the last digits, `?serial=42&q=1234`,
  to pick one card when several batches have a `#42`), so a printed card
  can be matched to its state.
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
- **Reveal one number** (ADR-0041, migration 00042, amended 2026-12-18).
  `POST /api/v1/admin/cards/{cardID}/reveal` (`cards:reveal`: superadmin
  and admin) answers `{card, number}` for a card in **any** state, so
  support can read the number of a card in use to a customer who lost it.
  - One card per request. The reason is optional: no body, `{}` or
    `{"reason": "..."}` (1-500 characters).
  - Audited as `admin.card_revealed`, with the serial, batch and state,
    and the reason when one was given; never the number.
  - Limited to 20 per hour per administrator (`cards.reveal.user`); fails
    closed without Valkey.
  - The answer has `Cache-Control: no-store`, and the route takes no
    `Idempotency-Key`.
  - The card records `revealed_at`, `revealed_by` and `reveal_count`, shown
    as "shown N times, last on …".
  - A card made before 00031 is `409 conflict` (`number_kept` is false).
  - A reseller shows one **unused** card of their own batches with `POST
    /api/v1/reseller/cards/{cardID}/reveal` (no body): another reseller's
    card is `404`, a card that is not `not_active` is `409` (an activated
    card's number signs in to the customer's account). Same limit (shared
    with the administrators' reveal), counted on the card, audited as
    `reseller.card_revealed`. Their card views still have the reveal
    fields empty.
  - Whoever reads a number can sign in as that card's account on another
    phone (the customer's phone is then signed out): see ADR-0041 and the
    threat model.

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
  - **Superadmin (ADR-0041, migration 00042).** A holder of
    `cards:approve_own` (superadmin only) makes staff batches that are
    approved when they are made: `active`, `approved_by` = the creator,
    `self_approved: true`. Audited as `admin.card_batch_created` with
    `self_approved`. A holder may also approve their own pending batch.
    The database allows `approved_by = created_by` only with
    `self_approved` (`card_batches_not_self_approved`), and
    `self_approved` only on an approved staff batch
    (`card_batches_self_approval_consistency`). An admin's batch still
    needs a second administrator. The creator still cannot redeem the
    batch's cards on their own account.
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
  the creator unless they hold `cards:approve_own`); see Approval above.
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
| `suspended` | The card itself is suspended (used or not), or it is not activated and its batch is suspended. |
| `removed` | Not activated; its batch was removed (or a legacy voucher). |

- **Cards:** `GET /api/v1/admin/cards` (`cards:read`) and `GET
  /api/v1/reseller/cards`, filtered by `reseller_id` (admin), `batch_id`,
  `status`, `serial` and `q` (the full number, or its last 1-4 digits).
  Each card has its state, when it was activated, the account and
  subscription, its resets, its suspension (`suspended_at`,
  `suspend_reason`), whether its number is kept (`number_kept`) and its
  reveals (`revealed_at`, `revealed_by`, `reveal_count`). Never the number:
  that is only revealed one card at a time (above).
- **The card's owner** (`account`, ADR-0041 amended): `{id, kind, email}`
  of the account the card was activated or redeemed on, null for a card
  never used. `kind` is `email`, `card` (signs in with the card; no
  address) or `deleted` (no address).
  - Staff see it only with `users:read` (null otherwise), with the full
    address and the account's id.
  - A reseller sees the full address and the id only when the owner is
    one of their customers (`reseller_customers`). Otherwise `id` is null
    and the address is partly hidden: the first two characters of the
    local part (one for a local part of up to three), `•••`, then `@` and
    the domain. The older `account_id` field is unchanged (v1 is
    additive), but it does not let a reseller open that account.
- **Card accounts in the user views.** `GET /api/v1/admin/users[/{userID}]`
  gives each account's `kind` (`email` or `card`). For a caller with
  `cards:read`, a card account also has `card`: the first card it redeemed
  (`id`, `serial`, `hint`, `batch_id`, `batch_name`); otherwise `card` is
  `null`.
- **Statistics:** `GET /api/v1/admin/card-stats[?reseller_id=]` and `GET
  /api/v1/reseller/card-stats`: batches, cards, and cards by state, over
  batches that were not removed.

## Suspending one card

ADR-0041, migration 00042. `POST /api/v1/admin/cards/{cardID}/suspend
{reason}` and `.../reactivate {reason}` (`cards:write`).

- **A suspended card** cannot be activated, redeemed or used to sign in
  again (`422 invalid_card`, like any unusable number), and cannot be reset
  (`409`). Its state is `suspended`.
- **Its service stops.** If the card was activated or redeemed and its
  subscription is active and current, suspending the card suspends that
  subscription in the same transaction. This needs `subscriptions:write`
  and the right to manage the account, as a suspension from the user page
  does. The reason is prefixed with "card suspended: ". The account's peers
  are revoked (`vpn.revoke_peers`, reason `subscription_suspended`), and the
  card records `subscription_suspended`.
- **Reactivating** lifts the card's suspension. It also reactivates the
  subscription if suspending the card suspended it and it is still
  suspended. If its period ran out meanwhile, it ends instead: the period
  is not paused. A suspension of the subscription made some other way is
  left alone.
- **Refused:** a card already suspended (`409`), an unused card of a
  removed batch (`409`), reactivating a card that is not suspended
  (`409`), an unknown card (`404`).
- Audited as `admin.card_suspended` (with `subscription_suspended` and the
  account) and `admin.card_reactivated` (with the subscription's result).
- Rolling back 00042 is refused while a card is suspended: the earlier
  release ignores the suspension.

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
  | anything else (unknown, bad check digit, the card suspended, pending, suspended or removed batch) | **422 `invalid_card`** |

  A used card whose account's term has ended (after a reset or not) still
  signs the account in, but registers no device: `device` and
  `subscription` are `null`. The customer renews with another card
  (`POST /api/v1/cards/redeem`) and then registers the phone (`POST
  /api/v1/devices`), keeping the account. Before the amendment of
  2026-12-12 this was `403 subscription_required`.
- **Card accounts** (`users.kind = 'card'`) have no address (a placeholder
  in `.invalid`) and no password; the card number signs them in. Their
  plan sets the device limit, as for an e-mail account (amendment of
  2026-12-18). They receive no e-mail.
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

- **Signing in again.** A customer who reinstalls the app, changes phone
  or opens the dashboard activates the same card (or any card the account
  renewed with). Since the amendment of 2026-12-18 this is a sign-in like
  a password: the account's devices and sessions are kept, the sent
  device (optional) is registered if the term is current and the plan's
  limit has room, and otherwise the answer has `device: null`. Audited
  `cards.signed_in_again` (with the new device, if any); metric event
  `signed_in_again`. Limited to 20 an hour per card (`cards.signin.card`,
  fails closed). Before that amendment the account's devices and sessions
  were revoked with reason `card_signin`, which the schema still allows
  for those rows.
- **On the web.** The sign-in page has an "E-mail | Card number" switch
  (`/card` opens it on the card tab). The dashboard sends no device and
  `X-Token-Transport: cookie`, so the refresh token is the HttpOnly cookie
  (ADR-0029); the customer then adds devices and gets QR codes and
  configuration files as on an e-mail account. The account page shows the
  card's last four digits instead of an address, and hides the password
  and two-factor panels; deletion asks for the card number.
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
active reseller). It revokes the card account's devices
(`card_reset`; their peers are removed from the nodes), ends its sessions
(`card_reset`), sets `rebind_allowed_at` and increments `reset_count`. Rate
limit: 60 per hour per caller. An unused, unknown or foreign card is `404`; a
card an e-mail account redeemed is `409`; so is a card whose subscription is
not current (ended or suspended): the reset would sign the card account out
of its only device, and it could neither register a new one nor sign in to
redeem a renewal. A suspended card is `409` as well. Such a card is left as it is; the customer renews on the
device they have, or activates a new card.

## Dashboard

The **Card Manager** (admin sidebar, `cards:read`; reseller sidebar) shows
the statistics, the batches and the cards; staff can narrow all three to one
reseller or to staff batches.

- **Make cards** opens a form: quantity, plan, for staff an optional
  reseller, an optional batch name, and the export format. When a wallet
  pays it shows the cost and the balance after, or the balance now when it is
  too low. The API needs a batch name, so an empty one is filled in by the
  dashboard in English, as it is printed on the cards: `Batch 23 Dec 2026
  14:35`, or `Single 23 Dec 2026 14:35` for one card (the browser's time).
  Several cards are saved as a file at once. One card shows its number,
  large, with a copy button; its PDF is saved only on request.
- **Batches:** search and status filter; each row shows how many of its
  cards are used (active or expired) out of all. A pending batch shows
  **Approve** to every other administrator with `cards:write`, and its
  creator sees that another administrator must approve it, unless they hold
  `cards:approve_own`. A row opens the batch: its counts, when a staff batch
  was approved ("approved by its creator" for a self-approved one), its
  unused cards as PDF or CSV again, its cards, and suspend, reactivate and
  remove with a reason.
- **Cards:** search by number, last digits, `#serial` or `#serial
  last-digits`; state filter. A row opens the card: its state and dates, its
  owner's address or "Card account", linking to the account, and what can be
  done with it: reset, suspend and reactivate with a reason, and **Show
  number** with `cards:reveal` (one tap shows the grouped number with a copy
  button and "shown N times", and forgets it when closed).

Resellers see the same page for their own batches, with their customers'
addresses linking to the customer, partly hidden addresses for anyone else,
and **Show number** on unused cards. They cannot suspend or remove.

The admin **Users** list labels card accounts ("Card account · #00042 ·
•••• 1234" and the batch); a card account's page is titled the same way and
has a **Scratch card** panel with the card's state, plan dates, resets,
reveals and actions. Exports, made in the browser from the creation
response:

- **PDF:** A4, 60 cards of 48 × 18 mm per page (4 × 15), edge to edge with
  dashed tear lines between them. Each card has the app's logo, the plan's
  name and duration, the number in groups of four in a white area
  (40 × 6.6 mm) to be covered with a scratch-off layer, and below it the
  batch name and the serial, which stay readable. Print it at 100 % scale
  ("actual size"); the lines are only printed, so perforating or cutting is
  a separate step. Card text is English whatever the dashboard's language.
  A name that does not fit is shortened with "...", and characters outside
  Latin-1 (Bangla) are left out: about 9–14 characters fit for the plan and
  35 for the batch.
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
  `admin.card_batch_removed`, `admin.card_revealed`, `admin.card_suspended`,
  `admin.card_reactivated`, `cards.activated`, `cards.rebound`,
  `cards.signed_in_again`, `cards.redeemed`, `cards.reset`,
  `auth.registered` with `kind: card`, and `users.self_deleted` with
  `method: card`.
  Numbers are never logged or audited.
  `routevpn_cards_events_total{event}` also counts `number_revealed`,
  `card_suspended` and `card_reactivated`.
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
  services): numbers and order, activation and its term, sign-in with and
  without a device up to the plan's device limit, every rejected number, suspension, no expiry, the address
  limit, **the fleet-wide budget** (`TestFailedAttemptsHaveAFleetWideBudget`,
  `TestRedemptionHasASignedInBudget`), reset and rebind, renewal,
  statistics, **8 parallel activations of
  one card: exactly one wins**, a 10 000-card batch, and
  `TestBatchNeedsASecondAdministrator` (a pending batch's cards neither
  activate nor redeem; the creator, support and a second approval are
  refused; the approval is audited; the database refuses a self-approval).
- `internal/cards/control_test.go` (integration): a superadmin's batch is
  active when made and self-approved, and an admin's is not; reveal
  (forbidden without `cards:reveal`, reason required, unknown card, unused
  and active cards, the audit has the reason and no number, a card without a
  sealed copy, the 21st reveal in an hour is limited); suspending an unused
  card; suspending an active card suspends its subscription, enqueues the
  peers' revocation, refuses sign-in and reset, and reactivating restores
  it but leaves a suspension made elsewhere alone; `AccountCards`.
- `migrations/card_full_control_test.go`: grants, constraints, rolling back
  refused while a card is suspended, rolling back forgets the approver of
  self-approved batches, up/down/up.
- `migrations/card_approval_test.go`: batches made before 00032 count as
  approved; the approval constraints; rolling back removes pending batches.
- `internal/reseller/reseller_test.go`: batches, redemption, suspension,
  reactivation and removal, listings, filters and search, wallet purchases
  (also by staff for a reseller), **10 parallel redemptions: one wins**,
  rate limits, reseller-scoped resets.
- `web/src/pages/cards/export.test.ts`: the CSV and the PDF.
- `web/src/pages/cards/manager/shared.test.ts`: the search box's parsing
  (`#42 1234`).
- The HTTP flow (`internal/app/api`) and the e2e tests cover the endpoints.
