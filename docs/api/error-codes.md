# Error Codes

Source of truth: `internal/platform/httpx/errors.go`. `TestOpenAPIErrorCodesMatchCatalogue`
keeps the `ErrorCode` enum in the OpenAPI spec identical to it. The mapping
of identity (Phase 2), plan, subscription and device (Phase 3) and node
(Phase 4) domain errors to these codes is in `internal/app/api/v1/errors.go`.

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

Likewise 403 `forbidden`, 403 `account_suspended`, 403
`mfa_enrollment_required` and 403 `subscription_required` need different
UI, 409 `device_limit_reached` (revoke a device) is not 409 `conflict`, and 400 `invalid_token` (a
token in the body) is not 400 `invalid_request` (a malformed request).

## Catalogue

| Code | HTTP | Meaning | Client action |
|---|---|---|---|
| `invalid_request` | 400 | Malformed request: bad JSON, empty body, trailing data, bad parameter, a path ID that is not a UUID, a `PATCH` with nothing to update (admin user, role, plan and node, and `PATCH /devices/{deviceID}`), or an invalid `Idempotency-Key` header (not 8–200 printable ASCII characters without spaces) | Fix the request. Do not retry unchanged. |
| `validation_failed` | 422 | Well-formed but invalid input. `details[]` lists `field` and `reason`. Also returned for unknown fields (including `private_key` on the device endpoints: the API never accepts a private key), wrong types, password policy violations (also the optional `password` of `POST /auth/verify-email/code`, where `null` is refused too: leave the field out to set no password), an invalid device `public_key`, an invalid `limit` and an invalid pagination `cursor`. | Show field errors |
| `unauthenticated` | 401 | Missing, invalid or expired access token, a revoked session, or the account is suspended or deleted. Has `WWW-Authenticate: Bearer realm="routevpn"`. | Refresh the token, else log in again |
| `invalid_credentials` | 401 | Phase 2. Wrong e-mail address or password at login (unknown, deleted and password-less accounts look the same; an account has no password while an invitation is open, and after its address was confirmed with an e-mail code without a `password`), or a wrong password in the body of `POST /profile/password`, `/profile/delete` or `/profile/2fa/disable`. Also when the account's password was replaced or removed (a reset, an e-mail code) while a login or a password change was running. The access token, if any, is still valid. | Ask for the password again. Do not refresh. Repeated login failures lead to 429. An account without a password signs in with an e-mail code, or sets one with `POST /auth/forgot-password`. |
| `invalid_mfa_code` | 401 | Phase 2. Wrong or already used authenticator or recovery code in the body of `POST /auth/mfa/verify`, `/profile/delete`, `/profile/2fa/enable`, `/profile/2fa/disable` or `/profile/2fa/recovery-codes` (also a missing `code` on `/profile/delete` when 2FA is enabled). The access token, if any, is still valid. | Ask for a new code. On `mfa/verify` the challenge accepts at most 5 wrong codes, then returns `invalid_token`. |
| `invalid_token` | 400 | Phase 2. A token in the request body is unknown, expired, already used or revoked: an e-mail verification or password reset/invitation token, a refresh token (including a reused one, which also revokes the session), or a login MFA challenge (expired, out of attempts, or the account was suspended in the meantime). | Do not retry with the same token. Request a new link, or sign in again (refresh and MFA challenge). |
| `forbidden` | 403 | Authenticated but not permitted: missing permission, an admin action on your own account (including your own subscription or devices), a target account holding permissions you lack, or granting permissions you do not hold. Also a CORS preflight from a disallowed origin. | Do not retry |
| `account_suspended` | 403 | Phase 2. Login with the correct password for a suspended account. (A suspended account's existing tokens get 401 `unauthenticated`; its refresh tokens get 400 `invalid_token`.) Phase 5: `POST /api/v1/vpn/connect` for an account that is not `active`. | Tell the user the account is suspended. Do not retry. |
| `mfa_enrollment_required` | 403 | Phase 2. An `/api/v1/admin/` endpoint was called by an account without two-factor authentication enabled. Checked before the permission, so customers without 2FA get it too. | Enrol 2FA (`POST /profile/2fa/setup`, then `/enable`) and retry, or hide the admin UI |
| `subscription_required` | 403 | Phase 3. `POST /api/v1/devices` (and since Phase 5 `POST /api/v1/vpn/connect`) without an active subscription: the account has none, its subscription is suspended, or its period has ended. Other device endpoints (list, rename, revoke, key rotation) and disconnect do not need one. | Show the plans (`GET /api/v1/plans`) or the subscription status (`GET /api/v1/subscriptions/current`). Do not retry unchanged. |
| `not_found` | 404 | Route or resource missing, or not visible to the caller (e.g. another account's session or device) | — |
| `method_not_allowed` | 405 | Route exists but not for this method | Fix the client |
| `conflict` | 409 | The request conflicts with the current state. Phase 2 uses: an e-mail address already registered (admin invite); 2FA already enabled (setup, enable), not enabled (disable, recovery codes) or not started (enable); an account in the wrong state (suspend a non-active account, reactivate a non-suspended one, update, delete or assign roles to a deleted account); a role name already taken; changing or deleting a system role; deleting a role still assigned to users. Phase 3 adds: granting a subscription to a user who already has a current (active or suspended) subscription (extend it instead); a subscription in the wrong state (extend, cancel or withdraw on an expired or cancelled one, suspend a non-active one, reactivate a non-suspended one, schedule a cancellation that is already scheduled, withdraw one that is not); granting an archived plan; granting to an account that is not `active` (e-mail not verified, suspended or deleted); a device public key that is or was already registered (keys are never reused: generate a new key pair); renaming or rotating the key of a revoked device; a plan code already taken. Phase 4 adds: a node name already taken (create or rename a node); enabling a node that has not completed enrolment. Phase 5 adds: connecting a device that is revoked or has no active key; changing a node's IP pool while it has live connections. On every endpoint that honours `Idempotency-Key`: the key was already used with a different request, or a request with the key is still in progress or its outcome is unknown (this case has `Retry-After: 1`). | Re-read state, then decide. For an Idempotency-Key conflict: retry after `Retry-After` if one is present, else use a new key only for a new operation. |
| `device_limit_reached` | 409 | Phase 3. `POST /api/v1/devices` when the account's active devices already reach the subscription's `device_limit` (the message names the limit). Enforced also under concurrent registrations. | Ask the user to revoke a device (`DELETE /api/v1/devices/{deviceID}`), then register with a **new** `Idempotency-Key` (a retry with the same key replays this 409). |
| `no_server_available` | 503 | Phase 5. Either no VPN node can take a new connection right now (none healthy, enabled and connected with free capacity in an allowed region), or the connection's node has not reported its engine. Has `Retry-After: 30`. | Retry after `Retry-After`, or offer another region (`GET /api/v1/vpn/servers`). |
| `payment_provider_unavailable` | 503 | Phase 6. `POST /api/v1/payments` while no payment provider is configured (today always; `Retry-After: 3600`), or when the provider failed to create the checkout (`Retry-After: 30`). | Offer another way to pay, such as a scratch card or a reseller, or retry after `Retry-After`. |
| `invalid_card` | 422 | ADR-0032 (was `invalid_voucher`). `POST /api/v1/cards/activate` or `POST /api/v1/cards/redeem` with a number that cannot be used: malformed (not exactly 12 digits), a wrong check digit, unknown, already used (redeem), or in a suspended or removed batch. It is deliberately one code, so guesses learn nothing. | Ask the user to check the 12 digits. Retrying unchanged will not help; attempts are rate limited. |
| `insufficient_balance` | 409 | Phase 6. A reseller's wallet cannot pay the wholesale price of a sale or card batch, or an administrator's adjustment would take it below zero. | Credit the wallet, then retry with a **new** `Idempotency-Key`. |
| `bandwidth_limit_reached` | 403 | Phase 6. `POST /api/v1/vpn/connect` when the plan's data limit for the current term is used up. | Show `GET /api/v1/usage` (the term's `ends_at`). Connecting works again from the next term. |
| `card_in_use` | 409 | ADR-0031. `POST /api/v1/cards/activate` with a scratch card that an e-mail account redeemed. (Since the amendment of 2026-12-12, a card of a card account signs that account in instead.) | Tell the user to sign in to the e-mail account the card was added to. |
| `invalid_login_code` | 401 | ADR-0031. `POST /api/v1/auth/email-code/verify`, `/auth/verify-email/code` or `/auth/reset-password/code` with a code that cannot be used: wrong, expired, used, replaced by a newer code, or out of attempts (5 per code), or for an address that cannot use it. On `/auth/verify-email/code` also every code for an address that is confirmed already (amendment of 2026-12-13): a verification code works only while the address is not confirmed, and the right code is then used up. | Let the user retype the code, or ask for a new one (`POST /api/v1/auth/email-code` or `/auth/resend-code`). For a confirmed address, sign in with the password or a sign-in code (`POST /api/v1/auth/email-code`). |
| `config_unavailable` | 409 | ADR-0034. `GET /api/v1/devices/{deviceID}/config` for a device that has no active connection yet (not connected, or still provisioning), or whose key the device generated itself, so the Core cannot include the private key. | Connect the device and retry once the connection is `active`; for a device-held key, create a new configuration (`POST /api/v1/devices/{deviceID}/keys` without `public_key`). |
| `payload_too_large` | 413 | Body over the limit (API or Nginx) | Reduce the payload |
| `unsupported_media_type` | 415 | `Content-Type` is not `application/json` | Fix the client |
| `rate_limited` | 429 | Too many requests (Nginx or API). Has `Retry-After` in whole seconds: the API rounds up and sends at least 1; Nginx sends 1. See the limits in [endpoint-reference.md](endpoint-reference.md#common-rules). | Back off for `Retry-After` seconds |
| `internal_error` | 500 | Unexpected server failure. No details exposed. The `request_id` lets operators find the log entry. | Retry with backoff. Report the `request_id`. |
| `service_unavailable` | 503 | Dependency unavailable or upstream down (Nginx, `Retry-After: 5`). Also returned by every rate-limited endpoint (the identity endpoints, and since Phase 3 device registration and key rotation) when the rate limiter (Valkey) is unavailable: these fail closed, the request is not processed, and the response has `Retry-After: 5`. Phase 8: also on any endpoint when the database cannot be reached: no connection could be established (refused, unknown host, or only a read-only standby answered, as during a failover until the standby is promoted), or the server refused new connections (SQLSTATE `57P03`, starting up or shutting down). The failing statement did not run; `Retry-After: 5`. An error on a connection that was already open stays 500 `internal_error`, since the outcome of a write is then unknown. | Retry with backoff, honouring `Retry-After` |
| `timeout` | 503 | Server deadline exceeded while processing | Retry with backoff. On the endpoints that honour `Idempotency-Key`, retry with the same key: a stored response is replayed instead of running the operation again, an outcome the server could not record returns 409 `conflict`, and a 5xx is not stored, so the retry runs the request. Any other POST may already have taken effect: re-read state first. |

Domain modules add specific codes in their phases and list them here.
Phase 3 added `subscription_required` and `device_limit_reached`; Phase 4
added none; Phase 5 added `no_server_available`; Phase 6 added
`payment_provider_unavailable`, `invalid_voucher` (renamed `invalid_card`
by ADR-0032), `insufficient_balance` and `bandwidth_limit_reached`.
Phase 8 added none; it returns `service_unavailable` for an unreachable
database (previously 500 `internal_error`). Scratch cards and e-mail
sign-in codes (ADR-0031) added `card_in_use` and `invalid_login_code`;
ADR-0032 renamed `invalid_voucher` to `invalid_card` when scratch cards
replaced vouchers. Core-held device keys (ADR-0034) added
`config_unavailable`.
