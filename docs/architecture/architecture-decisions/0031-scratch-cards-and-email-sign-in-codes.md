# ADR-0031: Scratch cards bound to one device, and e-mail sign-in codes

- **Status:** Accepted; amended by [ADR-0032](0032-card-manager-replaces-vouchers.md) (vouchers removed, numbers without separators, the card manager)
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
