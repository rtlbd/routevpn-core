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
