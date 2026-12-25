<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: nodes

The node fleet: adding, enrolling, engines and address pools, the VPN engine settings every managed engine runs, state changes, certificates, heartbeats, probes and decommissioning.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/nodes` | [List VPN nodes](#list-vpn-nodes) |
| `POST` | `/api/v1/admin/nodes` | [Add a VPN node](#add-a-vpn-node) |
| `GET` | `/api/v1/admin/nodes/{nodeID}` | [Get a VPN node](#get-a-vpn-node) |
| `PATCH` | `/api/v1/admin/nodes/{nodeID}` | [Edit a VPN node](#edit-a-vpn-node) |
| `DELETE` | `/api/v1/admin/nodes/{nodeID}` | [Delete a node no customer used](#delete-a-node-no-customer-used) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/enable` | [Enable a node](#enable-a-node) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/disable` | [Disable a node](#disable-a-node) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/maintenance` | [Put a node into maintenance](#put-a-node-into-maintenance) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/drain` | [Drain a node](#drain-a-node) |
| `PUT` | `/api/v1/admin/nodes/{nodeID}/fleet` | [Opt a node into the fleet or out of it](#opt-a-node-into-the-fleet-or-out-of-it) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/decommission` | [Decommission a node](#decommission-a-node) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/enrolment-token` | [Issue a node enrolment token](#issue-a-node-enrolment-token) |
| `POST` | `/api/v1/admin/nodes/setup` | [Create a node for the one-command setup](#create-a-node-for-the-one-command-setup) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/setup-command` | [Issue a new setup command for a node](#issue-a-new-setup-command-for-a-node) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/probe` | [Test a real connection through a node](#test-a-real-connection-through-a-node) |
| `GET` | `/api/v1/admin/nodes/{nodeID}/certificates` | [List a node's certificates](#list-a-nodes-certificates) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/certificates/{certificateID}/revoke` | [Revoke a node certificate](#revoke-a-node-certificate) |
| `GET` | `/api/v1/admin/nodes/{nodeID}/heartbeats` | [Recent heartbeats of a node](#recent-heartbeats-of-a-node) |
| `GET` | `/api/v1/admin/nodes/{nodeID}/metrics` | [A node's heartbeats over time](#a-nodes-heartbeats-over-time) |
| `GET` | `/api/v1/admin/nodes/{nodeID}/ip-pool` | [A node's tunnel address pool](#a-nodes-tunnel-address-pool) |
| `PUT` | `/api/v1/admin/nodes/{nodeID}/ip-pool` | [Set a node's tunnel address pool](#set-a-nodes-tunnel-address-pool) |
| `GET` | `/api/v1/admin/nodes/{nodeID}/ip-pools` | [All tunnel address pools of a node](#all-tunnel-address-pools-of-a-node) |
| `PUT` | `/api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | [Set an engine's tunnel address pool](#set-an-engines-tunnel-address-pool) |
| `DELETE` | `/api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | [Remove an engine's tunnel address pool](#remove-an-engines-tunnel-address-pool) |
| `POST` | `/api/v1/admin/nodes/{nodeID}/reconcile` | [Reconcile a node now](#reconcile-a-node-now) |
| `GET` | `/api/v1/admin/vpn/settings` | [VPN engine settings and the sync state of every engine](#vpn-engine-settings-and-the-sync-state-of-every-engine) |
| `PUT` | `/api/v1/admin/vpn/settings` | [Save the VPN engine settings](#save-the-vpn-engine-settings) |
| `POST` | `/api/v1/admin/vpn/settings/preview` | [What saving these VPN engine settings would affect](#what-saving-these-vpn-engine-settings-would-affect) |
| `GET` | `/api/v1/admin/vpn/fleet` | [The fleet's address pools and installations](#the-fleets-address-pools-and-installations) |

## List VPN nodes

`GET /api/v1/admin/nodes`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminListNodes` |

Permission: `nodes:read`. Ordered by name, at most 1000 (fleets are
small; not paginated). Each node includes its live health and most
recent heartbeat. Decommissioned nodes are left out unless
`include_decommissioned=true`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `admin_state` | query | enum: `enabled`, `disabled`, `maintenance`, `draining` | no |  |
| `include_decommissioned` | query | boolean | no | Also list decommissioned nodes. |
| `health` | query | enum: `unknown`, `healthy`, `unhealthy` | no |  |
| `region_code` | query | string | no | Lower-cased before matching. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/nodes" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The nodes.

```json
{
  "data": [
    {
      "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
      "name": "sg-1",
      "country_code": "SG",
      "city": "Singapore",
      "region_code": "sg",
      "public_host": "sg1.vpn.example.net",
      "vpn_port": 51820,
      "max_peers": 250,
      "bandwidth_mbps": 1000,
      "enrolment_status": "pending",
      "enrolled_at": "2026-12-11T09:30:00Z",
      "admin_state": "enabled",
      "admin_state_reason": null,
      "admin_state_changed_at": "2026-12-11T09:30:00Z",
      "health": "unknown",
      "health_reason": "heartbeat_missed",
      "health_changed_at": "2026-12-11T09:30:00Z",
      "consecutive_ok_heartbeats": 0,
      "last_heartbeat_at": "2026-12-11T09:28:41Z",
      "agent_version": "0.9.3",
      "capabilities": [
        "engines.v1"
      ],
      "latest_heartbeat": {
        "received_at": "2026-12-11T09:30:00Z",
        "engine_status": "ok",
        "engine_message": null,
        "cpu_percent": 0,
        "memory_used_bytes": 10737418240,
        "memory_total_bytes": 10737418240,
        "rx_bytes_per_second": 0,
        "tx_bytes_per_second": 0,
        "active_peers": 0,
        "uptime_seconds": 60,
        "host": {
          "load_1m": 0,
          "load_5m": 0,
          "load_15m": 0,
          "swap_used_bytes": 10737418240,
          "swap_total_bytes": 10737418240,
          "disk_used_bytes": 10737418240,
          "disk_total_bytes": 10737418240
        },
        "round_trip_ms": 0
      },
      "system": {
        "os_name": "Ubuntu 24.04.3 LTS",
        "kernel_release": "6.8.0-79-generic",
        "architecture": "x86_64",
        "cpu_model": "AMD EPYC 7543 32-Core Processor",
        "cpu_cores": 1,
        "panel_version": "3.12.0",
        "xray_version": "25.9.11",
        "engine_backend": "awg",
        "awg_version": "3.1.20261116"
      },
      "sync": {
        "state": "in_sync",
        "desired_revision": 1042,
        "durable_revision": 1040,
        "behind": 2,
        "last_ack_at": "2026-12-11T09:28:41Z",
        "last_full_at": "2026-12-11T09:28:41Z",
        "last_full_reason": "cursor_unknown",
        "oldest_unstored_seconds": 1.5,
        "failed_peers": 0
      },
      "tiers": [
        "standard"
      ],
      "latitude": 1.3521,
      "longitude": 103.8198,
      "engine": {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      },
      "engines": [
        {
          "engine_id": "awg0",
          "kind": "amneziawg",
          "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
          "listen_port": 51820,
          "ipv4_subnet": "10.64.0.0/24",
          "ipv6_subnet": "fd00:64::/64",
          "params": [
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
          "reported_at": "2026-12-11T09:30:00Z",
          "withdrawn_at": "2026-12-11T09:30:00Z"
        }
      ],
      "auto_enable": false,
      "setup_kind": "standard",
      "probe": {
        "requested_at": "2026-12-11T09:30:00Z",
        "next_at": "2027-01-10T09:30:00Z",
        "consecutive_failures": 0,
        "last": {
          "at": "2026-12-11T09:30:00Z",
          "ok": false,
          "stage": "prepare",
          "error": null,
          "duration_ms": 0
        },
        "failing": false,
        "peer_installed": false
      },
      "decommissioned_at": null,
      "decommissioned_by": null,
      "decommission_reason": null,
      "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z",
      "fleet_enabled": false,
      "fleet": {
        "eligible": false,
        "reason": "not_enrolled",
        "installations": 0,
        "provisioning": 0,
        "revoking": 0,
        "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Add a VPN node

`POST /api/v1/admin/nodes`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminCreateNode` |

Permission: `nodes:write`. Accepts `Idempotency-Key`. The node starts
`pending` enrolment and administratively `disabled`; issue an
enrolment token next, and enable it once it has enrolled.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes | Unique among the nodes that are not decommissioned (a new node may reuse a decommissioned node's name; 409 `conflict` otherwise); trimmed and lower-cased before validation. |
| `country_code` | string | yes | ISO 3166-1 alpha-2 format (only the format is checked); upper-cased. |
| `city` | string | yes |  |
| `region_code` | string | yes | Region code such as sg or us-east; lower-cased. |
| `public_host` | string | yes | DNS name or IP address clients connect to. |
| `vpn_port` | integer | yes |  |
| `max_peers` | integer | yes | Shared by all of the node's engines. |
| `bandwidth_mbps` | integer | yes |  |
| `tiers` | array of string | no | Plan tiers the node serves (default `["standard"]`): a subscription is placed only on nodes that serve its tier. Lower-cased, de-duplicated and sorted. |
| `latitude` | number, nullable | no | The node's position in degrees (WGS 84; a city's position is accurate enough), given together with `longitude`: both numbers, or both `null` to remove the position. Auto placement estimates the distance from the customer with it (ADR-0040); without one it uses the centroid of the node's country. Optional. |
| `longitude` | number, nullable | no | The node's position in degrees, given together with `latitude` (see there). |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "sg-1",
  "country_code": "SG",
  "city": "Singapore",
  "region_code": "sg",
  "public_host": "sg1.vpn.example.net",
  "vpn_port": 51820,
  "max_peers": 250,
  "bandwidth_mbps": 1000,
  "tiers": [
    "standard"
  ],
  "latitude": 1.3521,
  "longitude": 103.8198
}'
```

### Example response

`201 Created` (`application/json`): Node created.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get a VPN node

`GET /api/v1/admin/nodes/{nodeID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminGetNode` |

Permission: `nodes:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Edit a VPN node

`PATCH /api/v1/admin/nodes/{nodeID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminUpdateNode` |

Permission: `nodes:write`. Only the fields sent change; at least one is required.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | no | Unique among the nodes that are not decommissioned (a new node may reuse a decommissioned node's name; 409 `conflict` otherwise); trimmed and lower-cased before validation. |
| `country_code` | string | no | ISO 3166-1 alpha-2 format (only the format is checked); upper-cased. |
| `city` | string | no |  |
| `region_code` | string | no | Region code such as sg or us-east; lower-cased. |
| `public_host` | string | no | DNS name or IP address clients connect to. |
| `vpn_port` | integer | no |  |
| `max_peers` | integer | no | Shared by all of the node's engines. |
| `bandwidth_mbps` | integer | no |  |
| `tiers` | array of string | no | Plan tiers the node serves (default `["standard"]`): a subscription is placed only on nodes that serve its tier. Lower-cased, de-duplicated and sorted. |
| `latitude` | number, nullable | no | The node's position in degrees (WGS 84; a city's position is accurate enough), given together with `longitude`: both numbers, or both `null` to remove the position. Auto placement estimates the distance from the customer with it (ADR-0040); without one it uses the centroid of the node's country. Optional. |
| `longitude` | number, nullable | no | The node's position in degrees, given together with `latitude` (see there). |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "sg-1",
  "country_code": "SG",
  "city": "Singapore",
  "region_code": "sg",
  "public_host": "sg1.vpn.example.net",
  "vpn_port": 51820,
  "max_peers": 250,
  "bandwidth_mbps": 1000,
  "tiers": [
    "standard"
  ],
  "latitude": 1.3521,
  "longitude": 103.8198
}'
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Delete a node no customer used

`DELETE /api/v1/admin/nodes/{nodeID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminDeleteNode` |

Permission: `nodes:write`; the service also requires `nodes:enrol`
(`403 forbidden` otherwise), as for decommissioning.
Removes a node that never had a customer, such as a test node or a
setup that was abandoned. Other nodes are decommissioned instead and
kept for history. The node must:

- never have completed enrolment, or be decommissioned (an enrolled
  node is decommissioned first, so its certificates are revoked);
  otherwise `409 conflict`;
- never have had a connection (peer), a session or a usage record;
  otherwise `409 conflict`.

Its status, heartbeats, enrolment tokens, certificates, engines, IP
pools and undelivered commands are deleted with it. The audit log
keeps the entry `admin.node_deleted` (name, host, region) and the
node's earlier entries. Deleting the server's software is up to the
operator.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Node deleted. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Enable a node

`POST /api/v1/admin/nodes/{nodeID}/enable`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminEnableNode` |

Permission: `nodes:write`. Sets the administrative state to `enabled`. Only an enrolled node can be enabled (`409 conflict` otherwise).
Setting the current state again changes nothing. The body is optional.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/enable" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Disable a node

`POST /api/v1/admin/nodes/{nodeID}/disable`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminDisableNode` |

Permission: `nodes:write`. Sets the administrative state to `disabled`.
Setting the current state again changes nothing. The body is optional.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/disable" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Put a node into maintenance

`POST /api/v1/admin/nodes/{nodeID}/maintenance`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminNodeMaintenance` |

Permission: `nodes:write`. Sets the administrative state to `maintenance`.
Setting the current state again changes nothing. The body is optional.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/maintenance" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Drain a node

`POST /api/v1/admin/nodes/{nodeID}/drain`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminDrainNode` |

Permission: `nodes:write`. Sets the administrative state to `draining`. Existing peers stay until they are moved (Phase 5).
Setting the current state again changes nothing. The body is optional.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/drain" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Opt a node into the fleet or out of it

`PUT /api/v1/admin/nodes/{nodeID}/fleet`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminSetNodeFleet` |

Permission: `nodes:write`. Sets the node's `fleet_enabled` (ADR-0048
Phase 3). A node gets fleet installations only while an operator
has opted it in and it is otherwise eligible (an enrolled, enabled
or maintenance `awg` node in revision sync that reports
`fleet_address.v1` on its single `default` engine, see
`fleet.reason`); its Agent cannot opt it in. Turning it off makes
the worker revoke the node's fleet installations (`node_drained`, at
most 4,096 per minute), as disabling or draining the node does.
Setting the current value again changes nothing, except on a node
created by the one-command setup as a fleet node (`setup_kind`
`fleet`) that is still waiting for its automatic enable: there
any call also cancels the pending automatic enable (and so the
automatic opt-in), and the audit entry records
`auto_enable_cancelled`. Audited as `admin.node_fleet_changed`. A
decommissioned node is `409 conflict`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `enabled` | boolean | yes | `true` opts the node into the fleet, `false` out of it. |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/fleet" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "enabled": true
}'
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Decommission a node

`POST /api/v1/admin/nodes/{nodeID}/decommission`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminDecommissionNode` |

Permission: `nodes:write`; the service also requires `nodes:enrol`
(`403 forbidden` otherwise), because the node's credentials are revoked.
Retires a node that will not come back. The node is kept for history
(connections, sessions, usage and the audit log refer to it) but is
disabled for good, never scheduled, and left out of the default node
list. In one transaction:

- every live connection (peer) of the node is marked `revoked` by the
  Core, because the node's Agent can no longer confirm the removal;
  connections that were still `provisioning` or `active` get
  `revoke_reason: node_decommissioned`. Their devices get a connection
  on another node on their next connect, as after any revocation;
- the node's active certificates are revoked (`revoked_reason:
  decommissioned`) and its unused enrolment token is invalidated, so
  the node gateway refuses the Agent;
- the change is audited (`admin.node_decommissioned`).

The node must not be `enabled` (`409 conflict`): disable it, or put it
into maintenance or draining, first. `reason` is required. The Core
does not remove the peers from the server itself: shut the server
down or uninstall 3x-ui. Decommissioning a decommissioned node changes
nothing and returns it (200). A decommissioned node can no longer be
edited, enabled, enrolled or probed (`409 conflict`). Not idempotent
through `Idempotency-Key` (it is naturally idempotent).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes | Why the node is retired (shown to administrators and audited). |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/decommission" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The node.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Issue a node enrolment token

`POST /api/v1/admin/nodes/{nodeID}/enrolment-token`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:enrol` |
| Operation ID | `adminIssueNodeEnrolmentToken` |

Permission: `nodes:enrol`. Returns a single-use token, valid for one
hour, that the RouteVPN Agent exchanges for its first client
certificate (`RegisterNode`). The token is shown only in this response
and stored only as a SHA-256 hash. Issuing a new token invalidates the
node's previous unused token. For an enrolled node this allows
re-enrolment: the node's existing certificates are revoked when the new
enrolment completes. A node set up as `fleet` (`setup_kind`) that
still waits for its automatic enable also needs `nodes:write`, as
its setup did: its next successful probe opts it into the fleet.
Does not accept `Idempotency-Key` (the response holds a secret). No
request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/enrolment-token" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`201 Created` (`application/json`): Token issued.

```json
{
  "data": {
    "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "token": "rvn_enrol_Vq3Lm8Tz1Rk6Wp0Yx4Nb7Hc2Fd9Js5Ga3Ue8Ko1Ih6Q",
    "expires_at": "2027-01-10T09:30:00Z"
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

## Create a node for the one-command setup

`POST /api/v1/admin/nodes/setup`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:enrol` |
| Operation ID | `adminSetupNode` |

Permissions: `nodes:enrol` and `nodes:write` (ADR-0030). Creates the node
(pending enrolment, disabled), chooses a /16 IPv4 pool for its `default`
engine inside `NODE_SETUP_POOL_SUPERNET` (one no other node uses, while there
is one), issues an enrolment token, and returns the command to run on the
server. The command installs 3x-ui and the Agent, creates the AmneziaWG
inbound with the pool's subnet, opens the port, and enrols the node. With
`auto_enable` (the default) the worker then probes the node with a real
connection and enables it when the probe succeeds.

With `kind: fleet` (ADR-0048 decision 55) the Core chooses no pool: the
command installs only the Agent (Debian 13) with one AmneziaWG engine
`default` (`rvawg0`) on the IPv4 fleet range `10.200.0.0/16`, and
`max_peers` is refused (`422`). With `auto_enable`, the successful probe
also opts the node into the fleet (`fleet_enabled`). The node's
`setup_kind` records the kind.

Answers 503 while the setup is not configured (`PUBLIC_URL`,
`NODE_SETUP_CA_FILE`, `NODE_SETUP_AGENT_DIR`), and for `fleet` when the
Agent release in `NODE_SETUP_AGENT_DIR` has no AmneziaWG files (fleet
setups need Agent v0.3.1 or later). Does not accept `Idempotency-Key`
(the response holds a secret).

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes | Unique among the nodes that are not decommissioned, as in `NodeWritable` (409 `conflict` otherwise). |
| `country_code` | string | yes |  |
| `city` | string | yes |  |
| `region_code` | string | yes |  |
| `public_host` | string | yes | The address customers' clients dial (public IP or DNS name). |
| `kind` | enum: `standard`, `fleet` | no | What the setup installs. `standard` installs 3x-ui and the Agent, with an IPv4 pool the Core chooses for the `default` engine (as before). `fleet` (ADR-0048 decision 55) installs the Agent with one AmneziaWG engine `default` (interface `rvawg0`) on the IPv4 fleet range `10.200.0.0/16` and no pool; Debian 13 only. The Core never opts a node into the fleet unless its setup asked for `fleet`. Another value is `422 validation_failed`. |
| `vpn_port` | integer | no | The UDP port of the AmneziaWG inbound (`standard`) or engine (`fleet`). For `fleet`, port 51820 is refused (`422`). |
| `max_peers` | integer | no | The node's session capacity; 1000 when omitted for `standard`. Refused (`422`, does not apply to a fleet node) when `kind` is `fleet`: fleet nodes add no session capacity (ADR-0048 decision 31). |
| `bandwidth_mbps` | integer | no |  |
| `tiers` | array of string | no |  |
| `latitude` | number, nullable | no | The node's position in degrees, given together with `longitude` (both numbers or both `null`). Optional. |
| `longitude` | number, nullable | no | The node's position in degrees, with `latitude`. Optional. |
| `auto_enable` | boolean | no | Enable the node after a successful connection probe. For `fleet`, the same success also opts the node into the fleet (`fleet_enabled`), audited with the administrator who created the setup. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/setup" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "sg-1",
  "country_code": "SG",
  "city": "Singapore",
  "region_code": "sg",
  "public_host": "sg1.vpn.example.net",
  "kind": "fleet",
  "vpn_port": 443,
  "max_peers": 250,
  "bandwidth_mbps": 1000,
  "tiers": [
    "standard"
  ],
  "latitude": 1.3521,
  "longitude": 103.8198,
  "auto_enable": true
}'
```

### Example response

`201 Created` (`application/json`): Node created.

```json
{
  "data": {
    "node": {
      "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
      "name": "sg-1",
      "country_code": "SG",
      "city": "Singapore",
      "region_code": "sg",
      "public_host": "sg1.vpn.example.net",
      "vpn_port": 51820,
      "max_peers": 250,
      "bandwidth_mbps": 1000,
      "enrolment_status": "pending",
      "enrolled_at": "2026-12-11T09:30:00Z",
      "admin_state": "enabled",
      "admin_state_reason": null,
      "admin_state_changed_at": "2026-12-11T09:30:00Z",
      "health": "unknown",
      "health_reason": "heartbeat_missed",
      "health_changed_at": "2026-12-11T09:30:00Z",
      "consecutive_ok_heartbeats": 0,
      "last_heartbeat_at": "2026-12-11T09:28:41Z",
      "agent_version": "0.9.3",
      "capabilities": [
        "engines.v1"
      ],
      "latest_heartbeat": {
        "received_at": "2026-12-11T09:30:00Z",
        "engine_status": "ok",
        "engine_message": null,
        "cpu_percent": 0,
        "memory_used_bytes": 10737418240,
        "memory_total_bytes": 10737418240,
        "rx_bytes_per_second": 0,
        "tx_bytes_per_second": 0,
        "active_peers": 0,
        "uptime_seconds": 60,
        "host": {
          "load_1m": 0,
          "load_5m": 0,
          "load_15m": 0,
          "swap_used_bytes": 10737418240,
          "swap_total_bytes": 10737418240,
          "disk_used_bytes": 10737418240,
          "disk_total_bytes": 10737418240
        },
        "round_trip_ms": 0
      },
      "system": {
        "os_name": "Ubuntu 24.04.3 LTS",
        "kernel_release": "6.8.0-79-generic",
        "architecture": "x86_64",
        "cpu_model": "AMD EPYC 7543 32-Core Processor",
        "cpu_cores": 1,
        "panel_version": "3.12.0",
        "xray_version": "25.9.11",
        "engine_backend": "awg",
        "awg_version": "3.1.20261116"
      },
      "sync": {
        "state": "in_sync",
        "desired_revision": 1042,
        "durable_revision": 1040,
        "behind": 2,
        "last_ack_at": "2026-12-11T09:28:41Z",
        "last_full_at": "2026-12-11T09:28:41Z",
        "last_full_reason": "cursor_unknown",
        "oldest_unstored_seconds": 1.5,
        "failed_peers": 0
      },
      "tiers": [
        "standard"
      ],
      "latitude": 1.3521,
      "longitude": 103.8198,
      "engine": {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      },
      "engines": [
        {
          "engine_id": "awg0",
          "kind": "amneziawg",
          "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
          "listen_port": 51820,
          "ipv4_subnet": "10.64.0.0/24",
          "ipv6_subnet": "fd00:64::/64",
          "params": [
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
          "reported_at": "2026-12-11T09:30:00Z",
          "withdrawn_at": "2026-12-11T09:30:00Z"
        }
      ],
      "auto_enable": false,
      "setup_kind": "standard",
      "probe": {
        "requested_at": "2026-12-11T09:30:00Z",
        "next_at": "2027-01-10T09:30:00Z",
        "consecutive_failures": 0,
        "last": {
          "at": "2026-12-11T09:30:00Z",
          "ok": false,
          "stage": "prepare",
          "error": null,
          "duration_ms": 0
        },
        "failing": false,
        "peer_installed": false
      },
      "decommissioned_at": null,
      "decommissioned_by": null,
      "decommission_reason": null,
      "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z",
      "fleet_enabled": false,
      "fleet": {
        "eligible": false,
        "reason": "not_enrolled",
        "installations": 0,
        "provisioning": 0,
        "revoking": 0,
        "failed": 0
      }
    },
    "ipv4_pool": "10.65.0.0/16",
    "token": "rvn_enrol_Vq3Lm8Tz1Rk6Wp0Yx4Nb7Hc2Fd9Js5Ga3Ue8Ko1Ih6Q",
    "expires_at": "2027-01-10T09:30:00Z",
    "command": "curl -fsSL https://api.routevpn.example/api/v1/node-setup/script | sudo sh -s -- rvn_enrol_Vq3Lm8Tz1Rk6Wp0Yx4Nb7Hc2Fd9Js5Ga3Ue8Ko1Ih6Q",
    "root_command": "curl -fsSL https://api.routevpn.example/api/v1/node-setup/script | sh -s -- rvn_enrol_Vq3Lm8Tz1Rk6Wp0Yx4Nb7Hc2Fd9Js5Ga3Ue8Ko1Ih6Q"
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
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Issue a new setup command for a node

`POST /api/v1/admin/nodes/{nodeID}/setup-command`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:enrol` |
| Operation ID | `adminNodeSetupCommand` |

Permission: `nodes:enrol`. A new enrolment token and setup command for a
node whose `default` engine has an IPv4 pool, or a node set up as `fleet`
(`setup_kind`), which needs no pool, for example after the earlier token
expired, or to set up a replacement server (re-enrolment). The node's
earlier unused token stops working. A `fleet` node that still waits
for its automatic enable (`auto_enable`) also needs `nodes:write`, as
its setup did: its next successful probe opts it into the fleet.
Answers 503 while the setup is not configured, and for a `fleet` node
when the Agent release has no AmneziaWG files. No request body; not idempotent (the response holds a
secret).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/setup-command" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`201 Created` (`application/json`): Command issued.

```json
{
  "data": {
    "node": {
      "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
      "name": "sg-1",
      "country_code": "SG",
      "city": "Singapore",
      "region_code": "sg",
      "public_host": "sg1.vpn.example.net",
      "vpn_port": 51820,
      "max_peers": 250,
      "bandwidth_mbps": 1000,
      "enrolment_status": "pending",
      "enrolled_at": "2026-12-11T09:30:00Z",
      "admin_state": "enabled",
      "admin_state_reason": null,
      "admin_state_changed_at": "2026-12-11T09:30:00Z",
      "health": "unknown",
      "health_reason": "heartbeat_missed",
      "health_changed_at": "2026-12-11T09:30:00Z",
      "consecutive_ok_heartbeats": 0,
      "last_heartbeat_at": "2026-12-11T09:28:41Z",
      "agent_version": "0.9.3",
      "capabilities": [
        "engines.v1"
      ],
      "latest_heartbeat": {
        "received_at": "2026-12-11T09:30:00Z",
        "engine_status": "ok",
        "engine_message": null,
        "cpu_percent": 0,
        "memory_used_bytes": 10737418240,
        "memory_total_bytes": 10737418240,
        "rx_bytes_per_second": 0,
        "tx_bytes_per_second": 0,
        "active_peers": 0,
        "uptime_seconds": 60,
        "host": {
          "load_1m": 0,
          "load_5m": 0,
          "load_15m": 0,
          "swap_used_bytes": 10737418240,
          "swap_total_bytes": 10737418240,
          "disk_used_bytes": 10737418240,
          "disk_total_bytes": 10737418240
        },
        "round_trip_ms": 0
      },
      "system": {
        "os_name": "Ubuntu 24.04.3 LTS",
        "kernel_release": "6.8.0-79-generic",
        "architecture": "x86_64",
        "cpu_model": "AMD EPYC 7543 32-Core Processor",
        "cpu_cores": 1,
        "panel_version": "3.12.0",
        "xray_version": "25.9.11",
        "engine_backend": "awg",
        "awg_version": "3.1.20261116"
      },
      "sync": {
        "state": "in_sync",
        "desired_revision": 1042,
        "durable_revision": 1040,
        "behind": 2,
        "last_ack_at": "2026-12-11T09:28:41Z",
        "last_full_at": "2026-12-11T09:28:41Z",
        "last_full_reason": "cursor_unknown",
        "oldest_unstored_seconds": 1.5,
        "failed_peers": 0
      },
      "tiers": [
        "standard"
      ],
      "latitude": 1.3521,
      "longitude": 103.8198,
      "engine": {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      },
      "engines": [
        {
          "engine_id": "awg0",
          "kind": "amneziawg",
          "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
          "listen_port": 51820,
          "ipv4_subnet": "10.64.0.0/24",
          "ipv6_subnet": "fd00:64::/64",
          "params": [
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
          "reported_at": "2026-12-11T09:30:00Z",
          "withdrawn_at": "2026-12-11T09:30:00Z"
        }
      ],
      "auto_enable": false,
      "setup_kind": "standard",
      "probe": {
        "requested_at": "2026-12-11T09:30:00Z",
        "next_at": "2027-01-10T09:30:00Z",
        "consecutive_failures": 0,
        "last": {
          "at": "2026-12-11T09:30:00Z",
          "ok": false,
          "stage": "prepare",
          "error": null,
          "duration_ms": 0
        },
        "failing": false,
        "peer_installed": false
      },
      "decommissioned_at": null,
      "decommissioned_by": null,
      "decommission_reason": null,
      "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z",
      "fleet_enabled": false,
      "fleet": {
        "eligible": false,
        "reason": "not_enrolled",
        "installations": 0,
        "provisioning": 0,
        "revoking": 0,
        "failed": 0
      }
    },
    "ipv4_pool": "10.65.0.0/16",
    "token": "rvn_enrol_Vq3Lm8Tz1Rk6Wp0Yx4Nb7Hc2Fd9Js5Ga3Ue8Ko1Ih6Q",
    "expires_at": "2027-01-10T09:30:00Z",
    "command": "curl -fsSL https://api.routevpn.example/api/v1/node-setup/script | sudo sh -s -- rvn_enrol_Vq3Lm8Tz1Rk6Wp0Yx4Nb7Hc2Fd9Js5Ga3Ue8Ko1Ih6Q",
    "root_command": "curl -fsSL https://api.routevpn.example/api/v1/node-setup/script | sh -s -- rvn_enrol_Vq3Lm8Tz1Rk6Wp0Yx4Nb7Hc2Fd9Js5Ga3Ue8Ko1Ih6Q"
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
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Test a real connection through a node

`POST /api/v1/admin/nodes/{nodeID}/probe`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminProbeNode` |

Permission: `nodes:write`. Asks the worker to run the connection probe on
an enrolled node within seconds; the result appears in the node's `probe`.
The probe's peer stays on the node (ADR-0039). Adding it, on the node's first
probe (`probe.peer_installed` false), resets the sessions of every client on
the node's inbound for about 15 s once (ADR-0028); later probes change nothing
on the node. No request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/probe" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`202 Accepted` (`application/json`): Probe requested.

```json
{
  "data": {
    "id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "name": "sg-1",
    "country_code": "SG",
    "city": "Singapore",
    "region_code": "sg",
    "public_host": "sg1.vpn.example.net",
    "vpn_port": 51820,
    "max_peers": 250,
    "bandwidth_mbps": 1000,
    "enrolment_status": "pending",
    "enrolled_at": "2026-12-11T09:30:00Z",
    "admin_state": "enabled",
    "admin_state_reason": null,
    "admin_state_changed_at": "2026-12-11T09:30:00Z",
    "health": "unknown",
    "health_reason": "heartbeat_missed",
    "health_changed_at": "2026-12-11T09:30:00Z",
    "consecutive_ok_heartbeats": 0,
    "last_heartbeat_at": "2026-12-11T09:28:41Z",
    "agent_version": "0.9.3",
    "capabilities": [
      "engines.v1"
    ],
    "latest_heartbeat": {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
    },
    "system": {
      "os_name": "Ubuntu 24.04.3 LTS",
      "kernel_release": "6.8.0-79-generic",
      "architecture": "x86_64",
      "cpu_model": "AMD EPYC 7543 32-Core Processor",
      "cpu_cores": 1,
      "panel_version": "3.12.0",
      "xray_version": "25.9.11",
      "engine_backend": "awg",
      "awg_version": "3.1.20261116"
    },
    "sync": {
      "state": "in_sync",
      "desired_revision": 1042,
      "durable_revision": 1040,
      "behind": 2,
      "last_ack_at": "2026-12-11T09:28:41Z",
      "last_full_at": "2026-12-11T09:28:41Z",
      "last_full_reason": "cursor_unknown",
      "oldest_unstored_seconds": 1.5,
      "failed_peers": 0
    },
    "tiers": [
      "standard"
    ],
    "latitude": 1.3521,
    "longitude": 103.8198,
    "engine": {
      "engine_id": "awg0",
      "kind": "amneziawg",
      "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
      "listen_port": 51820,
      "ipv4_subnet": "10.64.0.0/24",
      "ipv6_subnet": "fd00:64::/64",
      "params": [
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
      "reported_at": "2026-12-11T09:30:00Z",
      "withdrawn_at": "2026-12-11T09:30:00Z"
    },
    "engines": [
      {
        "engine_id": "awg0",
        "kind": "amneziawg",
        "server_public_key": "cm91dGV2cG4tZXhhbXBsZQ==",
        "listen_port": 51820,
        "ipv4_subnet": "10.64.0.0/24",
        "ipv6_subnet": "fd00:64::/64",
        "params": [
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
        "reported_at": "2026-12-11T09:30:00Z",
        "withdrawn_at": "2026-12-11T09:30:00Z"
      }
    ],
    "auto_enable": false,
    "setup_kind": "standard",
    "probe": {
      "requested_at": "2026-12-11T09:30:00Z",
      "next_at": "2027-01-10T09:30:00Z",
      "consecutive_failures": 0,
      "last": {
        "at": "2026-12-11T09:30:00Z",
        "ok": false,
        "stage": "prepare",
        "error": null,
        "duration_ms": 0
      },
      "failing": false,
      "peer_installed": false
    },
    "decommissioned_at": null,
    "decommissioned_by": null,
    "decommission_reason": null,
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "fleet_enabled": false,
    "fleet": {
      "eligible": false,
      "reason": "not_enrolled",
      "installations": 0,
      "provisioning": 0,
      "revoking": 0,
      "failed": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List a node's certificates

`GET /api/v1/admin/nodes/{nodeID}/certificates`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminListNodeCertificates` |

Permission: `nodes:read`. Newest first, at most 100.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/certificates" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The node's client certificates.

```json
{
  "data": [
    {
      "id": "01935034-849d-7e3b-86fb-9be9dd9c87a5",
      "serial": "5f2c9a1e7b3d4c6f8a01",
      "fingerprint_sha256": "3f1a9c0e6b2d4f8a7c5e1b0d9f2a6c4e8b7d1f3a5c9e0b2d4f6a8c1e3b5d7f9a",
      "issuer": "CN=RouteVPN Node Issuing CA,O=RouteVPN",
      "not_before": "2026-12-11T09:30:00Z",
      "not_after": "2027-01-10T09:30:00Z",
      "issued_via": "enrolment",
      "status": "active",
      "created_at": "2026-12-11T09:30:00Z",
      "revoked_at": null,
      "revoked_reason": "admin",
      "revoked_by": null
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Revoke a node certificate

`POST /api/v1/admin/nodes/{nodeID}/certificates/{certificateID}/revoke`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:enrol` |
| Operation ID | `adminRevokeNodeCertificate` |

Permission: `nodes:enrol`. The node gateway refuses the certificate
from the next call on, including on open connections. Revoking twice
returns the certificate unchanged. No request body. After a key
compromise, also disable the node and re-enrol it.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |
| `certificateID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/certificates/01930359-1a86-7f4c-8eed-89c9554c120d/revoke" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The certificate.

```json
{
  "data": {
    "id": "01935034-849d-7e3b-86fb-9be9dd9c87a5",
    "serial": "5f2c9a1e7b3d4c6f8a01",
    "fingerprint_sha256": "3f1a9c0e6b2d4f8a7c5e1b0d9f2a6c4e8b7d1f3a5c9e0b2d4f6a8c1e3b5d7f9a",
    "issuer": "CN=RouteVPN Node Issuing CA,O=RouteVPN",
    "not_before": "2026-12-11T09:30:00Z",
    "not_after": "2027-01-10T09:30:00Z",
    "issued_via": "enrolment",
    "status": "active",
    "created_at": "2026-12-11T09:30:00Z",
    "revoked_at": null,
    "revoked_reason": "admin",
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

## Recent heartbeats of a node

`GET /api/v1/admin/nodes/{nodeID}/heartbeats`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminListNodeHeartbeats` |

Permission: `nodes:read`. Newest first. Heartbeats are kept for 7 days.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `limit` | query | integer | no |  |
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/heartbeats" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Heartbeat samples.

```json
{
  "data": [
    {
      "received_at": "2026-12-11T09:30:00Z",
      "engine_status": "ok",
      "engine_message": null,
      "cpu_percent": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "rx_bytes_per_second": 0,
      "tx_bytes_per_second": 0,
      "active_peers": 0,
      "uptime_seconds": 60,
      "host": {
        "load_1m": 0,
        "load_5m": 0,
        "load_15m": 0,
        "swap_used_bytes": 10737418240,
        "swap_total_bytes": 10737418240,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
      },
      "round_trip_ms": 0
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

## A node's heartbeats over time

`GET /api/v1/admin/nodes/{nodeID}/metrics`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminNodeMetrics` |

Permission: `nodes:read`. The node's heartbeats averaged over time
buckets, for charts: 1-minute buckets over the last hour, 5-minute
buckets over 24 hours, 30-minute buckets over 7 days (heartbeats are
kept for 7 days).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `range` | query | enum: `1h`, `24h`, `7d` | no |  |
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/metrics" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The series.

```json
{
  "data": {
    "range": "1h",
    "step_seconds": 60,
    "from": "2026-12-11T09:30:00Z",
    "to": "2026-12-11T09:30:00Z",
    "points": [
      {
        "at": "2026-12-11T09:30:00Z",
        "samples": 1,
        "cpu_percent": 0,
        "memory_used_bytes": 10737418240,
        "memory_total_bytes": 10737418240,
        "rx_bytes_per_second": 0,
        "tx_bytes_per_second": 0,
        "active_peers": 0,
        "round_trip_ms": 0,
        "load_1m": 0,
        "disk_used_bytes": 10737418240,
        "disk_total_bytes": 10737418240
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## A node's tunnel address pool

`GET /api/v1/admin/nodes/{nodeID}/ip-pool`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminGetNodeIPPool` |

Permission: `nodes:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/ip-pool" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The pool and its usage.

```json
{
  "data": {
    "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "engine_id": "awg0",
    "cidr": "10.64.0.0/24",
    "family": 4,
    "server_address": "10.64.0.1",
    "size": 65534,
    "live": 1,
    "quarantined": 1,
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Set a node's tunnel address pool

`PUT /api/v1/admin/nodes/{nodeID}/ip-pool`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminSetNodeIPPool` |

Permission: `nodes:write`. Creates or changes the IPv4 pool of the
node's `default` engine (as
`PUT /admin/nodes/{nodeID}/engines/default/ip-pools/ipv4`): only while no
live connection uses it. The prefix must be a private range (10/8,
172.16/12, 192.168/16, 100.64/10), /16 to /29, must not overlap the
node's other pools, and must match the engine's tunnel subnet; its
first host is the engine's own address.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `cidr` | string | yes |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/ip-pool" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "cidr": "10.8.0.0/22"
}'
```

### Example response

`200 OK` (`application/json`): The pool and its usage.

```json
{
  "data": {
    "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "engine_id": "awg0",
    "cidr": "10.64.0.0/24",
    "family": 4,
    "server_address": "10.64.0.1",
    "size": 65534,
    "live": 1,
    "quarantined": 1,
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## All tunnel address pools of a node

`GET /api/v1/admin/nodes/{nodeID}/ip-pools`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminListNodeIPPools` |

Permission: `nodes:read`. One pool per engine and address family, with usage.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/ip-pools" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The pools, by engine and family.

```json
{
  "data": [
    {
      "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
      "engine_id": "awg0",
      "cidr": "10.64.0.0/24",
      "family": 4,
      "server_address": "10.64.0.1",
      "size": 65534,
      "live": 1,
      "quarantined": 1,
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Set an engine's tunnel address pool

`PUT /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminSetEngineIPPool` |

Permission: `nodes:write`. Creates or changes one pool of an engine,
only while no live connection uses it. IPv4: a private range /16 to
/29. IPv6: inside `fd00::/8` (unique local addresses), /64 to /120;
with an IPv6 pool equal to the engine's reported IPv6 subnet, new
connections get an IPv6 address too. The prefix must match the
family, must not overlap the node's other pools, and should equal
the engine's subnet (otherwise the engine gets no new peers). The
first host is the engine's own address.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |
| `engineID` | path | string | yes | The engine ID the Agent reports (`default` for a single engine). |
| `family` | path | enum: `ipv4`, `ipv6` | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `cidr` | string | yes |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/engines/awg0/ip-pools/ipv4" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "cidr": "fd86:ea04:1115::/64"
}'
```

### Example response

`200 OK` (`application/json`): The pool and its usage.

```json
{
  "data": {
    "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "engine_id": "awg0",
    "cidr": "10.64.0.0/24",
    "family": 4,
    "server_address": "10.64.0.1",
    "size": 65534,
    "live": 1,
    "quarantined": 1,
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Remove an engine's tunnel address pool

`DELETE /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminDeleteEngineIPPool` |

Permission: `nodes:write`. Only while no live connection uses it.
Removing the IPv6 pool turns IPv6 off for the engine's new
connections; finished connections keep their addresses as history.
An IPv4 pool that earlier connections used cannot be removed (`409`);
change its prefix instead.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |
| `engineID` | path | string | yes | The engine ID the Agent reports (`default` for a single engine). |
| `family` | path | enum: `ipv4`, `ipv6` | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/engines/awg0/ip-pools/ipv4" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Removed. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Reconcile a node now

`POST /api/v1/admin/nodes/{nodeID}/reconcile`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminReconcileNode` |

Permission: `nodes:write`. Queues a full reconciliation of the node's peers (also runs every 15 minutes). No request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `nodeID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/nodes/01936668-1b0e-77eb-8f1a-e331d4ad0659/reconcile" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`202 Accepted` (`application/json`): Queued.

```json
{
  "data": {
    "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
    "queued": false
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

## VPN engine settings and the sync state of every engine

`GET /api/v1/admin/vpn/settings`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminGetVPNSettings` |

Permission: `nodes:read`. The AmneziaWG settings the Core pushes to
every managed engine (ADR-0035), `null` until an administrator saves
the first set, and the state of every reported engine of every
enrolled node. An engine is managed when its Agent advertises
`engine_settings.v1`; others are `unmanaged` and keep the values
they report.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/vpn/settings" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The settings and the state of every engine.

```json
{
  "data": {
    "settings": {
      "params": [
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
          "key": "S3",
          "value": "20"
        },
        {
          "key": "S4",
          "value": "12"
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
      "generation": 3,
      "updated_at": "2026-12-11T09:30:00Z",
      "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
    },
    "engines": [
      {
        "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
        "node_name": "sg-1",
        "engine_id": "default",
        "state": "unmanaged",
        "managed": false,
        "connected": false,
        "key_source": "adopted",
        "applied_generation": 0,
        "applied_at": "2026-12-11T09:30:00Z",
        "sync_attempts": 0,
        "last_attempt_at": "2026-12-11T09:28:41Z",
        "last_error": "ensure: the Agent answered UNAVAILABLE: inbound busy",
        "live_peers": 0,
        "params": [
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
            "key": "S3",
            "value": "20"
          },
          {
            "key": "S4",
            "value": "12"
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
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Save the VPN engine settings

`PUT /api/v1/admin/vpn/settings`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:write` |
| Operation ID | `adminSaveVPNSettings` |

Permission: `nodes:write`. Saves the settings every managed engine
runs and queues a sync of every managed engine in the same
transaction. The parameters are validated like reported ones: a full
set `Jc`, `Jmin`, `Jmax`, `S1`–`S4`, `H1`–`H4`; `I1`–`I5` and the
AmneziaWG 3.1 fields optional.

**Every live connection on a managed engine whose values change
stops working** once its engine applies the settings, and each
affected customer is sent an e-mail asking them to download their
configuration again. So the request must state:
- `base_generation`: the generation it was edited from (`0` when no
  settings exist yet);
- `confirm_affected_peers`: the number of affected connections, as
  `POST /admin/vpn/settings/preview` reported it.

Either one out of date: `409`. Saving the same values again changes
nothing (no new generation, no e-mail). Audited as
`admin.vpn_settings_changed`.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `params` | EngineParamList | yes | AmneziaWG parameters as configuration-file keys and values (each key once). Responses list them in configuration-file order and canonical form: `S3`/`S4` of 0 and switches that are `off` are left out, as engines report them. |
| `base_generation` | integer (int64) | yes |  |
| `confirm_affected_peers` | integer | yes |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/vpn/settings" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "params": [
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
      "key": "S3",
      "value": "20"
    },
    {
      "key": "S4",
      "value": "12"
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
  "base_generation": 3,
  "confirm_affected_peers": 120
}'
```

### Example response

`200 OK` (`application/json`): The settings and the state of every engine.

```json
{
  "data": {
    "settings": {
      "params": [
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
          "key": "S3",
          "value": "20"
        },
        {
          "key": "S4",
          "value": "12"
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
      "generation": 3,
      "updated_at": "2026-12-11T09:30:00Z",
      "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
    },
    "engines": [
      {
        "node_id": "01936668-1b0e-77eb-8f1a-e331d4ad0659",
        "node_name": "sg-1",
        "engine_id": "default",
        "state": "unmanaged",
        "managed": false,
        "connected": false,
        "key_source": "adopted",
        "applied_generation": 0,
        "applied_at": "2026-12-11T09:30:00Z",
        "sync_attempts": 0,
        "last_attempt_at": "2026-12-11T09:28:41Z",
        "last_error": "ensure: the Agent answered UNAVAILABLE: inbound busy",
        "live_peers": 0,
        "params": [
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
            "key": "S3",
            "value": "20"
          },
          {
            "key": "S4",
            "value": "12"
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## What saving these VPN engine settings would affect

`POST /api/v1/admin/vpn/settings/preview`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminPreviewVPNSettings` |

Permission: `nodes:read`. Validates the parameters and counts the
live connections and customers on managed engines whose values
would change. Writes nothing. Pass `affected_peers` as
`confirm_affected_peers` when saving.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `params` | EngineParamList | yes | AmneziaWG parameters as configuration-file keys and values (each key once). Responses list them in configuration-file order and canonical form: `S3`/`S4` of 0 and switches that are `off` are left out, as engines report them. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/vpn/settings/preview" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "params": [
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
      "key": "S3",
      "value": "20"
    },
    {
      "key": "S4",
      "value": "12"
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
  ]
}'
```

### Example response

`200 OK` (`application/json`): The canonical parameters and what they would affect.

```json
{
  "data": {
    "params": [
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
        "key": "S3",
        "value": "20"
      },
      {
        "key": "S4",
        "value": "12"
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
    "unchanged": false,
    "affected_engines": 0,
    "affected_peers": 0,
    "affected_users": 0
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
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The fleet's address pools and installations

`GET /api/v1/admin/vpn/fleet`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `nodes:read` |
| Operation ID | `adminGetVPNFleet` |

Permission: `nodes:read`. The fleet mode, the fleet address pools'
usage (live, in quarantine, capacity), the eligible nodes, the
installations by status, and the coverage, renewal and key-sharing
counts (ADR-0048 Phase 3). Read only. The coverage counts
(`missing`, `coverage_gap`) are not computed on request: they are
the worker's last measurement (every minute), with its time in
`coverage_measured_at`, and `null` when it is missing or more than
10 minutes old.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/vpn/fleet" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The fleet's state.

```json
{
  "data": {
    "mode": "off",
    "pools": [
      {
        "family": 4,
        "cidr": "10.200.0.0/16",
        "capacity": 65532,
        "live": 1200,
        "quarantined": 3
      }
    ],
    "eligible_nodes": 0,
    "installations": {
      "provisioning": 0,
      "active": 0,
      "revoking": 0
    },
    "missing": 0,
    "coverage_gap": 0,
    "coverage_measured_at": "2026-12-11T09:30:00Z",
    "renewal_late": 0,
    "key_shared_devices": 0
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
