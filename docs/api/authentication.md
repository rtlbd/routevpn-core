# API Authentication

- **Status:** Implemented (Phase 2). Design: [modules/auth.md](../modules/auth.md).
  Endpoint details: [endpoint-reference.md](endpoint-reference.md) and
  [openapi.yaml](openapi.yaml).

## Token model

| Token | Format | Lifetime | Client storage | Server storage |
|---|---|---|---|---|
| Access token | JWT, `alg=EdDSA` (Ed25519), `kid` header | 15 min (`AUTH_ACCESS_TOKEN_TTL`) | memory only | not stored; verified with the signing key ring |
| Refresh token | 256-bit random, base64url (43 chars), opaque | 30 days from its issue (`AUTH_REFRESH_TOKEN_TTL`), never beyond the session's absolute expiry (90 days, `AUTH_SESSION_MAX_AGE`) | Android: EncryptedSharedPreferences / Keystore | SHA-256 in `refresh_tokens`, linked to its session |

Access token claims: `iss` (`AUTH_JWT_ISSUER`), `aud` (`routevpn-api`),
`sub` (user ID), `sid` (session ID), `iat`, `nbf`, `exp`, `jti`. Validation
pins `alg=EdDSA`, `iss` and `aud`, requires `exp`, and allows 30 s clock
skew. Roles and permissions are **not** in the token: the API loads them, and
checks the session and account status, on every request. Clients must treat
tokens as opaque.

Send the access token as `Authorization: Bearer <token>`. Responses that
carry tokens have `Cache-Control: no-store`.

## Web clients: refresh token in a cookie

Browsers send `X-Token-Transport: cookie` to `login`, `mfa/verify`,
`refresh` and `logout`, and to `cards/activate` when a customer signs in
with a card number
([ADR-0029](../architecture/architecture-decisions/0029-web-dashboard-and-cookie-token-transport.md)).
The refresh token is then set as an `HttpOnly`, `Secure`, `SameSite=Strict`
cookie (`__Secure-routevpn_refresh`, path `/api/v1/auth`; `routevpn_refresh`
without `Secure` in development) and the body's `refresh_token` is empty.
To refresh, `POST /api/v1/auth/refresh` with the header and `{}`. A failed
refresh and logout clear the cookie. Without the header the cookie is
ignored. The web app must be served from the API's origin. In production
that is the dashboard's hostname (`APP_HOST`); the external API hostname
(`API_HOST`) refuses any request with `X-Token-Transport` with
`400 invalid_request` at the edge, so a refresh cookie is only ever set for
the dashboard's name (ADR-0036).

A browser drops the response to a refresh that a reload or navigation
interrupts, so its cookie can still hold the token the API has just used.
In cookie mode, such a token presented again within 2 s is accepted once
more while its successor is unused; the successor is deleted and a new one
issued. Clients that send the token in the body are not affected.

## Sign-in

```mermaid
sequenceDiagram
  participant C as Client
  participant API
  participant DB as PostgreSQL
  participant V as Valkey
  C->>API: POST /api/v1/auth/login {email, password}
  API->>V: per-IP limit, per-address failure counter
  API->>DB: load account, verify Argon2id (dummy hash if unknown)
  API->>DB: lock the account, require the verified hash is still stored
  alt no 2FA
    API->>DB: create session + refresh token, audit auth.login_succeeded
    API-->>C: 200 {mfa_required:false, tokens:{...}}
  else 2FA enabled
    API->>DB: create MFA challenge (5 min, 5 attempts)
    API-->>C: 200 {mfa_required:true, mfa:{token, expires_at}}
    C->>API: POST /api/v1/auth/mfa/verify {mfa_token, code}
    API->>DB: lock account, then challenge, check TOTP (replay-safe) or recovery code, create session
    API-->>C: 200 {access_token, refresh_token, ...}
  end
```

The session (or the challenge) is created under a lock on the account, and
only if the password that was checked is still the account's password. A
sign-in therefore cannot overlap a password reset, a password change or an
e-mail code that claims the account: either its session existed before and
was revoked, or it gets `401 invalid_credentials`. A challenge that was
waiting for its second factor when the password changed is `400
invalid_token`: sign in again.

## Refresh

```mermaid
sequenceDiagram
  participant C as Client
  participant API
  participant DB as PostgreSQL
  C->>API: POST /api/v1/auth/refresh {refresh_token}
  API->>DB: SELECT token + session FOR UPDATE (by SHA-256)
  alt valid and unused
    API->>DB: mark used, insert successor
    API-->>C: 200 new access + refresh tokens
  else used less than 2 s ago, cookie mode, successor unused
    API->>DB: delete the unused successor, insert a new one
    API-->>C: 200 new access token, refresh cookie
  else used less than 2 s ago (retry race)
    API-->>C: 400 invalid_token (session kept)
  else used earlier (reuse)
    API->>DB: revoke session, audit auth.refresh_token_reused
    API-->>C: 400 invalid_token
  end
```

Client rules:

- Refresh **before** the access token expires (for example when fewer than
  60 s remain, using `expires_in`), and serialise refreshes within the app: a
  refresh token is single use.
- On `401 unauthenticated` from any endpoint, refresh once and retry once. If
  the refresh returns `400 invalid_token`, the session is gone: sign in again.
