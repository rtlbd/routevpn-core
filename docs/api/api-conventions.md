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

Cursor-based: `?limit=1..100` (default 20) and `?cursor=<opaque>`. The cursor
encodes the sort key of the last row. Clients must treat it as opaque. When
`next_cursor` is absent, there are no more pages.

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

(Implemented with the first endpoint that needs it, Phase 2/3. Records are
kept in PostgreSQL, not Valkey, because they guard against duplicate side
effects.)

## Authentication and authorization

`Authorization: Bearer <access_token>` ([authentication.md](authentication.md)).
Every operation in OpenAPI declares `security` (or `security: []` for
public endpoints). Missing or invalid credentials return 401
`unauthenticated`. Insufficient permission returns 403 `forbidden`.
Resources the caller may not see return 404 `not_found`, so their
existence is not revealed.

## Rate limiting

- Edge: Nginx 20 req/s per IP (burst 40), 50 concurrent connections per IP.
  Exceeding either returns 429 `rate_limited` with `Retry-After`.
- Application (Phase 2): per-account and per-IP limits for sensitive
  endpoints (login, reset, voucher redemption) in Valkey, returning the same
  429 format.

## Headers

| Header | Direction | Notes |
|---|---|---|
| `X-Request-ID` | response | Always set. Assigned by Nginx/API. Inbound values from clients are not trusted. |
| `X-Correlation-ID` | both | Optional inbound (validated). Propagated to jobs. |
| `Idempotency-Key` | request | See above |
| `Retry-After` | response | 429 and some 503 responses |
| Security headers | response | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`, `Cache-Control: no-store`, COOP/CORP, `Permissions-Policy`, HSTS (Nginx TLS) |

## CORS

Disabled by default. `HTTP_CORS_ALLOWED_ORIGINS` lists exact origins (no
wildcard; `https` only in production). Credentials are never allowed.
Preflight from a non-listed origin returns 403.
