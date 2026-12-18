# ADR-0041: Administrators see and control each scratch card

- **Status:** Accepted
- **Date:** 2026-12-17
- **Amends:** [ADR-0031](0031-scratch-cards-and-email-sign-in-codes.md),
  [ADR-0032](0032-card-manager-replaces-vouchers.md) (the amendments of
  migrations 00031 and 00032)

## Context

ADR-0031 and ADR-0032 kept an administrator away from card numbers. The
Card Manager lists each card's serial, last four digits and state, but
never the number. A number is shown once, when its batch is made, and
again only through the audited export, which returns the unused
(`not_active`) cards of a whole batch. ADR-0032's approval rule also means
two administrators are needed for every staff batch.

Support and operations showed three gaps (2026-12-17):

- **Support cannot read a number back.** A customer who lost the printed
  card, or whose scratch-off label tore, cannot activate again on a new
  phone, and the shop may no longer have the file. An administrator can
  find the card (serial, last digits, account), but cannot tell the
  customer the number. This is true even while the card is in use, which
  is when it is needed.
- **One card cannot be stopped.** Only a whole batch can be suspended, and
  a batch suspension leaves activated cards working. A card reported stolen
  or misused, or found with a chargeback, cannot be stopped without
  suspending the account's subscription by hand. The card can still sign in
  again on another phone afterwards.
- **The superadmin waits for approval.** The operator who owns the service
  needs a second administrator for every staff batch, even with no other
  administrator on duty.

Two further needs come from support: finding the account behind a card,
and seeing in the Users list which accounts are card accounts.

The product decided (2026-12-17) that superadmin and admin can see the
full number of any card, in any state, and that a superadmin's batches need
no approval.

## Decision

1. **Reveal, one card at a time.** `POST /api/v1/admin/cards/{cardID}/reveal
   {reason}` returns `{card, number}`. It needs the new permission
   `cards:reveal`, granted to superadmin and admin (not support or
   finance). It works in every card state. The reason (1–500 characters)
   is audited as `admin.card_revealed`. The audit entry also records the
   serial, the batch and the state, but never the number.
   - It is limited to 20 per hour per administrator
     (`cards.reveal.user`), and fails closed without Valkey. That is
     enough for support, but not for copying a batch, which the audited
     export already covers for unused cards.
   - The card keeps `revealed_at`, `revealed_by` and `reveal_count`. The
     dashboard shows "shown N times, last on …" before the next reveal.
   - The response carries `Cache-Control: no-store` and is not idempotent
     (no replay store holds the number). The dashboard keeps it out of the
     query cache (`gcTime: 0`) and forgets it when the dialog closes.
   - A card made before 00031 has no sealed copy: `409 conflict`.
2. **Superadmin batches are approved when made.** A new permission,
   `cards:approve_own`, is granted to superadmin only. A staff batch made
   by a holder is created `active`, with `approved_by` set to its creator
   and `card_batches.self_approved` set. A holder may also approve their
   own pending batch.
   - The database constraint `card_batches_not_self_approved` now allows
     `approved_by = created_by` only with `self_approved`.
     `card_batches_self_approval_consistency` allows `self_approved` only
     on an approved staff batch.
   - An admin's batch still needs a second administrator, as in
     ADR-0032.
   - The creator of a staff batch still cannot redeem its cards on their
     own account (unchanged).
   - The creation is audited (`admin.card_batch_created`) with
     `self_approved`.
3. **Suspend one card.** `POST /api/v1/admin/cards/{cardID}/suspend
   {reason}` and `.../reactivate {reason}`, with `cards:write`.
   - **What a suspended card cannot do:** be activated, redeemed or used to
     sign in again (`422 invalid_card`, the same answer as any unusable
     number). It cannot be reset either (`409`).
   - **When the card's subscription is active and current:** the
     subscription is suspended in the same transaction through the
     subscriptions service. That service checks `subscriptions:write` and
     the right to manage the account. The account's peers are revoked
     (`vpn.revoke_peers`, reason `subscription_suspended`), so the VPN
     stops.
   - The card records `subscription_suspended`, so reactivating the card
     lifts exactly that suspension. If the subscription was suspended some
     other way, or has been reactivated meanwhile, it is left alone.
   - The new card state is `suspended`, for unused and used cards alike.
   - Audited as `admin.card_suspended` and `admin.card_reactivated`, with
     the account. Metric event: `card_suspended` / `card_reactivated`.
