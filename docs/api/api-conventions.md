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
  typos and mass assignment). This is also why a `private_key` field on the
  device endpoints is rejected: the API never accepts a private key, only
  client-generated public keys (or none, and the Core generates the pair,
  ADR-0034).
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
(roles, permissions, sessions, the plan catalogue and admin plan list,
devices, subscription history, and since Phase 4 the admin node list, a
node's certificates and its heartbeats) are not paginated and have no
`pagination` in `meta`. The heartbeat list takes a `limit` (1–500, default
100) but no `cursor`.

## Filtering and sorting

Explicit, documented query parameters per endpoint (e.g. `?status=active`).
There is no generic query language. Sorting comes from a fixed list per
endpoint.

## Idempotency

Implemented in Phase 3 (`internal/platform/idempotency`,
[ADR-0015](../architecture/architecture-decisions/0015-idempotency-key-store.md)).
POST endpoints that create a resource or add time or capacity accept an
`Idempotency-Key` request header that makes a retry safe. Exactly these
endpoints honour it (`idempotentRoutes` in
`internal/app/api/v1/routes.go`):

| Endpoint | Operation |
|---|---|
| `POST /api/v1/devices` | register a device |
| `POST /api/v1/devices/{deviceID}/keys` | rotate a device's public key |
| `POST /api/v1/admin/users` | create a user, with an optional plan (ADR-0045) |
| `POST /api/v1/admin/plans` | create a plan |
| `POST /api/v1/admin/subscriptions` | grant a subscription |
| `POST /api/v1/admin/subscriptions/{subscriptionID}/extend` | extend a subscription |
| `POST /api/v1/admin/nodes` | add a VPN node (Phase 4) |
| `POST /api/v1/vpn/connect` | connect a device (Phase 5). A replay returns the stored response; a new key returns the device's current connection (`200`) unless it must move. |
| `POST /api/v1/payments` | start a checkout (Phase 6) |
| `POST /api/v1/wallet/topups` | submit a wallet top-up (ADR-0054) |
| `POST /api/v1/wallet/purchases` | buy a plan with the wallet (ADR-0054) |
| `POST /api/v1/wallet/plan-changes` | change the plan (ADR-0056) |
| `POST /api/v1/admin/users/{userID}/wallet/topups` | add money to a customer's wallet (ADR-0054) |
| `POST /api/v1/admin/users/{userID}/wallet/adjust` | correct a customer's wallet (ADR-0054) |
| `POST /api/v1/cards/redeem` | redeem a scratch card (ADR-0032) |
| `POST /api/v1/reseller/customers` | create or invite a customer (Phase 6, ADR-0045) |
| `POST /api/v1/reseller/customers/{userID}/subscriptions` | sell a term (Phase 6) |
| `POST /api/v1/admin/payments` | record a manual payment (Phase 6) |
| `POST /api/v1/admin/payments/{paymentID}/refund` | refund or return a payment (Phase 6) |
| `POST /api/v1/admin/resellers` | create a reseller (Phase 6) |
| `POST /api/v1/admin/resellers/{resellerID}/credit` | credit a wallet (Phase 6) |
| `POST /api/v1/admin/resellers/{resellerID}/adjust` | adjust a wallet (Phase 6) |

`POST /api/v1/admin/nodes/{nodeID}/enrolment-token` is deliberately **not**
in this list: its response holds the plaintext enrolment token, a secret
that must never be stored, and storing the response for replay would store
it. The header is ignored there; every call issues a new token and
invalidates the node's previous unused one, so a client whose response was
lost simply calls again. The same applies to `POST
/api/v1/admin/card-batches` and `POST /api/v1/reseller/card-batches`:
their responses hold the plaintext card numbers. A retry creates (and, for
a reseller, pays for) a **new** batch, so clients must not retry them
blindly. A batch that a reseller pays for takes a `reference` on both
endpoints: the same order with the same reference is paid once
([ADR-0052](../architecture/architecture-decisions/0052-reseller-api-keys.md)).
`POST /api/v1/reseller/api-keys` ignores the header too: its response holds
the key.

Every other endpoint ignores the header. Requests without the header are
processed normally, with no idempotency protection, except that selling a
term with a reseller API key requires one (`422`). Future endpoints with
side effects (VPN connect, payment checkout, card redemption, Phases 5
and 6) will join this list when they are implemented.

Behaviour:

- **Key format.** 8–200 printable ASCII characters without spaces. Anything
  else returns 400 `invalid_request`, as does a key sent to a request path
  longer than 512 bytes. Generate a fresh UUID (v4) for each
  logical operation and reuse it **only** to retry that same operation.
- **Scope.** A key is scoped to the authenticated principal, the method and
  the request path (with the actual IDs), so the same key used by another
  account or on another path is a different record.
- **First request.** It runs, and its response (status, body, and the
  `Content-Type` and `Location` headers) is stored for **24 hours**.
- **Replay.** Repeating the request with the same key and the same body
  (byte-identical, and the same query string) returns the stored response
  with `Idempotent-Replayed: true`, without running the operation again.
  The body is the original one, including its `meta.request_id`; the
  `X-Request-ID` header is the retry's own. Only `Content-Type` and
  `Location` are restored from the stored response.
- **4xx responses are stored and replayed too.** Every non-5xx response is
  kept, not only successes. A retry of a 409 `device_limit_reached` with the
  same key returns the same 409 even if a device slot has been freed in the
  meantime, and a replayed 422 stays a 422. After changing state or fixing
  the request, send it with a **new** key.
- **5xx responses are not stored.** A retry with the same key runs the
  request again if nothing was carried out.
- **Carried out, but the answer was lost.** Operations that move money or
  add time record in their own transaction that they were carried out
  ([ADR-0057](../architecture/architecture-decisions/0057-charge-once.md)).
  If such a request then fails, for example because the connection to the
  database broke during the commit, it and every repeat with the key get 409
  `already_done`. Treat it as success and read the current state; a new key
  would do it a second time.
- **Different body.** The same key with a different body (or query string)
  returns 409 `conflict` ("this Idempotency-Key was already used with a
  different request"). The comparison uses an HMAC-SHA256 of the query
  string and body under a server key derived from `AUTH_TOTP_ENCRYPTION_KEY`
  (ADR-0045), so a copy of the database does not let anyone test guesses of
  a password in a stored request. A key first used before that change, or
  before `admin rotate-totp-key`, no longer matches its request: retry with
  a new key.
- **In progress or unknown outcome.** While the first request is still
  running, or when the server could not record its outcome (for example the
  process stopped after the operation committed), a request with the same
  key returns 409 `conflict` with `Retry-After: 1`. The operation is never
  run a second time while its outcome is unknown; such a key stays blocked
  until it expires.
- After 24 hours the record expires and the key can be used again as new.

Records are kept in PostgreSQL, not Valkey, because they guard against
duplicate side effects.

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
may not see (e.g. another account's session or device) return 404
`not_found`, so their existence is not revealed.

## Rate limiting

- Edge: Nginx 20 req/s per IP (burst 40), 50 concurrent connections per IP.
  Exceeding either returns 429 `rate_limited` with `Retry-After`.
- Application: per-account, per-address and per-IP limits for sensitive
  endpoints in Valkey (Phase 2: registration, login, MFA verification,
  refresh, e-mail and reset tokens, password and 2FA changes, account
  deletion; Phase 3: device registration and device key rotation, 10 per
  hour per account each; card activation and redemption since). They return the same 429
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
| `Idempotency-Key` | request | Optional, on the POST endpoints listed in [Idempotency](#idempotency) (ignored elsewhere). 8–200 printable ASCII characters without spaces; use a new UUID per logical operation. |
| `Idempotent-Replayed` | response | `true` when the response is a stored replay of an earlier request with the same `Idempotency-Key`. Absent otherwise. |
| `Retry-After` | response | 429, some 503 responses, and 409 `conflict` while a request with the same `Idempotency-Key` is in progress (`1`) |
| Security headers | response | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`, `Cache-Control: no-store`, COOP/CORP, `Permissions-Policy`, HSTS (Nginx TLS) |

## CORS

Disabled by default. `HTTP_CORS_ALLOWED_ORIGINS` lists exact origins (no
wildcard; `https` only in production). Credentials are never allowed.
Allowed request headers include `Idempotency-Key`; exposed response headers
are `X-Request-ID`, `X-Correlation-ID`, `Retry-After`, `Location` and
`Idempotent-Replayed`.
Preflight from a non-listed origin returns 403.
