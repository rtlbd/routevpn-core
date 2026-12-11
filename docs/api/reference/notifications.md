<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Notifications

Messages the service sent the user.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/notifications` | [The caller's notifications](#the-callers-notifications) |
| `PATCH` | `/api/v1/notifications/{notificationID}` | [Mark a notification read](#mark-a-notification-read) |

## The caller's notifications

`GET /api/v1/notifications`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listNotifications` |

Newest first. Unread ones have `read_at: null`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/notifications" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Notifications.

```json
{
  "data": [
    {
      "id": "01932f99-5e77-7ef6-84f0-a4ab62950614",
      "template": "subscription_expiring",
      "channel": "email",
      "data": {
        "example": "example"
      },
      "status": "pending",
      "created_at": "2026-12-11T09:30:00Z",
      "sent_at": "2026-12-11T09:30:00Z",
      "read_at": "2026-12-11T09:30:00Z"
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

## Mark a notification read

`PATCH /api/v1/notifications/{notificationID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `markNotification` |

Idempotent: the first read time is kept.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `notificationID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `read` | boolean | yes |  |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/notifications/01932f99-5e77-7ef6-84f0-a4ab62950614" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "read": true
}'
```

### Example response

`200 OK` (`application/json`): The notification.

```json
{
  "data": {
    "id": "01932f99-5e77-7ef6-84f0-a4ab62950614",
    "template": "subscription_expiring",
    "channel": "email",
    "data": {
      "example": "example"
    },
    "status": "pending",
    "created_at": "2026-12-11T09:30:00Z",
    "sent_at": "2026-12-11T09:30:00Z",
    "read_at": "2026-12-11T09:30:00Z"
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
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
