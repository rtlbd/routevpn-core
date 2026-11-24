# Coding Standards

## Structure

- Follow the layering in [system-architecture.md](../architecture/system-architecture.md#layering).
  Domain packages define the interfaces they need (repositories, engines,
  providers). Adapters implement them.
- Construct everything in a composition root (`internal/app/...`) and inject
  it. **No package-level mutable state.** No `init()` side effects. No
  reliance on `slog.Default()` or `http.DefaultServeMux`.
- Keep `main` packages trivial.
- Do not add abstractions without a second implementation or a testing need.

## Go

- `gofmt`, `go vet`, `staticcheck` and `golangci-lint` (`.golangci.yml`) must be clean; CI enforces all of them.
  Linters enabled: errcheck, errorlint, gosec, bodyclose, noctx, sqlclosecheck, rowserrcheck, misspell, nolintlint, copyloopvar, exhaustive, plus gofmt and goimports (local prefix). `//nolint` needs a specific linter name and an explanation.
  `contextcheck` is disabled on purpose (false positives in middleware closures).
- `context.Context` is the first parameter of anything that does I/O. Never
  store contexts in structs.
- Errors: wrap with `%w` and context (`fmt.Errorf("queue: claim: %w", err)`).
  Never discard an error silently. If ignoring is correct, write `_ =` and
  add a comment saying why. Use sentinel errors (`ErrNotFound`) for
  conditions callers branch on.
- HTTP handlers return `*httpx.Error` for client-visible failures. Anything
  else becomes a 500 with the cause logged.
- Logging: `log/slog` with typed attributes (`slog.String(...)`). Pass the
  request context (`InfoContext`) so IDs are attached. Never log secrets or
  whole request bodies.
- SQL: parameterised queries only. Name constraints. Keep queries in the
  repository of the owning module.
- Concurrency: every goroutine has an owner and a stop condition. Tests run
  with `-race`.
- Time: use database `now()` for state that crosses processes (leases,
  scheduling). Store `timestamptz`. Compute in UTC.
- Configuration: add new variables in `internal/platform/config`, with
  validation and tests, and document them in
  [configuration.md](../operations/configuration.md) in the same change.

## API changes

1. Update `api/openapi/openapi.yaml`, then `make openapi-sync`.
2. Implement. `TestOpenAPICoversRoutes` ensures router and spec agree.
3. Add examples to [endpoint-reference.md](../api/endpoint-reference.md).
4. New error codes go in `httpx`, the spec enum and [error-codes.md](../api/error-codes.md).

## Comments

Doc comments on every exported identifier. Comments explain *why*,
especially security-relevant choices.
