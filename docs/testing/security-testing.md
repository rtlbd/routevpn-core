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

## Node identity (Phase 4, implemented)

| Threat | Test |
|---|---|
| Certificate from another CA | `nodegw` `TestTLSPolicy` (handshake refused) |
| Certificate from the right CA that the Core never issued | `TestTLSPolicy`, `nodes` `TestAuthenticateRenewAndRevoke` (`unknown_certificate`) |
| Certificate whose SAN names another node | `TestAuthenticateRenewAndRevoke` (`identity_mismatch`, audited) |
| Revoked certificate, also on an open connection | `TestEnrolHeartbeatRenewRevoke`, HTTP `TestNodeHTTPFlow`, e2e `TestNodeEnrolmentAndHeartbeat` |
| Expired certificate (as recorded) | `TestAuthenticateRenewAndRevoke` |
| Server certificate used as a client certificate, client certificate used as server certificate | `TestTLSPolicy`, `TestCertReloader` |
| TLS 1.2 downgrade | `TestTLSPolicy` |
| Calls without a client certificate | `TestEnrolHeartbeatRenewRevoke`, e2e |
| Enrolment token reuse, expiry, replacement, guessing, concurrency | `nodes` `TestEnrolmentTokens` (audit reasons, metrics), `TestConcurrentRegistrationUsesTokenOnce` (8 concurrent, one certificate), `nodegw` `TestEnrolmentRateLimit` (limit and fail-closed) |
| Key reuse across nodes or on renewal | `TestEnrolmentTokens`, `TestAuthenticateRenewAndRevoke` |
| Token stored or leaked | `TestEnrolmentTokens` (hash only, not in audit), `TestNodeHTTPFlow` (not in the Idempotency-Key store or audit), CI log scan for `rvn_enrol_` and `PRIVATE KEY` |
| CSR content copied into the certificate | `pki` `TestNodeCertificateIsDecidedByTheCore` |
| Unsupported or tampered CSRs | `pki` `TestCSRKeyTypes` |
| Misconfigured issuing CA (root online, wrong key, foreign chain) | `pki` `TestLoadIssuingCA`, `nodegw` `TestIssuerMustChainToTrustBundle`, `TestRunStartsAndStopsCleanly` |
| Node admin endpoints without permission | `TestAdminRoutesDeclarePermissions`, `nodes` `TestCreateUpdateStateAndAuthorization`, `TestNodeHTTPFlow` |

## VPN provisioning (Phase 5, implemented)

| Threat | Test |
|---|---|
| A private key in a client configuration | `vpn` `TestConnectProvisionDisconnect`, HTTP `TestVPNHTTPFlow`, e2e `TestVPNConnectThroughAgent` (no `PrivateKey` line) |
| Another account's connection | `TestVPNHTTPFlow` (404), `vpn` `TestConnectRules` (foreign device) |
| Connecting without a subscription, with a suspended account, a revoked device or a region outside the plan | `TestConnectRules`, `TestVPNHTTPFlow` |
| A key rotated while connect waits for the device lock | `TestConnectUsesKeyRotatedWhileWaiting` (fails without the fix) |
| Revocation racing provisioning or a stale snapshot | `TestRevocationFanoutMoveAndOrdering`, `TestReconcileSnapshotSuperseded`, `TestActivationSupersededQueuesReconcile` |
| A node answering another node's command | `provisioning` `TestMailboxOfflineTimeoutAndForeignResults` |
| A node reporting another node's (or a revoked) peer | `TestSessionsFromHandshakes`, `TestHandshakeDuringRevocationOpensNoSession` |
| A stale gateway delivering commands after the Agent moved | `TestClaimRequiresTheStreamMarker`, `nodegw` `TestSupersededStreamIsClosed` |
| Malformed or hostile engine parameters (config injection) | `nodes` `TestValidateAmneziaWGParamsRejects` (newline, `#`, unknown tags, overlaps), `TestEngineReportValidate`, `nodegw` `TestEnrolHeartbeatRenewRevoke` |
| Overbooking a node, or scheduling an ineligible one | `TestConcurrentConnectsRespectCapacity`, `scheduler` `TestPickNeverReturnsIneligible` (3000 random fleets), `TestConnectRules` (every condition through the database) |
| Duplicate tunnel addresses | `ipam` tests (20 concurrent allocations), `vpn_peers_live_address_uq` |
| Admin VPN endpoints without permission | `TestAdminRoutesDeclarePermissions`, `TestVPNHTTPFlow` (support cannot set pools or reconcile), `TestAdminOperations` |

## Payments, vouchers, resellers, usage (Phase 6, implemented)

