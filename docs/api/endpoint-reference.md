# Endpoint Reference

Hand-written walkthroughs of the implemented endpoints. The complete
reference, one entry per operation with parameters, example requests,
example responses and errors, is generated from the spec into
[reference/](reference/README.md) (`make api-docs`). The machine-readable
contract is [openapi.yaml](openapi.yaml). `TestOpenAPICoversRoutes` fails
if the router and the spec disagree.

**Hostnames in production** (ADR-0036): the external API is on
`API_HOST` (`https://api.rtlbd.com`): node setup, payment webhooks, the
customer and reseller API, scratch-card activation and `/healthz`. The
admin API (`/api/v1/admin/...`) and the dashboard's cookie sign-in
(`X-Token-Transport: cookie`) are only on the dashboard's `APP_HOST`
(`https://app.rtlbd.com`); on `API_HOST` the edge answers them with `404`
and `400 invalid_request`. The examples below use a placeholder host.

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
  processed (the limit of an API key is the exception: it lets requests
  through). Endpoints without a row in this table have only the Nginx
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
| `POST /profile/delete` | 5 per 15 minutes; with `card_code`, 5 per hour | account |
| `POST /auth/identify` | 10 per minute, and 5 per minute | client IP, and e-mail address |
| `POST /auth/verify-email/code`, `POST /auth/reset-password/code` | 20 per minute, and 10 requests per hour whatever their outcome (shared; a right code resets the count) | client IP, and e-mail address |
| `POST /auth/resend-code` (`verify_email`) | 10 per hour, and 3 per 10 minutes | client IP, and e-mail address; `reset_password` uses the `forgot-password` limits |
| `POST /cards/activate` (sign in again with a used card) | 20 per hour | card |
| every request with a reseller API key | 300 per minute | API key |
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
| `POST /api/v1/auth/verify-email/code` | none | 200 tokens, or 204 |
| `POST /api/v1/auth/resend-verification` | bearer | 202 accepted message |
| `POST /api/v1/auth/forgot-password` | none | 202 accepted message |
| `POST /api/v1/auth/reset-password` | none | 204 |

The other endpoints of the mobile app (`auth/identify`, `auth/email-code`,
`auth/email-code/verify`, `auth/reset-password/code`, `auth/resend-code`)
are in the generated reference: [reference/auth.md](reference/auth.md).

#### `POST /api/v1/auth/register` — create an account

Auth: none. Body: `email` (required, at most 320 bytes), `password`
(required, password policy: 12–128 characters, at most 1024 bytes, not
blank, no control characters, not one repeated character, not the e-mail
address or its local part).

Creates an account in `pending_verification` status with the `customer`
role and e-mails a verification link (valid 24 hours) and a six-digit code
(valid 10 minutes). An unverified account can already sign in. The
response is the same `202` when the address is already registered: the
owner then gets an "account exists" notice (at most one per hour) instead,
so this endpoint cannot be used to discover accounts.

Registering an address does not prove it is yours. Until the address is
confirmed, whoever confirms it **with a code** becomes the account's
owner, and the password sent here stops working unless it is sent again
with the code (`POST /api/v1/auth/verify-email/code`, below).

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
account and an account without a password all look the same; an account
has no password after an invitation that was not accepted yet, or after
its address was confirmed with an e-mail code and no `password`; also
when the password was replaced while the request was running),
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
invalidated after 5 wrong codes, or in the meantime the account was
suspended or deleted or its password was changed, reset or removed: sign
in again), 401 `invalid_mfa_code` (wrong code; the challenge stays usable
until its attempt limit), 422, 429, 503.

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
`pending_verification` account becomes `active`. The link confirms the
address and nothing else: nobody is signed in, and the password and the
open sessions stay as they are. The code of the same e-mail stops working.
Success: 204. Errors: 400 `invalid_token` (unknown, expired after 24
hours, already used, or the address was confirmed with a code in the
meantime), 422, 429, 503.

#### `POST /api/v1/auth/verify-email/code` — confirm an address with a code, and own the account

Auth: none. Body: `email` (required), `code` (required, the six digits
from the verification e-mail), `password` (optional, password policy as
for register).

For the mobile app, where a link cannot reach the screen that asked for
it. A code shows that the caller can read the mailbox, and nothing about
who registered the account. So whoever confirms an address with a code
becomes the account's owner (ADR-0031, amendment of 2026-12-13):

- the password becomes `password`, or is **removed** when the field is
  left out (the account then has none until one is set with
  `POST /api/v1/auth/forgot-password`). The address is told by e-mail
  when a password was removed, and when it was replaced by a different
  one (the "password was changed" e-mail of a reset); sending the password
  the account already has sends nothing;
- every session opened before ends;
- a two-factor setup, sign-ins waiting for a second factor and the link of
  the same e-mail stop working.

**A client that wants the user to keep the password typed at registration
sends it again as `password`.**

Success: 200 with the token pair directly in `data` (as `mfa/verify`) when
the account may sign in with an e-mail code, which is every account
without role permissions; 204 for an account that holds permissions (it
signs in with its password).

A code is valid 10 minutes, allows 5 attempts and works once; a new
e-mail (`POST /api/v1/auth/resend-code`, or `POST
/api/v1/auth/resend-verification` for a signed-in account) replaces it.
Registering the address again does not: it only sends the "account
exists" notice.
It is accepted only while the address is not confirmed.

Errors: 401 `invalid_login_code` (wrong, expired, used, replaced or out of
attempts; an address without an e-mail account; or an address that is
confirmed already, in which case a code that was still valid is used up),
422 `validation_failed` (missing field; `password` rejected by the policy,
`null` or not a string: `details[].field` is `password`; a rejected
password uses none of the code's five attempts and leaves the code valid,
but counts towards the address's ten requests an hour), 429 (also after
ten requests an hour for the address to either code endpoint, whatever
their outcome; only a right code resets the count), 503.

```http
POST /api/v1/auth/verify-email/code HTTP/1.1
Host: api.routevpn.example
Content-Type: application/json

{"email":"alice@example.com","code":"493817","password":"correct horse battery staple"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"token_type":"Bearer","access_token":"eyJhbGciOiJFZERTQSIs...","expires_in":900,"access_token_expires_at":"2026-12-13T10:16:00Z","refresh_token":"<43 base64url chars>","refresh_token_expires_at":"2027-01-12T10:01:00.207114Z","session_id":"0193b7f1-08d2-7a3e-8c41-5d6e7f8a9b0c"},"meta":{"request_id":"2b4d6f8a0c1e3f5a7b9d1e2f4a6b8c0d"}}
```

The same code once the address is confirmed:

```http
HTTP/1.1 401 Unauthorized
Content-Type: application/json; charset=utf-8

{"error":{"code":"invalid_login_code","message":"the code is invalid or expired; ask for a new one","request_id":"7a9c1e3b5d7f9a1c3e5b7d9f1a3c5e7b"}}
```

#### `POST /api/v1/auth/resend-verification` — send a new verification e-mail

Auth: bearer. No body. Invalidates the previous link and code. Does
nothing (still 202) for a verified account. The e-mail goes to the
account's address, whoever is signed in: confirming with its code makes
the person who reads the mailbox the account's owner (see above).
Success: 202 with the accepted message (as register). Errors: 401
`unauthenticated`, 429, 503.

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
the account, ends sign-ins that were waiting for a second factor, and
clears the login failure counter. A password rejected by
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
| `GET /api/v1/profile/prices` | 200 the caller's own prices (00027) |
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
other session and ends sign-ins that were waiting for a second factor; the
current session stays valid. Success: 204. Errors: 401
`invalid_credentials` (wrong `current_password`, or the password was
replaced by a reset or an e-mail code while the request was running; the
access token is still valid in the first case), 401 `unauthenticated`
(also when the session ended while the request was running), 422 (policy,
or `new_password` equal to the current one), 429, 503.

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
expiry; refreshing does not extend it), `user_agent`, `ip` (address at
sign-in, string or `null`), `country` and `city` (at sign-in), `last_ip`,
`last_country`, `last_city` and `last_location_at` (the latest seen,
updated with `last_seen_at`; a request through one of our nodes updates
`last_ip` and keeps the location), `current` (true for the session of the
calling token). Country and city are as reported by Cloudflare ([ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md)) and `null` when unknown or when the request came through one of our nodes. No pagination. Errors: 401.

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
`conflict` (already enabled, or the e-mail address is not verified yet),
429, 503.

`enable` (body: `password` and `code`, both required) confirms the setup
with the account password and a current authenticator code, and returns 10
single-use `recovery_codes`
(`xxxxx-xxxxx`), shown only once. It signs out every other session of the
account; the calling session stays valid and from then on has 2FA (it can
use the admin endpoints if it holds permissions). Errors: 401
`invalid_credentials` (wrong password), 401 `invalid_mfa_code` (wrong code;
the setup stays pending), 401 `unauthenticated`, 409 `conflict` (no setup
started, already enabled, or the e-mail address is not verified), 422, 429,
503.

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

{"password":"correct horse battery staple","code":"492817"}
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
| GET | `/plans` | `plans:read` | 200 plan list |
| POST | `/plans` | `plans:write` | 201 plan, `Location` header |
| GET | `/plans/{planID}` | `plans:read` | 200 plan |
| PATCH | `/plans/{planID}` | `plans:write` | 200 plan |
| GET | `/subscriptions` | `subscriptions:read` | 200 page of subscriptions |
| POST | `/subscriptions` | `subscriptions:write` | 201 subscription, `Location` header |
| GET | `/subscriptions/{subscriptionID}` | `subscriptions:read` | 200 subscription |
| GET | `/subscriptions/{subscriptionID}/history` | `subscriptions:read` | 200 history |
| POST | `/subscriptions/{subscriptionID}/extend` | `subscriptions:write` | 200 subscription |
| POST | `/subscriptions/{subscriptionID}/suspend` | `subscriptions:write` | 200 subscription |
| POST | `/subscriptions/{subscriptionID}/reactivate` | `subscriptions:write` | 200 subscription |
| POST | `/subscriptions/{subscriptionID}/cancel` | `subscriptions:write` | 200 subscription |
| POST | `/subscriptions/{subscriptionID}/withdraw-cancellation` | `subscriptions:write` | 200 subscription |
| GET | `/users/{userID}/devices` | `devices:read` | 200 device list |
| GET | `/devices/{deviceID}` | `devices:read` | 200 device |
| POST | `/devices/{deviceID}/revoke` | `devices:revoke` | 200 device |
| GET | `/nodes` | `nodes:read` | 200 node list |
| POST | `/nodes` | `nodes:write` | 201 node, `Location` header |
| GET | `/nodes/{nodeID}` | `nodes:read` | 200 node |
| PATCH | `/nodes/{nodeID}` | `nodes:write` | 200 node |
| POST | `/nodes/{nodeID}/enable` | `nodes:write` | 200 node |
| POST | `/nodes/{nodeID}/disable` | `nodes:write` | 200 node |
| POST | `/nodes/{nodeID}/maintenance` | `nodes:write` | 200 node |
| POST | `/nodes/{nodeID}/drain` | `nodes:write` | 200 node |
| POST | `/nodes/{nodeID}/enrolment-token` | `nodes:enrol` | 201 enrolment token |
| GET | `/nodes/{nodeID}/certificates` | `nodes:read` | 200 certificate list |
| POST | `/nodes/{nodeID}/certificates/{certificateID}/revoke` | `nodes:enrol` | 200 certificate |
| GET | `/nodes/{nodeID}/heartbeats` | `nodes:read` | 200 heartbeat list |
| POST | `/nodes/setup` | `nodes:write` and `nodes:enrol` | 201 node setup (node, pool, token, command) |
| POST | `/nodes/{nodeID}/setup-command` | `nodes:enrol` | 201 node setup |
| POST | `/nodes/{nodeID}/probe` | `nodes:write` | 202 node |

