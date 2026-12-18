<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Authentication

Registration, sign-in, token refresh, e-mail verification and password reset.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `POST` | `/api/v1/auth/register` | [Register an account](#register-an-account) |
| `POST` | `/api/v1/auth/login` | [Sign in with e-mail and password](#sign-in-with-e-mail-and-password) |
| `POST` | `/api/v1/auth/mfa/verify` | [Complete sign-in with a second factor](#complete-sign-in-with-a-second-factor) |
| `POST` | `/api/v1/auth/passkey/options` | [Start a sign-in with a passkey](#start-a-sign-in-with-a-passkey) |
| `POST` | `/api/v1/auth/passkey/verify` | [Complete a sign-in with a passkey](#complete-a-sign-in-with-a-passkey) |
| `POST` | `/api/v1/auth/refresh` | [Rotate the refresh token](#rotate-the-refresh-token) |
| `POST` | `/api/v1/auth/logout` | [Sign out the current session](#sign-out-the-current-session) |
| `POST` | `/api/v1/auth/verify-email` | [Confirm an e-mail address](#confirm-an-e-mail-address) |
| `POST` | `/api/v1/auth/resend-verification` | [Send a new verification e-mail](#send-a-new-verification-e-mail) |
| `POST` | `/api/v1/auth/forgot-password` | [Request a password reset e-mail](#request-a-password-reset-e-mail) |
| `POST` | `/api/v1/auth/identify` | [Tell whether an e-mail address has an account](#tell-whether-an-e-mail-address-has-an-account) |
| `POST` | `/api/v1/auth/email-code` | [E-mail a sign-in code](#e-mail-a-sign-in-code) |
| `POST` | `/api/v1/auth/email-code/verify` | [Sign in with an e-mail code](#sign-in-with-an-e-mail-code) |
| `POST` | `/api/v1/auth/reset-password` | [Set a new password with a reset or invitation token](#set-a-new-password-with-a-reset-or-invitation-token) |
| `POST` | `/api/v1/auth/verify-email/code` | [Confirm an e-mail address with a code](#confirm-an-e-mail-address-with-a-code) |
| `POST` | `/api/v1/auth/reset-password/code` | [Set a new password with a code](#set-a-new-password-with-a-code) |
| `POST` | `/api/v1/auth/resend-code` | [E-mail a new verification or reset code](#e-mail-a-new-verification-or-reset-code) |

## Register an account

`POST /api/v1/auth/register`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `register` |

Creates an account in `pending_verification` status with the
`customer` role and e-mails a verification link (valid 24 hours).

The response is `202` whether or not the address is already
registered, so this endpoint cannot be used to discover accounts; the
owner of an existing account receives a notice instead (at most one
per hour). Rate limit: 10 per hour per client IP.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |
| `password` | string | yes | On registration the password policy applies (see `Password`). |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/register" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "alice@example.com",
  "password": "correct horse battery staple"
}'
```

### Example response

`202 Accepted` (`application/json`): Accepted; any e-mail is sent asynchronously.

```json
{
  "data": {
    "message": "resource not found"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Sign in with e-mail and password

`POST /api/v1/auth/login`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `login` |

Returns tokens, or — when the account has two-factor authentication —
`mfa_required: true` with a challenge token (valid 5 minutes, at most
5 code attempts) to complete with `POST /api/v1/auth/mfa/verify`.

Wrong e-mail and wrong password give the same `401
invalid_credentials`. After 5 failures for one address within 15
minutes, further attempts for that address are refused with `429`
until the window passes (also for unknown addresses). Rate limit: 20
per minute per client IP. A suspended account gets `403
account_suspended` only when the password is correct.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |
| `password` | string | yes | On registration the password policy applies (see `Password`). |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "alice@example.com",
  "password": "correct horse battery staple"
}'
```

### Example response

`200 OK` (`application/json`): Signed in, or a second factor is required.

```json
{
  "data": {
    "mfa_required": false,
    "tokens": {
      "token_type": "Bearer",
      "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
      "expires_in": 900,
      "access_token_expires_at": "2027-01-10T09:30:00Z",
      "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
      "refresh_token_expires_at": "2027-01-10T09:30:00Z",
      "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
    },
    "mfa": {
      "token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
      "expires_at": "2027-01-10T09:30:00Z"
    }
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Wrong e-mail address or password (`invalid_credentials`). |
| `403 Forbidden` | The account is suspended (`account_suspended`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Complete sign-in with a second factor

`POST /api/v1/auth/mfa/verify`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `verifyMfa` |

`code` is a 6-digit authenticator code or a recovery code
(`xxxxx-xxxxx`, single use). An authenticator code is accepted once.
The challenge is invalidated after 5 wrong codes. Rate limit: 10 per
minute per client IP.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `mfa_token` | string | yes |  |
| `code` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/mfa/verify" \
  -H "Content-Type: application/json" \
  -d '{
  "mfa_token": "Xk2vQ9pL7rT4wZ1yB8nM5cF3hJ6dG0sA2eU9iO4kR7t",
  "code": "123456"
}'
```

### Example response

`200 OK` (`application/json`): New access and refresh tokens.

```json
{
  "data": {
    "token_type": "Bearer",
    "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
    "expires_in": 900,
    "access_token_expires_at": "2027-01-10T09:30:00Z",
    "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
    "refresh_token_expires_at": "2027-01-10T09:30:00Z",
    "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | `invalid_token`: the token is malformed, expired, revoked or already used. (`invalid_request` for a malformed JSON body.) |
| `401 Unauthorized` | Wrong authenticator or recovery code (`invalid_mfa_code`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Start a sign-in with a passkey

`POST /api/v1/auth/passkey/options`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `passkeyLoginOptions` |

Starts a WebAuthn assertion for a discoverable credential (ADR-0043):
no e-mail address is needed, the authenticator offers the passkeys it
holds for this site. Returns the options for
`navigator.credentials.get()` (`public_key`, with binary fields in
base64url) and a `ceremony_id` to send back with the result within 5
minutes. Rate limit: 20 per minute per client IP.

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/passkey/options" \
  -H "Content-Type: application/json" \
  -d '{}'
```

### Example response

`200 OK` (`application/json`): Assertion options.

```json
{
  "data": {
    "ceremony_id": "0193f6c6-19dd-7106-8b1b-747018292824",
    "public_key": {}
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Complete a sign-in with a passkey

`POST /api/v1/auth/passkey/verify`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `passkeyLoginVerify` |

Verifies the assertion against the ceremony (one use) and signs the
passkey's account in. User verification (fingerprint, face, screen
lock or PIN) is required, so the session counts as two-factor
authentication: an account with an authenticator app is not asked
for a code, and a staff session started with a passkey may use the
administrative endpoints (ADR-0043). A passkey whose signature
counter goes backwards is refused and audited (a cloned
authenticator). Every failure, also an unknown, removed or
mismatched passkey or an expired ceremony, is `401
invalid_credentials`. A suspended account gets `403
account_suspended`. Rate limit: 10 per minute per client IP.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `ceremony_id` | string | yes |  |
| `credential` | object | yes | The `PublicKeyCredential` from `navigator.credentials.get()`, serialised as in its `toJSON()` (binary fields in base64url). At most 16 KiB. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/passkey/verify" \
  -H "Content-Type: application/json" \
  -d '{
  "ceremony_id": "0193f6c6-19dd-7106-8b1b-747018292824",
  "credential": {}
}'
```

### Example response

`200 OK` (`application/json`): New access and refresh tokens.

```json
{
  "data": {
    "token_type": "Bearer",
    "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
    "expires_in": 900,
    "access_token_expires_at": "2027-01-10T09:30:00Z",
    "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
    "refresh_token_expires_at": "2027-01-10T09:30:00Z",
    "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Wrong e-mail address or password (`invalid_credentials`). |
| `403 Forbidden` | The account is suspended (`account_suspended`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Rotate the refresh token

`POST /api/v1/auth/refresh`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `refreshTokens` |

Exchanges a refresh token for a new access token and a new refresh
token; the presented one becomes invalid. Presenting an already used
refresh token more than 2 seconds after it was used is treated as
theft and revokes the whole session. Rate limit: 60 per minute per
client IP.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `refresh_token` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/refresh" \
  -H "Content-Type: application/json" \
  -d '{
  "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c"
}'
```

### Example response

`200 OK` (`application/json`): New access and refresh tokens.

```json
{
  "data": {
    "token_type": "Bearer",
    "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
    "expires_in": 900,
    "access_token_expires_at": "2027-01-10T09:30:00Z",
    "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
    "refresh_token_expires_at": "2027-01-10T09:30:00Z",
    "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | `invalid_token`: the token is malformed, expired, revoked or already used. (`invalid_request` for a malformed JSON body.) |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Sign out the current session

`POST /api/v1/auth/logout`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `logout` |

Revokes the session of the access token; its refresh token stops working too.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/logout" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Signed out. No body.

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Confirm an e-mail address

`POST /api/v1/auth/verify-email`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `verifyEmail` |

Consumes the token from the verification e-mail; a
`pending_verification` account becomes `active`. It signs nobody
in and leaves the password and the open sessions as they are. The
code of the same e-mail stops working: a code is accepted only
while the address is not confirmed (see `verify-email/code`). Rate
limit: 10 per minute per client IP.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `token` | string | yes | The token from the e-mailed link. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/verify-email" \
  -H "Content-Type: application/json" \
  -d '{
  "token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c"
}'
```

### Example response

`204 No Content`: Address confirmed. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | `invalid_token`: the token is malformed, expired, revoked or already used. (`invalid_request` for a malformed JSON body.) |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Send a new verification e-mail

`POST /api/v1/auth/resend-verification`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `resendVerification` |

Invalidates the previous link and code. Does nothing for verified
accounts. The e-mail goes to the account's address, whoever is
signed in: confirming with its code makes the person who reads the
mailbox the account's owner (see `verify-email/code`). Rate limit:
3 per hour per account.

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/resend-verification" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`202 Accepted` (`application/json`): Accepted; any e-mail is sent asynchronously.

```json
{
  "data": {
    "message": "resource not found"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Request a password reset e-mail

`POST /api/v1/auth/forgot-password`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `forgotPassword` |

Always `202`. If the address belongs to an active or unverified
account, a reset link (valid 30 minutes, single use) is e-mailed;
requesting again invalidates the previous link. Rate limits: 5 per
hour per client IP, 3 per hour per address.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/forgot-password" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com"
}'
```

### Example response

`202 Accepted` (`application/json`): Accepted; any e-mail is sent asynchronously.

```json
{
  "data": {
    "message": "resource not found"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Tell whether an e-mail address has an account

`POST /api/v1/auth/identify`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `identify` |

For the mobile app's two-step sign-in (ADR-0031, amendment of
2026-12-12): `exists: true` leads to the password step,
`exists: false` to registration, and `email_verified: false` to
the e-mail code step. Only e-mail accounts that can sign in or
verify count (active, pending verification or suspended); card
accounts and deleted accounts do not exist here.

Unlike registration and the reset flow, this tells whether an
address is registered: an accepted trade-off, bounded by the rate
limits of 10 per minute per client IP and 5 per minute per
address.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/identify" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "rahim@example.com"
}'
```

### Example response

`200 OK` (`application/json`): Whether the address has an account.

```json
{
  "data": {
    "exists": false,
    "email_verified": false
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## E-mail a sign-in code

`POST /api/v1/auth/email-code`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `requestLoginCode` |

Sign-in without a password (ADR-0031). Always `202` for a valid
address. If the address can sign in with a code, a 6-digit code
(valid 10 minutes, single use, 5 attempts) is e-mailed; a new code
replaces the previous one. An address without an account gets a
customer account when its code is verified; an account whose
address was never confirmed then belongs to whoever verifies the
code (see `email-code/verify`). Accounts that hold any permission
or use two-factor authentication sign in with their password and
receive no code. Rate limits: 10 per hour per client IP, 5 per hour
per address.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/email-code" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com"
}'
```

### Example response

`202 Accepted` (`application/json`): Accepted; any e-mail is sent asynchronously.

```json
{
  "data": {
    "message": "resource not found"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Sign in with an e-mail code

`POST /api/v1/auth/email-code/verify`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `verifyLoginCode` |

Exchanges the address and its code for tokens. A new address gets a
customer account (verified by the code). An account with a
confirmed address is signed in and keeps its password and its
other sessions.

An account whose address was **not confirmed yet** is confirmed
and, as with `verify-email/code` without a `password`, the caller
becomes its owner (ADR-0031, amendment of 2026-12-13): a password
set at registration is removed (a notice is e-mailed; a new one is
set with `forgot-password`), every session opened before ends, and
anything else set up before is removed. The code shows who reads
the mailbox, not who registered the account.

Every code that cannot be used is `401 invalid_login_code`. Rate
limits: 20 per minute per client IP, 10 failed codes per hour per
address.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |
| `code` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/email-code/verify" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com",
  "code": "123456"
}'
```

### Example response

`200 OK` (`application/json`): New access and refresh tokens.

```json
{
  "data": {
    "token_type": "Bearer",
    "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
    "expires_in": 900,
    "access_token_expires_at": "2027-01-10T09:30:00Z",
    "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
    "refresh_token_expires_at": "2027-01-10T09:30:00Z",
    "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `invalid_login_code`. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Set a new password with a reset or invitation token

`POST /api/v1/auth/reset-password`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `resetPassword` |

Sets the password, confirms the e-mail address and signs out every
session of the account. A password rejected by the policy does not
consume the token. Rate limit: 10 per minute per client IP.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `token` | string | yes |  |
| `new_password` | string | yes | 12–128 characters (at most 1024 bytes), not blank, no control characters, not one repeated character, not the e-mail address or its local part. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/reset-password" \
  -H "Content-Type: application/json" \
  -d '{
  "token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
  "new_password": "correct horse battery staple"
}'
```

### Example response

`204 No Content`: Password set. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | `invalid_token`: the token is malformed, expired, revoked or already used. (`invalid_request` for a malformed JSON body.) |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Confirm an e-mail address with a code

`POST /api/v1/auth/verify-email/code`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `verifyEmailCode` |

For the mobile app: confirms the address with the six-digit code
from the verification e-mail (the same e-mail carries the link).
A code is valid for 10 minutes, allows 5 attempts and works once;
a new e-mail replaces it.

A code shows that the caller can read the mailbox, and nothing
else: not who registered the account. So whoever confirms an
address with a code becomes the account's owner (ADR-0031,
amendment of 2026-12-13):

- the password becomes `password` when the request carries one,
  and is **removed** when it does not: the account then has no
  password until one is set with `forgot-password`. The address
  is told by e-mail when a password was removed, and when it was
  replaced by a different one (the e-mail of a password change);
  sending the password the account already has sends nothing;
- every session opened before ends (access and refresh tokens);
- anything else set up before is removed: a two-factor setup,
  sign-in challenges waiting for a second factor, and the link of
  the verification e-mail.

A client that wants the user to keep the password typed at
registration sends it again as `password`. It is checked against
the password policy before the code: a rejected password is `422`,
uses none of the code's five attempts and leaves the code valid,
but counts towards the address's 10 requests an hour.

A code is accepted only while the address is not confirmed. Once
it is confirmed (by a code, by the link, or by a password reset)
the answer is the one for a wrong code, and a code that was still
valid stops working.

When the account may then sign in with an e-mail code (it holds no
role permissions) the answer is `200` with tokens; otherwise `204`,
and the account signs in with its password. Every code that cannot
be used, and every address without an e-mail account, is `401
invalid_login_code`. Rate limits: 20 per minute per client IP, and
10 requests per hour per address whatever their outcome (shared
with the reset code; a right code resets the count).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |
| `code` | string | yes |  |
| `password` | string | no | Optional. The account's password from now on; the policy of `Password` applies. When it is left out, the account's password is removed. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/verify-email/code" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com",
  "code": "123456",
  "password": "correct horse battery staple"
}'
```

### Example response

`200 OK` (`application/json`): New access and refresh tokens.

```json
{
  "data": {
    "token_type": "Bearer",
    "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
    "expires_in": 900,
    "access_token_expires_at": "2027-01-10T09:30:00Z",
    "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
    "refresh_token_expires_at": "2027-01-10T09:30:00Z",
    "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

`204 No Content`: Address confirmed, no tokens: the account holds role permissions and signs in with its password (the one sent as `password`; without it, set one with `forgot-password`). No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `invalid_login_code`. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Set a new password with a code

`POST /api/v1/auth/reset-password/code`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `resetPasswordCode` |

For the mobile app: sets the password with the six-digit code from
the reset e-mail (requested with `forgot-password` or
`resend-code`). Like the link, it confirms the address and signs out
every session. A code is valid for 10 minutes, allows 5 attempts
and works once. A password rejected by the policy (`422`) does not
use an attempt. Rate limits as for `verify-email/code`.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |
| `code` | string | yes |  |
| `new_password` | string | yes | 12–128 characters (at most 1024 bytes), not blank, no control characters, not one repeated character, not the e-mail address or its local part. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/reset-password/code" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com",
  "code": "123456",
  "new_password": "correct horse battery staple"
}'
```

### Example response

`204 No Content`: Password set. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `invalid_login_code`. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## E-mail a new verification or reset code

`POST /api/v1/auth/resend-code`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `resendCode` |

Always `202` for a valid address. `verify_email` sends a new
verification e-mail (link and code) to an account that is not
verified yet; `reset_password` behaves exactly like
`forgot-password`. The previous code and link stop working.

Anyone who knows an address can ask for its verification e-mail;
the code reaches only the mailbox. Whoever then confirms with that
code becomes the account's owner, whoever registered it (see
`verify-email/code`).

Rate limits for `verify_email`: 10 per hour per client IP, 3 per 10
minutes per address; `reset_password` uses the `forgot-password`
limits.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |
| `purpose` | enum: `verify_email`, `reset_password` | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/auth/resend-code" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com",
  "purpose": "verify_email"
}'
```

### Example response

`202 Accepted` (`application/json`): Accepted; any e-mail is sent asynchronously.

```json
{
  "data": {
    "message": "resource not found"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
