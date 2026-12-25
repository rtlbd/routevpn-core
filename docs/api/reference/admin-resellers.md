<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: resellers

Reseller accounts, their wallets, prices and customers.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/resellers` | [List resellers](#list-resellers) |
| `POST` | `/api/v1/admin/resellers` | [Create a reseller](#create-a-reseller) |
| `GET` | `/api/v1/admin/resellers/summary` | [Count resellers](#count-resellers) |
| `GET` | `/api/v1/admin/resellers/default-plans` | [Plans a new reseller could sell](#plans-a-new-reseller-could-sell) |
| `GET` | `/api/v1/admin/resellers/{resellerID}` | [One reseller](#one-reseller) |
| `PATCH` | `/api/v1/admin/resellers/{resellerID}` | [Rename a reseller](#rename-a-reseller) |
| `POST` | `/api/v1/admin/resellers/{resellerID}/suspend` | [Suspend a reseller](#suspend-a-reseller) |
| `POST` | `/api/v1/admin/resellers/{resellerID}/reactivate` | [Reactivate a reseller](#reactivate-a-reseller) |
| `POST` | `/api/v1/admin/resellers/{resellerID}/credit` | [Credit a reseller's wallet](#credit-a-resellers-wallet) |
| `POST` | `/api/v1/admin/resellers/{resellerID}/adjust` | [Correct a reseller's wallet](#correct-a-resellers-wallet) |
| `GET` | `/api/v1/admin/resellers/{resellerID}/transactions` | [A reseller's wallet ledger](#a-resellers-wallet-ledger) |
| `GET` | `/api/v1/admin/resellers/{resellerID}/plans` | [A reseller's plans](#a-resellers-plans) |
| `PUT` | `/api/v1/admin/resellers/{resellerID}/plans/{planID}` | [Set a reseller's own price for a plan](#set-a-resellers-own-price-for-a-plan) |
| `DELETE` | `/api/v1/admin/resellers/{resellerID}/plans/{planID}` | [Remove a reseller's own price](#remove-a-resellers-own-price) |
| `GET` | `/api/v1/admin/resellers/{resellerID}/business` | [A reseller's customers and purchases at a glance](#a-resellers-customers-and-purchases-at-a-glance) |
| `GET` | `/api/v1/admin/resellers/{resellerID}/customers` | [A reseller's customers](#a-resellers-customers) |
| `GET` | `/api/v1/admin/resellers/{resellerID}/api` | [A reseller's API settings and keys](#a-resellers-api-settings-and-keys) |
| `PUT` | `/api/v1/admin/resellers/{resellerID}/api` | [Turn a reseller's use of the API on or off](#turn-a-resellers-use-of-the-api-on-or-off) |
| `POST` | `/api/v1/admin/resellers/{resellerID}/api-keys/{keyID}/revoke` | [Turn a reseller's API key off for good](#turn-a-resellers-api-key-off-for-good) |

## List resellers

`GET /api/v1/admin/resellers`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminListResellers` |

Permission: `resellers:read`. Cursor-paginated, by name unless
`sort` says otherwise. The filters combine.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `q` | query | string | no | Case-insensitive part of the shop name or of the account's e-mail address. |
| `status` | query | enum: `active`, `suspended` | no |  |
| `balance` | query | enum: `zero` | no | `zero`: only wallets with nothing in them. |
| `currency` | query | string | no |  |
| `sort` | query | enum: `name`, `balance`, `newest` | no | `name` (default, A to Z), `balance` (lowest first) or `newest` (newest first). |
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): One page of resellers.

```json
{
  "data": [
    {
      "id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "email": "customer@example.com",
      "name": "Dhaka Mobile Point",
      "status": "active",
      "currency": "BDT",
      "balance_minor": 50000,
      "suspended_at": null,
      "suspend_reason": null,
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Create a reseller

`POST /api/v1/admin/resellers`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminCreateReseller` |

Permission: `resellers:write`. Makes an account a reseller, in one
transaction (ADR-0046). Give exactly one of:

