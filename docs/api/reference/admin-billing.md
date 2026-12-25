<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: payments, wallets, invoices and ledger

Payments (including manual ones and their review), customer top-ups, invoices and the money ledger.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/payments` | [List payments](#list-payments) |
| `POST` | `/api/v1/admin/payments` | [Record a payment received by other means](#record-a-payment-received-by-other-means) |
| `GET` | `/api/v1/admin/payments/{paymentID}` | [A payment with its webhook events](#a-payment-with-its-webhook-events) |
| `POST` | `/api/v1/admin/payments/{paymentID}/approve` | [Apply a payment held for review](#apply-a-payment-held-for-review) |
| `POST` | `/api/v1/admin/payments/{paymentID}/refund` | [Refund a payment](#refund-a-payment) |
| `GET` | `/api/v1/admin/wallet/summary` | [The wallets in numbers](#the-wallets-in-numbers) |
| `GET` | `/api/v1/admin/wallet/settings` | [Where customers send money](#where-customers-send-money) |
| `PUT` | `/api/v1/admin/wallet/settings` | [Set where customers send money](#set-where-customers-send-money) |
| `GET` | `/api/v1/admin/wallet/topups` | [List top-ups](#list-top-ups) |
| `POST` | `/api/v1/admin/wallet/topups/{topupID}/approve` | [Approve a top-up](#approve-a-top-up) |
| `POST` | `/api/v1/admin/wallet/topups/{topupID}/reject` | [Reject a top-up](#reject-a-top-up) |
| `GET` | `/api/v1/admin/invoices` | [List invoices](#list-invoices) |
| `GET` | `/api/v1/admin/invoices/{invoiceID}` | [One invoice](#one-invoice) |
| `GET` | `/api/v1/admin/transactions` | [The money ledger](#the-money-ledger) |

## List payments

`GET /api/v1/admin/payments`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminListPayments` |

Permission: `payments:read`. Newest first.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `user_id` | query | string (uuid) | no |  |
| `status` | query | enum: `pending`, `succeeded`, `failed`, `review`, `refunded`, `returned` | no |  |
| `provider` | query | string | no |  |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/payments" \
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
      "failed_at": null,
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "provider_ref": "BKASH-TRX-8F3K2Q",
      "review_reason": null,
      "received_minor": 50000,
      "received_currency": "BDT",
      "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
      "updated_at": "2026-12-11T09:30:00Z",
      "events": [
        {
          "id": 1,
          "provider_event_id": "evt_8f3k2q7m",
          "type": "payment.succeeded",
          "received_at": "2026-12-11T09:30:00Z",
          "processed_at": "2026-12-11T09:30:00Z",
          "outcome": "succeeded"
        }
      ]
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

## Record a payment received by other means

`POST /api/v1/admin/payments`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminRecordPayment` |

Permission: `payments:write`. 
        Records money received outside a provider (bank transfer, cash) for
        one term of an active plan at its price in `currency`, and applies it
        at once: invoice, payment (`manual`), ledger row, subscription term,
        receipt. `reference` must be unique (for example the bank transfer
        ID; reuse is `409`, also when typed differently, and so is one already credited to a customer's
        wallet, with `reference_already_used`). Not for your own account. Accepts
        `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `user_id` | string (uuid) | yes |  |
