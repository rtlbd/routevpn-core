# ADR-0015: Idempotency-Key store in PostgreSQL

- **Status:** Accepted (amended by [ADR-0057](0057-charge-once.md): an operation that committed keeps its key)
- **Date:** 2026-11-27

## Context

Mobile clients retry requests whose responses they did not receive. For
endpoints that create resources or add time or capacity (device
registration, key rotation, subscription grants and extensions, plan
creation), a retry must not repeat the side effect. The API conventions
already promised an `Idempotency-Key` header.

## Decision

- A middleware (`internal/platform/idempotency`) on the endpoints listed in
  `idempotentRoutes` (`internal/app/api/v1/routes.go`), after
  authentication. Requests without the header are unaffected.
- Records live in PostgreSQL (`idempotency_keys`), scoped to
  `(principal, method, path, key)`, for 24 hours. The request is fingerprinted
  with SHA-256 over the query string and body.
- First request: insert an `in_progress` row (`ON CONFLICT DO NOTHING`), run
  the handler into a buffer, store status, `Content-Type`, `Location` and
  body, then send the response.
- Repeat with the same fingerprint: replay the stored response with
  `Idempotent-Replayed: true`. Different fingerprint: `409 conflict`.
  `in_progress`: `409 conflict` with `Retry-After: 1`.
- 5xx responses and handler panics delete the row, so a retry runs again.
  2xx and 4xx are stored and replayed.
- **An operation whose outcome is unknown is never run twice.** If storing
  the response fails, or the process dies between the handler's commit and
  the store, the row stays `in_progress` and retries get 409 until it
  expires. A blocked key is preferable to a duplicate subscription or device.
- Expired rows are deleted hourly (`idempotency_cleanup`).

## Consequences

- Safe retries for the listed endpoints without changing their handlers.
- The response is written only after it is stored: one extra round trip per
  idempotent request.
- The handler's transaction and the idempotency record are separate. The
  crash window between them can block a key (never duplicate an effect); the
  client then checks state (for example lists its devices) and uses a new
  key.
- 4xx responses are replayed too: after fixing the cause (for example
  freeing a device slot) the client must use a new key.

## Alternatives considered

- **Store the record inside each handler's transaction:** exact, but every
  service would need to know about HTTP responses; reconsider if the crash
  window matters in practice.
- **Valkey:** faster, but losing it would silently disable duplicate
  protection for side effects that live in PostgreSQL.
- **Natural idempotency only** (unique public keys, one current
  subscription): already in place as a second line of defence, but does not
  cover extensions or let a client recover the original response.
