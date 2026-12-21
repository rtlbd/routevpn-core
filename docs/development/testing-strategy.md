# Testing Strategy

Rule: **a test result is reported only after it has actually been executed
and observed.** Skipped integration tests are reported as skipped, never as
passed.

## Test pyramid

| Level | Where | Dependencies | Runs in |
|---|---|---|---|
| Unit | `*_test.go` next to the code | none (fakes, `httptest`) | `make test`, CI |
| Integration | same packages, gated on `ROUTEVPN_TEST_*` | real PostgreSQL 19 / Valkey 9.2 | `make test-integration`, CI `test` job |
| Migration | `internal/platform/database`, `cmd/migrate` | PostgreSQL | CI `test` + `migrations` jobs |
| Contract | `internal/app/api` (OpenAPI ↔ router, error enum, docs copy) | spec files | always |
| End-to-end | `tests/e2e` (`-tags e2e`) | running compose stack | `make e2e`, CI `e2e` job |
| Load | `tests/load` (k6 and a Go harness, Phase 7); `tests/load/fleet` (Go, tag `load`, ADR-0048 Phase 3) | compose stack or staging; the fleet test needs only PostgreSQL | manual (`tests/load/run.sh`; `go test -tags load ./tests/load/fleet`) |
| Security | [security-testing.md](../testing/security-testing.md) | — | CI + periodic |

## Platform coverage map

| Requirement area | Tests |
|---|---|
| Configuration | `internal/platform/config` (defaults, `_FILE`, aggregation, no secret echo, production rules, CORS, trusted proxies) |
| Logging and redaction | `internal/platform/logger`, `middleware` (no query strings), e2e leak probe in CI |
| HTTP stack | `internal/platform/httpx`, `middleware`, `server`, `internal/app/api` |
| Health and readiness | `internal/platform/health`, `ops`, `internal/app/api` |
| PostgreSQL and migrations | `internal/platform/database` (up/down/up, schema checker, connect, statement timeout), `cmd/migrate` |
| Valkey | `internal/platform/cache` |
| Job queue: retry, backoff, dead state, idempotency, locking, recovery, timeout, history, shutdown | `internal/platform/queue` (25 tests, incl. 8-way concurrent claim, lease fencing, crash recovery, forced shutdown) |
| Process lifecycle | `internal/app/api`, `internal/app/worker`, `internal/platform/bootstrap` |

The domain modules (auth, token rotation, RBAC, subscriptions, devices,
scheduling, IPAM, provisioning, usage, payments, cards, Agent authentication,
gRPC) are implemented. Each module doc in `docs/modules/` lists its tests,
and [integration-testing.md](../testing/integration-testing.md) describes the
integration, end-to-end and dashboard browser suites.

## Conventions

- Table-driven tests for pure logic. Explicit names for scenarios.
- Integration tests create an isolated database per test
  (`dbtest.NewMigratedPool`) and drop it afterwards, so they can run in parallel.
- Never `time.Sleep` to wait for a condition. Poll with a deadline
  (`waitForStatus`). Sleeps are only acceptable to let wall-clock leases expire.
- Assert security properties explicitly (no leak, forbidden access,
  idempotency).
