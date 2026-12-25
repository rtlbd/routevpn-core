<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: scratch cards

Card batches (creation, two-person approval, export, PDF), single cards and card statistics.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/card-stats` | [Card manager statistics](#card-manager-statistics) |
| `GET` | `/api/v1/admin/card-batches` | [List card batches](#list-card-batches) |
| `POST` | `/api/v1/admin/card-batches` | [Create a batch of scratch cards](#create-a-batch-of-scratch-cards) |
| `GET` | `/api/v1/admin/card-batches/{batchID}` | [A card batch](#a-card-batch) |
| `POST` | `/api/v1/admin/card-batches/{batchID}/approve` | [Approve a staff card batch](#approve-a-staff-card-batch) |
| `POST` | `/api/v1/admin/card-batches/{batchID}/suspend` | [Suspend a card batch](#suspend-a-card-batch) |
| `POST` | `/api/v1/admin/card-batches/{batchID}/reactivate` | [Reactivate a suspended card batch](#reactivate-a-suspended-card-batch) |
| `POST` | `/api/v1/admin/card-batches/{batchID}/remove` | [Remove a card batch](#remove-a-card-batch) |
| `POST` | `/api/v1/admin/card-batches/{batchID}/export` | [Export the batch's unused cards again](#export-the-batchs-unused-cards-again) |
| `GET` | `/api/v1/admin/cards` | [List cards](#list-cards) |
| `POST` | `/api/v1/admin/cards/reset` | [Reset a card, by number](#reset-a-card-by-number) |
| `POST` | `/api/v1/admin/cards/{cardID}/reset` | [Reset a card, by ID](#reset-a-card-by-id) |
| `POST` | `/api/v1/admin/cards/{cardID}/reveal` | [Show a card's full number](#show-a-cards-full-number) |
| `POST` | `/api/v1/admin/cards/{cardID}/suspend` | [Suspend one card](#suspend-one-card) |
| `POST` | `/api/v1/admin/cards/{cardID}/reactivate` | [Reactivate one card](#reactivate-one-card) |

## Card manager statistics

`GET /api/v1/admin/card-stats`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:read` |
| Operation ID | `adminCardStats` |

Permission: `cards:read`. Batches and cards by state (not active, active, expired, pending approval, suspended), over batches that were not removed.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `reseller_id` | query | string | no | A reseller's UUID, or `staff`. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/card-stats" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List card batches

`GET /api/v1/admin/card-batches`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:read` |
| Operation ID | `adminListCardBatches` |

Permission: `cards:read`. With card counts by state, the plan and the reseller.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `reseller_id` | query | string | no | A reseller's UUID, or `staff` for batches no reseller bought. |
| `status` | query | enum: `pending`, `active`, `suspended`, `removed` | no | Default: every batch that was not removed. `pending`: staff batches waiting for approval. |
| `q` | query | string | no | Part of the batch name. |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/card-batches" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Create a batch of scratch cards

`POST /api/v1/admin/card-batches`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminCreateCardBatch` |

