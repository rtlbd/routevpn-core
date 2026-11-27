# Endpoint Reference

Every implemented endpoint, with examples. The machine-readable contract is
[openapi.yaml](openapi.yaml). `TestOpenAPICoversRoutes` fails if the router
and the spec disagree.

## Implemented (Phase 1)

### `GET /healthz` — liveness

Public: yes (through Nginx). Auth: none.

```http
GET /healthz HTTP/1.1
Host: api.routevpn.example
```

```http
HTTP/1.1 200 OK
Content-Type: application/json
Cache-Control: no-store
X-Request-ID: 286a0563953b490715ac106be32fab1b

{"status":"ok"}
```

### `GET /readyz` — readiness

Public: **no**. Nginx returns 404 for it. It is reachable on the API's public
listener inside the private network and on the ops listener (`:9091`).
Auth: none.

```http
HTTP/1.1 200 OK
{"status":"ready","checks":{"database":"ok","schema":"ok","valkey":"ok"}}
```

```http
HTTP/1.1 503 Service Unavailable
{"status":"not_ready","checks":{"database":"ok","schema":"ok","valkey":"fail"}}
```

```http
HTTP/1.1 503 Service Unavailable
{"status":"draining"}
```

### `GET /metrics` — Prometheus metrics (ops listener only)