4. **Card accounts are visible.** Admin user views carry `kind` (`email` or
   `card`).
   - For callers with `cards:read`, a card account's view also carries
     `card`: the first card the account redeemed (serial, last four digits,
     batch).
   - The Users list labels card accounts ("Card account · #00042 · ••••
     1234", with the batch). The user page shows the card and its actions.
   - The card list links each used card to its account.
   - The search box accepts `#42 1234` (a serial with last digits), next
     to `#42`, the last digits and the full number.

Migration 00042 adds the columns, the constraints and the two permissions.
It is expand-only: the previous release reads none of the new columns.

## Consequences

- Support can read a number to a customer, and can stop one card and its
  service, without touching the rest of the batch.
- **An admin can now see the number of any card, including an active
  one**, and so can sign in as that card's account on another phone. That
  phone takes the account's only device slot: the customer's phone is
  signed out. ADR-0031's "staff never see a number after printing" no
  longer holds.
  - What bounds it: the permission (superadmin and admin only), the
    reason, the audit entry, the rate limit and the visible reveal count.
  - It is a trust decision, not a technical barrier. The threat model
    records it.
- **A superadmin can mint working cards alone.** This removes ADR-0032's
  two-person rule for that role. An admin still needs a second person. The
  audit log and `self_approved` keep it visible.
- A suspension does not stop the subscription's clock: the period keeps
  running while the card is suspended, as with any suspended subscription.
  Reactivating after the end date ends the subscription instead of
  reactivating it.
- The previous release ignores `suspended_at`. After a rollback to it, a
  suspended card would work again. Rolling back 00042 is therefore refused
  while a card is suspended. It also forgets the approver of self-approved
  batches (the audit log keeps it), because the old constraint cannot name
  the creator.
- Existing behaviour stays as it was:
  - batch suspension, removal and export;
  - reset;
  - the reseller's view (resellers get no reveal fields and no access to
    the new routes).

## Alternatives considered

- **Show the number in the card list for every card.** Rejected: one page
  would show hundreds of bearer tokens, cached in the browser and visible
  over a shoulder. Asking for one card at a time, with a reason, keeps
  each exposure deliberate and audited.
- **Reveal only unused cards** (like the export). Rejected: support needs
  the number most often for a card already in use, whose customer lost it.
- **Let support read numbers.** Rejected: support handles the most
  conversations and needs the serial and the last digits, not the number.
  An admin can reveal when it is really needed.
- **Keep approval for superadmin batches, with a "break glass" override.**
  Rejected: a superadmin already holds every other permission, including
  roles. A second step would only slow the one operator who can grant it
  to themselves anyway.
- **Suspend the account instead of the card.** Already possible, and kept.
  An account can have several cards, though, and suspending it does not
  stop the card from signing in again. The card is the unit that is sold,
  lost and reported.

## Amendment (2026-12-18): one-click reveal and the card's owner

Operators found the reason prompt slowed every support call without
adding much: the audit entry already says who showed which card and when.
Resellers asked to see which of their cards were sold and to whom, and to
read an unused card's number without exporting the whole batch.

1. **The reason is optional.** `POST /api/v1/admin/cards/{cardID}/reveal`
   takes no body, `{}` or `{"reason": "..."}`. The audit entry
   (`admin.card_revealed`) records the reason only when one was given.
   Everything else in decision 1 stays: `cards:reveal`, 20 per hour per
   user (failing closed), the reveal count, `no-store`, no replay. The
   dashboard shows the number in one click.
2. **Resellers show their own unused cards.**
   `POST /api/v1/reseller/cards/{cardID}/reveal` returns the number of one
   `not_active` card of the caller's batches. Another reseller's card is
   `404`; any card that is not unused is `409`. It shares the 20-per-hour
   limit, counts on the card, and is audited as `reseller.card_revealed`.
   The reseller already received these numbers when the batch was made and
   can export them again, so this exposes nothing new. An activated card's
   number signs in to the customer's card account, so it stays with
   administrators.
3. **Card listings show the owner.** Each card carries `account`
   (`{id, kind, email}`, null for a card never used):
   - Staff see it only with `users:read`, with the full address and the
     account's id.
   - A reseller sees the full address and the id only for their own
     customers (`reseller_customers`). For anyone else who redeemed one of
     their cards, `id` is null and the address is partly hidden
     (`ra•••@gmail.com`). A card account shows as `card`, a deleted one as
     `deleted`, both without an address.

Consequences: the audit trail of a reveal may lack a reason, so a review
of `admin.card_revealed` relies on who, when, which card and how often. A
reseller learns the masked address of a stranger who redeemed one of their
cards, which is less than the person gave the reseller's shop by buying
the card. Suspend, reactivate and reset still require a reason. No
migration: the data already exists.
