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
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. 5xx responses are not stored, so retrying them is safe. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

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