- **`user_id`**: an existing account. It must be active and not a
  reseller's customer, and not your own.
- **`account`**: a new account with a password (also needs
  `users:create`), created exactly like `POST /api/v1/admin/users`
  with `password` (ADR-0045): active at once, its address counted as
  confirmed, no e-mail sent; the caller hands the sign-in details
  over. A taken address is `409 conflict`.

The account gets the `reseller` role and a wallet in `currency`.
`deposit` puts money the reseller paid into the wallet at once,
recorded exactly like `POST /api/v1/admin/resellers/{resellerID}/credit`
(a `credit` row with `reason`, audited). If any part fails nothing is
created. Audited as `admin.reseller_created` (with `new_account`),
plus `admin.user_created` for a new account. Accepts
`Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `user_id` | string (uuid) | no | An existing account. Not with `account`. |
| `account` | object | no | A new account. Not with `user_id`. Needs `users:create`. |
| `name` | string | yes | The shop's name. |
| `currency` | string | yes |  |
| `deposit` | object | no | An opening wallet credit, as `POST /api/v1/admin/resellers/{resellerID}/credit`. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/resellers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
  "account": {
    "email": "customer@example.com",
    "password": "correct horse battery staple",
    "name": "Dhaka Mobile Point"
  },
  "name": "Dhaka Mobile Point",
  "currency": "BDT",
  "deposit": {
    "amount_minor": 50000,
    "reason": "Requested by the account holder"
  }
}'
```

### Example response

`201 Created` (`application/json`): The reseller.

```json
{
  "data": {
    "id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "email": "customer@example.com",
    "name": "Dhaka Mobile Point",
    "status": "active",
    "currency": "BDT",
    "balance_minor": 50000,
    "suspended_at": null,
    "suspend_reason": null,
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

## Count resellers

`GET /api/v1/admin/resellers/summary`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminResellerSummary` |

Permission: `resellers:read`. Counts over every reseller, for the
overview above the list.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/summary" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The counts.

```json
{
  "data": {
    "total": 3,
    "active": 1,
    "suspended": 1,
    "zero_balance": 1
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

## Plans a new reseller could sell

`GET /api/v1/admin/resellers/default-plans`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminResellerDefaultPlans` |

Permission: `resellers:read`. What a reseller with a wallet in
`currency` and no prices of its own would be offered, at what price
(ADR-0046): every active plan with a default reseller price in that
currency (set in the price manager), and every active public plan
with a price in that currency, at that price. By plan name.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `currency` | query | string | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/default-plans?currency=BDT" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The plans.

