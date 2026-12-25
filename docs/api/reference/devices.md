<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Devices

The caller's devices and their keys. A device either brings its own
public key (its private key never reaches the Core) or sends none, and
the Core generates the pair and keeps the private key sealed so the
owner can read the configuration again (ADR-0034). A private key is
never accepted from a client.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/devices` | [List the caller's devices](#list-the-callers-devices) |
| `POST` | `/api/v1/devices` | [Register a device](#register-a-device) |
| `GET` | `/api/v1/devices/{deviceID}` | [Get one of the caller's devices](#get-one-of-the-callers-devices) |
| `PATCH` | `/api/v1/devices/{deviceID}` | [Rename a device or update its reported app version](#rename-a-device-or-update-its-reported-app-version) |
| `DELETE` | `/api/v1/devices/{deviceID}` | [Revoke a device](#revoke-a-device) |
| `POST` | `/api/v1/devices/{deviceID}/keys` | [Replace the device's key](#replace-the-devices-key) |
| `GET` | `/api/v1/devices/{deviceID}/connections` | [List the device's recent connects](#list-the-devices-recent-connects) |
| `GET` | `/api/v1/devices/{deviceID}/config` | [Get the device's complete configuration](#get-the-devices-complete-configuration) |
| `GET` | `/api/v1/devices/{deviceID}/network` | [Get the device's fleet network profile](#get-the-devices-fleet-network-profile) |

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

Registers a device in one of two ways (ADR-0034):

- **Without `public_key`:** the Core generates the key pair and keeps
  the private key encrypted, so the complete configuration (QR code,
  `.conf` file) can be shown again at any time with
  `GET /api/v1/devices/{deviceID}/config` (`private_key_stored: true`).
- **With `public_key`:** a key the device generated itself; its
  private key never reaches the Core.

A request containing a `private_key` field is rejected. Requires an active subscription
(`403 subscription_required`) and enforces its device limit
(`409 device_limit_reached`), also under concurrent requests. A public
key can be registered only once, ever (`409 conflict`). Accepts
`Idempotency-Key`. Rate limit: 10 per hour per account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |
| `platform` | enum: `android`, `ios`, `windows`, `macos`, `linux` | yes |  |
| `app_version` | string | no |  |
| `public_key` | string | no | The device's X25519 (WireGuard/AmneziaWG) **public** key: 32 bytes in standard base64 with padding, generated on the device. Low-order and non-canonical points are rejected, and a key can be registered only once. Never send the private key. Leave it out to have the Core generate the key pair (ADR-0034). |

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

## Replace the device's key

`POST /api/v1/devices/{deviceID}/keys`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `rotateDeviceKey` |

Replaces the device's key with `public_key`, or, without it, with a
key pair the Core generates and keeps (ADR-0034). The previous key is
revoked (a private key the Core held for it is erased) and its peers
are queued for removal, so the old configuration stops working; call
`POST /api/v1/vpn/connect` again for a new connection. No active
subscription is required. Keys are never reused (`409`). Accepts
`Idempotency-Key`. Rate limit: 10 per hour per account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `deviceID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `public_key` | string | no | The device's X25519 (WireGuard/AmneziaWG) **public** key: 32 bytes in standard base64 with padding, generated on the device. Low-order and non-canonical points are rejected, and a key can be registered only once. Never send the private key. Leave it out to have the Core generate the key pair (ADR-0034). |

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

## List the device's recent connects

