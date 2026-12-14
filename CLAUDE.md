# CLAUDE.md — RouteVPN Core

How to work in this repository. Detailed docs live in `docs/` (start at
`docs/README.md`); this file points to them. Task playbooks are in
`.claude/skills/`, subagents in `.claude/agents/`, path-scoped rules in
`.claude/rules/`.

## 1. Project overview

RouteVPN Core is the **control plane** of a VPN service: users, RBAC, plans,
subscriptions, devices, node fleet, IPAM, AmneziaWG peer provisioning, usage,
billing, resellers, scratch cards, notifications and the audit log. VPN
traffic never passes through it. Each node runs the **RouteVPN Agent**
(separate private repo `routevpn-agent`), which drives 3x-ui and AmneziaWG.
Phases 1–8 are implemented; production readiness is **not** claimed
(`docs/roadmap/known-limitations.md`).

## 2. Technology stack (verified from go.mod, web/package.json, compose.yaml)

- **Backend:** Go 1.27 (toolchain 1.27.5), chi v5, pgx v5, goose v3,
  valkey-go, golang-jwt v5, grpc-go + protobuf (buf), Prometheus, `log/slog`.
- **Data:** PostgreSQL 19 (source of truth, also the job queue); Valkey 9.2
  (only data that is safe to lose).
- **Dashboard (`web/`):** React 19, TypeScript 5.9 strict, Vite 8, Tailwind
  v4, TanStack Router + Query, Radix, openapi-fetch/openapi-typescript,
  react-hook-form + zod, i18next (en, bn), Recharts, Vitest, Playwright.
- **Edge/ops:** Nginx (TLS, CSP, rate limits, serves the SPA), Docker Compose
  (base, production, HA overlays), Prometheus + Alertmanager + Grafana,
  Mailpit (dev).
- **CI:** GitHub Actions on GitHub-hosted runners (`ubuntu-latest`; the
  `RUNS_ON` variables can select others), one workflow per check
  (`.github/workflows/`).

## 3. Architecture

Modular monolith, separate processes (ADR-0001): `cmd/api` (REST `/api/v1`
behind Nginx), `cmd/worker` (durable PostgreSQL job queue and periodic
tasks), `cmd/nodegw` (gRPC + mTLS gateway that **Agents dial out to**; sole
holder of the issuing CA key, ADR-0017), `cmd/migrate`, `cmd/admin` (operator
CLI). Layering (`docs/architecture/system-architecture.md#layering`):
handlers decode, validate, authorise and map, and never write SQL; services
depend on interfaces they define; repositories live in the owning module;
everything is wired in `internal/app/{api,worker,nodegw}`. No package-level
mutable state, no `init()` side effects.

## 4. Repository layout

```
cmd/                thin mains
internal/app/       composition roots; api/v1 = handlers, admin route table, views
internal/platform/  infrastructure: config database httpx queue pki logger ...
internal/<module>/  auth users admin audit plans subscriptions devices nodes ipam
                    scheduler provisioning vpn engines sessions usage billing payments
                    reseller cards notifications nodeprobe retention backups appinfo
migrations/         goose SQL, embedded
api/openapi/        canonical OpenAPI 3.2.1 (copy in docs/api/ via make openapi-sync)
api/proto/          Agent gRPC contract; api/gen/go is generated — never hand-edit
web/                dashboard SPA (web/README.md)
configs/ deployments/ scripts/   nginx/prometheus/grafana/postgres, overlays, ops scripts
tests/e2e/ tests/load/           black-box (tag e2e) and load tests
docs/               all documentation, incl. ADRs
```

`docs/architecture/system-architecture.md#code-layout` is authoritative.

## 5. Backend guidelines (skill `go-backend`)

Follow `docs/development/coding-standards.md` (enforced by `.golangci.yml`).
`ctx` first on every I/O call; wrap errors with `%w`; handlers return
`*httpx.Error`; `slog` with typed attrs, never secrets or bodies; every
goroutine has an owner and a stop condition; new config goes through
`internal/platform/config` + `docs/operations/configuration.md`.

## 6. Frontend guidelines (skills `dashboard-frontend`, `dashboard-design-system`)

Three areas `/app`, `/reseller`, `/admin` (staff need MFA). API only through
the typed client (`api.GET(...)` + `unwrap`) inside TanStack Query. After an
OpenAPI change run `npm run gen:api`. Build from `web/src/ui` and the tokens
in `web/src/styles.css`. Every string goes in `i18n/en.ts` **and**
`i18n/bn.ts`. Access token in memory, refresh token in an HttpOnly cookie
(ADR-0029): never put tokens in storage.

## 7. API design (skill `api-contract`)

Spec first (`api/openapi/openapi.yaml`, then `make openapi-sync` and
`make api-docs`, which regenerates `docs/api/reference/`);
`TestOpenAPICoversRoutes` keeps router and spec equal. Envelope and error
model per ADR-0010; strict JSON (unknown fields → 422); money as
`amount_minor` + `currency`. v1 is additive only. Admin routes are declared
with their permission in `adminRoutes()`; creating POSTs join
`idempotentRoutes`.

## 8. Database and migrations (skill `database-migrations`)