Not part of the public API and not in OpenAPI. Served only on `OPS_ADDR`.
Contents: [modules/monitoring.md](../modules/monitoring.md#metrics).

### Unmatched routes

Any other path returns the error envelope:

```http
GET /api/v1/users HTTP/1.1

HTTP/1.1 404 Not Found
{"error":{"code":"not_found","message":"resource not found","request_id":"39ca921df8bf26cf168797f5035e6e05"}}
```

A known path with the wrong method returns 405 `method_not_allowed`.

## Phase 2 — identity

Authentication, the caller's own account (profile), and administrative
user, role, session and audit-log management. The contract for every
operation is in [openapi.yaml](openapi.yaml). Error codes:
[error-codes.md](error-codes.md).

### Common rules

- **Auth column.** `none`: public. `bearer`: `Authorization: Bearer
  <access_token>`. `admin`: bearer, plus two-factor authentication enabled
  on the caller's account, plus the named permission (see
  [Admin](#admin)).
- **Bearer checks.** Every authenticated request re-checks the session and
  the account in the database. Logout, session revocation, password reset
  and suspension take effect on the next request, not when the access token
  expires. A missing, malformed, expired or revoked token, or a token of a
  suspended or deleted account, returns 401 `unauthenticated` with a
  `WWW-Authenticate: Bearer realm="routevpn"` header (plus
  `error="invalid_token"` when a token was sent but rejected).
- **Branch on `error.code`.** 401 `invalid_credentials` (wrong password in
  the body) and 401 `invalid_mfa_code` (wrong code in the body) leave the
  access token valid. Only 401 `unauthenticated` means "refresh the token or
  sign in again".
- **Bodies.** JSON only (415 `unsupported_media_type` otherwise). Unknown
  fields and wrong types return 422 `validation_failed`. Malformed JSON or an
  empty body where one is required returns 400 `invalid_request`. A path ID
  that is not a UUID returns 400 `invalid_request` (`user ID must be a
  UUID`).
- **Status codes.** Actions without a result return `204 No Content` with no
  body. Responses are never cacheable (`Cache-Control: no-store`).
- **Rate limits.** Limits stored in Valkey apply to the endpoints listed
  below, on top of the Nginx per-IP limits. Exceeding one returns 429
  `rate_limited` with `Retry-After` in whole seconds (rounded up, at least
  1). The limits fail closed: when Valkey is unreachable, these endpoints
  return 503 `service_unavailable` with `Retry-After: 5` and are not
  processed. Endpoints without a row in this table have only the Nginx
  limits.

| Endpoint | Limit | Key |
|---|---|---|
| `POST /auth/register` | 10 per hour | client IP |
| `POST /auth/login` | 20 per minute | client IP |
| `POST /auth/login` (failures) | 5 failed attempts per 15 minutes, then 429 until the window passes | e-mail address (also counted for unknown addresses) |
| `POST /auth/mfa/verify` | 10 per minute | client IP |
| `POST /auth/refresh` | 60 per minute | client IP |
| `POST /auth/verify-email`, `POST /auth/reset-password` | 10 per minute, **shared** by both endpoints | client IP |
| `POST /auth/forgot-password` | 5 per hour, and 3 per hour | client IP, and e-mail address |
| `POST /auth/resend-verification` | 3 per hour | account |
| `POST /profile/password` | 5 per 15 minutes | account |
| `POST /profile/delete` | 5 per 15 minutes | account |
| `POST /profile/2fa/setup`, `/enable`, `/disable`, `/recovery-codes` | 10 per 15 minutes, **shared** by the four | account |

Paths in this table omit the `/api/v1` prefix; every request uses the
full path.

### Auth

| Method and path | Auth | Success |
|---|---|---|
| `POST /api/v1/auth/register` | none | 202 accepted message |
| `POST /api/v1/auth/login` | none | 200 tokens or MFA challenge |
| `POST /api/v1/auth/mfa/verify` | none | 200 tokens |
| `POST /api/v1/auth/refresh` | none | 200 tokens |
| `POST /api/v1/auth/logout` | bearer | 204 |
| `POST /api/v1/auth/verify-email` | none | 204 |
| `POST /api/v1/auth/resend-verification` | bearer | 202 accepted message |
| `POST /api/v1/auth/forgot-password` | none | 202 accepted message |
| `POST /api/v1/auth/reset-password` | none | 204 |

#### `POST /api/v1/auth/register` — create an account

Auth: none. Body: `email` (required, at most 320 bytes), `password`
(required, password policy: 12–128 characters, at most 1024 bytes, not
blank, no control characters, not one repeated character, not the e-mail
address or its local part).

Creates an account in `pending_verification` status with the `customer`
role and e-mails a verification link (valid 24 hours). An unverified
account can already sign in. The response is the same `202` when the
address is already registered: the owner then gets an "account exists"
notice (at most one per hour) instead, so this endpoint cannot be used to
discover accounts.

Errors: 422 `validation_failed` (missing field, invalid address, password
policy; `details[].field` is `email` or `password`), 429, 503.

```http
POST /api/v1/auth/register HTTP/1.1
Host: api.routevpn.example
Content-Type: application/json

{"email":"alice@example.com","password":"correct horse battery staple"}
```

```http
HTTP/1.1 202 Accepted
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
X-Request-ID: 5f0c8a1e2b3d4c6e9a7b8c0d1e2f3a4b

{"data":{"message":"If the request can be processed, an e-mail is on its way. Check your inbox."},"meta":{"request_id":"5f0c8a1e2b3d4c6e9a7b8c0d1e2f3a4b"}}
```

#### `POST /api/v1/auth/login` — sign in

Auth: none. Body: `email`, `password` (both required).

`data.mfa_required` decides the shape of the response:

- `false`: `data.tokens` holds the token pair (fields below).
- `true` (the account has two-factor authentication): `data.mfa` holds a
  challenge `token` and its `expires_at`. The challenge is valid for 5
  minutes and accepts at most 5 wrong codes. Complete it with
  `POST /api/v1/auth/mfa/verify`. No session exists yet.

Token pair fields: `token_type` (always `Bearer`), `access_token` (JWT,
treat as opaque), `expires_in` (seconds, 900 by default),
`access_token_expires_at`, `refresh_token` (opaque, single use, 43
base64url characters), `refresh_token_expires_at` (30 days by default,
never later than the session's absolute expiry of 90 days), `session_id`.

Errors: 401 `invalid_credentials` (unknown address, wrong password, deleted
account and invited account without a password all look the same),
403 `account_suspended` (returned only when the password is correct),
422, 429 (IP limit, or 5 failures for this address in 15 minutes), 503.

```http
POST /api/v1/auth/login HTTP/1.1
Host: api.routevpn.example
Content-Type: application/json

{"email":"alice@example.com","password":"correct horse battery staple"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
X-Request-ID: 8d2e4f6a0b1c3d5e7f9a1b2c3d4e5f60

{"data":{"mfa_required":false,"tokens":{"token_type":"Bearer","access_token":"eyJhbGciOiJFZERTQSIs...","expires_in":900,"access_token_expires_at":"2026-11-27T10:15:00Z","refresh_token":"<43 base64url chars>","refresh_token_expires_at":"2026-12-27T10:00:00.418392Z","session_id":"0193b7f0-2a4c-7e51-9b3d-1c5e7a9f0b2d"}},"meta":{"request_id":"8d2e4f6a0b1c3d5e7f9a1b2c3d4e5f60"}}
```

The same request for an account with two-factor authentication:

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8

{"data":{"mfa_required":true,"mfa":{"token":"<43 base64url chars>","expires_at":"2026-11-27T10:05:00.418392Z"}},"meta":{"request_id":"1a3c5e7f9b0d2e4f6a8c0e1f3a5b7c9d"}}
```

A wrong password:

```http
HTTP/1.1 401 Unauthorized
Content-Type: application/json; charset=utf-8

{"error":{"code":"invalid_credentials","message":"invalid e-mail address or password","request_id":"c4e6a8b0d2f4a6c8e0b2d4f6a8c0e2b4"}}
```

#### `POST /api/v1/auth/mfa/verify` — complete sign-in with a second factor

Auth: none. Body: `mfa_token` (the `data.mfa.token` from login, required),
`code` (required): a 6-digit authenticator code, or a recovery code
(`xxxxx-xxxxx`, single use). An authenticator code is accepted only once.

Success: 200 with the token pair **directly in `data`** (not under
`data.tokens` as in login).

Errors: 400 `invalid_token` (challenge unknown, expired, already used,
invalidated after 5 wrong codes, or the account was suspended or deleted in
the meantime: sign in again), 401 `invalid_mfa_code` (wrong code; the
challenge stays usable until its attempt limit), 422, 429, 503.

```http
POST /api/v1/auth/mfa/verify HTTP/1.1
Host: api.routevpn.example
Content-Type: application/json

{"mfa_token":"<43 base64url chars>","code":"123456"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"token_type":"Bearer","access_token":"eyJhbGciOiJFZERTQSIs...","expires_in":900,"access_token_expires_at":"2026-11-27T10:16:00Z","refresh_token":"<43 base64url chars>","refresh_token_expires_at":"2026-12-27T10:01:00.207114Z","session_id":"0193b7f1-08d2-7a3e-8c41-5d6e7f8a9b0c"},"meta":{"request_id":"2b4d6f8a0c1e3f5a7b9d1e2f4a6b8c0d"}}
```

#### `POST /api/v1/auth/refresh` — rotate the refresh token

Auth: none (the refresh token is the credential). Body: `refresh_token`
(required).

Returns a new token pair (same shape as `mfa/verify`) for the same
session. The presented refresh token stops working. Presenting it again:

- within 2 seconds of its use (a client retry): 400 `invalid_token`, the
  session is kept;
- later: treated as theft. The whole session is revoked, so the newer
  refresh token and the current access token stop working too.

Errors: 400 `invalid_token` (unknown, expired, used, revoked, or the
account is suspended or deleted), 422, 429, 503. A refresh failure never
returns 401: on 400 `invalid_token`, sign in again.

```http
POST /api/v1/auth/refresh HTTP/1.1
Host: api.routevpn.example
Content-Type: application/json

{"refresh_token":"<43 base64url chars>"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"token_type":"Bearer","access_token":"eyJhbGciOiJFZERTQSIs...","expires_in":900,"access_token_expires_at":"2026-11-27T10:29:12Z","refresh_token":"<43 base64url chars>","refresh_token_expires_at":"2026-12-27T10:14:12.733051Z","session_id":"0193b7f0-2a4c-7e51-9b3d-1c5e7a9f0b2d"},"meta":{"request_id":"3c5e7a9b1d2f4a6c8e0a1b3c5d7e9f1a"}}
```

```http
HTTP/1.1 400 Bad Request
Content-Type: application/json; charset=utf-8

{"error":{"code":"invalid_token","message":"the refresh token is invalid, expired or revoked","request_id":"4d6f8b0c2e3a5b7d9f1a2c4e6a8b0d2f"}}
```

#### `POST /api/v1/auth/logout` — sign out the current session

Auth: bearer. No body. Revokes the session of the access token; its
refresh token stops working too. Success: 204. Errors: 401
`unauthenticated`.

#### `POST /api/v1/auth/verify-email` — confirm an e-mail address

Auth: none. Body: `token` (required, from the e-mailed link). A
`pending_verification` account becomes `active`. Success: 204. Errors:
400 `invalid_token` (unknown, expired after 24 hours, already used), 422,
429, 503.

#### `POST /api/v1/auth/resend-verification` — send a new verification e-mail

Auth: bearer. No body. Invalidates the previous link. Does nothing (still
202) for a verified account. Success: 202 with the accepted message (as
register). Errors: 401 `unauthenticated`, 429, 503.

#### `POST /api/v1/auth/forgot-password` — request a password reset e-mail

Auth: none. Body: `email` (required). Always 202 with the accepted
message. A reset link (valid 30 minutes, single use) is e-mailed only if
the address belongs to an `active` or `pending_verification` account.
Requesting again invalidates the previous link. Errors: 422 (missing
field), 429, 503.

#### `POST /api/v1/auth/reset-password` — set a password with a reset or invitation token

Auth: none. Body: `token` (required, from a reset link or an admin
invitation, valid 72 hours), `new_password` (required, password policy).
Sets the password, confirms the e-mail address, signs out every session of
the account and clears the login failure counter. A password rejected by
the policy returns 422 and does not consume the token. Success: 204.
Errors: 400 `invalid_token`, 422, 429, 503.

### Profile

All profile endpoints need a bearer token and act on the caller's own
account.

| Method and path | Success |
|---|---|
| `GET /api/v1/profile` | 200 profile |
| `PATCH /api/v1/profile` | 200 profile |
| `POST /api/v1/profile/password` | 204 |
| `POST /api/v1/profile/delete` | 204 |
| `GET /api/v1/profile/sessions` | 200 session list |
| `DELETE /api/v1/profile/sessions/{sessionID}` | 204 |
| `GET /api/v1/profile/2fa` | 200 two-factor status |
| `POST /api/v1/profile/2fa/setup` | 200 secret |
| `POST /api/v1/profile/2fa/enable` | 200 recovery codes |
| `POST /api/v1/profile/2fa/disable` | 204 |
| `POST /api/v1/profile/2fa/recovery-codes` | 200 recovery codes |

#### `GET /api/v1/profile` — the caller's account

Returns `id`, `email`, `email_verified`, `status`, `display_name` (string
or `null`), `locale`, `timezone`, `mfa_enabled`, `roles` (role names),
`permissions` (the effective permissions of all roles; empty for
customers), `created_at`, `last_login_at` (string or `null`). Errors: 401
`unauthenticated`.

```http
GET /api/v1/profile HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193b7e2-5c1a-7d40-8f2e-6a9b3c4d5e6f","email":"alice@example.com","email_verified":true,"status":"active","display_name":null,"locale":"en","timezone":"UTC","mfa_enabled":false,"roles":["customer"],"permissions":[],"created_at":"2026-11-20T09:15:02.481Z","last_login_at":"2026-11-27T10:00:00.418392Z"},"meta":{"request_id":"5e7a9c1d3f4b6d8f0a2c4e6b8d0f2a4c"}}
```

Without a valid token:

```http
HTTP/1.1 401 Unauthorized
Content-Type: application/json; charset=utf-8
WWW-Authenticate: Bearer realm="routevpn", error="invalid_token"

{"error":{"code":"unauthenticated","message":"missing, invalid or expired access token","request_id":"6f8b0d2e4a5c7e9a1b3d5f7a9c1e3b5d"}}
```

#### `PATCH /api/v1/profile` — update the caller's profile

Body (all optional): `display_name` (string of at most 100 characters, or
`null` to clear it), `locale` (BCP 47 tag such as `bn-BD`, at most 35
characters; `null` not allowed), `timezone` (IANA name such as
`Asia/Dhaka`; `null` not allowed). Absent fields are unchanged; `{}`
returns the profile unchanged. Success: 200 with the full profile (as
GET). Errors: 401, 422 (invalid value, `null` locale or timezone).

#### `POST /api/v1/profile/password` — change the password

Body: `current_password`, `new_password` (both required). Signs out every
other session; the current one stays valid. Success: 204. Errors: 401
`invalid_credentials` (wrong `current_password`; the access token is still
valid), 401 `unauthenticated`, 422 (policy, or `new_password` equal to the
current one), 429, 503.

#### `POST /api/v1/profile/delete` — delete the caller's account

Body: `password` (required), `code` (authenticator or recovery code;
required when two-factor authentication is enabled). Irreversible: signs
out everywhere, removes credentials and roles, anonymises personal data;
the address can be registered again. Success: 204. Errors: 401
`invalid_credentials` (wrong password), 401 `invalid_mfa_code` (wrong or
missing code with two-factor enabled), 401 `unauthenticated`, 422, 429,
503.

#### `GET /api/v1/profile/sessions` — the caller's active sessions

Returns at most 100 sessions, newest first: `id`, `created_at`,
`last_seen_at` (updated at most every 5 minutes), `expires_at` (absolute
expiry; refreshing does not extend it), `user_agent`, `ip` (string or
`null`), `current` (true for the session of the calling token). No
pagination. Errors: 401.

#### `DELETE /api/v1/profile/sessions/{sessionID}` — sign out one session

Revokes one of the caller's sessions (the current one included). Success:
204. Errors: 400 `invalid_request` (not a UUID), 401, 404 `not_found`
(unknown, already revoked, or another account's session).

#### `GET /api/v1/profile/2fa` — two-factor status

Returns `enabled`, `pending` (setup started but not confirmed),
`recovery_codes_remaining` (0 unless enabled). Errors: 401.

#### `POST /api/v1/profile/2fa/setup` + `POST /api/v1/profile/2fa/enable` — enrol two-factor authentication

`setup` (no body) generates a TOTP secret (SHA-1, 6 digits, 30 seconds)
and returns it once as `secret` (base32) and `otpauth_uri` (for a QR
code). Calling it again replaces an unfinished setup. Errors: 401, 409
`conflict` (already enabled), 429, 503.

`enable` (body: `code`, required) confirms the setup with a current
authenticator code and returns 10 single-use `recovery_codes`
(`xxxxx-xxxxx`), shown only once. It signs out every other session of the
account; the calling session stays valid and from then on has 2FA (it can
use the admin endpoints if it holds permissions). Errors: 401
`invalid_mfa_code` (wrong code; the setup stays pending), 401
`unauthenticated`, 409 `conflict` (no setup started, or already enabled),
422, 429, 503.

```http
POST /api/v1/profile/2fa/setup HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"secret":"JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP","otpauth_uri":"otpauth://totp/RouteVPN:alice@example.com?algorithm=SHA1&digits=6&issuer=RouteVPN&period=30&secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"},"meta":{"request_id":"7a9c1e3f5b6d8f0a2c4e6a8b0d2f4a6c"}}
```

```http
POST /api/v1/profile/2fa/enable HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"code":"492817"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"recovery_codes":["a7k2m-p9x4r","h3n8q-t5w2z","c6v9b-m2k7d","r4x8s-e7n3p","w2t6y-k9h4a","m5p3c-x8r2v","z9d4n-q6t3h","b8e2w-s4m9k","k3r7a-v5y2n","t6h9p-c3z8e"]},"meta":{"request_id":"8b0d2f4a6c7e9a1b3d5f7c9e1a3b5d7f"}}
```

#### `POST /api/v1/profile/2fa/disable` — turn two-factor off

Body: `password`, `code` (authenticator or recovery code), both required.
Signs out every other session. The account loses access to the admin
endpoints. Success: 204. Errors: 401 `invalid_credentials` (wrong
password), 401 `invalid_mfa_code` (wrong code), 401 `unauthenticated`,
409 `conflict` (not enabled), 422, 429, 503.

#### `POST /api/v1/profile/2fa/recovery-codes` — replace the recovery codes

Body: `code`: a current **authenticator** code (a recovery code is not
accepted). Returns 10 new `recovery_codes`; the previous ones stop
working. Errors: 401 `invalid_mfa_code`, 401 `unauthenticated`, 409
`conflict` (not enabled), 422, 429, 503.

### Admin

#### Access requirements

Every `/api/v1/admin/` endpoint checks, in this order:

1. A valid bearer token, else 401 `unauthenticated`.
2. Two-factor authentication **enabled on the caller's account**, else 403
   `mfa_enrollment_required`. This check runs before the permission check,
   so a customer without 2FA also gets `mfa_enrollment_required`, not
   `forbidden`. Enabling 2FA signs out the account's other sessions, so
   every session that passes this check either completed the second factor
   at login or is the session that enrolled it. To recover: `POST
   /api/v1/profile/2fa/setup`, then `/enable`, then retry with the same
   token.
3. The permission listed in the table below, else 403 `forbidden`.

**Privilege hierarchy.** On endpoints that change an account or read or
revoke its sessions, the service also refuses (403 `forbidden`):

- actions on the caller's **own** account (suspend, delete, update, roles,
  sessions). Use the `/api/v1/profile` endpoints instead;
- actions on an account that holds **any permission the caller lacks**
  (the caller's permissions must be a superset of the target's);
- granting what the caller does not hold: `PUT .../roles` requires every
  permission of the account's current roles and of the new role set; role
  create, update and delete require every permission the role has before
  and after the change.

Reading an account (`GET /users`, `GET /users/{userID}`, `GET
/users/{userID}/roles`) needs only the permission.

| Method | Path (under `/api/v1/admin`) | Permission | Success |
|---|---|---|---|
| GET | `/users` | `users:read` | 200 page of accounts |
| POST | `/users` | `users:create` | 201 account, `Location` header |
| GET | `/users/{userID}` | `users:read` | 200 account |
| PATCH | `/users/{userID}` | `users:write` | 200 account |
| DELETE | `/users/{userID}` | `users:delete` | 204 |
| POST | `/users/{userID}/suspend` | `users:suspend` | 200 account |
| POST | `/users/{userID}/reactivate` | `users:suspend` | 200 account |
| GET | `/users/{userID}/roles` | `roles:read` | 200 `{"roles":[...]}` |
| PUT | `/users/{userID}/roles` | `roles:assign` | 200 `{"roles":[...]}` |
| GET | `/users/{userID}/sessions` | `sessions:read` | 200 session list |
| DELETE | `/users/{userID}/sessions` | `sessions:revoke` | 200 `{"revoked":n}` |
| GET | `/roles` | `roles:read` | 200 role list |
| POST | `/roles` | `roles:write` | 201 role, `Location` header |
| GET | `/roles/{roleID}` | `roles:read` | 200 role |
| PATCH | `/roles/{roleID}` | `roles:write` | 200 role |
| DELETE | `/roles/{roleID}` | `roles:write` | 204 |
| GET | `/permissions` | `roles:read` | 200 permission catalogue |
| GET | `/audit-logs` | `audit:read` | 200 page of audit entries |

This table is `adminRoutes()` in `internal/app/api/v1/routes.go`: an admin
route cannot be mounted without a permission. Seeded system roles:
`superadmin` (every permission), `admin` (every permission except
`roles:write`), `support` (`users:read`, `sessions:read`, `sessions:revoke`),
`reseller` and `customer` (no admin permissions). The admin endpoints have
no application rate limits.

**Account object** (`data` of the user endpoints): `id`, `email`,
`email_verified_at`, `status` (`pending_verification`, `active`,
`suspended`, `deleted`), `display_name`, `locale`, `timezone`, `metadata`
(object, `{}` when empty), `has_password` (false until an invited user
chooses one), `last_login_at`, `suspended_at`, `suspended_reason`,
`deleted_at`, `created_at`, `updated_at`. Nullable timestamps and strings
are `null` when unset.

**Role object**: `id`, `name`, `description`, `is_system` (system roles
cannot be changed or deleted), `permissions`, `created_at`, `updated_at`.

#### `GET /api/v1/admin/users` — search accounts

Query parameters (all optional): `email_prefix` (case-insensitive prefix),
`status`, `created_after` (inclusive, RFC 3339), `created_before`
(exclusive, RFC 3339), `limit` (1–100, default 20), `cursor`. Newest
first. `meta.pagination.next_cursor` is present only when another page
exists; pass it back unchanged as `cursor` with the same filters. Errors:
401, 403, 422 `validation_failed` (bad `status`, timestamp, `limit` or
`cursor`).

```http
GET /api/v1/admin/users?status=active&limit=2 HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":[{"id":"0193b7f4-1e2d-7c3b-a4f5-6e7d8c9b0a1f","email":"bob@example.com","email_verified_at":"2026-11-26T14:02:11.502Z","status":"active","display_name":"Bob","locale":"en","timezone":"Asia/Dhaka","metadata":{},"has_password":true,"last_login_at":"2026-11-27T08:41:30.117Z","suspended_at":null,"suspended_reason":null,"deleted_at":null,"created_at":"2026-11-26T14:00:47.093Z","updated_at":"2026-11-26T14:02:11.502Z"},{"id":"0193b7e2-5c1a-7d40-8f2e-6a9b3c4d5e6f","email":"alice@example.com","email_verified_at":"2026-11-20T09:20:44.630Z","status":"active","display_name":null,"locale":"en","timezone":"UTC","metadata":{},"has_password":true,"last_login_at":"2026-11-27T10:00:00.418Z","suspended_at":null,"suspended_reason":null,"deleted_at":null,"created_at":"2026-11-20T09:15:02.481Z","updated_at":"2026-11-20T09:20:44.630Z"}],"meta":{"request_id":"9c1e3a5b7d8f0a2c4e6b8d0f2a4c6e8a","pagination":{"next_cursor":"eyJ0IjoiMjAyNi0xMS0yMFQwOToxNTowMi40ODFaIiwiaWQiOiIwMTkzYjdlMi01YzFhLTdkNDAtOGYyZS02YTliM2M0ZDVlNmYifQ","limit":2}}}
```

Next page: `GET /api/v1/admin/users?status=active&limit=2&cursor=eyJ0Ijoi...`.
On the last page `pagination` contains only `limit`.

A caller without 2FA:

```http
HTTP/1.1 403 Forbidden
Content-Type: application/json; charset=utf-8

