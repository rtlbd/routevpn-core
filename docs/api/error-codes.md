# Error Codes

Source of truth: `internal/platform/httpx/errors.go`. `TestOpenAPIErrorCodesMatchCatalogue`
keeps the `ErrorCode` enum in the OpenAPI spec identical to it. The mapping
of identity domain errors to these codes is in `internal/app/api/v1/errors.go`.

Codes are part of the public contract. Never rename or repurpose one. New
codes may be added (clients must handle unknown codes as a generic failure
for that HTTP status).

## Branch on `error.code`, not only on the status

Several codes share an HTTP status and need different handling. In
particular, a 401 does not always mean the access token is bad:

| Response | What was wrong | Access token | Client action |
|---|---|---|---|
| 401 `unauthenticated` | The bearer token is missing, malformed, expired or revoked, or the account is suspended or deleted | Invalid | Call `POST /api/v1/auth/refresh`; if that fails, sign in again |
| 401 `invalid_credentials` | The password in the request body (login, password change, 2FA disable, account deletion) | Still valid (when one was sent) | Ask the user for the password again. Do not refresh or sign out. |
| 401 `invalid_mfa_code` | The authenticator or recovery code in the request body | Still valid (when one was sent) | Ask for a new code. Do not refresh or sign out. |

Likewise 403 `forbidden`, 403 `account_suspended` and 403
`mfa_enrollment_required` need different UI, and 400 `invalid_token` (a
token in the body) is not 400 `invalid_request` (a malformed request).

## Catalogue

| Code | HTTP | Meaning | Client action |
|---|---|---|---|
| `invalid_request` | 400 | Malformed request: bad JSON, empty body, trailing data, bad parameter, a path ID that is not a UUID, or an admin `PATCH` with nothing to update | Fix the request. Do not retry unchanged. |
| `validation_failed` | 422 | Well-formed but invalid input. `details[]` lists `field` and `reason`. Also returned for unknown fields, wrong types, password policy violations, an invalid `limit` and an invalid pagination `cursor`. | Show field errors |
| `unauthenticated` | 401 | Missing, invalid or expired access token, a revoked session, or the account is suspended or deleted. Has `WWW-Authenticate: Bearer realm="routevpn"`. | Refresh the token, else log in again |
| `invalid_credentials` | 401 | Phase 2. Wrong e-mail address or password at login (unknown, deleted and password-less invited accounts look the same), or a wrong password in the body of `POST /profile/password`, `/profile/delete` or `/profile/2fa/disable`. The access token, if any, is still valid. | Ask for the password again. Do not refresh. Repeated login failures lead to 429. |
| `invalid_mfa_code` | 401 | Phase 2. Wrong or already used authenticator or recovery code in the body of `POST /auth/mfa/verify`, `/profile/delete`, `/profile/2fa/enable`, `/profile/2fa/disable` or `/profile/2fa/recovery-codes` (also a missing `code` on `/profile/delete` when 2FA is enabled). The access token, if any, is still valid. | Ask for a new code. On `mfa/verify` the challenge accepts at most 5 wrong codes, then returns `invalid_token`. |
| `invalid_token` | 400 | Phase 2. A token in the request body is unknown, expired, already used or revoked: an e-mail verification or password reset/invitation token, a refresh token (including a reused one, which also revokes the session), or a login MFA challenge (expired, out of attempts, or the account was suspended in the meantime). | Do not retry with the same token. Request a new link, or sign in again (refresh and MFA challenge). |
| `forbidden` | 403 | Authenticated but not permitted: missing permission, an admin action on your own account, a target account holding permissions you lack, or granting permissions you do not hold. Also a CORS preflight from a disallowed origin. | Do not retry |
| `account_suspended` | 403 | Phase 2. Login with the correct password for a suspended account. (A suspended account's existing tokens get 401 `unauthenticated`; its refresh tokens get 400 `invalid_token`.) | Tell the user the account is suspended. Do not retry. |
| `mfa_enrollment_required` | 403 | Phase 2. An `/api/v1/admin/` endpoint was called by an account without two-factor authentication enabled. Checked before the permission, so customers without 2FA get it too. | Enrol 2FA (`POST /profile/2fa/setup`, then `/enable`) and retry, or hide the admin UI |
| `not_found` | 404 | Route or resource missing, or not visible to the caller (e.g. another account's session) | — |
| `method_not_allowed` | 405 | Route exists but not for this method | Fix the client |
| `conflict` | 409 | The request conflicts with the current state. Phase 2 uses: an e-mail address already registered (admin invite); 2FA already enabled (setup, enable), not enabled (disable, recovery codes) or not started (enable); an account in the wrong state (suspend a non-active account, reactivate a non-suspended one, update, delete or assign roles to a deleted account); a role name already taken; changing or deleting a system role; deleting a role still assigned to users. | Re-read state, then decide |
| `payload_too_large` | 413 | Body over the limit (API or Nginx) | Reduce the payload |
| `unsupported_media_type` | 415 | `Content-Type` is not `application/json` | Fix the client |
| `rate_limited` | 429 | Too many requests (Nginx or API). Has `Retry-After` in whole seconds: the API rounds up and sends at least 1; Nginx sends 1. See the limits in [endpoint-reference.md](endpoint-reference.md#common-rules). | Back off for `Retry-After` seconds |
| `internal_error` | 500 | Unexpected server failure. No details exposed. The `request_id` lets operators find the log entry. | Retry with backoff. Report the `request_id`. |
| `service_unavailable` | 503 | Dependency unavailable or upstream down (Nginx, `Retry-After: 5`). Also returned by every rate-limited identity endpoint when the rate limiter (Valkey) is unavailable: these fail closed, the request is not processed, and the response has `Retry-After: 5`. | Retry with backoff, honouring `Retry-After` |
| `timeout` | 503 | Server deadline exceeded while processing | Retry with backoff. `Idempotency-Key` is not implemented yet, so a POST may already have taken effect: re-read state first. |

Domain modules will add specific codes (for example `device_limit_reached`,
`subscription_inactive`, `voucher_already_redeemed`) in their phases and list
them here.
