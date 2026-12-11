# ADR-0002: Go 1.27 toolchain and core dependencies

- **Status:** Accepted
- **Date:** 2026-11-24 (updated 2026-11-24: Go 1.27.4; 2026-12-11: Go 1.27.5)

## Context

The project needs a supported Go release and a small set of stable,
maintained libraries.

## Decision

- `go.mod` declares `go 1.27.0` and `toolchain go1.27.5`. Docker builds use
  `golang:1.27.5-alpine`. The project started on Go 1.26.11 (current
  dependency releases then required Go ≥ 1.25/1.26, and Go 1.24 no longer
  receives security fixes), moved to 1.27.4 on request, and to 1.27.5 for
  its security fixes (`net/http`, HTTP/2, `mime/multipart`,
  `encoding/json`; with `golang.org/x/net` v0.64.0) reported by govulncheck. Go 1.27 changed
  `net/http` connection handling enough to expose a latent flaw in a test
  client (see the shutdown test in `internal/app/api`). It was fixed in the
  test, and the production code was unchanged.
- Dependencies:

| Concern | Library | Why |
|---|---|---|
| HTTP routing | `github.com/go-chi/chi/v5` | Small, stdlib-compatible `http.Handler`. Route patterns give bounded metric labels. Router walking enables the OpenAPI sync test. |
| PostgreSQL | `github.com/jackc/pgx/v5` (pgxpool) | De-facto standard driver with native types and pool statistics |
| Valkey | `github.com/valkey-io/valkey-go` | Official Valkey client |
| Migrations | `github.com/pressly/goose/v3` | Embedded SQL, Provider API, Postgres advisory locking |
| Metrics | `github.com/prometheus/client_golang` | Official client |
| IDs | `github.com/google/uuid` | UUIDv7 (time-ordered) for job IDs and request IDs |
| Logging | stdlib `log/slog` | Structured JSON with no extra dependency |
| YAML (tests only) | `go.yaml.in/yaml/v3` | Maintained successor of `gopkg.in/yaml.v3`. Parses the OpenAPI spec in tests. |

## Consequences

- `github.com/sethvargo/go-retry` (indirect, via goose) is pinned to v0.6.0:
  v0.7.0 removed `retry.BackoffFunc`, which goose v3.30.1 uses, and breaks the
  build. Dependabot is configured to skip it.
- Toolchain upgrades are deliberate: bump `toolchain` in `go.mod`, the
  Dockerfile `GO_VERSION`, and re-run CI. Dependabot proposes dependency
  updates weekly.
- goose's module graph includes database drivers we do not use (for example
  SQLite). They are not linked into our binaries because only the Postgres
  dialect is imported.

## Alternatives considered

- `net/http.ServeMux` patterns (Go 1.22+): workable, but per-group
  middleware and route introspection are weaker.
- `golang-migrate`: needs separate up and down files and has weaker
  embedding ergonomics.
- `go-redis`: works with Valkey, but `valkey-go` is the project's official
  client.
