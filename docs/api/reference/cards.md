<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Scratch cards

Activating and redeeming scratch cards (12-digit prepaid card numbers).

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `POST` | `/api/v1/cards/activate` | [Sign in with a scratch card](#sign-in-with-a-scratch-card) |
| `POST` | `/api/v1/cards/redeem` | [Redeem a card on the signed-in account (renewal)](#redeem-a-card-on-the-signed-in-account-renewal) |

## Sign in with a scratch card

`POST /api/v1/cards/activate`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `activateCard` |

No account is needed (ADR-0031). The client sends the card number
(exactly 12 digits, no separators) and, optionally, a device to
register in the same request: the app sends its device, with the
public key it generated (the private key never leaves the device),
or without one to have the Core generate the key pair (ADR-0034);
the dashboard sends the number alone and adds devices afterwards
with `POST /api/v1/devices`, like any account.

- An unused card creates a card account (no e-mail, no password),
  starts one term of the card's plan **now**, registers the device
  if one was sent and signs in: `201`.
- A card that was reset by an administrator or its reseller signs
  its account in again, on the same subscription, and registers
  the device if one was sent: `200` with `rebound: true`.
- Any other card the card account activated or redeemed signs that
  account in, like a password: its devices and sessions are kept
  (amendment of 2026-12-18). `200` with `rebound: true`. Limited to
  20 per hour per card (`429`).

`device` is `null` when none was sent, when the account's term has
ended (`subscription` is `null` too: renew with
`POST /api/v1/cards/redeem`, then register the device), or when the
plan's device limit is reached (remove a device, then register this
one). A card account has as many devices as its plan allows, like an
e-mail account. A card redeemed by an e-mail account is
`409 card_in_use`: sign in to that account.

Every other number (malformed, unknown, in a suspended or removed
batch) is `422 invalid_card`. Rate limits: 10 per hour per client
IP, and a fleet-wide budget of failed attempts (250 per 15 minutes,
shared with redemption): while it is used up every activation is
`429` until the window ends. With `X-Token-Transport: cookie` the
refresh token is set in the web cookie, as at password sign-in
(ADR-0029). Not idempotent: the answer holds tokens.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `X-Token-Transport` | header | enum: `cookie` | no | `cookie` selects the web token transport (ADR-0029). The refresh token is then set in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth` (`__Secure-routevpn_refresh`; `routevpn_refresh` in development) and `refresh_token` in the body is empty. Refresh reads the cookie when the body has no `refresh_token`; a failed refresh and logout clear it. Without this header the cookie is ignored. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `code` | string | yes |  |
| `device` | DeviceCreate | no | Without `public_key` the Core generates the device's key pair and keeps the private key (ADR-0034). |

### Example request

```bash
curl -sS -X POST "$API/api/v1/cards/activate" \
  -H "Content-Type: application/json" \
  -d '{
  "code": "431448376033",
  "device": {
    "name": "Pixel 9",
    "platform": "android",
    "app_version": "1.4.2",
    "public_key": "t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no="
  }
}'
```

### Example response

`200 OK` (`application/json`): A card of an existing card account signed in (after a reset, or a later sign-in).

```json
{
  "data": {
    "tokens": {
      "token_type": "Bearer",
      "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
      "expires_in": 900,
      "access_token_expires_at": "2027-01-10T09:30:00Z",
      "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
      "refresh_token_expires_at": "2027-01-10T09:30:00Z",
      "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
    },
    "device": {
      "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
      "name": "Pixel 9",
      "platform": "android",
      "app_version": "1.4.2",
      "status": "active",
      "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
      "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
      "key_created_at": "2026-12-11T09:30:00Z",
      "private_key_stored": true,
      "last_seen_at": "2026-12-11T09:28:41Z",
      "last_ip": "example last ip",
      "last_via_node": false,
      "last_country": "BD",
      "last_city": "Dhaka",
      "last_location_at": "2026-12-11T09:28:41Z",
      "vpn_ip": "203.0.113.24",
      "vpn_country": "BD",
      "vpn_seen_at": "2026-12-11T09:28:41Z",
      "revoked_at": null,
      "revoked_reason": "user",
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z"
    },
    "subscription": {
      "id": "01938840-1532-76b2-80f6-59e584cd94b7",
      "status": "active",
      "plan": {
        "id": "0193ceef-b97b-7e6c-8862-53cb70221868",
        "code": "123456",
        "name": "Monthly 2 devices"
      },
      "duration_days": 30,
      "device_limit": 2,
      "bandwidth_limit_bytes": 10737418240,
      "tier": "standard",
      "allowed_regions": [
        "sg"
      ],
      "starts_at": "2026-12-11T09:30:00Z",
      "ends_at": "2027-01-10T09:30:00Z",
      "cancel_at_period_end": false,
      "suspended_at": null,
      "ended_at": null,
      "end_reason": "expired",
      "created_at": "2026-12-11T09:30:00Z"
    },
    "rebound": false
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

`201 Created` (`application/json`): Activated.

```json
{
  "data": {
    "tokens": {
      "token_type": "Bearer",
      "access_token": "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
      "expires_in": 900,
      "access_token_expires_at": "2027-01-10T09:30:00Z",
      "refresh_token": "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c",
      "refresh_token_expires_at": "2027-01-10T09:30:00Z",
      "session_id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c"
    },
    "device": {
      "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
      "name": "Pixel 9",
      "platform": "android",
      "app_version": "1.4.2",
      "status": "active",
      "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
      "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
      "key_created_at": "2026-12-11T09:30:00Z",
      "private_key_stored": true,
      "last_seen_at": "2026-12-11T09:28:41Z",
      "last_ip": "example last ip",
      "last_via_node": false,
      "last_country": "BD",
      "last_city": "Dhaka",
      "last_location_at": "2026-12-11T09:28:41Z",
      "vpn_ip": "203.0.113.24",
      "vpn_country": "BD",
      "vpn_seen_at": "2026-12-11T09:28:41Z",
      "revoked_at": null,
      "revoked_reason": "user",
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z"
    },
    "subscription": {
      "id": "01938840-1532-76b2-80f6-59e584cd94b7",
      "status": "active",
      "plan": {
        "id": "0193ceef-b97b-7e6c-8862-53cb70221868",
        "code": "123456",
        "name": "Monthly 2 devices"
      },
      "duration_days": 30,
      "device_limit": 2,
      "bandwidth_limit_bytes": 10737418240,
      "tier": "standard",
      "allowed_regions": [
        "sg"
      ],
      "starts_at": "2026-12-11T09:30:00Z",
      "ends_at": "2027-01-10T09:30:00Z",
      "cancel_at_period_end": false,
      "suspended_at": null,
      "ended_at": null,
      "end_reason": "expired",
      "created_at": "2026-12-11T09:30:00Z"
    },
    "rebound": false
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
| `403 Forbidden` | `subscription_required`: no longer returned for a used card (its account signs in without a device); kept for compatibility. |
| `409 Conflict` | `card_in_use`, or `conflict` for a public key already registered. (`device_limit_reached` is no longer returned: a sign-in at the limit answers with `device: null`.) |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | `invalid_card`, or `validation_failed` for the device fields. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Redeem a card on the signed-in account (renewal)

`POST /api/v1/cards/redeem`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `redeemCard` |

Adds the card's term to the caller's account: a new subscription,
or one more term of the current subscription to the same plan (a
card for another plan is `409`, and the card stays usable). Every
number that cannot be used is `422 invalid_card`. A card redeemed by
an e-mail account is not bound to a device. Rate limits: 10 per hour
per account and 30 per hour per address, and a fleet-wide budget of
failed attempts (1000 per 15 minutes). Accepts `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `code` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/cards/redeem" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "code": "431448376033"
}'
```

### Example response

`200 OK` (`application/json`): Redeemed.

```json
{
  "data": {
    "card_id": "0193bbd0-b456-7114-8bbb-f39bf6ef7f69",
    "created": false,
    "subscription": {
      "id": "01938840-1532-76b2-80f6-59e584cd94b7",
      "status": "active",
      "plan": {
        "id": "0193ceef-b97b-7e6c-8862-53cb70221868",
        "code": "123456",
        "name": "Monthly 2 devices"
      },
      "duration_days": 30,
      "device_limit": 2,
      "bandwidth_limit_bytes": 10737418240,
      "tier": "standard",
      "allowed_regions": [
        "sg"
      ],
      "starts_at": "2026-12-11T09:30:00Z",
      "ends_at": "2027-01-10T09:30:00Z",
      "cancel_at_period_end": false,
      "suspended_at": null,
      "ended_at": null,
      "end_reason": "expired",
      "created_at": "2026-12-11T09:30:00Z"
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
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | `invalid_card`, or `validation_failed` for a missing number. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
