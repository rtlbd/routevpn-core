# Security Testing

## Automated (implemented)

| Check | Where |
|---|---|
| Dependency CVEs (Go modules + stdlib, reachability-aware) | `make vuln` / CI `vulncheck` (govulncheck) |
| Image CVEs (fixable HIGH/CRITICAL fail the build) | CI `docker` job (Trivy) |
| Static analysis | `go vet`, staticcheck, golangci-lint (gosec, errorlint, bodyclose, noctx, SQL close checks) |
| Secret scanning (full git history, redacted output) | `make gitleaks` / CI `gitleaks` |
| Non-root image | CI asserts `Config.User == nonroot:nonroot` |
| Secret redaction in logs | `logger` tests, `middleware` access-log test, e2e query-string leak probe in CI |
| No internal details in errors and probes | `httpx`, `health`, `api` tests, e2e |
| Spoofed client IP / request ID | `middleware` tests, e2e `TestClientCannotChooseRequestID` |
| CORS policy | `middleware` tests, config validation tests |
| Edge rate limiting returns JSON 429 | e2e |
| Internal endpoints hidden at the edge | e2e |

## Identity (Phase 2, implemented)

| Threat | Test |
|---|---|
| Brute force and credential stuffing | `auth` `TestLoginFailuresLockOut` (per address incl. unknown addresses, per IP), `TestLimiterFailsClosed` (Valkey down → 503) |
| Account enumeration | `TestRegisterDoesNotRevealExistingAccounts`, unknown-vs-wrong-password parity in the lockout test, `TestDummyVerifyCostsAboutTheSame` |
| Token tampering, `alg=none`, HMAC-with-public-key confusion, wrong issuer/audience, expiry, future `iat` | `TestAccessTokenRejections`, `TestKeyRotation` |
| Refresh token theft (reuse) and races | `TestRefreshRotationAndReuseDetection`, `TestConcurrentRefreshSingleWinner` (10 goroutines, exactly one winner) |
| Session revocation, suspension, foreign session IDs | `TestLogoutAndSessionManagement`, `TestSuspendedAccount` |
| TOTP replay, recovery-code reuse, challenge brute force | `TestMFALifecycle`, `TestValidateTOTP`, RFC 6238 vectors |
| Single-use and expiring e-mail tokens | `TestPasswordResetFlow`, `TestResendVerification`, `TestRegisterVerifyLoginAuthenticate` |
| Privilege escalation (vertical and horizontal) | `admin` `TestCustomRoleCannotEscalate`, `TestAssignRolesGuards`; `users` `TestAdminOperationsEnforceHierarchy`; `auth` `TestAdminSessionHierarchy`; HTTP `TestAdminHTTPRequiresMFAAndPermissions` |
| Admin route without a permission | `TestAdminRoutesDeclarePermissions` (walks the router) |
| Audit tampering | `audit` `TestRecordVerifyAndTamperDetection`, `TestDeletionIsDetected`; `migrations` append-only checks |
| Secrets in logs and audit | audit redaction test, password-not-in-audit checks in `auth` and HTTP tests, e2e log scans for passwords and query strings |
| TOTP secret at rest | `TestSecretBox` (wrong key, wrong user, tampering) |

## Entitlements (Phase 3, implemented)

| Threat | Test |
|---|---|
| Device limit bypass by concurrency | `devices` `TestConcurrentRegistrationRespectsLimit` (12 concurrent, limit 3) |
| Low-order, non-canonical, malformed or reused public keys | `TestParsePublicKey`, `TestRegistrationRules`, `TestRotateRevokeAndOwnership` |
| Private key submitted | HTTP `TestEntitlementHTTPFlow`, e2e `TestSubscriptionAndDeviceLifecycle` (extra `private_key` field → 422) |
| Horizontal access to another user's devices | `TestRotateRevokeAndOwnership` (404 for get, update, rotate, revoke) |
| Self-granted or escalated subscriptions, admin hierarchy on devices | `subscriptions` `TestAuthorization`, `devices` `TestAdminRevocationAndHierarchy` |
| Duplicate grants | `TestConcurrentGrantsYieldOneSubscription` (10 concurrent) |
| Retried requests | `idempotency` tests: replay, mismatch, concurrency (8 concurrent, one execution), 5xx and panic release, expiry |
| Access kept after suspension, expiry, deletion | revocation-job assertions in the subscriptions and devices tests; lifecycle hook tests |
| Owner seeing internal fields | HTTP test asserts no `granted_by` or suspension reason in the owner view |

## Per phase (planned)
- Phase 4: mTLS negative tests (wrong CA, expired cert, fingerprint/node
  mismatch, revoked cert).
- Phase 6: forged and replayed payment webhooks, voucher brute force and
  race tests.
- Phase 7: external penetration test, DAST (OWASP ZAP baseline) against
  staging, container benchmark (CIS Docker).
