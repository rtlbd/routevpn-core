<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Usage

Traffic accounting and the plan's data limit.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/usage` | [The caller's traffic](#the-callers-traffic) |

## The caller's traffic

`GET /api/v1/usage`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getUsage` |

The current subscription term's traffic against the plan's limit
        (`current_term`, null without a current subscription) and the daily
        traffic per device. `from`/`to` are UTC dates, the last 30 days by
        default, at most 366 days.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `from` | query | string (date) | no | First UTC day (default 29 days before `to`). |
| `to` | query | string (date) | no | Last UTC day (default today). |

### Example request

```bash
curl -sS -X GET "$API/api/v1/usage" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Usage.

```json
{
  "data": {
    "current_term": {
      "subscription_id": "01938840-1532-76b2-80f6-59e584cd94b7",
      "term": 0,
      "starts_at": "2026-12-11T09:30:00Z",
      "ends_at": "2027-01-10T09:30:00Z",
      "bytes": 10737418240,
      "limit_bytes": 10737418240,
      "limit_reached": false,
      "exceeded_at": "2026-12-11T09:30:00Z"
    },
    "daily": [
      {
        "day": "2026-12-11",
        "device_id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
        "rx_bytes": 10737418240,
        "tx_bytes": 10737418240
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
