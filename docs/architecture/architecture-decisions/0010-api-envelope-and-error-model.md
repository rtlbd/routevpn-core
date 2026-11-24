# ADR-0010: REST response envelope and error model

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

Android and admin clients need predictable responses and machine-readable
errors. Internal details must never leak.

## Decision

- Success: `{"data": <payload>, "meta": {"request_id": "...", "pagination": {...}}}`.
- Error: `{"error": {"code": "<stable_code>", "message": "<safe text>", "request_id": "...", "details": [{"field","reason"}]}}`.
- Error codes are a closed, documented enum ([error-codes.md](../../api/error-codes.md)).
  A test keeps the enum in the OpenAPI spec equal to the Go catalogue in
  `internal/platform/httpx`.
- Errors that are not `*httpx.Error` become `500 internal_error`. The cause
  is logged with the request ID and never returned.
- Request bodies are decoded strictly: `Content-Type: application/json`,
  unknown fields rejected, a single JSON value only, size-limited.
- Cursor pagination (`cursor`, `limit` ≤ 100). Offset pagination is not
  offered, because it is unstable under concurrent writes and slow on large
  tables.
- Non-idempotent POSTs that create resources accept `Idempotency-Key`
  (behaviour defined in [api-conventions.md](../../api/api-conventions.md#idempotency)).
- Versioning is by URL prefix (`/api/v1`). Breaking changes require `/api/v2`.
  Additive changes are allowed within a version.

## Consequences

Clients branch on `error.code`, never on `message` or the HTTP status alone.
The probe endpoints (`/healthz`, `/readyz`) sit outside `/api/v1` and use the
simpler probe format described in the OpenAPI spec.
