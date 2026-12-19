# ADR-0046: One-step reseller creation, every active plan, and optional 2FA for resellers

- **Status:** Accepted
- **Date:** 2026-12-19

## Context

Making someone a reseller took several separate steps: the person had to
have an account (register and confirm, or be created by staff), an
administrator then found the account by its exact address, made it a
reseller, credited the wallet in a second action, and could only offer the
plans that had a reseller price in the wallet's currency. A new reseller
then met a page that refused everything until they set up two-factor
authentication, with a link to their account page and no guidance. The
owner asked for this to be easy, for resellers to sell any available plan,
and for two-factor to be optional for resellers.

## Decision

1. **One step.** `POST /api/v1/admin/resellers` accepts either `user_id`
   (an existing account, as before) or `account {email, password, name?}`
   (a new account created exactly as `POST /api/v1/admin/users` with a
   password, ADR-0045, which also needs `users:create`), and an optional
   `deposit {amount_minor, reason}` recorded as an ordinary wallet `credit`.
   The account, the `reseller` role, the wallet and the deposit are made in
   one transaction; any failure creates nothing. The request stays
   idempotent (`Idempotency-Key`).
2. **Every active plan.** A reseller is offered, in this order of
   precedence (`price_source`): its own price (`custom`), the plan's default
   reseller price in the wallet's currency (`default`, set in the price
   manager), or, for an active public plan with a price in that currency,
   that price as both the wholesale and the suggested retail price
   (`retail`: no margin). All prices are set in the price manager (and per
   reseller on its page); there is no separate discount setting.
   Non-public plans are still offered only with a reseller price.
3. **Two-factor optional for resellers.** The `/api/v1/reseller` endpoints
   no longer require a two-factor session. The dashboard opens the reseller
   area at once and shows a banner offering a guided set-up (authenticator
   app or passkey). Staff endpoints are unchanged and still require it.
4. **Finding resellers.** `GET /api/v1/admin/resellers` gains search (shop
   name or e-mail), filters (status, zero balance, currency), sorting and
   cursor pagination (it used to stop at 200), `GET …/summary` gives the
   counts for the overview, and every reseller view carries the account's
   e-mail. `GET …/default-plans?currency=` previews what a new reseller
   would be offered. No schema migration.

## Consequences

- An administrator makes a working reseller with money and plans in one
  dialog and hands over the sign-in details.
- A plan without a reseller price is sold to resellers at its normal price
  (no margin) until staff set a reseller price in the price manager; the
  dashboard shows where each price comes from and links to the price
  manager.
- **Risk accepted by the owner:** a reseller's password alone now reaches
  the wallet and the card numbers of its batches (threat model T66, A28).
  The loss is bounded by the prepaid balance, rate limits and the audit
  log; staff can suspend a reseller at once. Requiring two-factor again is
  a small change if needed.
- The tests that asserted `mfa_enrollment_required` on reseller endpoints
  now assert that a reseller without two-factor is allowed and a
  non-reseller is still refused.

## Alternatives considered

- **A server-wide discount percentage** (`RESELLER_DEFAULT_DISCOUNT_PERCENT`)
  for plans without a reseller price: built first, then dropped by the
  owner; it split price control between configuration and the price
  manager and needed a restart to change. Prices are set in the price
  manager only.
- **Offer only plans with a reseller price**: keeps every offer priced
  deliberately, but the owner wanted every available plan sellable.
- **Keep two-factor for showing and exporting card numbers only**, or a
  per-reseller "two-factor required" switch: safer for card numbers; the
  owner chose fully optional.
- **A "make reseller" button on the user page**: shown in the prototype,
  dropped by the owner; everything starts from the Resellers page.