{"error":{"code":"mfa_enrollment_required","message":"enable two-factor authentication to use administrative endpoints","request_id":"0d2f4b6c8e9a1b3d5f7a9c1e3b5d7f9a"}}
```

#### `POST /api/v1/admin/users` — invite a user

Body: `email` (required). Creates an account without a password (role
`customer`, status `pending_verification`) and e-mails an invitation link
(valid 72 hours) to choose a password with `POST
/api/v1/auth/reset-password`. Success: 201 with the account
(`has_password: false`) and `Location: /api/v1/admin/users/{id}`. Errors:
409 `conflict` (an account with this address exists), 422 (invalid
address).

#### `GET /api/v1/admin/users/{userID}` — get an account

Returns the account object, including deleted (anonymised) accounts.
Errors: 400 (not a UUID), 404.

#### `PATCH /api/v1/admin/users/{userID}` — update profile or metadata

Body (at least one field): `display_name`, `locale`, `timezone` (same
rules as `PATCH /api/v1/profile`), `metadata` (object, replaces the whole
object, at most 16 KiB of JSON, keys 1–64 characters; send `{}` to clear
it, `null` is rejected). Success: 200 account. Errors: 400
`invalid_request` (empty body `{}`: "nothing to update"), 403 (own
account, more privileged account), 404, 409 `conflict` (account deleted),
422.

#### `DELETE /api/v1/admin/users/{userID}` — delete (anonymise) an account

Irreversible: signs out everywhere, removes credentials and roles,
anonymises personal data. The row stays with status `deleted`. Success:
204. Errors: 403 (own or more privileged account), 404, 409 (already
deleted).

#### `POST /api/v1/admin/users/{userID}/suspend` and `/reactivate`

`suspend` body: `reason` (required, at most 500 characters, no control
characters). Sets status `suspended` and signs the account out everywhere
(its access tokens fail with 401 on the next request; login returns 403
`account_suspended`). `reactivate` (no body) returns the account to
`active`, or `pending_verification` if its address was never confirmed.
Success: 200 account. Errors: 403 (own or more privileged account), 404,
409 `conflict` (suspend: account not `active` or `pending_verification`;
reactivate: account not `suspended`), 422.

#### `GET` / `PUT /api/v1/admin/users/{userID}/roles` — an account's roles

`GET` returns `{"roles":["customer"]}`. `PUT` body: `roles` (required,
array of role names, at most 50; `[]` removes every role) replaces the
whole set and returns the new set. Errors: 403 (own account; caller lacks
a permission of the current or new roles), 404, 409 (account deleted), 422
(`roles` missing, too many, or an unknown role name).

#### `GET` / `DELETE /api/v1/admin/users/{userID}/sessions` — an account's sessions

`GET` returns the account's active sessions (as `GET /profile/sessions`,
with `current` always false). `DELETE` signs the account out everywhere
and returns `{"revoked": 3}`. Both apply the privilege hierarchy. Errors:
403, 404.

#### Roles and permissions

- `GET /roles`: every role, system roles first. Not paginated.
- `POST /roles`: body `name` (required, `^[a-z][a-z0-9_-]{1,49}$`),
  `description` (at most 200 characters), `permissions` (names from the
  catalogue). Success: 201 role with `Location: /api/v1/admin/roles/{id}`.
  Errors: 403 (granting a permission the caller lacks), 409 (name taken),
  422 (invalid name or description, unknown permission).
- `GET /roles/{roleID}`: one role. Errors: 400, 404.
- `PATCH /roles/{roleID}`: body `description` (string; `null` rejected)
  and/or `permissions` (replaces the whole set). Errors: 400 (empty body),
  403 (escalation), 404, 409 (system role), 422.
- `DELETE /roles/{roleID}`: success 204. Errors: 403 (escalation), 404,
  409 `conflict` (system role, or the role is still assigned to users).
- `GET /permissions`: the permission catalogue as `[{"name":"users:read",
  "description":"View user accounts, profiles and roles"}, ...]`.

#### `GET /api/v1/admin/audit-logs` — search the audit log

Query parameters (all optional): `actor_id` (UUID), `action` (e.g.
`admin.user_suspended`, `auth.login_failed`), `target_type` (e.g. `user`,
`session`, `role`), `target_id`, `from` (inclusive, RFC 3339), `to`
(exclusive), `limit` (1–100, **default 50**), `cursor`. Newest first,
paginated like `GET /users`. Entry fields: `id`, `occurred_at`,
`actor_type` (`user`, `system`, `anonymous`), `actor_id`, `action`,
`target_type`, `target_id`, `request_id`, `correlation_id`, `client_ip`,
`user_agent`, `metadata` (object; sensitive keys are redacted when
written). Errors: 401, 403, 422.

### Phase 2 error example

A validation failure lists every invalid field:

```http
POST /api/v1/auth/register HTTP/1.1
Content-Type: application/json

