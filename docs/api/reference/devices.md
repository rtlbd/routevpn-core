<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Devices

The caller's devices and their public keys. The client generates its key
pair; the private key never leaves the device and is never accepted.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/devices` | [List the caller's devices](#list-the-callers-devices) |
| `POST` | `/api/v1/devices` | [Register a device](#register-a-device) |
| `GET` | `/api/v1/devices/{deviceID}` | [Get one of the caller's devices](#get-one-of-the-callers-devices) |
| `PATCH` | `/api/v1/devices/{deviceID}` | [Rename a device or update its reported app version](#rename-a-device-or-update-its-reported-app-version) |
| `DELETE` | `/api/v1/devices/{deviceID}` | [Revoke a device](#revoke-a-device) |
| `POST` | `/api/v1/devices/{deviceID}/keys` | [Replace the device's public key](#replace-the-devices-public-key) |

## List the caller's devices

`GET /api/v1/devices`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listDevices` |

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `status` | query | enum: `active`, `revoked`, `all` | no | Default `active`. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/devices" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The devices, newest first.

```json
{
  "data": [
    {
      "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
      "name": "Pixel 9",
      "platform": "android",
      "app_version": "1.4.2",
      "status": "active",
      "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
      "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
      "key_created_at": "2026-12-11T09:30:00Z",
      "last_seen_at": "2026-12-11T09:28:41Z",
      "revoked_at": null,
      "revoked_reason": "user",
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z"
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Register a device

`POST /api/v1/devices`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `registerDevice` |

Registers a device with its **client-generated public key** (the
private key never leaves the device; a request containing a
`private_key` field is rejected). Requires an active subscription
(`403 subscription_required`) and enforces its device limit
(`409 device_limit_reached`), also under concurrent requests. A public
key can be registered only once, ever (`409 conflict`). Accepts
`Idempotency-Key`. Rate limit: 10 per hour per account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. 5xx responses are not stored, so retrying them is safe. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |
| `platform` | enum: `android`, `ios`, `windows`, `macos`, `linux` | yes |  |
| `app_version` | string | no |  |
| `public_key` | string | yes | The device's X25519 (WireGuard/AmneziaWG) **public** key: 32 bytes in standard base64 with padding, generated on the device. Low-order and non-canonical points are rejected, and a key can be registered only once. Never send the private key. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/devices" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "Pixel 9",
  "platform": "android",
  "app_version": "1.4.2",
  "public_key": "t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no="
}'
```

### Example response

`201 Created` (`application/json`): Device registered.

```json
{
  "data": {
    "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "name": "Pixel 9",
    "platform": "android",
    "app_version": "1.4.2",
    "status": "active",
    "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
    "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
    "key_created_at": "2026-12-11T09:30:00Z",
    "last_seen_at": "2026-12-11T09:28:41Z",
    "revoked_at": null,
    "revoked_reason": "user",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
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
| `403 Forbidden` | The caller has no active subscription (`subscription_required`). |
| `409 Conflict` | `device_limit_reached` (revoke a device first) or `conflict`: the public key is already registered (generate a new key pair), or the Idempotency-Key was used with a different body or its first request is still running. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get one of the caller's devices

`GET /api/v1/devices/{deviceID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getDevice` |

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The device.

```json
{
  "data": {
    "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "name": "Pixel 9",
    "platform": "android",
    "app_version": "1.4.2",
    "status": "active",
    "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
    "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
    "key_created_at": "2026-12-11T09:30:00Z",
    "last_seen_at": "2026-12-11T09:28:41Z",
    "revoked_at": null,
    "revoked_reason": "user",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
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
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Rename a device or update its reported app version

`PATCH /api/v1/devices/{deviceID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `updateDevice` |

`app_version: null` clears it. Revoked devices cannot be changed (`409`).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `deviceID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | no |  |
| `app_version` | string, nullable | no |  |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "Pixel 9",
  "app_version": "1.4.2"
}'
```

### Example response

`200 OK` (`application/json`): The device.

```json
{
  "data": {
    "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "name": "Pixel 9",
    "platform": "android",
    "app_version": "1.4.2",
    "status": "active",
    "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
    "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
    "key_created_at": "2026-12-11T09:30:00Z",
    "last_seen_at": "2026-12-11T09:28:41Z",
    "revoked_at": null,
    "revoked_reason": "user",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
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
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Revoke a device

`DELETE /api/v1/devices/{deviceID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `revokeDevice` |

Revokes the device and its key and queues removal of its VPN peers.
Revoking an already revoked device also returns `204`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Device revoked. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Replace the device's public key

`POST /api/v1/devices/{deviceID}/keys`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `rotateDeviceKey` |

The previous key is revoked and its peers are queued for removal. No
active subscription is required. Keys are never reused (`409`).
Accepts `Idempotency-Key`. Rate limit: 10 per hour per account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. 5xx responses are not stored, so retrying them is safe. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `deviceID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `public_key` | string | yes | The device's X25519 (WireGuard/AmneziaWG) **public** key: 32 bytes in standard base64 with padding, generated on the device. Low-order and non-canonical points are rejected, and a key can be registered only once. Never send the private key. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a/keys" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "public_key": "t2x9OKzjpoJ+n+tUtzK1d7dzXi1BBtnVV6gNDV5D9no="
}'
```

### Example response

`200 OK` (`application/json`): The device (replayed when the Idempotency-Key was seen before).

```json
{
  "data": {
    "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "name": "Pixel 9",
    "platform": "android",
    "app_version": "1.4.2",
    "status": "active",
    "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
    "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
    "key_created_at": "2026-12-11T09:30:00Z",
    "last_seen_at": "2026-12-11T09:28:41Z",
    "revoked_at": null,
    "revoked_reason": "user",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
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
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