`GET /api/v1/devices/{deviceID}/connections`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listDeviceConnections` |

The caller's own device's successful connects
(`POST /api/v1/vpn/connect`), newest first, cursor-paginated: when,
from which address and the location Cloudflare reported (ADR-0049).
Kept for `RETENTION_DEVICE_CONNECTIONS_DAYS` (180 by default).
A connect made through one of our nodes (with the VPN already on)
has `via_node: true` and no location. Another user's device is
`404`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no | Page size. |
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a/connections" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): One page of connects.

```json
{
  "data": [
    {
      "id": 1,
      "connected_at": "2026-12-11T09:30:00Z",
      "client_ip": "203.0.113.24",
      "via_node": false,
      "country": "BD",
      "city": "Dhaka",
      "requested_region": "example requested region",
      "region_code": "sg",
      "scope": "session"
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get the device's complete configuration

`GET /api/v1/devices/{deviceID}/config`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getDeviceConfig` |

The device's AmneziaWG / wg-quick configuration file **with its
private key**, ready to import into the official AmneziaWG app or
render as a QR code. Available at any time while the device has an
active connection and the Core holds its key (`private_key_stored`,
ADR-0034): `409 config_unavailable` when the device is not connected
(or its connection is still provisioning) or holds its own key
(create a new configuration with `POST /api/v1/devices/{deviceID}/keys`
without `public_key`). Another user's device is `404`. Every
response is audited (`devices.config_viewed`) and is never cached
(`Cache-Control: no-store`). The connection is the device's active
session connection or, without one, its most recently used active
fleet installation (ADR-0048): the file then names that fleet
server only.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a/config" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The complete configuration.

```json
{
  "data": {
    "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "connection_id": "01933069-a862-71c1-8d0d-82c8f4d43c79",
    "text": "[Interface]\nPrivateKey = <the device private key, base64>\nAddress = 10.8.0.2/32, fd86:ea04:1115::2/128\nDNS = 1.1.1.1, 1.0.0.1\nMTU = 1280\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 52\nS2 = 88\nH1 = 1418453081\nH2 = 2063118270\nH3 = 947662530\nH4 = 1730015821\n\n[Peer]\nPublicKey = gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=\nEndpoint = sg-1.vpn.example.net:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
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
| `409 Conflict` | `config_unavailable`: the device has no active connection, or holds its own private key. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get the device's fleet network profile

`GET /api/v1/devices/{deviceID}/network`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getDeviceNetwork` |

The device's network profile for local switching (ADR-0048 Phase 3):
its fleet address, DNS, MTU and keepalive, and every fleet server
the device is installed on and may use now, so that the app switches
servers by reconfiguring its tunnel without asking the Core. **No
private key** and no server identifiers: the app adds the device's
own key, as for a connection.

Only the device's owner gets a profile, and only while the device
may use the fleet: the deployment's `VPN_FLEET_MODE` includes the
account (`all`, or `staff` for an account that holds a permission),
the account, its subscription and the device are active, the
plan's data allowance is not used up, and the device has a key.
Anything else, including another account's device and a device
that holds no fleet address yet, is `404 not_found` with the same
body: the answer does not tell whether the device exists or why it
has no profile. Staff cannot read customers' profiles. An app that
gets `404` falls back to `POST /api/v1/vpn/connect`.

A profile request only reads. A device gets its fleet address from
its first connect through the fleet (`POST /api/v1/vpn/connect`,
scope absent or `fleet`), which also queues its installation on
every fleet server; until then, and after an address unused for 30
days was marked for reclaim, the profile is `404` and the next
connect gives the address back. Right after that connect `servers`
holds at most the connected server; the others follow once they
have applied the installation (usually seconds). A server is listed when
it is enabled (not in maintenance), healthy, serves the plan's tier
and allowed regions, and has applied the device's installation.
`servers` is sorted by region, country, city and endpoint.

**Versioning:** the response carries a strong `ETag` that changes
with any field of the profile, including `expires_at` (a renewal).
Send it back in `If-None-Match`: an unchanged profile is `304` with
no body (weak comparison, so a `W/` tag added by an intermediary
also matches; `*` matches any profile). The answer is
`Cache-Control: private, no-store` with `Vary: Authorization`: no
HTTP cache, shared or private, keeps it. The app stores the profile
itself and sends `If-None-Match` explicitly. A `304` costs the
server as much as a `200` (the profile is rebuilt to compare tags);
it saves the transfer.

**Rate limits:** 120 requests per hour per device and 600 per hour
per account, counted before anything else (a `304` and a `404`
count too). `429` with `Retry-After` when exceeded, `503
service_unavailable` when the limiter cannot decide.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `If-None-Match` | header | string | no | The `ETag` of the profile the app holds; a list of tags or `*` is accepted. |
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a/network" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The profile.

```json
{
  "data": {
    "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "address": "10.200.0.2/32",
    "address_v6": "fd00:64::2/128",
    "dns": [
      "1.1.1.1",
      "1.0.0.1"
    ],
    "mtu": 1280,
    "persistent_keepalive": 25,
    "allowed_ips": [
      "0.0.0.0/0",
      "::/0"
    ],
    "expires_at": "2027-01-10T09:30:00Z",
    "servers": [
      {
        "region_code": "sg",
        "country_code": "SG",
        "city": "Singapore",
        "endpoint": "sg-1.vpn.example.net:51820",
        "server_public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
        "obfuscation": [
          {
            "key": "Jc",
            "value": "4"
          }
        ]
      }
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
| `304 ` | The profile has not changed since the tag in `If-None-Match`; no body. |
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `404 Not Found` | `not_found`, the same body in every case: no such device, another account's device, or the device has no fleet profile now (fleet mode off or excluding the account, an inactive account, subscription, device or key, the data allowance used up, or no fleet address yet: connect first). |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