```json
{
  "data": [
    {
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_code": "example",
      "plan_name": "Monthly 2 devices",
      "duration_days": 30,
      "plan_status": "active",
      "wholesale_minor": 50000,
      "retail_minor": 50000,
      "custom": false,
      "price_source": "custom",
      "default_wholesale_minor": 50000,
      "default_retail_minor": 50000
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

## One reseller

`GET /api/v1/admin/resellers/{resellerID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminGetReseller` |

Permission: `resellers:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The reseller.

```json
{
  "data": {
    "id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "email": "customer@example.com",
    "name": "Dhaka Mobile Point",
    "status": "active",
    "currency": "BDT",
    "balance_minor": 50000,
    "suspended_at": null,
    "suspend_reason": null,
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

## Rename a reseller

`PATCH /api/v1/admin/resellers/{resellerID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Operation ID | `adminUpdateReseller` |

Permission: `resellers:write`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | no |  |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "Dhaka Mobile Point"
}'
```

### Example response

`200 OK` (`application/json`): The reseller.

```json
{
  "data": {
    "id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "email": "customer@example.com",
    "name": "Dhaka Mobile Point",
    "status": "active",
    "currency": "BDT",
    "balance_minor": 50000,
    "suspended_at": null,
    "suspend_reason": null,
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

## Suspend a reseller

`POST /api/v1/admin/resellers/{resellerID}/suspend`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Operation ID | `adminSuspendReseller` |

Permission: `resellers:write`. A suspended reseller cannot invite, sell or buy; its customers keep their service.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes | Recorded in the audit log. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/suspend" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The reseller.

```json
{
  "data": {
    "id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "email": "customer@example.com",
    "name": "Dhaka Mobile Point",
    "status": "active",
    "currency": "BDT",
    "balance_minor": 50000,
    "suspended_at": null,
    "suspend_reason": null,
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

## Reactivate a reseller

`POST /api/v1/admin/resellers/{resellerID}/reactivate`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Operation ID | `adminReactivateReseller` |

Permission: `resellers:write`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/reactivate" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The reseller.

```json
{
  "data": {
    "id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "email": "customer@example.com",
    "name": "Dhaka Mobile Point",
    "status": "active",
    "currency": "BDT",
    "balance_minor": 50000,
    "suspended_at": null,
    "suspend_reason": null,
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Credit a reseller's wallet

`POST /api/v1/admin/resellers/{resellerID}/credit`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminCreditReseller` |

Permission: `resellers:write`. Adds money the reseller paid (`amount_minor` > 0). Not for your own wallet. Accepts `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `resellerID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `amount_minor` | integer | yes |  |
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/credit" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "amount_minor": 50000,
  "reason": "Requested by the account holder"
}'
```

### Example response

`201 Created` (`application/json`): The ledger row.

```json
{
  "data": {
    "id": 1,
    "kind": "credit",
    "amount_minor": 50000,
    "balance_after": 0,
    "currency": "BDT",
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "quantity": 10,
    "unit_wholesale_minor": 50000,
    "retail_minor": 50000,
    "margin_minor": 50000,
    "subscription_id": "01938840-1532-76b2-80f6-59e584cd94b7",
    "customer_id": "0193c894-7506-7b85-84a3-6d6f063cb33a",
    "card_batch_id": "0193701e-16e9-7aae-8eb8-163a49611da4",
    "api_key_id": "01930236-75f0-775c-877c-34d04ce21d89",
    "description": "Monthly plan, 2 devices",
    "created_at": "2026-12-11T09:30:00Z",
    "plan_name": "Monthly 2 devices",
    "customer_email": "customer@example.com",
    "card_batch_name": "Example"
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

## Correct a reseller's wallet

`POST /api/v1/admin/resellers/{resellerID}/adjust`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminAdjustReseller` |

Permission: `resellers:write`. Signed correction (not 0). The balance never goes negative (`409 insufficient_balance`). Accepts `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `resellerID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `amount_minor` | integer | yes |  |
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/adjust" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "amount_minor": 50000,
  "reason": "Requested by the account holder"
}'
```

### Example response

`201 Created` (`application/json`): The ledger row.

```json
{
  "data": {
    "id": 1,
    "kind": "credit",
    "amount_minor": 50000,
    "balance_after": 0,
    "currency": "BDT",
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "quantity": 10,
    "unit_wholesale_minor": 50000,
    "retail_minor": 50000,
    "margin_minor": 50000,
    "subscription_id": "01938840-1532-76b2-80f6-59e584cd94b7",
    "customer_id": "0193c894-7506-7b85-84a3-6d6f063cb33a",
    "card_batch_id": "0193701e-16e9-7aae-8eb8-163a49611da4",
    "api_key_id": "01930236-75f0-775c-877c-34d04ce21d89",
    "description": "Monthly plan, 2 devices",
    "created_at": "2026-12-11T09:30:00Z",
    "plan_name": "Monthly 2 devices",
    "customer_email": "customer@example.com",
    "card_batch_name": "Example"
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

## A reseller's wallet ledger

`GET /api/v1/admin/resellers/{resellerID}/transactions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminResellerTransactions` |

Permission: `resellers:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `api_key_id` | query | string (uuid) | no | Only purchases made with this API key. |
| `before` | query | integer | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |
| `resellerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/transactions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Ledger rows.

```json
{
  "data": [
    {
      "id": 1,
      "kind": "credit",
      "amount_minor": 50000,
      "balance_after": 0,
      "currency": "BDT",
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "quantity": 10,
      "unit_wholesale_minor": 50000,
      "retail_minor": 50000,
      "margin_minor": 50000,
      "subscription_id": "01938840-1532-76b2-80f6-59e584cd94b7",
      "customer_id": "0193c894-7506-7b85-84a3-6d6f063cb33a",
      "card_batch_id": "0193701e-16e9-7aae-8eb8-163a49611da4",
      "api_key_id": "01930236-75f0-775c-877c-34d04ce21d89",
      "description": "Monthly plan, 2 devices",
      "created_at": "2026-12-11T09:30:00Z",
      "plan_name": "Monthly 2 devices",
      "customer_email": "customer@example.com",
      "card_batch_name": "Example"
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

## A reseller's plans

`GET /api/v1/admin/resellers/{resellerID}/plans`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminResellerPlans` |

Permission: `resellers:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/plans" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Plans.

```json
{
  "data": [
    {
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_code": "example",
      "plan_name": "Monthly 2 devices",
      "duration_days": 30,
      "plan_status": "active",
      "wholesale_minor": 50000,
      "retail_minor": 50000,
      "custom": false,
      "price_source": "custom",
      "default_wholesale_minor": 50000,
      "default_retail_minor": 50000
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

## Set a reseller's own price for a plan

`PUT /api/v1/admin/resellers/{resellerID}/plans/{planID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Operation ID | `adminSetResellerPlan` |

Permission: `resellers:write`. Sets the reseller's own wholesale price (in the wallet's currency) and an optional suggested retail price (at least the wholesale price), overriding the plan's default reseller price; a plan without a default is offered to this reseller only. The plan must be active.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |
| `planID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `wholesale_minor` | integer | yes |  |
| `retail_minor` | integer, nullable | no |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/plans/01934cd2-7196-79d8-81b9-87c2dbcbe89c" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "wholesale_minor": 50000,
  "retail_minor": 50000
}'
```

### Example response

`200 OK` (`application/json`): The plan.

```json
{
  "data": {
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "plan_code": "example",
    "plan_name": "Monthly 2 devices",
    "duration_days": 30,
    "plan_status": "active",
    "wholesale_minor": 50000,
    "retail_minor": 50000,
    "custom": false,
    "price_source": "custom",
    "default_wholesale_minor": 50000,
    "default_retail_minor": 50000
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

## Remove a reseller's own price

`DELETE /api/v1/admin/resellers/{resellerID}/plans/{planID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Operation ID | `adminRemoveResellerPlan` |

Permission: `resellers:write`. The plan's default reseller price applies again; without one, the reseller can no longer sell the plan.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |
| `planID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/plans/01934cd2-7196-79d8-81b9-87c2dbcbe89c" \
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## A reseller's customers and purchases at a glance

`GET /api/v1/admin/resellers/{resellerID}/business`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminResellerBusiness` |

Permission: `resellers:read`. What the reseller itself sees.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/business" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The figures.

```json
{
  "data": {
    "currency": "BDT",
    "customers": {
      "total": 3,
      "ending": 0,
      "without_plan": 0
    },
    "month": {
      "plans_minor": 50000,
      "cards_minor": 50000,
      "spent_minor": 50000,
      "margin_minor": 50000
    },
    "last_month": {
      "plans_minor": 50000,
      "cards_minor": 50000,
      "spent_minor": 50000,
      "margin_minor": 50000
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

## A reseller's customers

`GET /api/v1/admin/resellers/{resellerID}/customers`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminResellerCustomers` |

Permission: `resellers:read`. Cursor-paginated, newest first
unless `term` is `ending`. The filters combine.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `term` | query | enum: `any`, `ending`, `none` | no | `any`: every customer; `ending`: customers whose subscription ends within 7 days, the first to end first; `none`: customers without a current subscription. Each leaves out deleted accounts, which are listed only without this parameter. |
| `q` | query | string | no | Case-insensitive part of the e-mail address. |
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no | Page size. |
| `resellerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/customers" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): One page of customers.

```json
{
  "data": [
    {
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "email": "customer@example.com",
      "status": "pending_verification",
      "created_at": "2026-12-11T09:30:00Z",
      "subscription": {
        "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
        "plan_name": "Monthly 2 devices",
        "status": "active",
        "ends_at": "2027-01-10T09:30:00Z"
      },
      "last_ended_at": "2026-12-11T09:28:41Z"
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

## A reseller's API settings and keys

`GET /api/v1/admin/resellers/{resellerID}/api`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:read` |
| Operation ID | `adminResellerAPI` |

Permission: `resellers:read`. Never the keys themselves (ADR-0052).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/api" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): OK.

```json
{
  "data": {
    "enabled": false,
    "base_url": "https://api.example.com/api/v1",
    "daily_limit_minor": 50000,
    "spent_24h_minor": 50000,
    "currency": "BDT",
    "max_keys": 1,
    "keys": [
      {
        "id": "01935ce6-15be-7182-83c4-22140f966ac1",
        "name": "Dhaka Mobile Point",
        "hint": "4821",
        "scopes": [
          "cards"
        ],
        "daily_limit_minor": 50000,
        "spent_24h_minor": 50000,
        "allowed_ips": [
          "0.0.0.0/0"
        ],
        "created_at": "2026-12-11T09:30:00Z",
        "last_used_at": "2026-12-11T09:28:41Z",
        "last_used_ip": "example last used ip",
        "revoked_at": null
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
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Turn a reseller's use of the API on or off

`PUT /api/v1/admin/resellers/{resellerID}/api`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Operation ID | `adminSetResellerAPI` |

Permission: `resellers:write`. Off, none of the reseller's keys works,
at once; they work again when it is turned on. `daily_limit_minor` is
the most all the reseller's keys together may spend in any 24 hours,
in the wallet's currency: required to turn the API on, and left as it
was when it is absent. Purchases in the dashboard do not count. Audited
`admin.reseller_api_changed`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `enabled` | boolean | yes |  |
| `daily_limit_minor` | integer (int64), nullable | no |  |
| `reason` | string | yes | Recorded in the audit log. |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/api" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "enabled": false,
  "daily_limit_minor": 50000,
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The settings.

```json
{
  "data": {
    "enabled": false,
    "base_url": "https://api.example.com/api/v1",
    "daily_limit_minor": 50000,
    "spent_24h_minor": 50000,
    "currency": "BDT",
    "max_keys": 1,
    "keys": [
      {
        "id": "01935ce6-15be-7182-83c4-22140f966ac1",
        "name": "Dhaka Mobile Point",
        "hint": "4821",
        "scopes": [
          "cards"
        ],
        "daily_limit_minor": 50000,
        "spent_24h_minor": 50000,
        "allowed_ips": [
          "0.0.0.0/0"
        ],
        "created_at": "2026-12-11T09:30:00Z",
        "last_used_at": "2026-12-11T09:28:41Z",
        "last_used_ip": "example last used ip",
        "revoked_at": null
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
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Turn a reseller's API key off for good

`POST /api/v1/admin/resellers/{resellerID}/api-keys/{keyID}/revoke`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `resellers:write` |
| Operation ID | `adminRevokeResellerAPIKey` |

Permission: `resellers:write`. Works at once and cannot be undone.
Audited `admin.reseller_key_revoked`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `resellerID` | path | string (uuid) | yes |  |
| `keyID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/resellers/0193e138-4bfc-7370-886a-f6e6ea03790b/api-keys/01937cab-6fa3-76ff-86e1-0ccc3e8e8551/revoke" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The key, turned off.

```json
{
  "data": {
    "id": "01935ce6-15be-7182-83c4-22140f966ac1",
    "name": "Dhaka Mobile Point",
    "hint": "4821",
    "scopes": [
      "cards"
    ],
    "daily_limit_minor": 50000,
    "spent_24h_minor": 50000,
    "allowed_ips": [
      "0.0.0.0/0"
    ],
    "created_at": "2026-12-11T09:30:00Z",
    "last_used_at": "2026-12-11T09:28:41Z",
    "last_used_ip": "example last used ip",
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
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