New `migrations/NNNNN_name.sql` with Up and Down; never edit a merged one.
Expand/contract only (`docs/database/migration-policy.md`). Name every
constraint, grant `routevpn_app` least privilege (ADR-0022), keep ledgers and
audit tables append-only, document in `docs/database/schema-reference.md`.

## 9. VPN networking (skill `vpn-control-plane`)

Desired-state system: `vpn_peers` is the truth; the worker converges nodes
with idempotent `EnsurePeer` / `RevokePeer` / `Reconcile`
(`docs/architecture/control-plane.md`). The Core can generate a device's
key and keep the private key sealed so the customer can show the
configuration again (ADR-0034, superseding ADR-0007 in part); keys a device
brings itself never reach the Core. The 3x-ui/AWG verification-gate
findings bind (ADR-0006).

## 10. Core–Agent communication (skill `agent-protocol`)

Contract `api/proto/routevpn/agent/v1/agent.proto`; `make proto` then
`make proto-check`; additive within v1, never reuse field numbers. TLS 1.3
mTLS, Agent dials out, a node acts only on its own peers, commands go through
the mailbox (ADR-0019). Agent code is not in this repo.

## 11. Authentication and security (skill `security-review-routevpn`)

15-minute access JWT, rotating refresh tokens with reuse detection, sessions
checked against the DB on every request (ADR-0011), TOTP required for staff.
Authorisation is enforced in the route table **and** in services. Isolation
is per user and per reseller. Secrets only via `config.Secret`/`_FILE`; never
read `.env` or `secrets/`. See `docs/security/threat-model.md` and
`docs/security/security-checklist.md`.

## 12. Testing requirements (skill `test-strategy`)

**Report a test result only after running it and seeing the output.** Report
skipped integration tests as skipped.

| Scope | Command |
|---|---|
| Go format, vet, lint | `make fmt-check vet`, `make golangci-lint`, `make staticcheck` |
| Go unit (integration tests skip) | `make test` / `make test-race` |
| Go integration (Docker) | `make test-integration` |
| Migrations / proto | `make migrate-validate` / `make proto-check` |
| Web | `cd web && npm ci && npm run lint && npm run typecheck && npm test && npm run build && npm run check:api` |
| End-to-end | `make dev-up`, then `make e2e ...` and `cd web && npm run e2e` |

New endpoints need a negative (forbidden/unauthenticated) test. Integration
tests use a real database via `dbtest`, not SQL mocks.

## 13. Build and deployment

`./scripts/gen-dev-env.sh` (dev secrets), `make dev-up` / `make dev-down`
(development stack), `make build`, `make docker-build`, `make compose-config`.
`make up` / `make down` / `make ps` / `make logs` / `make admin EMAIL` run **production**
(`/etc/routevpn/.env` or the checkout's `.env`, production overlay,
released images). Production:
`docs/operations/deployment.md` (images by digest); backups and PITR:
`docs/operations/backup-restore.md`; HA: `docs/operations/high-availability.md`.
Never run restore or failover scripts unless asked.

## 14. Dashboard design standards

`docs/dashboard/design-system.md`: an operator's console — paper and ink,
hairlines not shadows, one green signal colour, tabular figures, phone
layouts, English and Bangla, real data only. Proposals:
`docs/dashboard/ux-assessment.md`.

## 15. Claude Code skills

Backend: `go-backend`, `api-contract`, `database-migrations`. VPN:
`vpn-control-plane`, `agent-protocol`. Dashboard: `dashboard-design-system`,
`dashboard-frontend`. Quality: `security-review-routevpn`, `test-strategy`,
`operations-observability`, `change-readiness`. Optional official plugins:
`docs/development/claude-code-workflow.md`.

## 16. Multi-agent workflow

The **main session acts as Lead Architect**: it plans, assigns file
ownership, starts subagents and integrates their work. Project agents do not
get the Agent tool, so coordination stays in one place. Agents:
`lead-architect` (read-only planning and integration review),
`go-backend-engineer`, `vpn-networking-engineer`, `dashboard-designer`
(read-only specs), `frontend-engineer`, `security-engineer` (read-only),
`qa-engineer`. Two agents never edit the same files concurrently; parallel
implementers get disjoint paths or `isolation: worktree`. Details and the
feature workflow: `docs/development/claude-code-workflow.md`.

## 17. Code review rules

Check the diff against this file, the security checklist and the relevant
skills. Code, tests, docs, OpenAPI, schema reference and translations change
together (`docs/development/git-workflow.md`). No change to existing API
behaviour, merged migrations or proto field numbers without approval. No new
dependency without a reason; pin it. Full standards: `CODE_REVIEW.md`; process,
branch and commit conventions: `CONTRIBUTING.md`; PRs use
`.github/pull_request_template.md`.

## 18. Production readiness (skill `change-readiness`)

- [ ] Go: fmt, vet, golangci-lint, `test-race` clean; web: lint, typecheck,
      test, build, `check:api` clean
- [ ] Integration and migration tests run, or reported as not run
- [ ] OpenAPI synced, `schema.d.ts` regenerated, error codes catalogued
- [ ] Migration safe for expand/contract, reversible, documented
- [ ] Permissions declared with negative tests; no cross-user/reseller access
- [ ] No secrets in code or logs; new config validated and documented
- [ ] Metrics/alerts where an operator must notice failure (promtool tests)
- [ ] Docs, ADR, known limitations and both translations updated
