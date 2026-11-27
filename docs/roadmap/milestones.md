# Milestones

Each milestone ends with code, tests and docs reviewed, and CI green. A
phase starts only after the previous one is accepted.

| Milestone | Exit criteria | Status |
|---|---|---|
| **M1: Foundation** (Phase 1) | Processes, config, logging, PostgreSQL, Valkey, migrations, durable job queue, health/readiness/metrics, Docker/Compose/Nginx, CI, foundational docs. Verification report in [implementation-plan.md](implementation-plan.md#phase-1-report). | **Done** |
| **M2: Identity** (Phase 2) | Register, login, refresh rotation with reuse detection, logout, reset, verification, optional TOTP, RBAC with a route-permission coverage test, audit log with hash chain, app-level rate limiting, security tests. Report in [implementation-plan.md](implementation-plan.md#phase-2-report). | **Done** |
| **M3: Entitlements** (Phase 3) | Plans, subscription lifecycle and history, device registration with public keys only, device limits under concurrency, revocation enqueuing jobs, Idempotency-Key store. Report in [implementation-plan.md](implementation-plan.md#phase-3-report). | **Done** |
| **M4: Node fleet** (Phase 4) | Proto + buf lint, Agent enrolment, mTLS identity, heartbeat and health states, capacity metrics, gRPC metrics, mTLS negative tests. Report in [implementation-plan.md](implementation-plan.md#phase-4-report). | **Done** |
| **M5: Provisioning** (Phase 5) | **3x-ui/AWG verification gate run and recorded in ADR-0006** (v3.10.0; gaps listed), IPAM, scheduler, ProvisionPeer/RevokePeer/ReconcileNode, client config delivery, sessions from handshakes, failure/recovery tests. The Agent's 3x-ui adapter is in the separate `routevpn-agent` repository and is **not** part of this milestone. Report in [implementation-plan.md](implementation-plan.md#phase-5-report). | **Done** |
| **M6: Business** (Phase 6) | Payment provider **interface** with server-side confirmation and webhook verification (no real provider: none contracted, ADR-0020), manual payments, append-only ledgers with reconciliation, reset-safe usage ledger with bandwidth enforcement (ADR-0021), prepaid reseller wallets, vouchers, e-mail notifications. Report in [implementation-plan.md](implementation-plan.md#phase-6-report). | **Done, awaiting review** |
| M7: Hardening (Phase 7) | External security review, load tests meeting thresholds, tested backup restore and DR drill, HA design, least-privilege DB roles, dashboards, deployment workflow | Not started |
