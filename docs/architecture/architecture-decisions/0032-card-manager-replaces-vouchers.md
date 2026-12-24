# ADR-0032: Scratch cards replace vouchers; the card manager

- **Status:** Accepted; amended by [ADR-0041](0041-administrators-control-each-card.md) (administrators can reveal one card's number; a superadmin's staff batches are approved when made)
- **Date:** 2026-12-11
- **Amends:** [ADR-0031](0031-scratch-cards-and-email-sign-in-codes.md)

## Context

ADR-0031 added scratch cards as a kind of voucher batch, next to the legacy
26-character vouchers. Selling showed that one kind of prepaid code is
enough, and the product asked (2026-12-11) for:

1. The legacy voucher system removed: scratch cards are the only prepaid
   codes, with no voucher left in the dashboard or the API.
2. Card numbers as 12 continuous digits (`431448376033`), no separators.
3. A **Card Manager** for staff: statistics (batches, cards, not active,
   active, expired), bulk generation with a PDF or CSV export, filters by
   reseller, batch and state, and batch suspension and removal.
4. No expiry on batches: a card's term starts when it is activated.
5. The cost and the wallet balance before and after a reseller purchase.

## Decision

- **One module.** `internal/vouchers` becomes `internal/cards`; the tables
  become `card_batches` and `cards`; the API, permissions (`cards:read`,
  `cards:write`), error code (`invalid_card`), notification template
  (`card_redeemed`), subscription source (`card`), wallet transaction kind
  (`card_batch`) and metrics (`routevpn_cards_*`) are renamed. Rows of the
  append-only wallet ledger written before keep `voucher_batch`.
- **Legacy vouchers are removed, softly.** Migration 00030 marks every
  voucher batch removed: its codes stop working, and the codes, the
  subscriptions they started and the wallet purchases stay for the records.
  The API no longer parses 26-character codes at all. Unused legacy codes a
  reseller bought are not refunded automatically (adjust the wallet).
- **Numbers:** exactly 12 digits, strictly parsed (white space around them
  is ignored, separators are refused). The format, the Damm check digit and
  the keyed hash are those of ADR-0031, and the HKDF label is unchanged, so
  cards made before keep working (they were stored without separators).
- **Batches** have a name and no expiry (legacy batches keep their date,
  which still applies to them). They hold 1 to 10 000 cards, inserted in one
  statement with UUIDv7 IDs (creation order).
- **Suspension** stops a batch's unused cards until it is reactivated.
  **Removal** is soft (`removed_at`): unused cards stop for good, the batch
  leaves default listings and statistics, records stay. A batch revoked
  before 00030 becomes suspended, so it can be reactivated.
- **Card states** are derived, not stored: `not_active`, `active` (its
  subscription is current), `expired` (its subscription ended),
  `suspended`, `removed`. Statistics and per-batch counts are computed with
  one aggregate query each, from the same expression.
- **Staff can issue a batch to a reseller** (`reseller_id`), debiting the
  reseller's wallet at its wholesale price; this needs `cards:write` and
  `resellers:write`. Purchases answer the balance before and after.
- **Exports are made in the browser** (PDF with jsPDF, loaded only when
  needed; CSV), from the creation response. The PDF prints ten
  bank-card-sized cards per A4 page with the RouteVPN mark, the plan's
  duration, and the number in a framed area meant for a scratch-off label.

- **Amendment (migration 00031): serials and exporting again.** A reseller
  who lost the file could not tell printed cards apart (the last four
  digits repeat within large batches) nor print the unused ones again.
  Each card now has a serial (its place in the batch, printed as `#00042`,
  shown and searchable in the dashboard), and each number is also stored
  sealed with AES-256-GCM under a key derived from the card key (the card's
  ID is the additional data). `POST …/card-batches/{batchID}/export` returns
  the numbers of the batch's `not_active` cards only, audited and rate
  limited; it needs `cards:write` for staff. Cards made before 00031 have
  no sealed copy and cannot be exported. Trade-off: a copy of the database
  together with `AUTH_TOTP_ENCRYPTION_KEY` now reveals unused cards (before,
  it allowed only guessing numbers against the hashes); that key already
  protects TOTP secrets and must be kept apart from database backups.

- **Amendment (migration 00032): a second administrator approves staff
  batches.** A card number is a bearer token and activation is anonymous,
  so an administrator with `cards:write` could make a staff batch (free)
  and activate its cards for themselves; the server cannot tell their
  activation from a customer's. A staff batch is now created `pending`:
  its cards are unusable (`invalid_card`) until another administrator with
  `cards:write` approves it (`POST …/card-batches/{batchID}/approve`,
  audited). The creator cannot approve it, which the API (`403`) and a
  database constraint both enforce. A reseller's batch is paid from its
  wallet and is approved when made; batches made before 00032 count as
  approved. Rolling back 00032 removes batches still pending, so none
  becomes usable unapproved. Limits: the creator still receives the
  numbers once (to print them), and two administrators together can still
  mint usable cards; approval removes the one-person path and records both
  people. Alternatives rejected: forbidding activation by staff accounts
  (activation needs no account, so it proves nothing) and withholding the
  numbers until approval (the printing flow, which works from the creation
  response, would need the server to hand out numbers later, which ADR-0031
  avoids except for the audited re-export).

- **Amendment (2026-12): small cards.** The PDF prints 60 cards of
  48 × 18 mm per A4 page instead of ten bank-card-sized ones, edge to edge
  with tear lines, like the prepaid cards sold in shops. The card carries
  the app's logo, the plan, the number, the batch name and the serial; the
  instructions are gone, for lack of room. The dashboard's IBM Plex fonts
  are embedded in the file, because the standard Courier is hard to read at
  this size. Still made in the browser, with no new dependency.

## Consequences

- One prepaid flow to explain, support and secure.
- A lost export can be downloaded again, for the cards still not active
  (since 00031). Cards made before 00031 cannot be.
- The PDF's fonts cover Latin-1 only: Bangla batch or plan names are
  left out of the printed card (they stay in the CSV and the dashboard).
- Rolling back 00030 refuses once a `card_batch` wallet purchase exists.
- Clients that used `/api/v1/vouchers/redeem`, `/api/v1/admin/voucher-batches`
  or `/api/v1/reseller/voucher-batches` must move to the card endpoints; the
  error code `invalid_voucher` is now `invalid_card`.

## Alternatives considered

- **Keeping vouchers next to cards.** Rejected by the product decision.
- **Deleting legacy rows.** It would break the foreign keys of
  subscriptions, redemptions and the append-only wallet ledger, and lose
  history.
- **Server-side PDF generation.** It needs the plain numbers on the server
  after the creation transaction, which ADR-0031 rules out.
- **Storing card states.** A stored "expired" state would need a job to keep
  it true; deriving it from the subscription cannot drift.
