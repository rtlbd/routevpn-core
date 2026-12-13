# Implementation Plan

## Repository inspection (start of Phase 1, 2026-11-24)

- Repository `routetechnologies/routevpn-core`, branch
  `claude/routevpn-core-backend-9lct3w`: **no commits, no files** (only
  `.git`). Nothing pre-existing to preserve or overwrite. Greenfield
  confirmed.
- Toolchain available: Go 1.24.7 locally. Go 1.26.11 (current patch) was
  fetched via `GOTOOLCHAIN`, because current releases of pgx, valkey-go,
  goose and client_golang require Go ≥ 1.25/1.26. Docker 29.9 with Compose
  v5.7. PostgreSQL 17.12 and Valkey 8.1.12 images.
- External fact check: upstream 3x-ui v3.7.0 release notes claim native
  AmneziaWG support outside Xray. **Unverified.** It is now a Phase 5 gate
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md)).

## Phases

| Phase | Deliverables | Depends on |
|---|---|---|
| 1. Foundation | config, logging, PostgreSQL, Valkey, migrations, **durable job queue**, API and worker processes with graceful shutdown, health/readiness/metrics, Docker, Compose, Nginx, Prometheus, Makefile, CI, docs | — |
| 2. Identity | auth (Argon2id, JWT, rotating refresh), users, RBAC, audit, app-level rate limiting (the idempotency-key store moved to Phase 3, see the Phase 2 report) | 1 |
| 3. Subscription & device | idempotency-key store, plans, subscriptions + history, devices + public keys, limits, revocation | 2 |
| 4. Node infrastructure | proto + gRPC server, mTLS PKI, enrolment, heartbeat, health, capacity | 1, 2 |
| 5. VPN provisioning | 3x-ui/AWG verification gate, IPAM, scheduler, Agent adapter, provisioning state machine, reconciliation, sessions | 3, 4 |
| 6. Business features | payments, billing, usage ledger, reseller, vouchers, notifications | 3, 5 |
| 7. Hardening | security review, load tests, backup/DR drills, HA, least-privilege DB roles, dashboards, deploy workflow | all |
| 8. Capability and resilience | several engines per node, dual-stack tunnel addresses, node tiers; point-in-time recovery; an HA topology (database standby, Valkey Sentinel, replicated services) with failover drills | 5, 7 |

Each phase: detailed design (update module docs and ADRs) → migrations →
domain + repositories → handlers/jobs → tests (unit, integration,
authorization, failure/recovery) → OpenAPI + docs → verification report →
review. A phase starts only after the previous one is accepted.

