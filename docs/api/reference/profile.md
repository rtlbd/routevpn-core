<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Profile

The authenticated caller's account, password, sessions, passkeys and two-factor authentication.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/profile` | [Get the caller's account](#get-the-callers-account) |
| `PATCH` | `/api/v1/profile` | [Update the caller's profile](#update-the-callers-profile) |
| `POST` | `/api/v1/profile/password` | [Change the caller's password](#change-the-callers-password) |
| `POST` | `/api/v1/profile/delete` | [Delete the caller's account](#delete-the-callers-account) |
| `GET` | `/api/v1/profile/prices` | [The caller's own prices](#the-callers-own-prices) |
| `GET` | `/api/v1/profile/sessions` | [List the caller's active sessions](#list-the-callers-active-sessions) |
| `DELETE` | `/api/v1/profile/sessions/{sessionID}` | [Sign out one of the caller's sessions](#sign-out-one-of-the-callers-sessions) |
| `GET` | `/api/v1/profile/2fa` | [Get the caller's two-factor status](#get-the-callers-two-factor-status) |
| `POST` | `/api/v1/profile/2fa/setup` | [Start two-factor enrolment](#start-two-factor-enrolment) |
| `POST` | `/api/v1/profile/2fa/enable` | [Confirm two-factor enrolment](#confirm-two-factor-enrolment) |
| `POST` | `/api/v1/profile/2fa/disable` | [Turn two-factor authentication off](#turn-two-factor-authentication-off) |
| `POST` | `/api/v1/profile/2fa/recovery-codes` | [Replace the recovery codes](#replace-the-recovery-codes) |
| `GET` | `/api/v1/profile/passkeys` | [List the caller's passkeys](#list-the-callers-passkeys) |
| `POST` | `/api/v1/profile/passkeys` | [Add a passkey](#add-a-passkey) |
| `POST` | `/api/v1/profile/passkeys/options` | [Start adding a passkey](#start-adding-a-passkey) |
| `PATCH` | `/api/v1/profile/passkeys/{passkeyID}` | [Rename a passkey](#rename-a-passkey) |
| `POST` | `/api/v1/profile/passkeys/{passkeyID}/remove` | [Remove a passkey](#remove-a-passkey) |

## Get the caller's account

`GET /api/v1/profile`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getProfile` |

### Example request

```bash
curl -sS -X GET "$API/api/v1/profile" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The caller's account.

```json
{
  "data": {
    "id": "019372be-492e-72cd-8149-9e6fff80e945",
    "kind": "email",
    "email": "customer@example.com",
    "email_verified": false,
    "card_last4": "3456",
    "status": "pending_verification",
    "display_name": "Rahim Uddin",
    "locale": "en",
    "timezone": "UTC",
    "mfa_enabled": false,
    "passkey_session": false,
    "roles": [
      "support"
    ],
    "permissions": [
      "users:read"
    ],
    "created_at": "2026-12-11T09:30:00Z",
    "last_login_at": "2026-12-11T09:28:41Z"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Update the caller's profile

`PATCH /api/v1/profile`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `updateProfile` |

Absent fields are unchanged; `display_name: null` clears the display name.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `display_name` | string, nullable | no | `null` clears it. |
| `locale` | string | no | BCP 47 language tag. |
| `timezone` | string | no | IANA time zone name. |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/profile" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "display_name": "Rahim Uddin",
  "locale": "bn-BD",
  "timezone": "Asia/Dhaka"
}'
```

### Example response

`200 OK` (`application/json`): The caller's account.

```json
{
  "data": {
    "id": "019372be-492e-72cd-8149-9e6fff80e945",
    "kind": "email",
    "email": "customer@example.com",
    "email_verified": false,
    "card_last4": "3456",
    "status": "pending_verification",
    "display_name": "Rahim Uddin",
    "locale": "en",
    "timezone": "UTC",
    "mfa_enabled": false,
    "passkey_session": false,
    "roles": [
      "support"
    ],
    "permissions": [
      "users:read"
    ],
    "created_at": "2026-12-11T09:30:00Z",
    "last_login_at": "2026-12-11T09:28:41Z"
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
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Change the caller's password

`POST /api/v1/profile/password`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `changePassword` |

Signs out every other session. Rate limit: 5 per 15 minutes per
account. A wrong `current_password` gives `401 invalid_credentials`
(the access token is still valid).

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `current_password` | string | yes |  |
| `new_password` | string | yes | 12–128 characters (at most 1024 bytes), not blank, no control characters, not one repeated character, not the e-mail address or its local part. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/password" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "current_password": "an older passphrase",
  "new_password": "correct horse battery staple"
}'
```

### Example response

`204 No Content`: Password changed. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token) or `invalid_credentials` (the password in the body is wrong; the access token is still valid). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Delete the caller's account

`POST /api/v1/profile/delete`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `deleteOwnAccount` |

Irreversible. Signs out everywhere, removes credentials and roles and
anonymises personal data; the address can be registered again. When
two-factor authentication is enabled, `code` (authenticator or
recovery code) is required. Rate limit: 5 per 15 minutes per account.

A card account has no password: it sends `card_code`, the number
of any card the account activated or redeemed, and neither
`password` nor `code`. Another number is `422 invalid_card`;
`card_code` from an e-mail account is `422 validation_failed`.
Rate limit: 5 per hour per account.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `password` | string | no |  |
| `code` | string | no |  |
| `card_code` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/delete" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "password": "correct horse battery staple",
  "code": "123456",
  "card_code": "482915036274"
}'
```

### Example response

`204 No Content`: Account deleted. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The caller's own prices

`GET /api/v1/profile/prices`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listOwnPrices` |

Plans for which the caller has their own price (set by staff); every other plan costs its catalogue price.

### Example request

```bash
curl -sS -X GET "$API/api/v1/profile/prices" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Prices.

```json
{
  "data": [
    {
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_code": "example",
      "plan_name": "Monthly 2 devices",
      "currency": "BDT",
      "amount_minor": 50000,
      "default_minor": 50000,
      "updated_at": "2026-12-11T09:30:00Z",
      "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
    }
  ],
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List the caller's active sessions

`GET /api/v1/profile/sessions`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listOwnSessions` |

### Example request

```bash
curl -sS -X GET "$API/api/v1/profile/sessions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Active sessions, newest first (at most 100).

```json
{
  "data": [
    {
      "id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c",
      "created_at": "2026-12-11T09:30:00Z",
      "last_seen_at": "2026-12-11T09:28:41Z",
      "expires_at": "2027-01-10T09:30:00Z",
      "user_agent": "RouteVPN/1.4.2 (Android 15)",
      "ip": "203.0.113.24",
      "country": "BD",
      "city": "Dhaka",
      "last_ip": "example last ip",
      "last_country": "BD",
      "last_city": "example last city",
      "last_location_at": "2026-12-11T09:28:41Z",
      "current": false
    }
  ],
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Sign out one of the caller's sessions

`DELETE /api/v1/profile/sessions/{sessionID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `revokeOwnSession` |

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `sessionID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/profile/sessions/0193e0ca-fb70-7cc2-8895-56cbcbde871c" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Session revoked. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get the caller's two-factor status

`GET /api/v1/profile/2fa`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getMfaStatus` |

### Example request

```bash
curl -sS -X GET "$API/api/v1/profile/2fa" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Two-factor status.

```json
{
  "data": {
    "enabled": false,
    "pending": false,
    "recovery_codes_remaining": 0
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Start two-factor enrolment

`POST /api/v1/profile/2fa/setup`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `setupMfa` |

Generates a TOTP secret (SHA-1, 6 digits, 30 seconds) and returns it
once, as text and as an `otpauth://` URI for a QR code. Replaces an
unfinished setup. Rate limit: 10 per 15 minutes per account (shared
by all two-factor management operations). `409 conflict` while the
e-mail address is unverified.

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/2fa/setup" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Secret to add to an authenticator app.

```json
{
  "data": {
    "secret": "JBSWY3DPEHPK3PXP",
    "otpauth_uri": "otpauth://totp/RouteVPN:alice@example.com?algorithm=SHA1&digits=6&issuer=RouteVPN&period=30&secret=..."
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
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Confirm two-factor enrolment

`POST /api/v1/profile/2fa/enable`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `enableMfa` |

Confirms the setup with the account password and a current
authenticator code, and returns 10 single-use recovery codes, shown
only once. The password is required so that a stolen session cannot
bind another authenticator to the account. Signs out every other
session of the account. `409 conflict` while the e-mail address is
unverified, or without a pending setup.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `password` | string | yes |  |
| `code` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/2fa/enable" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "password": "correct horse battery staple",
  "code": "123456"
}'
```

### Example response

`200 OK` (`application/json`): Ten single-use recovery codes, shown only once.

```json
{
  "data": {
    "recovery_codes": [
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh"
    ]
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
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Turn two-factor authentication off

`POST /api/v1/profile/2fa/disable`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `disableMfa` |

Requires the password and a current authenticator or recovery code.
Signs out every other session. Administrative endpoints become
unavailable to the account.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `password` | string | yes |  |
| `code` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/2fa/disable" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "password": "correct horse battery staple",
  "code": "123456"
}'
```

### Example response

`204 No Content`: Two-factor authentication disabled. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Replace the recovery codes

`POST /api/v1/profile/2fa/recovery-codes`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `regenerateRecoveryCodes` |

Requires a current authenticator code (a recovery code is not accepted). Previous codes stop working.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `code` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/2fa/recovery-codes" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "code": "123456"
}'
```

### Example response

`200 OK` (`application/json`): Ten single-use recovery codes, shown only once.

```json
{
  "data": {
    "recovery_codes": [
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh",
      "ab2cd-ef3gh"
    ]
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
| `401 Unauthorized` | `unauthenticated` or `invalid_mfa_code` (the code in the body is wrong). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List the caller's passkeys

`GET /api/v1/profile/passkeys`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listPasskeys` |

Every passkey of the account, oldest first (at most 10).

### Example request

```bash
curl -sS -X GET "$API/api/v1/profile/passkeys" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The passkeys.

```json
{
  "data": [
    {
      "id": "0193b155-818f-7445-8a93-ba3367786758",
      "name": "Example",
      "synced": false,
      "created_at": "2026-12-11T09:30:00Z",
      "last_used_at": "2026-12-11T09:28:41Z"
    }
  ],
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Add a passkey

`POST /api/v1/profile/passkeys`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `addPasskey` |

Completes a registration started with `POST
/api/v1/profile/passkeys/options` in the same session, within 5
minutes (the ceremony is used once). The authenticator must verify
the user and keep the credential (a discoverable credential).
Attestation is not requested. A credential already registered, to
any account, is `409 conflict`; a response that does not verify is
`422 validation_failed` on `credential`; an expired or unknown
ceremony is `400 invalid_token`. The account is told by e-mail
(not card accounts). Audited `auth.passkey_added`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `ceremony_id` | string | yes |  |
| `name` | string | yes |  |
| `credential` | object | yes | The `PublicKeyCredential` from `navigator.credentials.create()`, serialised as in its `toJSON()` (binary fields in base64url). At most 16 KiB. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/passkeys" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "ceremony_id": "0193f6c6-19dd-7106-8b1b-747018292824",
  "name": "Example",
  "credential": {}
}'
```

### Example response

`201 Created` (`application/json`): Passkey added.

```json
{
  "data": {
    "id": "0193b155-818f-7445-8a93-ba3367786758",
    "name": "Example",
    "synced": false,
    "created_at": "2026-12-11T09:30:00Z",
    "last_used_at": "2026-12-11T09:28:41Z"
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
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Start adding a passkey

`POST /api/v1/profile/passkeys/options`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `passkeyRegistrationOptions` |

Re-checks who is asking, then starts a WebAuthn registration and
returns the options for `navigator.credentials.create()`
(`public_key`, binary fields in base64url) and a `ceremony_id`,
bound to this session, valid 5 minutes.

The caller proves it is the owner, so that a stolen session cannot
bind a passkey: an e-mail account sends its `password`, and also
`code` (an authenticator code) when two-factor authentication is on,
unless this session was itself started with a passkey; a card
account sends `card_code`, the number of a card it redeemed. A wrong
secret is `401 invalid_credentials` (or `invalid_mfa_code`). `409
conflict`: an e-mail address not yet verified, an e-mail account
without a password (it sets one first), or 10 passkeys already.
Rate limit: 10 per 15 minutes per account, shared with removing a
passkey.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `password` | string | no |  |
| `code` | string | no | An authenticator code, when two-factor authentication is on. |
| `card_code` | string | no | The number of a card the card account redeemed. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/passkeys/options" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "password": "correct horse battery staple",
  "code": "123456",
  "card_code": "example"
}'
```

### Example response

`200 OK` (`application/json`): Registration options.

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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Rename a passkey

`PATCH /api/v1/profile/passkeys/{passkeyID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `renamePasskey` |

Only the caller's own passkeys; any other ID is `404`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `passkeyID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/profile/passkeys/0193b155-818f-7445-8a93-ba3367786758" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "Example"
}'
```

### Example response

`200 OK` (`application/json`): Renamed.

```json
{
  "data": {
    "id": "0193b155-818f-7445-8a93-ba3367786758",
    "name": "Example",
    "synced": false,
    "created_at": "2026-12-11T09:30:00Z",
    "last_used_at": "2026-12-11T09:28:41Z"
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
| `404 Not Found` | Resource or route not found. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Remove a passkey

`POST /api/v1/profile/passkeys/{passkeyID}/remove`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `removePasskey` |

Re-checks who is asking as `POST /api/v1/profile/passkeys/options`
does (no authenticator code is needed), then deletes the passkey.
Sessions it started stay signed in but no longer count as
two-factor authentication. The account is told by e-mail (not card
accounts). Audited `auth.passkey_removed`. Only the caller's own
passkeys; any other ID is `404`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `passkeyID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `password` | string | no |  |
| `code` | string | no | An authenticator code, when two-factor authentication is on. |
| `card_code` | string | no | The number of a card the card account redeemed. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/profile/passkeys/0193b155-818f-7445-8a93-ba3367786758/remove" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "password": "correct horse battery staple",
  "code": "123456",
  "card_code": "example"
}'
```

### Example response

`204 No Content`: Removed. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
