# Error Codes

Source of truth: `internal/platform/httpx/errors.go`. `TestOpenAPIErrorCodesMatchCatalogue`
keeps the `ErrorCode` enum in the OpenAPI spec identical to it.

Codes are part of the public contract. Never rename or repurpose one. New
codes may be added (clients must handle unknown codes as a generic failure
for that HTTP status).

| Code | HTTP | Meaning | Client action |
|---|---|---|---|
| `invalid_request` | 400 | Malformed request: bad JSON, empty body, trailing data, bad parameter | Fix the request. Do not retry unchanged. |
| `validation_failed` | 422 | Well-formed but invalid input. `details[]` lists `field` and `reason`. Also returned for unknown fields and wrong types. | Show field errors |
| `unauthenticated` | 401 | Missing, invalid or expired access token | Refresh the token, else log in again |
| `forbidden` | 403 | Authenticated but not permitted. Also a CORS preflight from a disallowed origin. | Do not retry |
| `not_found` | 404 | Route or resource missing, or not visible to the caller | — |
| `method_not_allowed` | 405 | Route exists but not for this method | Fix the client |
| `conflict` | 409 | State conflict, e.g. idempotency key reuse with a different body, or a uniqueness violation | Re-read state, then decide |
| `payload_too_large` | 413 | Body over the limit (API or Nginx) | Reduce the payload |
| `unsupported_media_type` | 415 | `Content-Type` is not `application/json` | Fix the client |
| `rate_limited` | 429 | Too many requests (Nginx or API). Has `Retry-After`. | Back off for `Retry-After` seconds |
| `internal_error` | 500 | Unexpected server failure. No details exposed. The `request_id` lets operators find the log entry. | Retry with backoff. Report the `request_id`. |
| `service_unavailable` | 503 | Dependency unavailable or upstream down (Nginx). May include `Retry-After`. | Retry with backoff |
| `timeout` | 503 | Server deadline exceeded while processing | Retry with backoff. Use `Idempotency-Key` for POSTs. |

Domain modules will add specific codes (for example `device_limit_reached`,
`subscription_inactive`, `voucher_already_redeemed`) in their phases and list
them here.
