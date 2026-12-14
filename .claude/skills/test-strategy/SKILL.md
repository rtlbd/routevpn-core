---
name: test-strategy
description: Choosing, writing and running tests in RouteVPN Core — Go unit tests, PostgreSQL/Valkey integration tests gated on ROUTEVPN_TEST_* with dbtest, contract tests, migration validation, e2e tests with the e2e build tag against the compose stack, Vitest and Playwright for the dashboard, k6 load tests. Use when adding tests, writing code test-first, or verifying a change before reporting it done.
---

# Test strategy

## Purpose
Prove behaviour at the cheapest level that can actually catch the bug, and
report results honestly.

## When to use
Every code change; before claiming anything works.

## Project context
- Strategy: `docs/development/testing-strategy.md`; details in
  `docs/testing/{unit,integration,load,security}-testing.md`.
- Levels:
  | Level | Where | Needs | Run |
  |---|---|---|---|
  | Unit | `*_test.go` beside code | nothing | `make test` / `make test-race` |
  | Integration | same packages | `ROUTEVPN_TEST_DATABASE_URL`, `ROUTEVPN_TEST_VALKEY_ADDR` | `make test-integration` (starts compose deps) |
  | Contract | `internal/app/api` | spec files | always |
  | Migration | `internal/platform/database`, `cmd/migrate` | PostgreSQL | `make migrate-validate` |
  | E2E | `tests/e2e` (`-tags e2e`) | running stack | `make e2e E2E_ADMIN_EMAIL=… E2E_ADMIN_PASSWORD=…` |
  | Web unit | `web/src/**/*.test.ts` (Vitest, jsdom) | Node 22 | `npm test` |
  | Web e2e | `web/e2e` (Playwright: desktop + iPhone 13) | running stack | `npm run e2e` |
  | Load | `tests/load` (k6 + Go harness) | stack/staging | `tests/load/run.sh` (manual) |

## Required workflow
1. Write the failing test first for bugs (reproduce), alongside for features.
2. Pick the level: pure logic → unit (table-driven); SQL, locking,
   transactions → integration with `dbtest.NewMigratedPool(t)`; HTTP shape →
   handler tests with `httptest`; cross-process → e2e.
3. Cover the negative path: unauthenticated, forbidden, other user's
   resource (404), validation failure, idempotent replay, concurrent update.
4. Run the narrowest command first (`go test -race -run TestX ./internal/pkg/`),
   then the suite for the touched area.
5. Report exactly what ran, what passed, what was skipped and why.

## Technical rules
- **Never claim a test passed unless you ran it and saw the result.**
  Integration tests print a skip message without `ROUTEVPN_TEST_*`; report
  them as skipped, not passed.
- Never `time.Sleep` to wait for a condition — poll with a deadline (wall-clock
  sleeps only to let leases expire).
- Each integration test gets its own database (parallel-safe); do not share state.
- No SQL mocks; fakes only for external providers (payment test double in
  `internal/payments/paymenttest`, mailer, Agent double).
- Assert security properties explicitly (no leak, forbidden access,
  idempotency, audit row written).
- Tests run with `-race` in CI; avoid data races in test helpers too.
- Never skip, disable or loosen a test to get green; fix the cause.

## Quality checklist
- [ ] A test fails without the change and passes with it
- [ ] Negative and concurrency paths covered where relevant
- [ ] No flaky timing; no reliance on test order
- [ ] Results reported with commands and outcomes

## Validation
Go: `make fmt-check vet test-race`; with Docker: `make test-integration`,
`make migrate-validate`. Web: `npm run lint && npm run typecheck && npm test`.
E2E needs `./scripts/gen-dev-env.sh && make dev-up` first.

## Common mistakes
- Treating `ok` from `go test ./...` as integration coverage when the DB vars
  were unset.
- Testing a handler with a fake service when the bug is in SQL.
- Forgetting the phone Playwright project when changing layout.
