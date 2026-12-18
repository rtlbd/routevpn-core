# ADR-0031: Scratch cards bound to one device, and e-mail sign-in codes

- **Status:** Accepted; amended by [ADR-0032](0032-card-manager-replaces-vouchers.md) (vouchers removed, numbers without separators, the card manager), by the amendment of 2026-12-12 below (the mobile app) and by the amendment of 2026-12-13 below (a code makes its user the owner of an unconfirmed account), and by [ADR-0041](0041-administrators-control-each-card.md) (administrators can see a card's number and suspend one card), and by the amendment of 2026-12-18 below (a card signs in on the web, and the plan sets the device limit)
- **Date:** 2026-12-11

## Context

The app is sold in two ways:

- **Prepaid cards**, like a phone scratch card, sold by resellers in shops.
  The buyer has no account and may have no e-mail address. They type the
  card number into the app and expect it to work. A card is for **one
  device**.
- **Online**, to customers who have an e-mail address but do not want a
  password.

Until now a customer needed an e-mail account with a verified address and
a password, signed in, and redeemed a voucher. A voucher is 26 characters
(128 bits), which is too long to print on a scratch card and type on a
phone.

Product decisions (2026-12-11):

1. A card has **12 digits**.
2. A card's term starts **when it is activated** in the app, not when it
   was made.
3. A card works on **one device**. If the customer loses the device or
   reinstalls the app, **the reseller that sold it, or an administrator,
   resets it**; then it can be activated once more on a new device.
4. E-mail customers sign in with a **one-time code** sent to their address.

## Decision

### Scratch cards

- **A card is a voucher in a batch of kind `card`.** Administrators and
  resellers create card batches the same way as voucher batches (`kind:
  "card"`); everything else about batches (plan, expiry, wallet debit,
  listing, revocation) is unchanged.
- **Number.** 11 random digits and a Damm check digit, shown as
  `1234-5678-9012`. The check digit catches every single-digit typo and
  every swap of adjacent digits before the database is queried.
- **Storage.** 11 digits are about 36.5 bits: a plain SHA-256 could be
  reversed by trying every number. Card numbers are stored as an
  HMAC-SHA-256 under a key derived with HKDF from the TOTP encryption key
  (`AUTH_TOTP_ENCRYPTION_KEY`, label `routevpn voucher card numbers v1`). A
  copy of the database alone does not reveal unused cards.
- **Activation** (`POST /api/v1/cards/activate`, no account). The request
  carries the card number and the device, with the public key the app
  generated (ADR-0007). In one transaction:
  - an **unused** card creates a *card account*, grants it the customer
    role, starts one term of the card's plan now (`subscriptions.Fulfil`),
    marks the card redeemed by that account, registers the device and
    starts a session: the answer holds the tokens;
  - a card that was **reset** registers the new device on the same account
    and signs it in (the subscription is kept);
  - a card that is **bound** already is `409 card_in_use`;
  - every other number is the usual `422 invalid_voucher`.

  The device is validated before the card is looked up, so a bad request
  cannot tell whether a number is valid, and a failed activation does not
  spend the card.
- **Card accounts** (`users.kind = 'card'`) have no e-mail address and no
  password. Their address is a placeholder in the reserved `.invalid`
  domain (RFC 2606), like anonymised accounts, so every existing query that
  expects an address keeps working and nothing is ever sent: notification
  delivery and the auth mailer skip `.invalid` addresses, and no one can
  register an address there. A card account has **at most one active
  device**, whatever its plan allows; device registration enforces it.
- **Renewal.** A signed-in card account redeems another card (or voucher)
  with `POST /api/v1/vouchers/redeem`, which accepts card numbers. An
  e-mail account may also redeem a card as time; such a card is not bound
  to a device and cannot be reset.
- **Reset** (`POST /api/v1/admin/cards/reset`, `vouchers:write`; `POST
  /api/v1/reseller/cards/reset`, only the reseller's own batches). In one
  transaction it revokes the card account's devices (reason `card_reset`;
  their peers are queued for removal), ends its sessions (`card_reset`) and
  sets `vouchers.rebind_allowed_at`. The next activation of the same number
  binds the new device and clears it. `reset_count` records how many resets
  a card had.

### E-mail sign-in codes

- `POST /api/v1/auth/email-code {email}` always answers `202`. It queues a
  job with the address only. The worker makes a 6-digit code, stores its
  hash (replacing the address's previous code) and e-mails it (as ADR-0012:
  the API never sees the code).
- `POST /api/v1/auth/email-code/verify {email, code}` returns tokens. A code
  is valid 10 minutes, once, for 5 attempts. An address without an account
  gets a customer account, verified by the code. An unverified account is
  verified.
- **Accounts that hold any permission or use two-factor authentication get
  no code**: a code sent to a mailbox must not bypass their password and
  second factor. They keep signing in with their password.
- Password sign-in is unchanged; an account may use both.

## Consequences

- A shop customer gets a working VPN from a card number alone, and the
  card stays on the device that activated it.
- **Guessing unused cards.** There are 10^11 card numbers. With N unused
  cards in circulation, one guess in 10^11/N finds one: one in a million
  for 100 000 unused cards. Activation is limited to 10 per hour per
  client address and fails closed; `routevpn_vouchers_rejected_total`
  shows guessing. A large botnet could still find some cards over time.
  If that happens, the next steps are a global limit on failed
  activations, or cards that are only usable once the reseller marks them
  sold. Neither is built.
- **Losing the TOTP encryption key** now also makes every unused card
  unusable (its hash can no longer be computed). That key was already
  critical (it disables every authenticator); its backup now protects the
  cards too. Rotating it would need the cards re-hashed, which is not
  possible without their numbers: rotation would have to keep the old key
  for card numbers.
- A reseller can reset its own cards any number of times (limited to 60
  resets an hour per reseller). Resets are audited with their reason and
  counted per card.
- **E-mail codes** move the security of an e-mail account to its mailbox,
  as password reset links already did.
- Rolling back migration 00029 refuses while card accounts exist.

## Alternatives considered

- **Longer cards (16 digits).** Safer against guessing, but the product
  chose 12 digits for typing on a phone. Kept as an option: the format is
  checked by length and check digit, so 16-digit cards could be added as
  another kind.
- **A dedicated secret for the card key.** Cleaner separation, but every
  deployment would need a new secret file and its backup. HKDF with its own
  label gives an independent key from an existing secret.
- **Cards as passwords** (the number signs in on any device). Rejected by
  the product decision: one device per card.
- **Letting the customer move a card themselves** (for example once a
  month). Rejected: resets go through the seller or support, who can check
  who is asking.
- **E-mail magic links** instead of codes. A link opens the browser, not
  the app, on many phones; a code works everywhere.

## Amendment (2026-12-12): what the mobile app needs

The Android app (`routevpn-android`) signs customers in with an e-mail
address or a card, on a phone, without the dashboard. Its account screens
were not released yet, so no client depended on the earlier behaviour.
The product owner approved these changes:

1. **A card signs its account in again on another device.** Activating a
   card that an active card account redeemed (the card that created it, or
   one it renewed with) signs that account in on the calling device: the
   account's devices are revoked (reason `card_signin`; their peers are
   removed from the nodes) and its sessions end, so the account still has
   one device. The answer is `200` with `rebound: true`, as after a reset.
   This **reverses** two alternatives rejected above, "cards as passwords"
   and "letting the customer move a card themselves": without it, a
   customer who reinstalls the app or changes phone loses the account until
   the seller resets the card. The number is the credential, as it already
   was for the first activation. Limits: 5 sign-ins a day per card
   (`cards.signin.card`), on top of the activation limits. A card on an
   e-mail account stays `409 card_in_use`; one of a deleted or suspended
   card account is `invalid_card`. Resets keep working as before. If the
   account's term has ended, the card still signs it in but registers no
   device (`device` and `subscription` are `null`): the customer renews
   with a new card and then registers the phone, instead of losing the
   account (this also applies to a reset card).
