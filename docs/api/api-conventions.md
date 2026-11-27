# API Conventions

The contract is in [openapi.yaml](openapi.yaml) (canonical:
`api/openapi/openapi.yaml`). Decisions: [ADR-0010](../architecture/architecture-decisions/0010-api-envelope-and-error-model.md).

## Base path and versioning

- Business endpoints: `/api/v1/…`. Admin endpoints: `/api/v1/admin/…`.
- Within v1, changes are additive only: new endpoints, new optional fields,
  new enum values documented as such. Clients must ignore unknown response
  fields.
- Breaking changes require `/api/v2`, with v1 kept alive for a published
  deprecation period. Deprecated operations are marked `deprecated: true`
  in OpenAPI and return a `Deprecation` header.

## Requests

- JSON bodies only: `Content-Type: application/json`. Anything else returns
  415 `unsupported_media_type`.
- Unknown fields return 422 `validation_failed` (prevents silent client
  typos and mass assignment).
- Bodies are limited by `HTTP_MAX_BODY_BYTES` (default 1 MiB, Nginx 1 MiB)
  and return 413 `payload_too_large`.
- Each request has a server deadline (`HTTP_REQUEST_TIMEOUT`, default 20s).
- Timestamps are RFC 3339 in UTC (`2026-11-24T08:00:00Z`). IDs are UUID
  strings. Money is an integer `amount_minor` plus `currency`.

## Responses

Success:

```json
{
  "data": { "id": "0193a4c2-…", "status": "active" },
  "meta": { "request_id": "6c5e1f0b9a7d4e2c8f3a1b0d9e8c7f6a" }
}
```

Collections:

```json
{
  "data": [ { "id": "…" } ],
  "meta": { "request_id": "…", "pagination": { "next_cursor": "eyJ…", "limit": 20 } }
}
```

Error ([error-codes.md](error-codes.md)):

```json
{
  "error": {
    "code": "validation_failed",
    "message": "request validation failed",
    "request_id": "6c5e1f0b9a7d4e2c8f3a1b0d9e8c7f6a",
    "details": [ { "field": "email", "reason": "is required" } ]
  }
}
```

- Clients branch on `error.code`. `message` is for humans and may change.
- Response objects are dedicated DTOs. Database models are never serialised directly.

## Pagination

Cursor-based: `?limit=1..100` (default 20 unless the endpoint says
otherwise; the audit log defaults to 50) and `?cursor=<opaque>`. The cursor
encodes the sort key of the last row (base64url JSON, not signed). Clients
must treat it as opaque and send it with the same filters. When
`next_cursor` is absent, there are no more pages. An out-of-range `limit` or
an invalid `cursor` returns 422 `validation_failed`. Small bounded lists
(roles, permissions, sessions) are not paginated and have no `pagination`
in `meta`.

## Filtering and sorting

Explicit, documented query parameters per endpoint (e.g. `?status=active`).
There is no generic query language. Sorting comes from a fixed list per
endpoint.

## Idempotency

POST endpoints that create resources or trigger side effects (connect, payment
checkout, voucher redemption) accept an `Idempotency-Key` header (8–200
chars, UUID recommended):

- The first request with a key is processed, and its status and body are
  stored for 24h, keyed by (principal, route, key).
- Repeating the request with the same key and body returns the stored
  response.
- Repeating with the same key and a different body returns 409 `conflict`.
- A request still in progress with the same key returns 409 `conflict` with
  `Retry-After`.

(Not implemented yet: no Phase 2 endpoint processes `Idempotency-Key`, and
the header is ignored if sent. It arrives with the first endpoint that needs
it. Records will be kept in PostgreSQL, not Valkey, because they
guard against duplicate side effects.)

## Authentication and authorization

`Authorization: Bearer <access_token>` ([authentication.md](authentication.md)).
Every operation in OpenAPI declares `security` (or `security: []` for
public endpoints). A missing or invalid access token returns 401
`unauthenticated`. A wrong password or code in the request body returns 401
`invalid_credentials` or `invalid_mfa_code` instead, and the access token
stays valid, so clients must branch on `error.code`
([error-codes.md](error-codes.md)). Insufficient permission returns 403
`forbidden`. Admin endpoints also require two-factor authentication on the
caller's account (403 `mfa_enrollment_required`), and refuse with 403
`forbidden` actions on the caller's own account or on an account holding
permissions the caller lacks. Resources of other accounts that the caller
may not see (e.g. another account's session) return 404 `not_found`, so
their existence is not revealed.

## Rate limiting

- Edge: Nginx 20 req/s per IP (burst 40), 50 concurrent connections per IP.
  Exceeding either returns 429 `rate_limited` with `Retry-After`.
- Application: per-account, per-address and per-IP limits for sensitive
  endpoints in Valkey (Phase 2: registration, login, MFA verification,
  refresh, e-mail and reset tokens, password and 2FA changes, account
  deletion; voucher redemption follows in Phase 6). They return the same 429
  format with `Retry-After` in whole seconds (rounded up, at least 1). They
  fail closed: when Valkey is unavailable the request is refused with 503
  `service_unavailable` and `Retry-After: 5`. Limits per endpoint:
  [endpoint-reference.md](endpoint-reference.md#common-rules).

## Headers

| Header | Direction | Notes |
|---|---|---|
| `X-Request-ID` | response | Always set. Assigned by Nginx (32 hex characters) or the API. Inbound values from clients are not trusted. |
| `WWW-Authenticate` | response | On 401 `unauthenticated`: `Bearer realm="routevpn"` (with `error="invalid_token"` when a token was rejected) |
| `X-Correlation-ID` | both | Optional inbound (validated). Propagated to jobs. |
| `Idempotency-Key` | request | See above (not implemented yet) |
| `Retry-After` | response | 429 and some 503 responses |
| Security headers | response | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`, `Cache-Control: no-store`, COOP/CORP, `Permissions-Policy`, HSTS (Nginx TLS) |

## CORS

Disabled by default. `HTTP_CORS_ALLOWED_ORIGINS` lists exact origins (no
wildcard; `https` only in production). Credentials are never allowed.
Preflight from a non-listed origin returns 403.
