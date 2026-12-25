<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: plans and subscriptions

The plan catalogue and every account's subscriptions.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/plans` | [List all plans](#list-all-plans) |
| `POST` | `/api/v1/admin/plans` | [Create a plan](#create-a-plan) |
| `GET` | `/api/v1/admin/plans/{planID}` | [Get a plan](#get-a-plan) |
| `PATCH` | `/api/v1/admin/plans/{planID}` | [Update a plan](#update-a-plan) |
| `GET` | `/api/v1/admin/subscriptions` | [List subscriptions](#list-subscriptions) |
| `POST` | `/api/v1/admin/subscriptions` | [Grant a subscription](#grant-a-subscription) |
| `GET` | `/api/v1/admin/subscriptions/{subscriptionID}` | [Get a subscription](#get-a-subscription) |
| `GET` | `/api/v1/admin/subscriptions/{subscriptionID}/history` | [Get a subscription's history](#get-a-subscriptions-history) |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/extend` | [Extend a subscription](#extend-a-subscription) |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/suspend` | [Suspend a subscription](#suspend-a-subscription) |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/reactivate` | [Lift a suspension](#lift-a-suspension) |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/cancel` | [Cancel a subscription](#cancel-a-subscription) |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/withdraw-cancellation` | [Withdraw a scheduled cancellation](#withdraw-a-scheduled-cancellation) |

## List all plans

`GET /api/v1/admin/plans`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `plans:read` |
| Operation ID | `adminListPlans` |

Permission: `plans:read`. Includes archived and non-public plans.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/plans" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Every plan.

```json
{
  "data": [
    {
      "id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "code": "123456",
      "name": "Monthly 2 devices",
      "description": "Monthly plan, 2 devices",
      "duration_days": 30,
      "device_limit": 2,
      "bandwidth_limit_bytes": 10737418240,
      "tier": "standard",
      "allowed_regions": [
        "sg"
      ],
      "prices": [
        {
          "currency": "USD",
          "amount_minor": 499
        }
      ],
      "reseller_prices": [
        {
          "currency": "BDT",
          "wholesale_minor": 50000,
          "retail_minor": 50000
        }
      ],
      "status": "active",
      "public": false,
      "sort_order": 10,
      "archived_at": "2026-12-11T09:30:00Z",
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Create a plan

`POST /api/v1/admin/plans`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `plans:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminCreatePlan` |

Permission: `plans:write`. Accepts `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `code` | string | yes | Stable identifier (input is lower-cased). |
| `name` | string | yes |  |
| `description` | string | no |  |
| `public` | boolean | no |  |
| `duration_days` | integer | yes |  |
| `device_limit` | integer | yes |  |
| `bandwidth_limit_bytes` | integer, nullable | no |  |
| `tier` | string | no |  |
| `allowed_regions` | array of RegionCode | no |  |
| `sort_order` | integer | no |  |
| `prices` | array of PriceItem | no |  |
| `reseller_prices` | array of ResellerPriceItem | no | Default reseller prices; replaces the list. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/plans" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "code": "123456",
  "name": "Monthly 2 devices",
  "description": "Monthly plan, 2 devices",
  "public": true,
  "duration_days": 30,
  "device_limit": 2,
  "bandwidth_limit_bytes": 10737418240,
  "tier": "standard",
  "allowed_regions": [
    "sg"
  ],
  "sort_order": 0,
  "prices": [
    {
      "currency": "USD",
      "amount_minor": 499
    }
  ],
  "reseller_prices": [
    {
      "currency": "BDT",
      "wholesale_minor": 50000,
      "retail_minor": 50000
    }
  ]
}'
```

### Example response

`201 Created` (`application/json`): Plan created.

```json
{
  "data": {
    "id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "code": "123456",
    "name": "Monthly 2 devices",
    "description": "Monthly plan, 2 devices",
    "duration_days": 30,
    "device_limit": 2,
    "bandwidth_limit_bytes": 10737418240,
    "tier": "standard",
    "allowed_regions": [
      "sg"
    ],
    "prices": [
      {
        "currency": "USD",
        "amount_minor": 499
      }
    ],
    "reseller_prices": [
      {
        "currency": "BDT",
        "wholesale_minor": 50000,
        "retail_minor": 50000
      }
    ],
    "status": "active",
    "public": false,
    "sort_order": 10,
    "archived_at": "2026-12-11T09:30:00Z",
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
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get a plan

`GET /api/v1/admin/plans/{planID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `plans:read` |
| Operation ID | `adminGetPlan` |

Permission: `plans:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `planID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/plans/01934cd2-7196-79d8-81b9-87c2dbcbe89c" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The plan.

```json
{
  "data": {
    "id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "code": "123456",
    "name": "Monthly 2 devices",
    "description": "Monthly plan, 2 devices",
    "duration_days": 30,
    "device_limit": 2,
    "bandwidth_limit_bytes": 10737418240,
    "tier": "standard",
    "allowed_regions": [
      "sg"
    ],
    "prices": [
      {
        "currency": "USD",
        "amount_minor": 499
      }
    ],
    "reseller_prices": [
      {
        "currency": "BDT",
        "wholesale_minor": 50000,
        "retail_minor": 50000
      }
    ],
    "status": "active",
    "public": false,
    "sort_order": 10,
    "archived_at": "2026-12-11T09:30:00Z",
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

## Update a plan

`PATCH /api/v1/admin/plans/{planID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `plans:write` |
| Operation ID | `adminUpdatePlan` |

Permission: `plans:write`. Existing subscriptions are not affected
(they keep the limits they were granted with). `status: archived`
removes the plan from the catalogue and from new grants;
`bandwidth_limit_bytes: null` makes it unlimited; `prices` replaces the
whole price list. Plans are never deleted.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `planID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | no |  |
| `description` | string | no |  |
| `public` | boolean | no |  |
| `duration_days` | integer | no |  |
| `device_limit` | integer | no |  |
| `bandwidth_limit_bytes` | integer, nullable | no | `null` makes the plan unlimited. |
| `tier` | string | no |  |
| `allowed_regions` | array of RegionCode | no |  |
| `sort_order` | integer | no |  |
| `prices` | array of PriceItem | no | Replaces the whole price list. |
| `reseller_prices` | array of ResellerPriceItem | no | Default reseller prices; replaces the list. |
| `status` | enum: `active`, `archived` | no |  |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/admin/plans/01934cd2-7196-79d8-81b9-87c2dbcbe89c" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "Monthly 2 devices",
  "description": "Monthly plan, 2 devices",
  "public": false,
  "duration_days": 30,
  "device_limit": 2,
  "bandwidth_limit_bytes": 10737418240,
  "tier": "standard",
  "allowed_regions": [
    "sg"
  ],
  "sort_order": 10,
  "prices": [
    {
      "currency": "USD",
      "amount_minor": 499
    }
  ],
  "reseller_prices": [
    {
      "currency": "BDT",
      "wholesale_minor": 50000,
      "retail_minor": 50000
    }
  ],
  "status": "active"
}'
```

### Example response

`200 OK` (`application/json`): The plan.

```json
{
  "data": {
    "id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "code": "123456",
    "name": "Monthly 2 devices",
    "description": "Monthly plan, 2 devices",
    "duration_days": 30,
    "device_limit": 2,
    "bandwidth_limit_bytes": 10737418240,
    "tier": "standard",
    "allowed_regions": [
      "sg"
    ],
    "prices": [
      {
        "currency": "USD",
        "amount_minor": 499
      }
    ],
    "reseller_prices": [
      {
        "currency": "BDT",
        "wholesale_minor": 50000,
        "retail_minor": 50000
      }
    ],
    "status": "active",
    "public": false,
    "sort_order": 10,
    "archived_at": "2026-12-11T09:30:00Z",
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
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List subscriptions

`GET /api/v1/admin/subscriptions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:read` |
| Operation ID | `adminListSubscriptions` |

Permission: `subscriptions:read`. Newest first, cursor-paginated.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `user_id` | query | string (uuid) | no |  |
| `status` | query | enum: `active`, `suspended`, `expired`, `cancelled` | no |  |
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/subscriptions" \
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
      "created_at": "2026-12-11T09:30:00Z",
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "source": "admin",
      "suspend_reason": null,
      "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Grant a subscription

`POST /api/v1/admin/subscriptions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminGrantSubscription` |

Permission: `subscriptions:write`. Activates the plan for the user,
starting now, with a snapshot of the plan's limits. The account must
be active and must not already have a current subscription
(`409 conflict`; extend it instead). Not allowed on your own account or
a more privileged one. Accepts `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `user_id` | string (uuid) | yes |  |
| `plan_id` | string (uuid) | yes |  |
| `reason` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/subscriptions" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "reason": "Requested by the account holder"
}'
```

### Example response

`201 Created` (`application/json`): Subscription activated.

```json
{
  "data": {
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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "source": "admin",
    "suspend_reason": null,
    "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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

## Get a subscription

`GET /api/v1/admin/subscriptions/{subscriptionID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:read` |
| Operation ID | `adminGetSubscription` |

Permission: `subscriptions:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `subscriptionID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/subscriptions/01938840-1532-76b2-80f6-59e584cd94b7" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The subscription.

```json
{
  "data": {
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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "source": "admin",
    "suspend_reason": null,
    "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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

## Get a subscription's history

`GET /api/v1/admin/subscriptions/{subscriptionID}/history`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:read` |
| Operation ID | `adminSubscriptionHistory` |

Permission: `subscriptions:read`. Every state change, oldest first (append-only).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `subscriptionID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/subscriptions/01938840-1532-76b2-80f6-59e584cd94b7/history" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The history.

```json
{
  "data": [
    {
      "id": 1,
      "event": "activated",
      "from_status": "active",
      "to_status": "active",
      "ends_at_before": "2027-01-10T09:30:00Z",
      "ends_at_after": "2027-01-10T09:30:00Z",
      "actor_type": "user",
      "actor_id": "0193905d-7eff-7cfa-813b-61d230764eac",
      "reason": "Requested by the account holder",
      "occurred_at": "2026-12-11T09:30:00Z"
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

## Extend a subscription

`POST /api/v1/admin/subscriptions/{subscriptionID}/extend`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminExtendSubscription` |

Permission: `subscriptions:write`. Adds `days` to the later of now and
the current end (a lapsed period does not get time back
retroactively). Active or suspended subscriptions only. Accepts
`Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `subscriptionID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `days` | integer | yes |  |
| `reason` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/subscriptions/01938840-1532-76b2-80f6-59e584cd94b7/extend" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "days": 30,
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The subscription (replayed when the Idempotency-Key was seen before).

```json
{
  "data": {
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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "source": "admin",
    "suspend_reason": null,
    "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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

## Suspend a subscription

`POST /api/v1/admin/subscriptions/{subscriptionID}/suspend`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:write` |
| Operation ID | `adminSuspendSubscription` |

Permission: `subscriptions:write`. Active subscriptions only. The
user's VPN peers are queued for removal; the period keeps running.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `subscriptionID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/subscriptions/01938840-1532-76b2-80f6-59e584cd94b7/suspend" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The subscription.

```json
{
  "data": {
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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "source": "admin",
    "suspend_reason": null,
    "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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

## Lift a suspension

`POST /api/v1/admin/subscriptions/{subscriptionID}/reactivate`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:write` |
| Operation ID | `adminReactivateSubscription` |

Permission: `subscriptions:write`. Suspended subscriptions only. If the
period ended while suspended, the subscription ends instead (status
`expired`, or `cancelled` when cancellation at period end was
scheduled). No request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `subscriptionID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/subscriptions/01938840-1532-76b2-80f6-59e584cd94b7/reactivate" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The subscription.

```json
{
  "data": {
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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "source": "admin",
    "suspend_reason": null,
    "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Cancel a subscription

`POST /api/v1/admin/subscriptions/{subscriptionID}/cancel`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:write` |
| Operation ID | `adminCancelSubscription` |

Permission: `subscriptions:write`. `at_period_end: true` schedules the
end (the subscription stays usable until then); `false` ends it now and
queues removal of the user's VPN peers.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `subscriptionID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `at_period_end` | boolean | yes |  |
| `reason` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/subscriptions/01938840-1532-76b2-80f6-59e584cd94b7/cancel" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "at_period_end": false,
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The subscription.

```json
{
  "data": {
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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "source": "admin",
    "suspend_reason": null,
    "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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

## Withdraw a scheduled cancellation

`POST /api/v1/admin/subscriptions/{subscriptionID}/withdraw-cancellation`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `subscriptions:write` |
| Operation ID | `adminWithdrawCancellation` |

Permission: `subscriptions:write`. No request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `subscriptionID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/subscriptions/01938840-1532-76b2-80f6-59e584cd94b7/withdraw-cancellation" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The subscription.

```json
{
  "data": {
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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "source": "admin",
    "suspend_reason": null,
    "granted_by": "0193c712-65e2-7ee6-8c00-31a6ef5d15de",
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
