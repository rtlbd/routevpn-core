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
| 2. Identity | auth (Argon2id, JWT, rotating refresh), users, RBAC, audit, app-level rate limiting, idempotency-key store | 1 |
| 3. Subscription & device | plans, subscriptions + history, devices + public keys, limits, revocation | 2 |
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
are duplicated across `compose.yaml`, `.github/workflows/ci.yml` and the docs.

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