| `plan_id` | string (uuid) | yes |  |
| `currency` | string | yes |  |
| `reference` | string | yes |  |
| `note` | string | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/payments" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "currency": "BDT",
  "reference": "BKASH-TRX-8F3K2Q",
  "note": "Paid in cash at the Dhaka office"
}'
```

### Example response

`201 Created` (`application/json`): The payment, succeeded.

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
    "failed_at": null,
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "provider_ref": "BKASH-TRX-8F3K2Q",
    "review_reason": null,
    "received_minor": 50000,
    "received_currency": "BDT",
    "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
    "updated_at": "2026-12-11T09:30:00Z",
    "events": [
      {
        "id": 1,
        "provider_event_id": "evt_8f3k2q7m",
        "type": "payment.succeeded",
        "received_at": "2026-12-11T09:30:00Z",
        "processed_at": "2026-12-11T09:30:00Z",
        "outcome": "succeeded"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## A payment with its webhook events

`GET /api/v1/admin/payments/{paymentID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminGetPayment` |

Permission: `payments:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `paymentID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/payments/0193c2f4-7160-7757-81d4-efd0f07591fe" \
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
    "failed_at": null,
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "provider_ref": "BKASH-TRX-8F3K2Q",
    "review_reason": null,
    "received_minor": 50000,
    "received_currency": "BDT",
    "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
    "updated_at": "2026-12-11T09:30:00Z",
    "events": [
      {
        "id": 1,
        "provider_event_id": "evt_8f3k2q7m",
        "type": "payment.succeeded",
        "received_at": "2026-12-11T09:30:00Z",
        "processed_at": "2026-12-11T09:30:00Z",
        "outcome": "succeeded"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Apply a payment held for review

`POST /api/v1/admin/payments/{paymentID}/approve`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:write` |
| Operation ID | `adminApprovePayment` |

Permission: `payments:write`. 
        For a payment in `review` (the provider confirmed money that could
        not be applied automatically: an amount or currency mismatch, the
        invoice already settled, the fulfilment refused). Applies it with
        the amount actually received. Not possible when the invoice was
        settled by another payment or the currency differs (`409`; refund
        it instead).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `paymentID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes | Recorded in the audit log. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/payments/0193c2f4-7160-7757-81d4-efd0f07591fe/approve" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The payment, succeeded.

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
    "failed_at": null,
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "provider_ref": "BKASH-TRX-8F3K2Q",
    "review_reason": null,
    "received_minor": 50000,
    "received_currency": "BDT",
    "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
    "updated_at": "2026-12-11T09:30:00Z",
    "events": [
      {
        "id": 1,
        "provider_event_id": "evt_8f3k2q7m",
        "type": "payment.succeeded",
        "received_at": "2026-12-11T09:30:00Z",
        "processed_at": "2026-12-11T09:30:00Z",
        "outcome": "succeeded"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Refund a payment

`POST /api/v1/admin/payments/{paymentID}/refund`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:refund` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminRefundPayment` |

Permission: `payments:refund`. 
        Refunds part or all of a succeeded payment through its provider; for
        a manual payment the money was returned by other means and is only
        recorded, and for a payment with the wallet it goes back into the
        customer's wallet at once (`409 conflict` when the account is
        deleted). A full refund makes the payment and invoice `refunded`.
        The subscription is not changed (cancel it separately).

        A payment held for `review` is **returned** instead: `amount_minor`
        must equal the amount received, the payment becomes `returned`, and
        the ledger and invoice are unchanged (the money was never applied).
        Accepts `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `paymentID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `amount_minor` | integer | yes |  |
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/payments/0193c2f4-7160-7757-81d4-efd0f07591fe/refund" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "amount_minor": 50000,
  "reason": "Requested by the account holder"
}'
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
    "failed_at": null,
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "provider_ref": "BKASH-TRX-8F3K2Q",
    "review_reason": null,
    "received_minor": 50000,
    "received_currency": "BDT",
    "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
    "updated_at": "2026-12-11T09:30:00Z",
    "events": [
      {
        "id": 1,
        "provider_event_id": "evt_8f3k2q7m",
        "type": "payment.succeeded",
        "received_at": "2026-12-11T09:30:00Z",
        "processed_at": "2026-12-11T09:30:00Z",
        "outcome": "succeeded"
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
| `503 Service Unavailable` | `payment_provider_unavailable`: no payment provider is configured, or the provider failed. Has `Retry-After`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The wallets in numbers

`GET /api/v1/admin/wallet/summary`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminWalletSummary` |

Permission: `payments:read`. How many top-ups wait, what all wallets
hold together, and the top-ups credited today and this month
(Asia/Dhaka).

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/wallet/summary" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The summary.

```json
{
  "data": {
    "pending_topups": 1,
    "pending_minor": 50000,
    "balance_minor": 50000,
    "topped_up_today_minor": 50000,
    "topped_up_month_minor": 50000,
    "currency": "BDT"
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

## Where customers send money

`GET /api/v1/admin/wallet/settings`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminGetWalletSettings` |

Permission: `payments:read`.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/wallet/settings" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The settings.

```json
{
  "data": {
    "bkash_number": "example bkash number",
    "nagad_number": "example nagad number",
    "updated_at": "2026-12-11T09:30:00Z",
    "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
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

## Set where customers send money

`PUT /api/v1/admin/wallet/settings`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:write` |
| Operation ID | `adminSetWalletSettings` |

Permission: `payments:write`.
Replaces both numbers; `null` takes the method off offer. The audit log
records the old and the new numbers.

A wrong number sends customers' money to a stranger, so the caller
confirms with their password and an authenticator code (`401
invalid_credentials`, `invalid_mfa_code`); a session started with a
passkey needs only the password. `updated_at` is the one of
the settings that were read: `409 conflict` if they changed since.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `bkash_number` | string, nullable | yes |  |
| `nagad_number` | string, nullable | yes |  |
| `updated_at` | string (date-time), nullable | yes |  |
| `password` | string (password) | yes |  |
| `code` | string | no | An authenticator or recovery code. Required unless the session was started with a passkey. |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/wallet/settings" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "bkash_number": "01712345678",
  "nagad_number": "01812345678",
  "updated_at": "2026-12-11T09:30:00Z",
  "password": "correct horse battery staple",
  "code": "123456"
}'
```

### Example response

`200 OK` (`application/json`): The settings.

```json
{
  "data": {
    "bkash_number": "example bkash number",
    "nagad_number": "example nagad number",
    "updated_at": "2026-12-11T09:30:00Z",
    "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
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
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List top-ups

`GET /api/v1/admin/wallet/topups`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminListWalletTopups` |

Permission: `payments:read`. Newest first.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `status` | query | enum: `pending`, `approved`, `rejected`, `cancelled` | no |  |
| `user_id` | query | string (uuid) | no |  |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/wallet/topups" \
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
      "created_at": "2026-12-11T09:30:00Z",
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "user_email": "customer@example.com",
      "user_card_last4": "example user card last4",
      "balance_minor": 50000,
      "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
      "decided_by": "01936517-5f67-711d-8a71-12010145e731"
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

## Approve a top-up

`POST /api/v1/admin/wallet/topups/{topupID}/approve`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:write` |
| Operation ID | `adminApproveWalletTopup` |

Permission: `payments:write`.
Credits the amount to the customer's wallet, once. Check the TrxID and
the amount in the bKash or Nagad account first: the Core cannot.

`409` `conflict`: no longer pending, or the account is deleted. `409`
`reference_already_used`: used for a manual payment meanwhile. `409`
`wallet_limit_reached`: the balance would pass its limit. Not for your
own account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `topupID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/wallet/topups/0193adc2-3bb0-7472-848e-b6d2951f62f9/approve" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The top-up, approved.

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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "user_email": "customer@example.com",
    "user_card_last4": "example user card last4",
    "balance_minor": 50000,
    "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
    "decided_by": "01936517-5f67-711d-8a71-12010145e731"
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
| `409 Conflict` | `insufficient_balance`, `wallet_limit_reached`, `price_changed`, `reference_already_used`, `device_limit_reached` or `conflict`, as the endpoint's description says. No balance changed. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Reject a top-up

`POST /api/v1/admin/wallet/topups/{topupID}/reject`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:write` |
| Operation ID | `adminRejectWalletTopup` |

Permission: `payments:write`.
No balance changes. The customer is told, with the reason. `409` if it is
no longer pending. Not for your own account.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `topupID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes | Shown to the customer. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/wallet/topups/0193adc2-3bb0-7472-848e-b6d2951f62f9/reject" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The top-up, rejected.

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
    "created_at": "2026-12-11T09:30:00Z",
    "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "user_email": "customer@example.com",
    "user_card_last4": "example user card last4",
    "balance_minor": 50000,
    "recorded_by": "0193c76f-7752-70ec-8886-d5817f33fdb2",
    "decided_by": "01936517-5f67-711d-8a71-12010145e731"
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

## List invoices

`GET /api/v1/admin/invoices`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminListInvoices` |

Permission: `payments:read`. Newest first.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `user_id` | query | string (uuid) | no |  |
| `status` | query | enum: `open`, `paid`, `void`, `refunded` | no |  |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/invoices" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## One invoice

`GET /api/v1/admin/invoices/{invoiceID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminGetInvoice` |

Permission: `payments:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `invoiceID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/invoices/0193c8f2-a448-7860-8389-2efcea8536c7" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The money ledger

`GET /api/v1/admin/transactions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminListTransactions` |

Permission: `payments:read`. Newest first.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `user_id` | query | string (uuid) | no |  |
| `before` | query | integer | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/transactions" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
