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
| Pre-registration: someone registers an address they do not own and shares the account once its owner confirms it with a code (ADR-0031, amendment of 2026-12-13) | `auth` `TestCodeConfirmationClaimsTheAccount`, `TestCodeConfirmationSetsThePasswordSentWithIt`, `TestLoginCodeClaimsUnconfirmedAccount`, `TestClaimRemovesSecondFactorAndChallenges`, `TestCodeRefusedForConfirmedAccount`, `TestClaimByCodeRechecksTheAccount`, `TestCardAccountIsNeverClaimed`, `TestRegistrantConfirmsWithTheSamePassword`, `TestClaimTellsTheAddressWhenAPasswordIsReplaced` (a replaced password is told, `pw_replaced`), `TestCodeConfirmationNegatives` (rejected passwords count for the address), `TestVerificationEmailPutsTheCodeFirst`; known residual A20, to be flipped when it is closed: `TestKnownResidualLinkAfterCodeLockoutKeepsTheRegistrant`, `TestKnownResidualLinkConfirmsSuspendedUnconfirmedAccount`; HTTP `TestVerifyEmailCodeClaimsTheAccount`, `TestVerifyEmailCodeAfterRacingRegistration`, `TestVerifyEmailCodeForConfirmedAccount`, `TestVerifyEmailCodePasswordField`, `TestCodesDoNotTouchCardAccounts` |
| A sign-in, password change or second-factor request that passed its check before the account's credentials changed and writes afterwards | `auth` `TestLoginRefusedWhenCredentialChanged`, `TestChangePasswordRefusedWhenCredentialChanged`, `TestPasswordChangeAndResetEndSecondFactorChallenges`, `TestDeleteOwnAccountNeedsALiveSession`, `TestSecondFactorManagementNeedsALiveSession`, `TestClaimDuringConcurrentSignIns` (6 goroutines signing in during a claim), `TestSignInFailureCountIsClearedOnlyBySuccess` (a refused sign-in does not clear the failure count) |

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
| Core-held device keys (ADR-0034) | `devices` `TestKeySealer` (wrong row, wrong secret, tampering), `TestCoreGeneratedKeys` (sealed, not in clear, wiped on rotation and revocation, wrong size refused), HTTP `TestVPNHTTPFlow` (`/devices/{id}/config`: 401, another user's device 404, device-held key 409, the key matches the public key, each view audited), `admin` `TestRotateTOTPKeyCommand` (re-sealed, never printed) |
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

## Payments, scratch cards, resellers, usage (Phase 6 and ADR-0032, implemented)

| Threat | Test |
|---|---|
| Forged, stale, tampered or unsigned webhooks | `payments` `TestCheckoutWebhookAndFulfilment` (rejected, nothing stored) |
| Replayed webhooks and concurrent confirmations paying twice | `TestCheckoutWebhookAndFulfilment` (duplicate event), `TestConcurrentConfirmationsApplyOnce` |
| A provider amount or currency that differs from the invoice | `TestReviewApproveFailAndExpire`, `TestHeldPaymentsAreReturnedAndProviderDataValidated` (held for review, never applied, returned in full) |
| Invalid data from a provider adapter | `TestHeldPaymentsAreReturnedAndProviderDataValidated` (dead-lettered, nothing recorded) |
| Ledger tampering, or a ledger out of step with payments | `migrations` `TestBusinessLedgersAreAppendOnly`; `billing.Reconcile` after every payments scenario, plus a tampering case |
| Checkout without a provider, or a webhook to an unknown provider | `TestCheckoutWithoutProvider`; HTTP `TestBusinessHTTPFlow` and e2e (503, 404) |
| Card number guessing, typos, enumeration | `cards` `number_test.go` (every typo and swap rejected, strict parsing); `cards` `TestActivateIsRateLimitedPerAddress`; `reseller` `TestRedemptionRateLimits`, `TestRedemptionEligibilityAndSelfGrant` |
| Double redemption | `TestParallelRedemptionOneWinner` (10 parallel redemptions, one winner) |
| Wallet overdraw | `TestConcurrentPurchasesNeverOverdraw` (12 sales and 3 card batch purchases against a 5-term balance) |
| Deadlocks between administrators and resellers, or between usage and connect | `TestAdministrationAndPurchasesDoNotDeadlock` (49 deadlocks without the fix), `vpn` `TestUsageAndConnectDoNotDeadlock` (deadlocks without the fix) |
| A reseller reaching another reseller's or a pre-existing customer | `TestSalesScopeAndWallet`, HTTP `TestBusinessHTTPFlow` (404) |
| Reseller endpoints by a non-reseller (2FA is optional for resellers, ADR-0046: a reseller without it is allowed) | HTTP `TestBusinessHTTPFlow`, e2e (`forbidden`) |
| Self-administration: paying for, refunding or crediting yourself, or redeeming your own batch | `reseller` `TestAdministration`, `TestRedemptionEligibilityAndSelfGrant`; payments through `CheckManage` |
| Admin business endpoints without permission | `TestAdminRoutesDeclarePermissions`, HTTP (support cannot record, refund or create) |
| A node reporting another node's peer, replays, counter resets, overflow | `vpn` `TestUsageDeltas`, `TestUsageEdgeCases` (saturation, concurrent first reports, future start) |
| Bandwidth limit bypass | `TestBandwidthLimitEnforced`; `TestUsageEdgeCases` (a report waits for Connect's subscription lock) |
| Card numbers stored or replayed | Batch creation excluded from Idempotency-Key storage (`routes.go`); tests check that numbers appear in no table, audit entry or job, and that batch reads never contain them |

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
| A SECURITY DEFINER function hijacked through the caller's temporary schema | `migrations` `TestPruneUsageLedgerCannotBeHijacked`, with TEMPORARY granted on purpose; `TestAppRolePrivileges` checks the application role cannot create temporary tables |
| A privileged role taken over as the application role (server file access, `pg_*_all_data`, replication, membership in a privileged role, a role owning objects) | `database` `TestEnsureAppLogin` (each case refused; CheckRole flags the privileged ones); `migrate` `TestUpProvisionsTheApplicationRole` (tables without grants fail the run) |
| Brute-forcing the second factor with a known password, over many challenges and addresses | `auth` `TestMFAGuessesAreCappedPerAccount`, `TestConcurrentMFAGuessesAreCapped` (30 concurrent guesses: exactly 10 checked) |
| Bypassing the login lockout with concurrent requests | `auth` `TestConcurrentLoginFailuresAreCapped` (40 concurrent wrong passwords from 40 addresses: exactly 5 checked) |
| Binding an attacker's authenticator with a stolen session, or to a pre-registered unverified account | `auth` `TestMFAEnrolmentNeedsVerifiedEmailAndPassword`, `TestPasswordResetDropsSecondFactorOfUnverifiedAccount`; HTTP and e2e: enable without the password is `401 invalid_credentials` |
| Staff roles on a password-only account | `admin` `TestAssignRolesGuards`; HTTP `TestAdminHTTPRequiresMFAAndPermissions` (`409` until 2FA is enabled) |
| Backups altered or inconsistent | Drill: a tampered backup was refused; counts come from the dump's own snapshot ([backup-restore.md](../operations/backup-restore.md#testing)). The checksum detects corruption only; see the integrity note there. |
| Supply chain | Actions pinned to commit SHAs; the release image is Trivy-gated with signed provenance and SBOM (`release.yml`, not run yet) |
| Web vulnerabilities through the edge | `dast.yml`: OWASP ZAP API scan seeded with the OpenAPI document, daily at 03:17 UTC and on demand; high-risk alerts fail the run. Runs in CI only (ZAP's image cannot be pulled in the development environment); first run 2026-11-30. |

### Internal review (Phase 7)

Two white-box reviews ran on 2026-11-27: one of the whole API and auth
layer, and one of the Phase 7 changes. Every finding below was reproduced
first, with a probe test or SQL against the test database. Each fix has a
regression test, and each test was checked to fail with the fix reverted.

| # | Finding | Severity | Fix |
|---|---|---|---|
| 1 | `prune_usage_ledger` (SECURITY DEFINER) resolved `usage_ledger` through the caller's temporary schema. As the application role: a temporary table with a trigger, then `SELECT prune_usage_ledger(...)`, made the role **superuser**. Reproduced: "running as routevpn". | **Critical** | Schema-qualified table, `search_path = pg_catalog, public, pg_temp`; TEMPORARY no longer granted to `routevpn_app` (00020, `restore.sh`) |
| 2 | No per-account limit on second-factor guesses: with a known password, each login gave a fresh challenge of 5 guesses; only a per-IP limit applied (200 guesses for one account, none limited). | High | `auth.mfa_failures.user`, 10 per hour, reserved before the check, also blocking new challenges |
| 3 | The per-account login lockout was checked before the password and counted after it, so concurrent attempts all passed (60 concurrent wrong passwords, all checked; the limit is 5). | Medium | The attempt is counted atomically before the check; success resets |
| 4 | Pre-registration hijack: anyone could register an address, enrol an authenticator on the unverified account, and lock the address's owner out after the owner reset the password. | Medium | Enrolment needs a verified address; a reset of a never-verified account deletes its second factor |
| 5 | MFA enrolment needed only a session: a stolen session could bind the attacker's authenticator (and sign out the owner); staff roles could sit on password-only accounts. | Medium | Enable requires the password; roles with permissions require the account's 2FA first |
| 6 | Release job on the pull-request runner pool and Docker daemon: a pull request could re-tag the image between scan and push, or read the job's token. | High | The push checks the scanned image ID. `RELEASE_RUNS_ON` selects the runner; since 2026-12-01 it defaults to the shared self-hosted pool (cost decision, ADR-0024 amendment), so cache poisoning by an earlier pull-request job is an **accepted risk**; set it to `["ubuntu-latest"]` to restore a fresh VM |
| 7 | The attest actions could not see the job-local registry login (`DOCKER_CONFIG` was set inside one step only). | High (release would fail) | `DOCKER_CONFIG` exported to every later step |
| 8 | Pruned payment events broke webhook redelivery: the new event's job collided with the old job's idempotency key, and every retry got a 500. | Medium | The job is keyed on the event row |
| 9 | `restore.sh`: services left stopped after an early failure; a failed stop hidden; non-atomic renames. | Medium | Trap restarts services before the swap; stop verified; connections blocked and both renames in one transaction |
| 10 | The production role check missed replication, server-file roles, `pg_*_all_data` and privileges reached through membership; provisioning could take over any existing role. | Medium | One predicate for both checks, including membership; existing roles owning objects or in other roles are refused |
| 11 | Tool images (Trivy, ZAP, k6) pinned by tag only; Trivy runs with the Docker socket. | Medium | Pinned by digest |
| 12 | Minor: redundant `git fetch` in the release (fails on private repositories); default privileges only cover the migrating role; non-ASCII application passwords; `backup.sh` directory mode, partial files and a shared counts file; a restarted worker clearing the audit alert; load tooling with no production guard, a world-writable directory, and status polls mixed into the read threshold. | Low | Each fixed (see the Phase 7 report) |

**Accepted, documented** ([known-limitations.md](../roadmap/known-limitations.md)):
- **Reseller invitations reveal whether an address is registered.** This
  is limited to 50 per hour per reseller.
- **The default `HTTP_TRUSTED_PROXIES` trusts every private range.**
  Narrow it to the edge in production. *Since fixed:* the production
  override trusts only `EDGE_SUBNET`, and production refuses ranges wider
  than /24 or /64 (`TestProductionValidation`).
- **The lockout can be abused.** Anyone can lock an address out of password
  sign-in for 15 minutes; that is the price of the per-account limit.

**Checked and found sound** (summary):
- **Tokens.** Access tokens are EdDSA only, and the session, status and
  permissions are re-read on every request. Refresh rotation detects reuse.
  Reset and verify tokens are single-use hashes.
- **No account enumeration.** Register, forgot and login answer the same
  way whether or not the account exists.
- **No cross-account access.** Every customer endpoint is scoped to the
  caller (foreign IDs give 404). Every admin route declares its permission
  and applies the hierarchy checks, and reseller actions check the
  reseller-customer link.
- **Node gateway.** TLS 1.3 with the certificate pinned per node and
  re-checked on streams.
- **Money.** Amounts come from the server. Webhooks are re-verified with
  the provider, and wallet and refund updates run under row locks.
- **Idempotency** is scoped to the principal.
- **SQL** is parameterised, input decoding is strict, logs are redacted,
  and the edge headers are in place.

## Not done

- **External penetration test.** It needs a third party.
- **Container benchmark** (CIS Docker).