- `401 invalid_credentials` and `401 invalid_mfa_code` concern the password or
  code **in the request body**; the access token is still valid. Branch on
  `error.code`, never on the status alone.
- Store the refresh token only in secure storage and never log it.

## Revocation semantics

Every authenticated request checks the session and account in the database,
so these take effect on the next request (no waiting for the access token to
expire):

| Event | Sessions revoked |
|---|---|
| `POST /auth/logout` | the current session |
| `DELETE /profile/sessions/{id}` | that session |
| password change | all except the current one |
| password reset | all |
| an **unconfirmed** address confirmed with an e-mail code (`auth/verify-email/code`, or `auth/email-code/verify`) | all that existed; the caller gets a new one (see below) |
| 2FA enabled or disabled | all except the current one |
| refresh token reuse | the affected session |
| suspension or deletion by an administrator | all |
| `DELETE /admin/users/{id}/sessions` | all |

Role changes also apply on the next request, because permissions are read
per request.

## E-mail links

Verification, reset and invitation e-mails link to the client application at
`AUTH_EMAIL_LINK_BASE_URL` (`/verify-email?token=…`,
`/reset-password?token=…`, `/forgot-password`). The client application posts
the token to the API in a JSON body. Its web server must not log query
strings and should send `Referrer-Policy: no-referrer` on those pages.

### Codes for the mobile app

The verification and reset e-mails also carry a six-digit code (10
minutes, 5 attempts, once), which the app sends instead of the token:
`POST /api/v1/auth/verify-email/code {email, code, password?}` (`200` with
tokens for an account that may use sign-in codes, otherwise `204`), `POST
/api/v1/auth/reset-password/code {email, code, new_password}` (`204`), and
`POST /api/v1/auth/resend-code {email, purpose}` for a new e-mail. Every
unusable code is `401 invalid_login_code`. `POST /api/v1/auth/identify
{email}` tells the app whether the address has an account
([auth module](../modules/auth.md#e-mail-codes)).

### A code makes its user the account's owner

Anyone can register any address with a password of their choice, and
anyone can ask for a verification e-mail to be sent to an address. A code
therefore shows one thing: the caller can read the mailbox. It does not
show who registered the account
([ADR-0031](../architecture/architecture-decisions/0031-scratch-cards-and-email-sign-in-codes.md),
amendment of 2026-12-13). When a code confirms an address that was **not
confirmed yet**:

- the password becomes the `password` sent with the code
  (`verify-email/code`), or is **removed** when none is sent (always with
  `email-code/verify`);
- every session opened before ends, with its access and refresh tokens;
- a two-factor setup, sign-ins waiting for a second factor and the link of
  the verification e-mail stop working;
- if a password was removed, the address gets an e-mail that says so; if
  a password was replaced by a different one, it gets the e-mail a
  password change sends ("Your RouteVPN password was changed"). Sending
  the password the account already has sends nothing.

What a client does:

- **To keep the password the user typed at registration, send it again**
  as `password` with the code. It is checked against the password policy
  before the code (`422 validation_failed`, field `password`). A rejected
  password uses none of the code's five attempts and leaves the code
  valid, but it counts towards the address's ten requests an hour to the
  code endpoints (every request does; only a right code resets the
  count). `password: null` is refused; leave the field out to set no
  password.
- Without `password` the account has no password afterwards: `auth/login`
  answers `401 invalid_credentials` for any password. The user signs in
  with `auth/email-code`, or sets a password with `auth/forgot-password`.
- A verification code is accepted only while the address is not confirmed.
  After that (confirmed by a code, by the link or by a password reset) it
  is `401 invalid_login_code` even if it was the right code, and it is
  used up. Ask for a sign-in code (`auth/email-code`) instead.
- The **link** of the verification e-mail (`auth/verify-email`) confirms
  the address and changes nothing else: no sign-in, same password, same
  sessions. It ends the code of the same e-mail. The e-mail gives the code
  first and says that the link is for someone who registered the account
  themselves and keeps the password chosen by the person who registered
  the account (a known
  limitation:
  [known-limitations.md](../roadmap/known-limitations.md#identity-phase-2)).
- An account that already has a confirmed address is never changed by a
  code: `email-code/verify` signs it in and keeps its password and its
  other sessions.

## Administrative access

`/api/v1/admin/*` additionally requires two-factor authentication on the
account (`403 mfa_enrollment_required` otherwise) and the permission listed
for each endpoint. The first superadmin is created with the admin CLI (see
[installation.md](../operations/installation.md#first-administrator)).

## Reseller API keys

A reseller's website or bot can send an API key instead of an access token
([ADR-0052](../architecture/architecture-decisions/0052-reseller-api-keys.md)):

```
Authorization: Bearer rvk_...
```

- Only `/api/v1/reseller/*` accepts one, and there only the endpoints whose
  reference page names a permission: `read` (every key), `cards` or
  `customers`. Others answer `403 forbidden`; the rest of the API `401`.
- A key that is wrong, revoked or used from another network, or whose
  reseller's API is off, gets `401 unauthenticated`; the answer does not say
  which.
- Keep it on a server, never in a web page or an app.

See [security/token-security.md](../security/token-security.md) for key
management and rotation.
