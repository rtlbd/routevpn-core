<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: accounts, roles and audit

Staff management of accounts (including per-customer prices), roles and permissions, and the audit log.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/users` | [Search accounts](#search-accounts) |
| `POST` | `/api/v1/admin/users` | [Create a user](#create-a-user) |
| `GET` | `/api/v1/admin/users/{userID}` | [Get an account](#get-an-account) |
| `PATCH` | `/api/v1/admin/users/{userID}` | [Update an account's profile or metadata](#update-an-accounts-profile-or-metadata) |
| `DELETE` | `/api/v1/admin/users/{userID}` | [Delete (anonymise) an account](#delete-anonymise-an-account) |
| `POST` | `/api/v1/admin/users/{userID}/suspend` | [Suspend an account](#suspend-an-account) |
| `POST` | `/api/v1/admin/users/{userID}/reactivate` | [Lift a suspension](#lift-a-suspension) |
| `GET` | `/api/v1/admin/users/{userID}/roles` | [Get an account's roles](#get-an-accounts-roles) |
| `PUT` | `/api/v1/admin/users/{userID}/roles` | [Replace an account's roles](#replace-an-accounts-roles) |
| `GET` | `/api/v1/admin/users/{userID}/sessions` | [List an account's active sessions](#list-an-accounts-active-sessions) |
| `DELETE` | `/api/v1/admin/users/{userID}/sessions` | [Sign an account out everywhere](#sign-an-account-out-everywhere) |
| `GET` | `/api/v1/admin/roles` | [List roles](#list-roles) |
| `POST` | `/api/v1/admin/roles` | [Create a custom role](#create-a-custom-role) |
| `GET` | `/api/v1/admin/roles/{roleID}` | [Get a role](#get-a-role) |
| `PATCH` | `/api/v1/admin/roles/{roleID}` | [Update a custom role](#update-a-custom-role) |
| `DELETE` | `/api/v1/admin/roles/{roleID}` | [Delete a custom role](#delete-a-custom-role) |
| `GET` | `/api/v1/admin/permissions` | [List the permission catalogue](#list-the-permission-catalogue) |
| `GET` | `/api/v1/admin/audit-logs` | [Search the audit log](#search-the-audit-log) |
| `GET` | `/api/v1/admin/users/{userID}/devices` | [List a user's devices](#list-a-users-devices) |
| `GET` | `/api/v1/admin/users/{userID}/wallet` | [An account's wallet](#an-accounts-wallet) |
| `GET` | `/api/v1/admin/users/{userID}/wallet/auto-renew` | [Automatic renewal of an account's plan](#automatic-renewal-of-an-accounts-plan) |
| `GET` | `/api/v1/admin/users/{userID}/wallet/transactions` | [An account's wallet ledger](#an-accounts-wallet-ledger) |
| `POST` | `/api/v1/admin/users/{userID}/wallet/topups` | [Add money to an account's wallet](#add-money-to-an-accounts-wallet) |
| `POST` | `/api/v1/admin/users/{userID}/wallet/adjust` | [Correct an account's wallet](#correct-an-accounts-wallet) |
| `GET` | `/api/v1/admin/users/{userID}/prices` | [A customer's own prices](#a-customers-own-prices) |
| `PUT` | `/api/v1/admin/users/{userID}/prices/{planID}` | [Set a customer's own price for a plan](#set-a-customers-own-price-for-a-plan) |
| `DELETE` | `/api/v1/admin/users/{userID}/prices/{planID}` | [Remove a customer's own price](#remove-a-customers-own-price) |
| `GET` | `/api/v1/admin/users/{userID}/usage` | [A user's traffic](#a-users-traffic) |

## Search accounts

`GET /api/v1/admin/users`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `users:read` |
| Operation ID | `adminSearchUsers` |

Permission: `users:read`. Newest first, cursor-paginated.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `email_prefix` | query | string | no | Case-insensitive prefix of the e-mail address. |
| `status` | query | enum: `pending_verification`, `active`, `suspended`, `deleted` | no |  |
| `created_after` | query | string (date-time) | no | Inclusive lower bound (RFC 3339). |
| `created_before` | query | string (date-time) | no | Exclusive upper bound (RFC 3339). |
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): One page of accounts.

```json
{
  "data": [
    {
      "id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "kind": "email",
      "email": "customer@example.com",
      "email_verified_at": "2026-12-11T09:30:00Z",
      "status": "pending_verification",
      "display_name": "Rahim Uddin",
      "locale": "bn",
      "timezone": "Asia/Dhaka",
      "metadata": {},
      "has_password": false,
      "last_login_at": "2026-12-11T09:28:41Z",
      "suspended_at": null,
      "suspended_reason": null,
      "deleted_at": null,
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z",
      "card": {
        "id": "0193ea39-da1e-7986-8f74-693b98c60983",
        "serial": 100001,
        "hint": "1234",
        "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
        "batch_name": "December retail"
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Create a user

`POST /api/v1/admin/users`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `users:create` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminInviteUser` |

Permission: `users:create`. Creates an account (role `customer`) in
one of two ways (ADR-0045):

- **With `password`**: the account is `active` at once and can sign
  in; its address counts as confirmed (`email_verified_at` set), on
  the caller's word. No e-mail is sent about the password: the
  caller hands the sign-in details to the user. The password follows
  the usual rules (12 to 128 characters, not the address, not a
  common password).
- **Without `password`**: as before, an account without a password
  and an invitation link (valid 72 hours) to choose one with
  `POST /api/v1/auth/reset-password`.

`name` sets the profile's display name. `plan` (only with
`password`) starts the account on a plan in the same transaction:
`sale: paid` records a payment received by other means, exactly like
`POST /api/v1/admin/payments` (permission `payments:write`; invoice,
receipt; `currency` and a unique `reference` required), and
`sale: free` grants it like `POST /api/v1/admin/subscriptions`
(permission `subscriptions:write`; optional `reason`). If any part
fails (a taken address, a missing permission, no price in that
currency, a reference already used) nothing is created. Audited as
`admin.user_created` with `method` (`password` or `invite`), plus the
payment or grant's own entry. Accepts `Idempotency-Key` (a retried
paid sale is not recorded twice); the password is never logged or
returned, and the idempotency store keeps only a keyed hash of the
request.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `email` | string | yes |  |
| `name` | string | no | The display name. |
| `password` | string | no | 12–128 characters (at most 1024 bytes), not blank, no control characters, not one repeated character, not the e-mail address or its local part. |
| `plan` | object | no | A plan to start now. Needs `password`. |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/users" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "email": "customer@example.com",
  "name": "Example",
  "password": "correct horse battery staple",
  "plan": {
    "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
    "sale": "paid",
    "currency": "BDT",
    "reference": "BKASH-TRX-8F3K2Q",
    "note": "Paid in cash at the Dhaka office",
    "reason": "Requested by the account holder"
  }
}'
```

### Example response

`201 Created` (`application/json`): Account created (with its plan when asked), or created and invitation queued.

```json
{
  "data": {
    "id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "kind": "email",
    "email": "customer@example.com",
    "email_verified_at": "2026-12-11T09:30:00Z",
    "status": "pending_verification",
    "display_name": "Rahim Uddin",
    "locale": "bn",
    "timezone": "Asia/Dhaka",
    "metadata": {},
    "has_password": false,
    "last_login_at": "2026-12-11T09:28:41Z",
    "suspended_at": null,
    "suspended_reason": null,
    "deleted_at": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "card": {
      "id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "serial": 100001,
      "hint": "1234",
      "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
      "batch_name": "December retail"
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
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get an account

`GET /api/v1/admin/users/{userID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `users:read` |
| Operation ID | `adminGetUser` |

Permission: `users:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The account.

```json
{
  "data": {
    "id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "kind": "email",
    "email": "customer@example.com",
    "email_verified_at": "2026-12-11T09:30:00Z",
    "status": "pending_verification",
    "display_name": "Rahim Uddin",
    "locale": "bn",
    "timezone": "Asia/Dhaka",
    "metadata": {},
    "has_password": false,
    "last_login_at": "2026-12-11T09:28:41Z",
    "suspended_at": null,
    "suspended_reason": null,
    "deleted_at": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "card": {
      "id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "serial": 100001,
      "hint": "1234",
      "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
      "batch_name": "December retail"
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

## Update an account's profile or metadata

`PATCH /api/v1/admin/users/{userID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `users:write` |
| Operation ID | `adminUpdateUser` |

Permission: `users:write`. `metadata` replaces the whole object
(at most 16 KiB; send `{}` to clear it). Not allowed on your own
account or on a more privileged one.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `display_name` | string, nullable | no |  |
| `locale` | string | no |  |
| `timezone` | string | no |  |
| `metadata` | object | no | Replaces the whole metadata object; `null` is rejected. |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "display_name": "Rahim Uddin",
  "locale": "bn",
  "timezone": "Asia/Dhaka",
  "metadata": {}
}'
```

### Example response

`200 OK` (`application/json`): The account.

```json
{
  "data": {
    "id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "kind": "email",
    "email": "customer@example.com",
    "email_verified_at": "2026-12-11T09:30:00Z",
    "status": "pending_verification",
    "display_name": "Rahim Uddin",
    "locale": "bn",
    "timezone": "Asia/Dhaka",
    "metadata": {},
    "has_password": false,
    "last_login_at": "2026-12-11T09:28:41Z",
    "suspended_at": null,
    "suspended_reason": null,
    "deleted_at": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "card": {
      "id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "serial": 100001,
      "hint": "1234",
      "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
      "batch_name": "December retail"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Delete (anonymise) an account

`DELETE /api/v1/admin/users/{userID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `users:delete` |
| Operation ID | `adminDeleteUser` |

Permission: `users:delete`. Irreversible: signs the account out
everywhere, removes credentials and roles, and anonymises personal
data. The row is kept (status `deleted`) for referential integrity.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Account deleted. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Suspend an account

`POST /api/v1/admin/users/{userID}/suspend`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `users:suspend` |
| Operation ID | `adminSuspendUser` |

Permission: `users:suspend`. Signs the account out everywhere; it cannot sign in until reactivated.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/suspend" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "reason": "Requested by the account holder"
}'
```

### Example response

`200 OK` (`application/json`): The account.

```json
{
  "data": {
    "id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "kind": "email",
    "email": "customer@example.com",
    "email_verified_at": "2026-12-11T09:30:00Z",
    "status": "pending_verification",
    "display_name": "Rahim Uddin",
    "locale": "bn",
    "timezone": "Asia/Dhaka",
    "metadata": {},
    "has_password": false,
    "last_login_at": "2026-12-11T09:28:41Z",
    "suspended_at": null,
    "suspended_reason": null,
    "deleted_at": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "card": {
      "id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "serial": 100001,
      "hint": "1234",
      "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
      "batch_name": "December retail"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Lift a suspension

`POST /api/v1/admin/users/{userID}/reactivate`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `users:suspend` |
| Operation ID | `adminReactivateUser` |

Permission: `users:suspend`. The account returns to `active` (or `pending_verification` if never verified).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/reactivate" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The account.

```json
{
  "data": {
    "id": "0193ea39-da1e-7986-8f74-693b98c60983",
    "kind": "email",
    "email": "customer@example.com",
    "email_verified_at": "2026-12-11T09:30:00Z",
    "status": "pending_verification",
    "display_name": "Rahim Uddin",
    "locale": "bn",
    "timezone": "Asia/Dhaka",
    "metadata": {},
    "has_password": false,
    "last_login_at": "2026-12-11T09:28:41Z",
    "suspended_at": null,
    "suspended_reason": null,
    "deleted_at": null,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "card": {
      "id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "serial": 100001,
      "hint": "1234",
      "batch_id": "0193e609-c4b5-7daf-8126-d356f41951d5",
      "batch_name": "December retail"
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

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Get an account's roles

`GET /api/v1/admin/users/{userID}/roles`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:read` |
| Operation ID | `adminGetUserRoles` |

Permission: `roles:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/roles" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The account's role names.

```json
{
  "data": {
    "roles": [
      "support"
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

## Replace an account's roles

`PUT /api/v1/admin/users/{userID}/roles`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:assign` |
| Operation ID | `adminSetUserRoles` |

Permission: `roles:assign`. You must hold every permission the account
has now and every permission of the new role set, and you cannot change
your own roles. `[]` removes every role. A role set that carries any
permission needs the account to have two-factor authentication enabled
(`409 conflict` otherwise), so a staff account is never password-only.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `roles` | array of string | yes |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/roles" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "roles": [
    "support"
  ]
}'
```

### Example response

`200 OK` (`application/json`): The account's role names.

```json
{
  "data": {
    "roles": [
      "support"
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

## List an account's active sessions

`GET /api/v1/admin/users/{userID}/sessions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `sessions:read` |
| Operation ID | `adminListUserSessions` |

Permission: `sessions:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/sessions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Active sessions, newest first (at most 100).

```json
{
  "data": [
    {
      "id": "0193e0ca-fb70-7cc2-8895-56cbcbde871c",
      "created_at": "2026-12-11T09:30:00Z",
      "last_seen_at": "2026-12-11T09:28:41Z",
      "expires_at": "2027-01-10T09:30:00Z",
      "user_agent": "RouteVPN/1.4.2 (Android 15)",
      "ip": "203.0.113.24",
      "country": "BD",
      "city": "Dhaka",
      "last_ip": "example last ip",
      "last_country": "BD",
      "last_city": "example last city",
      "last_location_at": "2026-12-11T09:28:41Z",
      "current": false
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

## Sign an account out everywhere

`DELETE /api/v1/admin/users/{userID}/sessions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `sessions:revoke` |
| Operation ID | `adminRevokeUserSessions` |

Permission: `sessions:revoke`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/sessions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Number of sessions revoked.

```json
{
  "data": {
    "revoked": 0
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

## List roles

`GET /api/v1/admin/roles`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:read` |
| Operation ID | `adminListRoles` |

Permission: `roles:read`. System roles first.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/roles" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Every role.

```json
{
  "data": [
    {
      "id": "0193c96a-603a-7e0c-84da-2c94780c70ad",
      "name": "support",
      "description": "Monthly plan, 2 devices",
      "is_system": false,
      "permissions": [
        "users:read"
      ],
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

## Create a custom role

`POST /api/v1/admin/roles`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:write` |
| Operation ID | `adminCreateRole` |

Permission: `roles:write`. You must hold every permission you grant.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |
| `description` | string | no |  |
| `permissions` | array of PermissionName | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/roles" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "support_lead",
  "description": "Monthly plan, 2 devices",
  "permissions": [
    "users:read"
  ]
}'
```

### Example response

`201 Created` (`application/json`): Role created.

```json
{
  "data": {
    "id": "0193c96a-603a-7e0c-84da-2c94780c70ad",
    "name": "support",
    "description": "Monthly plan, 2 devices",
    "is_system": false,
    "permissions": [
      "users:read"
    ],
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

## Get a role

`GET /api/v1/admin/roles/{roleID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:read` |
| Operation ID | `adminGetRole` |

Permission: `roles:read`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `roleID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/roles/0193c96a-603a-7e0c-84da-2c94780c70ad" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The role.

```json
{
  "data": {
    "id": "0193c96a-603a-7e0c-84da-2c94780c70ad",
    "name": "support",
    "description": "Monthly plan, 2 devices",
    "is_system": false,
    "permissions": [
      "users:read"
    ],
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

## Update a custom role

`PATCH /api/v1/admin/roles/{roleID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:write` |
| Operation ID | `adminUpdateRole` |

Permission: `roles:write`. System roles cannot be changed. You must
hold every permission of the role before and after the change.
`permissions` replaces the whole set.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `roleID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `description` | string | no |  |
| `permissions` | array of PermissionName | no |  |

### Example request

```bash
curl -sS -X PATCH "$API/api/v1/admin/roles/0193c96a-603a-7e0c-84da-2c94780c70ad" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "description": "Monthly plan, 2 devices",
  "permissions": [
    "users:read"
  ]
}'
```

### Example response

`200 OK` (`application/json`): The role.

```json
{
  "data": {
    "id": "0193c96a-603a-7e0c-84da-2c94780c70ad",
    "name": "support",
    "description": "Monthly plan, 2 devices",
    "is_system": false,
    "permissions": [
      "users:read"
    ],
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

## Delete a custom role

`DELETE /api/v1/admin/roles/{roleID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:write` |
| Operation ID | `adminDeleteRole` |

Permission: `roles:write`. Refused (`409`) while the role is assigned or for system roles.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `roleID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/roles/0193c96a-603a-7e0c-84da-2c94780c70ad" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Role deleted. No body.

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List the permission catalogue

`GET /api/v1/admin/permissions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `roles:read` |
| Operation ID | `adminListPermissions` |

Permission: `roles:read`.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/permissions" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Every permission.

```json
{
  "data": [
    {
      "name": "users:read",
      "description": "Monthly plan, 2 devices"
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

## Search the audit log

`GET /api/v1/admin/audit-logs`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `audit:read` |
| Operation ID | `adminListAuditLogs` |

Permission: `audit:read`. Newest first, cursor-paginated (default page
size 50). The log is append-only and hash-chained; sensitive metadata
keys are redacted when written.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `actor_id` | query | string (uuid) | no |  |
| `action` | query | string | no |  |
| `target_type` | query | string | no |  |
| `target_id` | query | string | no |  |
| `from` | query | string (date-time) | no | Inclusive lower bound (RFC 3339). |
| `to` | query | string (date-time) | no | Exclusive upper bound (RFC 3339). |
| `cursor` | query | string | no | Opaque pagination cursor returned as `meta.pagination.next_cursor`. |
| `limit` | query | integer | no |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/audit-logs" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): One page of audit entries.

```json
{
  "data": [
    {
      "id": 1,
      "occurred_at": "2026-12-11T09:30:00Z",
      "actor_type": "user",
      "actor_id": "0193905d-7eff-7cfa-813b-61d230764eac",
      "action": "admin.user_suspended",
      "target_type": "node",
      "target_id": "01939358-63e3-7a92-8975-62d07c5d4b99",
      "request_id": "286a0563953b490715ac106be32fab1b",
      "correlation_id": "286a0563953b490715ac106be32fab1b",
      "client_ip": "203.0.113.24",
      "client_country": "BD",
      "client_city": "Dhaka",
      "user_agent": "RouteVPN/1.4.2 (Android 15)",
      "metadata": {}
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## List a user's devices

`GET /api/v1/admin/users/{userID}/devices`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `devices:read` |
| Operation ID | `adminListUserDevices` |

Permission: `devices:read`. Default: every status. When the user
holds a permission the caller lacks, `last_ip`, `last_via_node`,
`last_country`, `last_city` and `last_location_at` are null
(ADR-0049); the caller's own devices always show them.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `status` | query | enum: `active`, `revoked`, `all` | no |  |
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/devices" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The user's devices.

```json
{
  "data": [
    {
      "id": "01933f9c-8cda-7f36-8a2d-55fefb8d778a",
      "name": "Pixel 9",
      "platform": "android",
      "app_version": "1.4.2",
      "status": "active",
      "public_key": "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
      "key_id": "01937cab-6fa3-76ff-86e1-0ccc3e8e8551",
      "key_created_at": "2026-12-11T09:30:00Z",
      "private_key_stored": false,
      "last_seen_at": "2026-12-11T09:28:41Z",
      "last_ip": "example last ip",
      "last_via_node": false,
      "last_country": "BD",
      "last_city": "Dhaka",
      "last_location_at": "2026-12-11T09:28:41Z",
      "vpn_ip": "203.0.113.24",
      "vpn_country": "BD",
      "vpn_seen_at": "2026-12-11T09:28:41Z",
      "revoked_at": null,
      "revoked_reason": null,
      "created_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z",
      "user_id": "0193ea39-da1e-7986-8f74-693b98c60983",
      "revoked_by": null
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

## An account's wallet

`GET /api/v1/admin/users/{userID}/wallet`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminGetUserWallet` |

Permission: `payments:read`. Balance 0 for an account without a wallet
yet.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/wallet" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The wallet.

```json
{
  "data": {
    "balance_minor": 50000,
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Automatic renewal of an account's plan

`GET /api/v1/admin/users/{userID}/wallet/auto-renew`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminGetUserAutoRenew` |

Permission: `payments:read`. As the customer sees it (ADR-0055). Only
the customer can change it.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/wallet/auto-renew" \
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## An account's wallet ledger

`GET /api/v1/admin/users/{userID}/wallet/transactions`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:read` |
| Operation ID | `adminUserWalletTransactions` |

Permission: `payments:read`. Newest first, with who acted.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | integer | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/wallet/transactions" \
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
      "created_at": "2026-12-11T09:30:00Z",
      "description": "Monthly plan, 2 devices",
      "reference": "BKASH-TRX-8F3K2Q",
      "actor_id": "0193905d-7eff-7cfa-813b-61d230764eac",
      "actor_email": "customer@example.com"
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

## Add money to an account's wallet

`POST /api/v1/admin/users/{userID}/wallet/topups`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminTopUpUserWallet` |

Permission: `payments:write`.
Records money staff received and credits it at once, as an approved
top-up. `reference` is the TrxID, bank transfer ID or receipt number;
one already submitted by anybody or used for a manual payment is `409
reference_already_used`. The limits of a customer's own top-up apply, and `409 wallet_limit_reached`
when the balance would pass its limit. Not for your own account. Accepts
`Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `userID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `method` | enum: `bkash`, `nagad`, `bank`, `cash` | yes | `bank` and `cash`: recorded by staff only. |
| `amount_minor` | integer | yes |  |
| `reference` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/wallet/topups" \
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

`201 Created` (`application/json`): The top-up, approved.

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
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Correct an account's wallet

`POST /api/v1/admin/users/{userID}/wallet/adjust`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `payments:write` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminAdjustUserWallet` |

Permission: `payments:write`.
Signed correction (not 0). The balance never goes below zero (`409
insufficient_balance`) nor, for a positive one, above its limit (`409
wallet_limit_reached`). The reason is recorded in the audit log and is
not shown to the customer. Not for your own account. Accepts
`Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |
| `userID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `amount_minor` | integer | yes |  |
| `reason` | string | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/wallet/adjust" \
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
    "kind": "topup",
    "amount_minor": 50000,
    "balance_after": 0,
    "currency": "BDT",
    "method": "bkash",
    "plan_name": "Monthly 2 devices",
    "invoice_id": "0193c8f2-a448-7860-8389-2efcea8536c7",
    "automatic": false,
    "created_at": "2026-12-11T09:30:00Z",
    "description": "Monthly plan, 2 devices",
    "reference": "BKASH-TRX-8F3K2Q",
    "actor_id": "0193905d-7eff-7cfa-813b-61d230764eac",
    "actor_email": "customer@example.com"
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
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## A customer's own prices

`GET /api/v1/admin/users/{userID}/prices`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `plans:read` |
| Operation ID | `adminCustomerPrices` |

Permission: `plans:read`. A customer's own price overrides the plan's price for every invoice issued to them (their checkout and payments recorded by staff). Invoices already issued keep their amounts.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/prices" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Prices.

```json
{
  "data": [
    {
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_code": "example",
      "plan_name": "Monthly 2 devices",
      "currency": "BDT",
      "amount_minor": 50000,
      "default_minor": 50000,
      "updated_at": "2026-12-11T09:30:00Z",
      "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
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

## Set a customer's own price for a plan

`PUT /api/v1/admin/users/{userID}/prices/{planID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `plans:write` |
| Operation ID | `adminSetCustomerPrice` |

Permission: `plans:write`. Creates or changes the price; audited as `admin.customer_price_set`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `userID` | path | string (uuid) | yes |  |
| `planID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `currency` | string | yes |  |
| `amount_minor` | integer | yes |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/prices/01934cd2-7196-79d8-81b9-87c2dbcbe89c" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "currency": "BDT",
  "amount_minor": 50000
}'
```

### Example response

`200 OK` (`application/json`): The customer's prices after the change.

```json
{
  "data": [
    {
      "plan_id": "01934cd2-7196-79d8-81b9-87c2dbcbe89c",
      "plan_code": "example",
      "plan_name": "Monthly 2 devices",
      "currency": "BDT",
      "amount_minor": 50000,
      "default_minor": 50000,
      "updated_at": "2026-12-11T09:30:00Z",
      "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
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
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Remove a customer's own price

`DELETE /api/v1/admin/users/{userID}/prices/{planID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `plans:write` |
| Operation ID | `adminDeleteCustomerPrice` |

Permission: `plans:write`. The plan's price applies again; audited as `admin.customer_price_removed`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `currency` | query | string | yes |  |
| `userID` | path | string (uuid) | yes |  |
| `planID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/prices/01934cd2-7196-79d8-81b9-87c2dbcbe89c?currency=BDT" \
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

## A user's traffic

`GET /api/v1/admin/users/{userID}/usage`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `usage:read` |
| Operation ID | `adminUserUsage` |

Permission: `usage:read`. As `GET /api/v1/usage` for the user.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `from` | query | string (date) | no | First UTC day (default 29 days before `to`). |
| `to` | query | string (date) | no | Last UTC day (default today). |
| `userID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/users/0193ea39-da1e-7986-8f74-693b98c60983/usage" \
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
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
