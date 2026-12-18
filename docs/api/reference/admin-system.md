<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: system

The Core server, its processes, the database, Valkey, the Agent versions and the build, and the server's load over time (ADR-0044).

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/system` | [The Core server, its processes, database and versions](#the-core-server-its-processes-database-and-versions) |
| `GET` | `/api/v1/admin/system/metrics` | [The Core server's load over time](#the-core-servers-load-over-time) |

## The Core server, its processes, database and versions

`GET /api/v1/admin/system`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `system:read` |
| Operation ID | `adminSystem` |

Permission: `system:read` (ADR-0044). What runs the control plane
now: the build of the API that answers, the server it runs on (as
the worker last sampled it, at most a minute old), every API, worker
and node gateway process seen in the last 24 hours, the database,
Valkey and the Agent versions of the nodes. Read only; nothing here
is a secret (no configuration, addresses or credentials).

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/system" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The system.

```json
{
  "data": {
    "checked_at": "2026-12-11T09:30:00Z",
    "build": {
      "version": "v0.2.7",
      "commit": "79f3e375bb4f",
      "build_time": "2026-12-11T09:30:00Z",
      "go_version": "go1.27.5"
    },
    "host": {
      "sampled_at": "2026-12-11T09:30:00Z",
      "os_name": "Ubuntu 26.04 LTS",
      "kernel": "6.14.0-24-generic",
      "architecture": "x86_64",
      "cpu_model": "example cpu model",
      "cpu_cores": 1,
      "booted_at": "2026-12-11T09:30:00Z",
      "cpu_percent": 0,
      "load_1m": 0,
      "load_5m": 0,
      "load_15m": 0,
      "memory_used_bytes": 10737418240,
      "memory_total_bytes": 10737418240,
      "swap_used_bytes": 10737418240,
      "swap_total_bytes": 10737418240,
      "disk_used_bytes": 10737418240,
      "disk_total_bytes": 10737418240
    },
    "processes": [
      {
        "component": "api",
        "instance": "example instance",
        "version": "v0.1.1",
        "commit": "79f3e375bb4f",
        "started_at": "2026-12-11T09:30:00Z",
        "last_seen_at": "2026-12-11T09:28:41Z",
        "stale": false,
        "memory_rss_bytes": 10737418240,
        "goroutines": 0
      }
    ],
    "database": {
      "version": "19.0",
      "size_bytes": 10737418240,
      "connections": 0,
      "max_connections": 1,
      "schema_current": 0,
      "schema_latest": 0,
      "largest_tables": [
        {
          "name": "Example",
          "bytes": 10737418240
        }
      ]
    },
    "valkey": {
      "version": "v0.1.1",
      "used_memory_bytes": 10737418240,
      "max_memory_bytes": 10737418240,
      "keys": 0,
      "connected_clients": 0
    },
    "agents": [
      {
        "version": "v0.1.1",
        "nodes": 1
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

## The Core server's load over time

`GET /api/v1/admin/system/metrics`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `system:read` |
| Operation ID | `adminSystemMetrics` |

Permission: `system:read`. The worker's samples of the server (one a
minute) averaged over time buckets, for charts: 1-minute buckets over
the last hour, 5-minute buckets over 24 hours, 30-minute buckets over
7 days and 2-hour buckets over 30 days. Samples are kept for
`SYSTEM_SAMPLES_DAYS` days (default 30).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `range` | query | enum: `1h`, `24h`, `7d`, `30d` | no |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/system/metrics" \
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