## Phase 1 report

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | Repository inspection report | above |
| 2 | Architecture and implementation plan | this file, [architecture/](../architecture/system-architecture.md), 10 ADRs |
| 3 | Directory structure | [system-architecture.md#code-layout](../architecture/system-architecture.md#code-layout) |
| 4 | Go module | `go.mod` (`go 1.26.0`, `toolchain go1.26.11`) |
| 5 | Configuration management | `internal/platform/config` |
| 6 | Structured JSON logging with redaction | `internal/platform/logger` |
| 7 | PostgreSQL connection, health checks, schema-version check | `internal/platform/database` |
| 8 | Valkey connection and health check | `internal/platform/cache` |
| 9 | Migration framework + `migrate` CLI + 2 migrations | `migrations/`, `cmd/migrate` |
| 10 | API server with graceful shutdown (drain → shutdown → ops) | `internal/app/api`, `internal/platform/server` |
| 11 | Worker foundation: durable PostgreSQL job queue with retries, backoff, dead state, idempotency, SKIP LOCKED claims, leases, fencing, reaper, timeouts, history, retention, metrics, graceful/forced shutdown | `internal/platform/queue`, `internal/app/worker` |
| 12 | `/healthz`, `/readyz`, `/metrics` | `internal/platform/health`, `internal/platform/ops` |
| 13 | Dockerfile (multi-stage, distroless, non-root) | `Dockerfile` |
| 14 | Docker Compose (hardened) + production override | `compose.yaml`, `deployments/compose.production.yaml` |
| 15 | Makefile | `Makefile` |
| 16 | GitHub Actions CI (self-hosted compatible) + Dependabot | `.github/` |
| 17 | `.env.example` + secret generator | `.env.example`, `scripts/gen-dev-env.sh` |
| 18 | Foundational docs | `docs/` (index: [README.md](../README.md)) |

### Verification results (executed 2026-11-24, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting | `make fmt-check` | **pass**, no files need formatting |
| Vet | `make vet` (incl. `-tags e2e`) | **pass** |
| Static analysis | `make staticcheck` (v0.8.2) | **pass**, 0 findings (one intentional `%s` test case annotated) |
| Module integrity | `go mod tidy && go mod verify` | **pass**, "all modules verified" |
| Dependency CVEs | `make vuln` (govulncheck v1.10.0) | **pass**, "No vulnerabilities found." |
| Tests | `go test -race -count=1 ./...` against PostgreSQL 17.12 + Valkey 8.1.12 | **pass**: 134 tests passed, 0 failed, **0 skipped**. Total coverage 82.9%. |
| Flakiness | queue, app, server, health tests `-race -count=5` | **pass** in all 5 repetitions |
| Binaries | `make build` | **pass**: `api`, `worker`, `migrate` built and `version` runs |
| Image | `docker build` (CA-injection variant, see limitations) | **pass**. User `nonroot:nonroot`, about 60 MB. |
| Image CVEs | Trivy 0.65.0, HIGH/CRITICAL, ignore-unfixed | **pass**: 0 findings (debian 12.15 base and all 3 Go binaries) |
| Compose | `make compose-config` (base, observability, production) | **pass** |
| Nginx config | `nginx -t` for HTTP and TLS sites | **pass** |
| Prometheus config | `promtool check config` | **pass**, 7 rules |
| CI workflow | `actionlint` v1.7.7 | **pass** |
| Stack startup | `docker compose up -d --wait` from empty volumes | **pass**: postgres, valkey, api, worker, nginx healthy. migrate exited 0. |
| Migrations | `migrate version/status` in the stack, plus up → down-to 0 → up tests | **pass**: `current=2 latest=2 pending=false`. Fully reversible. |
| Health/readiness | e2e + manual probes | **pass**: `/healthz` 200 through Nginx. `/readyz` 200 with database, schema and valkey ok (api) and database, schema and job_runner ok (worker). `/readyz` and `/metrics` 404 at the edge. |
| E2E | `make e2e` | **pass**, 5/5 (liveness, hidden internal endpoints, error envelope + security headers, edge-assigned request IDs, JSON 429 rate limiting) |
| Log hygiene | query-string leak probe across all container logs | **pass**: 0 occurrences. *An earlier run found a real leak in the base Nginx image's default access log. It was fixed by replacing `nginx.conf`.* |
| Dependency outage | stop Valkey → readiness → restart | **pass**: API `/readyz` 503 (`valkey: fail`), `/healthz` stays 200, automatic recovery to ready. Details only in logs. |
| Graceful shutdown | `docker compose stop api worker` | **pass**: "shutdown signal received" → "routevpn api stopped cleanly". Worker: "job runner stopping…" → "stopped cleanly". |
| Monitoring | observability profile | **pass**: Prometheus targets `routevpn-api` and `routevpn-worker` up, 7 rules loaded, all `routevpn_dependency_up` = 1. Grafana health 200. |
| Container hardening | `docker inspect` | **pass**: api and worker run as 65532, read-only rootfs, `CapDrop=[ALL]` |

### Not verified / known limitations

See [known-limitations.md](known-limitations.md). In short: no business
features yet, no job handlers registered, 3x-ui AWG support unverified, the
GitHub workflow has not run on GitHub, no load tests, and no production
readiness claim.

### Next step

Review Phase 1. Once it is accepted, start Phase 2 (Identity) with a
detailed design update of `modules/auth.md`, `users.md`, `admin-rbac.md` and
`audit-logs.md`.

## Post-Phase-1 updates

### 2026-11-24: Dependabot updates applied

All pending Dependabot version bumps were applied together, because the pins
are duplicated across `compose.yaml`, `.github/workflows/*.yml` and the docs.

| Component | From | To |
|---|---|---|
| PostgreSQL image (compose and CI) | 17.12-alpine | **18.6-alpine** (major) |
| Valkey image (compose and CI) | 8.1.12-alpine | **9.2.0-alpine** (major) |
| nginx | 1.28-alpine (unprivileged) | 1.31.9-alpine3.24 (official image, `user: "101:101"`) |
| Prometheus | v3.5.0 | v3.16.0 |
| Grafana | 12.1.1 | 13.3.1 |
| actions/checkout, actions/setup-go, actions/upload-artifact | v4 / v5 / v4 | v7 |

Required change beyond the version numbers: the `pgdata` volume is now mounted
at `/var/lib/postgresql` (PostgreSQL 18 image layout).

Verification (all executed):

- Full test suite with `-race` against PostgreSQL 18.6 and Valkey 9.2.0:
  **134 passed, 0 failed, 0 skipped**.
- Fresh stack with the observability profile from empty volumes: every service
  healthy, `migrate` exited 0, migrations at version 2. Data survives a
  Postgres restart (volume mount verified).
- `make e2e`: 5/5 pass. Query-string leak probe: 0 occurrences in all logs.
- Prometheus (v3.16): both targets up, 7 rules loaded, `promtool check config` passes.
- Grafana 13.3.1: healthy, the provisioned Prometheus datasource reports OK.
- nginx 1.31: `nginx -t` passes for the HTTP and TLS sites.
- `make compose-config` and `actionlint`: pass.
- PostgreSQL 18 on a PostgreSQL 17 data volume: refuses to start (exit 1,
  explicit message), with no data change.

**Not verified:** the `actions/*@v7` bumps. They can only run on GitHub.
`setup-go` and `checkout` v7 use a newer Node runtime in the action, so
self-hosted runners must be recent enough for it (see the action's release
notes). The `docker-runner` version should be checked before relying on CI.

### 2026-11-24: Go 1.27.4 and latest versions of everything

Each version was checked against its registry before use (Docker Hub tags,
Go module proxy, `go list -m -u`), then verified by running the checks below.

| Component | From | To |
|---|---|---|
| Go toolchain (`go.mod`, Dockerfile) | 1.26.11 | **1.27.4** (`go 1.27.0`) |
| Go modules | pgx 5.13, goose 3.30.1, chi 5.5, valkey-go 1.0.80, client_golang 1.25, uuid 1.6, yaml 3.0.6 | already the latest. Indirect: puddle 2.2.4, prometheus/common 0.74.0 |
| `go-retry` (indirect) | 0.5.0 | **0.6.0**. v0.7.0 is the latest but breaks goose 3.30.1 (`retry.BackoffFunc` removed), so Dependabot is told to skip it |
| PostgreSQL | 18.6-alpine | **19.0-alpine3.24** (major) |
| Valkey | 9.2.0-alpine | 9.2.0-alpine3.24 (same release, pinned alpine base) |
| nginx | 1.31.9-alpine3.24 | **1.31.10-alpine3.24** |
| Prometheus, Grafana | v3.16.0, 13.3.1 | already the latest |
| distroless runtime | static-debian12 | **static-debian13** |
| Trivy | 0.65.0 | **0.76.2** |
| staticcheck, govulncheck, golangci-lint, gitleaks | v0.8.2, v1.10.0, v2.15.0, v8.30.1 | already the latest |
| actionlint (ad hoc, not pinned) | v1.7.7 | v1.7.12 |

Verification (all executed):

- `gofmt`, `go vet`, `staticcheck`, `golangci-lint` (0 issues), `govulncheck`
  (no vulnerabilities), `go mod verify`, `go mod tidy` (idempotent), `gitleaks`
  (14 commits, no leaks), `actionlint` v1.7.12: all pass.
- Full test suite with `-race` on Go 1.27.4 against PostgreSQL 19.0 and
  Valkey 9.2.0: **134 passed, 0 failed, 0 skipped**, 82.7% coverage. Timing-sensitive
  packages repeated 5 times: stable.
- Image rebuilt on Go 1.27.4 and distroless debian13 (user `nonroot`, about 63 MB).
  Trivy 0.76.2: 0 HIGH/CRITICAL (debian 13.8 and the 3 Go binaries).
- Fresh compose stack with observability from empty volumes: all healthy,
  migrations at version 2, data directory `/var/lib/postgresql/19/docker`, data
  survives a restart, e2e 5/5, no query-string leaks, Prometheus targets up,
  Grafana datasource OK, `nginx -t` (TLS site, uid 101, read-only) and
  `promtool` pass.

Findings during the update:

1. **`go get -u` broke the build** by taking go-retry to v0.7.0 (see above).
2. **Go 1.27 exposed a flaky test** (`TestRunServersGracefulShutdownSequence`,
   5 of 40 runs failing on 1.27.4 vs 0 of 40 on 1.26.11). The test's polling
   client left an unused keep-alive connection, which `http.Server.Shutdown`
   waits for. Fixed in the test (non-reusing client): 0 of 60 failures on both
   versions. Production code was not changed.

**Not verified:** the latest versions of `actions/checkout`, `setup-go` and
`upload-artifact`. This session's GitHub access is limited to this repository.
They stay at v7, the versions Dependabot proposed. Go 1.27.5+ could not be
downloaded here (the egress proxy refused it), so 1.27.4 is what was tested.

## Phase 2 report

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | Migrations 00003 (identity), 00004 (RBAC + seeded catalogue and system roles), 00005 (append-only audit log); reversible | `migrations/`, [schema-reference.md](../database/schema-reference.md) |
| 2 | Authentication: registration, e-mail verification, login, logout, EdDSA access tokens, rotating refresh tokens with reuse detection, password reset and change, optional TOTP 2FA with recovery codes, session listing and revocation, invitations, self-deletion | `internal/auth`, [modules/auth.md](../modules/auth.md) |
| 3 | Login limits, IP rate limiting (Valkey, fail closed), suspension, brute-force protection | `internal/auth/limits.go`, `internal/platform/ratelimit` |
| 4 | User management: profiles, lifecycle, admin search, update, suspend, reactivate, delete (anonymise) | `internal/users`, [modules/users.md](../modules/users.md) |
| 5 | RBAC: permission catalogue, system and custom roles, assignment, route-permission table with coverage test, hierarchy and anti-escalation checks, staff 2FA requirement | `internal/admin`, `internal/app/api/v1`, [modules/admin-rbac.md](../modules/admin-rbac.md) |
| 6 | Audit logging: same-transaction writes, redaction, hash chain, verification, admin search API | `internal/audit`, [modules/audit-logs.md](../modules/audit-logs.md) |
| 7 | 38 REST operations on 29 paths under `/api/v1/{auth,profile,admin}`, with the OpenAPI 3.1 contract | `internal/app/api/v1`, `api/openapi/openapi.yaml` |
| 8 | Worker: e-mail jobs (SMTP, worker-generated tokens), hourly cleanup task with advisory lock | `internal/auth/jobs.go`, `internal/platform/mail`, `internal/platform/periodic` |
| 9 | Admin CLI: `create-superadmin` (password on stdin), `audit-verify` | `cmd/admin` |
| 10 | Compose: key secrets, Mailpit (dev only), egress network for SMTP, `admin` tools service; production override requires real SMTP | `compose.yaml`, `deployments/compose.production.yaml` |
| 11 | CI: e2e bootstraps a superadmin, runs identity flows through Mailpit, verifies the audit chain and scans logs for passwords | `.github/workflows/e2e.yml` |
| 12 | Alerts for refresh-token reuse, login rate limiting, limiter errors, failing periodic tasks | `configs/prometheus/alerts.yml` |
| 13 | Docs: modules, API guide and reference, error codes, configuration, schema, ER diagram, threat model, token security, secrets, 4 ADRs (0011–0014) | `docs/` |

### Verification results (executed 2026-11-27, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting | `gofmt -l` over all Go files | **pass**, none |
| Vet | `go vet ./...` and `-tags e2e ./tests/...` | **pass** |
| Static analysis | `make staticcheck` (v0.8.2) | **pass**, 0 findings |
| Lint | `make golangci-lint` (v2.15.0) | **pass**, 0 issues (three gosec G101 false positives on identifier names were resolved by renaming, not suppressed) |
| Dependency CVEs | `make vuln` (govulncheck v1.10.0) | **pass**, "No vulnerabilities found." |
| Tests | `go test -race -count=1 ./...` against PostgreSQL 19.0 + Valkey 9.2.0 | **pass**: 198 top-level tests (plus 45 subtests) passed, 0 failed, **0 skipped**. Total statement coverage 68.5% (per-package accounting; `internal/app/api/v1` shows 9.1% in its own package but 79.8% when measured with the HTTP integration tests via `-coverpkg`). |
| Flakiness | auth, app, users, admin, audit, ratelimit, periodic, admin CLI with `-race -count=3` | **pass** in all repetitions |
| Concurrency | 10 concurrent refreshes of one token; 20 concurrent audit writers | **pass**: exactly one refresh wins; the audit chain stays linear |
| OpenAPI | `openapi-spec-validator`; `TestOpenAPICoversRoutes`; error-code enum test | **pass**: valid 3.1; all 40 operations (31 paths) match the router; 18 error codes match the catalogue |
| Route permissions | `TestAdminRoutesDeclarePermissions` | **pass**: all 18 admin routes in the permission table, all permissions known |
| Image | `docker build` (CA-injection variant, see limitations) | **pass**: four binaries, user `nonroot:nonroot`, about 84 MB |
| Image CVEs | Trivy 0.76.2, HIGH/CRITICAL, ignore-unfixed | **pass**: 0 findings (debian 13.8 base, api, worker, migrate, admin) |
| Compose | `make compose-config` (base, observability, production) | **pass** |
| Nginx | `nginx -t` with the new auth zone | **pass** |
| Prometheus | `promtool check config` | **pass**, 11 rules |
| Workflows | `actionlint` v1.7.12 | **pass** |
| Stack startup | `docker compose up -d --wait` from empty volumes with an existing Phase 1 `.env` | **pass**: postgres, valkey, mailpit, api, worker, nginx healthy; migrate exited 0 |
| E2E | `make e2e` with Mailpit and a CLI-created superadmin | **pass**, 7/7: the 5 Phase 1 probes plus registration → Mailpit → verification → login → refresh rotation → reuse revokes the session → password reset revokes sessions → logout → customer refused by admin API; superadmin → 2FA enrolment → admin API → recovery-code sign-in |
| Audit chain | `admin audit-verify` after e2e | **pass**: "audit log intact: 18 entries verified" |
| Log hygiene | all container logs scanned for the test passwords, tokens and a query-string probe | **pass**: 0 occurrences; no 5xx responses logged |
| Secret files | root-owned `0400` vs. UID-65532-owned `0400` bind mounts | verified: only the latter is readable in the container (docs corrected accordingly) |

### Defects found and fixed during verification

- `GET /admin/users/{id}/roles` also required `users:read` (found while
  reviewing the generated endpoint docs; regression test added).
- Audit metadata redaction did not descend into arrays (found by review;
  metadata is now normalised through JSON before redaction; test added).
- Missing indexes on several foreign keys (`mfa_challenges.user_id`,
  `user_roles.granted_by`, full indexes on token `user_id`/`session_id`).
- Role validation errors named the wrong field and exposed internal text.
- The cleanup task's log counts were redacted because their keys contained
  "token".
- OpenAPI omitted `invalid_mfa_code` on two operations and 400/415 on JSON
  operations; one description linked a non-existent file.
- The Phase 1 secrets guide recommended root-owned `0400` secret files, which
  the non-root containers cannot read.

### Deviations from the plan

- **Idempotency-Key store moved to Phase 3.** No Phase 2 endpoint creates
  billable state; it will be built with the first one that does.
- Lockout uses a Valkey failure counter per address rather than progressive
  delays recorded in PostgreSQL ([auth.md](../modules/auth.md#differences-from-the-original-baseline)).
- Permissions are read per request instead of being embedded in the token
  ([ADR-0011](../architecture/architecture-decisions/0011-per-request-session-validation.md)).
- Audit verification is a CLI command, not a scheduled task.

### Not verified / known limitations

See [known-limitations.md](known-limitations.md#identity-phase-2). In short:
no load tests (Argon2id cost under concurrency is unmeasured), delivery
tested only against Mailpit, no external security review, and no production
readiness claim. The CI workflows for this change have not run yet at the
time of writing.

### Next step

Review Phase 2. Once accepted, Phase 3 (subscription and device) starts
with the idempotency-key store and the detailed designs of `plans.md`,
`subscriptions.md` and `devices.md`.

## Post-Phase-2 updates

### 2026-11-27: Repository moved to `rtlbd/routevpn-core`

The repository was transferred from the `RouteTechnologies` organisation to
`rtlbd`. The Go module path changed accordingly from
`github.com/routetechnologies/routevpn-core` to
`github.com/rtlbd/routevpn-core` (all imports, `go.mod`, the build-info
`-ldflags` in the Makefile and Dockerfile, the goimports local prefix in
`.golangci.yml`, and the image's `org.opencontainers.image.source` label).
GitHub redirects the old URLs, but local clones should update their remote:
`git remote set-url origin https://github.com/rtlbd/routevpn-core.git`.
The licence identifier `LicenseRef-RouteTechnologies-Proprietary` names the
copyright holder, not the GitHub organisation, and is unchanged. The
repository inspection above records the state at the start of Phase 1.

## Phase 3 report

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | Migrations 00006 (idempotency keys), 00007 (plans, prices), 00008 (subscriptions, append-only history), 00009 (devices, device keys), 00010 (six permissions and grants); reversible | `migrations/`, [schema-reference.md](../database/schema-reference.md) |
| 2 | Idempotency-Key store in PostgreSQL: scoped by principal, method and path, 24-hour replay, 409 on a different body or an in-progress/unknown outcome, 5xx not stored, hourly cleanup | `internal/platform/idempotency`, [ADR-0015](../architecture/architecture-decisions/0015-idempotency-key-store.md) |
| 3 | Plans: catalogue, admin create/update/archive (never deleted), prices in integer minor units per ISO 4217 currency | `internal/plans`, [modules/plans.md](../modules/plans.md) |
| 4 | Subscriptions: admin grant, extend, suspend, reactivate, cancel (now or at period end), withdraw cancellation; plan-limit snapshot; one current subscription per user (partial unique index); append-only history; expiry job plus five-minute sweep | `internal/subscriptions`, [modules/subscriptions.md](../modules/subscriptions.md), [ADR-0016](../architecture/architecture-decisions/0016-entitlement-snapshots-expiry-and-revocation-outbox.md) |
| 5 | Devices: client-generated X25519 public keys only (canonical, not low-order, unique forever), device limit under concurrency, rename, key rotation, revocation by owner or admin | `internal/devices`, [modules/devices.md](../modules/devices.md) |
| 6 | Revocation outbox: `vpn.revoke_peers` jobs on the `provisioning` queue in the same transaction as every change that removes access (consumed in Phase 5) | `internal/provisioning/outbox.go` |
| 7 | Account lifecycle hooks: suspension and deletion revoke devices and end subscriptions in the users transaction | `internal/users` (`LifecycleHook`) |
| 8 | 25 new REST operations on 19 paths (16 admin routes in the permission table), OpenAPI 3.1 contract updated | `internal/app/api/v1`, `api/openapi/openapi.yaml` |
| 9 | Error codes `subscription_required` (403) and `device_limit_reached` (409); CORS exposes `Location` and `Idempotent-Replayed` | `internal/platform/httpx`, [error-codes.md](../api/error-codes.md) |
| 10 | Metrics `routevpn_subscription_events_total`, `routevpn_device_events_total`; the job-backlog alert excludes the `provisioning` queue until Phase 5 | `configs/prometheus/alerts.yml` |
| 11 | e2e: plan → grant → device registration (limit, key reuse, `private_key` refused) → rotation → revocation → suspension → cancellation, with revocation jobs | `tests/e2e/entitlement_test.go` |
| 12 | Docs: three module designs, two ADRs, API reference and conventions, schema and ER diagram, threat model (T25–T29, A7, A8), security and integration testing, known limitations | `docs/` |

### Verification results (executed 2026-11-27, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting | `gofmt -l` over all Go files | **pass**, none |
| Modules | `go mod tidy` (no diff), `go mod verify` | **pass** |
| Vet | `go vet ./...` and `-tags e2e ./tests/...` | **pass** |
| Static analysis | `make staticcheck` (v0.8.2) and `-tags e2e ./tests/...` | **pass**, 0 findings |
| Lint | `make golangci-lint` (v2.15.0) | **pass**, 0 issues |
| Dependency CVEs | `make vuln` (govulncheck v1.10.0) | **pass**, "No vulnerabilities found." |
| Tests | `go test -race -count=1 ./...` against PostgreSQL 19.0 + Valkey 9.2.0 | **pass**: 226 top-level tests (plus 45 subtests) passed, 0 failed, **0 skipped**. Total statement coverage 65.5%; plans 80.4%, subscriptions 80.5%, devices 82.4%, idempotency 78.5%, provisioning 100%. |
| Flakiness | migrations, idempotency, plans, subscriptions, devices, provisioning, app, users with `-race -count=3`; `TestParsePublicKey` 300 times | **pass** in all repetitions |
| Concurrency | 12 concurrent device registrations against a limit of 3; 8 concurrent requests with one Idempotency-Key | **pass**: exactly 3 devices; the handler ran once, the others got the replay or 409 |
| Database constraints | `TestEntitlementConstraintsRejectInvalidState` (37 invalid statements plus the append-only history triggers); migration up/down tests | **pass**: every statement rejected with an integrity violation (`23xxx`); history rejects UPDATE/DELETE |
| OpenAPI | `openapi-spec-validator`; `TestOpenAPICoversRoutes`; error-code enum test; spec copy in `docs/api` identical | **pass**: valid 3.1; 65 operations on 50 paths match the router; 20 error codes match the catalogue |
| Route permissions | `TestAdminRoutesDeclarePermissions` | **pass**: all 34 admin routes in the permission table, all permissions known |
| Image | `docker build` (CA-injection variant, see the Phase 2 limitations) | **pass**: user `nonroot:nonroot`, about 85 MB |
| Image CVEs | Trivy 0.76.2, HIGH/CRITICAL, ignore-unfixed | **pass**: 0 findings (debian 13.8 base, api, worker, migrate, admin) |
| Compose | `make compose-config` | **pass** |
| Prometheus | `promtool check rules` | **pass**, 11 rules |
| Workflows | `actionlint` v1.7.12 (workflows unchanged) | **pass** |
| Stack startup | `docker compose up -d --wait` from empty volumes | **pass**: postgres, valkey, mailpit, api, worker, nginx healthy |
| E2E | `make e2e` with a CLI-created superadmin | **pass**, 8/8 (the 7 earlier flows plus `TestSubscriptionAndDeviceLifecycle`) |
| Audit chain | `admin audit-verify` after e2e | **pass**: "audit log intact: 31 entries verified" |
| Jobs | `jobs` table after e2e | `vpn.revoke_peers` 4 pending on `provisioning` (no consumer until Phase 5, as designed); `subscriptions.expire` 2 pending (due at the subscriptions' end); e-mail jobs succeeded |
| Log hygiene | all container logs scanned for the test passwords and a query-string probe; API status and level scan | **pass**: 0 occurrences; no 5xx responses and no ERROR entries |
| Secrets | `make gitleaks` (v8.30.1) over the full history | **pass**, no leaks. The example `Idempotency-Key` UUIDs in the endpoint reference were reported by `generic-api-key`; a new allowlist entry in `.gitleaks.toml` matches only a whole UUID in that file (checked: other values in the same file are still reported). |
| Expiry job | a subscription moved past its end in the database, worker left running | **pass**: became `expired` with a `system` history entry, the job succeeded, and a revocation job was queued |

### Defects found and fixed during verification

- An audit write inside an account lifecycle hook could deadlock against a
  concurrent device revocation (both take the audit advisory lock). Hooks no
  longer audit, and the lock order is user row → subscription/device row →
  audit last.
- An empty response body (204) was stored as NULL and failed the CHECK.
- A request path over 512 bytes, or a 1xx status, would have made storing the
  response fail and blocked the key for 24 hours. Long paths are now
  refused with 400 before the handler runs; 1xx is never recorded.
- A price-only plan update did not change `updated_at`.
- Missing database rules (review of the migrations): `end_reason` now matches
  the terminal status, snapshot `plan_code`/`plan_name`/`tier` follow the
  plan rules, region arrays reject duplicates, `revoked_by` requires a
  revoked device, and the catalogue index includes `id`, as the query does.
- CORS did not expose `Location` and `Idempotent-Replayed` to browsers.
- OpenAPI declared `Idempotent-Replayed` on device GET/PATCH, lacked the
  `end_reason` enum on two schemas and the Idempotency-Key pattern.
- `TestParsePublicKey` passed a URL-safe-alphabet case only when the random
  key contained `+` or `/` (test bug; it now forces one).
- Phase 2 docs placed reseller scoping in Phase 3; it is Phase 6.

### Deviations from the plan

- Subscriptions are activated only by administrators (`source = 'admin'`).
  Payment and voucher sources are Phase 6.
- Revocation does not reach VPN nodes yet: it is a durable outbox whose
  consumer arrives in Phase 5 ([ADR-0016](../architecture/architecture-decisions/0016-entitlement-snapshots-expiry-and-revocation-outbox.md)).
- Idempotency covers the five Phase 3 creation/extension endpoints, not the
  Phase 2 endpoints.

### Not verified / known limitations

See [known-limitations.md](known-limitations.md#entitlements-phase-3). In
short: nothing is enforced on nodes yet, no load tests, no external
security review, and no production readiness claim. The CI workflows for
this change have not run yet at the time of writing.

### Next step

Review Phase 3. Once accepted, Phase 4 (node infrastructure: proto, gRPC
server, mTLS PKI, enrolment, heartbeat) starts with its detailed design.

## Phase 4 report

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | Agent protocol v1 (`RegisterNode`, `RenewCertificate`, `Heartbeat`) as protobuf, linted with buf, generated Go code committed and checked for drift in CI | `api/proto/routevpn/agent/v1`, `api/gen/go`, `buf.yaml`, `buf.gen.yaml`, [agent-protocol.md](../grpc/agent-protocol.md), [ADR-0018](../architecture/architecture-decisions/0018-agent-protocol-tooling.md) |
| 2 | Private PKI: offline root, issuing CA, node and gateway certificates; CSR validation (P-256, P-384, Ed25519); the Core decides every certificate field | `internal/platform/pki`, [certificate-management.md](../security/certificate-management.md) |
| 3 | `admin pki init-root`, `issue-intermediate`, `issue-server` (no database needed, never overwrite, keys `0600`) | `cmd/admin/pki.go`, [operations/pki.md](../operations/pki.md) |
| 4 | Node gateway process: TLS 1.3 only, mutual TLS for every method except enrolment, per-call certificate checks against the database, enrolment rate limit, gRPC limits and keepalive, server certificate hot reload, startup checks of the CA chain | `cmd/nodegw`, `internal/app/nodegw`, [ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md) |
| 5 | Migrations 00011 (nodes, live status, enrolment tokens, certificates, heartbeats) and 00012 (permissions `nodes:read`, `nodes:write`, `nodes:enrol`); reversible | `migrations/`, [schema-reference.md](../database/schema-reference.md) |
| 6 | Node module: inventory, administrative state, single-use hashed enrolment tokens, re-enrolment, renewal with a new key every time, revocation, heartbeat health state machine, sweep and pruning tasks, `vpn.reconcile_node` outbox on recovery and re-enrolment | `internal/nodes`, `internal/provisioning/outbox.go`, [modules/nodes.md](../modules/nodes.md) |
| 7 | 12 admin REST operations on 10 paths (`/api/v1/admin/nodes...`), OpenAPI updated | `internal/app/api/v1/node_handlers.go`, `api/openapi/openapi.yaml` |
| 8 | Compose service `nodegw` with its own network and published port, PKI secrets, production override; development PKI from `gen-dev-env.sh` | `compose.yaml`, `deployments/compose.production.yaml`, `scripts/gen-dev-env.sh` |
| 9 | Metrics (gateway requests and latency, certificate expiry, node fleet, node events, health transitions), Prometheus scrape job, five node alerts | `configs/prometheus` |
| 10 | CI: proto check in the lint workflow, gateway in the build smoke check and the e2e stack, e2e log scan for enrolment tokens and private keys | `.github/workflows` |
| 11 | Docs: node module, protocol, registration, PKI policy and runbook, two ADRs, schema and ER diagram, API reference, configuration, deployment, monitoring, troubleshooting, threat model (T11, T12, T30–T34, A9, A10), security tests | `docs/` |

### Verification results (executed 2026-11-27, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting | `make fmt-check` | **pass** |
| Modules | `make tidy-check`, `go mod verify` | **pass**; new direct dependencies `google.golang.org/grpc` v1.85.0 and `google.golang.org/protobuf` v1.36.12 |
| Vet | `make vet` (incl. `-tags e2e`) | **pass** |
| Static analysis | `make staticcheck` and `-tags e2e ./tests/...` | **pass**, 0 findings |
| Lint | `make golangci-lint` | **pass**, 0 issues. Six gosec findings in new code were fixed, not suppressed: file access in the PKI CLI is confined with `os.Root`; unsigned heartbeat counters are converted through one bounds-checked helper; a constant was renamed (G101 false positive). |
| Dependency CVEs | `make vuln` | **pass**, "No vulnerabilities found." |
| Protocol | `make proto-check` (buf v1.75.0 lint + regenerate + diff) | **pass** |
| Tests | `go test -race -count=1 ./...` against PostgreSQL 19.0 + Valkey 9.2.0 | **pass**: 254 top-level tests (plus 45 subtests) passed, 0 failed, **0 skipped**. Total statement coverage 65.0%; nodes 85.4%, nodegw 77.9%, pki 86.0%, config 91.1%, admin CLI 73.0%, provisioning 100%. |
| Flakiness | nodes, app (api, v1, nodegw, worker), pki, config, provisioning, admin CLI, migrations with `-race -count=3`; the concurrency test with `-count=5` | **pass** in all repetitions |
| Concurrency | 8 concurrent enrolments with one token; 4 heartbeat loops against 6 re-enrolments and edits of the same node | **pass**: one certificate; no deadlock; no heartbeat from a revoked certificate changes the node |
| Database constraints | `TestNodeConstraintsRejectInvalidState` (31 invalid statements, valid counterparts accepted); migration up/down tests | **pass** |
| OpenAPI | `openapi-spec-validator`; `TestOpenAPICoversRoutes`; copy in `docs/api` identical | **pass**: valid 3.1; 77 operations on 60 paths match the router |
| Route permissions | `TestAdminRoutesDeclarePermissions` | **pass**: 46 admin routes declared |
| Image | `docker build` (CA-injection variant) | **pass**: five binaries, `nonroot:nonroot`, about 124 MB (was about 85 MB; the gRPC and protobuf libraries) |
| Image CVEs | Trivy 0.76.2, HIGH/CRITICAL, ignore-unfixed | **pass**: 0 findings (debian 13.8 base, api, worker, nodegw, migrate, admin) |
| Compose, Prometheus, workflows | `make compose-config`; `promtool check config` (16 rules); `actionlint` v1.7.12 | **pass** |
| Stack startup | `docker compose up -d --wait` from empty volumes with the development PKI | **pass**: postgres, valkey, mailpit, api, worker, nodegw, nginx healthy |
| E2E | `make e2e` with a CLI-created superadmin | **pass**, 9/9: the earlier eight plus `TestNodeEnrolmentAndHeartbeat` (create node → token → `RegisterNode` over TLS → token reuse refused → heartbeat without and with a client certificate → enable → revocation refuses the open connection → re-enrolment → heartbeat history) |
| Audit chain | `admin audit-verify` after e2e | **pass**: "audit log intact: 39 entries verified" |
| Jobs and state | `jobs` and `vpn_nodes` after e2e | `vpn.reconcile_node` 1 pending (the re-enrolment) and `vpn.revoke_peers` 4 pending on `provisioning`, as designed; the node `healthy`, `enabled`, 2 certificates |
| Log hygiene | all container logs scanned for the test passwords, `rvn_enrol_`, `PRIVATE KEY` and a query-string probe | **pass**: 0 occurrences; no 5xx and no ERROR entries in api, worker and nodegw |
| Secrets | `make gitleaks` (v8.30.1) over the full history | **pass**, no leaks |

### Defects found and fixed during verification

- **Deadlock between enrolment and heartbeats** of the same node (found in
  the database review, reproduced by a new test that failed with SQLSTATE
  40P01): node writers took `FOR UPDATE` on the node row, which conflicts
  with the `FOR KEY SHARE` that a heartbeat's foreign-key check takes after
  the heartbeat locked the status row. Node writers now use
  `FOR NO KEY UPDATE`.
- **A heartbeat that raced a revocation or re-enrolment** could overwrite
  the reset status. Heartbeats now re-check their certificate after locking
  the status row (and count it as an authentication failure).
- A token pruned between Register's two lookups produced an internal error
  instead of "invalid token".
- An issuing CA subject longer than the database allows would have broken
  every enrolment; it is now rejected at startup.
- The heartbeat index did not match the query order; an unused index was
  removed and a foreign-key index added.
- The trust-anchor expiry gauge reported the last anchor instead of the
  earliest-expiring one.
- The `region_code` list filter was not lower-cased (create was).
- OpenAPI declared 409 on state changes that cannot return it, and its name
  and region patterns rejected input the API accepts.
- The e2e CA path was relative to the wrong directory.
- An alert for enabled nodes that never report was missing (the sweep only
  acts on nodes that reported once).

### Deviations from the plan

- **Separate node gateway process** instead of a gRPC listener in the API
  (ADR-0017): the issuing CA key never enters the internet-facing process.
- **No `Connect` stream yet**: it carries the Phase 5 commands and is added
  then as an additive change; streaming calls are refused today.
- **AmneziaWG obfuscation parameters are not stored**: published constraints
  differ and AmneziaWG 2.0 changed them; they follow the Phase 5
  verification gate.
- **Client server list** (`GET /api/v1/vpn/servers`) moved to Phase 5 with
  node selection.
- Planned tables `vpn_node_health` and `vpn_node_capacity` became
  `vpn_node_status`, `vpn_node_heartbeats` and capacity columns on
  `vpn_nodes`.
- Revocation is checked on every call rather than only at the handshake.

### Not verified / known limitations

See [known-limitations.md](known-limitations.md#nodes-phase-4). In short: no
real RouteVPN Agent exists yet (test clients exercise the protocol); one
gateway instance tested; no load tests; no external security review; no
production readiness claim. The CI workflows for this change have not run
yet at the time of writing.

### Next step

Review Phase 4. Once accepted, Phase 5 (provisioning) starts with the
3x-ui/AmneziaWG verification gate (ADR-0006), then IPAM, the scheduler, the
`Connect` stream and the peer commands.

## Phase 5 report

Scope as agreed: **the Core only**. The real RouteVPN Agent and its 3x-ui
adapter live in the separate `routevpn-agent` repository. Here the Agent
side is exercised by test Agents over real gRPC: an in-process double and an
e2e test Agent against the compose stack.

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | **3x-ui verification gate.** 3x-ui v3.10.0 (tarball sha256 `b647a3e7…ca40d`) ran in two containers. Verified: binding, authentication, inbound parameters and their validation, public-key-only peers, idempotency, counters and handshakes, and a real AmneziaWG handshake with traffic. Recorded with explicit not-verified items. | [ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md) |
| 2 | **Agent protocol v1 additions**, all additive (`buf breaking` against `main` now runs in `make proto-check`): the `Connect` stream; the `EnsurePeer`, `RevokePeer` and `Reconcile` commands; results; the `PeerHandshakes`, `EngineRestarted` and `PeerDrift` events; heartbeat `EngineInfo` with `ipv4_subnet` | `api/proto`, [agent-protocol.md](../grpc/agent-protocol.md), [command-reference.md](../grpc/command-reference.md) |
| 3 | **Migrations.** 00013 adds engines, IP pools, peers, peer events, the command mailbox, sessions and stream markers, and lowers `max_peers` to 20 000. 00014 adds `peers:read` and `peers:revoke`. Both reversible. | `migrations/`, [schema-reference.md](../database/schema-reference.md#00013_provisioning) |
| 4 | **IPAM.** Per-node IPv4 pools, lowest-free allocation under a pool lock, 24 h quarantine. | `internal/ipam`, [ipam.md](../modules/ipam.md) |
| 5 | **Scheduler.** One eligibility function, sticky placement, weighted top-3, re-check under the node lock (in a savepoint), and slot retention for existing peers. | `internal/scheduler`, [scheduler.md](../modules/scheduler.md) |
| 6 | **Provisioning.** The peer state machine with generations; the provision, revoke, revoke-peers and reconcile jobs; superseded-snapshot follow-ups; debounced event reconciliations; periodic reconciliation; command pruning. | `internal/provisioning`, [vpn-provisioning.md](../modules/vpn-provisioning.md) |
| 7 | **Command mailbox** between workers and gateways. | `internal/provisioning/commands.go`, [ADR-0019](../architecture/architecture-decisions/0019-agent-command-mailbox.md) |
| 8 | **Gateway `Connect` stream hub.** Dispatch, results, events, stream ownership across gateways, certificate re-checks, reconcile on connect. | `internal/app/nodegw/stream.go` |
| 9 | **Sessions from handshake telemetry**, plus device `last_seen_at`. | `internal/sessions`, [sessions.md](../modules/sessions.md) |
| 10 | **Engine info and AmneziaWG validation**, following the verified 3x-ui rules. | `internal/nodes/engine.go`, `internal/nodes/amneziawg.go` |
| 11 | **13 REST operations.** Six for customers (servers, connect, disconnect, connections, connection, sessions) and seven for admins (IP pool get/set, reconcile, peers, peer, revoke, VPN sessions). OpenAPI updated; a new error code, `no_server_available`. | `internal/app/api/v1/vpn_handlers.go`, `api/openapi/openapi.yaml`, [endpoint-reference.md](../api/endpoint-reference.md#phase-5--vpn-connections) |
| 12 | **Client configuration.** Rendered from validated engine values and `VPN_CLIENT_*`; no private key. | `internal/vpn/config.go`, [configuration.md](../operations/configuration.md#vpn-client-configuration-api-phase-5) |
| 13 | **Worker** consumes the `provisioning` queue by default; new periodic tasks. | `internal/app/worker`, `internal/platform/config` |
| 14 | **Alerts.** The provisioning exclusion was removed from `RouteVPNJobBacklog`. Four new alerts: peer failures, rejected commands, command timeouts, no Agent streams. | `configs/prometheus/alerts.yml`, [monitoring.md](../operations/monitoring.md) |
| 15 | **Tests.** Unit, property, database, gRPC-stream and HTTP tests, plus e2e `TestVPNConnectThroughAgent`. | see below |
| 16 | **Docs.** Module docs (provisioning, IPAM, scheduler, sessions); protocol; ADR-0006 results and ADR-0019; schema and ER diagram; API reference, conventions and error codes; RBAC; configuration; monitoring; threat model (T12, T29, T35–T37, A7, A10, A11); security tests; known limitations; DR and backup notes. | `docs/` |

### Verification results (executed 2026-11-27, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting | `make fmt-check` | **pass** |
| Modules | `make tidy-check`, `go mod verify` | **pass**; no new dependencies |
| Vet | `make vet` (incl. `-tags e2e`) | **pass** |
| Static analysis | `make staticcheck`, and `-tags e2e ./tests/...` | **pass**. Two ST1005 findings in new code were fixed. |
| Lint | `make golangci-lint` | **pass**, 0 issues. An `errorlint` and an `exhaustive` finding were fixed, not suppressed. |
| Dependency CVEs | `make vuln` | **pass**: "No vulnerabilities found." |
| Protocol | `make proto-check` (buf v1.75.0 lint, **breaking check against `origin/main`**, regenerate and diff) | **pass** |
| Tests | `go test -race -count=1 ./...` against PostgreSQL 19 + Valkey | **pass**: 290 top-level tests (plus 89 subtests) passed, 0 failed, **0 skipped**. Total statement coverage is 59.4% (the generated protobuf code grew). Coverage of the Phase 5 packages across their tests (`-coverpkg`): ipam 87.9%, scheduler 81.9%, vpn 81.8%, sessions 78.4%, provisioning 75.5%. Per package: nodes 86.7%, nodegw 79.0%, api 85.0%, config 91.6%. |
| Flakiness | vpn, provisioning, nodegw, api, nodes, ipam, scheduler, worker, config, migrations, devices, subscriptions with `-race -count=3`; the race-sensitive vpn tests `-count=10`; the stream tests `-count=10` | **pass** in all repetitions |
| Mutation checks | Each regression test for a fixed defect was run with its fix reverted | **fail without the fix**, pass with it: key rotation during connect, savepoint lock release, the handshake/revocation race, superseded activation, the superseded snapshot, the full-node reconnect |
| Migrations | `TestMigrationsUpDownUpAndSchemaChecker`, `TestCommandsAgainstDatabase` | **pass** (up, down, up) |
| OpenAPI | `openapi-spec-validator`; `TestOpenAPICoversRoutes`; `docs/api` copy identical | **pass**: 90 operations (77 + 13) match the router |
| Route permissions | `TestAdminRoutesDeclarePermissions` | **pass**: 53 admin routes declared |
| Prometheus, Compose, workflows | `promtool check rules` (Prometheus v3.16.0); `make compose-config`; `actionlint` v1.7.12 | **pass**: 20 rules |
| Stack startup | `docker compose up -d --build --wait` from empty volumes, built from the unmodified Dockerfile | **pass**: postgres, valkey, mailpit, api, worker, nodegw and nginx healthy. The image is about 148 MB and runs as `nonroot:nonroot`. |
| E2E | `make e2e` with a CLI-created superadmin | **pass**, 10/10, including `TestVPNConnectThroughAgent`: engine report (an invalid one refused) → stream → pool → connect → `active` with configuration (no `PrivateKey`) → handshake session → disconnect → `revoked` and removed from the Agent |
| Audit chain | `admin audit-verify` after e2e | **pass**: "audit log intact: 50 entries verified" |
| Jobs and state after e2e | `jobs`, `vpn_peers`, `agent_commands`, `vpn_sessions` | No dead or failed jobs. One provision, one revoke and two reconcile jobs succeeded; the reconciles were skipped because the node had gone offline, as designed. `ensure_peer` and `revoke_peer` commands completed; the session ended `peer_revoked`. |
| Log hygiene | All container logs scanned for the test password, `rvn_enrol_`, `PRIVATE KEY`, `PrivateKey`, and a query-string probe | **pass**: 0 occurrences; 0 ERROR lines in api, worker and nodegw; 0 responses with status 5xx |
| Secrets | `make gitleaks` (v8.30.1), full history | **pass**, no leaks |
| Image CVEs | Trivy 0.76.2 | **not run.** The vulnerability database could not be downloaded from this environment (every registry mirror refused). The CI `docker` workflow runs Trivy. |

### Defects found and fixed during verification

Found by close reading, an independent review pass and the tests. Each has
a regression test unless noted.

- **Revocation and keys**
  - A **key rotated while connect waited** for the device lock could still
    be provisioned: the combined device+key query re-read only the locked
    device row. The key is now read in a separate statement.
  - **Revocation fan-out compared the app clock with the database clock**
    (`requested_at` against `created_at`). With skew, a peer created just
    before a suspension could be missed. `requested_at` now comes from the
    database.
  - A **stale `Reconcile` snapshot** could re-add a peer revoked while it was
    in flight, or remove a peer created meanwhile. A follow-up
    reconciliation is now queued when the snapshot was superseded. The same
    applies to an `EnsurePeer` superseded by a revocation.
- **Capacity**
  - A device **already on a full node was refused** (503) when it called
    connect again: its own slot counted against it.
- **Deadlocks and races**
  - `scheduler.Lock` **kept the lock on a node it rejected**, allowing
    deadlocks between connects trying nodes in opposite orders. Locks are
    now taken in savepoints.
  - **Lock-order deadlocks** between reconciliation and revocation fan-out
    (peer order), and between handshake processing and connect (peer
    versus device). Peers are now locked in ID order, and device activity
    is updated in its own transaction.
  - A **handshake racing a revocation** could open a session for the
    revoked peer. Peers are now locked `FOR SHARE`.
- **Gateway and mailbox**
  - **A stale gateway kept claiming commands** after the Agent moved to
    another gateway, and two racing opens could leave a node looking
    offline. Claims now require the stream marker; refresh closes
    superseded streams; open writes the marker first.
  - **One Agent with a full send queue stalled delivery to every node.**
    Dispatch is now non-blocking. Not separately tested.
  - **Debounced reconciliations used the host clock**, so one could be lost
    to deduplication. They now use the database clock, and the mailbox
    waits on a local monotonic deadline.
  - **Reconciling an offline node retried for about 25 minutes**, then
    raised a false dead-job alert. It now finishes, and every stream open
    queues a reconciliation.
- **Validation**
  - **Error truncation at 500 bytes could split a UTF-8 character.** An
    Agent's long error then made its result unstorable, or the failure
    unrecordable. Truncation now keeps whole characters.
  - **Client DNS accepted IPv6 resolvers**, which are unreachable in
    IPv4-only tunnels.
  - An **empty `I` signature** would have rendered `I2 = `.
- **Smaller fixes**
  - A rotated key was revoked with reason `moved`; it is now `key_rotated`.
  - An unused permission alias was removed.
  - A test race was fixed: the stream marker is now written before the
    reconcile on connect is queued.

### Deviations from the plan

- **The Agent's 3x-ui adapter is not in this repository** (agreed scope).
  ADR-0006 lists the behaviours it must implement.
- **`GetPeer`, `ListPeers` and `GetStatistics` are not part of v1.** The
  Core sends full desired sets, and telemetry arrives as events.
- **The planned tables changed.** `vpn_allocations`, `ip_allocations`,
  `provisioning_jobs` and `provisioning_events` became columns on
  `vpn_peers`, durable-queue jobs and `vpn_peer_events`. `vpn_node_engines`
  and `agent_commands` were added.
- **`max_peers` is capped at 20 000** (was 100 000), so a full `Reconcile`
  fits one message.
- **Only the AmneziaWG 1.x/2.x parameters are accepted.** The 3x-ui 3.1
  fields are rejected until a 3.1-capable official client is verified.
  (Changed on 2026-12-12: the Core accepts them, see the ADR-0006
  amendment.)
- **A node needs its IP pool to equal the engine's reported subnet.** This
  was added after the gate showed 3x-ui silently rewriting addresses.
- **Plan tiers are not used for node selection**: nodes have no tier.
- **Byte counters are received but not stored** (usage is Phase 6).

### Not verified / known limitations

See [known-limitations.md](known-limitations.md#provisioning-phase-5).
- **No real AmneziaWG peer has been provisioned by the Core.** The test
  Agents keep peers in memory.
- **Never tested:**
  - the official Amnezia clients;
  - IPv6;
  - several gateway replicas;
  - load;
  - the image CVE scan (CI only).
- **No external security review.**
- **No production readiness claim.**
- **CI** for this change had not run when this was written.

### Next step

1. **Review Phase 5.**
2. **Agent repository.** Implement the 3x-ui adapter against ADR-0006 and
   test it against a real 3x-ui v3.10.0 node:
   - public-key-only peers;
   - address read-back;
   - tombstones;
   - batching.
3. **Phase 6.** Usage ledger, payments, resellers, vouchers,
   notifications.

## Phase 6 report

Scope as agreed:
- **Payments:** a provider **interface only**, with server-side
  confirmation and manual payments. No real provider adapter: none is
  contracted, so one could not be tested. A test double is used in tests
  only.
- **Resellers:** **prepaid wallets**.
- **Usage:** **recorded and enforced**.
- **Delivery:** one PR.

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | **Migrations 00015–00019.** Invoices, invoice lines, payments, verified webhook events and the money ledger; resellers, reseller plans and customers, voucher batches, vouchers and the wallet ledger; usage counters, ledger, daily and per-term totals; notifications; eight permissions. Four append-only ledgers guarded by `ledger_reject_change()`. All reversible. | `migrations/`, [schema-reference.md](../database/schema-reference.md#00015_billing_payments) |
| 2 | **Shared fulfilment.** `subscriptions.Fulfil` grants a term, or extends the current subscription to the same plan; it refuses a plan change. It is used by payments, vouchers and reseller sales. | `internal/subscriptions/fulfil.go`, [subscriptions.md](../modules/subscriptions.md#fulfilment-purchased-terms) |
| 3 | **Billing.** Invoices, integer minor-unit money, the append-only ledger, and two-level reconciliation (invoice and payment). | `internal/billing`, `internal/platform/money`, [billing.md](../modules/billing.md) |
| 4 | **Payments.** The provider interface (refunds carry an idempotency key). Signature-verified, deduplicated webhooks. A `payments.process` job that re-fetches the payment from the provider. Holds for review, approval, refunds, returns of held money, manual payments, checkout expiry. Checkout answers `503 payment_provider_unavailable` while no provider is configured. | `internal/payments`, [payments.md](../modules/payments.md), [ADR-0020](../architecture/architecture-decisions/0020-payment-provider-interface-and-ledgers.md) |
| 5 | **Vouchers.** 128-bit Crockford codes with a check symbol, only hashes stored, single redemption under row locks, one uniform error, per-user and per-IP limits. Batch creation is never stored for Idempotency-Key. | `internal/vouchers`, [vouchers.md](../modules/vouchers.md) |
| 6 | **Resellers.** Prepaid wallets (never negative), wholesale and retail prices per plan, invited customers only, sales and voucher purchases, margin per purchase. The reseller API requires 2FA; no self-administration. | `internal/reseller`, [reseller.md](../modules/reseller.md) |
| 7 | **Usage.** The additive `PeerUsage` event (Agent protocol v1). Reset-safe deltas from epoch and sequence, the append-only ledger, daily and per-term totals. Reaching the limit revokes peers, notifies and audits; connect refuses `bandwidth_limit_reached` until the next term. | `internal/usage`, `internal/app/nodegw`, `internal/vpn`, [usage.md](../modules/usage.md), [ADR-0021](../architecture/architecture-decisions/0021-reset-safe-usage-accounting.md) |
| 8 | **Notifications.** Recorded in the business transaction and delivered by `notifications.send` (e-mail; push is an interface). Eight templates, including receipts, refunds, vouchers, the limit reached, expiry reminders (7 days and 1 day) and security notices (password, 2FA). | `internal/notifications`, [notifications.md](../modules/notifications.md) |
| 9 | **46 REST operations** (90 → 136): 10 customer, 1 webhook, 9 reseller, 26 admin. OpenAPI regenerated; four new error codes. | `internal/app/api/v1`, [endpoint-reference.md](../api/endpoint-reference.md#phase-6--payments-vouchers-resellers-usage-notifications) |
| 10 | **Worker.** `payments.process` and `notifications.send` handlers; the `payments_expire` and `subscription_reminders` tasks. | `internal/app/worker` |
| 11 | **Alerts.** Six new: payments held for review, invalid webhook signatures, webhook errors, notification delivery failures, voucher guessing, rejected usage samples. | `configs/prometheus/alerts.yml`, [monitoring.md](../operations/monitoring.md) |
| 12 | **Expected refusals logged as warnings.** `no_server_available` and `payment_provider_unavailable` are deliberate 503s, not faults; they still count as 5xx in the metrics. | `internal/platform/httpx` |
| 13 | **Tests.** Package, concurrency and database tests; the HTTP flow `TestBusinessHTTPFlow`; e2e `TestPaymentsVouchersResellersAndNotifications`. | see below |
| 14 | **Docs.** ADR-0020 and ADR-0021; six module docs written from scratch; subscriptions, devices, provisioning and RBAC updated; schema reference, ER diagram and migration log (including the missing 00013/00014 rows); API reference, conventions and error codes; protocol docs; data flow; monitoring; threat model (T38–T41, A12–A15); security testing; known limitations; requirements; milestones; READMEs. | `docs/` |

### Verification results (executed 2026-11-27, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting | `make fmt-check` | **pass**. Earlier unformatted files (import order) were fixed. |
| Modules | `make tidy-check` | **pass**; no new dependencies |
| Vet | `make vet` (incl. `-tags e2e`) | **pass** |
| Static analysis | `make staticcheck`; staticcheck v0.8.2 `-tags e2e ./tests/...` | **pass** |
| Lint | `make golangci-lint` | **pass**, 0 issues. Two `gosec` G115 findings (`money.Format`) and one `exhaustive` finding were fixed in the code, not suppressed. |
| Dependency CVEs | `make vuln` | **pass**: "No vulnerabilities found." |
| Protocol | `make proto-check` (buf lint, **breaking check against `origin/main`**, regenerate and diff) | **pass**: `PeerUsage` is additive |
| Tests | `go test -race -count=1 -coverpkg=./... ./...` against PostgreSQL + Valkey | **pass**: 322 top-level tests (plus 92 subtests) passed, 0 failed, **0 skipped**. Total statement coverage is 77.8% with `-coverpkg=./...`. New packages: money 100%, usage 81.8%, vouchers 81.7%, notifications 79.9%, reseller 76.3%, payments 74.8%, billing 71.4%. |
| Flakiness | payments, reseller, vouchers, notifications, billing, subscriptions, vpn, api, worker, nodegw, auth and migrations with `-race -count=3`; the usage tests (including the lock-order scenarios) and the reseller concurrency tests with `-race -count=10` | **pass** |
| Mutation checks | Fixes and key guards reverted one at a time | **every one fails without its fix or guard, and passes with it.** Reseller deadlock: 49 deadlocks. Usage/connect lock order: deadlocks. Concurrent first reports: counted 250 instead of 150. Saturation: `bigint out of range`. Term clamp: CHECK violation. Voucher row lock and conditional update: 4 winners instead of 1. Wallet row lock: lost updates. Payment row lock and the already-processed check: double settlement caught. The three usage lock-order scenarios (`TestUsageLockOrderAgainstOtherTransactions`) each hit `deadlock detected` before the final fix. |
| Migrations | `TestMigrationsUpDownUpAndSchemaChecker`, `TestBusinessLedgersAreAppendOnly`, `make migrate-validate` | **pass** (up, down, up; the triggers reject UPDATE, DELETE and TRUNCATE on all four ledgers) |
| OpenAPI | `openapi-spec-validator` 0.9.0; `TestOpenAPICoversRoutes`; `TestOpenAPIErrorCodesMatchCatalogue`; `docs/api` copy identical | **pass**: 136 operations match the router |
| Route permissions | `TestAdminRoutesDeclarePermissions` | **pass**: 79 admin routes declared (53 + 26) |
| Prometheus, Compose, workflows | `promtool check rules` (Prometheus v3.16.0); `make compose-config`; `actionlint` v1.7.12 | **pass**: 26 rules |
| Stack startup | `docker compose up -d --build --wait` from empty volumes, built from the unmodified Dockerfile | **pass**: postgres, valkey, mailpit, api, worker, nodegw and nginx healthy. The image is 149 MB. |
| E2E | `make e2e` with a CLI-created superadmin | **pass**, 11/11. `TestPaymentsVouchersResellersAndNotifications` covers: checkout 503; webhook 404; manual payment with an Idempotency-Key replay; receipt and refund e-mails through Mailpit; voucher redemption (lower case) and a second redemption refused; the reseller 2FA requirement, wallet and invitation accepted through the e-mail link; a sale, then `insufficient_balance`; scope isolation; usage; notifications marked `sent`; payment audit. |
| Audit chain | `admin audit-verify` after e2e | **pass**: "audit log intact: 73 entries verified" |
| Jobs after e2e | `jobs` grouped by kind and status | No dead or failed jobs. Six `notifications.send` jobs succeeded; six `subscriptions.expire` jobs are pending, as expected (future ends). |
| Log hygiene | All container logs scanned for the test password, `rvn_enrol_`, `PRIVATE KEY`, `PrivateKey`, **voucher codes**, and a query-string probe | **pass**: 0 occurrences. **0 ERROR lines** in api, worker and nodegw. One 5xx: the deliberate checkout 503, logged as a warning. |
| Docs links | Relative links and anchors in every Markdown file (a script) | **pass** |
| Secrets | `make gitleaks` (v8.30.1), full history | **pass**, no leaks |
| Image CVEs | Trivy | **not run** locally (the database cannot be downloaded here). The CI `docker` workflow runs it. |

### Defects found and fixed during verification

Found by an independent review pass, close reading and the tests. Each has
a regression test.

- **Deadlocks**
  - **Admin wallet actions against the reseller's own purchases.** Credit,
    adjust, rename and suspend locked the reseller's user row, then the
    reseller row. Purchases locked the reseller row, then the user row
    (through foreign-key checks). Without the fix, the regression test (25
    rounds of concurrent credits, purchases, sales and renames) hit 49
    deadlocks. Purchases now lock the user first.
  - **Usage reports against connect and administrative actions.** A
    report locked the device, then the subscription (through foreign-key
    checks), while connect locks the subscription, then the device. A
    report now locks the user, then the subscription, before the ledger
    insert.
- **Money**
  - **Payments held for review could be stuck.** They could be neither
    approved nor refunded, for example after a second payment for a paid
    invoice or a currency mismatch. They can now be **returned** in full
    (`returned`), without touching the ledger.
  - **Invalid provider data** (an amount out of range, a malformed
    currency) failed every retry on a CHECK constraint. It is now rejected
    permanently, with nothing recorded.
  - **Provider refunds had no idempotency key**, so a retry after a failed
    commit could refund twice. The key is now part of the interface.
  - **Checkout writes used the request context.** A client disconnect
    could prevent storing the provider reference. They are no longer
    cancelled with the request.
  - **`billing.Reconcile` did not compare the ledger with payments.** It
    now does.
- **Usage**
  - **Overflow.** Maximum counters overflowed `bigint` and failed the
    node's whole report. Counters are now bounded at 2⁶²−1, and totals
    saturate.
  - **Two concurrent first reports** for a peer could both count in full.
    The first sample is now inserted first.
  - **A subscription starting after the report's snapshot** gave a
    negative term index and failed the report. The index is now clamped.
- **Vouchers**
  - **An administrator could redeem their own batch**, bypassing the rule
    against self-grants. This is now refused.
  - **An inactive account learned whether a code was valid.** The account
    is now checked first.
- **Notifications**
  - **Reminders starved:** more than 1 000 subscriptions in the window hid
    the later ones. Reminders are now paged by keyset.
- **Logging**
  - **Deliberate 503s were logged at ERROR** as "server error". They are
    now warnings.
- **Found by a second independent review of these fixes**
  - **The usage lock order was still incomplete.** The inserts'
    foreign-key checks locked the peer row before the user, subscription
    and device. A report deadlocked with Disconnect (device, then peer),
    administrative revocation (user, then peer) and Connect (subscription,
    device, peer): all three reproduced. The report now locks user,
    subscription, device and peer explicitly, in that order, before
    writing.
  - **Daily totals** were upserted in each node's peer order. They are
    now sorted, so two nodes' reports cannot lock them in opposite orders.
  - **Provider data was validated for every state.** A failed payment
    reported without an amount was dead-lettered. Validation now applies
    to successes only.
  - **`?status=returned` was missing** from the admin payment filter.

### Deviations from the plan

- **No payment provider adapter** (agreed). The milestone's "provider
  adapter" is the interface, the confirmation path and a test double.
  ADR-0020 says what a real adapter needs.
- **The planned tables changed.**
  - `usage_snapshots` became `usage_counters` plus the daily and per-term
    totals.
  - `reseller_wallets` folded into `resellers`.
  - `voucher_redemptions` folded into `vouchers`.
  - `invoice_lines`, `payment_events`, `reseller_plans` and
    `reseller_customers` were added.
- **There is no CollectUsage job.** Agents push `PeerUsage` on the stream.
- **One voucher error code.** The planned `voucher_already_redeemed` code
  was dropped for `invalid_voucher`, which never reveals why a code is
  unusable.
- **Commission is a recorded margin** (suggested retail minus wholesale).
  It is not a payout system.
- **Not built:** `/api/v1/vpn/statistics` and fleet-wide usage reports.

### Not verified / known limitations

See [known-limitations.md](known-limitations.md#business-phase-6).
- **No real payment provider has been exercised**, only the test double.
- **No real Agent sends `PeerUsage` yet.** Accounting was exercised through
  the gateway stream test, the database tests and the e2e path, not with
  real engine counters.
- **Never tested:**
  - load;
  - real SMTP relays (Mailpit only);
  - the image CVE scan (CI only).
- **Observed during verification, not changed here.** `make
  migrate-validate` ignores a `POSTGRES_HOST_PORT` exported in the shell,
  because it sources `.env` afterwards. With the defaults it passes.
- **Production readiness is not claimed.**

## Phase 7 report

Scope as agreed:
- **What was done:** everything that can be tested in this environment:
  - least-privilege database roles;
  - k6 load tests run with thresholds;
  - a backup, restore and DR drill, run and timed;
  - dashboards;
  - a release workflow;
  - Actions pinned to SHAs;
  - data retention;
  - a Valkey ACL;
  - verified PostgreSQL TLS;
  - an internal security review;
  - an HA design.
- **Not done:** an external penetration test and load at production scale.
  Both are documented.
- **Deploy:** build, scan, sign and push the image on a release tag.
  Deploying stays a documented manual step.
- **Load:** the proposed thresholds, recorded as evidence from this sandbox
  only.
- **Retention:** prune jobs. The usage ledger is kept 400 days (its daily and
  per-term totals forever), sent notifications 90 days, processed webhook
  events 30 days. The audit log and the money ledgers are never pruned.

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | **Least-privilege database roles.** Migration 00020: the NOLOGIN group `routevpn_app` gets row access only, and only SELECT/INSERT on the six append-only tables. There is no DDL, TRUNCATE, TRIGGER or temporary tables, and no CONNECT for PUBLIC. `migrate up` provisions the login role with a client-computed SCRAM verifier and refuses privileged or foreign roles. Production refuses services connected as a privileged role. The whole integration suite runs as the application role. | `migrations/00020_app_role.sql`, `internal/platform/database/approle.go`, `cmd/migrate`, [ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md) |
| 2 | **Data retention.** Migration 00021: indexes, plus a guarded SECURITY DEFINER `prune_usage_ledger` (90-day floor, a trigger and a session flag). The hourly `data_retention` task works in batches, and `routevpn_retention_deleted_total{table}` counts the deletions. | `migrations/00021_retention.sql`, `internal/retention`, [ADR-0023](../architecture/architecture-decisions/0023-data-retention.md) |
| 3 | **Audit chain verification.** The chain is verified in batches of 5 000 by a daily `audit_chain_verify` task. Three gauges and two alerts (`RouteVPNAuditChainBroken`, `RouteVPNAuditChainNotVerified`). | `internal/audit`, `configs/prometheus/alerts.yml` |
| 4 | **Transport and Valkey hardening.** Production requires `sslmode=verify-full`/`verify-ca` unless the single-host waiver is set. Valkey uses an ACL file (the password is not on the command line), and `-@dangerous` blocks commands such as FLUSHALL. | `internal/platform/config`, `compose.yaml` |
| 5 | **Dashboards.** Four provisioned Grafana dashboards (overview, jobs, fleet, business) with 49 queries. `TestDashboardQueries` runs every query against the live Prometheus. | `configs/grafana`, `tests/e2e/dashboards_test.go` |
| 6 | **Load tests.** A Go harness (customers through the real sign-up flow; Agents speaking the gRPC protocol), k6 scenarios with the agreed thresholds, and a runner. Guarded against use on production. | `tests/load`, [load-testing.md](../testing/load-testing.md) |
| 7 | **Backup, restore and DR.** A snapshot-consistent backup (optional age encryption, row counts). A restore into a scratch database, with count checks, an atomic swap, a trap on failure, migrate and audit verification. Drilled and timed. | `scripts/backup.sh`, `scripts/restore.sh`, [backup-restore.md](../operations/backup-restore.md), [disaster-recovery.md](../operations/disaster-recovery.md) |
| 8 | **Release supply chain.** On a `vX.Y.Z` tag on main: build, non-root check, Trivy gate, SPDX SBOM, push to GHCR and Sigstore-signed provenance and SBOM attestations, on a dedicated runner. Every Action is pinned to a commit SHA, and the tool images by digest. A weekly OWASP ZAP API scan. | `.github/workflows/release.yml`, `dast.yml`, [ADR-0024](../architecture/architecture-decisions/0024-release-supply-chain.md) |
| 9 | **HA design and incident response.** Per-component failover, failure modes and prerequisites (not deployed). A first-hour incident runbook. | [high-availability.md](../architecture/high-availability.md), [incident-response.md](../operations/incident-response.md) |
| 10 | **Internal security review and fixes.** Two white-box reviews. The critical, high and medium findings were fixed with regression tests, notably a SECURITY DEFINER hijack to superuser, second-factor brute force, a lockout race, MFA enrolment rules, release runner isolation and webhook redelivery after pruning. | [security-testing.md](../testing/security-testing.md#internal-review-phase-7) |
| 11 | **Docs.** Three ADRs (0022–0024); HA and incident response; configuration, deployment, backup, DR and monitoring; schema reference and migration log; threat model; security checklist; known limitations; milestones; READMEs. | `docs/` |

### Verification results (executed 2026-11-27, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting, modules, vet | `make fmt-check tidy-check vet` (vet incl. `-tags e2e`) | **pass**. Three unformatted files from the review fixes were found, then formatted. |
| Static analysis | `make staticcheck`; staticcheck v0.8.2 `-tags e2e ./tests/...` | **pass** |
| Lint | `make golangci-lint` (v2.15.0) | **pass**, 0 issues, after fixing 10 in the new load harness and test helper |
| Dependency CVEs | `make vuln` | **pass**: "No vulnerabilities found." |
| Protocol | `make proto-check` (breaking check against `origin/main`) | **pass**; no protocol change |
| Tests | `go test -race -count=1 -coverpkg=./... ./...` against PostgreSQL + Valkey, **as the application role** | **pass**: 336 top-level tests (plus 95 subtests) passed, 0 failed, **0 skipped**. Statement coverage is 76.2% overall, 78.2% without the load harness (a tool with no tests). Packages: audit 86.7%, database 85.3%, retention 83.3%, admin 81.9%, migrate 79.6%, auth 79.3%, payments 77.5%. |
| Flakiness | auth, admin, migrations, payments, database, migrate, audit and api with `-race -count=3`; the new concurrency and hijack tests with `-race -count=10` | **pass** |
| Mutation checks | Each fix reverted on its own | **Every one fails without its fix.** Original prune function: "hijacked: running as routevpn". TEMPORARY grant restored: two tests fail. Login check-then-count: 40 of 40 passwords checked. No per-account MFA limit: 30 of 30 codes checked. Each check removed: enrolment while pending, enable without the password, the reset dropping MFA, staff roles without 2FA, the membership predicate (3 roles missed), the foreign-role check, and the payment job key ("idempotency key reused with a different payload"). |
| Migrations | `TestMigrationsUpDownUpAndSchemaChecker`, `TestAppRolePrivileges`, `TestPruneUsageLedgerCannotBeHijacked`, `make migrate-validate` | **pass** |
| OpenAPI | `TestOpenAPICoversRoutes`, `TestOpenAPIErrorCodesMatchCatalogue`; `docs/api` copy identical | **pass** (136 operations; no new error code) |
| Prometheus, Compose, workflows, scripts | `promtool check rules` (v3.16.0); `make compose-config`; `actionlint` v1.7.12; shellcheck v0.11.0 on the four scripts | **pass**: 28 rules. shellcheck reports only SC2016, for the variables that deliberately expand inside the container. |
| Secrets | `make gitleaks` (v8.30.1), full history | **pass**, after allowlisting the config tests' fake password (see the defects) |
| Stack startup | `docker compose --profile observability up -d --build --wait` from empty volumes, from the unmodified Dockerfile | **pass** in 35 s; every service healthy; the image is 149 MB |
| E2E | `make e2e` with a CLI-created superadmin, Prometheus and Grafana | **pass**, 12/12. Covers enrolment refused without the password, and `TestDashboardQueries`: 4 dashboards, 49 queries, all valid. Those that must have data had it, and Grafana provisioned all four dashboards. |
| Audit chain | `admin audit-verify` after e2e | **pass**: "audit log intact: 73 entries verified" |
| Log hygiene | All container logs scanned for the admin password, the test password, `rvn_enrol_`, `PRIVATE KEY`, `PrivateKey` and `?token=`; plus a query-string probe (`?token=…&password=…`) | **pass**: 0 occurrences. **0 ERROR lines.** One 5xx, the deliberate checkout 503, logged as a warning. The service connections used `routevpn_app_user` (26) only. |
| Load test | `tests/load/run.sh` on the same fresh stack | **every threshold passed**: 10 232 requests, 0 failed; reads p95 3.0 ms; writes p95 230 ms; auth p95 94 ms; connect storm 200/200, activation p95 2.3 s; pool peak 10 %; 0 5xx; usage accounting exact ([load-testing.md](../testing/load-testing.md#results-2026-11-27-phase-7)) |
| DR drill | `scripts/backup.sh` and `scripts/restore.sh`, scripted: backups, a failed restore, a same-cluster restore, host loss | **pass**, after fixing a bug the drill found. Failure before the swap left the database unchanged and restarted the services. Same-cluster restore 23 s; host loss 31 s to healthy. Fingerprints identical, and a customer could sign in ([backup-restore.md](../operations/backup-restore.md#testing)). |
| Upgrade note SQL | The staff-without-2FA query, on live data and with one admin's TOTP removed in a rolled-back transaction | **pass**: empty, then that admin |
| Docs links | Relative links and anchors in every Markdown file | **pass** |
| Image CVEs | Trivy | **not run** locally (no vulnerability database here); CI runs it |

### Defects found and fixed during verification

Found by two independent review passes (one of the API and auth layer, one
of the Phase 7 changes), by close reading and by the tests. Each was
reproduced first. Each has a regression test, and each test fails with its
fix reverted (mutation check).

- **SECURITY DEFINER hijack (critical).** `prune_usage_ledger` used
  `search_path = pg_catalog, public`. PostgreSQL then searches the caller's
  temporary schema first. The application role (which had TEMPORARY) could
  shadow `usage_ledger` with a temporary table and a trigger, and become
  superuser by calling the function. Reproduced against the original
  function: "hijacked: running as routevpn".
  - **Fix:** the table is schema-qualified, `pg_temp` is listed last, and
    TEMPORARY is no longer granted to the application role.
  - **Tests:** `TestPruneUsageLedgerCannotBeHijacked`, which grants
    TEMPORARY on purpose, and `TestAppRolePrivileges`.
- **Second-factor brute force.** With a known password, every login gave a
  fresh challenge of 5 guesses; only a per-IP limit applied.
  - **Fix:** `auth.mfa_failures.user`, 10 per hour per account.
  - **Tests:** `TestMFAGuessesAreCappedPerAccount`,
    `TestConcurrentMFAGuessesAreCapped` (30 concurrent guesses: exactly 10
    checked).
- **Login lockout race.** The per-account counter was checked before the
  password and incremented after it.
  - **Fix:** the attempt is reserved atomically before the check.
  - **Test:** `TestConcurrentLoginFailuresAreCapped`: 40 concurrent wrong
    passwords, 5 checked; 40 checked before the fix.
- **MFA enrolment.** It needed only a session, and was allowed on
  unverified accounts (pre-registration lockout of the address's owner).
  Staff roles could sit on password-only accounts.
  - **Fix:** enabling requires the password; enrolment requires a verified
    address; a reset of a never-verified account drops its second factor;
    roles with permissions require 2FA.
  - **Tests:** `TestMFAEnrolmentNeedsVerifiedEmailAndPassword`,
    `TestPasswordResetDropsSecondFactorOfUnverifiedAccount`,
    `TestAssignRolesGuards`, the HTTP and e2e flows.
- **Webhook redelivery after pruning.** Payment jobs were keyed on the
  provider's event ID. Once retention pruned the processed event, its job
  (kept 30 days) collided with the redelivery's job: `idempotency key
  reused with a different payload`, so every retry got a 500.
  - **Fix:** jobs are keyed on the event row.
  - **Test:** `TestCheckoutWebhookAndFulfilment`.
- **Role checks.** The production check missed replication, server-file
  roles, `pg_*_all_data` and privileges reached through membership.
  Provisioning could take over any existing role.
  - **Fix:** one predicate for both checks; existing roles that own objects
    or belong to other roles are refused.
  - **Test:** `TestEnsureAppLogin` (7 cases).
- **Default privileges cover only the migrating role.**
  - **Fix:** `migrate up` fails when a table lacks grants.
  - **Test:** `TestUpProvisionsTheApplicationRole`.
- **Release workflow.**
  - **Shared runners.** It ran on the pull-request runner pool and Docker
    daemon. Now `RELEASE_RUNS_ON` (default GitHub-hosted), and the push
    checks the scanned image ID.
  - **Missing credentials.** The attest actions could not see the
    job-local registry login. `DOCKER_CONFIG` is now exported to all later
    steps.
  - **Private repositories.** A redundant `git fetch` would fail on a
    private repository; removed.
  - **Mutable image tags.** Tool images were mutable tags; they are now
    pinned by digest.
- **restore.sh.**
  - **Services left down.** An early failure left the services stopped;
    a trap now restarts them.
  - **Stop failures.** A failed stop was hidden; it is now checked.
  - **Non-atomic swap.** The two renames were separate statements. Now
    connections are blocked, then both renames run in one transaction.
- **backup.sh.**
  - **Permissions.** The directory was created before the umask; the
    order is fixed.
  - **Partial files.** A failure left them behind; they are now removed.
  - **Concurrent runs.** They shared a counts file; it is now per run.
- **Smaller fixes.**
  - **Audit alert.** A restarted worker cleared it; it now has
    `keep_firing_for`.
  - **Non-ASCII passwords.** They are now refused for the application role,
    whose verifier is computed without SASLprep.
  - **Load tooling.** It now has a production guard, a private output
    directory and a read-only binary, and status polls have their own
    threshold.
- **Backup name collision (found by the DR drill).** Two backups started
  in the same second (plain, then encrypted) shared a name: the second
  overwrote the first's metadata. The new failure cleanup would also have
  deleted the other run's file.
  - **Fix:** names are reserved atomically (noclobber), the second run
    refuses, and cleanup removes only the files a run created.
  - **Test:** 4 concurrent trials, one run winning each time, with intact,
    matching files.
- **Found by the verification runs.**
  - **Lint.** `golangci-lint` reported 10 issues in the new load harness
    and test helper (unchecked closes, requests without a context,
    gosec). They were fixed, or annotated with the reason where they are
    test fixtures.
  - **gitleaks.** It flagged the config tests' fake password
    (`0123456789abcdef0123`) in a pushed commit. That exact value is
    allowlisted in that one file, with a comment.
  - **Dashboard check.** It failed on a freshly started stack: series need
    a few scrapes. It now waits up to 3 minutes for queries that must have
    data.
  - **5xx-ratio panel.** It showed "No data" instead of 0 when there were
    no 5xx responses; its numerator is now `… or vector(0)`.

### Deviations from the plan

- **"Deploy workflow" became a release workflow** (agreed). It builds,
  scans, signs and pushes; deploying stays manual, because there is no
  target environment to automate against.
- **HA is a design, not a deployment.** It covers failover per component,
  failure modes and prerequisites. Nothing here runs more than one replica
  of a stateful component.
- **The security review is internal.** It was a white-box review by
  independent passes, with every finding reproduced. It is no substitute
  for an external penetration test, which is not done.
- **Staff onboarding changed.** A role with permissions now needs the
  account's 2FA first, so new staff are invited, enrol, and then get their
  roles.
- **`POST /profile/2fa/enable` now requires `password`.** This is a
  breaking change for API clients. The OpenAPI document and the reference
  are updated.
- **Not built:** PITR (WAL archiving), Sentinel, and a second gateway or
  API replica in compose.

### Not verified / known limitations

See [known-limitations.md](known-limitations.md#operations).
- **The new workflows have not run.** `release.yml` and `dast.yml` need a
  tag push and the ZAP image, which cannot be pulled here.
  - Both pass actionlint.
  - The release workflow's attestations, push and GitHub-hosted runner are
    unexercised.
- **No external penetration test**, and no CIS container benchmark.
- **Load results come from one shared 4-CPU host:** 200 customers, 4
  nodes, 3 minutes. They are not capacity claims, and there were no soak
  tests.
- **DR drill limits.** It covered a small database on one host. PITR is not
  set up, so the RPO is the backup interval.
- **PostgreSQL TLS was checked by hand,** with verify-full against a
  TLS-only server, a missing CA, and `require` refused. Hostname-mismatch
  rejection was not meaningfully tested.
- **Accepted findings:**
  - reseller invitations reveal registered addresses;
  - the default `HTTP_TRUSTED_PROXIES` is broad;
  - the per-account lockout can be abused to deny sign-in;
  - someone who registers an address they don't own still knows the
    password, if the owner clicks the verification link.
- **Production readiness is not claimed.**

## Phase 8 report

Scope as agreed:
- **Ops: PITR and HA.**
  - Point-in-time recovery with a drill. pgBackRest was the first choice
    but could not be installed here (package mirrors refused by the
    network proxy), so the agreed fallback is PostgreSQL's own tools.
  - Two replicas of the API, the gateway and the worker behind the edge,
    with failover tests.
  - Valkey Sentinel.
  - A PostgreSQL standby with a scripted, manual promotion and a failover
    drill.
- **IPv6 and node capability.**
  - Dual-stack tunnel addresses.
  - Several engines (inbounds) per node, as an additive protocol v1
    change: old Agents are engine `default`.
  - Nodes list the plan tiers they serve (default `standard`).
  - Checked against two real 3x-ui inbounds first.

### Delivered

| # | Deliverable | Location |
|---|---|---|
| 1 | **Engine gate.** 3x-ui v3.10.0 with IPv6 dual-stack peers and two AmneziaWG inbounds on one instance, run in containers with a real data path. 12 findings bind the design: IPv4 mandatory, silent address replacement, unreserved server addresses, per-instance Xray restarts and more. | [ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md) |
| 2 | **Protocol (additive v1).** `Peer.engine_id`, `HeartbeatRequest.engines` (behind the `engines.v1` capability), `EngineInfo.engine_id` and `ipv6_subnet`. `buf breaking` passes against `main`. | `api/proto/routevpn/agent/v1/agent.proto`, [agent-protocol.md](../grpc/agent-protocol.md) |
| 3 | **Engines, IPv6 and tiers.** Migration 00023: engines keyed by node and id (withdrawn, not deleted); pools per engine and family (IPv6 in `fd00::/8`, /64–/120, no overlap within a node); dual-stack peers with IPv6 quarantine; `vpn_nodes.tiers`. The scheduler places on (node, engine) with node-wide and pool capacity, tiers, and sticky engines. Client configurations get both addresses. New admin pool endpoints. | `migrations/00023_engines_ipv6_tiers.sql`, `internal/{ipam,scheduler,nodes,vpn,provisioning}`, [ipam.md](../modules/ipam.md), [scheduler.md](../modules/scheduler.md) |
| 4 | **Point-in-time recovery.** WAL archiving (zstd, atomic, never overwrites). Full and incremental base backups verified with `pg_verifybackup`. A restore to a time or to the end of the archive with `pg_combinebackup`. Pruning. A backup catalogue (migration 00022, read-only for the application role). Archiver and backup metrics, and three alerts with promtool tests. | `configs/postgres`, `scripts/pitr-*.sh`, `internal/backups`, [ADR-0026](../architecture/architecture-decisions/0026-native-postgresql-pitr.md), [backup-restore.md](../operations/backup-restore.md#point-in-time-recovery) |
| 5 | **HA overlay.** A PostgreSQL standby (dedicated replication role, archive fallback); a multi-host `DATABASE_URL` with `target_session_attrs=read-write`; failover with fencing and standby rebuild scripts; refusal of an empty node next to a running one. Valkey replica and three Sentinels, with separate least-privilege users. Two replicas each of api, worker and nodegw. Nginx re-resolving and retrying safely; an nginx stream balancer for the gateway with the PROXY protocol. Prometheus discovers replicas by DNS. | `compose.ha.yaml`, `configs/{postgres,valkey,nginx}`, `scripts/ha-*.sh`, `scripts/lib/postgres.sh`, [ADR-0027](../architecture/architecture-decisions/0027-ha-compose-topology.md), [high-availability.md](../operations/high-availability.md) |
| 6 | **Application changes for HA.** Valkey Sentinel client support (`VALKEY_SENTINEL_*`). PROXY protocol on the gateway (`NODEGW_PROXY_PROTOCOL_FROM`: required from the balancer, refused from everyone else). `503 service_unavailable` with `Retry-After` when the database cannot be reached (was 500). `RouteVPNTargetsMissing` for a service with no running replica. | `internal/platform/{config,cache,database}`, `internal/app/nodegw`, `internal/app/api/v1/errors.go`, `configs/prometheus` |
| 7 | **Drills.** Every failover scenario under load on one host, with acknowledged writes counted against the audit log. | [high-availability.md](../operations/high-availability.md#drill-results), [backup-restore.md](../operations/backup-restore.md#testing) |
| 8 | **Docs.** Three ADRs (0025–0027); the HA runbook; PITR, DR, deployment and configuration; monitoring; module, protocol, schema and endpoint references; the threat model (T42–T45); known limitations; milestones; READMEs. | `docs/` |

### Drill results (2026-11-28, one Docker host)

| Drill | Result |
|---|---|
| PITR to a time (full + incremental chain) | 28 s; the markers before the target present and the one after it absent; timeline 2; archiving continued |
| PITR `--latest` inside the HA topology | 35 s; 60/60 writes made after the base backup kept; standby rebuilt |
| PostgreSQL primary killed under load | Promotion 3.2 s; 0 of 258 (and, with the final code, 0 of 256) acknowledged writes lost; `503` while waiting; a second failover then refused the fenced, unrebuilt node |
| Planned switchover | Promotion 3.4–3.6 s; writes failed for 1.5 s; 0 of 174 lost |
| Valkey primary killed under load | Failover 6.4–7.0 s after the kill; 480/480 requests succeeded |
| API replica killed under load | 640/640 requests succeeded |
| Gateway replica killed (3 of 6 Agent streams) | Reopened on the other replica within 0.4 s |
| Worker killed while holding running jobs | Re-run by the other worker after the lease (92–94 s); all delivered |
| A node's data volume deleted | Refused to start as an empty primary; rebuilt in 4 s |
| e2e suite on the HA topology | 13/13 passed |

### Verification results (executed 2026-11-28, all observed)

| Check | Command | Result |
|---|---|---|
| Formatting, modules, vet | `make fmt-check tidy-check vet` (vet incl. `-tags e2e`) | **pass** |
| Static analysis | `make staticcheck`; staticcheck v0.8.2 `-tags e2e ./tests/...` | **pass** |
| Lint | `make golangci-lint` (v2.15.0) | **pass**, 0 issues |
| Dependency CVEs | `make vuln` | **pass**: "No vulnerabilities found." (new dependency: `github.com/pires/go-proxyproto` v0.16.0) |
| Protocol | `make proto-check` (buf lint, breaking check against `origin/main`) | **pass**: additive only |
| Tests | `go test -race -count=1 -coverpkg=./... ./...` against PostgreSQL + Valkey, as the application role | **pass**: 350 top-level tests (plus 95 subtests) passed, 0 failed, **0 skipped**. Statement coverage 76.4%. ipam 89.5%, nodes 86.3%, scheduler 85.6% (with the vpn and api tests), cache 84.6%, backups 83.7%, database 81.9%, nodegw 79.1%, vpn 77.0%. |
| Flakiness | ipam, scheduler, nodes, nodegw, cache, database, backups, and the new vpn/api tests, `-race -count=5` | **pass** |
| Mutation checks | each new check or fix reverted on its own | **every one fails without it**: tiers; IPv6 mismatch; engine capability; withdrawn engines; node-wide capacity; IPv6 allocation; engine id in commands; PROXY header required/refused; 503 mapping (connect error, 57P03); quarantine across pools (IPv4 and IPv6) and renumbering (reproduces SQLSTATE 22003); engine-row pruning (by pool and by peer); single-engine reconcile; `RouteVPNTargetsMissing`. The SQL-side filter of withdrawn engines is an optimisation: `Eligible` rejects them too (tested). |
| Migrations | `TestMigrationsUpDownUpAndSchemaChecker`, `TestAppRolePrivileges` (backup_runs read-only for the app role), `make migrate-validate` | **pass** |
| OpenAPI | `TestOpenAPICoversRoutes`, `TestOpenAPIErrorCodesMatchCatalogue`; `docs/api` copy identical | **pass** |
| Prometheus, Compose, workflows, scripts | `make prom-check` (32 rules, promtool unit tests); `make compose-config` (base, observability, production, HA, production + HA); actionlint v1.7.12; shellcheck v0.11.0 on every script | **pass** (shellcheck excludes only SC2016, for variables that expand inside the containers) |
| Secrets | `make gitleaks`, full history | **pass** |
| Links | every relative Markdown link | **pass**, 0 broken |
| Stack startup | single instance and HA overlay, each from empty volumes | **pass**: 24 s and 35 s to healthy |
| E2E | `make e2e` on the single-instance stack and on the HA stack | **pass**, 13/13 on each (Agents through `nodegw-lb` with the PROXY protocol on the HA stack) |
| Load | `tests/load/run.sh` (200 customers, 4 nodes, 3 min), twice | **pass**, 0 failed requests of 10 030 and 10 103. p95: reads 4.9 ms, polls 27.8 / 13.4 ms, writes and connect 416 / 248 ms (threshold 500), auth 124 / 126 ms. The first run followed the stack start directly; the second matches Phase 7 (230 ms). |
| Logs | every container of the stack after e2e and two load runs | 26 399 lines, 0 errors, 0 panics; no password, admin password or private key in them |
| HA and PITR drills | drill scripts against the HA stack | see the drill results above; all repeated with the final code |


### Defects found and fixed

- **During the drills:**
  - **Nginx did not retry on another replica.** A connection to a killed
    API replica timed out, and nginx returned 503 for 5 s. Fixed:
    `proxy_next_upstream error timeout`, and a 2 s connect timeout (also on
    the gateway balancer).
  - **The API answered 500 during a database failover.** Fixed: connection
    failures and SQLSTATE 57P03 now map to 503 with `Retry-After`.
    Unit-tested and mutation-checked.
  - **A promotion took 16.5 s.** It waited for the idle WAL summarizer
    (`summarize_wal=on`). Fixed: `ha-failover.sh` promotes without waiting
    and reloads the configuration once a second, which wakes the
    summarizer: 3.2–3.4 s.
  - **`ha-failover.sh` reported the old timeline**, read from the last
    checkpoint. It now reads it from the current WAL file name, as
    `pitr-restore.sh` does.
  - **`pitr-restore.sh` with HA failed after a successful recovery.** It
    started the stack before rebuilding the fenced node, which cannot follow
    the new timeline and blocked `depends_on`. It now rebuilds first.
  - **`pitr-restore.sh` could miss up to `archive_timeout` of WAL.** It now
    archives the newest WAL before stopping PostgreSQL.
  - **The load harness's Agents never reopened a closed `Connect`
    stream**, and two goroutines sent on one stream concurrently. Fixed:
    one serialised sender, and reconnection with backoff.
- **Alerting gap from DNS discovery.** Found while documenting: a service
  with every replica stopped has no `up` series, so `RouteVPNTargetDown`
  could never fire. Confirmed live on the HA stack, then fixed with
  `RouteVPNTargetsMissing` (promtool-tested, mutation-checked).
- **Valkey through Sentinel.** The client confirms the primary with `ROLE`,
  which `-@dangerous` denied. Found when the HA stack first started; the HA
  ACL allows `ROLE`.
- **Earlier in the phase** (unit and integration tests):
  - a scheduler tie that made engine choice nondeterministic;
  - an IPAM delete that returned a raw foreign-key error;
  - same-second PITR backups colliding;
  - `pg_combinebackup` warning about metadata inside backup directories;
  - a backup metadata file left world-readable.

### Independent review

Two reviews of the Phase 8 diff, each by a separate agent given the code and
no conclusions: one for correctness, one for security. Every finding was
checked against the code; all were real, and all are fixed with a test or a
drill:

| Finding | Severity | Fix | Evidence |
|---|---|---|---|
| IPv6 allocation failed with "result is out of range" for 24 h after an IPv6 pool was renumbered (offsets of the old addresses exceed 64 bits); Connect returned 500 | high | Only addresses inside the current prefix count | `TestQuarantineSpansThePoolsOfANode`; the mutant reproduces SQLSTATE 22003 |
| A failed point-in-time restore could start the stack on an empty data directory while saying nothing changed | high | The swap step puts the old data directory back; the script verifies that before restarting anything, and otherwise leaves the stack stopped | Drill: backup made unreadable; data and audit log unchanged |
| A compromised node could grow the engine table without bound (16 new ids per heartbeat), slowing placement for every node | medium | Withdrawn engines nothing refers to are deleted; placement reads only current engines | `TestHeartbeatEngineSetsAndTiers` (20 floods: 18 rows, not 322); threat T46 |
| The application's Valkey user could publish on Sentinel's hello channel, redirecting the Sentinels to a fake primary and capturing the data tier's credentials | medium | No Pub/Sub channels for the application user | `PUBLISH __sentinel__:hello` refused (NOPERM) on the HA stack |
| A corrupt archived WAL file silently ended recovery | medium | `restore-wal.sh` exits 126 (fatal) | Drill: corrupt, missing and valid files |
| A base backup from the standby failed after being written and was never catalogued | medium | Recorded on the primary; a catalogue failure only warns | Drill: `POSTGRES_SERVICE=postgres-standby` |
| `ha-failover.sh` could promote a fenced node that was never rebuilt, losing everything since the first failover | medium | A fence mark; such a node is refused (`--force` overrides) | Drill: refused with exit 1 |
| Quarantine was per pool: a recreated pool, or a prefix moved to another engine, reused addresses still held on the engine | low | Quarantine per node and address | `TestQuarantineSpansThePoolsOfANode` |
| The replication password was in `postgresql.auto.conf`, so in every base backup and moved-aside directory | low | A mode-600 password file outside the data directory | Checked on a fresh HA stack: 0 occurrences in the data directory |
| PROXY headers were trusted from the whole balancer subnet, including the host's bridge address | low | The balancer gets a fixed address; only that /32 is trusted | Checked on the HA stack |
| `nodegw-lb` could be filled with idle connections | low | 16 384 worker connections, at most 1 024 per address; the published port must be firewalled to the nodes (documented) | Configuration |
| Reconcile sent other engines' peers to an Agent without `engines.v1` (downgraded), which would put them on its only engine | low | They are left out for such an Agent | `TestDualStackEnginesAndTiers` |
| Backups of an abandoned timeline could be chosen by a later restore | low | Backups that finished after the target are moved to `superseded-<ts>` | Drill: restore to a time |

Also accepted from the security review, not changed:
- **`pg_hba.conf` allows replication for any role with REPLICATION**, the
  owner superuser included. The replication role name is configurable, so
  the file does not name it. The owner's password is already needed for
  everything else.
- **Heartbeats are not rate limited per node.** That predates Phase 8; the
  engine table is now bounded (T46).

**The mutation tool had a flaw**, found while checking these fixes: with
several packages it passed them to `go test` as one argument, so the
command failed and the mutant counted as "killed". Two earlier checks were
affected and were redone. The tool now runs `go vet` first and counts a
mutant as killed only when a test fails.


### Deviations from the plan

- **pgBackRest became PostgreSQL's own tools** (ADR-0026). This was agreed
  after pgBackRest proved impossible to install here.
- **Automatic database failover is not implemented.** The agreed scope was
  a standby plus a manual promotion.

### Not verified / known limitations

See [known-limitations.md](known-limitations.md#engines-ipv6-and-tiers-phase-8)
and [known-limitations.md](known-limitations.md#high-availability-phase-8).
- **One host.**
  - Every HA drill ran on one Docker host. Fencing relies on Docker there;
    across hosts it needs STONITH or a cloud API.
  - Network partitions were not tested.
  - One nginx and one `nodegw-lb`.
- **Asynchronous replication.** A crash can lose transactions the standby
  had not received; none were lost in the drills.
- **The WAL archive is not copied off the host** by the scripts, and is
  not encrypted at rest. The 5-minute RPO holds for a host loss only once
  that is done.
- **IPv6:**
  - real IPv6 egress, ICMPv6 and the official clients are not verified;
  - existing peers get no IPv6 back-fill;
  - several engines on one 3x-ui instance share its Xray restarts.
- **The Agent side is not in this repository:** read-back per inbound,
  per-instance batching and several engines are the Agent's work.
- **No external security review.**
- **CI** for this change had not run when this was written.
- **Production readiness is not claimed.**

### Next step

1. **Review Phase 8.**
2. **Agent repository.** Several inbounds, IPv6 read-back and per-instance
   batching, against the findings in ADR-0025.
3. **Off-host archive copying and a multi-host HA trial**, with real
   fencing.
