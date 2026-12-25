<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: devices, connections and sessions

Fleet-wide views of devices, VPN connections (peers) and sessions.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/devices/{deviceID}` | [Get a device](#get-a-device) |
| `GET` | `/api/v1/admin/devices/{deviceID}/connections` | [List a device's recent connects](#list-a-devices-recent-connects) |
| `POST` | `/api/v1/admin/devices/{deviceID}/revoke` | [Revoke a user's device](#revoke-a-users-device) |
| `GET` | `/api/v1/admin/peers` | [List VPN peers](#list-vpn-peers) |
| `GET` | `/api/v1/admin/peers/{peerID}` | [A VPN peer with its history](#a-vpn-peer-with-its-history) |
| `POST` | `/api/v1/admin/peers/{peerID}/revoke` | [Revoke a VPN peer](#revoke-a-vpn-peer) |
| `GET` | `/api/v1/admin/vpn-sessions` | [List VPN sessions](#list-vpn-sessions) |

## Get a device

`GET /api/v1/admin/devices/{deviceID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `devices:read` |
| Operation ID | `adminGetDevice` |

Permission: `devices:read`. When the owner holds a permission the
caller lacks, `last_ip`, `last_via_node`, `last_country`,
`last_city` and `last_location_at` are null (ADR-0049).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a" \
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
    "private_key_stored": false,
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
    "revoked_reason": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "revoked_by": null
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List a device's recent connects

`GET /api/v1/admin/devices/{deviceID}/connections`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `devices:read` |
| Operation ID | `adminListDeviceConnections` |

Permission: `devices:read`. A device's successful connects, newest
first, cursor-paginated, with the client address, the location
Cloudflare reported and the node that answered (ADR-0049). Kept
for `RETENTION_DEVICE_CONNECTIONS_DAYS`. Not available to
resellers. The device of an account that holds a permission the
caller lacks is not found (404), as for an unknown device; the
caller's own devices are listed.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no | Page size. |
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a/connections" \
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
      "city": "Singapore",
      "requested_region": "example requested region",
      "region_code": "sg",
      "scope": "session",
      "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
      "node_name": "Example"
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Revoke a user's device

`POST /api/v1/admin/devices/{deviceID}/revoke`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `devices:revoke` |
| Operation ID | `adminRevokeDevice` |

Permission: `devices:revoke`. Not allowed on your own devices or a more
privileged account's. Revoking an already revoked device returns it
unchanged. No request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `deviceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/devices/01933f9c-8cda-7f36-8a2d-55fefb8d778a/revoke" \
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
    "private_key_stored": false,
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
    "revoked_reason": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "revoked_by": null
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List VPN peers

`GET /api/v1/admin/peers`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `peers:read` |
| Operation ID | `adminListPeers` |

Permission: `peers:read`. Newest first, at most `limit` (default and maximum 500).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `user_id` | query | string (uuid) | no |  |
| `device_id` | query | string (uuid) | no |  |
| `node_id` | query | string (uuid) | no |  |
| `status` | query | enum: `all`, `live` | no |  |
| `scope` | query | enum: `session`, `fleet` | no | Only session peers or only fleet installations (ADR-0048); absent: both. |
| `limit` | query | integer | no |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/peers" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The peers.

```json
{
  "data": [
    {
      "id": "01938ba3-92e8-7ccb-86bf-53f658b9bc51",
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
      "device_key_id": "01937017-1195-73d7-8d9f-93f26e629017",
      "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
      "engine_id": "awg0",
      "scope": "session",
      "address": "10.64.0.2/32",
      "address_v6": "fd00:64::2/128",
      "status": "provisioning",
      "generation": 1,
      "applied_generation": 0,
      "revoke_reason": "disconnected",
      "last_error": null,
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z",
      "activated_at": "2026-12-11T09:30:00Z",
      "revoke_requested_at": "2026-12-11T09:30:00Z",
      "revoked_at": null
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## A VPN peer with its history

`GET /api/v1/admin/peers/{peerID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `peers:read` |
| Operation ID | `adminGetPeer` |

Permission: `peers:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `peerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/peers/01938ba3-92e8-7ccb-86bf-53f658b9bc51" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The peer and its events (oldest first, at most 200).

```json
{
  "data": {
    "id": "019362c7-4b73-783e-8020-287efdaff8eb",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "device_key_id": "01937017-1195-73d7-8d9f-93f26e629017",
    "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "engine_id": "awg0",
    "scope": "session",
    "address": "10.64.0.2/32",
    "address_v6": "fd00:64::2/128",
    "status": "provisioning",
    "generation": 1,
    "applied_generation": 0,
    "revoke_reason": "disconnected",
    "last_error": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "activated_at": "2026-12-11T09:30:00Z",
    "revoke_requested_at": "2026-12-11T09:30:00Z",
    "revoked_at": null,
    "events": [
      {
        "event": "requested",
        "from_status": null,
        "to_status": "provisioning",
        "generation": 1,
        "detail": null,
        "created_at": "2026-12-11T09:30:00Z"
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Revoke a VPN peer

`POST /api/v1/admin/peers/{peerID}/revoke`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `peers:revoke` |
| Operation ID | `adminRevokePeer` |

Permission: `peers:revoke`. Not allowed on your own peers or those of
a more privileged account. The peer is removed from its server
asynchronously. Revoking a peer that is not live returns it
unchanged. No request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `peerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/peers/01938ba3-92e8-7ccb-86bf-53f658b9bc51/revoke" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The peer.

```json
{
  "data": {
    "id": "01938ba3-92e8-7ccb-86bf-53f658b9bc51",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "device_key_id": "01937017-1195-73d7-8d9f-93f26e629017",
    "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "engine_id": "awg0",
    "scope": "session",
    "address": "10.64.0.2/32",
    "address_v6": "fd00:64::2/128",
    "status": "provisioning",
    "generation": 1,
    "applied_generation": 0,
    "revoke_reason": "disconnected",
    "last_error": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "activated_at": "2026-12-11T09:30:00Z",
    "revoke_requested_at": "2026-12-11T09:30:00Z",
    "revoked_at": null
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List VPN sessions

`GET /api/v1/admin/vpn-sessions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `peers:read` |
| Operation ID | `adminListVPNSessions` |

Permission: `peers:read`. Newest first, at most `limit` (default and maximum 200). The `email` filter also needs `users:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `user_id` | query | string (uuid) | no |  |
| `device_id` | query | string (uuid) | no |  |
| `node_id` | query | string (uuid) | no |  |
| `connection_id` | query | string (uuid) | no |  |
| `email` | query | string | no | Part of the account's e-mail address, case-insensitive. Needs `users:read` (403 without it). Card and deleted accounts never match. |
| `open` | query | boolean | no |  |
| `limit` | query | integer | no |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/vpn-sessions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The sessions.

```json
{
  "data": [
    {
      "id": "0193be3a-e42e-7d38-8496-230a93f1cf86",
      "connection_id": "01933069-a862-71c1-8d0d-82c8f4d43c79",
      "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
      "status": "connected",
      "started_at": "2026-12-11T09:30:00Z",
      "last_handshake_at": "2026-12-11T09:28:41Z",
      "ended_at": null,
      "end_reason": "timeout",
      "ip": "203.0.113.24",
      "country": "BD",
      "first_ip": "198.51.100.77",
      "first_country": "BD",
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
      "user_kind": "email",
      "user_email": "customer@example.com",
      "device_name": "Example"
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
