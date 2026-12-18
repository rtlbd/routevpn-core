<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Reseller

A reseller's own account: its prepaid wallet, plans, customers and
scratch card batches. Requires a reseller account and two-factor
authentication.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/reseller/account` | [The caller's reseller account](#the-callers-reseller-account) |
| `GET` | `/api/v1/reseller/transactions` | [The wallet ledger](#the-wallet-ledger) |
| `GET` | `/api/v1/reseller/plans` | [Plans the reseller may sell](#plans-the-reseller-may-sell) |
| `GET` | `/api/v1/reseller/customers` | [The reseller's customers](#the-resellers-customers) |
| `POST` | `/api/v1/reseller/customers` | [Create a customer](#create-a-customer) |
| `GET` | `/api/v1/reseller/customers/{userID}` | [One customer with their subscription](#one-customer-with-their-subscription) |
| `POST` | `/api/v1/reseller/customers/{userID}/subscriptions` | [Sell a customer one term](#sell-a-customer-one-term) |
| `GET` | `/api/v1/reseller/card-stats` | [Statistics of the reseller's cards](#statistics-of-the-resellers-cards) |
| `GET` | `/api/v1/reseller/card-batches` | [The reseller's card batches](#the-resellers-card-batches) |
| `POST` | `/api/v1/reseller/card-batches` | [Buy a batch of scratch cards](#buy-a-batch-of-scratch-cards) |
| `GET` | `/api/v1/reseller/card-batches/{batchID}` | [One of the reseller's card batches](#one-of-the-resellers-card-batches) |
| `POST` | `/api/v1/reseller/card-batches/{batchID}/export` | [Export the batch's unused cards again](#export-the-batchs-unused-cards-again) |
| `GET` | `/api/v1/reseller/cards` | [Cards of the reseller's batches](#cards-of-the-resellers-batches) |
| `POST` | `/api/v1/reseller/cards/reset` | [Reset a card from the reseller's batches, by number](#reset-a-card-from-the-resellers-batches-by-number) |
| `POST` | `/api/v1/reseller/cards/{cardID}/reset` | [Reset a card from the reseller's batches, by ID](#reset-a-card-from-the-resellers-batches-by-id) |
| `POST` | `/api/v1/reseller/cards/{cardID}/reveal` | [Show the full number of one of the reseller's unused cards](#show-the-full-number-of-one-of-the-resellers-unused-cards) |

## The caller's reseller account

`GET /api/v1/reseller/account`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerAccount` |

Name, status and wallet balance. Requires an active reseller account and two-factor authentication.

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/account" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The reseller.

```json
{
  "data": {
    "id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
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
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The wallet ledger

`GET /api/v1/reseller/transactions`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerTransactions` |

Credits, adjustments and purchases, newest first, with the balance after each row. Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | integer | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/transactions" \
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
      "description": "Monthly plan, 2 devices",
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Plans the reseller may sell

`GET /api/v1/reseller/plans`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerPlans` |

With the wholesale price (debited per term) and the suggested retail price. Requires an active reseller account and two-factor authentication.

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/plans" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The reseller's customers

`GET /api/v1/reseller/customers`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerCustomers` |

Newest first. Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/customers" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Customers.

```json
{
  "data": [
    {
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "email": "customer@example.com",
      "status": "pending_verification",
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Create a customer

`POST /api/v1/reseller/customers`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `resellerInviteCustomer` |

Creates a new account that becomes the reseller's customer
(ADR-0045). With `password` the account is `active` at once (its
address counts as confirmed, on the reseller's word; no e-mail is
sent about the password); without it, an invitation to set one is
e-mailed, as before. `name` sets the display name. `plan_id` (only
with `password`) sells the customer one term of an offered plan in
the same transaction, exactly like
`POST /api/v1/reseller/customers/{userID}/subscriptions`: the
wholesale price is debited from the wallet; not enough balance is
`409 insufficient_balance` and nothing is created. Existing accounts
can never be claimed (`409`). Audited as `reseller.customer_created`
(with a password) or `reseller.customer_invited`, plus the sale's
own entry. Rate limit: 50 per hour per reseller, for both. Accepts
`Idempotency-Key`; the password is never logged or returned, and the
idempotency store keeps only a keyed hash of the request.
 Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. 5xx responses are not stored, so retrying them is safe. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string (email) | yes |  |
| `name` | string | no | The display name. |
| `password` | string | no | 12–128 characters (at most 1024 bytes), not blank, no control characters, not one repeated character, not the e-mail address or its local part. |
| `plan_id` | string (uuid) | no | An offered plan to sell now (one term, from the wallet). Needs `password`. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/reseller/customers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com",
  "name": "Example",
  "password": "correct horse battery staple",
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c"
}'
```

