<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Subscriptions

The caller's subscriptions. Status is derived from server-side records only.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/subscriptions` | [List the caller's subscriptions](#list-the-callers-subscriptions) |
| `GET` | `/api/v1/subscriptions/current` | [Get the caller's current subscription](#get-the-callers-current-subscription) |

## List the caller's subscriptions

`GET /api/v1/subscriptions`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listOwnSubscriptions` |

Newest first, cursor-paginated.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/subscriptions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): One page of subscriptions.

```json
{
  "data": [
    {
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

## Get the caller's current subscription

`GET /api/v1/subscriptions/current`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getCurrentSubscription` |

The active or suspended subscription, with the number of active
devices; `data` is `null` when there is none.

### Example request

```bash
curl -sS -X GET "$API/api/v1/subscriptions/current" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The current subscription, or null.

```json
{
  "data": {
    "id": "0193a745-3c9c-7b0b-8f28-607bf24f0b90",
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
    "created_at": "2026-12-11T09:30:00Z",
    "devices_used": 0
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
