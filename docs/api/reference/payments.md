<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Payments and invoices

Invoices, payments and the money ledger. No payment provider is
integrated yet (ADR-0020): checkout answers payment_provider_unavailable
until one is configured; administrators record payments received by
other means.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/payments` | [The caller's payments](#the-callers-payments) |
| `POST` | `/api/v1/payments` | [Start a payment for a plan](#start-a-payment-for-a-plan) |
| `GET` | `/api/v1/payments/{paymentID}` | [One of the caller's payments](#one-of-the-callers-payments) |
| `POST` | `/api/v1/payments/webhooks/{provider}` | [Payment provider webhook](#payment-provider-webhook) |
| `GET` | `/api/v1/invoices` | [The caller's invoices](#the-callers-invoices) |
| `GET` | `/api/v1/invoices/{invoiceID}` | [One of the caller's invoices](#one-of-the-callers-invoices) |
| `GET` | `/api/v1/transactions` | [The caller's ledger](#the-callers-ledger) |
| `GET` | `/api/v1/wallet` | [The caller's wallet](#the-callers-wallet) |
| `GET` | `/api/v1/wallet/transactions` | [The caller's wallet ledger](#the-callers-wallet-ledger) |
| `GET` | `/api/v1/wallet/topups` | [The caller's top-ups](#the-callers-top-ups) |
| `POST` | `/api/v1/wallet/topups` | [Submit a top-up](#submit-a-top-up) |
| `POST` | `/api/v1/wallet/topups/{topupID}/cancel` | [Withdraw a pending top-up](#withdraw-a-pending-top-up) |
| `GET` | `/api/v1/wallet/auto-renew` | [Automatic renewal of the caller's plan](#automatic-renewal-of-the-callers-plan) |
| `PUT` | `/api/v1/wallet/auto-renew` | [Turn automatic renewal on or off](#turn-automatic-renewal-on-or-off) |
| `POST` | `/api/v1/wallet/purchases` | [Buy a plan with the wallet](#buy-a-plan-with-the-wallet) |
| `GET` | `/api/v1/wallet/plan-changes` | [What changing the plan costs](#what-changing-the-plan-costs) |
| `POST` | `/api/v1/wallet/plan-changes` | [Change the plan](#change-the-plan) |
| `DELETE` | `/api/v1/wallet/plan-changes` | [Keep the current plan](#keep-the-current-plan) |

## The caller's payments

`GET /api/v1/payments`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listPayments` |

Newest first. Page with `before` (the last ID of the previous page).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/payments" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Payments.

```json
{
  "data": [
    {
      "id": "0193c2f4-7160-7757-81d4-efd0f07591fe",
      "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
      "provider": "manual",
      "amount_minor": 50000,
      "currency": "BDT",
      "status": "pending",
      "checkout_url": "https://api.routevpn.example/",
      "failure_reason": null,
      "refunded_minor": 50000,
      "created_at": "2026-12-11T09:30:00Z",
      "succeeded_at": "2026-12-11T09:30:00Z",
      "failed_at": null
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

## Start a payment for a plan

`POST /api/v1/payments`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `createCheckout` |

Creates an invoice for one term of a public plan at its price in
        `currency` and starts a checkout with a payment provider. Pay at
        `checkout_url`; the payment stays `pending` until the provider
        confirms it to the server (webhook plus a server-side lookup), then
        the subscription is activated or extended by one term. The client
        can never mark a payment paid. **No payment provider is integrated
        yet**: until one is configured this answers `503
        payment_provider_unavailable`. Buying another plan while subscribed
        is `409` (plan changes are not supported). Accepts
        `Idempotency-Key`. Rate limit: 20 per hour per account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `plan_id` | string (uuid) | yes |  |
| `currency` | string | yes |  |
| `provider` | string | no | Optional when exactly one provider is configured. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/payments" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "currency": "BDT",
  "provider": "manual"
}'
```

### Example response

`201 Created` (`application/json`): The payment, pending, with its checkout URL.

