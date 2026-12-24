# Requirements

Each requirement has an ID so that designs, tests and ADRs can refer to it.
Status reflects the current implementation.

## Functional requirements

| ID | Requirement | Phase | Status |
|---|---|---|---|
| FR-AUTH-1 | Registration, login and logout with email and password | 2 | **Implemented** |
| FR-AUTH-2 | JWT access tokens and rotating refresh tokens, with revocation and reuse detection | 2 | **Implemented** |
| FR-AUTH-3 | Password reset, email verification, optional TOTP 2FA | 2 | **Implemented** |
| FR-AUTH-4 | Session management, login attempt limits, IP rate limiting, account suspension | 2 | **Implemented** |
| FR-USR-1 | User profiles, account lifecycle, admin search and filtering | 2 | **Implemented** |
| FR-RBAC-1 | Roles, permissions, resource-level authorization, admin activity tracking | 2 | **Implemented** (reseller scoping since Phase 6) |
| FR-PLAN-1 | Plans with duration, device limit and bandwidth limit | 3 | **Implemented** (bandwidth enforced per term since Phase 6, given Agent usage reports) |
| FR-SUB-1 | Subscription activation, renewal, expiry, suspension, cancellation and history | 3 | **Implemented** (activation by admins, payments, scratch cards and reseller sales since Phase 6; plan changes from the wallet, ADR-0056) |
| FR-DEV-1 | Device registration with client-generated public keys, limits, revocation, status | 3 | **Implemented** (last-seen tracking from session telemetry, Phase 5) |
| FR-NODE-1 | Node registration, mTLS identity, health, capacity, maintenance, draining, recovery | 4 | **Implemented** (states enforced by the scheduler since Phase 5) |
| FR-SCHED-1 | Node selection that never picks an unhealthy, disabled or draining node | 5 | **Implemented** (property-tested) |
| FR-IPAM-1 | Per-node IPv4 pools (IPv6-ready) with duplicate-free allocation | 5 | **Implemented** (IPv4; IPv6 pools not yet) |
| FR-PROV-1 | Asynchronous, idempotent peer provisioning with reconciliation | 5 | **Implemented** in the Core, tested against test Agents; the real Agent and 3x-ui adapter are a separate repository |
| FR-SESS-1 | Session state derived from engine handshake telemetry | 5 | **Implemented** |
| FR-USE-1 | Usage ledger that tolerates counter resets and node restarts | 6 | **Implemented** in the Core (the Agent must send `PeerUsage`) |
| FR-PAY-1 | Payment provider adapter with server-side verification | 6 | **Partly**: the provider interface, server-side confirmation, webhook verification and manual payments are implemented and tested against a test double. **No real provider adapter** (none contracted). |
| FR-RES-1 | Reseller accounts, wallets, transactions, commissions | 6 | **Implemented**: prepaid wallets; the margin is recorded per purchase |
| FR-VOU-1 | Prepaid card batches, single redemption under concurrency (scratch cards replaced vouchers, ADR-0032) | 6 | **Implemented** |
| FR-NOTI-1 | Email notifications and a push-provider interface, with history | 6 | **Implemented** (e-mail; push is an interface without a provider) |
| FR-AUD-1 | Attributable, tamper-evident audit log | 2 | **Implemented** |
| FR-JOB-1 | Durable background jobs: retry with exponential backoff, max attempts, dead state, idempotency, locking, recovery after restart, timeouts, history | 1 | **Implemented** |
| FR-OPS-1 | `/healthz`, `/readyz`, `/metrics` | 1 | **Implemented** |

## Non-functional requirements

| ID | Requirement | Status |
|---|---|---|
| NFR-SEC-1 | TLS on every external API. mTLS between Core and Agent. | TLS edge config implemented (Phase 1). Core ↔ Agent mutual TLS 1.3 implemented (Phase 4). |
| NFR-SEC-2 | No passwords, tokens or private keys ever logged or stored in plaintext | **Implemented**: key-based log redaction, `Secret` type, no query strings logged; passwords as Argon2id, tokens and recovery codes as SHA-256, TOTP secrets AES-256-GCM encrypted, signing keys only in secret files (Phase 2). |
| NFR-SEC-3 | Containers run as non-root on read-only filesystems with dropped capabilities | **Implemented** |
| NFR-SEC-4 | Dependency and image vulnerability scanning in CI | **Implemented** (govulncheck, Trivy) |
| NFR-REL-1 | Graceful shutdown that never drops in-flight requests or jobs | **Implemented** |
| NFR-REL-2 | No business-critical state held only in Valkey | **Implemented** (design rule, documented) |
| NFR-OBS-1 | Structured JSON logs with request and correlation IDs | **Implemented** |
| NFR-OBS-2 | Prometheus metrics for HTTP, DB pool, jobs and dependencies | **Implemented** |
| NFR-MNT-1 | Versioned, reversible SQL migrations validated in CI | **Implemented** |
| NFR-MNT-2 | OpenAPI 3.2.1 contract kept in sync with the router | **Implemented** (enforced by test) |
| NFR-PERF-1 | Load-tested capacity targets | **Partly**: k6 scenarios with agreed thresholds pass on a single shared host ([load-testing.md](testing/load-testing.md)). There are no capacity claims at production scale. |
| NFR-HA-1 | High availability and documented disaster recovery | **Partly**: the restore was drilled twice (host loss: 28.6 s, then 31 s with the final scripts). The HA design is documented ([high-availability.md](architecture/high-availability.md)), not deployed; PITR is not set up. |
