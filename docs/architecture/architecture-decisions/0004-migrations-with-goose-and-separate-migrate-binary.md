# ADR-0004: Migrations with goose and a separate migrate binary

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

Schema changes must be versioned and reversible. They must run exactly once
per deploy, even when several replicas start at the same time, and
application instances must know whether the schema matches what they were
built for.

## Decision

- SQL migrations live in `migrations/NNNNN_name.sql`, with `-- +goose Up`
  and `-- +goose Down` sections. They are embedded into binaries through
  `migrations/embed.go`.
- A dedicated `cmd/migrate` binary (`up`, `status`, `version`, `down`,
  `down-to N`) runs as a one-shot job before `api` and `worker` (Compose
  `service_completed_successfully`).
- goose's Postgres **session advisory lock** serialises concurrent
  migrators.
- In production, `down` and `down-to` require `--confirm`.
- `api` readiness includes a `schema` check (database version ≥ embedded
  latest). The `worker` refuses to start against an older schema. A
  *newer* schema is accepted, so old instances keep running during rolling
  deploys. That makes the expand/contract policy mandatory
  ([migration-policy.md](../../database/migration-policy.md)).
- Migrations do not run under the application `statement_timeout`.

## Consequences

- API instances never need DDL privileges. This enabled the least-privilege
  database role of Phase 7
  ([ADR-0022](0022-least-privilege-database-roles.md)).
- CI validates up → down-to 0 → up on every change, and a test asserts that
  rolling back leaves no tables behind.

## Alternatives considered

- **Migrate on API start:** races between replicas and requires DDL rights
  for the app role. Rejected.
- **`api migrate` subcommand:** viable. A separate binary was preferred for
  clearer operational intent and a smaller blast radius.
