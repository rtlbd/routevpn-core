---
name: database-migrations
description: Writing PostgreSQL schema changes and queries for RouteVPN Core — goose migrations in migrations/, expand/contract zero-downtime rules, least-privilege routevpn_app grants, append-only ledgers, schema-reference docs, and dbtest integration tests. Use for any new table, column, index, constraint, permission seed or non-trivial SQL.
---

# PostgreSQL and migrations

## Purpose
Change the schema without downtime, data loss or privilege creep, and keep the
schema documentation exact.

## When to use
Anything in `migrations/`, any new repository query with locking, or any
change to append-only/ledger tables.

## Project context
- goose v3, SQL embedded (`migrations/embed.go`), applied by `cmd/migrate`
  before api/worker start (ADR-0004). Latest migration: check `ls migrations`.
- Policy: `docs/database/migration-policy.md`; design: `docs/database/database-design.md`;
  every table/column: `docs/database/schema-reference.md`; ER: `er-diagram.md`.
- Roles (ADR-0022): migrations run as owner; the app runs as `routevpn_app`
  (no DDL; append-only tables INSERT/SELECT only). Default privileges exist
  (00020) — verify grants for new tables explicitly.
- Append-only/hash-chained: `audit_logs`, `subscription_history`,
  `transactions`, `reseller_transactions`, `usage_ledger` (triggers reject
  UPDATE/DELETE).
- Tests: `dbtest.NewMigratedPool(t)` creates an isolated migrated database per
  test (skips without `ROUTEVPN_TEST_DATABASE_URL`).

## Required workflow
1. Read the latest migrations touching the same tables and the schema reference.
2. Create `migrations/NNNNN_snake_name.sql` (next number, 5 digits) with
   `-- +goose Up` and `-- +goose Down`; plpgsql in StatementBegin/End.
3. Apply expand/contract (table below). One concern per migration.
4. Grants for `routevpn_app`; comments on important tables/columns; named constraints.
5. Document in `schema-reference.md` (and the migration log table in
   `migration-policy.md`, ER diagram if relations change).
6. Add/adjust integration tests; run `make migrate-validate` and
   `make test-integration`.

## Technical rules
| Change | Do | Never |
|---|---|---|
| Add column | nullable or constant default | NOT NULL without default on a populated table |
| Rename | add → dual-write → backfill → switch → drop over releases | one-step `RENAME` |
| Drop | stop using in release N, drop in N+1 | drop in the same release |
| Constraint | `NOT VALID`, validate later | long exclusive locks |
| Big index | `CREATE INDEX CONCURRENTLY` alone with `-- +goose NO TRANSACTION` | plain index on big tables |
| CHECK enum | add values first, remove later | remove values the old release writes |

- Never edit a migration merged to `main`.
- Money: `bigint` minor units + `currency text` with a named
  `CHECK (currency ~ '^[A-Z]{3}$')` (00015 pattern); times `timestamptz`;
  IDs `uuid`.
- Concurrency: follow documented lock orders (e.g. reseller: user row, then
  reseller row — `docs/modules/reseller.md`); `SELECT … FOR UPDATE` for
  balance changes; keep `CHECK` as a second guard.
- Queries live in the owning module's repository; parameterised only.
- Retention-pruned tables need an index on the pruning column (00021 pattern).

## Security requirements
- No `GRANT ALL`; no UPDATE/DELETE on append-only tables for the app role.
- No production data, real emails or keys in migrations or fixtures.
- SECURITY DEFINER functions set `search_path` and are minimal (see `prune_usage_ledger`).

## Quality checklist
- [ ] Up/Down both work (`make migrate-validate`: up → down-to 0 → up)
- [ ] Backward compatible with the previous release's binary
- [ ] Grants, comments, named constraints
- [ ] schema-reference.md + migration log updated
- [ ] Integration tests run (or reported as skipped)

## Validation
`make migrate-validate` (needs Docker), `make test-integration`,
`go test ./migrations/...` (schema test).

## Common mistakes
- Forgetting the Down section, or a Down that leaves objects behind.
- Seeding a permission in SQL but not in `internal/admin/permissions.go`
  (catalogue test fails) — or vice versa.
- Destructive data migration without a backup note; prefer roll-forward.