```json
{
  "data": {
    "id": "0193c2f4-7160-7757-81d4-efd0f07591fe",
    "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
    "provider": "manual",
    "amount_minor": 50000,
    "currency": "BDT",
    "status": "pending",
    "checkout_url": "https://api.routevpn.example/",
    "failure_reason": null,
    "refunded_minor": 50000,
    "created_at": "2026-12-11T09:30:00Z",
    "succeeded_at": "2026-12-11T09:30:00Z",
    "failed_at": null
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
| `403 Forbidden` | Authenticated but not permitted. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | `payment_provider_unavailable`: no payment provider is configured, or the provider failed. Has `Retry-After`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## One of the caller's payments

`GET /api/v1/payments/{paymentID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getPayment` |

Another account's payment is `404`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `paymentID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/payments/0193c2f4-7160-7757-81d4-efd0f07591fe" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The payment.

```json
{
  "data": {
    "id": "0193c2f4-7160-7757-81d4-efd0f07591fe",
    "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
    "provider": "manual",
    "amount_minor": 50000,
    "currency": "BDT",
    "status": "pending",
    "checkout_url": "https://api.routevpn.example/",
    "failure_reason": null,
    "refunded_minor": 50000,
    "created_at": "2026-12-11T09:30:00Z",
    "succeeded_at": "2026-12-11T09:30:00Z",
    "failed_at": null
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Payment provider webhook

`POST /api/v1/payments/webhooks/{provider}`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `paymentWebhook` |

Unauthenticated: the provider adapter verifies the request's
        signature; anything not authentic is `400` and leaves no record.
        Events are deduplicated by the provider's event ID and processed
        asynchronously; processing asks the provider's API for the payment's
        state and never acts on the webhook body alone. Unknown provider:
        `404` (none is configured yet). Body limit 64 KiB.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `provider` | path | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/payments/webhooks/manual" \
  -H "Content-Type: application/json" \
  -d '{}'
```

### Example response

`200 OK` (`application/json`): Accepted; `accepted` counts new events (redeliveries are accepted and ignored).

```json
{
  "data": {
    "accepted": 0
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
| `404 Not Found` | Resource or route not found. |
| `413 Payload Too Large` | Request body exceeds the configured limit. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The caller's invoices

`GET /api/v1/invoices`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listInvoices` |

Newest first, with their lines.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/invoices" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Invoices.

```json
{
  "data": [
    {
      "id": "0193c8f2-a448-7860-8389-2efcea8536c7",
      "number": 1042,
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "status": "open",
      "currency": "BDT",
      "total_minor": 50000,
      "lines": [
        {
          "kind": "plan",
          "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
          "description": "Monthly plan, 2 devices",
          "quantity": 10,
          "unit_minor": 50000,
          "amount_minor": 50000,
          "duration_days": 30
        }
      ],
      "created_at": "2026-12-11T09:30:00Z",
      "paid_at": "2026-12-11T09:30:00Z",
      "voided_at": "2026-12-11T09:30:00Z",
      "refunded_at": "2026-12-11T09:30:00Z"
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

## One of the caller's invoices

`GET /api/v1/invoices/{invoiceID}`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getInvoice` |

Another account's invoice is `404`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `invoiceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/invoices/0193c8f2-a448-7860-8389-2efcea8536c7" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The invoice.

```json
{
  "data": {
    "id": "0193c8f2-a448-7860-8389-2efcea8536c7",
    "number": 1042,
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "status": "open",
    "currency": "BDT",
    "total_minor": 50000,
    "lines": [
      {
        "kind": "plan",
        "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
        "description": "Monthly plan, 2 devices",
        "quantity": 10,
        "unit_minor": 50000,
        "amount_minor": 50000,
        "duration_days": 30
      }
    ],
    "created_at": "2026-12-11T09:30:00Z",
    "paid_at": "2026-12-11T09:30:00Z",
    "voided_at": "2026-12-11T09:30:00Z",
    "refunded_at": "2026-12-11T09:30:00Z"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The caller's ledger

`GET /api/v1/transactions`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listTransactions` |

Payments (positive) and refunds (negative), newest first. Page with `before` (the last ID of the previous page).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | integer | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/transactions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Ledger rows.

```json
{
  "data": [
    {
      "id": 1,
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
      "payment_id": "0193c2f4-7160-7757-81d4-efd0f07591fe",
      "kind": "payment",
      "amount_minor": 50000,
      "currency": "BDT",
      "description": "Monthly plan, 2 devices",
      "actor_id": "0193905d-7eff-7cfa-813b-61d230764eac",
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

## The caller's wallet

`GET /api/v1/wallet`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getWallet` |

The prepaid balance (ADR-0054), and how to add money: the methods on
offer with the number to send it to, and the limits. `topup.methods` is
empty while staff have set no number; top-ups cannot be submitted then.
An account without a wallet yet has balance 0.

### Example request

```bash
curl -sS -X GET "$API/api/v1/wallet" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The wallet.

```json
{
  "data": {
    "balance_minor": 50000,
    "currency": "BDT",
    "topup": {
      "min_minor": 50000,
      "max_minor": 50000,
      "max_balance_minor": 50000,
      "methods": [
        {
          "method": "bkash",
          "number": "482915734821"
        }
      ]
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
| `401 Unauthorized` | Missing, expired or invalid access token. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The caller's wallet ledger

`GET /api/v1/wallet/transactions`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listWalletTransactions` |

Every change of the balance with the balance after it, newest first.
Page with `before` (the last ID of the previous page).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | integer | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/wallet/transactions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Ledger rows.

```json
{
  "data": [
    {
      "id": 1,
      "kind": "topup",
      "amount_minor": 50000,
      "balance_after": 0,
      "currency": "BDT",
      "method": "bkash",
      "plan_name": "Monthly 2 devices",
      "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
      "automatic": false,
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

## The caller's top-ups

`GET /api/v1/wallet/topups`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listWalletTopups` |

Newest first. Page with `before` (the last ID of the previous page).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `status` | query | enum: `pending`, `approved`, `rejected`, `cancelled` | no |  |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/wallet/topups" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Top-ups.

```json
{
  "data": [
    {
      "id": "019331d6-ddc7-7b93-8d2b-3eb1a50a33fc",
      "method": "bkash",
      "reference": "BKASH-TRX-8F3K2Q",
      "amount_minor": 50000,
      "currency": "BDT",
      "status": "pending",
      "reject_reason": null,
      "decided_at": "2026-12-11T09:30:00Z",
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

## Submit a top-up

`POST /api/v1/wallet/topups`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `submitWalletTopup` |

The customer sent money to the number of `method` (`GET /wallet`) and
gives the amount and the transaction ID (TrxID). The top-up is `pending`
and changes no balance until staff approve it. `reference` is stored as
capital letters and digits only. The amount must be a whole number of taka
between `topup.min_minor` and `topup.max_minor`.

A TrxID is accepted once: `409 reference_already_used` when anybody
submitted it and that top-up is pending or approved, or it was used for
a manual payment. `409 conflict` when 3 top-ups are pending already or
the method is not on offer. Accepts `Idempotency-Key`. Rate limit: 10
per hour per account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `method` | enum: `bkash`, `nagad` | yes |  |
| `amount_minor` | integer | yes |  |
| `reference` | string | yes | The TrxID, letters and digits. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/wallet/topups" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "method": "bkash",
  "amount_minor": 50000,
  "reference": "BKASH-TRX-8F3K2Q"
}'
```

### Example response

`201 Created` (`application/json`): The top-up, pending.

```json
{
  "data": {
    "id": "019331d6-ddc7-7b93-8d2b-3eb1a50a33fc",
    "method": "bkash",
    "reference": "BKASH-TRX-8F3K2Q",
    "amount_minor": 50000,
    "currency": "BDT",
    "status": "pending",
    "reject_reason": null,
    "decided_at": "2026-12-11T09:30:00Z",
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
| `403 Forbidden` | Authenticated but not permitted. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Withdraw a pending top-up

`POST /api/v1/wallet/topups/{topupID}/cancel`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `cancelWalletTopup` |

Only the caller's own (`404` otherwise) and only while `pending`
(`409`).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `topupID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/wallet/topups/0193adc2-3bb0-7472-848e-b6d2951f62f9/cancel" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The top-up, cancelled.

```json
{
  "data": {
    "id": "019331d6-ddc7-7b93-8d2b-3eb1a50a33fc",
    "method": "bkash",
    "reference": "BKASH-TRX-8F3K2Q",
    "amount_minor": 50000,
    "currency": "BDT",
    "status": "pending",
    "reject_reason": null,
    "decided_at": "2026-12-11T09:30:00Z",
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
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Automatic renewal of the caller's plan

`GET /api/v1/wallet/auto-renew`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `getAutoRenew` |

Whether the caller's plan renews by itself from the wallet (ADR-0055),
and what the next renewal needs. It is turned on for one subscription:
after the end, the next one starts with it off. `renews_at` is one day before the
term ends (later for terms shorter than four days), or one hour
before it when the next term changes the plan (ADR-0056).

### Example request

```bash
curl -sS -X GET "$API/api/v1/wallet/auto-renew" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The setting and the next renewal.

```json
{
  "data": {
    "enabled": false,
    "status": "off",
    "changes_plan": false,
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "plan_name": "Monthly 2 devices",
    "duration_days": 30,
    "amount_minor": 50000,
    "agreed_minor": 50000,
    "agreed_days": 30,
    "missing_minor": 50000,
    "pending_minor": 50000,
    "excess_devices": 0,
    "currency": "BDT",
    "renews_at": "2027-01-10T09:30:00Z",
    "ends_at": "2027-01-10T09:30:00Z"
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

## Turn automatic renewal on or off

`PUT /api/v1/wallet/auto-renew`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `setAutoRenew` |

With `enabled` true, `plan_id`, `amount_minor` and `duration_days` are
required: the plan of the next term, and the price and the term the
customer saw (`AutoRenew`). They agree to these; a dearer or shorter term is
not bought until they agree again with the same call. The balance need
not cover it yet. With `enabled` false, all three are left
out; a change of plan at the next term is taken back too.

`409` `price_changed`: the price is no longer `amount_minor`, or the
term no longer `duration_days`. `409`
`conflict`: the next term is not one of this plan, the subscription is set to
end with its period, or the plan is not on sale. Nothing changes in
these cases. Turning it on: 30 per hour per account.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `enabled` | boolean | yes |  |
| `plan_id` | string (uuid) | no |  |
| `amount_minor` | integer | no |  |
| `duration_days` | integer | no |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/wallet/auto-renew" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "enabled": false,
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "amount_minor": 50000,
  "duration_days": 30
}'
```

### Example response

`200 OK` (`application/json`): The new setting and the next renewal.

```json
{
  "data": {
    "enabled": false,
    "status": "off",
    "changes_plan": false,
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "plan_name": "Monthly 2 devices",
    "duration_days": 30,
    "amount_minor": 50000,
    "agreed_minor": 50000,
    "agreed_days": 30,
    "missing_minor": 50000,
    "pending_minor": 50000,
    "excess_devices": 0,
    "currency": "BDT",
    "renews_at": "2027-01-10T09:30:00Z",
    "ends_at": "2027-01-10T09:30:00Z"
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
| `403 Forbidden` | Authenticated but not permitted. |
| `409 Conflict` | `insufficient_balance`, `wallet_limit_reached`, `price_changed`, `reference_already_used`, `device_limit_reached` or `conflict`, as the endpoint's description says. No balance changed. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Buy a plan with the wallet

`POST /api/v1/wallet/purchases`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `buyWithWallet` |

Buys one term of a public plan with the balance: starts a subscription,
or extends the current one to the same plan by one term. The debit, the
invoice, the payment (`provider` `wallet`) and the subscription commit
together. `amount_minor` is the price the customer saw, in BDT (their
own price where they have one, `GET /profile/prices`).

`409` `insufficient_balance`: the balance is too low. `409`
`price_changed`: the price is no longer `amount_minor`; read the
catalogue again. `409` `conflict`: the current subscription is
suspended or for another plan, it does not end at `expected_ends_at`,
or the plan is not on sale. Nothing is bought in any of these cases. Accepts `Idempotency-Key`. Rate limit: 20 per hour per
account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `plan_id` | string (uuid) | yes |  |
| `amount_minor` | integer | yes |  |
| `expected_ends_at` | string (date-time) | no | The `ends_at` of the subscription the customer saw, as it was read. Send it when extending: a term that was renewed meanwhile, such as automatically (ADR-0055), is then not bought a second time. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/wallet/purchases" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "amount_minor": 50000,
  "expected_ends_at": "2026-12-11T09:30:00Z"
}'
```

### Example response

`201 Created` (`application/json`): What was bought.

```json
{
  "data": {
    "payment": {
      "id": "0193c2f4-7160-7757-81d4-efd0f07591fe",
      "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
      "provider": "manual",
      "amount_minor": 50000,
      "currency": "BDT",
      "status": "pending",
      "checkout_url": "https://api.routevpn.example/",
      "failure_reason": null,
      "refunded_minor": 50000,
      "created_at": "2026-12-11T09:30:00Z",
      "succeeded_at": "2026-12-11T09:30:00Z",
      "failed_at": null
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
    },
    "balance_minor": 50000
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
| `403 Forbidden` | Authenticated but not permitted. |
| `409 Conflict` | `insufficient_balance`, `wallet_limit_reached`, `price_changed`, `reference_already_used`, `device_limit_reached` or `conflict`, as the endpoint's description says. No balance changed. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## What changing the plan costs

`GET /api/v1/wallet/plan-changes`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `listPlanChanges` |

For each public plan the caller's subscription can change to
(ADR-0056): when the change would start and what it costs, at this
moment. A plan that costs more per day starts `now`: the customer
pays the difference for the days left and the end stays. Any other
starts with the `next_term`. Empty when the plan cannot change: no
active subscription, one that ends with its period, or a current plan
without a price in BDT.

### Example request

```bash
curl -sS -X GET "$API/api/v1/wallet/plan-changes" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The changes that are possible.

```json
{
  "data": [
    {
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "starts": "now",
      "amount_minor": 50000,
      "price_minor": 50000,
      "duration_days": 30,
      "days_left": 1,
      "extra_bytes": 10737418240,
      "currency": "BDT",
      "ends_at": "2027-01-10T09:30:00Z",
      "renews_at": "2027-01-10T09:30:00Z",
      "excess_devices": 0,
      "scheduled": false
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

## Change the plan

`POST /api/v1/wallet/plan-changes`

| | |
|---|---|
| Authentication | Bearer access token |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `changePlan` |

Changes the caller's subscription to another plan, as `PlanChange`
described it; the body repeats what the customer saw.

`now`: `amount_minor` is taken from the wallet and the new plan starts
in the same step. The end stays, and the data that is left grows by
`extra_bytes`. A
change that waited for the next term is dropped, and an automatic
renewal that is on goes on with the new plan at `price_minor`.

`next_term`: nothing is paid now. In the last hour of the term one
term of the new plan is bought for `price_minor` by the automatic
renewal and starts; automatic renewal is then on for the new plan. It
waits while the balance is
too low, the price has risen or too many devices are active; if that
lasts until the end, the subscription ends. `DELETE` takes it back.

`409` `price_changed`: the change starts, costs, brings or renews
something else than the body says; read `GET /wallet/plan-changes` again. `409`
`conflict`: the subscription does not end at `expected_ends_at`, or it
cannot change to this plan. `409` `device_limit_reached`: more devices
are active than the new plan allows. `409` `insufficient_balance`: the
balance is too low (`now` only). Nothing changes in any of these
cases. Accepts `Idempotency-Key`. Rate limit: 20 per hour per account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `plan_id` | string (uuid) | yes |  |
| `starts` | enum: `now`, `next_term` | yes |  |
| `amount_minor` | integer | yes |  |
| `price_minor` | integer | yes |  |
| `duration_days` | integer | yes |  |
| `extra_bytes` | integer, nullable | yes |  |
| `expected_ends_at` | string (date-time) | yes | The `ends_at` of the change, as it was read. |
| `renews` | boolean | yes | Whether `renews_at` of the change was set, as it was read. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/wallet/plan-changes" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "starts": "now",
  "amount_minor": 50000,
  "price_minor": 50000,
  "duration_days": 30,
  "extra_bytes": 10737418240,
  "expected_ends_at": "2026-12-11T09:30:00Z",
  "renews": false
}'
```

### Example response

`201 Created` (`application/json`): The plan was changed, or will be at the next term.

```json
{
  "data": {
    "purchase": {
      "payment": {
        "id": "0193c2f4-7160-7757-81d4-efd0f07591fe",
        "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
        "provider": "manual",
        "amount_minor": 50000,
        "currency": "BDT",
        "status": "pending",
        "checkout_url": "https://api.routevpn.example/",
        "failure_reason": null,
        "refunded_minor": 50000,
        "created_at": "2026-12-11T09:30:00Z",
        "succeeded_at": "2026-12-11T09:30:00Z",
        "failed_at": null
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
      },
      "balance_minor": 50000
    },
    "auto_renew": {
      "enabled": false,
      "status": "off",
      "changes_plan": false,
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_name": "Monthly 2 devices",
      "duration_days": 30,
      "amount_minor": 50000,
      "agreed_minor": 50000,
      "agreed_days": 30,
      "missing_minor": 50000,
      "pending_minor": 50000,
      "excess_devices": 0,
      "currency": "BDT",
      "renews_at": "2027-01-10T09:30:00Z",
      "ends_at": "2027-01-10T09:30:00Z"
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
| `403 Forbidden` | Authenticated but not permitted. |
| `409 Conflict` | `insufficient_balance`, `wallet_limit_reached`, `price_changed`, `reference_already_used`, `device_limit_reached` or `conflict`, as the endpoint's description says. No balance changed. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Keep the current plan

`DELETE /api/v1/wallet/plan-changes`

| | |
|---|---|
| Authentication | Bearer access token |
| Operation ID | `cancelPlanChange` |

Takes back a change that waits for the next term. Automatic renewal is
then as it was before the change was asked for. Without one, nothing
happens.

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/wallet/plan-changes" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The automatic renewal now.

```json
{
  "data": {
    "enabled": false,
    "status": "off",
    "changes_plan": false,
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "plan_name": "Monthly 2 devices",
    "duration_days": 30,
    "amount_minor": 50000,
    "agreed_minor": 50000,
    "agreed_days": 30,
    "missing_minor": 50000,
    "pending_minor": 50000,
    "excess_devices": 0,
    "currency": "BDT",
    "renews_at": "2027-01-10T09:30:00Z",
    "ends_at": "2027-01-10T09:30:00Z"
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
| `403 Forbidden` | Authenticated but not permitted. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
