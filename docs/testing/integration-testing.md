# Integration Testing

```bash
make test-integration
```

This starts `postgres` and `valkey` from `compose.yaml`, then runs every test
with `-race` and coverage, with:

| Variable | Value |
|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | admin URL to the compose PostgreSQL (needs `CREATE DATABASE`) |
| `ROUTEVPN_TEST_VALKEY_ADDR` / `_PASSWORD` | compose Valkey |

## Isolation

`internal/platform/database/dbtest`:

- `NewDatabase(t)` creates `routevpn_test_<random>` and drops it (`WITH (FORCE)`) in `t.Cleanup`.
- `NewMigratedPool(t)` also applies all migrations and returns a pool.

Each test therefore gets a pristine schema, so tests are independent and
parallel-safe.

## What is covered against real services

- Migrations: up, idempotent re-up, full down, re-up, status and version
  output, schema checker before and after.
- Job queue: transactional enqueue (rollback means no job), idempotency
  (including 20 concurrent enqueues → 1 row), claim ordering and filtering,
  8 concurrent claimers over 200 jobs with no double assignment, retry,
  backoff and dead transitions, lease expiry, reaping and stale-worker
  fencing, crash recovery by a replacement worker, graceful and forced
  shutdown, concurrency limit, pruning with history cascade, CHECK
  constraints.
- Process lifecycle: `api.Run` and `worker.Run` start against real
  dependencies and shut down cleanly. The worker refuses an unmigrated schema.
- Valkey: connect, ping, wrong password rejected; the rate limiter (windows,
  peek versus hit, reset, fail-closed and fail-open rules, hashed keys).
- Identity (Phase 2): every auth flow against PostgreSQL in `internal/auth`
  (see [security-testing.md](security-testing.md#identity-phase-2-implemented));
  users, RBAC and audit services; append-only and CHECK constraints in
  `migrations/schema_test.go`; the admin CLI (`cmd/admin`).
- Entitlements (Phase 3): plans, subscriptions (state machine, concurrent
  grants, expiry and sweep), devices (key validation, the limit under 12
  concurrent registrations, rotation, revocation, lifecycle hooks), the
  revocation outbox, and the Idempotency-Key store (replay, mismatch,
  concurrency, release on 5xx and panic, expiry) in
  `internal/{plans,subscriptions,devices,provisioning}` and
  `internal/platform/idempotency`; constraint tests for the new tables in
  `migrations/schema_test.go`.
- HTTP end to end inside the test process
  (`internal/app/api/identity_integration_test.go`): the real router with the
  real services, the Valkey rate limiter and a real queue runner delivering
  e-mails to a capturing sender. A random client IP and e-mail suffix per run
  keep the shared Valkey's counters independent between runs. These tests skip
  without `ROUTEVPN_TEST_VALKEY_ADDR`.
- Black box (`tests/e2e`, build tag `e2e`): the compose stack through Nginx,
  reading e-mails from Mailpit's API (`ROUTEVPN_E2E_MAILPIT_URL`), plus the
  CLI-bootstrapped superadmin flow (`ROUTEVPN_E2E_ADMIN_EMAIL/_PASSWORD`),
  and the plan → grant → device → rotation → suspension → cancellation flow
  (`tests/e2e/entitlement_test.go`). The superadmin's 2FA enrolment runs once
  per test binary (`adminSession`), so the e2e tests can run in any order.

## CI

Each check is its own workflow file in `.github/workflows/`:

| File | Check | Required check name |
|---|---|---|
| `lint.yml` | gofmt, go vet, staticcheck, `go mod verify`, tidy | `Format, vet, staticcheck, tidy` |
| `test.yml` | unit and integration tests, `-race`, coverage (PostgreSQL + Valkey service containers) | `Tests (unit + integration, race detector)` |
| `migrations.yml` | up, full rollback, up again, file naming | `Migration validation` |
| `golangci-lint.yml` | golangci-lint (`.golangci.yml`) and its formatter check | `golangci-lint` |
| `gitleaks.yml` | secret scan over the full git history (`.gitleaks.toml`) | `gitleaks` |
| `vulncheck.yml` | govulncheck | `Dependency vulnerability scan` |
| `build.yml` | build api, worker, migrate | `Build binaries` |
| `docker.yml` | compose validation, image build, non-root check, Trivy | `Image build, scan and compose validation` |
| `e2e.yml` | full compose stack and black-box tests | `End-to-end (compose stack)` |

The workflows are independent. They run in parallel, and there is no ordering
between them (GitHub `needs` works only inside one file). Use branch
protection to require all of them.

All jobs run on self-hosted runners labelled `docker-runner` by default
(`runs-on: ${{ fromJSON(vars.RUNS_ON || '["self-hosted","docker-runner"]') }}`).
Set the repository variable `RUNS_ON` (a JSON array) to use other runners.
Runners need Docker, make, bash, openssl and curl.

Service containers in `test.yml` and `migrations.yml` use
`postgres:19.0-alpine3.24` and `valkey/valkey:9.2.0-alpine3.24`, the same
versions as `compose.yaml` (keep them in sync).

Parallel jobs on one Docker host do not collide: service containers in
`test.yml` and `migrations.yml` get random host ports
(`job.services.<name>.ports[...]`), and `e2e.yml` uses a unique Compose
project name, a unique image tag and non-default host ports (18080, 15432,
16379). Images built by `docker.yml` and `e2e.yml` are removed at the end.
