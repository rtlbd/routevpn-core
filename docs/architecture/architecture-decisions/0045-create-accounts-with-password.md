# ADR-0045: Staff and resellers create accounts with a password, and can sell a plan at once

- **Status:** Accepted
- **Date:** 2026-12-18

## Context

Staff (`POST /api/v1/admin/users`) and resellers
(`POST /api/v1/reseller/customers`) could only **invite**: the Core made an
account without a password and e-mailed a link to choose one. Only after the
customer opened the e-mail, chose a password and so confirmed the address
could the account be sold a plan (a reseller's sale needs an active
account). In a shop this does not work: the customer stands at the counter,
pays in cash or by mobile money, and wants to leave with a working account.
Many customers do not read e-mail at all.

The product owner asked (2026-12-18) for creation with name, e-mail and
password in one step, for superadmins, admins and resellers, with an
optional plan sold at the same time.

## Decision

- **Both endpoints take optional `name`, `password` and a plan.** Without
  `password` nothing changes: the invitation is sent as before (the name is
  kept). The endpoints and their responses stay the same; v1 stays
  additive.
- **With a password the account is `active` at once and its address counts
  as confirmed** (`email_verified_at` set at creation): the administrator or
  reseller who typed it vouches for it, as they vouch for the customer in
  person. The password policy is the one for registration
  (`auth.ValidatePassword`) and the hash is made the same way. The customer
  signs in at once and can use everything a confirmed account can (two-factor
  setup, passkeys). The database's rule that an active account has a
  confirmed address (`users_active_requires_verified`) stays, so no
  migration is needed; suspension and reactivation behave as for any
  confirmed account.
- **No e-mail is sent about the password.** The person who created the
  account hands the sign-in details to the customer (the dashboard shows
  them once, with a copy button). The password is never logged, audited,
  returned or kept by the dashboard after the dialog closes.
- **The idempotency store keeps a keyed hash of the request.** It used to
  keep a plain SHA-256 of the body, which for these requests would let
  anyone with a database copy test password guesses far faster than the
  Argon2id hash allows. The request hash is now an HMAC-SHA256 under a key
  derived with HKDF from `AUTH_TOTP_ENCRYPTION_KEY` (info `routevpn
  idempotency request hash v1`), for every endpoint. A retry sent across
  the upgrade, or across `admin rotate-totp-key`, with a key used before
  is refused as a different request; use a new key.
- **Only with a password, a plan can be started in the same transaction.**
  - Staff choose `paid` (a payment received by other means: exactly what
    `POST /api/v1/admin/payments` records, invoice and receipt included;
    `payments:write`) or `free` (a grant like
    `POST /api/v1/admin/subscriptions`; `subscriptions:write`).
  - A reseller sells one term of an offered plan from the wallet, exactly
    like `POST /api/v1/reseller/customers/{userID}/subscriptions`.
  - Any failure (address taken, missing permission, weak password, a used
    reference, not enough balance) creates nothing. Each part is audited
    with its existing entry; the account with `admin.user_created`
    (`method`: `password` or `invite`) or `reseller.customer_created`
    (the invitation keeps `reseller.customer_invited`).
- **`POST /api/v1/admin/users` accepts `Idempotency-Key`**, so a retried
  paid sale is not recorded twice. The reseller endpoint already did.
- **Created accounts are never claimable.** Only an unverified account that
  is still `pending_verification` can be claimed by registration (ADR-0031);
  a confirmed one cannot. The owner of the address can take it over with a
  password reset, which proves the inbox and ends every session (and the
  creator's knowledge of the password with it), unless two-factor
  authentication was turned on in the meantime (see the threat model, A27).
- No migration: the display name already lives in `user_profiles`.

## Consequences

- A shop can create and sell in one step, without e-mail.
- The creator knows the customer's first password. Nothing forces a change
  yet (see the threat model, T65 and A27). The dashboard tells the creator
  to give it only to the customer.
- A reseller or an administrator can create an account for an address they
  do not control, and it counts as confirmed. The address's owner can take
  it over with a password reset, and cannot register it again until then;
  the rate limit (resellers: 50 an hour) and the audit entries make this
  visible. Receipts for a paid sale go to that address.
- Follow-ups: a forced password change at first sign-in; e-mailing the
  sign-in details on request; bulk creation.

## Alternatives considered

- **Keep invitations only and send them by SMS or WhatsApp.** Needs a
  messaging provider the Core does not have, and the customer still has to
  act before the sale.
- **Create the account `active` with an unconfirmed address.** Needs a
  migration that drops `users_active_requires_verified`, and the
  verification e-mails and codes go only to accounts that can still be
  claimed, so these accounts could never confirm their address (and so
  never set up two-factor authentication) except through a password reset;
  reactivating a suspended one would make it claimable. Rejected by the
  product owner (2026-12-18) in favour of the creator's word.
- **Create the account `pending_verification` with a password.** It could
  not be sold a plan (sales need an active account) and could be claimed by
  someone registering the same address (ADR-0031), so the shop's customer
  could lose it.
- **Separate endpoints (`POST /admin/users/with-password`).** Two endpoints
  doing the same thing; the optional fields keep one endpoint and one
  audit trail.
- **Create the account, then sell with a second request.** A failed sale
  (balance, reference) would leave an account without the plan the
  customer paid for; one transaction avoids it.