| Threat | Test |
|---|---|
| Forged, stale, tampered or unsigned webhooks | `payments` `TestCheckoutWebhookAndFulfilment` (rejected, nothing stored) |
| Replayed webhooks and concurrent confirmations paying twice | `TestCheckoutWebhookAndFulfilment` (duplicate event), `TestConcurrentConfirmationsApplyOnce` |
| A provider amount or currency that differs from the invoice | `TestReviewApproveFailAndExpire`, `TestHeldPaymentsAreReturnedAndProviderDataValidated` (held for review, never applied, returned in full) |
| Invalid data from a provider adapter | `TestHeldPaymentsAreReturnedAndProviderDataValidated` (dead-lettered, nothing recorded) |
| Ledger tampering, or a ledger out of step with payments | `migrations` `TestBusinessLedgersAreAppendOnly`; `billing.Reconcile` after every payments scenario, plus a tampering case |
| Checkout without a provider, or a webhook to an unknown provider | `TestCheckoutWithoutProvider`; HTTP `TestBusinessHTTPFlow` and e2e (503, 404) |
| Voucher guessing, typos, enumeration | `vouchers` `code_test.go` (every typo and swap rejected); `reseller` `TestRedemptionRateLimits`; `TestRedemptionEligibilityAndSelfGrant` (account checked before the code); HTTP (one `invalid_voucher` for used and unknown codes) |
| Double redemption | `TestParallelRedemptionOneWinner` (10 parallel redemptions, one winner) |
| Wallet overdraw | `TestConcurrentPurchasesNeverOverdraw` (12 sales and 3 voucher purchases against a 5-term balance) |
| Deadlocks between administrators and resellers, or between usage and connect | `TestAdministrationAndPurchasesDoNotDeadlock` (49 deadlocks without the fix), `vpn` `TestUsageAndConnectDoNotDeadlock` (deadlocks without the fix) |
| A reseller reaching another reseller's or a pre-existing customer | `TestSalesScopeAndWallet`, HTTP `TestBusinessHTTPFlow` (404) |
| Reseller endpoints without 2FA, or by a non-reseller | HTTP `TestBusinessHTTPFlow`, e2e (`mfa_enrollment_required`, `forbidden`) |
| Self-administration: paying for, refunding or crediting yourself, or redeeming your own batch | `reseller` `TestAdministration`, `TestRedemptionEligibilityAndSelfGrant`; payments through `CheckManage` |
| Admin business endpoints without permission | `TestAdminRoutesDeclarePermissions`, HTTP (support cannot record, refund or create) |
| A node reporting another node's peer, replays, counter resets, overflow | `vpn` `TestUsageDeltas`, `TestUsageEdgeCases` (saturation, concurrent first reports, future start) |
| Bandwidth limit bypass | `TestBandwidthLimitEnforced`; `TestUsageEdgeCases` (a report waits for Connect's subscription lock) |
| Voucher codes stored or replayed | Batch creation excluded from Idempotency-Key storage (`routes.go`); HTTP checks that batch reads never contain codes |

## Phase 7 hardening

| Threat | Test |
|---|---|
| A compromised service changes the schema, truncates tables, or rewrites the audit log or ledgers | `migrations` `TestAppRolePrivileges`: every table's privileges are pinned; DDL, TRUNCATE, disabling triggers, UPDATE/DELETE on append-only tables, CREATE FUNCTION/ROLE and GRANT are all refused to the application role. The **whole integration suite runs as that role**. |
| A service run as a privileged role | `database` `TestConnectRefusesPrivilegedRoleInProduction` |
| Provisioning abuse: making a superuser, or the migrating role itself, the application role; SQL in role names; plaintext passwords stored | `database` `TestEnsureAppLogin`; `migrate` `TestUpProvisionsTheApplicationRole` |
| Usage-ledger detail deleted early or by the application | `vpn` `TestDataRetention`: no DELETE privilege; the prune function refuses less than 90 days; the trigger checks each row's age even with the flag set; the owner cannot delete without the function |
| Audit tampering found late | `audit` `TestVerifyInBatchesAndTask`: tampering in a later batch is found, and the daily task's gauge drops to 0 |
| Database traffic intercepted | Production refuses an `sslmode` that does not verify the server (config tests); `verify-full` was checked by hand against a TLS-only PostgreSQL |
| Valkey password on a command line, or dangerous Valkey commands | Verified by hand: the password is not in `ps`; `FLUSHALL` returns `NOPERM`; unauthenticated clients are refused. The application works, as the e2e suite with the rate limiter passed. |
| Backups altered or inconsistent | Drill: a tampered backup was refused; counts come from the dump's own snapshot ([backup-restore.md](../operations/backup-restore.md#testing)) |
| Supply chain | Actions pinned to commit SHAs; the release image is Trivy-gated with signed provenance and SBOM (`release.yml`, not run yet) |
| Web vulnerabilities through the edge | `dast.yml`: OWASP ZAP API scan seeded with the OpenAPI document, weekly; high-risk alerts fail the run. **Not run yet** (ZAP's image cannot be pulled in the development environment). |

## Not done

- **External penetration test.** It needs a third party.
- **Container benchmark** (CIS Docker).
