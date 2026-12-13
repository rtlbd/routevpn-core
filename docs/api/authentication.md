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
`refresh` and `logout`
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
  alt no 2FA
    API->>DB: create session + refresh token, audit auth.login_succeeded
    API-->>C: 200 {mfa_required:false, tokens:{...}}
  else 2FA enabled
    API->>DB: create MFA challenge (5 min, 5 attempts)
    API-->>C: 200 {mfa_required:true, mfa:{token, expires_at}}
    C->>API: POST /api/v1/auth/mfa/verify {mfa_token, code}
    API->>DB: lock challenge, check TOTP (replay-safe) or recovery code, create session
    API-->>C: 200 {access_token, refresh_token, ...}
  end
```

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
`POST /api/v1/auth/verify-email/code {email, code}` (`200` with tokens for
an account that may use sign-in codes, otherwise `204`), `POST
/api/v1/auth/reset-password/code {email, code, new_password}` (`204`), and
`POST /api/v1/auth/resend-code {email, purpose}` for a new e-mail. Every
unusable code is `401 invalid_login_code`. `POST /api/v1/auth/identify
{email}` tells the app whether the address has an account
([auth module](../modules/auth.md#e-mail-codes)).

## Administrative access

`/api/v1/admin/*` additionally requires two-factor authentication on the
account (`403 mfa_enrollment_required` otherwise) and the permission listed
for each endpoint. The first superadmin is created with the admin CLI (see
[installation.md](../operations/installation.md#first-administrator)).

See [security/token-security.md](../security/token-security.md) for key
management and rotation.