2. **A card account deletes itself with a card number.** It has no
   password, so `POST /api/v1/profile/delete` accepts `card_code`, the
   number of any card the account redeemed, instead (5 an hour per
   account).
3. **Codes for e-mail verification and password reset.** A link in an
   e-mail opens the browser, not the app. The verification and reset
   e-mails now carry a six-digit code as well as the link (the dashboard
   keeps the link): `POST /api/v1/auth/verify-email/code`, `POST
   /api/v1/auth/reset-password/code` and `POST /api/v1/auth/resend-code`.
   A code is valid 10 minutes, for 5 attempts, once; the next e-mail
   replaces it. As with sign-in codes, only a hash is stored
   (`account_email_codes`, migration 00036) and the worker makes the code
   when it sends the e-mail. Verifying with a code also signs in when the
   account may use sign-in codes (no permission, no second factor);
   otherwise the answer is `204` and the account signs in with its
   password.
4. **`POST /api/v1/auth/identify`** tells the app whether an address has an
   account (and whether it is verified), so it can show the password or the
   registration screen. This reveals which addresses are registered, which
   the other endpoints avoid (threat model T21): it is limited to 5 a
   minute per address and 10 a minute per client address, fails closed, and
   card and deleted accounts read as absent.
5. **The profile** gains `kind` (`email` or `card`) and `card_last4` (the
   last four digits of the card that created a card account), and **`GET
   /api/v1/app/config?platform=android`** gives the minimum and latest app
   versions and an update link (`APP_ANDROID_*` settings).

