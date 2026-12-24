# ADR-0052: API keys for resellers

- **Status:** Accepted
- **Date:** 2026-12-24
- **Migrations:** `00073_reseller_api_keys`, `00074_reseller_api_keys_validate`

## Context

Resellers want their own website or bot to sell for them: make scratch
cards when an order is paid, add a customer, sell a plan. Until now the
only way in was the reseller's password, whose session lasts 15 minutes,
opens the whole account and cannot be limited. A key kept on a web server
leaks more easily than a password, and this one can spend a prepaid wallet.

## Decision

- **Off until an administrator turns it on**, per reseller
  (`resellers:write`), with a **spending limit**: the most all the
  reseller's keys together may take from the wallet in any 24 hours.
  Turning it off stops every key at once; turning it on again brings them
  back.
- **The reseller makes and revokes its own keys**, at most 10 in use. Making
  one needs the password, and an authenticator code when two-factor
  authentication is on; the reseller is told by e-mail. A key cannot make,
  list or revoke keys. Administrators see the keys and can revoke them, but
  cannot make them.
- **The key** is `rvk_` and 256 random bits in base64url. It is shown once;
  only its SHA-256 is stored (nobody can guess 256 random bits, so a slow
  hash would only cost time). The prefix keeps it apart from access tokens
  and lets secret scanners find it. Keys do not expire: an expiry breaks a
  shop on a day nobody remembers, and limits, networks and the last use
  help more.
- **What a key may do.** Every key reads the reseller's own data. `cards`
  adds making card batches and exporting the unused cards of batches **the
  same key bought**: the reseller's other stock is prepaid value that the
  spending limit does not cover; `customers`
  adds creating customers and selling them plans. A key with either has its
  own 24-hour limit, at most the reseller's. A key may be tied to up to 10
  networks. What a key may do never changes; make a new one.
- **No looking up of a full card number.** A session can search its cards by
  the whole number. A key can only use the last 1-4 digits: a yes or no to a
  guessed number would get around the limits on failed activations.
- **Closed by default.** The reseller's endpoints are one table
  (`resellerRoutes`), and each names the scope a key needs. An endpoint
  that names none is for sessions only: resetting a card, showing one
  card's number, and everything about keys. The reseller service checks
  again. No other endpoint of the API accepts a key.
- **The caller** made from a key is the reseller's account without any of
  its permissions or a session (`authctx.Principal.APIKey`), so a reseller
  who is also staff gets no staff rights through a key. The key, the switch
  and the account are read from the database on every request.
- **Limits hold under concurrency.** A purchase locks the reseller row, then
  reads that the key still works and sums the ledger rows of the last 24
  hours. Revoking and switching off take the same lock, so once they return
  no purchase of the key follows; nor does one after the account was
  suspended. `reseller_transactions.api_key_id` names
  the key. Purchases in the dashboard neither count nor are limited.
- **An order is paid once.** Card batches do not take `Idempotency-Key`,
  because the stored answer would hold card numbers (ADR-0032). They take a
  `reference` instead, the shop's own order number, unique per reseller and
  required with a key. The same order again answers `200` with the batch
  paid for the first time and the numbers of its cards that are **still
  unused**, through the audited, rate-limited export: an activated card's
  number signs in to its customer's account. Selling a term with a key
  needs an `Idempotency-Key`.
- **A password reset revokes the account's keys**, as it removes its
  passkeys: whoever knew the old password may have made one. A key is not
  written when the session that asked for it has ended meanwhile. Signing
  the account out everywhere does not touch the keys; use the switch.
- **Audit.** Every audit record of a request made with a key carries
  `reseller_key_id`.

## Consequences

- A leaked key costs at most its limit in 24 hours plus the unused cards it
  bought before, and cannot open the account or make another key. It can
  read the reseller's customers' e-mail addresses (threat model T73, A32).
- A new key cannot repeat an order of the old one (`409`); the numbers are
  in the dashboard.
- The reseller row is held slightly longer by a purchase with a key; the
  sum is served by a partial index over such purchases only.
- An order repeated more than 30 times in an hour is refused with `429`,
  the export limit.
- A key may send 300 requests a minute from all its addresses together,
  besides Nginx's limit per address. This only protects the server from
  load, since the ledger bounds the money, so it fails open: unlike the
  other limits, it lets requests through while Valkey is unavailable
  (the alert on limiter errors still fires).

## Alternatives considered

- **Long-lived sessions or personal access tokens for everyone.** They
  open the whole account; only resellers asked, and their endpoints are few.
- **Staff keys.** The admin API stays behind sessions with two-factor
  authentication.
- **Signed requests (HMAC) instead of a bearer key.** Protects against a
  proxy that logs headers, but every shop would have to implement it; TLS,
  limits and networks cover most of it.
- **A calendar-day limit.** Twice the limit could go around midnight.
- **Storing the answer of an order encrypted.** It would keep the numbers of
  cards that were activated since.
