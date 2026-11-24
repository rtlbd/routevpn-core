# ADR-0002: Go 1.26 toolchain and core dependencies

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

The project needs a supported Go release and a small set of stable,
maintained libraries.

## Decision

- `go.mod` declares `go 1.26.0` and `toolchain go1.26.11`, the latest Go 1.26
  patch release at the time. The current dependency releases (pgx 5.13,
  valkey-go 1.0.80, goose 3.30, client_golang 1.25) require Go ≥ 1.25 or
  1.26, and Go 1.24 no longer receives security fixes. Docker builds use
  `golang:1.26.11-alpine`.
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
