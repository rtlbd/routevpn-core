# Repository Assessment (December 2026)

- **Status:** A point-in-time review of the code and docs at commit
  `ff84b42`, made while setting up Claude Code for this repository
  ([claude-code-workflow.md](../development/claude-code-workflow.md)).
- **Basis:** the source code is the primary source. Each finding names the
  file it rests on.
- **Scope:** this is not a security audit or penetration test.
- **Content:** findings and recommendations only. No application code was
  changed.

## Verified architecture

| Aspect | Finding |
|---|---|
| Shape | Go modular monolith, five binaries: `api`, `worker`, `nodegw`, `migrate`, `admin` |
| Wiring | Composition roots in `internal/app/*`; layering as documented |
| HTTP | chi router. Admin endpoints come from one permission-declaring table (`internal/app/api/v1/routes.go`), behind `RequireAuth` → `RequireMFA` → `RequirePermission`, and services re-check permissions. |
| Data | PostgreSQL 19 via pgx, plus the job queue (`internal/platform/queue`); goose migrations 00001–00031; Valkey for rate limits and caches |
| VPN | Desired-state control plane (`vpn_peers`); peer state machine with generations; outbox jobs; Agent command mailbox (`agent_commands`); IPAM with IPv4/IPv6 pools and a probe address; scheduler with tiers |
| Core ↔ Agent | gRPC `AgentService` (`RegisterNode`, `RenewCertificate`, `Heartbeat`, `Connect` stream). TLS 1.3 mTLS terminated by `nodegw`; Agents dial out. The Agent and its 3x-ui adapter live in the separate `routevpn-agent` repository. |
| Auth | Ed25519/JWT access tokens (15 min), rotating refresh tokens with reuse detection, per-request session checks, TOTP MFA for staff, RBAC with a permission catalogue, hash-chained audit log |
| Dashboard | React 19 + Vite + Tailwind v4 SPA in `web/`: three areas, en and bn, typed client generated from OpenAPI, refresh token in an HttpOnly cookie (ADR-0029) |
| Ops | Compose (base, production, HA), Nginx edge with CSP, Prometheus alerts with promtool tests, Grafana, encrypted backups, PITR, off-site copies |
| CI | 13 workflows: lint, golangci-lint, gitleaks, test (race + integration), migrations, vulncheck, build, docker (Trivy), e2e (Go + Playwright), web, agent-e2e, backups, dast |

Baseline on 2026-12-11, on Linux in a fresh container:

- `go build ./...`, `go vet ./...` and `go test -count=1 ./...` showed no
  failures. Integration tests **skipped**: no `ROUTEVPN_TEST_*` database.
- In `web/`: `npm ci`, `lint`, `typecheck`, `test` (4 files, 733 tests) and
  `check:api` passed.
- **Not run:** integration, migration, e2e, Docker, golangci-lint and
  staticcheck.

## Strengths

- An ADR for every significant decision (34). Module docs have status,
  invariants and limitations.
- Contract tests tie the router, the OpenAPI spec, the error catalogue and
  the docs copy together. CI checks for drift in the generated proto and
  web types.
- Security is designed in:
  - least-privilege database roles;
  - append-only ledgers;
  - secrets supplied through `_FILE`;
  - log-leak probes in CI;
  - CSP and cookie token transport;
  - client-generated VPN keys.
- Known limitations are written down rather than hidden.

## Documentation drift

Each item contradicts the code or other docs.

| Where | Says | Reality |
|---|---|---|
| `docs/README.md` | "Current phase: Phase 1 … is implemented" | Phases 1–8 are implemented (root `README.md`, `roadmap/known-limitations.md`). **Fixed in this change.** |
| `docs/architecture/system-architecture.md`, component table | Worker: "No domain handlers yet"; Agent: "Phase 4/5" | The worker registers mailer, subscription, provisioning, payment and notification handlers (`internal/app/worker/worker.go`). **Fixed in this change.** |
| `docs/project-overview.md`, diagram | `Worker -- gRPC + mTLS --> Agent` | The Agent dials out to `nodegw`; the worker never connects to nodes (`control-plane.md`, ADR-0017/0019). **Fixed in this change.** |
| `internal/vpn/doc.go` | "Status: NOT IMPLEMENTED" | The package has `service.go`, `config.go` and tests. A code comment, so not changed here. |
| `docs/security/security-checklist.md`, `docs/development/testing-strategy.md` | "as of Phase 1", "Phase 1 coverage map", "areas … have no code yet" | Outdated framing. Later phases are covered by per-module "Tests" sections. |

## Technical debt

1. **Go tooling reaches into `web/node_modules`.** After `npm ci`,
   `go list ./...` includes `web/node_modules/flatted/golang/pkg/flatted`,
   and the `fmt-check` `find` includes that file. It is harmless today
   (formatted, vets clean), but local `make vet`, `make test` and
   `make fmt-check` now cover third-party code and could break on an
   upstream change. Options:
   - filter `/web/node_modules/` out of the package list in the
     `Makefile`;
   - add `-not -path './web/node_modules/*'` to the `find`.
2. **Packages with no test file of their own:**
   - `internal/billing`
   - `internal/sessions`
   - `internal/usage`
   - `internal/retention`
   - `cmd/api`, `cmd/worker`, `cmd/nodegw` (thin mains)

   Some are exercised by tests elsewhere (`internal/vpn/usage_test.go`,
   `internal/vpn/retention_test.go`, `internal/app/api/*_integration_test.go`).
   Check with the integration coverage profile before adding tests.
3. **Dashboard structure.** The page files are large: `CardManager.tsx`
   669 lines, `admin/User.tsx` 569. Admin pages import `regionName` from
   `pages/app/ConfigFlow.tsx`. List filters are not in the URL. Details:
   [../dashboard/ux-assessment.md](../dashboard/ux-assessment.md).
4. **Root `README.md` status** is one long run-on paragraph. A short phase
   list would read better.

## Security observations

These come from reading the code and docs, not from testing it. No new
vulnerability was confirmed. Open items are already tracked:

- the external penetration test has not been done;
- the DAST workflow has not run yet;
- the edge certificate has no expiry probe
  (`security/security-checklist.md`);
- scratch-card guessing is limited per IP, not globally (ADR-0031);
- the TOTP and card key cannot be rotated;
- nodes are trusted to report their own health and usage (threat model
  A10–A12).

What any new work must preserve is listed in the
`security-review-routevpn` skill.

## Scalability limits (documented)

These come from `roadmap/known-limitations.md`, and still hold:

- `usage_ledger` is not partitioned;
- only a single `nodegw` replica has been tested;
- card statistics are derived on every read and are unmeasured at
  millions of cards;
- the admin overview counts loaded lists, because no aggregate endpoint
  exists;
- usage enforcement lags by one report interval.

## Gaps in end-to-end verification

From the known limitations:

- interoperability with the official Amnezia clients;
- IPv6 at runtime (real egress, ICMPv6);
- multiple gateway replicas;
- a real payment provider (none is integrated).

## Recommended next steps

1. The dashboard improvements in
   [../dashboard/ux-assessment.md](../dashboard/ux-assessment.md#proposals-in-order),
   starting with shell accessibility and `DataTable` states.
2. The `Makefile` filter for `web/node_modules` (technical debt item 1).
3. Refresh the stale Phase-1 framing in the security checklist and the
   testing strategy.
4. Coverage review of `billing`, `sessions`, `usage` and `retention` with
   `make test-integration` and `make cover`.