This table is `adminRoutes()` in `internal/app/api/v1/routes.go`: an admin
route cannot be mounted without a permission. The rows from `/plans` to
`/devices/{deviceID}/revoke` are the Phase 3 endpoints, documented in
[Admin (Phase 3)](#admin-phase-3); the rows from `/nodes` on are the
Phase 4 endpoints, documented in [Admin (Phase 4)](#admin-phase-4).
Seeded system roles: `superadmin` (every permission), `admin` (every
permission except `roles:write`), `support` (`users:read`,
`sessions:read`, `sessions:revoke`, since Phase 3 `plans:read`,
`subscriptions:read`, `devices:read`, `devices:revoke`, and since Phase 4
`nodes:read`), `reseller` and `customer` (no admin permissions). The admin
endpoints have no application rate limits.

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

#### `POST /api/v1/admin/users` — create a user

Body: `email` (required), `name`, `password`, `plan` (ADR-0045).

- With `password` (the registration policy): the account is `active` at
  once and its address counts as confirmed (role `customer`,
  `has_password: true`).
  No e-mail is sent about the password.
- Without `password`: an account without a password (status
  `pending_verification`) and an invitation link (valid 72 hours) to choose
  one with `POST /api/v1/auth/reset-password` (`has_password: false`).
- `plan` (only with `password`): `{plan_id, sale}`. `sale: paid` records a
  payment received by other means like `POST /api/v1/admin/payments`
  (`payments:write`; `currency` and a unique `reference` required, optional
  `note`); `sale: free` grants it like `POST /api/v1/admin/subscriptions`
  (`subscriptions:write`; optional `reason`). One transaction: any failure
  creates nothing.

Accepts `Idempotency-Key`. Success: 201 with the account and
`Location: /api/v1/admin/users/{id}`. Errors: 403 (the sale's permission
is missing), 409 `conflict` (an account with this address exists, or the
reference is used), 422 (invalid address, weak password, `plan` without
`password`, missing `currency` or `reference`, no price in that
currency).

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
a permission of the current or new roles), 404, 409 (account deleted, or
the new roles carry permissions and the account has no 2FA), 422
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
`client_country`, `client_city` (recorded while `AUDIT_RECORD_LOCATION` is on; country and city are as reported by Cloudflare ([ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md)), `null` when unknown or when the request came through one of our nodes Entries written before this was
recorded have `null`), `user_agent`, `metadata` (object; sensitive keys
are redacted when written). Errors: 401, 403, 422.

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

## Phase 3 — plans, subscriptions and devices

The public plan catalogue, the caller's subscriptions and devices, and the
administration of plans, subscriptions and devices. The contract for every
operation is in [openapi.yaml](openapi.yaml). Error codes:
[error-codes.md](error-codes.md). Module designs:
[plans](../modules/plans.md), [subscriptions](../modules/subscriptions.md),
[devices](../modules/devices.md).

### Common rules (Phase 3)

Everything in the Phase 2 [common rules](#common-rules) applies (auth
column, bearer checks, JSON bodies, `204` for actions without a result,
`Cache-Control: no-store`). In addition:

- **The API never accepts a private key.** A device either sends its
  **public** key (the key pair was generated on the device and the private
  key never leaves it), or sends no key and the Core generates the pair and
  keeps the private key encrypted ([ADR-0034](../architecture/architecture-decisions/0034-core-held-device-keys.md)).
  There is no request field for a private key, so a body that contains
  `private_key` (or any other unknown field) is rejected with 422
  `validation_failed` (`details[].field` is `private_key`, reason
  `is not a recognised field`) and nothing is stored.
- **Public key format.** `public_key` is a 32-byte X25519
  (WireGuard/AmneziaWG) key in standard base64 with padding: exactly 44
  characters, for example `t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no=`
  (what `wg pubkey` prints). Rejected with 422 `validation_failed` (field
  `public_key`): any other length, non-strict base64, non-canonical
  encodings, and low-order points (including all zeros). A public key can
  be registered **once, ever**: reusing one that is or was registered (by
  any account, on any device, including a rotated-out or revoked key)
  returns 409 `conflict`; generate a new key pair.
- **Idempotency-Key.** Exactly these endpoints honour it (`idempotentRoutes`
  in `internal/app/api/v1/routes.go`): `POST /api/v1/devices`, `POST
  /api/v1/devices/{deviceID}/keys`, `POST /api/v1/admin/plans`, `POST
  /api/v1/admin/subscriptions`, `POST
  /api/v1/admin/subscriptions/{subscriptionID}/extend`, and since Phase 4
  `POST /api/v1/admin/nodes`. Every other endpoint ignores the header.
  Semantics (replay with `Idempotent-Replayed: true`, 409 on reuse with a
  different body or while in progress, 4xx replayed too, 24 h retention):
  [api-conventions.md](api-conventions.md#idempotency).
- **Snapshots.** A subscription copies the plan's `duration_days`,
  `device_limit`, `bandwidth_limit_bytes`, `tier` and `allowed_regions` at
  activation. Editing or archiving a plan never changes an existing
  subscription.
- **Rate limits.** Two endpoints have application limits, in addition to
  the Nginx per-IP limits. They work like the Phase 2 limits: 429
  `rate_limited` with `Retry-After`, and fail closed (503
  `service_unavailable`, `Retry-After: 5`, request not processed) when
  Valkey is unavailable. The limit is checked after body validation and
  before the subscription, device-limit and ownership checks, so a request
  refused with 403, 404 or 409 still counts; one refused with 400 or 422
  does not.
  A replayed Idempotency-Key response does not run the endpoint and does
  not count.

| Endpoint | Limit | Key |
|---|---|---|
| `POST /devices` | 10 per hour | account |
| `POST /devices/{deviceID}/keys` | 10 per hour (separate from registration) | account |

Paths in this table omit the `/api/v1` prefix. The admin endpoints of this
phase have no application rate limits.

**Subscription states.** `active` and `suspended` are *current*; an account
has at most one current subscription. `expired` and `cancelled` are
terminal.

| Transition | From | To | How |
|---|---|---|---|
| grant | — | `active` | `POST /admin/subscriptions` (Phase 3 has admin grants only; payments, scratch cards and resellers followed) |
| extend | `active`, `suspended` | unchanged | `POST /admin/subscriptions/{id}/extend` |
| suspend | `active` | `suspended` | `POST /admin/subscriptions/{id}/suspend` |
| reactivate | `suspended` | `active`, or `expired` / `cancelled` if the period ended while suspended | `POST /admin/subscriptions/{id}/reactivate` |
| schedule cancellation | `active`, `suspended` | unchanged, `cancel_at_period_end: true` | `POST /admin/subscriptions/{id}/cancel` with `at_period_end: true` |
| withdraw cancellation | `active`, `suspended` with a scheduled cancellation | unchanged, `cancel_at_period_end: false` | `POST /admin/subscriptions/{id}/withdraw-cancellation` |
| cancel now | `active`, `suspended` | `cancelled` (`end_reason: cancelled`) | `POST /admin/subscriptions/{id}/cancel` with `at_period_end: false` |
| expire | `active`, `suspended` | `expired` (`end_reason: expired`), or `cancelled` (`end_reason: cancelled_at_period_end`) | automatically at `ends_at` (a background job, backed up by a periodic sweep) |
| account deleted | `active`, `suspended` | `cancelled` (`end_reason: account_deleted`) | deleting the account |

Any other transition returns 409 `conflict`. Suspending a subscription and
ending one (cancel now, expiry, reactivation after the period ended,
account deletion) queue removal of the user's VPN peers; they do not revoke
the user's devices, which stay registered.

### Plans (public catalogue)

#### `GET /api/v1/plans` — the plan catalogue

Auth: none. Returns the plans that are `active` **and** public, ordered by
`sort_order`, then `name` (at most 500, not paginated). Archived and
non-public plans are never listed here.

Catalogue plan fields: `id`, `code`, `name`, `description`,
`duration_days`, `device_limit`, `bandwidth_limit_bytes` (per period;
`null` means unlimited; enforced from Phase 6), `tier`, `allowed_regions`
(region codes such as `sg`, `us-east`; `[]` means every region),
`prices` (`[{"currency":"BDT","amount_minor":30000}]`: ISO 4217 code and
an integer amount in the currency's minor unit, sorted by currency). The
admin-only fields (`status`, `public`, `sort_order`, timestamps) are not
included.

```http
GET /api/v1/plans HTTP/1.1
Host: api.routevpn.example
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
X-Request-ID: 4b6d8f0a2c3e5a7b9d1f2a4c6e8b0d1f

{"data":[{"id":"0193b8a0-4d2e-7f10-9a3b-2c4d6e8f0a1b","code":"monthly","name":"Monthly","description":"30 days, up to 3 devices","duration_days":30,"device_limit":3,"bandwidth_limit_bytes":null,"tier":"standard","allowed_regions":[],"prices":[{"currency":"BDT","amount_minor":30000},{"currency":"USD","amount_minor":499}]},{"id":"0193b8a1-0c3f-7e21-8b4a-3d5e7f9a1b2c","code":"duo-sg","name":"Duo Singapore","description":"","duration_days":30,"device_limit":2,"bandwidth_limit_bytes":107374182400,"tier":"standard","allowed_regions":["sg"],"prices":[{"currency":"USD","amount_minor":399}]}],"meta":{"request_id":"4b6d8f0a2c3e5a7b9d1f2a4c6e8b0d1f"}}
```

### Subscriptions

Both endpoints need a bearer token and return only the caller's own
subscriptions.

| Method and path | Success |
|---|---|
| `GET /api/v1/subscriptions` | 200 page of subscriptions |
| `GET /api/v1/subscriptions/current` | 200 current subscription, or `data: null` |

**Subscription object** (owner view): `id`, `status` (`active`,
`suspended`, `expired`, `cancelled`), `plan` (`id`, `code`, `name` at
activation), `duration_days`, `device_limit`, `bandwidth_limit_bytes`,
`tier`, `allowed_regions` (the snapshot), `starts_at`, `ends_at`,
`cancel_at_period_end`, `suspended_at`, `ended_at`, `end_reason`
(`expired`, `cancelled`, `cancelled_at_period_end`, `account_deleted`, or
`null`), `created_at`. The owner view **omits** the internal fields of the
admin view: `granted_by`, `suspend_reason` (a suspended subscription shows
`status` and `suspended_at`, never why), `source`, `user_id` and
`updated_at` are not present at all, not even as `null`.

#### `GET /api/v1/subscriptions` — the caller's subscriptions

Every subscription of the account, current and ended, newest first.
Query: `limit` (1–100, default 20), `cursor` (paginated like `GET
/admin/users`). Errors: 401, 422 (bad `limit` or `cursor`).

#### `GET /api/v1/subscriptions/current` — the current subscription

Returns the `active` or `suspended` subscription with one extra field,
`devices_used` (the account's active devices, to compare with
`device_limit`). When there is no current subscription (never had one, or
it expired or was cancelled), the response is still `200` with **`data:
null`**; it is not a 404. A subscription whose `ends_at` has just passed
can still show as `active` until the expiry job runs (normally within
seconds); device registration already refuses it. Errors: 401.

```http
GET /api/v1/subscriptions/current HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193b8b1-7e3f-7a21-8c4d-1e2f3a4b5c6d","status":"active","plan":{"id":"0193b8a0-4d2e-7f10-9a3b-2c4d6e8f0a1b","code":"monthly","name":"Monthly"},"duration_days":30,"device_limit":3,"bandwidth_limit_bytes":null,"tier":"standard","allowed_regions":[],"starts_at":"2026-11-27T10:10:05.204417Z","ends_at":"2026-12-27T10:10:05.204417Z","cancel_at_period_end":false,"suspended_at":null,"ended_at":null,"end_reason":null,"created_at":"2026-11-27T10:10:05.204417Z","devices_used":1},"meta":{"request_id":"5c7e9a1b3d4f6a8c0e2b3d5f7a9c1e2a"}}
```

Without a current subscription:

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":null,"meta":{"request_id":"6d8f0b2c4e5a7b9d1f3a4c6e8b0d2f3b"}}
```

### Devices

All device endpoints need a bearer token and act on the caller's own
devices. Another account's device returns 404 `not_found`.

| Method and path | Success | Idempotency-Key | Rate limit |
|---|---|---|---|
| `GET /api/v1/devices` | 200 device list | — | — |
| `POST /api/v1/devices` | 201 device, `Location` header | yes | 10/hour/account |
| `GET /api/v1/devices/{deviceID}` | 200 device | — | — |
| `PATCH /api/v1/devices/{deviceID}` | 200 device | — | — |
| `DELETE /api/v1/devices/{deviceID}` | 204 | — | — |
| `POST /api/v1/devices/{deviceID}/keys` | 200 device | yes | 10/hour/account |
| `GET /api/v1/devices/{deviceID}/config` | 200 complete configuration | — | — |
| `GET /api/v1/devices/{deviceID}/network` | 200 fleet network profile with `ETag`; 304 | — | 120/hour/device, 600/hour/account |
| `GET /api/v1/devices/{deviceID}/connections` | 200 connect history (cursor) | — | — |

**Device object**: `id`, `name`, `platform` (`android`, `ios`, `windows`,
`macos`, `linux`), `app_version` (string or `null`), `status` (`active`,
`revoked`), `public_key` (the current key in base64; `null` once the device
is revoked), `key_id` and `key_created_at` (the current key; `null` once
revoked), `private_key_stored` (`true` when the Core generated the current
key and holds its private key, so the configuration can be shown again),
`last_seen_at` (the device's latest VPN handshake reported by its node;
`null` before the first), `last_ip`, `last_via_node`, `last_country`,
`last_city`, `last_location_at` (the last successful connect's address
and, from the last connect with a known location, its country and city;
`last_via_node` is true when the last connect came through one of our
nodes; cleared after `RETENTION_DEVICE_CONNECTIONS_DAYS`), `vpn_ip`,
`vpn_country`, `vpn_seen_at` (the address the device's latest VPN connection
came from, as its server reported it, its country, and that session's latest
handshake; `null` when none was reported), `revoked_at`, `revoked_reason`
(`user`, `admin`, `account_deleted`, or `null`), `created_at`, `updated_at`.

#### `GET /api/v1/devices` — the caller's devices

Query: `status` = `active` (default), `revoked` or `all`. Newest first, at
most 500, not paginated. Works without a subscription. Errors: 401, 422
(bad `status`).

#### `POST /api/v1/devices` — register a device

Body: `name` (required, 1–64 characters after trimming, no control
characters), `platform` (required, one of the platforms above),
`app_version` (optional, 1–32 characters: letters, digits, `.`, `+`, `_`,
`-`), `public_key` (optional, see [public key
format](#common-rules-phase-3)). Without `public_key` the Core generates the
key pair and keeps the private key (`private_key_stored: true`); the
dashboard always does this. No other field is accepted; in particular
**never send the private key** (422).

Requires an **active** subscription whose period has not ended: no
subscription, a suspended one, or an ended one returns 403
`subscription_required`. The account's active devices must be fewer than
the subscription's `device_limit`, else 409 `device_limit_reached`
(revoke a device first). The limit holds under concurrent requests (the
subscription row is locked during registration).

Success: 201 with the device and `Location: /api/v1/devices/{id}`.
Errors: 400 `invalid_request` (malformed JSON, invalid `Idempotency-Key`
header), 401, 403 `subscription_required`, 409 `device_limit_reached`,
409 `conflict` (public key already registered; Idempotency-Key reused with
a different body or still in progress), 415, 422 (field errors, unknown
fields such as `private_key`), 429, 503.

Send an `Idempotency-Key` (a new UUID per registration) so that a retry
after a timeout or a dropped connection cannot register the device twice:

```http
POST /api/v1/devices HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json
Idempotency-Key: 5b0e6c3a-8f1d-4e27-9a4c-2d7b1e9f0c35

{"name":"Pixel 9","platform":"android","app_version":"1.4.2","public_key":"t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no="}
```

```http
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
Location: /api/v1/devices/0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e
X-Request-ID: 7e9a1c3d5f6b8d0f2a4c5e7a9b1d3f4c

{"data":{"id":"0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e","name":"Pixel 9","platform":"android","app_version":"1.4.2","status":"active","public_key":"t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no=","key_id":"0193b8c2-2f4b-7c11-8a6f-4a5b6c7d8e9f","key_created_at":"2026-11-27T10:20:31.552907Z","last_seen_at":null,"revoked_at":null,"revoked_reason":null,"created_at":"2026-11-27T10:20:31.552907Z","updated_at":"2026-11-27T10:20:31.552907Z"},"meta":{"request_id":"7e9a1c3d5f6b8d0f2a4c5e7a9b1d3f4c"}}
```

The client did not receive that response and retries the identical request
(same key, byte-identical body). The device is not registered again; the
stored response is replayed. The body, including `meta.request_id`, is the
original one; `X-Request-ID` is the retry's own ID:

```http
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
Location: /api/v1/devices/0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e
Idempotent-Replayed: true
X-Request-ID: 8f0b2d4e6a7c9e1a3b5d6f8a0c2e4a5d

{"data":{"id":"0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e","name":"Pixel 9","platform":"android","app_version":"1.4.2","status":"active","public_key":"t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no=","key_id":"0193b8c2-2f4b-7c11-8a6f-4a5b6c7d8e9f","key_created_at":"2026-11-27T10:20:31.552907Z","last_seen_at":null,"revoked_at":null,"revoked_reason":null,"created_at":"2026-11-27T10:20:31.552907Z","updated_at":"2026-11-27T10:20:31.552907Z"},"meta":{"request_id":"7e9a1c3d5f6b8d0f2a4c5e7a9b1d3f4c"}}
```

The same key with a different body:

```http
HTTP/1.1 409 Conflict
Content-Type: application/json; charset=utf-8

{"error":{"code":"conflict","message":"this Idempotency-Key was already used with a different request","request_id":"9a1c3e5f7b8d0a2c4e6f7b9d1a3c5e6f"}}
```

The subscription's device limit is reached (here 3 active devices on a
3-device plan):

```http
HTTP/1.1 409 Conflict
Content-Type: application/json; charset=utf-8

{"error":{"code":"device_limit_reached","message":"the subscription's device limit (3) is reached; revoke a device first","request_id":"0b2d4f6a8c9e1b3d5f7a8c0e2b4d6f7a"}}
```

A 409 is stored like any other non-5xx response: retrying it with the same
`Idempotency-Key` replays the same 409 even after a device was revoked.
After changing state, send the registration with a **new** key.

No active subscription (none, suspended, or ended):

```http
HTTP/1.1 403 Forbidden
Content-Type: application/json; charset=utf-8

{"error":{"code":"subscription_required","message":"an active subscription is required","request_id":"1c3e5a7b9d0f2c4e6a8b9d1f3c5e7a8b"}}
```

A body with a private key:

```http
POST /api/v1/devices HTTP/1.1
Content-Type: application/json

{"name":"Pixel 9","platform":"android","public_key":"t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no=","private_key":"<never send this>"}
```

```http
HTTP/1.1 422 Unprocessable Entity
Content-Type: application/json; charset=utf-8

{"error":{"code":"validation_failed","message":"request validation failed","request_id":"2d4f6b8c0e1a3d5f7b9c0e2a4d6f8b9c","details":[{"field":"private_key","reason":"is not a recognised field"}]}}
```

#### `GET /api/v1/devices/{deviceID}` — one device

Returns the device, active or revoked. Errors: 400 (not a UUID), 401, 404
(unknown or another account's device).

#### `PATCH /api/v1/devices/{deviceID}` — rename a device or set its app version

Body (at least one field): `name` (same rules as registration),
`app_version` (same rules, or `null` to clear it). The platform and the key
cannot be changed here. Success: 200 device. Errors: 400 `invalid_request`
(`{}`: "nothing to update"), 401, 404, 409 `conflict` (the device is
revoked), 415, 422.

#### `DELETE /api/v1/devices/{deviceID}` — revoke a device

Revokes the device and its current key (`revoked_reason: user`) and
queues removal of its VPN peers. The device no longer counts against the
device limit. The revoked key can never be registered again. Revoking an
already revoked device also returns 204. No subscription is required.
Success: 204. Errors: 400, 401, 404.

#### `POST /api/v1/devices/{deviceID}/keys` — rotate the key

Body: `public_key` (optional, a **new** client-generated public key; never
the private key). An empty body (`{}`) makes the Core generate the new key
pair and keep its private key. The previous key is revoked (a private key
the Core held for it is erased) and its VPN peers are queued for removal,
so the old configuration stops working; the device keeps its ID, name and
slot. Connect again (`POST /api/v1/vpn/connect`) for a new configuration. No subscription is
required, so a client can always replace a compromised key. Accepts
`Idempotency-Key`. Rate limit: 10 per hour per account.

Success: 200 device with the new `public_key`, `key_id` and
`key_created_at`. Errors: 400 (not a UUID, malformed JSON, invalid
`Idempotency-Key`), 401, 404, 409 `conflict` (the device is revoked; the
key was already registered, including this device's own current or
earlier key; Idempotency-Key reuse), 415, 422 (invalid key, unknown
fields), 429, 503.

```http
POST /api/v1/devices/0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e/keys HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json
Idempotency-Key: 0f6e2a8c-3b1d-4c59-8e7a-6d2b9f4c1a07

{"public_key":"0RJ1r9aqdRT6TP6sR+yZkmv0S+XWLg+0PzX+iqb7cRk="}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e","name":"Pixel 9","platform":"android","app_version":"1.4.2","status":"active","public_key":"0RJ1r9aqdRT6TP6sR+yZkmv0S+XWLg+0PzX+iqb7cRk=","key_id":"0193b8d4-6a1c-7d02-9b3e-5c7d9e1f2a3b","key_created_at":"2026-11-27T11:02:47.118204Z","last_seen_at":null,"revoked_at":null,"revoked_reason":null,"created_at":"2026-11-27T10:20:31.552907Z","updated_at":"2026-11-27T11:02:47.118204Z"},"meta":{"request_id":"3e5a7c9d1f2b4e6a8c0d1f3b5e7a9c0d"}}
```

### Admin (Phase 3)

The [access requirements](#access-requirements) of the Phase 2 admin
endpoints apply unchanged (bearer token, 2FA on the caller's account, then
the permission). The permission of every route is in the [admin
permission table](#admin). The **privilege hierarchy** (403 `forbidden`
for the caller's own account, or an account holding a permission the
caller lacks) also applies to every subscription change (grant, extend,
suspend, reactivate, cancel, withdraw cancellation) and to device
revocation, checked against the subscription's or device's owner. Reading
needs only the permission. Plans belong to no account, so plan endpoints
need only the permission. Of these endpoints, `POST /plans`, `POST
/subscriptions` and `POST /subscriptions/{subscriptionID}/extend` accept
`Idempotency-Key`.

**Plan object** (admin): the catalogue fields plus `status` (`active`,
`archived`), `public` (listed in the catalogue while active), `sort_order`,
`archived_at`, `created_at`, `updated_at`.

**Admin subscription object**: the owner's subscription object plus
`user_id`, `source` (`admin` in Phase 3), `suspend_reason`, `granted_by`
(the administrator's user ID, or `null`), `updated_at`.

**Admin device object**: the device object plus `user_id` and `revoked_by`.


#### `GET /api/v1/devices/{deviceID}/connections` — the device's connect history

The caller's own device's successful connects (`POST /vpn/connect`),
newest first, cursor-paginated (`limit` 1–100, default 20; `cursor`):
`id`, `connected_at`, `client_ip`, `via_node` (the request came through
one of our nodes, so no location was recorded), `country`, `city`,
`requested_region` (`null` for Auto), `region_code` (the answering
server's region), `scope` (`session` or `fleet`). Kept for
`RETENTION_DEVICE_CONNECTIONS_DAYS` (default 180). Failed connects are not
recorded. Errors: 401, 404 (another user's or an unknown device), 422.
The staff equivalent is `GET /api/v1/admin/devices/{deviceID}/connections`
(`devices:read`), which adds `node_id` and `node_name` and applies the
privilege hierarchy of the session endpoints (`404` for a device of an
account holding permissions the caller lacks; the admin device views then
carry `null` address and location fields); resellers cannot reach either.

#### `GET /api/v1/devices/{deviceID}/config` — the complete configuration

The device's AmneziaWG / wg-quick file **with its private key**, for a
device whose key the Core generated and holds ([ADR-0034](../architecture/architecture-decisions/0034-core-held-device-keys.md)).
It can be fetched any number of times while the device has an active
connection: the dashboard's "Show configuration" turns it into a QR code
and a `.conf` file. Each response is audited (`devices.config_viewed`).

Success: 200 `{device_id, connection_id, text}`. Errors: 400 (not a
UUID), 401, 404 (not the caller's device), 409 `config_unavailable` (the
device has no active connection yet, or holds its own key: create a new
configuration with an empty `POST /api/v1/devices/{deviceID}/keys`).

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"device_id":"0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e","connection_id":"0193b8c9-5d1e-7f20-8a4b-1c2d3e4f5a6b","text":"[Interface]\nPrivateKey = <the device's private key>\nAddress = 10.8.0.2/32\n..."},"meta":{"request_id":"7c1e5a9b3d2f4e6a8b0c1d2e3f4a5b6c"}}
```

The connection is the device's active session connection or, without one,
its most recently used active fleet installation (ADR-0048 decision 36).

#### `GET /api/v1/devices/{deviceID}/network` — the fleet network profile

The device's network profile for local switching
([ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)):
its fleet address, DNS, MTU, keepalive, routes, `expires_at` (the active
subscription's end) and every fleet server it may use now (`servers`:
region, country, city, endpoint, server public key, AmneziaWG parameters).
No private key, no server ID. Only for the caller's own device while the
deployment's `VPN_FLEET_MODE` includes the account and the account,
subscription and device are active; anything else (another account's
device, an excluded account, a revoked device, a device without a fleet
address yet or with its address being reclaimed) is `404 not_found` with
the same body. The profile never allocates anything: the device's first
fleet connect (`POST /api/v1/vpn/connect`) allocates its fleet address,
within the account's cap. `servers` stays empty until the servers have
applied the device's installation. On `404` the app uses
`POST /api/v1/vpn/connect`.

Send the `ETag` back as `If-None-Match`: `304` with no body while nothing
changed (weak comparison; `*` and lists accepted). 200 and 304 are
`Cache-Control: private, no-store` with `Vary: Authorization`: the app
keeps the profile itself. Rate limits: 120 per hour per device and 600 per
hour per account, counted first (`304` and `404` included). Errors: 400 (not a UUID), 401, 404, 429, 503
(`service_unavailable`: the limiter cannot decide).

```http
GET /api/v1/devices/0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e/network HTTP/1.1
Authorization: Bearer <access token>

HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: private, no-store
Vary: Authorization
ETag: "9f2c4e1a7b3d5f6081a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708"

{"data":{"device_id":"0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e","address":"10.200.0.2/32","address_v6":null,"dns":["1.1.1.1","1.0.0.1"],"mtu":1280,"persistent_keepalive":25,"allowed_ips":["0.0.0.0/0","::/0"],"expires_at":"2027-01-19T08:00:00Z","servers":[{"region_code":"sg","country_code":"SG","city":"Singapore","endpoint":"sg-1.vpn.example.net:51820","server_public_key":"gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=","obfuscation":[{"key":"Jc","value":"4"},{"key":"Jmin","value":"40"}]}]},"meta":{"request_id":"7c1e5a9b3d2f4e6a8b0c1d2e3f4a5b6c"}}
```

```http
GET /api/v1/devices/0193b8c2-2f4a-7b32-9d5e-3f4a5b6c7d8e/network HTTP/1.1
Authorization: Bearer <access token>
If-None-Match: "9f2c4e1a7b3d5f6081a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708"

HTTP/1.1 304 Not Modified
Cache-Control: private, no-store
Vary: Authorization
ETag: "9f2c4e1a7b3d5f6081a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708"
```
#### Plans

- `GET /plans`: every plan, including archived and non-public ones, in
  catalogue order (at most 500, not paginated).
- `POST /plans`: body `code` (required; lower-cased, then
  `^[a-z0-9][a-z0-9-]{1,49}$`; cannot be changed later), `name` (required,
  1–100 characters on one line), `duration_days` (required, 1–3660),
  `device_limit` (required, 1–100), and optional `description` (at most
  1000 characters), `public` (default `true`), `bandwidth_limit_bytes`
  (positive integer, or `null`/absent for unlimited), `tier` (default
  `standard`, `^[a-z][a-z0-9_-]{0,31}$`), `allowed_regions` (at most 50
  region codes, lower-cased, sorted, duplicates removed), `sort_order`
  (−1000 to 1000, default 0), `prices` (at most 20; `currency` is
  upper-cased and must be ISO 4217 and unique, `amount_minor` 0 to
  1 000 000 000 000). `status` cannot be set on creation (422). A new plan
  is `active`. Success: 201 with `Location: /api/v1/admin/plans/{id}`.
  Accepts `Idempotency-Key`. Errors: 400, 403, 409 `conflict` (a plan with
  this code already exists), 415, 422.
- `GET /plans/{planID}`: one plan. Errors: 400, 404.
- `PATCH /plans/{planID}`: any of the create fields except `code`, plus
  `status` (`archived` removes the plan from the catalogue and from new
  grants and sets `archived_at`; `active` restores it).
  `bandwidth_limit_bytes: null` makes the plan unlimited; `prices` replaces
  the whole price list. Plans are never deleted. Existing subscriptions keep
  their snapshot. Errors: 400 (`{}`: "nothing to update"), 404, 415, 422.

```http
POST /api/v1/admin/plans HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json
Idempotency-Key: 3a7c1e9b-5d2f-4b80-a6c4-8e1f0d3b7a92

{"code":"monthly","name":"Monthly","description":"30 days, up to 3 devices","duration_days":30,"device_limit":3,"prices":[{"currency":"usd","amount_minor":499},{"currency":"BDT","amount_minor":30000}]}
```

```http
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
Location: /api/v1/admin/plans/0193b8a0-4d2e-7f10-9a3b-2c4d6e8f0a1b

{"data":{"id":"0193b8a0-4d2e-7f10-9a3b-2c4d6e8f0a1b","code":"monthly","name":"Monthly","description":"30 days, up to 3 devices","duration_days":30,"device_limit":3,"bandwidth_limit_bytes":null,"tier":"standard","allowed_regions":[],"prices":[{"currency":"BDT","amount_minor":30000},{"currency":"USD","amount_minor":499}],"status":"active","public":true,"sort_order":0,"archived_at":null,"created_at":"2026-11-27T09:58:12.630514Z","updated_at":"2026-11-27T09:58:12.630514Z"},"meta":{"request_id":"4f6b8d0e2a3c5f7b9d0e2c4a6f8b0d1e"}}
```

#### `GET /api/v1/admin/subscriptions` — list subscriptions

Query (all optional): `user_id` (UUID), `status` (`active`, `suspended`,
`expired`, `cancelled`), `limit` (1–100, default 20), `cursor`. Newest
first, paginated like `GET /users`. Errors: 401, 403, 422 (bad `user_id`,
`status`, `limit` or `cursor`).

#### `POST /api/v1/admin/subscriptions` — grant a subscription

Body: `user_id` (required, UUID), `plan_id` (required, UUID), `reason`
(optional, at most 500 characters, no control characters; stored in the
history). Activates the plan for the user **starting now**, ending after
the plan's `duration_days`, with a snapshot of the plan's limits.
Non-public plans can be granted; archived ones cannot. Accepts
`Idempotency-Key`.

Success: 201 with the admin subscription and `Location:
/api/v1/admin/subscriptions/{id}`. Errors: 401, 403 (missing permission,
own account, more privileged account), 404 (unknown user or plan), 409
`conflict` (the user already has a current subscription: extend it
instead; the plan is archived; the account is not `active`, i.e. e-mail
not verified, suspended or deleted; Idempotency-Key reuse), 415, 422
(`user_id` or `plan_id` not a UUID, invalid `reason`).

```http
POST /api/v1/admin/subscriptions HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json
Idempotency-Key: c2d9e4f1-7a3b-4e86-9c05-1b8f6a2d3e74

{"user_id":"0193b7e2-5c1a-7d40-8f2e-6a9b3c4d5e6f","plan_id":"0193b8a0-4d2e-7f10-9a3b-2c4d6e8f0a1b","reason":"launch promotion"}
```

```http
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
Location: /api/v1/admin/subscriptions/0193b8b1-7e3f-7a21-8c4d-1e2f3a4b5c6d

{"data":{"id":"0193b8b1-7e3f-7a21-8c4d-1e2f3a4b5c6d","status":"active","plan":{"id":"0193b8a0-4d2e-7f10-9a3b-2c4d6e8f0a1b","code":"monthly","name":"Monthly"},"duration_days":30,"device_limit":3,"bandwidth_limit_bytes":null,"tier":"standard","allowed_regions":[],"starts_at":"2026-11-27T10:10:05.204417Z","ends_at":"2026-12-27T10:10:05.204417Z","cancel_at_period_end":false,"suspended_at":null,"ended_at":null,"end_reason":null,"created_at":"2026-11-27T10:10:05.204417Z","user_id":"0193b7e2-5c1a-7d40-8f2e-6a9b3c4d5e6f","source":"admin","suspend_reason":null,"granted_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","updated_at":"2026-11-27T10:10:05.204417Z"},"meta":{"request_id":"5a7c9e1f3b4d6a8c0e1f3b5d7a9c1e2f"}}
```

Granting again while that subscription is current:

```http
HTTP/1.1 409 Conflict
Content-Type: application/json; charset=utf-8

{"error":{"code":"conflict","message":"the user already has a current subscription; extend it instead","request_id":"6b8d0f2a4c5e7b9d1f2a4c6e8b0d2f3a"}}
```

#### `GET /api/v1/admin/subscriptions/{subscriptionID}` and `/history`

`GET /subscriptions/{subscriptionID}` returns the admin subscription.
`GET /subscriptions/{subscriptionID}/history` returns every state change,
oldest first (append-only, at most 1000, not paginated). Entry fields:
`id`, `event` (`activated`, `extended`, `suspended`, `reactivated`,
`cancellation_scheduled`, `cancellation_withdrawn`, `cancelled`,
`expired`), `from_status` (`null` for `activated`), `to_status`,
`ends_at_before` (set on extensions), `ends_at_after`, `actor_type`
(`user` for an administrator, `system` for expiry and account deletion),
`actor_id`, `reason`, `occurred_at`. Errors: 400, 401, 403, 404.

#### `POST /api/v1/admin/subscriptions/{subscriptionID}/extend` — add time

Body: `days` (required, 1–3660), `reason` (optional, at most 500
characters). Adds `days` to the **later of now and the current `ends_at`**,
so a subscription whose period has already run out does not get the lapsed
time back. `active` and `suspended` subscriptions only. The expiry is
rescheduled. Extending is not naturally idempotent (each call adds time),
so send an `Idempotency-Key`.

Success: 200 admin subscription. Errors: 400, 401, 403, 404, 409
`conflict` (subscription expired or cancelled; Idempotency-Key reuse), 415,
422 (`days` missing or out of range, invalid `reason`).

```http
POST /api/v1/admin/subscriptions/0193b8b1-7e3f-7a21-8c4d-1e2f3a4b5c6d/extend HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json
Idempotency-Key: 8e4b2c7a-1f6d-4a39-b5e2-7c0d9a3f6b18

{"days":30,"reason":"service credit for the outage on 2026-11-26"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193b8b1-7e3f-7a21-8c4d-1e2f3a4b5c6d","status":"active","plan":{"id":"0193b8a0-4d2e-7f10-9a3b-2c4d6e8f0a1b","code":"monthly","name":"Monthly"},"duration_days":30,"device_limit":3,"bandwidth_limit_bytes":null,"tier":"standard","allowed_regions":[],"starts_at":"2026-11-27T10:10:05.204417Z","ends_at":"2027-01-26T10:10:05.204417Z","cancel_at_period_end":false,"suspended_at":null,"ended_at":null,"end_reason":null,"created_at":"2026-11-27T10:10:05.204417Z","user_id":"0193b7e2-5c1a-7d40-8f2e-6a9b3c4d5e6f","source":"admin","suspend_reason":null,"granted_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","updated_at":"2026-11-27T11:30:44.907316Z"},"meta":{"request_id":"7c9e1a3b5d6f8a0c2e3a5c7e9b1d3f4b"}}
```

`duration_days` stays the plan's snapshot; only `ends_at` moves. The
history gets an `extended` entry with `ends_at_before` and
`ends_at_after`.

#### `POST /api/v1/admin/subscriptions/{subscriptionID}/suspend` and `/reactivate`

`suspend` body: `reason` (required, 1–500 characters, no control
characters; visible to administrators only). `active` subscriptions only.
Sets `suspended`, queues removal of the user's VPN peers; the period keeps
running. While suspended, the user cannot register devices (403
`subscription_required`) but can still list, rename, revoke and rotate
keys.

`reactivate` (no body): `suspended` subscriptions only. Returns the
subscription to `active`; if the period ended while it was suspended, it
ends instead (`expired`, or `cancelled` with `end_reason:
cancelled_at_period_end` when a cancellation was scheduled). Check
`status` in the response.

Success: 200 admin subscription. Errors: 400, 401, 403, 404, 409
`conflict` (wrong state), 415 and 422 (`suspend` only).

#### `POST /api/v1/admin/subscriptions/{subscriptionID}/cancel` and `/withdraw-cancellation`

`cancel` body: `at_period_end` (required, boolean), `reason` (optional, at
most 500 characters). `true` schedules the end for `ends_at`
(`cancel_at_period_end: true`; the subscription stays usable until then);
`false` ends it now (`cancelled`, `end_reason: cancelled`) and queues
removal of the user's VPN peers. Current subscriptions only.

`withdraw-cancellation` (no body) clears a scheduled cancellation.

Success: 200 admin subscription. Errors: 400, 401, 403, 404, 409
`conflict` (subscription not current; `cancel` with `at_period_end: true`
when a cancellation is already scheduled; `withdraw-cancellation` when none
is scheduled), 415 and 422 (`cancel` only; `at_period_end` missing).

#### Devices

- `GET /users/{userID}/devices`: the user's devices as admin device objects.
  Query `status` = `active`, `revoked` or `all`; the default here is
  **every status**. Newest first, at most 500. Errors: 400, 401, 403, 404
  (unknown user), 422 (bad `status`).
- `GET /devices/{deviceID}`: one admin device object. Errors: 400, 401,
  403, 404.
- `POST /devices/{deviceID}/revoke` (no body): revokes the device and its
  key (`revoked_reason: admin`, `revoked_by` set) and queues removal of its
  VPN peers. Revoking an already revoked device returns it unchanged
  (200). Not allowed on the caller's own devices or a more privileged
  account's (403). Success: 200 admin device object. Errors: 400, 401,
  403, 404.

## Phase 4 — VPN nodes

Administration of the VPN node fleet: inventory, administrative state,
enrolment tokens, node client certificates and heartbeats. The node side
(enrolment, certificate renewal and heartbeats from the RouteVPN Agent) is
gRPC on the node gateway, not REST:
[grpc/node-registration.md](../grpc/node-registration.md),
[grpc/agent-protocol.md](../grpc/agent-protocol.md). The contract for every
REST operation is in [openapi.yaml](openapi.yaml). Error codes:
[error-codes.md](error-codes.md) (Phase 4 adds none). Module design:
[nodes](../modules/nodes.md). The customer-facing server list (`GET
/api/v1/vpn/servers`) is not part of Phase 4; it follows in Phase 5 (see
[Planned endpoints](#planned-endpoints)).

### Common rules (Phase 4)

Everything in the Phase 2 [common rules](#common-rules) applies (JSON
bodies, unknown fields and wrong types return 422, malformed JSON returns
400, a path ID that is not a UUID returns 400 `invalid_request` with `node
ID must be a UUID` or `certificate ID must be a UUID`, `Cache-Control:
no-store` on every response). In addition:

- **Access.** Every node endpoint is an admin endpoint: the [access
  requirements](#access-requirements) apply unchanged (bearer token, 2FA on
  the caller's account, then the permission). The permission of every route
  is in the [admin permission table](#admin). Nodes belong to no account,
  so the privilege hierarchy does not apply: the permission is the only
  check.
- **Permissions.** `nodes:read` (list and view nodes, certificates and
  heartbeats), `nodes:write` (create, edit, change the administrative
  state), `nodes:enrol` (issue enrolment tokens, revoke certificates).
  `superadmin` and `admin` hold all three; `support` holds `nodes:read`
  only.
- **Idempotency-Key.** Of these endpoints only `POST /api/v1/admin/nodes`
  honours it. `POST /api/v1/admin/nodes/{nodeID}/enrolment-token`
  deliberately does **not**: its response holds a secret, and storing the
  response for replay would store the secret. The header is ignored there,
  and every call issues a new token. Semantics:
  [api-conventions.md](api-conventions.md#idempotency).
- **Secrets.** The enrolment token is the only secret in this API. It
  appears once, in the response that issues it, and is stored only as a
  SHA-256 hash; it is never written to the audit log or the idempotency
  store. No endpoint returns a certificate's private key (it is generated
  on the node and never leaves it) or the certificate itself; certificates
  are listed by serial number and fingerprint.
- **Lists.** The node, certificate and heartbeat lists are bounded and not
  paginated (no `cursor`, no `pagination` in `meta`).
- **Rate limits.** None at the application level (Nginx per-IP limits
  only), like the other admin endpoints.
- **Audit.** Every change writes an audit entry in the same transaction:
  `admin.node_created`, `admin.node_updated` (the changed fields),
  `admin.node_state_changed` (`from`, `to`, `reason`),
  `admin.node_enrolment_token_issued` (whether it is a re-enrolment, how
  many unused tokens it replaced, the node's setup `kind` and
  `fleet_opt_in_pending`; never the token) and
  `admin.node_certificate_revoked` (certificate ID and serial). Setting a
  node to the state it already has writes nothing.

**Node lifecycle.** A node is created `pending` enrolment and
administratively `disabled`. An operator issues an enrolment token and
hands it to the node's Agent, which exchanges it on the node gateway for
its first client certificate (`RegisterNode`); the node is then
`enrolled`. Only an enrolled node can be enabled.

| Field | Values | Set by |
|---|---|---|
| `enrolment_status` | `pending` (never enrolled), `enrolled` | the node gateway, when an Agent completes enrolment; never reset |
| `admin_state` | `enabled`, `disabled`, `maintenance`, `draining` | operators, with the state endpoints below |
| `health` | `unknown`, `healthy`, `unhealthy` | the Core, from heartbeats; never by operators or the node |

- **Administrative state.** Any state can change to any other, except that
  `enabled` requires `enrolment_status: enrolled` (409 `conflict`
  otherwise). Only `enabled` nodes will receive new peers once peer
  placement exists (Phase 5); `draining` nodes keep their existing peers
  until they are moved; `disabled` and `maintenance` nodes get no new
  peers. In Phase 4 the state is recorded, reported to the Agent in every
  heartbeat response, and counted in the `routevpn_nodes` metric (enrolled
  nodes only).
- **Health.** `unknown` until the first heartbeat after enrolment (and again
  after a re-enrolment). A heartbeat reporting engine status `ok` makes an
  `unknown` node `healthy`; one reporting `degraded` or `down` makes the
  node `unhealthy` at once (`health_reason` `engine_degraded` or
  `engine_down`). No heartbeat for 45 seconds (3 missed at the 15-second
  interval) makes it `unhealthy` with `health_reason: heartbeat_missed`,
  detected by a worker sweep within about 10 seconds more. An `unhealthy`
  node becomes `healthy` again after 3 consecutive good heartbeats. Health
  and administrative state are independent: an enabled node can be
  unhealthy, and a disabled node keeps reporting health.

### Admin (Phase 4)

| Method and path | Permission | Success | Idempotency-Key |
|---|---|---|---|
| `GET /api/v1/admin/nodes` | `nodes:read` | 200 node list | — |
| `POST /api/v1/admin/nodes` | `nodes:write` | 201 node, `Location` header | yes |
| `GET /api/v1/admin/nodes/{nodeID}` | `nodes:read` | 200 node | — |
| `PATCH /api/v1/admin/nodes/{nodeID}` | `nodes:write` | 200 node | — |
| `POST /api/v1/admin/nodes/{nodeID}/enable` | `nodes:write` | 200 node | — |
| `POST /api/v1/admin/nodes/{nodeID}/disable` | `nodes:write` | 200 node | — |
| `POST /api/v1/admin/nodes/{nodeID}/maintenance` | `nodes:write` | 200 node | — |
| `POST /api/v1/admin/nodes/{nodeID}/drain` | `nodes:write` | 200 node | — |
| `POST /api/v1/admin/nodes/{nodeID}/decommission` | `nodes:write` (and `nodes:enrol`, checked by the service) | 200 node | — (naturally idempotent) |
| `PUT /api/v1/admin/nodes/{nodeID}/fleet` | `nodes:write` | 200 node | — (naturally idempotent) |
| `DELETE /api/v1/admin/nodes/{nodeID}` | `nodes:write` (and `nodes:enrol`, checked by the service) | 204; `409` unless the node never enrolled or is decommissioned, and never had a peer, session or usage | — |
| `POST /api/v1/admin/nodes/{nodeID}/enrolment-token` | `nodes:enrol` | 201 enrolment token | **no** (response holds a secret) |
| `GET /api/v1/admin/nodes/{nodeID}/certificates` | `nodes:read` | 200 certificate list | — |
| `POST /api/v1/admin/nodes/{nodeID}/certificates/{certificateID}/revoke` | `nodes:enrol` | 200 certificate | — |
| `GET /api/v1/admin/nodes/{nodeID}/heartbeats` | `nodes:read` | 200 heartbeat list | — |

**Node object**: `id`, `name`, `country_code`, `city`, `region_code`,
`public_host`, `vpn_port`, `max_peers`, `bandwidth_mbps` (the operator
fields below, as stored after normalisation), `enrolment_status`,
`enrolled_at` (the first enrolment; `null` while `pending`),
`admin_state`, `admin_state_reason` (the reason given with the last state
change, or `null`), `admin_state_changed_at`, `health`, `health_reason`
(`heartbeat_missed`, `engine_degraded`, `engine_down`, or `null` unless
`unhealthy`), `health_changed_at` (last change of `health` or its reason),
`consecutive_ok_heartbeats`, `last_heartbeat_at`, `agent_version` and
`capabilities` (as last reported by the Agent; `null` and `[]` before the
first enrolment), `latest_heartbeat` (the most recent heartbeat object, or
`null` before the first one), `sync` (ADR-0048: the node's revision sync,
or `null` for a node on the mailbox path; [nodes.md](../modules/nodes.md#sync-state-adr-0048)),
`tiers` (Phase 8: the plan tiers the node serves, sorted), `engine` (the node's `default` engine as the Agent last
reported it; `null` until reported, or when the node's engines all have
other IDs), `engines` (Phase 8: every engine the Agent reported, withdrawn
ones included, by `engine_id`; `[]` until reported), `decommissioned_at`,
`decommissioned_by` and `decommission_reason` (set once the node was
[decommissioned](#post-apiv1adminnodesnodeiddecommission--decommission-a-node);
`null` otherwise), `created_by` (the
administrator's user ID, or `null`), `created_at`, `updated_at`. Every
field is always present; unset ones are `null`.

**Engine object** (in `engine` and `engines`): `engine_id` (`default` for
an Agent with one engine), `kind`, `server_public_key` (base64),
`listen_port`, `ipv4_subnet`, `ipv6_subnet` (`null` without IPv6),
`params` (`key`/`value` pairs), `reported_at`, `withdrawn_at` (set when
the Agent stopped reporting the engine; a withdrawn engine gets no new
peers). `engine_id`, `ipv6_subnet` and `withdrawn_at` were added in
Phase 8.

**Heartbeat object**: `received_at`, `engine_status` (`ok`, `degraded`,
`down`), `engine_message` (at most 200 characters, or `null`),
`cpu_percent` (0–100), `memory_used_bytes`, `memory_total_bytes`,
`rx_bytes_per_second`, `tx_bytes_per_second`, `active_peers`,
`uptime_seconds`.

**Certificate object**: `id`, `serial` (hexadecimal), `fingerprint_sha256`
(SHA-256 of the DER certificate, 64 lowercase hex characters), `issuer`,
`not_before`, `not_after`, `issued_via` (`enrolment`, `renewal`), `status`
(`revoked` when `revoked_at` is set, else `expired` once `not_after` has
passed, else `active`; computed at request time), `created_at`,
`revoked_at`, `revoked_reason` (`admin`: revoked with the endpoint below;
`superseded`: replaced by a renewal; `re_enrolled`: replaced by a new
enrolment; `decommissioned`: the node was decommissioned; or `null`),
`revoked_by` (the administrator for `admin` and `decommissioned`, else
`null`).

#### `GET /api/v1/admin/nodes` — list nodes

Query parameters (all optional, combined with AND): `admin_state`
(`enabled`, `disabled`, `maintenance`, `draining`), `health` (`unknown`,
`healthy`, `unhealthy`), `region_code` (exact match against the stored,
lower-case code, e.g. `sg` or `us-east`; the filter is trimmed and
lower-cased first, like on create), `include_decommissioned` (`true` or
`false`, default `false`: decommissioned nodes are left out unless it is
`true`). Ordered by `name`, at most 1000 nodes (fleets are
small; not paginated). Each node includes its live health and its latest
heartbeat. Errors: 401, 403, 422 (unknown `admin_state` or `health`,
malformed `region_code`, `include_decommissioned` other than `true` or
`false`).

```http
GET /api/v1/admin/nodes?region_code=sg&health=healthy HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
X-Request-ID: 1d3f5b7c9e0a2c4e6b8d0f1a3c5e7b9d

{"data":[{"id":"0193c4e0-0000-7000-8000-000000000001","name":"sg-sin-01","country_code":"SG","city":"Singapore","region_code":"sg","public_host":"sg-sin-01.vpn.routevpn.example","vpn_port":51820,"max_peers":500,"bandwidth_mbps":1000,"enrolment_status":"enrolled","enrolled_at":"2026-11-27T12:14:52.380117Z","admin_state":"enabled","admin_state_reason":null,"admin_state_changed_at":"2026-11-27T12:20:09.512730Z","health":"healthy","health_reason":null,"health_changed_at":"2026-11-27T12:14:53.004821Z","consecutive_ok_heartbeats":412,"last_heartbeat_at":"2026-11-27T13:58:41.226590Z","agent_version":"1.0.0","capabilities":["amneziawg","metrics.v1"],"latest_heartbeat":{"received_at":"2026-11-27T13:58:41.226590Z","engine_status":"ok","engine_message":null,"cpu_percent":7.5,"memory_used_bytes":412090368,"memory_total_bytes":2061000704,"rx_bytes_per_second":1835008,"tx_bytes_per_second":5242880,"active_peers":37,"uptime_seconds":86913},"tiers":["standard"],"engine":null,"engines":[],"created_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","created_at":"2026-11-27T12:00:03.118204Z","updated_at":"2026-11-27T12:20:09.512730Z"}],"meta":{"request_id":"1d3f5b7c9e0a2c4e6b8d0f1a3c5e7b9d"}}
```

#### `POST /api/v1/admin/nodes` — add a node

Body (every field required except `tiers`):

| Field | Rules (applied after trimming surrounding spaces) |
|---|---|
| `name` | Lower-cased, then `^[a-z0-9][a-z0-9-]{1,62}$` (2–63 characters). Unique across the fleet (409 `conflict` otherwise). |
| `country_code` | Upper-cased, then two letters `^[A-Z]{2}$` (ISO 3166-1 alpha-2, e.g. `SG`; only the format is checked). |
| `city` | 1–100 characters, no control characters. |
| `region_code` | Lower-cased, then `^[a-z]{2}(-[a-z0-9]{1,16})?$` (e.g. `sg`, `us-east`); the same codes as a plan's `allowed_regions`. |
| `public_host` | The address clients connect to: a DNS name (at least two labels of letters, digits and inner `-`, each 1–63 characters; at most 253 characters; lower-cased, a trailing `.` removed; the last label not all digits) or an IP address literal (IPv4 or IPv6 without brackets or zone; not unspecified such as `0.0.0.0` or `::`, not multicast; an IPv4-mapped IPv6 address is stored as IPv4). |
| `vpn_port` | Integer 1–65535 (the AmneziaWG/WireGuard UDP port). |
| `max_peers` | Integer 1–20000 (a node's full peer set must fit one Agent message). |
| `bandwidth_mbps` | Integer 1–1000000. |
| `tiers` | Optional (Phase 8), default `["standard"]`. 1–16 plan tiers the node serves; each is lower-cased, then `^[a-z][a-z0-9_-]{0,31}$`. Duplicates are removed and the list is sorted. A subscription is placed only on nodes that serve its plan's tier. |

String fields are also limited to 1024 bytes of valid UTF-8 (`is too long
or not valid UTF-8`). Missing fields are all reported at once (`is
required`), before the format checks. No other field is accepted: there
is no field for enrolment or health data, and AmneziaWG obfuscation
parameters are reported by the node's Agent, never entered here, so a body
such as `{"awg_jc":4,...}` returns 422 (`is not a recognised field`).

The new node is `pending` enrolment, `disabled`, health `unknown`, with
`latest_heartbeat: null` and `capabilities: []`. Next, [issue an enrolment
token](#post-apiv1adminnodesnodeidenrolment-token--issue-an-enrolment-token),
and enable the node after it has enrolled. Accepts `Idempotency-Key`.

Success: 201 with the node and `Location: /api/v1/admin/nodes/{id}`.
Errors: 400 `invalid_request` (malformed JSON, empty body, invalid
`Idempotency-Key` header), 401, 403, 409 `conflict` (a node with this name
already exists; Idempotency-Key reused with a different body or still in
progress), 415, 422 (missing or invalid fields, unknown fields).

The `Idempotency-Key` value below is a readable example; any 8–200
printable ASCII characters without spaces are accepted, and a fresh UUID
per operation is recommended:

```http
POST /api/v1/admin/nodes HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json
Idempotency-Key: example-add-node-sg-sin-01

{"name":"sg-sin-01","country_code":"sg","city":"Singapore","region_code":"sg","public_host":"sg-sin-01.vpn.routevpn.example","vpn_port":51820,"max_peers":500,"bandwidth_mbps":1000}
```

```http
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
Location: /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001
X-Request-ID: 2e4a6c8d0f1b3d5f7a9c1e2b4d6f8a0c

{"data":{"id":"0193c4e0-0000-7000-8000-000000000001","name":"sg-sin-01","country_code":"SG","city":"Singapore","region_code":"sg","public_host":"sg-sin-01.vpn.routevpn.example","vpn_port":51820,"max_peers":500,"bandwidth_mbps":1000,"enrolment_status":"pending","enrolled_at":null,"admin_state":"disabled","admin_state_reason":null,"admin_state_changed_at":"2026-11-27T12:00:03.118204Z","health":"unknown","health_reason":null,"health_changed_at":"2026-11-27T12:00:03.118204Z","consecutive_ok_heartbeats":0,"last_heartbeat_at":null,"agent_version":null,"capabilities":[],"latest_heartbeat":null,"tiers":["standard"],"engine":null,"engines":[],"created_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","created_at":"2026-11-27T12:00:03.118204Z","updated_at":"2026-11-27T12:00:03.118204Z"},"meta":{"request_id":"2e4a6c8d0f1b3d5f7a9c1e2b4d6f8a0c"}}
```

A retry with the same key and body replays this response with
`Idempotent-Replayed: true`; the node is not created twice. The same body
without a key (or with a new key) creates nothing either, because the name
is taken:

```http
HTTP/1.1 409 Conflict
Content-Type: application/json; charset=utf-8

{"error":{"code":"conflict","message":"a node with this name already exists (names of decommissioned nodes may be reused)","request_id":"3f5b7d9e1a2c4e6a8b0d2f3a5c7e9b1d"}}
```

Missing and invalid fields:

```http
POST /api/v1/admin/nodes HTTP/1.1
Content-Type: application/json

{"name":"x"}
```

```http
HTTP/1.1 422 Unprocessable Entity
Content-Type: application/json; charset=utf-8

{"error":{"code":"validation_failed","message":"request validation failed","request_id":"4a6c8e0f2b3d5f7b9d1e3a5c7f9b0d2e","details":[{"field":"country_code","reason":"is required"},{"field":"city","reason":"is required"},{"field":"region_code","reason":"is required"},{"field":"public_host","reason":"is required"},{"field":"vpn_port","reason":"is required"},{"field":"max_peers","reason":"is required"},{"field":"bandwidth_mbps","reason":"is required"}]}}
```

Once every field is present, format errors are reported per field, e.g.
`{"field":"name","reason":"must be 2-63 lowercase letters, digits or '-',
starting with a letter or digit"}`, `{"field":"public_host","reason":"must
be a DNS name or an IP address"}`, `{"field":"max_peers","reason":"must be
between 1 and 20000"}`.

#### `GET /api/v1/admin/nodes/{nodeID}` — one node

Returns the node object, including its live health and latest heartbeat.
Errors: 400 (not a UUID), 401, 403, 404 (unknown node).

#### `PATCH /api/v1/admin/nodes/{nodeID}` — edit a node

Body: any of the create fields, with the same rules; only the fields sent
change. At least one is required: `{}` (or a body whose fields are all
`null`) returns 400 `invalid_request` ("nothing to update"). `null` means
"unchanged"; no field can be cleared. Renaming to a name another node has
returns 409 `conflict`. The node's certificates identify it by its ID, not
by its name or address, so editing never requires re-enrolment. State,
enrolment and health fields cannot be set here (422, unknown field); use
the state endpoints.

Success: 200 node. Errors: 400 (not a UUID, malformed JSON, nothing to
update), 401, 403, 404, 409 `conflict` (name taken), 415, 422.

```http
PATCH /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001 HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"max_peers":750,"bandwidth_mbps":2500}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193c4e0-0000-7000-8000-000000000001","name":"sg-sin-01","country_code":"SG","city":"Singapore","region_code":"sg","public_host":"sg-sin-01.vpn.routevpn.example","vpn_port":51820,"max_peers":750,"bandwidth_mbps":2500,"enrolment_status":"pending","enrolled_at":null,"admin_state":"disabled","admin_state_reason":null,"admin_state_changed_at":"2026-11-27T12:00:03.118204Z","health":"unknown","health_reason":null,"health_changed_at":"2026-11-27T12:00:03.118204Z","consecutive_ok_heartbeats":0,"last_heartbeat_at":null,"agent_version":null,"capabilities":[],"latest_heartbeat":null,"tiers":["standard"],"engine":null,"engines":[],"created_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","created_at":"2026-11-27T12:00:03.118204Z","updated_at":"2026-11-27T12:05:40.771093Z"},"meta":{"request_id":"5b7d9f1a3c4e6b8d0f2a4c6e8a1b3d5f"}}
```

#### `POST /api/v1/admin/nodes/{nodeID}/enable`, `/disable`, `/maintenance` and `/drain` — change the administrative state

Each sets `admin_state` to `enabled`, `disabled`, `maintenance` or
`draining` respectively ([node lifecycle](#common-rules-phase-4)). The body
is optional: send none, or `{"reason":"..."}` with `Content-Type:
application/json`. `reason` is at most 500 characters after trimming,
without control characters; an empty or blank reason counts as none. The
reason is shown to administrators only (`admin_state_reason`) and recorded
in the audit log.

A change sets `admin_state`, replaces `admin_state_reason` with the new
reason (or `null` when none is given) and sets `admin_state_changed_at`.
Requesting the state the node already has changes nothing, not even the
reason, and returns the node (200). `enable` requires a node that has
completed enrolment (`enrolment_status: enrolled`); a `pending` node
returns 409 `conflict`. Enabling does not require the node to be healthy.
`disable`, `maintenance` and `drain` work in any enrolment status.

Success: 200 node. Errors: 400 (not a UUID, malformed JSON), 401, 403, 404,
409 `conflict` (`enable` on a node that has not enrolled), 415 (a body
without `Content-Type: application/json`), 422 (invalid `reason`, unknown
fields).

```http
POST /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/maintenance HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"reason":"kernel upgrade"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193c4e0-0000-7000-8000-000000000001","name":"sg-sin-01","country_code":"SG","city":"Singapore","region_code":"sg","public_host":"sg-sin-01.vpn.routevpn.example","vpn_port":51820,"max_peers":750,"bandwidth_mbps":2500,"enrolment_status":"enrolled","enrolled_at":"2026-11-27T12:14:52.380117Z","admin_state":"maintenance","admin_state_reason":"kernel upgrade","admin_state_changed_at":"2026-11-27T14:02:17.640385Z","health":"healthy","health_reason":null,"health_changed_at":"2026-11-27T12:14:53.004821Z","consecutive_ok_heartbeats":427,"last_heartbeat_at":"2026-11-27T14:02:11.903452Z","agent_version":"1.0.0","capabilities":["amneziawg","metrics.v1"],"latest_heartbeat":{"received_at":"2026-11-27T14:02:11.903452Z","engine_status":"ok","engine_message":null,"cpu_percent":6.25,"memory_used_bytes":409993216,"memory_total_bytes":2061000704,"rx_bytes_per_second":1572864,"tx_bytes_per_second":4718592,"active_peers":35,"uptime_seconds":87124},"tiers":["standard"],"engine":null,"engines":[],"created_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","created_at":"2026-11-27T12:00:03.118204Z","updated_at":"2026-11-27T14:02:17.640385Z"},"meta":{"request_id":"6c8e0a2b4d5f7a9c1e3b5d7f9a0c2e4b"}}
```

Enabling a node that has not enrolled yet:

```http
POST /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000003/enable HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 409 Conflict
Content-Type: application/json; charset=utf-8

{"error":{"code":"conflict","message":"the node must complete enrolment before it can be enabled","request_id":"7d9f1b3c5e6a8c0e2f4a6c8e0b1d3f5a"}}
```

#### `PUT /api/v1/admin/nodes/{nodeID}/fleet` — opt a node in or out of the fleet

Sets whether the node may hold fleet installations
([ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
decision 51). Body (required, JSON): `{"enabled": true}` or
`{"enabled": false}`; `enabled` is required and unknown fields are refused.
Needs `nodes:write` (and, as every admin route, enrolled 2FA). New nodes
are opted out: an Agent that reports the fleet capability does not make
its node a fleet node until an operator opts it in. Opting a node out
makes it ineligible (`fleet.reason` `not_enabled`), and the worker revokes
its fleet installations, at most 4,096 per minute. A change is audited
(`admin.node_fleet_changed`, with `from` and `to`); setting the current
value again changes nothing and is not audited. Exception: on a node set up
with `kind: fleet` that still waits for its probe (`auto_enable`), the
request (even with the current value) cancels the automatic enable and
fleet opt-in: `auto_enable` becomes `false`, audited with
`auto_enable_cancelled` (decision 55).

Success: 200 node (with `fleet_enabled`). Errors: 400 (not a UUID,
malformed JSON), 401, 403 (no `nodes:write`, or 2FA not enrolled), 404,
409 `conflict` (the node is decommissioned), 415, 422 (missing or
non-boolean `enabled`, unknown fields).

```http
PUT /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/fleet HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"enabled":true}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193c4e0-0000-7000-8000-000000000001","name":"sg-sin-01","country_code":"SG","city":"Singapore","region_code":"sg","public_host":"sg-sin-01.vpn.routevpn.example","vpn_port":51820,"max_peers":750,"bandwidth_mbps":2500,"enrolment_status":"enrolled","enrolled_at":"2026-11-27T12:14:52.380117Z","admin_state":"enabled","admin_state_reason":null,"admin_state_changed_at":"2026-11-27T12:20:00.000000Z","health":"healthy","health_reason":null,"health_changed_at":"2026-12-20T07:58:05.118734Z","consecutive_ok_heartbeats":12,"last_heartbeat_at":"2026-12-20T08:00:20.903452Z","agent_version":"1.4.0","capabilities":["peers.v1","peersync.v1","fleet_address.v1"],"latest_heartbeat":null,"tiers":["standard"],"engine":null,"engines":[],"auto_enable":false,"fleet_enabled":true,"probe":{"requested_at":null,"next_at":null,"consecutive_failures":0,"last":null},"decommissioned_at":null,"decommissioned_by":null,"decommission_reason":null,"created_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","created_at":"2026-11-27T12:00:03.118204Z","updated_at":"2026-12-20T08:00:21.000000Z"},"meta":{"request_id":"3d5f7a9c1e2b4d6f8a0c2e4b6d8f0a1c"}}
```

#### `POST /api/v1/admin/nodes/{nodeID}/decommission` — decommission a node

Retires a node that will not come back
([nodes.md](../modules/nodes.md#decommissioning)). Body (required, JSON):
`{"reason":"..."}`, 1–500 characters after trimming, without control
characters. Needs `nodes:write` and `nodes:enrol`. The node must not be
`enabled`: disable it, or put it into maintenance or draining, first.

In one transaction the node is marked decommissioned and `disabled`, every
live connection on it is marked `revoked` by the Core (the node's Agent
can no longer confirm it; connections that were `provisioning` or `active`
get `revoke_reason: node_decommissioned`), its active certificates are
revoked (`revoked_reason: decommissioned`) and its unused enrolment token
is invalidated, so the node gateway refuses its Agent. The change is
audited (`admin.node_decommissioned`). Devices get a connection on another
node on their next `POST /api/v1/vpn/connect`. The Core does not remove the
peers from the server itself: shut it down or uninstall 3x-ui.

The node stays readable (`GET /api/v1/admin/nodes/{nodeID}`, and the list
with `include_decommissioned=true`). Afterwards `PATCH`, the state
endpoints, `enrolment-token`, `setup-command` and `probe` answer 409
`conflict`. Decommissioning it again changes nothing, not even the reason,
and returns the node (200, no audit entry).

Success: 200 node. Errors: 400 (not a UUID, malformed JSON), 401, 403 (no
`nodes:write`, or no `nodes:enrol`), 404, 409 `conflict` (the node is
`enabled`), 415, 422 (missing or invalid `reason`, unknown fields).

```http
POST /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/decommission HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"reason":"provider closed the datacentre"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193c4e0-0000-7000-8000-000000000001","name":"sg-sin-01","country_code":"SG","city":"Singapore","region_code":"sg","public_host":"sg-sin-01.vpn.routevpn.example","vpn_port":51820,"max_peers":750,"bandwidth_mbps":2500,"enrolment_status":"enrolled","enrolled_at":"2026-11-27T12:14:52.380117Z","admin_state":"disabled","admin_state_reason":"provider closed the datacentre","admin_state_changed_at":"2026-12-11T09:30:12.204517Z","health":"unhealthy","health_reason":"heartbeat_missed","health_changed_at":"2026-12-10T22:41:05.118734Z","consecutive_ok_heartbeats":0,"last_heartbeat_at":"2026-12-10T22:40:20.903452Z","agent_version":"1.0.0","capabilities":["amneziawg","metrics.v1"],"latest_heartbeat":null,"tiers":["standard"],"engine":null,"engines":[],"auto_enable":false,"probe":{"requested_at":null,"next_at":null,"consecutive_failures":0,"last":null},"decommissioned_at":"2026-12-11T09:30:12.204517Z","decommissioned_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","decommission_reason":"provider closed the datacentre","created_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f","created_at":"2026-11-27T12:00:03.118204Z","updated_at":"2026-12-11T09:30:12.204517Z"},"meta":{"request_id":"2c4e6a8b0d1f3a5c7e9b1d3f5a7c9e0b"}}
```

An enabled node:

```http
HTTP/1.1 409 Conflict
Content-Type: application/json; charset=utf-8

{"error":{"code":"conflict","message":"disable the node, or put it into maintenance or draining, before decommissioning it","request_id":"3d5f7b9c1e2a4c6e8a0c2e4b6d8f0a1c"}}
```

#### `POST /api/v1/admin/nodes/{nodeID}/enrolment-token` — issue an enrolment token

No request body (any body is ignored). Issues a single-use token that lets
the node's Agent enrol as **this** node: the Agent sends it with its
certificate signing request in `RegisterNode` on the node gateway and
receives its first client certificate
([grpc/node-registration.md](../grpc/node-registration.md)). The token has
the form `rvn_enrol_` followed by 43 base64url characters (the prefix
makes a leaked token recognisable to secret scanners) and expires one hour
after issue (`expires_at`).

- **Shown once.** The plaintext is in this response only and is stored as a
  SHA-256 hash. Hand it to the Agent over a secure channel; do not paste it
  into tickets or chat.
- **Not idempotent.** `Idempotency-Key` is ignored. Every call issues a new
  token and invalidates every earlier unused token of the node. If a
  response is lost in transit, call again: the new call makes the lost
  token useless.
- **Any state.** Tokens can be issued for a node in any administrative
  state.
- **Re-enrolment.** For an already enrolled node, a new token allows
  re-enrolment (for example after a key compromise). The node's existing
  certificates keep working until the new enrolment completes; then they
  are revoked (`revoked_reason: re_enrolled`) and health resets to
  `unknown`.

Success: 201 with `node_id`, `token` and `expires_at` (no `Location`
header). Errors: 400 (not a UUID), 401, 403, 404 (unknown node).

```http
POST /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/enrolment-token HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Cache-Control: no-store
X-Request-ID: 8e0a2c4d6f7b9d1f3a5c7e9b0d2f4a6c

{"data":{"node_id":"0193c4e0-0000-7000-8000-000000000001","token":"rvn_enrol_EXAMPLE-not-a-real-token-000000000000000000","expires_at":"2026-11-27T13:10:44.305818Z"},"meta":{"request_id":"8e0a2c4d6f7b9d1f3a5c7e9b0d2f4a6c"}}
```

The `token` value above is a placeholder in the real format; a real token
is random.

#### `GET /api/v1/admin/nodes/{nodeID}/certificates` — a node's certificates

Every client certificate issued to the node (by enrolment or renewal),
newest first, at most 100. Only metadata is returned: no certificate
body, and never a private key. Errors: 400 (not a UUID), 401, 403, 404
(unknown node).

```http
GET /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/certificates HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":[{"id":"0193c4f0-0000-7000-8000-000000000002","serial":"5a1e0c9d3b7f2a4e6c8d0b1f3a5c7e9d","fingerprint_sha256":"1282f91b236f159097784720c30d2cb82080f305cafe37e4bf1fb9543f894f23","issuer":"CN=RouteVPN Node Issuing CA","not_before":"2026-11-27T12:13:52Z","not_after":"2026-12-27T12:14:52Z","issued_via":"enrolment","status":"active","created_at":"2026-11-27T12:14:52.380117Z","revoked_at":null,"revoked_reason":null,"revoked_by":null}],"meta":{"request_id":"9f1b3d5e7a8c0e2a4b6d8f0a1c3e5b7d"}}
```

#### `POST /api/v1/admin/nodes/{nodeID}/certificates/{certificateID}/revoke` — revoke a certificate

No request body (any body is ignored). Revokes one of the node's
certificates (`revoked_reason: admin`, `revoked_by` set to the caller).
The node gateway refuses the certificate from the next call on, including
on connections that are already open, so the Agent can no longer send
heartbeats or renew with it. The node's administrative state and
enrolment status do not change. If the node has no other active
certificate, its heartbeats stop being accepted and its health becomes
`unhealthy` (`heartbeat_missed`) about 45 seconds later. To bring the node
back, issue a new enrolment token and re-enrol it. After a
suspected key compromise, disable the node first, then revoke, then
re-enrol.

Revoking a certificate that is already revoked (for any reason) returns it
unchanged (200) and writes no audit entry. A certificate ID that belongs
to another node returns 404.

Success: 200 certificate. Errors: 400 (a path ID that is not a UUID), 401,
403, 404 (unknown node, or no such certificate on this node).

```http
POST /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/certificates/0193c4f0-0000-7000-8000-000000000002/revoke HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":{"id":"0193c4f0-0000-7000-8000-000000000002","serial":"5a1e0c9d3b7f2a4e6c8d0b1f3a5c7e9d","fingerprint_sha256":"1282f91b236f159097784720c30d2cb82080f305cafe37e4bf1fb9543f894f23","issuer":"CN=RouteVPN Node Issuing CA","not_before":"2026-11-27T12:13:52Z","not_after":"2026-12-27T12:14:52Z","issued_via":"enrolment","status":"revoked","created_at":"2026-11-27T12:14:52.380117Z","revoked_at":"2026-11-27T14:20:05.118734Z","revoked_reason":"admin","revoked_by":"0193b7d0-1a2b-7c3d-8e4f-5a6b7c8d9e0f"},"meta":{"request_id":"0a2c4e6f8b9d1f3b5c7e9a1d2f4b6c8e"}}
```

#### `GET /api/v1/admin/nodes/{nodeID}/heartbeats` — recent heartbeats

The node's most recent heartbeat objects, newest first. Query: `limit`
(integer 1–500, default 100; no cursor). Heartbeats are kept for 7 days.
Errors: 400 (not a UUID), 401, 403, 404 (unknown node), 422 (`limit` not
an integer: `must be an integer`; out of range: `must be between 1 and
500`).

```http
GET /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/heartbeats?limit=2 HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store

{"data":[{"received_at":"2026-11-27T13:58:41.226590Z","engine_status":"ok","engine_message":null,"cpu_percent":7.5,"memory_used_bytes":412090368,"memory_total_bytes":2061000704,"rx_bytes_per_second":1835008,"tx_bytes_per_second":5242880,"active_peers":37,"uptime_seconds":86913},{"received_at":"2026-11-27T13:58:26.219034Z","engine_status":"ok","engine_message":null,"cpu_percent":8,"memory_used_bytes":411566080,"memory_total_bytes":2061000704,"rx_bytes_per_second":1966080,"tx_bytes_per_second":5505024,"active_peers":37,"uptime_seconds":86898}],"meta":{"request_id":"1b3d5f7a9c0e2b4d6f8a0c1e3b5d7f9a"}}
```

## Phase 5 — VPN connections

Design: [vpn-provisioning.md](../modules/vpn-provisioning.md),
[scheduler.md](../modules/scheduler.md), [ipam.md](../modules/ipam.md),
[sessions.md](../modules/sessions.md). All endpoints need a bearer token.
The customer endpoints act on the caller's own resources only; another
account's connection is `404`.

### Customer endpoints

| Endpoint | Success | Idempotency-Key | Rate limit |
|---|---|---|---|
| `GET /api/v1/vpn/servers` | 200 region list | — | — |
| `POST /api/v1/vpn/connect` | 201 new connection, 200 existing one; `Location` header | yes | 60/hour per device, at most 240/hour per account (fails closed: 503) |
| `POST /api/v1/vpn/disconnect` | 204 | — | — |
| `GET /api/v1/vpn/connections?status=live\|all` | 200 connection list (without configuration) | — | — |
| `GET /api/v1/vpn/connections/{connectionID}` | 200 connection with configuration once `active` | — | — |
| `GET /api/v1/vpn/sessions` | 200 the 50 most recent sessions | — | — |

**Connection object**:
- `id`, `device_id`;
- `status`: `provisioning`, `active`, `revoking`, `revoked` or `failed`;
- `address`: the IPv4 tunnel address, `/32`;
- `address_v6` (Phase 8): the IPv6 tunnel address, `/128`, on a
  dual-stack server; otherwise `null`;
- `created_at`, `activated_at`, `revoked_at`;
- on the single-connection endpoints and connect only:
  - `server`: `region_code`, `country_code`, `city`. Never a host name or
    node ID.
  - `config`: `null` unless `active`. Otherwise `address` (the interface
    addresses, comma-separated: IPv4 first, then IPv6 on a dual-stack
    server, e.g. `10.8.1.2/32, fd86:ea04:1115::2/128`), `dns`, `mtu`,
    `obfuscation` (`key`/`value` pairs in configuration-file order:
    `Jc` … `I5`, then any AmneziaWG 3.1 fields the server uses, such as
    `HeaderProtectionKey` or `RandomTrailers`),
    `server_public_key`, `endpoint` (`host:port`), `allowed_ips`,
    `persistent_keepalive`, and `text`, the rendered configuration file.
    **The configuration has no `PrivateKey` line:** the app adds the
    device's own key. For a key the Core holds, the complete file is
    `GET /api/v1/devices/{deviceID}/config`.

**Session object**:
- `id`, `connection_id`, `device_id`;
- `status`: `connected`, `idle` or `disconnected`, derived from
  `last_handshake_at` at request time;
- `started_at`, `last_handshake_at`, `ended_at`;
- `end_reason`: `timeout`, `peer_revoked` or `null`.

#### `GET /api/v1/vpn/servers` — where the caller can connect

The regions that have at least one node able to take a new peer right now.
Each region has:
- `region_code`, `country_code`, and `cities` (sorted);
- `load`: `low` below 50 % of the region's capacity in use, `medium`
  below 80 %, `high` otherwise;
- `allowed`: true when the caller has an active subscription that
  includes the region.

No host names, addresses or node IDs are shown. Errors: 401.

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8

{"data":[{"region_code":"de","country_code":"DE","cities":["Frankfurt"],"load":"low","allowed":false},{"region_code":"sg","country_code":"SG","cities":["Singapore"],"load":"medium","allowed":true}],"meta":{"request_id":"5b7d9f1a3c5e7a9c1e3b5d7f9a1c3e5b"}}
```

#### `POST /api/v1/vpn/connect` — connect a device

Body:
- `device_id` (required): one of the caller's devices;
- `region_code` (optional): `^[a-z]{2}(-[a-z0-9]{1,16})?$`, case-insensitive.
  Absent, empty or `auto` (any case) means auto: the Core chooses the
  server (ADR-0040).
- `country_code` (optional): an ISO 3166-1 alpha-2 country, any case: any
  server in that country, chosen as for auto (below), so the app can offer
  "the fastest server in a country". Not together with a region (422,
  `details[0].field` `country_code`); empty means none. Apps send it only
  when `GET /api/v1/app/config` reports `features.country_connect`.
- `scope` (optional, ADR-0048): `session` or `fleet`. Absent: the device's
  fleet installation when `VPN_FLEET_MODE` includes the account and a usable
  fleet server exists (in the region, if one is given), else a session
  connection. `session`: never the fleet. `fleet`: never a session
  connection; `503 no_server_available` when the fleet cannot serve the
  request. Any other value (also `""`): 422.

A fleet answer has the same shape: the installation on one server
(existing `200`, new `201`); the device's session connection is left in
place.

Every call checks all of the following again:
- the account is active;
- there is an active subscription, and the region is in its
  `allowed_regions` (for a country: at least one allowed region has a
  server in it);
- the device is active and has a current key.

**An existing connection is returned (`200`)** if the device has a live one
with its current key, on a node that can still serve it, in the requested
region or country. Otherwise a new connection is created (`201`) in `provisioning`,
and any previous one is revoked (`moved`).

**Auto placement** (also used within the country of a `country_code`
connect) depends on `SCHEDULER_AUTO_MODE`
([configuration](../operations/configuration.md#auto-placement-api-adr-0040)):
- `legacy` (default): eligible nodes only, then one of the least loaded.
- `shadow`: the same placement; the Core only measures what `geo` would
  choose (aggregate metrics).
- `geo`: the Core uses the approximate location of the caller's IP address
  from Cloudflare (`CF-IPCountry`, `cf-iplatitude`, `cf-iplongitude`) to
  prefer the nearest regions, then healthy, lightly loaded nodes. The
  location is never logged; since ADR-0049 it is recorded on the device
  and in its connect history. A request from one of the fleet's own
  addresses (a device calling through its tunnel) has no location of its
  own: Auto then uses the device's last known location when it is at most
  7 days old. A device's existing connection
  is also replaced (`201`, old one revoked `moved`) when its node has gone
  over a load limit, fails its routine probe, or (auto, location known) is
  more than `SCHEDULER_MOVE_RTT_MS` farther than the best region, provided
  another node can take it. Smaller differences never move a device.

Poll `GET /api/v1/vpn/connections/{id}` until `status` is `active`; the
configuration is then included. If it becomes `failed`, connect again.
Accepts `Idempotency-Key`.

Errors:
- 400: malformed JSON or `Idempotency-Key`;
- 401;
- 403:
  - `subscription_required`: no active subscription;
  - `account_suspended`: the account is not active;
  - `forbidden`: the region is not in the plan (for a country: none of the
    plan's regions has a server in it);
- 404: the device is not the caller's;
- 409 `conflict`: the device is revoked or has no active key, or the
  Idempotency-Key was reused;
- 415;
- 422: `device_id` is not a UUID, `region_code` is malformed (neither a
  region code nor `auto`), or `country_code` is not two letters or comes
  with a region;
- 429;
- 503 `no_server_available` with `Retry-After: 30`: no node can take the
  peer now.

```http
POST /api/v1/vpn/connect HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json
Idempotency-Key: 6c1f0b0e-2f63-4c1e-9d55-0f4a1b2c3d4e

{"device_id":"0193c5a1-7d2e-7f00-8a1b-2c3d4e5f6a7b","region_code":"sg"}
```

```http
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Location: /api/v1/vpn/connections/0193c5b0-1111-7aaa-8bbb-ccccdddd0001

{"data":{"id":"0193c5b0-1111-7aaa-8bbb-ccccdddd0001","device_id":"0193c5a1-7d2e-7f00-8a1b-2c3d4e5f6a7b","status":"provisioning","address":"10.8.1.2/32","address_v6":null,"server":{"region_code":"sg","country_code":"SG","city":"Singapore"},"created_at":"2026-11-27T14:02:11.402118Z","activated_at":null,"revoked_at":null,"config":null},"meta":{"request_id":"6c8e0a2b4d6f8b0d2e4a6c8e0b2d4f6a"}}
```

No server:

```http
HTTP/1.1 503 Service Unavailable
Content-Type: application/json; charset=utf-8
Retry-After: 30

{"error":{"code":"no_server_available","message":"no VPN server is available right now; retry later","request_id":"7d9f1b3c5e7a9c1e3f5b7d9a1c3e5f7b"}}
```

#### `GET /api/v1/vpn/connections/{connectionID}` — a connection and its configuration

Errors:
- 400: malformed ID;
- 401;
- 404: unknown, or another account's;
- 503 `no_server_available`: the connection's node has lost its engine
  report. This is not expected in normal operation.

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8

{"data":{"id":"0193c5b0-1111-7aaa-8bbb-ccccdddd0001","device_id":"0193c5a1-7d2e-7f00-8a1b-2c3d4e5f6a7b","status":"active","address":"10.8.1.2/32","address_v6":null,"server":{"region_code":"sg","country_code":"SG","city":"Singapore"},"created_at":"2026-11-27T14:02:11.402118Z","activated_at":"2026-11-27T14:02:11.871530Z","revoked_at":null,"config":{"address":"10.8.1.2/32","dns":["1.1.1.1","1.0.0.1"],"mtu":1280,"obfuscation":[{"key":"Jc","value":"4"},{"key":"Jmin","value":"40"},{"key":"Jmax","value":"70"},{"key":"S1","value":"15"},{"key":"S2","value":"35"},{"key":"H1","value":"1015214312"},{"key":"H2","value":"1350826210"},{"key":"H3","value":"1797442106"},{"key":"H4","value":"2045112961"}],"server_public_key":"MM1dQk3m0mI7d1n2bSxk0K5d2Yt7c3q9w4e6r8t0yVY=","endpoint":"sg-sin-01.vpn.routevpn.example:51820","allowed_ips":["0.0.0.0/0","::/0"],"persistent_keepalive":25,"text":"[Interface]\nAddress = 10.8.1.2/32\nDNS = 1.1.1.1, 1.0.0.1\nMTU = 1280\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 15\nS2 = 35\nH1 = 1015214312\nH2 = 1350826210\nH3 = 1797442106\nH4 = 2045112961\n\n[Peer]\nPublicKey = MM1dQk3m0mI7d1n2bSxk0K5d2Yt7c3q9w4e6r8t0yVY=\nEndpoint = sg-sin-01.vpn.routevpn.example:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"}},"meta":{"request_id":"8e0a2c4d6f8b0d2f4a6c8e0b2d4f6a8c"}}
```

#### `POST /api/v1/vpn/disconnect` — disconnect a device

Body: `{"device_id": "<uuid>"}`. Ends the device's use of its connection
**without** removing the peer from its node (ADR-0028): every peer change on
a 3x-ui inbound interrupts all of its clients for about 15 s, so the next
connect returns the same connection (`200`). Connections with neither a
connect nor a handshake for `VPN_PEER_IDLE_TTL` (default 24 h) are revoked
with reason `idle`; revoking the device removes its connection at once.
Returns 204 also when there was nothing to disconnect. Errors: 400, 401, 404 (the device is not the
caller's), 415, 422.

#### `GET /api/v1/vpn/sessions` — connection history

The caller's 50 most recent sessions, newest first. Sessions come from
the node's handshake reports, not from connect calls. `ip` and `country` say
where the device last connected to its VPN server from, `first_ip` and
`first_country` where at the start of the session; `null` when the server
does not report addresses or the country is unknown. The country is worked
out from the address and can be wrong
([ADR-0058](../architecture/architecture-decisions/0058-vpn-connection-origin.md)).

### Admin (Phase 5)

| Endpoint | Permission | Success |
|---|---|---|
| `GET /api/v1/admin/nodes/{nodeID}/ip-pool` | `nodes:read` | 200 pool (404 if none) |
| `PUT /api/v1/admin/nodes/{nodeID}/ip-pool` | `nodes:write` | 200 pool |
| `POST /api/v1/admin/nodes/{nodeID}/reconcile` | `nodes:write` | 202 `{node_id, queued}` |
| `GET /api/v1/admin/peers` | `peers:read` | 200 peer list |
| `GET /api/v1/admin/peers/{peerID}` | `peers:read` | 200 peer with `events` |
| `POST /api/v1/admin/peers/{peerID}/revoke` | `peers:revoke` | 200 peer |
| `GET /api/v1/admin/vpn-sessions` | `peers:read` | 200 session list |

**Pool object**:
- `node_id`, `engine_id` (Phase 8), `cidr`, `family` (`4`, or `6` since
  Phase 8);
- `server_address`: the engine's own tunnel address (the first host);
- `size`: usable peer addresses;
- `live`: addresses held by live peers;
- `quarantined`: addresses released less than 24 h ago;
- `created_at`, `updated_at`.

**Peer object (admin)**:
- `id`, `user_id`, `device_id`, `device_key_id`, `node_id`, `engine_id`
  (Phase 8), `address`, `address_v6` (Phase 8; `null` when IPv4 only),
  `status`;
- `generation` and `applied_generation`;
- `revoke_reason`: `disconnected` (before ADR-0028), `moved`, `admin`,
  `idle`, `bandwidth_exceeded`, `node_decommissioned` (the node was
  decommissioned while the peer was live; the Core marked it `revoked`),
  or a Phase 3 revocation reason;
- `last_error`;
- `created_at`, `updated_at`, `activated_at`, `revoke_requested_at`,
  `revoked_at`.

Each entry in `events` has `event`, `from_status`, `to_status`,
`generation`, `detail` and `created_at`.

#### `PUT /api/v1/admin/nodes/{nodeID}/ip-pool` — set the node's address pool

Since Phase 8 this is the IPv4 pool of the node's `default` engine, the
same as `PUT …/engines/default/ip-pools/ipv4`
([Phase 8](#phase-8--engines-ipv6-and-tiers)).

Body: `{"cidr": "10.8.1.0/24"}`.
- **Prefix rules.** A network address, `/16` to `/29`, inside
  `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` or `100.64.0.0/10`.
- **Must match the engine.** It must equal the subnet the node's engine
  reports (`engine.ipv4_subnet` on the node); otherwise the node receives
  no peers.
- **Audit.** `admin.node_ip_pool_set`.

Errors:
- 401, 403;
- 404: unknown node;
- 409 `conflict`: the pool has live connections, or the prefix overlaps
  another pool of the node;
- 415;
- 422: the reason names the rule, e.g. `must be inside 10.0.0.0/8, …` or
  `use the network address (10.8.1.0/24)`.

#### `POST /api/v1/admin/nodes/{nodeID}/reconcile` — repair a node now

Queues a reconciliation of the node (reason `admin`) and returns `202` with
`{"node_id": …, "queued": true}`. Audited as `admin.node_reconcile_requested`.
Errors: 401, 403, 404.

#### `GET /api/v1/admin/peers` — list peers

Filters: `user_id`, `device_id`, `node_id` (UUIDs), `status` (`live` or
`all`, default `all`), `scope` (`session` or `fleet`; absent: both),
`limit`. Newest first. Each peer has `scope`. Errors: 401, 403, 422.

#### `POST /api/v1/admin/peers/{peerID}/revoke` — revoke a peer

- **Effect.** Revokes a `provisioning` or `active` peer (reason `admin`);
  the node removes it asynchronously.
- **Permission.** The administrator must also be allowed to manage the
  peer's owner (role hierarchy, [admin-rbac.md](../modules/admin-rbac.md)).
- **Audit.** `admin.peer_revoked`.
- **Repeats.** Revoking a peer that is no longer live returns it unchanged.

Errors: 401, 403, 404.

#### `GET /api/v1/admin/vpn-sessions` — list sessions

Filters: `user_id`, `device_id`, `node_id`, `connection_id`, `open`
(`true`/`false`), `email` (part of the account's e-mail address, 1–320
characters, in any case; card and deleted accounts never match), `limit` (at
most 200). Session objects add `user_id`, `node_id`, `user_kind` (`email`,
`card` or `deleted`), `user_email` and `device_name`.

- **Permissions.** `email` also needs `users:read` (403). Without it
  `user_email` is `null`; without `devices:read` `device_name` and the
  addresses and countries are `null`. The addresses and countries are also
  `null` when the account holds a permission the caller lacks.

Errors: 401, 403, 422.

## Phase 6 — payments, resellers, usage, notifications

Design: [payments.md](../modules/payments.md), [billing.md](../modules/billing.md),
[cards.md](../modules/cards.md) (scratch cards, which replaced vouchers: see [Scratch cards](#scratch-cards-adr-0031-adr-0032)), [reseller.md](../modules/reseller.md),
[usage.md](../modules/usage.md), [notifications.md](../modules/notifications.md),
[ADR-0020](../architecture/architecture-decisions/0020-payment-provider-interface-and-ledgers.md).

### Common rules (Phase 6)

- **Money.** Amounts are integers in minor units (`amount_minor`), with an
  upper-case ISO 4217 `currency`. `BDT 300.00` is `{"amount_minor": 30000,
  "currency": "BDT"}`.
- **Ownership.** Customer endpoints show the caller's own records only.
  Another account's record is `404`.
- **Lists.** Lists are newest first, with `limit` (at most 200;
  notifications 100) and the `before` cursor:
  - an ID for payments, invoices, card batches, cards and notifications;
  - a numeric row ID for ledgers.
- **Status codes in the `Idempotency-Key` column.** "yes" means the route
  stores responses for `Idempotency-Key`
  ([api-conventions.md](api-conventions.md#idempotency)). The
  card batch creation routes **do not**, because their responses
  contain the card numbers.

### Customer endpoints

| Endpoint | Success | Idempotency-Key | Rate limit |
|---|---|---|---|
| `POST /api/v1/payments` | 201 payment with `checkout_url`; **503 `payment_provider_unavailable` while no provider is configured** (today) | yes | 20/hour/account |
| `GET /api/v1/payments`, `GET /api/v1/payments/{paymentID}` | 200 | — | — |
| `GET /api/v1/invoices`, `GET /api/v1/invoices/{invoiceID}` | 200 invoices with their lines | — | — |
| `GET /api/v1/transactions` | 200 own ledger rows | — | — |
| Wallet: see [Customer wallets](#customer-wallets-adr-0054) | | | |
| `POST /api/v1/cards/redeem` | 200 redemption | yes | 10/hour/account and 30/hour/IP |
| `GET /api/v1/usage?from=&to=` | 200 current term and daily traffic | — | — |
| `GET /api/v1/notifications` | 200 | — | — |
| `PATCH /api/v1/notifications/{notificationID}` | 200 | — | — |
| `POST /api/v1/payments/webhooks/{provider}` (**no token**) | 200 `{accepted}`; 404 for an unknown provider (today: every provider) | — | edge only |

**Payment object (customer view):**
- `id`, `invoice_id`, `provider`;
- `amount_minor`, `currency`;
- `status`: `pending`, `succeeded`, `failed`, `review`, `refunded` or
  `returned`;
- `checkout_url`, `failure_reason`, `refunded_minor`;
- `created_at`, `succeeded_at`, `failed_at`.

The administrator view adds `user_id`, `provider_ref`, `review_reason`,
`received_minor`, `received_currency`, `recorded_by` and `updated_at`; its
detail also has `events` (webhook events).

#### `POST /api/v1/payments` — start a checkout

Body:
- `plan_id` (required);
- `currency` (required);
- `provider` (optional when exactly one is configured).

Errors:
- 401;
- 409 `conflict`: the account is not active, the current subscription is
  for another plan, or the Idempotency-Key was reused;
- 422: an invalid field, a plan that cannot be bought, or no price in the
  currency;
- 429;
- 503 `payment_provider_unavailable` with `Retry-After`.

```http
HTTP/1.1 503 Service Unavailable
Content-Type: application/json; charset=utf-8
Retry-After: 3600

{"error":{"code":"payment_provider_unavailable","message":"online payment is not available","request_id":"01a21e92-44dd-7c5a-a275-949edeb416d3"}}
```

#### `GET /api/v1/invoices` — own invoices

```json
{"data":[{"id":"01a21e92-44e3-78e2-b2f7-3ebdeaa27b52","number":1,"user_id":"01a21e92-44a1-724d-be7e-f4d07bc6a632","status":"paid","currency":"BDT","total_minor":30000,"lines":[{"kind":"plan","plan_id":"01a21e92-44d8-77a2-a936-e2b8deb59706","description":"Month, 30 days","quantity":1,"unit_minor":30000,"amount_minor":30000,"duration_days":30}],"created_at":"2026-11-27T19:53:52.097009Z","paid_at":"2026-11-27T19:53:52.097009Z","voided_at":null,"refunded_at":null}],"meta":{"request_id":"01a21e92-44f9-7383-a91d-f779405ac222"}}
```

#### `GET /api/v1/transactions` — own ledger

Rows are `payment` (positive) or `refund` (negative). `actor_id` is not
shown to customers.

```json
{"data":[{"id":1,"user_id":"01a21e92-44a1-724d-be7e-f4d07bc6a632","invoice_id":"01a21e92-44e3-78e2-b2f7-3ebdeaa27b52","payment_id":"01a21e92-44e7-749f-b477-44077580f4e2","kind":"payment","amount_minor":30000,"currency":"BDT","description":"Payment, invoice 1","actor_id":null,"created_at":"2026-11-27T19:53:52.097009Z"}],"meta":{"request_id":"01a21e92-44fb-79fc-9e31-59d917fef4fe"}}
```

#### `POST /api/v1/cards/redeem` — redeem a scratch card

Body: `{"code": "431448376033"}` (exactly 12 digits). See
[Scratch cards](#scratch-cards-adr-0031-adr-0032). The response has
`created` (a new subscription, as opposed to an extension), `subscription`
and `card_id`. Errors: 401; 409 `conflict` (the current subscription is for
another plan); **422 `invalid_card` for any unusable number**; 429.

#### `GET /api/v1/usage` — own traffic

Query: `from` and `to` (`YYYY-MM-DD`, UTC). By default the range is the
last 30 days, and at most 366 days. `current_term` is `null` without a
current subscription. `daily` has one row per day and device: `day`,
`device_id`, `rx_bytes` and `tx_bytes`. Errors: 401; 422 for a malformed or
too long range.

```json
{"data":{"current_term":{"subscription_id":"01a21e92-44eb-7a71-9913-fb7b490d7e9f","term":0,"starts_at":"2026-11-27T19:53:52.097009Z","ends_at":"2026-12-27T19:53:52.097009Z","bytes":0,"limit_bytes":107374182400,"limit_reached":false,"exceeded_at":null},"daily":[]},"meta":{"request_id":"01a21e92-4611-7633-bd01-c92a67e07bba"}}
```

When `limit_reached` is true, `POST /api/v1/vpn/connect` answers `403
bandwidth_limit_reached` until `ends_at`.

#### `GET /api/v1/notifications`, `PATCH /api/v1/notifications/{id}`

The notification object has:
- `id`, `template`, `channel`, `data` (a string map);
- `status`: `pending`, `sent`, `failed` or `skipped`;
- `created_at`, `sent_at`, `read_at`.

`PATCH` with `{"read": true}` marks a notification read; `read: false` is a
422. Errors: 401, 404 (not the caller's), 422.

```json
{"data":[{"id":"01a21e92-44f2-79f6-887f-969ad0b788a1","template":"payment_receipt","channel":"email","data":{"amount_minor":"30000","currency":"BDT","ends_at":"2026-12-27T19:53:52Z","invoice_number":"1","plan_name":"Month"},"status":"sent","created_at":"2026-11-27T19:53:52.097009Z","sent_at":"2026-11-27T19:53:52.412113Z","read_at":null}],"meta":{"request_id":"01a21e92-4615-74a9-bb85-4a6c65901914"}}
```

#### `POST /api/v1/payments/webhooks/{provider}` — provider webhooks

- **Unauthenticated.** The request is verified by the provider adapter's
  signature check.
- **Body.** At most 64 KiB; the content type is up to the provider.
- **Results.**
  - Unknown provider: 404.
  - Signature or event invalid: 400 `invalid_request`.
  - Accepted: 200 `{"data":{"accepted":n}}`, where `n` counts new events
    (redeliveries count 0).
- **Today.** No provider is configured, so every request is a 404.

### Reseller endpoints

- **Who.** The caller must be a reseller; two-factor authentication is
  optional for resellers (ADR-0046):
  - not a reseller: 403 `forbidden`;
  - suspended reseller: 403 `forbidden` on invites, sales and purchases.
- **Customers.** A customer of another reseller, or any other account, is
  `404`.
- **API keys (ADR-0052).** A reseller API key (`rvk_…`) works on the
  endpoints whose "Key" column names a permission; `—` needs a session.

| Endpoint | Success | Idempotency-Key | Key |
|---|---|---|---|
| `GET /api/v1/reseller/account` | 200 reseller with `balance_minor` | — | `read` |
| `GET /api/v1/reseller/transactions` | 200 wallet ledger; `api_key_id` keeps one key's purchases | — | `read` |
| `GET /api/v1/reseller/plans` | 200 offered plans with `wholesale_minor`, `retail_minor`, `price_source` (`custom`, `default` or `retail`; ADR-0046) | — | `read` |
| `GET /api/v1/reseller/business` | 200 customer counts and the purchases of this month and last month | — | `read` |
| `GET /api/v1/reseller/customers?term&q&cursor&limit` | 200 one page, each with its current `subscription`; `term`: `any`, `ending`, `none` | — | `read` |
| `GET /api/v1/reseller/customers/{userID}` | 200 `{customer, subscription}` | — | `read` |
| `POST /api/v1/reseller/customers` `{email, name?, password?, plan_id?}` | 201 new customer: `active` with a password (and one term of `plan_id` sold from the wallet in the same transaction; 409 `insufficient_balance` creates nothing), otherwise invited by e-mail (409 if the address exists; 50/hour; ADR-0045) | yes | `customers` |
| `POST /api/v1/reseller/customers/{userID}/subscriptions` `{plan_id}` | 201 `{created, subscription, transaction}` | yes; required with a key | `customers` |
| `GET /api/v1/reseller/api-keys` | 200 `{enabled, base_url, daily_limit_minor, spent_24h_minor, currency, max_keys, keys}` | — | — |
| `POST /api/v1/reseller/api-keys` `{name, scopes?, daily_limit_minor?, allowed_ips?, password, code?}` | 201 `{key, api_key}`: the key, once; 409 with 10 in use; 403 while the API is off | **no** | — |
| `POST /api/v1/reseller/api-keys/{keyID}/revoke` | 200 the key, off for good | — | — |
| Card manager: see [Scratch cards](#scratch-cards-adr-0031-adr-0032) | | | |

- **409 `insufficient_balance`:** the wallet cannot pay the wholesale price.
- **409 `spend_limit_reached`:** the API key, or all of the reseller's keys,
  would spend more than allowed in 24 hours.
- **409 `conflict`:** the customer has not accepted the invitation yet,
  or has another plan.
- **404:** the plan is not offered to this reseller.

Sale:

```json
{"data":{"created":true,"subscription":{"id":"01a21e92-4604-79e0-b048-4fae227814d0","status":"active","plan":{"id":"01a21e92-44d8-77a2-a936-e2b8deb59706","code":"month","name":"Month"},"duration_days":30,"device_limit":2,"bandwidth_limit_bytes":107374182400,"tier":"standard","allowed_regions":[],"starts_at":"2026-11-27T19:53:52.386591Z","ends_at":"2026-12-27T19:53:52.386591Z","cancel_at_period_end":false,"suspended_at":null,"ended_at":null,"end_reason":null,"created_at":"2026-11-27T19:53:52.386591Z"},"transaction":{"id":2,"kind":"subscription","amount_minor":-20000,"balance_after":10000,"currency":"BDT","plan_id":"01a21e92-44d8-77a2-a936-e2b8deb59706","quantity":1,"unit_wholesale_minor":20000,"retail_minor":30000,"margin_minor":10000,"subscription_id":"01a21e92-4604-79e0-b048-4fae227814d0","customer_id":"01a21e92-45fd-72d3-8cfd-bd449491b61e","card_batch_id":null,"description":"Month for a customer","created_at":"2026-11-27T19:53:52.386591Z"}},"meta":{"request_id":"01a21e92-4601-77a8-86e4-d67a6fce2e78"}}
```

```json
{"error":{"code":"insufficient_balance","message":"the wallet balance is too low","request_id":"01a21e92-4609-7840-a915-f9d7abaa7e15"}}
```

### Admin (Phase 6)

| Endpoint | Permission | Success | Idempotency-Key |
|---|---|---|---|
| `GET /api/v1/admin/payments?status=&user_id=&provider=` | `payments:read` | 200 | — |
| `GET /api/v1/admin/payments/{paymentID}` | `payments:read` | 200 with `events` | — |
| `POST /api/v1/admin/payments` `{user_id, plan_id, currency, reference, note?}` | `payments:write` | 201 succeeded manual payment | yes |
| `POST /api/v1/admin/payments/{paymentID}/approve` `{note?}` | `payments:write` | 200 | — |
| `POST /api/v1/admin/payments/{paymentID}/refund` `{amount_minor, reason}` | `payments:refund` | 200. A `succeeded` payment is refunded in part or in full; a `review` payment is returned in full (`amount_minor` must equal the amount received) and becomes `returned`. A payment with the wallet is refunded into the wallet (409 when the account is deleted). | yes |
| `GET /api/v1/admin/invoices?user_id=&status=`, `GET …/{invoiceID}` | `payments:read` | 200 | — |
| `GET /api/v1/admin/transactions?user_id=` | `payments:read` | 200 | — |
| Wallets: see [Customer wallets](#customer-wallets-adr-0054) | `payments:read`, `payments:write` | | |
| Card manager: see [Scratch cards](#scratch-cards-adr-0031-adr-0032) | `cards:read`, `cards:write` | | |
| `GET /api/v1/admin/resellers?q=&status=&balance=zero&currency=&sort=name\|balance\|newest&cursor=` | `resellers:read` | 200, cursor-paginated; `q` matches the shop name or the e-mail | — |
| `GET /api/v1/admin/resellers/summary` | `resellers:read` | 200 `{total, active, suspended, zero_balance}` | — |
| `GET /api/v1/admin/resellers/default-plans?currency=` | `resellers:read` | 200 plans a new reseller in that currency is offered (ADR-0046) | — |
| `GET /api/v1/admin/resellers/{resellerID}` | `resellers:read` | 200 | — |
| `GET …/{resellerID}/transactions`, `…/plans`, `…/customers` (`term`, `q`, `cursor` as above), `…/business` | `resellers:read` | 200 | — |
| `POST /api/v1/admin/resellers` `{user_id \| account{email, password, name?}, name, currency, deposit?{amount_minor, reason}}` | `resellers:write` (+ `users:create` for `account`) | 201, one transaction (ADR-0046); a taken address is 409 | yes |
| `PATCH /api/v1/admin/resellers/{resellerID}` `{name}` | `resellers:write` | 200 | — |
| `POST …/suspend` `{reason}`, `POST …/reactivate` | `resellers:write` | 200 | — |
| `POST …/credit` `{amount_minor, reason}`, `POST …/adjust` `{amount_minor, reason}` | `resellers:write` | 201 ledger row | yes |
| `PUT …/plans/{planID}` `{wholesale_minor, retail_minor?}` (the reseller's own price, overriding the plan's default), `DELETE …/plans/{planID}` (back to the default) | `resellers:write` | 200 / 204 | — |
| `GET …/{resellerID}/api` | `resellers:read` | 200 the reseller's API settings and keys, never a key itself (ADR-0052) | — |
| `PUT …/{resellerID}/api` `{enabled, daily_limit_minor?, reason}` | `resellers:write` | 200; the limit is required to turn it on | — |
| `POST …/{resellerID}/api-keys/{keyID}/revoke` | `resellers:write` | 200 the key, off for good | — |
| `GET /api/v1/admin/users/{userID}/usage?from=&to=` | `usage:read` | 200 as `/usage` | — |
| `GET /api/v1/admin/users/{userID}/prices` | `plans:read` | 200 the customer's own prices ([pricing.md](../modules/pricing.md)) | — |
| `PUT /api/v1/admin/users/{userID}/prices/{planID}` `{currency, amount_minor}`, `DELETE …/prices/{planID}?currency=` | `plans:write` | 200 the list / 204 | — |

Errors on the write endpoints:
- 403 `forbidden`: the permission is missing, or the target is the caller
  or a more privileged account;
- 404;
- 409:
  - `conflict` for the wrong state, a duplicate manual reference, a plan
    change or an existing reseller;
  - `reference_already_used` for a manual payment whose reference was
    credited to a wallet;
  - `insufficient_balance` for an adjustment below zero;
- 422: validation, including a refund above the amount not yet refunded.

Manual payment (`POST /api/v1/admin/payments`):

```json
{"data":{"id":"01a21e92-44e7-749f-b477-44077580f4e2","invoice_id":"01a21e92-44e3-78e2-b2f7-3ebdeaa27b52","provider":"manual","amount_minor":30000,"currency":"BDT","status":"succeeded","checkout_url":null,"failure_reason":null,"refunded_minor":0,"created_at":"2026-11-27T19:53:52.097009Z","succeeded_at":"2026-11-27T19:53:52.097009Z","failed_at":null,"user_id":"01a21e92-44a1-724d-be7e-f4d07bc6a632","provider_ref":"BANK-2026-11-27-0042","review_reason":null,"received_minor":30000,"received_currency":"BDT","recorded_by":"01a21e92-441e-7266-b1f7-877ae7d339f8","updated_at":"2026-11-27T19:53:52.097009Z"},"meta":{"request_id":"01a21e92-44df-722d-a183-7cf21530ab09"}}
```

Wallet credit (`POST /api/v1/admin/resellers/{id}/credit`):

```json
{"data":{"id":1,"kind":"credit","amount_minor":30000,"balance_after":30000,"currency":"BDT","plan_id":null,"quantity":null,"unit_wholesale_minor":null,"retail_minor":null,"margin_minor":null,"subscription_id":null,"customer_id":null,"card_batch_id":null,"description":"Wallet credit: deposit","created_at":"2026-11-27T19:53:52.370387Z"},"meta":{"request_id":"01a21e92-45f1-72d8-937b-5e600807c1e1"}}
```

## Customer wallets (ADR-0054)

A customer's prepaid balance in BDT. Rules: [wallet.md](../modules/wallet.md).
Every field is in the [endpoint reference by tag](reference/README.md).

| Endpoint | Who | Success | Idempotency-Key |
|---|---|---|---|
| `GET /api/v1/wallet` | signed in | 200 `{balance_minor, currency, topup{min_minor, max_minor, max_balance_minor, methods[{method, number}]}}`; no methods: top-ups are not on offer | — |
| `GET /api/v1/wallet/transactions?before=&limit=` | signed in | 200 own ledger rows, without who acted and why | — |
| `GET /api/v1/wallet/topups?status=&before=&limit=` | signed in | 200 own top-ups | — |
| `POST /api/v1/wallet/topups` `{method, amount_minor, reference}` | signed in (10/hour/account) | 201 a `pending` top-up; the balance does not change yet | yes |
| `POST /api/v1/wallet/topups/{topupID}/cancel` | the owner | 200, while it is pending | — |
| `POST /api/v1/wallet/purchases` `{plan_id, amount_minor, expected_ends_at?}` | signed in (20/hour/account) | 201 `{payment, subscription, balance_minor}` | yes |
| `GET /api/v1/wallet/auto-renew` | signed in | 200 `{enabled, status, plan_id, plan_name, duration_days, amount_minor, agreed_minor, agreed_days, missing_minor, pending_minor, currency, renews_at, ends_at}` ([automatic renewal](../modules/wallet.md#automatic-renewal)) | — |
| `PUT /api/v1/wallet/auto-renew` `{enabled, plan_id, amount_minor, duration_days}` | signed in (turning it on: 30/hour/account) | 200 as `GET`; `plan_id`, `amount_minor` and `duration_days` only, and always, with `enabled: true` | — |
| `GET /api/v1/admin/wallet/summary` | `payments:read` | 200 pending top-ups, the sum of all balances, money added today and this month (Asia/Dhaka) | — |
| `GET /api/v1/admin/wallet/settings` | `payments:read` | 200 the numbers customers send money to | — |
| `PUT /api/v1/admin/wallet/settings` `{bkash_number, nagad_number, updated_at, password, code}` | `payments:write` | 200; a number is `null` for none, `updated_at` the one that was read (`null` at first); 401 `invalid_credentials` or `invalid_mfa_code`, 409 `conflict` when the settings changed since | — |
| `GET /api/v1/admin/wallet/topups?status=&user_id=&before=&limit=` | `payments:read` | 200 with the customer and their balance | — |
| `POST /api/v1/admin/wallet/topups/{topupID}/approve` | `payments:write` | 200; the money is in the wallet | — |
| `POST /api/v1/admin/wallet/topups/{topupID}/reject` `{reason}` | `payments:write` | 200; the customer is told the reason (at most 200 characters) | — |
| `GET /api/v1/admin/users/{userID}/wallet`, `…/wallet/transactions`, `…/wallet/auto-renew` | `payments:read` | 200; staff cannot change the automatic renewal | — |
| `POST /api/v1/admin/users/{userID}/wallet/topups` `{method, amount_minor, reference}` | `payments:write` | 201 an `approved` top-up | yes |
| `POST /api/v1/admin/users/{userID}/wallet/adjust` `{amount_minor, reason}` | `payments:write` | 201 the ledger row | yes |

Errors:
- 403 `forbidden`: the permission is missing, or the account is the
  caller's own or a more privileged one;
- 404: another customer's top-up, an unknown top-up or account;
- 409 `conflict`: the account is not active or is deleted, the method is
  not on offer, three top-ups wait already, the top-up was decided
  meanwhile, the plan is not on sale, or the current subscription is for
  another plan or suspended; turning on automatic renewal without an active
  subscription to the plan that goes on; a purchase whose `expected_ends_at`
  is not the end of the current subscription (renewed or changed meanwhile);
- 409 `reference_already_used`: a top-up of any customer with this
  reference is pending or approved, or it was used for a manual payment;
- 409 `insufficient_balance`, `wallet_limit_reached` and `price_changed`
  ([error-codes.md](error-codes.md));
- 422: a wrong amount (10 to 10,000 BDT in whole taka), reference or
  number;
- 429, and 503 `service_unavailable` while the rate limiter cannot be
  reached.

```http
POST /api/v1/wallet/purchases
Idempotency-Key: 0b9f4c0e-2f3b-4f0e-9d5e-6f1f0d6f9b11

{"plan_id":"01a21e92-44d8-77a2-a936-e2b8deb59706","amount_minor":30000}
```

```http
HTTP/1.1 409 Conflict

{"error":{"code":"price_changed","message":"the price of the plan has changed; read the catalogue again","request_id":"01a21e92-46a2-7c5a-a275-949edeb416d3"}}
```

```http
PUT /api/v1/wallet/auto-renew

{"enabled":true,"plan_id":"01a21e92-44d8-77a2-a936-e2b8deb59706","amount_minor":30000,"duration_days":30}
```

```json
{"data":{"enabled":true,"status":"needs_money","plan_id":"01a21e92-44d8-77a2-a936-e2b8deb59706","plan_name":"Monthly","duration_days":30,"amount_minor":30000,"agreed_minor":30000,"agreed_days":30,"missing_minor":12000,"pending_minor":5000,"currency":"BDT","renews_at":"2027-01-22T09:30:00Z","ends_at":"2027-01-23T09:30:00Z"},"meta":{"request_id":"01a21e92-46b0-7d11-8c3e-5b1f8a0c2d44"}}
```

In the ledger `automatic` is true for a purchase the automatic renewal made.

## Scratch cards (ADR-0031, ADR-0032)

Prepaid 12-digit card numbers (`431448376033`, no separators), activated
from the app without an account and bound to one device. They replaced
the legacy vouchers. Rules: [cards.md](../modules/cards.md).

| Endpoint | Who | Success | Idempotency-Key |
|---|---|---|---|
| `POST /api/v1/cards/activate` `{code, device}` | anyone (10/hour/IP) | 201 `{tokens, device, subscription, rebound: false}`; 200 with `rebound: true` after a reset, or when a card of an existing card account signs it in on a new device (its previous device is revoked; 5/day/card) | **no** (holds tokens) |
| `POST /api/v1/cards/redeem` `{code}` | signed in | 200 `{card_id, created, subscription}` | yes |
| `GET /api/v1/admin/card-stats?reseller_id=` | `cards:read` | 200 `{batches, cards, not_active, active, expired, pending, suspended}` | — |
| `GET /api/v1/admin/card-batches?reseller_id=&status=&q=` | `cards:read` | 200 batches with `counts` | — |
| `POST /api/v1/admin/card-batches` `{name, plan_id, count, reseller_id?}` | `cards:write` (+ `resellers:write` with `reseller_id`) | 201 `{batch, numbers}` (+ `balance_before_minor`, `transaction` for a reseller) (numbers in serial order) | **no** |
| `POST /api/v1/admin/card-batches/{batchID}/export` | `cards:write` (30/hour) | 200 `{batch, cards: [{serial, number}], unavailable}`: unused cards only, audited | — |
| `GET /api/v1/admin/card-batches/{batchID}` | `cards:read` | 200 | — |
| `POST /api/v1/admin/card-batches/{batchID}/approve` `{reason}` | `cards:write`, not the batch's creator (403) | 200 the batch, now `active`; 409 if approved already or removed | — |
| `POST …/{batchID}/suspend`, `…/reactivate`, `…/remove` `{reason}` | `cards:write` | 200 the batch; 409 in the wrong state (a pending batch cannot be suspended; removing it rejects it) | — |
| `GET /api/v1/admin/cards?reseller_id=&batch_id=&status=&q=&serial=` | `cards:read` | 200 cards (last 4 digits, state, activation, subscription) | — |
| `POST /api/v1/admin/cards/reset` `{code, reason}`, `POST …/cards/{cardID}/reset` `{reason}` | `cards:write` | 200 `{card_id, hint, user_id, reset_count, devices_revoked}` | — |
| `GET /api/v1/reseller/card-stats`, `…/card-batches[/{batchID}]`, `…/cards` | reseller, or any key (own batches) | 200 | — |
| `POST /api/v1/reseller/card-batches` `{name, plan_id, count, reference?}` | reseller, or a key with `cards` (which must send `reference`) | 201 `{batch, numbers, balance_before_minor, transaction}`; 200 with the earlier batch and its unused numbers when the `reference` was used for the same order | **no** (`reference`) |
| `POST /api/v1/reseller/card-batches/{batchID}/export` | active reseller, or a key with `cards` (own batches, 30/hour) | 200 as the admin export | — |
| `POST /api/v1/reseller/cards/reset`, `…/cards/{cardID}/reset` | reseller (own batches) | 200 | — |

Card `status`: `not_active`, `active`, `expired`, `pending`, `suspended`,
`removed`. Batch `status`: `pending` (a staff batch waiting for a second
administrator; its cards do not work yet), `active`, `suspended`, `removed`;
batches carry `approved_at` and `approved_by`. `reseller_id` filters by
a reseller's UUID or `staff`. `q` on cards is the full number or its last
1-4 digits, and `serial` the serial printed on a card; `q` on batches is part
of the name.

Errors: `422 invalid_card` (any unusable number), `409 card_in_use` (bound
to another device), `409 insufficient_balance`, `404` (unknown batch or a
card outside the caller's batches), `409 conflict` (batch state, a card an
e-mail account redeemed, a reset of a card whose subscription is not
current). The CSV export writes each number as `="012345678901"` so that
spreadsheets keep it as 12-digit text.

## Phase 8 — engines, IPv6 and tiers

A node may run several engines, each with an IPv4 pool and optionally an
IPv6 pool; nodes serve plan tiers
([ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md),
[ipam.md](../modules/ipam.md), [scheduler.md](../modules/scheduler.md)).
Changed fields on existing objects are described above: the node
object (`tiers`, `engines`, engine fields), node create and edit
(`tiers`), the connection object (`address_v6`, the `config.address`
list), the pool object (`engine_id`, `family` 6) and the admin peer object
(`engine_id`, `address_v6`).

| Endpoint | Permission | Success |
|---|---|---|
| `GET /api/v1/admin/nodes/{nodeID}/ip-pools` | `nodes:read` | 200 pool list, by engine and family |
| `PUT /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | `nodes:write` | 200 pool |
| `DELETE /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | `nodes:write` | 204 |

Path parameters:
- `engineID`: the engine ID the Agent reports (`default` for a single
  engine), `^[a-z0-9][a-z0-9_-]{0,31}$`. The engine need not have been
  reported yet.
- `family`: `ipv4` or `ipv6`.

An invalid `engineID` or an unknown `family` returns 404 `not_found`.

#### `GET /api/v1/admin/nodes/{nodeID}/ip-pools` — all pools of a node

Every pool of the node with its usage, ordered by `engine_id`, then
`family`. Errors: 400 (not a UUID), 401, 403, 404 (unknown node).

#### `PUT /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` — set an engine's pool

Body: `{"cidr": "fd86:ea04:1115::/64"}`. Creates the pool, or changes its
prefix.
- **Prefix rules.** A network address of the path's family. IPv4: `/16`
  to `/29`, inside `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` or
  `100.64.0.0/10`. IPv6: `/64` to `/120`, inside `fd00::/8`.
- **No overlap** with the node's other pools of the same family, on any
  engine.
- **Must match the engine.** The IPv4 pool must equal the engine's
  `ipv4_subnet`, or the engine gets no peers. With an IPv6 pool equal to
  the engine's `ipv6_subnet`, new connections on the engine also get an
  IPv6 address. An IPv6 pool that differs from the reported
  `ipv6_subnet` (or an engine that reports none) makes the engine get no
  new peers at all.
- **Existing connections** are not changed: they do not gain an IPv6
  address.
- **Audit.** `admin.node_ip_pool_set` with `engine_id`, `family` and
  `cidr` (only when something changed).

Errors:
- 400, 401, 403;
- 404: unknown node, invalid engine ID or family;
- 409 `conflict`: the pool has live connections, or the prefix overlaps
  another pool of the node;
- 415;
- 422: the reason names the rule, e.g. `IPv6 prefix length must be /64 to
  /120`, `IPv6 pools must be inside fd00::/8 (unique local addresses)` or
  `an IPv6 prefix is required here`.

```http
PUT /api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/engines/default/ip-pools/ipv6 HTTP/1.1
Host: api.routevpn.example
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"cidr":"fd86:ea04:1115::/120"}
```

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8

{"data":{"node_id":"0193c4e0-0000-7000-8000-000000000001","engine_id":"default","cidr":"fd86:ea04:1115::/120","family":6,"server_address":"fd86:ea04:1115::1","size":253,"live":0,"quarantined":0,"created_at":"2026-11-28T09:12:40.118204Z","updated_at":"2026-11-28T09:12:40.118204Z"},"meta":{"request_id":"9f1b3d5e7a9c1e3a5c7e9b1d3f5a7c9e"}}
```

#### `DELETE /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` — remove an engine's pool

Removes the pool while no live connection uses it.
- Removing the **IPv6** pool turns IPv6 off for the engine's new
  connections. Finished connections keep their IPv6 address as history.
- An **IPv4** pool that earlier connections used cannot be removed; change
  its prefix instead.
- **Audit.** `admin.node_ip_pool_deleted` with `engine_id`, `family` and
  `cidr`.

Success: 204. Errors: 400, 401, 403, 404 (unknown node, invalid engine ID
or family, or no such pool), 409 `conflict` (live connections use the
pool, or earlier connections used the IPv4 pool).

## One-command node setup

[ADR-0030](../architecture/architecture-decisions/0030-one-command-node-setup.md),
[nodes.md](../modules/nodes.md#one-command-setup),
[node-setup.md](../operations/node-setup.md). None of these endpoints honours
`Idempotency-Key`: the setup responses hold a secret.

The **node object** gains:
- `auto_enable` (boolean): the worker enables the node after a successful
  connection probe. Changing the state by hand clears it.
- `probe`: `requested_at` (a pending `POST …/probe`), `next_at` (the next
  attempt after a failure, for an `auto_enable` node),
  `consecutive_failures`, and `last` (`at`, `ok`, `stage` — `done` or the
  failed stage `prepare`, `add_peer`, `handshake`, `traffic` — `error`,
  `duration_ms`), all `null` before the first probe.
- `setup_kind` (`standard`, `fleet` or `null`): how the one-command setup
  installs the node's server; `null` for a node created with
  `POST /admin/nodes` or before setup kinds existed. Fixed at setup.

### POST /api/v1/admin/nodes/setup

Creates a node ready for the one-command setup. It needs `nodes:write` and
`nodes:enrol`. The body is the node create body, with these changes:
`vpn_port` (default 443, UDP), `max_peers` (default 1000) and `bandwidth_mbps`
(default 1000) are optional, and `auto_enable` (default `true`) and `kind`
(`standard` or `fleet`, default `standard`) are added.

`kind: standard` installs 3x-ui and the Agent. In one transaction the Core:
- creates the node;
- picks an IPv4 /16 for its `default` engine inside
  `NODE_SETUP_POOL_SUPERNET` ([ipam.md](../modules/ipam.md#automatic-pools));
- issues an enrolment token.

`kind: fleet` (ADR-0048 decision 55, Debian 13 only) installs only the Agent
with one AmneziaWG engine `default` (`rvawg0`) on the IPv4 fleet range
`10.200.0.0/16`; the Core picks no pool, and `ipv4_pool` in the response is
`10.200.0.0/16`. `max_peers` is refused (422, it does not apply to a fleet
node: fleet nodes add no session capacity), and so is `vpn_port` 51820. With
`auto_enable`, the successful connection probe enables the node **and** opts
it into the fleet (`fleet_enabled`), audited with the administrator who
created the setup. The Core never opts a node into the fleet unless its
setup asked for `fleet`. The node's `setup_kind` records the kind.

```json
{ "name": "de-fleet-1", "country_code": "DE", "city": "Frankfurt",
  "region_code": "eu", "public_host": "203.0.113.10", "kind": "fleet" }
```

```json
{ "data": {
  "node": { "id": "…", "name": "de-1", "auto_enable": true, "admin_state": "disabled", "…": "…" },
  "ipv4_pool": "10.64.0.0/16",
  "token": "rvn_enrol_…",
  "expires_at": "2026-12-10T15:00:00Z",
  "command": "curl -fsSL 'https://vpn.example.com/api/v1/node-setup/script' | sudo sh -s -- rvn_enrol_…",
  "root_command": "curl -fsSL 'https://vpn.example.com/api/v1/node-setup/script' | sh -s -- rvn_enrol_…"
} }
```

`command` is for a user with sudo; `root_command` is the same without
`sudo`, for a root shell on a server that has no sudo.

The token is shown only here. Success: 201. Errors:
- 400, 401;
- 403 (a missing permission);
- 409 (the name is taken);
- 422 (invalid fields, an unknown `kind`, `max_peers` or `vpn_port` 51820
  with `kind: fleet`);
- 503 `service_unavailable` (the setup is not configured, or, for `fleet`,
  the Agent release in `NODE_SETUP_AGENT_DIR` has no AmneziaWG files: fleet
  setups need Agent v0.3.1 or later; the message names what is missing).

**Audit:** `admin.node_created` with `setup`, `kind`, `auto_enable` and,
for `standard`, `ipv4_pool`; `admin.node_enrolment_token_issued`. The probe
that enables a `fleet` node writes `system.node_auto_enabled` (with
`fleet_enabled: true`) and `system.node_fleet_auto_enabled` (`requested_by`,
`from`, `to`).

### POST /api/v1/admin/nodes/{nodeID}/setup-command

Issues a new token and command for a node, which keeps its pool (a `fleet`
node needs none). Earlier unused tokens stop working. Success: 201, the same
object. Errors: 400, 401, 403, 404, 409 (a node not set up as `fleet` that
has no IPv4 pool for its default engine), 503 (not configured, or the
AmneziaWG files are missing for a `fleet` node).

### POST /api/v1/admin/nodes/{nodeID}/probe

Asks the worker to test a real connection through the node within about
`NODE_PROBE_INTERVAL`. The node's `probe.requested_at` is set until the
result is recorded in `probe.last`. The probe adds and removes a peer: on a
node with customers this briefly interrupts their sessions (ADR-0028). It
enables the node only if `auto_enable` is set. Success: 202, the node.
Errors: 400, 401, 403, 404, 409 (the node has not enrolled).
**Audit:** `admin.node_probe_requested`; the worker records
`system.node_auto_enabled` when it enables a node.

### Endpoints for the server being set up

These endpoints need no session; `Authorization: Bearer <enrolment token>`
authorises the last two, until the Agent enrols with the token.

| Endpoint | Answers |
|---|---|
| `GET /api/v1/node-setup/script` | The setup script (`text/x-shellscript`), the same for every node: the Core's URL, the gateway address and the root CA |
| `GET /api/v1/node-setup/manifest` | `text/plain` lines `NODE_ID=`, `KIND=` (`standard` or `fleet`), `VPN_PORT=`, `IPV4_POOL=`, `EXPIRES_AT=`; for `fleet`, `FLEET_SUBNET=10.200.0.0/16` instead of `IPV4_POOL=` |
| `GET /api/v1/node-setup/files/{name}` | One file of the Agent release: `SHA256SUMS`, `install.sh`, `routevpn-agent.service`, `routevpn-agent-linux-amd64`, `routevpn-agent-linux-arm64`, and for `fleet` setups `amneziawg-go-linux-amd64`, `amneziawg-go-linux-arm64`, `routevpn-awg@.service`, `routevpn-netbase.service`, `routevpn-awg-helper.sh`, `routevpn-awg.tmpfiles.conf` (`Range` supported) |

Errors:
- 401 `unauthenticated` (no bearer token);
- 401 `invalid_token` (unknown, used, revoked or expired);
- 404 (another file name);
- 409 (a `standard` node with no IPv4 pool);
- 503 (not configured, or the requested AmneziaWG file is missing from the
  release).

## VPN engine settings (ADR-0035)

The AmneziaWG settings the Core pushes to every managed engine, and the
state of every engine
([engine-settings.md](../modules/engine-settings.md)). An engine is
managed when its Agent advertises `engine_settings.v1`.

| Method and path | Permission | Success | Idempotency-Key |
|---|---|---|---|
| `GET /api/v1/admin/vpn/settings` | `nodes:read` | 200 overview | — |
| `GET /api/v1/admin/vpn/fleet` | `nodes:read` | 200 fleet overview (ADR-0048) | — (read only) |
| `POST /api/v1/admin/vpn/settings/preview` | `nodes:read` | 200 impact | — (writes nothing) |
| `PUT /api/v1/admin/vpn/settings` | `nodes:write` | 200 overview | — (naturally idempotent) |

**Fleet overview** (`GET /admin/vpn/fleet`, read only): `mode` (`off`,
`staff`, `all`), `pools` (per family: `family`, `cidr`, `capacity`,
`live`, `quarantined`; IPv6 only when configured), `eligible_nodes`,
`installations` (`provisioning`, `active`, `revoking`), `missing` and
`coverage_gap`, `coverage_measured_at`, `renewal_late`,
`key_shared_devices`. The coverage counts are not computed on request:
they come from the worker's last fleet health measurement (every minute),
taken at `coverage_measured_at` (`null` before the first). They are 0
while the mode is off, and `null` before the first measurement, when it
was taken under another mode, or when it is older than 10 minutes. The
node views (`GET /admin/nodes`, `GET /admin/nodes/{nodeID}`) carry
`fleet_enabled` (the operator's opt-in, always present) and add `fleet`
{`eligible`, `reason`, `installations` (active), `provisioning`,
`revoking`, `failed`} while the mode is on or the node holds live fleet
installations.

```json
{"data":{"mode":"all","pools":[{"family":4,"cidr":"10.200.0.0/16","capacity":65532,"live":1200,"quarantined":3}],
 "eligible_nodes":4,"installations":{"provisioning":12,"active":4788,"revoking":0},"missing":12,"coverage_gap":12,
 "coverage_measured_at":"2026-12-20T08:00:00Z","renewal_late":0,"key_shared_devices":0},"meta":{"request_id":"01J..."}}
```

**Overview**:
- `settings`: `params` (as below), `generation`, `updated_at` and
  `updated_by`; `null` until the first save.
- `engines`: one entry per reported engine of every enrolled node, by node
  name. Each has `node_id`, `node_name`, `engine_id` and `state`:
  - `unmanaged`: the Agent lacks `engine_settings.v1`;
  - `adopting`: the Core holds no server key yet;
  - `key_mismatch`: another key, and no settings to push;
  - `pending`;
  - `failed`: 3 or more errors;
  - `in_sync`.

  Engines in `key_mismatch`, `pending` and `failed` get no new
  connections. The entry also has `managed`, `connected`, `key_source`
  (`adopted`, `generated` or `null`), `applied_generation`, `applied_at`,
  `sync_attempts`, `last_attempt_at`, `last_error`, `live_peers`, and
  `params` (what the engine reports).

**Parameters** are a list of `{"key","value"}`, each key once, at most 32.
They are validated like reported ones:
- a full `Jc`, `Jmin`, `Jmax`, `S1`–`S4`, `H1`–`H4`;
- `I1`–`I5` and the AmneziaWG 3.1 fields optional.

Responses list them in configuration-file order and canonical form. An
invalid set: 422, with `details[0].field` `params` and the reason.

### POST /api/v1/admin/vpn/settings/preview

Body `{"params":[...]}`. It returns:
- `params` (canonical);
- `unchanged` (equal to the saved settings);
- `affected_engines`: managed engines whose reported values differ;
- `affected_peers`: their `provisioning` and `active` connections;
- `affected_users`: the owners of those connections, who would be e-mailed.

```http
POST /api/v1/admin/vpn/settings/preview HTTP/1.1
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"params":[{"key":"Jc","value":"4"},{"key":"Jmin","value":"40"},{"key":"Jmax","value":"70"},
 {"key":"S1","value":"52"},{"key":"S2","value":"88"},{"key":"S3","value":"20"},{"key":"S4","value":"12"},
 {"key":"H1","value":"1418453081"},{"key":"H2","value":"2063118270"},{"key":"H3","value":"947662530"},
 {"key":"H4","value":"1730015821"}]}
```

```json
{"data":{"params":[{"key":"Jc","value":"4"}, "..."],"unchanged":false,
 "affected_engines":3,"affected_peers":120,"affected_users":97},
 "meta":{"request_id":"01J..."}}
```

### PUT /api/v1/admin/vpn/settings

Body: `{"params":[...],"base_generation":0,"confirm_affected_peers":120}`.
- `base_generation` is the generation the form was loaded with: `0` when
  `settings` is `null`.
- `confirm_affected_peers` is the preview's `affected_peers`.
- If either is out of date, the answer is 409 `conflict` and nothing is
  written: reload, or preview again.

In one transaction it:
1. stores the settings with the next generation;
2. queues a `vpn.sync_engine` job for every managed engine;
3. records a `vpn_configuration_changed` notification (e-mail and inbox)
   for every affected customer;
4. audits `admin.vpn_settings_changed`. The entry holds the generation,
   the changed keys and the counts, never the values.

Saving the saved values again changes nothing: no new generation, no
e-mail, no audit entry.

Success: 200 overview. Errors: 401, 403 (no `nodes:write`), 409, 415, 422
(invalid parameters, missing `base_generation` or `confirm_affected_peers`,
unknown fields).

## Mobile app: builds, links, texts and pages (ADR-0038)

What the mobile apps need before anyone signs in
([app-info.md](../modules/app-info.md)). The build numbers are settings
(`APP_ANDROID_*`, [configuration](../operations/configuration.md)); the
links and texts are stored in the database and changed by administrators,
so they change without an app release.

| Method and path | Permission | Success | Idempotency-Key |
|---|---|---|---|
| `GET /api/v1/app/config?platform=android` | none (public) | 200 config | — |
| `GET /api/v1/admin/app-info` | `app:read` | 200 record | — |
| `PUT /api/v1/admin/app-info` | `app:write` | 200 record | — (naturally idempotent) |
| `GET /api/v1/app/pages/{page}` | none (public) | 200 page | — |
| `GET /api/v1/admin/app-pages` | `app:read` | 200 list of three | — |
| `PUT /api/v1/admin/app-pages/{page}` | `app:write` | 200 page | — (naturally idempotent) |

### GET /api/v1/app/config

`platform` is required and must be `android` (else 422 with
`details[0].field` `platform`). `links` and `about` always hold every key;
a value not set is `null`, and the app hides that entry. They are read
from the database on every request (one primary-key read, given at most
2 seconds). If that read fails or takes longer, the answer is still 200
with the version fields and `links` and `about` themselves `null` ("not
available now", so the app keeps the values it stored earlier); the error
is logged as a warning without any stored value.

`login` holds the `notice` and the `banner` of the app's login screen
(ADR-0050), each `null` when there is none or it has ended (`ends_at`).
`login` itself is `null` when the record could not be read, as above.

`home` holds the `banner` of the app's main (VPN) screen (ADR-0051), with
the members and rules of the login screen's, and is `null` as a whole in
the same case.

`pages` names the version of each page that is written (ADR-0053), `null`
for one that is not, and is `null` as a whole in the same case. While a
page is written, its link in `links` is its address on the website.

`features.local_switching` is `true` only with `VPN_FLEET_MODE=all`
(ADR-0048): the answer is public and the same for everyone, so it is
`false` in `staff` mode even for staff, whose app learns it from a `200`
of `GET /api/v1/devices/{deviceID}/network`. `features.country_connect` is
`true`: `POST /api/v1/vpn/connect` accepts `country_code` (an older Core
answers 422 to the unknown field).

```http
GET /api/v1/app/config?platform=android HTTP/1.1
```

```json
{"data":{"platform":"android","min_version_code":17,"latest_version_code":18,
 "update_url":"https://play.google.com/store/apps/details?id=com.routevpn.app",
 "links":{"renew":"https://routevpn.example/renew","support":"https://routevpn.example/support",
          "faq":null,"privacy":"https://routevpn.example/privacy","terms":null,"website":"https://routevpn.example/"},
 "about":{"tagline":{"en":"Fast and private internet, wherever you are","bn":"যেখানেই থাকুন, দ্রুত ও নিরাপদ ইন্টারনেট"},
          "company":"Route Technologies"},
 "login":{"notice":{"text":{"en":"Maintenance tonight, 2–3 AM","bn":"আজ রাত ২টা–৩টা মেইনটেন্যান্স"},"url":null,"ends_at":"2026-12-24T21:00:00Z"},
          "banner":{"style":"offer","icon":"moon","country_code":null,"title":{"en":"Eid offer","bn":"ঈদ অফার"},
                    "text":{"en":"20% off all plans","bn":"সব প্ল্যানে ২০% ছাড়"},"url":"https://routevpn.example/eid","ends_at":"2027-03-21T18:00:00Z"}},
 "home":{"banner":{"style":"news","icon":"flag","country_code":"JP","title":{"en":"Japan is live","bn":"জাপান চালু"},
                   "text":{"en":"New server location","bn":null},"url":"https://routevpn.example/japan","ends_at":null}},
 "pages":{"faq":4,"privacy":null,"terms":null},
 "features":{"local_switching":false,"country_connect":true}},
 "meta":{"request_id":"01J..."}}
```

### GET /api/v1/admin/app-info

The same `links`, `about`, `login` and `home` (here also a notice or
banner that has ended), plus `generation` (1 for the seeded record,
one more with every change), `updated_at` and `updated_by` (both `null`
until an administrator saves; `updated_by` also once that account is
deleted). Errors: 401, 403 (no `app:read`; `support` does not have it).

### PUT /api/v1/admin/app-info

The body replaces everything: `base_generation` and every member of
`links` and `about`, each a string or `null` (an empty string also means
not set). Missing members, wrong types and unknown fields are 422.

`login` is optional: left out, the stored notice and banner stay. When
sent, it holds `notice` and `banner`, each an object or `null` (which
removes it):

```json
"login":{"notice":null,
         "banner":{"style":"news","icon":"flag","country_code":"JP","title":{"en":"Japan is live"},
                   "text":{"en":"New server location"},"url":"https://routevpn.example/japan","ends_at":null}}
```

A notice needs its `text`, a banner its `style` (`offer`, `news`) and
`title`, in at least one language; the other members may be left out.
`icon` is `tag`, `moon`, `flag` (with `country_code`) or `null`. Texts have
at most 60 code points, the title 30; an `ends_at` in the past is accepted.

`home` is optional too: left out, the stored banner of the main screen
stays. When sent, it holds `banner`, an object with the same rules or
`null` (which removes it): `"home":{"banner":null}`.

```http
PUT /api/v1/admin/app-info HTTP/1.1
Authorization: Bearer eyJhbGciOiJFZERTQSIs...
Content-Type: application/json

{"base_generation":1,
 "links":{"renew":"https://routevpn.example/renew","support":"https://routevpn.example/support",
          "faq":null,"privacy":"https://routevpn.example/privacy","terms":"","website":"https://routevpn.example/"},
 "about":{"tagline":{"en":"Fast and private internet, wherever you are","bn":"যেখানেই থাকুন, দ্রুত ও নিরাপদ ইন্টারনেট"},
          "company":"Route Technologies"}}
```

Values are trimmed; then each link must be an absolute `https://` URL
without a user name or password, in printable ASCII without a backslash,
at most 2048 bytes, whose host is a domain name (labels of letters,
digits, `-` and `_`; an internationalised name in its `xn--` form) or an
IP address and whose port, if any, is from 1 to 65535; each text must be
one line of valid UTF-8 without control or format characters (the
zero-width joiner and non-joiner are allowed for Bengali), at most 160
code points for a tagline and 100 for the company. Every
invalid field is reported at once:

```json
{"error":{"code":"validation_failed","message":"request validation failed","request_id":"01J...",
 "details":[{"field":"links.privacy","reason":"must be an https:// URL"},
            {"field":"about.tagline.bn","reason":"must be at most 160 characters"}]}}
```

- `base_generation` not the current generation: 409 `conflict`, nothing
  written; reload and edit again.
- The same values again: 200, nothing changes (same `generation`, no audit
  entry).
- A change: the next `generation`, and an `admin.app_info_changed` audit
  entry (target `app_info`/`default`) with the new generation and the
  names of the changed fields (for example `["links.renew","about.tagline.bn"]`).
  The values are not recorded: old and new links could exceed the audit
  log's 16 KiB metadata limit.

Errors: 400, 401, 403 (no `app:write`), 409, 415, 422.

### GET /api/v1/app/pages/{page}

The FAQ, privacy policy or terms (`faq`, `privacy`, `terms`; ADR-0053) for
the apps and the website. 404 `not_found` while the page is not written.

```json
{"data":{"page":"faq","version":4,"updated_at":"2026-12-20T10:00:00Z",
 "sections":[{"title":{"en":"How many devices can I use?","bn":"একসাথে কয়টা ডিভাইসে চলবে?"},
              "text":{"en":"As many as your plan includes:\n- a phone\n- a laptop","bn":null}}]},
 "meta":{"request_id":"01J..."}}
```

### GET /api/v1/admin/app-pages

All three pages, written or not, as `page`, `sections`, `generation`,
`updated_at` and `updated_by`. Errors: 401, 403 (no `app:read`).

### PUT /api/v1/admin/app-pages/{page}

Replaces the sections of one page; `"sections":[]` takes it off.

```json
{"base_generation":3,"sections":[{"title":{"en":"Devices","bn":null},"text":{"en":"As many as your plan includes.","bn":null}}]}
```

Limits: 50 sections, a title of 120 characters on one line, a text of 4000
characters, 256 KiB in all; each section has both in at least one language.
A 422 names each value by the section's position from 0
(`sections.2.title.bn`). `base_generation`, saving the same again and 409
work as for `app-info`; a change is audited as `admin.app_page_changed`
(target `app_page`/the page) with the new generation and the number of
sections.

Errors: 400, 401, 403 (no `app:write`), 404 (another page name), 409, 415,
422.

## Planned endpoints

Listed per module in `docs/modules/*.md` ("API surface"). Each gets full
request and response examples here when implemented. The Phase 2 prefixes
(`/api/v1/auth/`, `/api/v1/profile`, and the identity part of
`/api/v1/admin/`) and the Phase 3 prefixes (`/api/v1/plans`,
`/api/v1/subscriptions`, `/api/v1/devices`, and the plan, subscription and
device part of `/api/v1/admin/`), the Phase 4 prefix (`/api/v1/admin/nodes`)
the Phase 5 endpoints (`/api/v1/vpn/…`, `/api/v1/admin/peers`,
`/api/v1/admin/vpn-sessions`, a node's `ip-pool` and `reconcile`) and the
Phase 6 endpoints (payments, invoices, transactions, the reseller
API, usage, notifications and their admin surfaces), the scratch card endpoints and the Phase 8
engine pool endpoints are documented above. There is no `/api/v1/users/`
prefix: the caller's account is `/api/v1/profile`, other accounts are
under `/api/v1/admin/users`.

| Prefix | Module | Phase |
|---|---|---|
| `/api/v1/vpn/statistics` | usage (per-connection statistics; `/api/v1/usage` covers account traffic) | later |
| `/api/v1/admin/usage` (fleet-wide reports) | usage | later |
