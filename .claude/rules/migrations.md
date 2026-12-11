---
paths:
  - "migrations/**"
---

# Migration rules

- Never edit a migration that is already on `main`. Add the next
  `NNNNN_snake_name.sql` instead.
- Every migration has `-- +goose Up` and `-- +goose Down`, and must stay
  compatible with the previous release's binary (expand/contract;
  `docs/database/migration-policy.md`).
- No destructive one-step changes: no `DROP`/`RENAME` of something the
  previous release uses, and no `NOT NULL` without a default on populated
  tables.
- Name every constraint. Grant `routevpn_app` least privilege. Append-only
  tables get INSERT/SELECT only.
- Document the change in `docs/database/schema-reference.md` and in the
  migration log.
- Validate with `make migrate-validate` (needs Docker). Load the
  `database-migrations` skill.