Not changed: refresh tokens are not bound to a device (a later change),
and the app removes a device's peer by deleting the device before it signs
out.

## Amendment (2026-12-13): a code makes its user the owner of an unconfirmed account

Audit finding SEC-1. Registration stores the caller's password on a
`pending_verification` account, and anyone can register any address. The
sign-in code (2026-12-11) and the verification code (2026-12-12) confirmed
such an account and signed the caller in, but left the registrant's
password and sessions in place. So A could register O's address with a
password of A's choice; when O later installed the app, saw "exists, not
verified", asked for a code and entered it, O was signed in to an account
that A could still sign in to: A could read the configuration of O's
devices (ADR-0034), use the subscription, change the password, delete the
account, or enrol an authenticator and lock O out.

### The rule

A verification code proves control of the mailbox and nothing else.
**Whoever confirms an address with a code becomes the account's owner: the
password becomes the one sent with the code, or none; every earlier
session ends; anything else set up before is removed.**

1. `POST /api/v1/auth/verify-email/code` accepts an optional `password`
   (the registration policy; checked before the code, so a rejected
   password is `422`, uses none of the code's five attempts and leaves the
   code valid; it still counts towards the address's ten requests an hour,
   which every request to the code endpoints does). A right
   code for an account that is not confirmed yet **claims** it: the
   password hash becomes the hash of `password`, or the no-password
   marker; every authenticator row (also a setup that was only started)
   and every open second-factor challenge is deleted; every session is
   revoked; the unused verification link is used up; the address is marked
   verified; the event is audited (`auth.email_verified` with `method`,
   `pw_set`, `had_pw`, `pw_replaced`, `sessions_revoked`). Then the caller is signed in
   when the account may use sign-in codes, otherwise the answer is `204`.
2. A code is accepted only while the address is not confirmed. For a
   confirmed account the answer is the same `401 invalid_login_code`, and
   a code that was still live is used up. Before, a verification code that
   was still live signed in to a confirmed account.
3. `POST /api/v1/auth/email-code/verify` claims an unconfirmed account the
   same way, with no password. A new address and a confirmed account
   behave as before.
4. When a claim removes a password, the address is told by e-mail (job
   `auth.send_password_removed_notice`, queued in the claim's
   transaction): the registrant and the owner are usually the same person,
   whose client did not send the password again. When a claim replaces a
   password with a **different** one, the address gets the security
   notice `password_changed` that a reset sends, in the claim's
   transaction (no new job kind). The password counts as the same only if
   it was verified, between the code check and the claim, against the
   hash the account had, and the locked row still holds that hash;
   anything else counts as different. `pw_replaced` in the audit event
   records it.
