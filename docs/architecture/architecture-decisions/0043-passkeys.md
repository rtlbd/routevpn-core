# ADR-0043: Passkeys for every account, and a passkey session counts as two-factor

- **Status:** Accepted
- **Date:** 2026-12-18

## Context

Customers sign in with an e-mail address and password, an e-mailed code,
or a scratch card number (ADR-0031); staff must also enter an
authenticator code (TOTP) before they can use the administrative API
(ADR-0011). Most customers use phones. Passwords and card numbers can be
phished, guessed within the limits, or shared; TOTP codes can be phished in
real time. Passkeys (WebAuthn discoverable credentials) are bound to the
site, are unlocked with the phone's fingerprint, face or screen lock, and
are synced by the platform's password manager, so they are both easier and
stronger.

The product owner decided (2026-12-18):

1. Every account kind can add passkeys: e-mail accounts (customers,
   resellers, staff) **and card accounts**.
2. A sign-in with a passkey counts as two-factor authentication: a staff
   session started with a passkey may use the administrative endpoints
   without an authenticator app.
3. The Go library `github.com/go-webauthn/webauthn` may be added.

## Decision

- **Credentials.** `user_passkeys` (migration 00044) keeps each passkey's
  credential ID, public key, signature counter, AAGUID, transports, backup
  flags and a name chosen by the owner; at most 10 per account. Only the
  public key is stored: there is nothing secret to seal. A credential ID is
  unique across accounts.
- **WebAuthn parameters.** Relying party ID `WEBAUTHN_RP_ID` (in
  production the dashboard's host, `APP_HOST`) and the allowed origins
  `WEBAUTHN_RP_ORIGINS` (`https://APP_HOST`). Attestation `none`; resident
  (discoverable) key required; **user verification required**; the
  account's existing credentials are excluded at registration. The user
  handle is the account's ID. Implemented with `go-webauthn/webauthn`
  v0.18.2 (pinned); the dashboard uses the browser's own
  `navigator.credentials` and needs no package.
- **Ceremonies.** `POST /api/v1/auth/passkey/options` and
  `POST /api/v1/profile/passkeys/options` return the options and a random
  `ceremony_id`; the challenge state is kept in Valkey for 5 minutes and is
  consumed once (safe to lose: the user starts again). A registration
  ceremony is bound to the account and the session that started it.
- **Adding and removing** need the owner's proof, so that a stolen session
  cannot bind a passkey: the password (and an authenticator code when TOTP
  is on, unless the session itself was started with a passkey) for an
  e-mail account; the number of a card it redeemed for a card account. An
  e-mail address must be verified, and an e-mail account without a password
  sets one first. Both are e-mailed to e-mail accounts and audited.
- **Signing in** (`POST /api/v1/auth/passkey/verify`) is discoverable: no
  address is typed. Every failure is the same `401 invalid_credentials`. A
  signature counter that goes backwards is refused and audited as a
  suspected clone (synced passkeys report 0 and are not affected). The
  session records the passkey (`user_sessions.passkey_id`).
- **Session strength.** `RequireMFA` admits an account with TOTP **or** a
  session started with a passkey (`Principal.PasskeySession`; the profile's
  `passkey_session`). A password session of an account without TOTP is
  still refused with `mfa_enrollment_required`. Removing the passkey keeps
  its sessions signed in but they stop counting as two-factor
  (`ON DELETE SET NULL`). The step-up of sensitive staff actions (a backup
  restore: password and authenticator code, ADR-0042) is unchanged.
- **Removed automatically**, in the same transaction, when someone who
  knew the old secret might have added one: a card reset (with the devices
  and sessions, ADR-0031), a completed password reset, claiming an
  unconfirmed account with a code (T58), and deleting the account.

## Consequences

- Customers on phones sign in with a touch, on the web; card customers no
  longer need to type their number after the first time.
- Staff get a phishing-resistant second factor. A staff member with only
  passkeys depends on them: if every passkey is lost, they sign in with the
  password and, without TOTP, cannot reach the admin area until another
  administrator helps or they enrol TOTP. Staff should keep TOTP as a
  second way in.
- Passkeys are tied to `APP_HOST`. Changing the dashboard's host name
  invalidates every passkey. The external API name (`API_HOST`) has no
  dashboard and is not an allowed origin.
- The Android app does not offer passkeys yet: it needs Credential Manager
  and a Digital Asset Links file on `APP_HOST` (a later change).
- Development needs a secure context: `http://localhost` works,
  `http://127.0.0.1` does not.
- A new dependency (`go-webauthn/webauthn` and its CBOR, TPM and msgp
  dependencies) is pinned and scanned with the rest.

## Alternatives considered

- **Passkeys as a second factor after the password only.** Simpler session
  rules, but loses the main benefit (no password) and keeps phishable
  passwords in every sign-in.
- **Counting any account with a passkey as "MFA enabled".** A password
  session of such an account would then pass `RequireMFA` without a second
  factor. Rejected: strength belongs to the session, not the account.
- **Keeping ceremonies in PostgreSQL.** Durable but needs a cleanup job;
  challenges are short-lived and safe to lose, which is what Valkey is for
  here.
- **Requesting attestation** to restrict authenticator models. Not needed
  for customers, adds privacy cost and certificate maintenance.
- **Writing the WebAuthn verification ourselves.** CBOR, COSE keys and the
  many signature formats are easy to get subtly wrong; a maintained library
  is safer.