Permission: `cards:write`. Creates `count` cards for an active plan, in one transaction (all or none). With `reseller_id` the batch is the reseller's and its wholesale price is debited from the reseller's wallet (also needs `resellers:write`). A staff batch (no `reseller_id`) is created `pending`: its cards can be neither activated nor redeemed until another administrator approves it (`POST /admin/card-batches/{batchID}/approve`); a reseller's batch is approved when it is made, and so is the staff batch of a holder of `cards:approve_own` (superadmin; `self_approved`, audited, ADR-0041). Cards never expire with their batch. The numbers are stored only as a keyed hash and sealed (AES-GCM); this endpoint does not accept `Idempotency-Key`, so they are never kept in a replay store. A reseller's batch takes a `reference` instead: the same order with the same reference answers `200` with the batch bought the first time and debits nothing. `numbers` then holds only the cards that are still unused, and counts as an export. The same reference with another name, plan or count is `409 conflict`. The batch's unused cards can be downloaded again with `POST /admin/card-batches/{batchID}/export`.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |
| `plan_id` | string (uuid) | yes |  |
| `count` | integer | yes |  |
| `reseller_id` | string (uuid) | no | Issue the batch to this reseller: its wholesale price is debited from the reseller's wallet (needs resellers:write too). |
| `reference` | string | no | Only with `reseller_id`. A name for the order, unique among the reseller's, so that repeating it is not paid twice. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/card-batches" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "December retail",
  "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
  "count": 10,
  "reseller_id": "0193e138-4bfc-7370-886a-f6e6ea03790b",
  "reference": "BKASH-TRX-8F3K2Q"
}'
```

### Example response

`200 OK` (`application/json`): The `reference` was used before. The earlier batch with its cards that are still unused; nothing was debited.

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
      "api_key_id": "01930236-75f0-775c-877c-34d04ce21d89",
      "description": "Monthly plan, 2 devices",
      "created_at": "2026-12-11T09:30:00Z",
      "plan_name": "Monthly 2 devices",
      "customer_email": "customer@example.com",
      "card_batch_name": "Example"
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
      "api_key_id": "01930236-75f0-775c-877c-34d04ce21d89",
      "description": "Monthly plan, 2 devices",
      "created_at": "2026-12-11T09:30:00Z",
      "plan_name": "Monthly 2 devices",
      "customer_email": "customer@example.com",
      "card_batch_name": "Example"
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
| `409 Conflict` | `insufficient_balance`, `conflict` (archived plan, plan not offered to the reseller), or `forbidden`-like reseller states. |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## A card batch

`GET /api/v1/admin/card-batches/{batchID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:read` |
| Operation ID | `adminGetCardBatch` |

Permission: `cards:read`. Card counts by state; list its cards with `GET /admin/cards?batch_id=`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batchID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Approve a staff card batch

`POST /api/v1/admin/card-batches/{batchID}/approve`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminApproveCardBatch` |

Permission: `cards:write`. Makes a pending staff batch's cards usable. A second administrator must approve it: `403` (`forbidden`) for the administrator who created it, unless they hold `cards:approve_own` (superadmin; the batch is then `self_approved`, ADR-0041). `409` if it is approved already or removed. To reject a pending batch, remove it. Audited (`admin.card_batch_approved`).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batchID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5/approve" \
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Suspend a card batch

`POST /api/v1/admin/card-batches/{batchID}/suspend`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminSuspendCardBatch` |

Permission: `cards:write`. Its unused cards cannot be activated or redeemed until it is reactivated; activated cards keep working. `409` if it is suspended already, pending approval or removed.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batchID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5/suspend" \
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Reactivate a suspended card batch

`POST /api/v1/admin/card-batches/{batchID}/reactivate`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminReactivateCardBatch` |

Permission: `cards:write`. `409` if it is not suspended or was removed.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batchID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5/reactivate" \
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Remove a card batch

`POST /api/v1/admin/card-batches/{batchID}/remove`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminRemoveCardBatch` |

Permission: `cards:write`. Soft removal: unused cards stop working for good, the batch leaves the default listings and the statistics, and every record (cards, redemptions, subscriptions, wallet purchases) is kept. Not reversible. A reseller's batch is not refunded. Removing a pending batch rejects it.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `batchID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5/remove" \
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Export the batch's unused cards again

`POST /api/v1/admin/card-batches/{batchID}/export`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminExportCards` |

Permission: `cards:write` (whoever holds the numbers can use them). The numbers of the batch's cards that are not active (never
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
curl -sS -X POST "$API/api/v1/admin/card-batches/0193e609-c4b5-7daf-8126-d356f41951d5/export" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List cards

`GET /api/v1/admin/cards`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:read` |
| Operation ID | `adminListCards` |

Permission: `cards:read`. States and last digits, never numbers.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `reseller_id` | query | string | no | A reseller's UUID, or `staff` for batches no reseller bought. |
| `batch_id` | query | string (uuid) | no |  |
| `status` | query | enum: `not_active`, `active`, `expired`, `pending`, `suspended`, `removed` | no | Default: every state; cards of removed batches only with batch_id or status=removed. |
| `q` | query | string | no | A full 12-digit card number, or its last 1-4 digits. |
| `serial` | query | integer | no | The serial printed on a card (#00042 is 42); with batch_id, one card. |
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/cards" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Reset a card, by number

`POST /api/v1/admin/cards/reset`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminResetCard` |

Permission: `cards:write`. For a customer who lost the device a card is bound to (ADR-0031):
the card account's devices are revoked (their peers are removed), its
sessions end, and the card can be activated once more on a new
device, keeping the account and its subscription. An unused card is
`404`; a card an e-mail account redeemed as a renewal, a suspended card, or one whose subscription is not current (ended or suspended), is `409`. Rate
limit: 60 per hour per caller.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `code` | string | yes |  |
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/cards/reset" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Reset a card, by ID

`POST /api/v1/admin/cards/{cardID}/reset`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminResetCardByID` |

Permission: `cards:write`. For a customer who lost the device a card is bound to (ADR-0031):
the card account's devices are revoked (their peers are removed), its
sessions end, and the card can be activated once more on a new
device, keeping the account and its subscription. An unused card is
`404`; a card an e-mail account redeemed as a renewal, a suspended card, or one whose subscription is not current (ended or suspended), is `409`. Rate
limit: 60 per hour per caller.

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
curl -sS -X POST "$API/api/v1/admin/cards/0193bbd0-b456-7114-8bbb-f39bf6ef7f69/reset" \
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Show a card's full number

`POST /api/v1/admin/cards/{cardID}/reveal`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:reveal` |
| Operation ID | `adminRevealCard` |

Permission: `cards:reveal` (superadmin and admin; ADR-0041). The full
12-digit number of one card, whatever its state (active cards
included), for support. A reason is optional (ADR-0041, amended):
the body may be empty, `{}` or `{"reason": "..."}`. Every reveal is
audited (`admin.card_revealed`, with the reason when one was given,
never the number) and counted on the card (`revealed_at`,
`revealed_by`, `reveal_count`). Rate limit: 20 per hour per administrator (fails
closed). `409` for a card made before numbers were sealed
(`number_kept` false). The answer is sent with
`Cache-Control: no-store`, is never idempotent-cached, and must not
be kept by a client.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `cardID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | no | Optional; recorded in the audit entry. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/cards/0193bbd0-b456-7114-8bbb-f39bf6ef7f69/reveal" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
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
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Suspend one card

`POST /api/v1/admin/cards/{cardID}/suspend`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminSuspendCard` |

Permission: `cards:write` (ADR-0041). The card can be neither
activated, redeemed nor used to sign in, and cannot be reset. If it
was activated or redeemed and its subscription is active, the
subscription is suspended too and the account's VPN peers are
revoked (that also needs `subscriptions:write` and the right to
manage the account; the period keeps running). `409` if the card is
suspended already, or is an unused card of a removed batch. Audited
(`admin.card_suspended`).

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
curl -sS -X POST "$API/api/v1/admin/cards/0193bbd0-b456-7114-8bbb-f39bf6ef7f69/suspend" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The card.

```json
{
  "data": {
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

## Reactivate one card

`POST /api/v1/admin/cards/{cardID}/reactivate`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `cards:write` |
| Operation ID | `adminReactivateCard` |

Permission: `cards:write` (ADR-0041). Lifts the card's suspension. If
suspending the card suspended its subscription and that subscription
is still suspended, it is reactivated as well (or ends, if its period
ran out meanwhile). `409` if the card is not suspended. Audited
(`admin.card_reactivated`).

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
curl -sS -X POST "$API/api/v1/admin/cards/0193bbd0-b456-7114-8bbb-f39bf6ef7f69/reactivate" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The card.

```json
{
  "data": {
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