5. The link (`POST /api/v1/auth/verify-email`) is unchanged for its
   caller, and now also ends the code of the same e-mail. The worker makes
   the link and the code under the account's row lock and sends nothing to
   an account that was confirmed in the meantime.
6. A password sign-in and a change of credentials are atomic with each
   other, for a claim and for a reset: the sign-in starts its session (or
   its second-factor challenge) under the account's row lock and only if
   the hash it verified is still stored; completing a second factor takes
   the same lock first, and a claim, a reset and a password change delete
   the open challenges; a password change, a self-deletion and the
   two-factor operations require under that lock that the caller's session
   is still active, and the password change also that the hash it checked
   is still stored. Without this, a sign-in that had verified the old
   password could start its session just after the claim had revoked the
   others.

No migration and no new error code. The request field is additive.

### Rejected: remembering where the code came from

The first design kept the password when the code was the one of the
registration's own e-mail (an "origin" mark in the job payload or on the
code) and removed it only for a code that somebody asked for later
(`resend-code`). The security review rejected it: the mark describes the
e-mail, not the person who enters the code. Every code is delivered to the
mailbox. In the attack above the registration e-mail, with its code, goes
to O; O enters exactly that code in the app; the mark would say
"registration" and A's password would be kept. Nothing the Core can store
at registration tells it later who is reading the mailbox. Only the
request that carries the code can say which password its sender knows,
which is what the optional `password` does.

### Why the link is unchanged

- The link signs nobody in. Opening it gives no session to anyone; it
  tells the Core only that someone who reads the mailbox opened it.
- The dashboard registers with a password, confirms with the link and
  then signs in with that password. The link is often opened on another
  device or in another browser, without a session, and its page has no
  password to send. Removing the password there would make every web
  registration end in "set a password again".