### Example response

`201 Created` (`application/json`): The customer (`active` when created with a password; `pending_verification` until an invitation is accepted).

```json
{
  "data": {
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "email": "customer@example.com",
    "status": "pending_verification",
    "created_at": "2026-12-11T09:30:00Z"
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## One customer with their subscription

`GET /api/v1/reseller/customers/{userID}`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerGetCustomer` |

Another reseller's customer, or any other account, is `404`. Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/customers/0193ea39-da1e-7986-8f74-693b98c60983" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The customer.

```json
{
  "data": {
    "customer": {
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "email": "customer@example.com",
      "status": "pending_verification",
      "created_at": "2026-12-11T09:30:00Z"
    },
    "subscription": {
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Sell a customer one term

`POST /api/v1/reseller/customers/{userID}/subscriptions`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `resellerSellTerm` |

Gives the customer one term of an offered plan (a new subscription,
        or an extension of the current one to the same plan; another plan is
        `409`) and debits the wholesale price from the wallet in the same
        transaction. Not enough balance: `409 insufficient_balance`, nothing
        changes. The customer's account must be active. Accepts
        `Idempotency-Key`.
         Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. 5xx responses are not stored, so retrying them is safe. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `userID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `plan_id` | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/reseller/customers/0193ea39-da1e-7986-8f74-693b98c60983/subscriptions" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c"
}'
```

### Example response

`201 Created` (`application/json`): Sold.

```json
{
  "data": {
    "subscription": {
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
    },
    "created": false,
    "transaction": {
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
      "description": "Monthly plan, 2 devices",
      "created_at": "2026-12-11T09:30:00Z"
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

`200 OK` (`application/json`): Sold (an extension).

```json
{
  "data": {
    "subscription": {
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
    },
    "created": false,
    "transaction": {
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
      "description": "Monthly plan, 2 devices",
      "created_at": "2026-12-11T09:30:00Z"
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Statistics of the reseller's cards

`GET /api/v1/reseller/card-stats`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerCardStats` |

Batches and cards by state, over batches that were not removed. Requires an active reseller account and two-factor authentication.

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/card-stats" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): OK.

```json
{
  "data": {
    "batches": 1,
    "cards": 1,
    "not_active": 1,
    "active": 1,
    "expired": 1,
    "pending": 1,
    "suspended": 1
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The reseller's card batches

`GET /api/v1/reseller/card-batches`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerCardBatches` |

With card counts by state (never numbers). Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `status` | query | enum: `pending`, `active`, `suspended`, `removed` | no | Default: every batch that was not removed. A reseller's batches are never `pending`. |
| `q` | query | string | no | Part of the batch name. |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/card-batches" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Newest first.

```json
{
  "data": [
    {
      "id": "0193701e-16e9-7aae-8eb8-163a49611da4",
      "name": "December retail",
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_name": "Monthly 2 devices",
      "plan_duration_days": 30,
      "reseller_id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
      "reseller_name": "Dhaka Mobile Point",
      "count": 10,
      "status": "pending",
      "counts": {
        "not_active": 1,
        "active": 1,
        "expired": 1,
        "pending": 1,
        "suspended": 1
      },
      "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
      "created_at": "2026-12-11T09:30:00Z",
      "approved_at": "2026-12-11T09:30:00Z",
      "approved_by": "0193d148-7c4a-7100-876f-9a0229d34da6",
      "self_approved": false,
      "suspended_at": null,
      "suspend_reason": null,
      "removed_at": "2026-12-11T09:30:00Z",
      "remove_reason": null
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Buy a batch of scratch cards

`POST /api/v1/reseller/card-batches`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerBuyCards` |

Creates `count` cards for an offered plan and debits `count` x the wholesale price from the wallet; the answer has the balance before and the transaction (balance after). Cards never expire with their batch: a card's term starts when it is activated. The numbers are stored only as a keyed hash and sealed; this endpoint does not accept `Idempotency-Key`, so they are never kept in a replay store. The batch's unused cards can be downloaded again with `POST /reseller/card-batches/{batchID}/export`. Requires an active reseller account and two-factor authentication.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |
| `plan_id` | string (uuid) | yes |  |
| `count` | integer | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/reseller/card-batches" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "December retail",
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "count": 10
}'
```

### Example response

`201 Created` (`application/json`): The batch with its card numbers.

```json
{
  "data": {
    "batch": {
      "id": "0193701e-16e9-7aae-8eb8-163a49611da4",
      "name": "December retail",
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_name": "Monthly 2 devices",
      "plan_duration_days": 30,
      "reseller_id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
      "reseller_name": "Dhaka Mobile Point",
      "count": 10,
      "status": "pending",
      "counts": {
        "not_active": 1,
        "active": 1,
        "expired": 1,
        "pending": 1,
        "suspended": 1
      },
      "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
      "created_at": "2026-12-11T09:30:00Z",
      "approved_at": "2026-12-11T09:30:00Z",
      "approved_by": "0193d148-7c4a-7100-876f-9a0229d34da6",
      "self_approved": false,
      "suspended_at": null,
      "suspend_reason": null,
      "removed_at": "2026-12-11T09:30:00Z",
      "remove_reason": null
    },
    "numbers": [
      "482915734821"
    ],
    "balance_before_minor": 50000,
    "transaction": {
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
      "description": "Monthly plan, 2 devices",
      "created_at": "2026-12-11T09:30:00Z"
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | `insufficient_balance`, `conflict` (archived plan, plan not offered to the reseller), or `forbidden`-like reseller states. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## One of the reseller's card batches

`GET /api/v1/reseller/card-batches/{batchID}`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerCardBatch` |

Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batchID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): OK.

```json
{
  "data": {
    "id": "0193701e-16e9-7aae-8eb8-163a49611da4",
    "name": "December retail",
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "plan_name": "Monthly 2 devices",
    "plan_duration_days": 30,
    "reseller_id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
    "reseller_name": "Dhaka Mobile Point",
    "count": 10,
    "status": "pending",
    "counts": {
      "not_active": 1,
      "active": 1,
      "expired": 1,
      "pending": 1,
      "suspended": 1
    },
    "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
    "created_at": "2026-12-11T09:30:00Z",
    "approved_at": "2026-12-11T09:30:00Z",
    "approved_by": "0193d148-7c4a-7100-876f-9a0229d34da6",
    "self_approved": false,
    "suspended_at": null,
    "suspend_reason": null,
    "removed_at": "2026-12-11T09:30:00Z",
    "remove_reason": null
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Export the batch's unused cards again

`POST /api/v1/reseller/card-batches/{batchID}/export`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerExportCards` |

Requires an active reseller account and two-factor authentication. The numbers of the batch's cards that are not active (never
activated, in a batch that is neither suspended nor removed), in
serial order, to print or sell again when the export made at
creation was lost. Activated cards are never exported. Cards made
before numbers were stored sealed (migration 00031) cannot be
exported and are counted in `unavailable`. Audited
(`cards.numbers_exported`). Rate limit: 30 per hour per caller. No
request body.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batchID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/reseller/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5/export" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): OK.

```json
{
  "data": {
    "batch": {
      "id": "0193701e-16e9-7aae-8eb8-163a49611da4",
      "name": "December retail",
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_name": "Monthly 2 devices",
      "plan_duration_days": 30,
      "reseller_id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
      "reseller_name": "Dhaka Mobile Point",
      "count": 10,
      "status": "pending",
      "counts": {
        "not_active": 1,
        "active": 1,
        "expired": 1,
        "pending": 1,
        "suspended": 1
      },
      "created_by": "01933d9b-eaff-7947-89f3-62a8c25beba7",
      "created_at": "2026-12-11T09:30:00Z",
      "approved_at": "2026-12-11T09:30:00Z",
      "approved_by": "0193d148-7c4a-7100-876f-9a0229d34da6",
      "self_approved": false,
      "suspended_at": null,
      "suspend_reason": null,
      "removed_at": "2026-12-11T09:30:00Z",
      "remove_reason": null
    },
    "cards": [
      {
        "serial": 100001,
        "number": "482915734821"
      }
    ],
    "unavailable": 1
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Cards of the reseller's batches

`GET /api/v1/reseller/cards`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerCards` |

States and last digits, never numbers. Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batch_id` | query | string (uuid) | no |  |
| `status` | query | enum: `not_active`, `active`, `expired`, `pending`, `suspended`, `removed` | no | Default: every state; cards of removed batches only with batch_id or status=removed. |
| `q` | query | string | no | A full 12-digit card number, or its last 1-4 digits. |
| `serial` | query | integer | no | The serial printed on a card (#00042 is 42); with batch_id, one card. |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/reseller/cards" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Newest first.

```json
{
  "data": [
    {
      "id": "0193bbd0-b456-7114-8bbb-f39bf6ef7f69",
      "serial": 100001,
      "hint": "4821",
      "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
      "batch_name": "December retail",
      "reseller_id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
      "status": "not_active",
      "activated_at": "2026-12-11T09:30:00Z",
      "account_id": "01932166-b11d-7a2e-891c-05bfd919d6c2",
      "subscription_id": "01938840-1532-76b2-80f6-59e584cd94b7",
      "subscription_ends_at": "2026-12-11T09:30:00Z",
      "reset_count": 3,
      "rebind_pending": false,
      "suspended_at": null,
      "suspend_reason": null,
      "number_kept": false,
      "revealed_at": "2026-12-11T09:30:00Z",
      "revealed_by": "01930cd4-2857-741a-86da-6b2c7a4523c9",
      "reveal_count": 3,
      "account": {
        "id": "01938a8a-8ae0-7cf8-87f3-c1ce7fcbce9f",
        "kind": "email",
        "email": "customer@example.com"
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Reset a card from the reseller's batches, by number

`POST /api/v1/reseller/cards/reset`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerResetCard` |

For a customer who lost the device a card is bound to (ADR-0031):
the card account's devices are revoked (their peers are removed), its
sessions end, and the card can be activated once more on a new
device, keeping the account and its subscription. An unused card is
`404`; a card an e-mail account redeemed as a renewal, a suspended card, or one whose subscription is not current (ended or suspended), is `409`. Rate
limit: 60 per hour per caller. A card from another issuer's batch is `404`. Requires an active reseller account and two-factor authentication.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `code` | string | yes |  |
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/reseller/cards/reset" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "code": "431448376033",
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): Done.

```json
{
  "data": {
    "card_id": "0193bbd0-b456-7114-8bbb-f39bf6ef7f69",
    "hint": "4821",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "reset_count": 3,
    "devices_revoked": 1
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Reset a card from the reseller's batches, by ID

`POST /api/v1/reseller/cards/{cardID}/reset`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerResetCardByID` |

For a customer who lost the device a card is bound to (ADR-0031):
the card account's devices are revoked (their peers are removed), its
sessions end, and the card can be activated once more on a new
device, keeping the account and its subscription. An unused card is
`404`; a card an e-mail account redeemed as a renewal, a suspended card, or one whose subscription is not current (ended or suspended), is `409`. Rate
limit: 60 per hour per caller. Requires an active reseller account and two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `cardID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/reseller/cards/0193bbd0-b456-7114-8bbb-f39bf6ef7f69/reset" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): Done.

```json
{
  "data": {
    "card_id": "0193bbd0-b456-7114-8bbb-f39bf6ef7f69",
    "hint": "4821",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "reset_count": 3,
    "devices_revoked": 1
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Show the full number of one of the reseller's unused cards

`POST /api/v1/reseller/cards/{cardID}/reveal`

| | |
|---|---|
| Authentication | Bearer access token of a reseller account |
| Operation ID | `resellerRevealCard` |

The full 12-digit number of one unused card (`not_active`) of the
caller's own batches, to sell it again without exporting the batch
(ADR-0041, amended). Another reseller's card, or any card that is
not the caller's, is `404`. A card that is not unused (activated,
expired, pending, suspended or removed) is `409`: an activated
card's number signs in to the customer's card account, so only
administrators can show it. `409` too for a card made before numbers
were sealed (`number_kept` false). No body. Audited
(`reseller.card_revealed`, never the number) and counted on the
card. Rate limit: 20 per hour per caller, shared with the
administrators' reveal (fails closed). The answer is sent with
`Cache-Control: no-store`, is never idempotent-cached, and must not
be kept by a client. Requires an active reseller account and
two-factor authentication.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `cardID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/reseller/cards/0193bbd0-b456-7114-8bbb-f39bf6ef7f69/reveal" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The number.

```json
{
  "data": {
    "card": {
      "id": "0193bbd0-b456-7114-8bbb-f39bf6ef7f69",
      "serial": 100001,
      "hint": "4821",
      "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
      "batch_name": "December retail",
      "reseller_id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
      "status": "not_active",
      "activated_at": "2026-12-11T09:30:00Z",
      "account_id": "01932166-b11d-7a2e-891c-05bfd919d6c2",
      "subscription_id": "01938840-1532-76b2-80f6-59e584cd94b7",
      "subscription_ends_at": "2026-12-11T09:30:00Z",
      "reset_count": 3,
      "rebind_pending": false,
      "suspended_at": null,
      "suspend_reason": null,
      "number_kept": false,
      "revealed_at": "2026-12-11T09:30:00Z",
      "revealed_by": "01930cd4-2857-741a-86da-6b2c7a4523c9",
      "reveal_count": 3,
      "account": {
        "id": "01938a8a-8ae0-7cf8-87f3-c1ce7fcbce9f",
        "kind": "email",
        "email": "customer@example.com"
      }
    },
    "number": "431448376033"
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (not a reseller, or the reseller is suspended). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
