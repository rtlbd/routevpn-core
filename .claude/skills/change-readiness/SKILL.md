---
name: change-readiness
description: Final pre-merge gate for a RouteVPN Core change — code review against repository conventions, cross-cutting sync (OpenAPI, generated web types, proto, schema reference, translations, docs, ADRs, known limitations), verification commands, and an honest implementation report. Use when finishing a feature or fix, before committing or opening a PR, or when asked to review a branch for readiness.
---

# Change readiness and code review

## Purpose
Catch the "forgot to update X" class of defects this repository's CI and
reviewers reject, and produce a truthful final report.

## When to use
At the end of every non-trivial change; when reviewing someone else's diff.

## Project context
- One logical change per PR, with code, tests, docs and OpenAPI together
  (`docs/development/git-workflow.md`, `docs/development/contribution-guide.md`).
- Stale documentation counts as a defect (`docs/README.md` rules).
- CI checks: lint, golangci-lint, gitleaks, test, migrations, vulncheck,
  build, docker, e2e, web (+ agent-e2e, backups, dast).

## Required workflow
1. `git diff --stat main...` — list touched areas.
2. Walk the sync matrix; fix gaps.
3. Review the diff (bugs first, then conventions, then simplifications).
   Load the area skills (`go-backend`, `api-contract`, `database-migrations`,
   `vpn-control-plane`, `agent-protocol`, `dashboard-*`) and
   `security-review-routevpn` for auth/data/money/node changes.
4. Run the verification commands for the touched areas.
5. Write the report.

## Sync matrix
| If you changed… | Also update |
|---|---|
| a route or payload | `api/openapi/openapi.yaml`, `make openapi-sync`, `docs/api/endpoint-reference.md`, `web` `npm run gen:api` |
| an error code | `httpx`, spec enum, `docs/api/error-codes.md`, `web/src/i18n/*` `errors.*` |
| the schema | new migration, `docs/database/schema-reference.md`, migration log, ER diagram |
| a permission | `internal/admin/permissions.go` catalogue + seeding migration + `docs/modules/admin-rbac.md`; nav `perm` in `web/src/layout/areas.tsx` |
| the proto | `make proto`, `api/gen`, `docs/grpc/*` |
| config | `internal/platform/config`, `.env.example`, `docs/operations/configuration.md` |
| a package | `docs/architecture/system-architecture.md#code-layout` |
| a design decision | new ADR in `docs/architecture/architecture-decisions/` (+ README index) |
| a limitation | `docs/roadmap/known-limitations.md` |
| UI copy | `web/src/i18n/en.ts` **and** `bn.ts` |
| a new status string | `web/src/pages/status.tsx` tone + translation |

## Review rules
- Preserve existing API behaviour, merged migrations and proto field numbers
  unless a breaking change was explicitly approved.
- No dead code, commented-out code, TODOs without an issue, or speculative
  abstractions.
- No new dependency without justification and pinning.
- Commit subject imperative, ≤ 72 chars, optional `area:` prefix; body says why.

## Verification commands
| Area | Command |
|---|---|
| Go | `make fmt-check vet test-race golangci-lint` |
| SQL / migrations | `make test-integration migrate-validate` (Docker) |
| Proto | `make proto-check` |
| Web | `cd web && npm run lint && npm run typecheck && npm test && npm run build && npm run check:api` |
| Ops | `make prom-check test-alerting compose-config` (Docker) |
| Whole stack | `make dev-up && make e2e …`, `cd web && npm run e2e` |

## Final report template
1. What changed and why (user-visible behaviour first).
2. Files/areas touched; API, schema or protocol changes (additive?).
3. Commands run, with outcome (passed / failed / skipped + reason). List
   checks **not** run.
4. Security notes (new permissions, data exposure, secrets).
5. Docs updated; known limitations and follow-ups.

## Common mistakes
- Saying "all tests pass" after only `make test` with integration tests skipped.
- Updating `docs/api/openapi.yaml` by hand.
- Shipping a UI string in one language.