- What remains is a known limitation
  ([known-limitations.md](../../roadmap/known-limitations.md#identity-phase-2),
  threat model T58 and A20): if O opens the link, the account is
  confirmed and A still knows its password. Every verification e-mail for
  the address carries the link, also the one `resend-code` sends when O
  asks the app for a new code; the link's page confirms as soon as it
  loads, so anything that opens it in a browser confirms. A can keep a
  live "Confirm" e-mail in O's mailbox with `resend-verification`, and
  anyone, without the mailbox, can make `verify-email/code` and
  `reset-password/code` answer `429` for the address with ten requests an
  hour, which pushes O towards the link. The link also confirms the
  address of a suspended account that was never confirmed (unchanged;
  after reactivation the account is active with A's password).
- The e-mail therefore gives the code first and the link second. It says
  that the link is for someone who registered the account themselves, for
  example on the website, and keeps the password chosen by the person who
  registered the account; that a reader who did not register it should not
  open the link but use the code or "Forgot password" (it gives that
  page), with which a password someone else chose stops working; and, last,
  that someone who wants no account can ignore the message.
- Not built: a link page that asks for the password (a match confirms,
  anything else claims the account as a code does), a staff action that
  removes an account's second factor, and an e-mail with the code only for
  `resend-code` (it needs a new job kind, because job payloads are decoded
  strictly).

### What clients must do

- **Web dashboard:** nothing. It registers, confirms with the link and
  signs in with the password; it uses no codes.
- **Android app:** it registers and then posts `verify-email/code {email,
  code}`, and does not keep the password for the second step (v1.0.7 to
  v1.1.0, the latest release on 2026-12-13). Until it sends `password`
  with the code, **an account confirmed in the app has no password
  afterwards**: the user is signed in by the code, gets the notice e-mail,
  and later signs in with an e-mail code or sets a password with "Forgot
  password". The follow-up in `routevpn-android`: keep the password typed
  at registration for the code step and send it as `password`. Deploy
  this change to a Core that the released app uses together with that app
  update, or accept the notice e-mails until then.
- No first-party client calls `auth/email-code` today.
- Any client: after a `200` from either code endpoint, do not assume that
  a password typed earlier still works.

### Accounts confirmed by a code before this change

They are not repaired in code: the Core cannot tell afterwards who chose
the password. The exposure is short: the sign-in code is in the Core's
releases since v0.1.1 (2026-12-11), the verification code is in no Core
release yet (it is on `main` since 2026-12-12), and the Android app uses
codes since its v1.0.7 (2026-12-12). The audit log names every such account. Events written before this change
have `method` and no `pw_set`:

```sql
SELECT u.id, u.email, a.occurred_at, a.metadata->>'method' AS method
FROM audit_logs a
JOIN users u ON u.id::text = a.target_id
WHERE a.action = 'auth.email_verified'
  AND a.metadata->>'method' IN ('code', 'email_code')
  AND NOT a.metadata ? 'pw_set'
  AND u.password_hash <> '!'
  AND u.status <> 'deleted'
  AND NOT EXISTS (
        SELECT 1 FROM audit_logs r
        WHERE r.action = 'auth.password_reset_completed'
          AND r.target_id = a.target_id AND r.id > a.id)
ORDER BY a.occurred_at;
```

Each row is an account that was confirmed by a code while it had a
password, and whose password has not been reset since (a reset replaces
the password and ends every session). The query cannot tell whether the
person who entered the code is the one who chose the password; usually it
is. For those accounts an administrator ends the sessions (`DELETE
/api/v1/admin/users/{userID}/sessions`) and the customer sets a new
password with "Forgot password". A reset does not remove two-factor
authentication from a confirmed account: if such an account has an
authenticator that its owner did not set up, see accepted risk A20 in the
threat model. `internal/auth` runs this query in a test
(`TestADRQueryFindsAccountsConfirmedBeforeClaims`), so it stays valid.

## Amendment (2026-12-18): sign in on the web, and the plan's device limit

Customers who bought a card could not get a QR code or a configuration
file: the dashboard had no card sign-in, and a card account was held to one
device, which the Android app registered. The product owner decided:

1. **A card number signs in like a password, on the web as in the app.**
   The dashboard's sign-in page has an "E-mail | Card number" switch; the
   customer types the 12 digits and lands on the ordinary customer
   dashboard, where devices, QR codes and configuration files work as for
   an e-mail account (`/card` opens the page with the card tab chosen).
   `POST /api/v1/cards/activate` no longer requires `device`: without one,
   the card only signs in (and, if unused, creates the account and starts
   its term). With `X-Token-Transport: cookie` the refresh token is set as
   the HttpOnly cookie of ADR-0029, as for `POST /auth/login`.
2. **The plan sets a card account's device limit**, as for an e-mail
   account. The hard-coded limit of one device is removed from
   `devices.Register`.
3. **Signing in again keeps the account's devices and sessions.** The
   amendment of 2026-12-12 revoked them (reason `card_signin`) to keep one
   device; with the plan's limit that is no longer needed. A sign-in
   registers the sent device if the term is current and a slot is free;
   at the limit it still signs in, with `device: null`, so the customer
   can remove a device and add the new one (the Android app already does
   this through its Devices screen). `409 device_limit_reached` is no
   longer returned by this endpoint. The `card_signin` revoke reason stays
   in the schema for rows written before this change; nothing writes it
   now.
4. **Limit:** 20 sign-ins an hour per card (`cards.signin.card`, was 5 a
   day), on top of the activation limits per client address and the fleet
   failure budget, which are unchanged.

Consequences:

- Whoever has the number has the account, on as many devices as the plan
  allows, until the card is **reset** by the seller or support: a reset
  still revokes every device and session of the account (`card_reset`),
  which is how a customer who shared or lost the number cuts others off.
  This is the same exposure as a shared password (threat model T55).
- The alternative "cards as passwords", rejected above and partly reversed
  on 2026-12-12, is now fully adopted; "one device per card" no longer
  holds.
- No migration: existing card accounts get their plan's limit at once.
  Devices revoked with `card_signin` earlier stay revoked.