{"email":"alice@example.com","password":"short"}
```

```http
HTTP/1.1 422 Unprocessable Entity
Content-Type: application/json; charset=utf-8

{"error":{"code":"validation_failed","message":"request validation failed","request_id":"1e3a5c7d9f0b2d4f6a8c0e2a4b6d8f0b","details":[{"field":"password","reason":"must be at least 12 characters"}]}}
```

A rate-limited request (here the login failure limit for one address):

```http
HTTP/1.1 429 Too Many Requests
Content-Type: application/json; charset=utf-8
Retry-After: 512

{"error":{"code":"rate_limited","message":"too many requests; retry later","request_id":"2f4b6d8e0a1c3e5a7b9d1f3a5c7e9b1d"}}
```

When Valkey is unavailable, a rate-limited endpoint is refused rather than
left unprotected:

```http
HTTP/1.1 503 Service Unavailable
Content-Type: application/json; charset=utf-8
Retry-After: 5

{"error":{"code":"service_unavailable","message":"temporarily unavailable; retry later","request_id":"3a5c7e9f1b2d4f6a8c0e2b4d6f8a0c2e"}}
```

Request IDs assigned by Nginx are 32 lowercase hex characters (`$request_id`).
Quote the `request_id` when reporting a problem.

## Planned endpoints

Listed per module in `docs/modules/*.md` ("API surface"). Each gets full
request and response examples here when implemented. The Phase 2 prefixes
(`/api/v1/auth/`, `/api/v1/profile`, and the identity part of
`/api/v1/admin/`) are documented above. There is no `/api/v1/users/`
prefix: the caller's account is `/api/v1/profile`, other accounts are
under `/api/v1/admin/users`.

| Prefix | Module | Phase |
|---|---|---|
| `/api/v1/admin/` (further admin surfaces) | admin surfaces of later modules | 3+ |
| `/api/v1/plans/`, `/api/v1/subscriptions/` | plans, subscriptions | 3 |
| `/api/v1/devices/` | devices | 3 |
| `/api/v1/vpn/servers/` | nodes | 4 |
| `/api/v1/vpn/connect/`, `/api/v1/vpn/disconnect/` | vpn-provisioning | 5 |
| `/api/v1/vpn/sessions/` | sessions | 5 |
| `/api/v1/vpn/statistics/`, `/api/v1/usage/` | usage | 6 |
| `/api/v1/payments/`, `/api/v1/transactions/` | payments, billing | 6 |
| `/api/v1/vouchers/` | vouchers | 6 |
| `/api/v1/reseller/` | reseller | 6 |
| `/api/v1/notifications/` | notifications | 6 |
