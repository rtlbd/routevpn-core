---
name: go-backend
description: Implementing or changing Go code in RouteVPN Core (internal/, cmd/) — domain services, repositories, HTTP handlers in internal/app/api/v1, worker job handlers and periodic tasks, configuration. Use for any backend feature, bug fix or refactor so the layering, error, context, logging and audit conventions of this repository are followed.
---

# Go backend engineering (RouteVPN Core)

## Purpose
Write Go that fits this modular monolith on the first try: correct layer,
correct error type, audited, tested with the real database.

## When to use
Any change under `internal/` or `cmd/`. For the HTTP contract also load
`api-contract`; for SQL schema `database-migrations`; for peers/nodes
`vpn-control-plane`.

## Project context
- Processes: `cmd/api`, `cmd/worker`, `cmd/nodegw`, `cmd/migrate`, `cmd/admin`;
  mains are thin, wiring lives in `internal/app/{api,worker,nodegw}`.
- Rules: `docs/development/coding-standards.md`,
  `docs/architecture/system-architecture.md#layering`.
- Linters (`.golangci.yml`): errcheck, errorlint, gosec, bodyclose, noctx,
  sqlclosecheck, rowserrcheck, exhaustive, nolintlint (specific + explained),
  goimports with local prefix `github.com/rtlbd/routevpn-core`.

## Required workflow
1. Read the module doc in `docs/modules/<module>.md` and the package you
   change. Find the nearest existing example (handler, service method, job).
2. Decide the layer: handler (decode/validate/authorise/map), service
   (business rules, transactions, audit), repository (SQL in the owning module).
3. Write the test first or alongside (table-driven for pure logic, `dbtest`
   for anything touching SQL).
4. Implement; wire new dependencies in the composition root only.
5. Run `make fmt-check vet test-race`, then `make golangci-lint`; run
   `make test-integration` when SQL or transactions changed.
6. Update the module doc (and `configuration.md` for new env vars).

## Technical rules
- `context.Context` is the first parameter of every I/O function; never store it.
- Errors: `fmt.Errorf("module: action: %w", err)`; sentinel errors
  (`ErrNotFound`, …) for conditions callers branch on; `errors.Is/As`, never `==`.
- Handlers have the shape `func(w, r) error` wrapped by `h.wrap`; client-visible
  failures are `*httpx.Error` (`httpx.ErrValidation`, `ErrForbidden`,
  `ErrNotFound`, `NewError(status, code, msg)`); domain errors are mapped in
  `internal/app/api/v1/errors.go` (`apiError`). Anything else becomes a logged 500.
- Decode bodies with `httpx.DecodeJSON` (strict, unknown fields rejected);
  limits with `httpx.ParseLimit`; cursors with `httpx.EncodeCursor/DecodeCursor`.
- Respond with `httpx.WriteData`; response DTOs live in `views.go` /
  `*_views.go`, never raw DB rows.
- Principal: `authctx.From(ctx)`; check `p.Has(perm)` in services too
  (defence in depth). New permissions: constant + `catalogue` in
  `internal/admin/permissions.go` + a seeding migration (the catalogue test
  compares them).
- State changes that matter are audited in the same transaction:
  `audit.Record(ctx, tx, audit.User(actor, "module.action").Target(typ, id).With(k, v))`.
  Never put secrets in metadata (it is redacted, but do not rely on it).
- Background work: a durable job (`queue.Registry.Register(kind, handler)`,
  enqueued in the same transaction as the change — outbox pattern) or a
  `periodic.Task`. Use `queue.Permanent(err)` for non-retryable failures and
  `queue.RetryAfter(err, d)` for backoff hints. Handlers must be idempotent.
- Time crossing processes uses database `now()`; store `timestamptz`; UTC.
- Logging: `log.InfoContext(ctx, "msg", slog.String(...))`; no secrets, no
  bodies, no query strings.
- No package-level mutable state, no `init()`, no `slog.Default()`,
  no `http.DefaultServeMux`. Add an interface only for a second
  implementation or a test need.

## Security requirements
- Every new endpoint declares its permission (`adminRoutes()` table) or uses
  `RequireAuth`; services re-check ownership (`user_id = principal`) or the
  reseller link. Resources of other accounts answer `404 not_found`, not
  `403` (`docs/api/error-codes.md`, `docs/modules/devices.md`).
- Parameterised SQL only; dynamic identifiers via `pgx.Identifier`.
- Secrets in config are `config.Secret` with `_FILE` support.

## Quality checklist
- [ ] Layering respected; no SQL in handlers; DTOs separate from rows
- [ ] Errors wrapped, mapped, and never silently dropped (`_ =` + comment if intentional)
- [ ] Mutations audited in-transaction; jobs enqueued in-transaction
- [ ] Tests include a negative/authorisation case; `-race` clean
- [ ] Module doc / configuration doc updated

## Validation
`make fmt-check vet test-race golangci-lint`; `make test-integration` for SQL.
State which tests were skipped (integration tests skip without `ROUTEVPN_TEST_DATABASE_URL`).

## Common mistakes
- Returning a plain `error` for a client mistake (becomes 500).
- Enqueuing a job after commit (lost on crash) instead of in the transaction.
- Checking permission only in the router; forgetting ownership in the service.
- Using `time.Now()` for leases/scheduling instead of database time.
- `time.Sleep` in tests instead of polling with a deadline.
