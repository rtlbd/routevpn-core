<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# VPN

Connecting devices to VPN servers: the server list, connections with
their client configuration (never a private key), and sessions from
server telemetry.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/vpn/servers` | [Regions with an available server](#regions-with-an-available-server) |
| `POST` | `/api/v1/vpn/connect` | [Connect a device](#connect-a-device) |
| `POST` | `/api/v1/vpn/disconnect` | [Disconnect a device](#disconnect-a-device) |
| `GET` | `/api/v1/vpn/connections` | [The caller's connections](#the-callers-connections) |
| `GET` | `/api/v1/vpn/connections/{connectionID}` | [One connection with its configuration](#one-connection-with-its-configuration) |
| `GET` | `/api/v1/vpn/sessions` | [The caller's recent VPN sessions](#the-callers-recent-vpn-sessions) |

## Regions with an available server

`GET /api/v1/vpn/servers`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listVPNServers` |

Regions that currently have at least one eligible server (enrolled,
enabled, healthy, connected, below capacity). No addresses or node
identities are returned. `allowed` tells whether the caller's active
subscription includes the region (false without a subscription).
When the fleet mode includes the caller and the caller has an
active subscription, the list also includes the regions of the
fleet servers that a connect could use for the caller (enabled,
healthy, in sync, serving the plan's tier). There is one entry per
region, with the cities of both kinds of server. `allowed` is
computed the same way for these regions, and `load` counts only
non-fleet capacity (`low` for a region served only by fleet
servers).

### Example request

```bash
curl -sS -X GET "$API/api/v1/vpn/servers" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The regions, sorted by code.

```json
{
  "data": [
    {
      "region_code": "sg",
      "country_code": "SG",
      "cities": [
        "Singapore"
      ],
      "load": "low",
      "allowed": false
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

## Connect a device

`POST /api/v1/vpn/connect`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `vpnConnect` |

Returns the device's connection, creating one if it has none: the
Core chooses a server (sticky to the device's previous one when it is
still eligible), allocates a tunnel address and provisions the peer
on the server asynchronously. The response is `201` with status
`provisioning` for a new connection and `200` for an existing one;
poll `GET /api/v1/vpn/connections/{connectionID}` until it is
`active` to get the configuration. Requesting another region, or
connecting after a key rotation, moves the device (the old connection
is revoked). Requires an active subscription and an active device.
Accepts `Idempotency-Key`. Rate limits: 60 per hour per device, at
most 240 per hour per account.

Fleet (ADR-0048 Phase 3): when `VPN_FLEET_MODE` includes the account
and a usable fleet server exists, the connection is the device's
fleet installation on a server in the requested region (an existing
one is `200`, a new one `201`); the device's session connection, if
any, is left in place and is not revoked. `scope` selects the kind
explicitly. The response has the same shape either way. The first
fleet connect of a device allocates its fleet address (reusing one
the account's own devices released less than 24 hours ago when
possible); an account holds at most as many live fleet addresses as
its plan's device limit (or the deployment's
`VPN_FLEET_ADDRESSES_PER_USER`), and a device beyond that takes a
session connection.

Auto (`region_code` absent, empty or `auto`): depending on the
deployment's placement mode (ADR-0040), the Core may use the
approximate location of the caller's IP address, from Cloudflare,
to prefer a nearby region and, within it, a healthy and lightly
loaded server. The location is used for this choice only and is not
stored. A connect in that mode may also move a device whose server
has become clearly worse (overloaded, failing its checks, or much
farther than the best region): the response is then `201` with the
new connection, and the old one is revoked.

Country (`country_code`, instead of `region_code`): any server in
that country, chosen as for auto (nearby and lightly loaded in the
location-aware modes, else the least loaded), so an app can offer
"the fastest server in Bangladesh". A live connection in the country
is kept while its server is still eligible. When the plan restricts
regions and none of them has a server in the country, the answer is
`403 forbidden`, as for a region outside the plan; a country without any server answers
`503 no_server_available`. Apps send `country_code` only when
`GET /api/v1/app/config` reports `features.country_connect`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `device_id` | string (uuid) | yes |  |
| `region_code` | string | no | Optional region (lower-cased). Must be included in the plan when the plan restricts regions. Absent, empty or `auto` (any case) means auto: the Core chooses the server. |
| `country_code` | string | no | Optional ISO 3166-1 alpha-2 country (upper-cased): any server in it, chosen as for auto. Not together with a `region_code` other than empty or `auto` (`422`). Empty means none. |
| `scope` | enum: `session`, `fleet` | no | Optional kind of connection (ADR-0048). Absent: the connection comes from the fleet when the deployment's `VPN_FLEET_MODE` includes the account and a usable fleet server exists (in the requested region, if any), else a session connection as before. `session`: always a session connection (the fleet is not used). `fleet`: only a fleet installation; `503 no_server_available` when the fleet cannot serve the request now (no usable fleet server, the address pool is exhausted, the account holds its maximum of fleet addresses, or the mode does not include the account). |

### Example request

```bash
curl -sS -X POST "$API/api/v1/vpn/connect" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
  "region_code": "sg",
  "country_code": "SG",
  "scope": "session"
}'
```

### Example response

`200 OK` (`application/json`): The device's existing connection (or a replay of an earlier request with the same Idempotency-Key).

```json
{
  "data": {
    "id": "0193bc9d-5a83-752e-8117-7d29dbd41837",
    "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "status": "provisioning",
    "address": "10.64.0.2/32",
    "address_v6": "fd00:64::2/128",
    "server": {
      "region_code": "sg",
      "country_code": "SG",
      "city": "Singapore"
    },
    "created_at": "2026-12-11T09:30:00Z",
    "activated_at": "2026-12-11T09:30:00Z",
    "revoked_at": null,
    "config": {
      "address": "10.8.0.2/32, fd86:ea04:1115::2/128",
      "dns": [
        "1.1.1.1",
        "1.0.0.1"
      ],
      "mtu": 1280,
      "obfuscation": [
        {
          "key": "Jc",
          "value": "4"
        },
        {
          "key": "Jmin",
          "value": "40"
        },
        {
          "key": "Jmax",
          "value": "70"
        },
        {
          "key": "S1",
          "value": "52"
        },
        {
          "key": "S2",
          "value": "88"
        },
        {
          "key": "H1",
          "value": "1418453081"
        },
        {
          "key": "H2",
          "value": "2063118270"
        },
        {
          "key": "H3",
          "value": "947662530"
        },
        {
          "key": "H4",
          "value": "1730015821"
        }
      ],
      "server_public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
      "endpoint": "sg-1.vpn.example.net:51820",
      "allowed_ips": [
        "0.0.0.0/0",
        "::/0"
      ],
      "persistent_keepalive": 25,
      "text": "[Interface]\nAddress = 10.8.0.2/32, fd86:ea04:1115::2/128\nDNS = 1.1.1.1, 1.0.0.1\nMTU = 1280\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 52\nS2 = 88\nH1 = 1418453081\nH2 = 2063118270\nH3 = 947662530\nH4 = 1730015821\n\n[Peer]\nPublicKey = gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=\nEndpoint = sg-1.vpn.example.net:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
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

`201 Created` (`application/json`): A new connection was created (status provisioning).

```json
{
  "data": {
    "id": "0193bc9d-5a83-752e-8117-7d29dbd41837",
    "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "status": "provisioning",
    "address": "10.64.0.2/32",
    "address_v6": "fd00:64::2/128",
    "server": {
      "region_code": "sg",
      "country_code": "SG",
      "city": "Singapore"
    },
    "created_at": "2026-12-11T09:30:00Z",
    "activated_at": "2026-12-11T09:30:00Z",
    "revoked_at": null,
    "config": {
      "address": "10.8.0.2/32, fd86:ea04:1115::2/128",
      "dns": [
        "1.1.1.1",
        "1.0.0.1"
      ],
      "mtu": 1280,
      "obfuscation": [
        {
          "key": "Jc",
          "value": "4"
        },
        {
          "key": "Jmin",
          "value": "40"
        },
        {
          "key": "Jmax",
          "value": "70"
        },
        {
          "key": "S1",
          "value": "52"
        },
        {
          "key": "S2",
          "value": "88"
        },
        {
          "key": "H1",
          "value": "1418453081"
        },
        {
          "key": "H2",
          "value": "2063118270"
        },
        {
          "key": "H3",
          "value": "947662530"
        },
        {
          "key": "H4",
          "value": "1730015821"
        }
      ],
      "server_public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
      "endpoint": "sg-1.vpn.example.net:51820",
      "allowed_ips": [
        "0.0.0.0/0",
        "::/0"
      ],
      "persistent_keepalive": 25,
      "text": "[Interface]\nAddress = 10.8.0.2/32, fd86:ea04:1115::2/128\nDNS = 1.1.1.1, 1.0.0.1\nMTU = 1280\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 52\nS2 = 88\nH1 = 1418453081\nH2 = 2063118270\nH3 = 947662530\nH4 = 1730015821\n\n[Peer]\nPublicKey = gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=\nEndpoint = sg-1.vpn.example.net:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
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
| `403 Forbidden` | `subscription_required` (no active subscription), `account_suspended` (account not active) or `forbidden` (region not in the plan). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | No eligible server for the request right now, or the connection's server is not ready (`no_server_available`); retry after `Retry-After`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Disconnect a device

`POST /api/v1/vpn/disconnect`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `vpnDisconnect` |

Ends the device's use of its connection without removing the peer
from its server: every peer change on a 3x-ui inbound interrupts all
of its clients for about 15 s, so the next connect returns the same
connection. Connections unused (no connect, no handshake) for
VPN_PEER_IDLE_TTL (default 24 h) are revoked with reason `idle`.
Revoking the device removes its connection at once. Disconnecting a
device without a connection succeeds.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `device_id` | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/vpn/disconnect" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a"
}'
```

### Example response

`204 No Content`: Disconnected (or nothing to disconnect). No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `404 Not Found` | Resource or route not found. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The caller's connections

`GET /api/v1/vpn/connections`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listVPNConnections` |

Live connections (provisioning, active, revoking) by default;
`status=all` includes ended ones. Newest first, at most 100. Without
configuration. A device's session connections are listed as they
are; of its fleet installations (ADR-0048), only the most recently
used one per device is listed, not one per fleet server.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `status` | query | enum: `live`, `all` | no |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/vpn/connections" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The connections.

```json
{
  "data": [
    {
      "id": "0193bc9d-5a83-752e-8117-7d29dbd41837",
      "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
      "status": "provisioning",
      "address": "10.64.0.2/32",
      "address_v6": "fd00:64::2/128",
      "server": {
        "region_code": "sg",
        "country_code": "SG",
        "city": "Singapore"
      },
      "created_at": "2026-12-11T09:30:00Z",
      "activated_at": "2026-12-11T09:30:00Z",
      "revoked_at": null,
      "config": {
        "address": "10.8.0.2/32, fd86:ea04:1115::2/128",
        "dns": [
          "1.1.1.1",
          "1.0.0.1"
        ],
        "mtu": 1280,
        "obfuscation": [
          {
            "key": "Jc",
            "value": "4"
          },
          {
            "key": "Jmin",
            "value": "40"
          },
          {
            "key": "Jmax",
            "value": "70"
          },
          {
            "key": "S1",
            "value": "52"
          },
          {
            "key": "S2",
            "value": "88"
          },
          {
            "key": "H1",
            "value": "1418453081"
          },
          {
            "key": "H2",
            "value": "2063118270"
          },
          {
            "key": "H3",
            "value": "947662530"
          },
          {
            "key": "H4",
            "value": "1730015821"
          }
        ],
        "server_public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
        "endpoint": "sg-1.vpn.example.net:51820",
        "allowed_ips": [
          "0.0.0.0/0",
          "::/0"
        ],
        "persistent_keepalive": 25,
        "text": "[Interface]\nAddress = 10.8.0.2/32, fd86:ea04:1115::2/128\nDNS = 1.1.1.1, 1.0.0.1\nMTU = 1280\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 52\nS2 = 88\nH1 = 1418453081\nH2 = 2063118270\nH3 = 947662530\nH4 = 1730015821\n\n[Peer]\nPublicKey = gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=\nEndpoint = sg-1.vpn.example.net:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
      }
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

## One connection with its configuration

`GET /api/v1/vpn/connections/{connectionID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getVPNConnection` |

`config` is present only while the connection is `active`. It never
contains a private key: the app inserts the device's own key.
Another account's connection is `404`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `connectionID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/vpn/connections/01933069-a862-71c1-8d0d-82c8f4d43c79" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The connection.

```json
{
  "data": {
    "id": "0193bc9d-5a83-752e-8117-7d29dbd41837",
    "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
    "status": "provisioning",
    "address": "10.64.0.2/32",
    "address_v6": "fd00:64::2/128",
    "server": {
      "region_code": "sg",
      "country_code": "SG",
      "city": "Singapore"
    },
    "created_at": "2026-12-11T09:30:00Z",
    "activated_at": "2026-12-11T09:30:00Z",
    "revoked_at": null,
    "config": {
      "address": "10.8.0.2/32, fd86:ea04:1115::2/128",
      "dns": [
        "1.1.1.1",
        "1.0.0.1"
      ],
      "mtu": 1280,
      "obfuscation": [
        {
          "key": "Jc",
          "value": "4"
        },
        {
          "key": "Jmin",
          "value": "40"
        },
        {
          "key": "Jmax",
          "value": "70"
        },
        {
          "key": "S1",
          "value": "52"
        },
        {
          "key": "S2",
          "value": "88"
        },
        {
          "key": "H1",
          "value": "1418453081"
        },
        {
          "key": "H2",
          "value": "2063118270"
        },
        {
          "key": "H3",
          "value": "947662530"
        },
        {
          "key": "H4",
          "value": "1730015821"
        }
      ],
      "server_public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
      "endpoint": "sg-1.vpn.example.net:51820",
      "allowed_ips": [
        "0.0.0.0/0",
        "::/0"
      ],
      "persistent_keepalive": 25,
      "text": "[Interface]\nAddress = 10.8.0.2/32, fd86:ea04:1115::2/128\nDNS = 1.1.1.1, 1.0.0.1\nMTU = 1280\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 52\nS2 = 88\nH1 = 1418453081\nH2 = 2063118270\nH3 = 947662530\nH4 = 1730015821\n\n[Peer]\nPublicKey = gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=\nEndpoint = sg-1.vpn.example.net:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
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
| `404 Not Found` | Resource or route not found. |
| `503 Service Unavailable` | No eligible server for the request right now, or the connection's server is not ready (`no_server_available`); retry after `Retry-After`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The caller's recent VPN sessions

`GET /api/v1/vpn/sessions`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listVPNSessions` |

Sessions come from server handshake telemetry, never from client reports. Newest first, at most 50.

### Example request

```bash
curl -sS -X GET "$API/api/v1/vpn/sessions" \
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
      "first_country": "BD"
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
