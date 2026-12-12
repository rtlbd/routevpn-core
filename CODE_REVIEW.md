# Code Review Standards — RouteVPN Core

This is what a reviewer checks before approving a pull request, and what an
author checks before asking for review. It applies to every change, whether
a person or an AI agent wrote it.

It sums up the rules in these documents and points to them, without
repeating them:
- [CLAUDE.md](CLAUDE.md);
- [coding standards](docs/development/coding-standards.md);
- the [security checklist](docs/security/security-checklist.md);
- the [migration policy](docs/database/migration-policy.md);
- the ADRs in
  [docs/architecture/architecture-decisions/](docs/architecture/architecture-decisions/).

Where this file and one of those disagree, the more specific document wins.
Fix this file in the same pull request.

Process (who reviews, merge rules): [CONTRIBUTING.md](CONTRIBUTING.md).

## How to review

1. **Read the description first.** Is the purpose clear, and does it match
   the diff? Is every section of the template filled in?
2. **Check the checks.** CI must be green. "Tests pass" in a description
   counts only with the command and its result. Skipped integration tests
   count as not run.
3. **Read the diff by risk.** Look at these first:
   - authorisation;
   - money and ledgers;
   - migrations;
   - node and Agent trust;
   - secrets and configuration;
   - concurrency.

   Then the business logic, then the tests, then the docs.
4. **Label each comment** so the author knows what blocks the merge:
   - **blocking:** a bug, security problem, data-loss risk, broken
     contract, or a missing test for new behaviour;
   - **should:** a real improvement. Fix it here, or record it as a
     follow-up in `TODO.md` or an issue;
   - **nit:** style or taste, optional.
5. **Approve only what you understand.** If part of the change is outside
   your knowledge (for example the PKI or the VPN engines), say so and ask
   for a second reviewer.
6. **Resolve conversations.** A thread is resolved when the fix is pushed,
   or when the author explains why no change is needed and the reviewer
   agrees.

## 1. Code quality and maintainability

- One logical change per pull request, with nothing unrelated in it.
  Refactors go in their own pull request unless the feature needs them.
- Follow the layering
  ([system-architecture.md](docs/architecture/system-architecture.md#layering)):
  - handlers decode, validate, authorise and map, and never contain SQL;
  - services depend on interfaces they define;
  - repositories live in the owning module;
  - wiring happens only in `internal/app/{api,worker,nodegw}`.
- No package-level mutable state and no `init()` side effects. Do not use
  `slog.Default()` or `http.DefaultServeMux`.
- Do not add an abstraction without a second implementation or a testing
  need. Do not keep dead code or commented-out code.
- Names say what a thing is. Doc comments on every exported identifier.
  Comments explain *why*, above all for security choices.
- Generated files are never edited by hand:
  - `api/gen/go/**` (`make proto`);
  - `web/src/api/schema.d.ts` (`npm run gen:api`);
  - `docs/api/openapi.yaml` (`make openapi-sync`).
- Code, tests, docs, OpenAPI, schema reference and both translations
  (`web/src/i18n/en.ts` and `bn.ts`) change together.
- **Dashboard (`web/`):**
  - colours only from the tokens and building blocks from `web/src/ui`
    ([design system](docs/dashboard/design-system.md));
  - API calls only through `api.*` and `unwrap` inside TanStack Query;
  - every screen works at phone width and has loading, empty and error
    states;
  - real data only: no fake metrics or mock responses in live features.

## 2. Security review requirements

Blocking if any of these fail. Use the full
[security checklist](docs/security/security-checklist.md) and the
[threat model](docs/security/threat-model.md).

- **Authorisation in two places.** An admin route is declared with its
  permission in `adminRoutes()` (`internal/app/api/v1/routes.go`), **and**
  the service checks the permission or ownership again. A route that is
  missing from the table is a bug, not a public route.
- **Isolation.** Every ID taken from the request is checked against the
  caller: user data per user, reseller data per reseller. Look for queries
  that filter by the ID in the request but not by the owner.
- **Negative tests.** Every new endpoint has an unauthenticated (401) test
  and a forbidden (403) test.
- **Secrets:**
  - read only through `config.Secret` with `_FILE` support;
  - never in code, fixtures, logs, errors, metrics, audit details or the
    pull request text;
  - `.env` and `secrets/` are never read or committed;
  - a secret that was committed is rotated, because rewriting history does
    not un-leak it.
- **Authentication flows** keep their guarantees:
  - 15-minute access tokens, held in memory only in the dashboard;
  - rotating refresh tokens with reuse detection;
  - session checks against the database on every request (ADR-0011);
  - TOTP for staff;
  - enumeration-safe responses (ADR-0012).
- **Abuse.** Anything an anonymous or cheap caller can repeat has a rate
  limit, at the edge (Nginx) or in the service (`internal/platform/ratelimit`).
- **Node trust.** These are unchanged unless an ADR says otherwise:
  - the Agent dials out over TLS 1.3 mTLS;
  - a node acts only on its own peers;
  - commands go through the mailbox (ADR-0019);
  - the issuing CA key stays in `nodegw` (ADR-0017);
  - a client private key reaches the Core only when the Core generated it,
    sealed at rest and shown only to its owner (ADR-0034).
- **Dashboard:**
  - no tokens in `localStorage` or `sessionStorage`;
  - no inline scripts, remote assets or `dangerouslySetInnerHTML`, so the
    CSP stays strict (ADR-0029).
- **Dependencies:** a new dependency needs a stated reason, a maintained
  upstream and a pinned version. govulncheck and npm audit must stay clean.

## 3. Go backend best practices

- `ctx context.Context` is the first parameter of every I/O call. It is
  never stored in a struct. Use `context.WithoutCancel` only with a
  comment saying why.
- **Errors:**
  - wrap with context and `%w` (`fmt.Errorf("cards: redeem: %w", err)`);
  - compare with `errors.Is` and `errors.As`, never by string;
  - use sentinel errors for conditions callers branch on;
  - never drop an error silently: `_ =` needs a comment.
- `//nolint` names the linter and explains why (`nolintlint`).
- New configuration goes through `internal/platform/config`, with
  validation and tests, and is documented in
  [configuration.md](docs/operations/configuration.md).
- Time:
  - state that crosses processes (leases, schedules, expiry) uses the
    database's `now()`;
  - columns are `timestamptz`;
  - computation is in UTC;
  - tests inject a clock instead of sleeping.
- Money is `amount_minor` (integer) plus `currency`. Never use floating
  point for money.
- Tests:
  - table-driven where there are cases;
  - integration tests use a real database through `dbtest`, never SQL
    mocks;
  - unit tests do not need Docker.

## 4. API validation and error handling

- Spec first: `api/openapi/openapi.yaml`, then `make openapi-sync`, then
  the code. `TestOpenAPICoversRoutes` keeps the router and the spec equal.
- **Request bodies:**
  - decoded with `httpx.DecodeJSON`: strict, so unknown fields give 422;
  - size-limited;
  - every field validated: type, range, length, enum and format.
- **Query parameters** are validated against allow-lists. Pagination is
  cursor based (`limit` from 1 to 100, opaque `cursor`), following
  [api-conventions.md](docs/api/api-conventions.md).
- **Errors to clients** are `*httpx.Error` values with stable codes in the
  envelope (ADR-0010). Anything else becomes a 500, and the cause is
  logged, never sent to the client. A new code goes in `httpx`, the spec
  enum and [error-codes.md](docs/api/error-codes.md).
- **Status codes** follow [api-conventions.md](docs/api/api-conventions.md):
  - 400 `invalid_request` for a malformed request;
  - 422 `validation_failed` for invalid fields;
  - 401 unauthenticated;
  - 403 forbidden;
  - 404 for a missing resource, and also for another account's resource,
    so nothing leaks;
  - 409 for state conflicts;
  - 429 for rate limits.
- **Idempotency.** Creating POSTs honour `Idempotency-Key` and are listed
  in `idempotentRoutes` (ADR-0015).

## 5. Database query and transaction safety

- Queries are parameterised. Dynamic identifiers use `pgx.Identifier`.
  Never build SQL from strings with user input.
- Each query is in the repository of the module that owns the table.
  Other modules use that module's interface.
- **Transactions:**
  - a state change, its audit record and the jobs it enqueues commit in
    **one** transaction;
  - no network calls (Agent, SMTP, payment provider) inside a transaction;
  - transactions are short.
- **Locks:**
  - a row that is read and then updated is locked (`FOR UPDATE`, or
    `FOR NO KEY UPDATE` where foreign keys allow it), or updated with a
    single conditional `UPDATE ... WHERE state = ...`;
  - when several rows or tables are locked, follow the documented lock
    order of the module (for example the comment at the top of
    `internal/vpn/service.go`) to avoid deadlocks;
  - queue claims use `FOR UPDATE SKIP LOCKED`.
- **Indexes.** New queries on large or growing tables have a supporting
  index. Check the plan with `EXPLAIN` when in doubt.
- **Migrations** ([migration policy](docs/database/migration-policy.md)):
  - a new numbered file with Up and Down; merged migrations are never
    edited;
  - expand and contract only;
  - constraints are named;
  - `routevpn_app` gets least-privilege grants (ADR-0022);
  - ledgers and the audit log stay append-only;
  - large-table indexes use `CREATE INDEX CONCURRENTLY` (`NO TRANSACTION`);
  - new constraints use `NOT VALID` and then `VALIDATE`;
  - documented in
    [schema-reference.md](docs/database/schema-reference.md).

## 6. Concurrency and race conditions

- Every goroutine has an owner and a stop condition (context or channel).
  It ends on shutdown, and its errors are handled.
- No shared mutable state without a mutex or channel. Maps written by more
  than one goroutine are a bug.
- **Check-then-act** on shared state, such as a balance, a device count, a
  card status or a peer slot, is done under a lock or as one conditional
  statement in the database. It is never done as a read and then a write
  in the application.
- Jobs and handlers that may run twice are idempotent: retries, redelivery
  after a crash, a double click, two workers.
- Valkey holds only data that is safe to lose (rate limits, caches,
  short-lived locks). Correctness never depends on it.
- Tests run with `-race` (`make test-race`, and CI). A test for concurrent
  behaviour actually runs things concurrently.

## 7. Performance and resource usage

- No N+1 queries in list endpoints. Lists are paginated with a bounded
  `limit`.
- Every external call has a timeout: database, Valkey, SMTP, payment
  provider, Agent.
- Bodies are closed (`bodyclose`), rows are closed and their error is
  checked (`sqlclosecheck`, `rowserrcheck`).
- No unbounded growth: queues, maps, channels, caches, goroutines, log
  volume per request. Retention is defined for new tables (ADR-0023).
- Expensive work, such as password hashing, card generation or reports, is
  bounded: concurrency limits, background jobs, or rate limits.
- Dashboard:
  - no request waterfalls where one query could serve;
  - polling intervals are justified;
  - large lists are paginated, not loaded whole.
- Say in the pull request when a change affects hot paths (authentication,
  connect, heartbeats, usage ingestion). Run the load test
  (`tests/load/`) when it matters.

## 8. Logging and monitoring

- `log/slog` with typed attributes and the request context
  (`InfoContext`). Never log secrets, tokens, codes, passwords, request or
  response bodies, or query strings. Redaction is a safety net, not a
  licence.
- Log levels:
  - `Error` for what an operator must act on;
  - `Warn` for degraded but handled conditions;
  - `Info` for state changes;
  - `Debug` for detail.
- Do not log the same failure at every layer.
- Privileged state changes are written to the audit log (ADR-0013) in the
  same transaction as the change.
- **Metrics:**
  - named `routevpn_<area>_<what>_<unit>`;
  - registered on the injected registry, never globally;
  - labels have bounded cardinality: no user IDs, emails or IPs.
- A failure an operator must notice gets an alert in
  `configs/prometheus/alerts.yml`, with a promtool unit test in
  `alerts_test.yml` (`make prom-check`), and a runbook entry where there is
  one.
- Health and readiness stay on the internal ops listener; never expose them
  publicly.

## 9. Backward compatibility

- **REST API v1 is additive only.** These need explicit approval and a new
  version:
  - removing or renaming fields;
  - new required inputs;
  - changed status codes or error codes;
  - changed semantics.
- **Agent protocol** (`api/proto`) changes are additive within v1, and
  field numbers are never reused. Run `make proto-check` (buf breaking
  against `main`). Agents in the field may be older than the Core.
- **Database:** the previous image must keep working against the new schema
  during a rollout, and the new image must work before data is migrated
  (expand/contract).
- **Configuration:**
  - renaming or removing a variable keeps the old name working for at least
    one release, or fails at startup with a clear message;
  - defaults do not change silently.
- **Stored data:** tokens, sealed card data and encrypted secrets written
  by one version stay readable by the next.

## 10. Production readiness

Before approving, the reviewer confirms (from the
[change-readiness skill](.claude/skills/change-readiness/SKILL.md) and
[CLAUDE.md](CLAUDE.md) §18):

- [ ] **CI green:**
  - Go: `fmt`, `vet`, staticcheck, golangci-lint, tests with `-race`, build;
  - web: lint, type check, tests, build, `check:api`;
  - Docker build and Trivy scan;
  - govulncheck and npm audit;
  - gitleaks;
  - migrations;
  - end-to-end.
- [ ] **Tests:** integration and migration tests were run, or the pull
  request says they were not.
- [ ] **API sync:** OpenAPI synced, `schema.d.ts` regenerated, error codes
  catalogued.
- [ ] **Migrations:** expand/contract safe, reversible, documented.
- [ ] **Permissions:** declared, with negative tests; no cross-user or
  cross-reseller access.
- [ ] **Secrets and config:** no secrets in code or logs; new configuration
  validated and documented.
- [ ] **Observability:** metrics and alerts where an operator must notice a
  failure.
- [ ] **Docs:** ADR, known limitations and both translations updated.
- [ ] **Deployment and rollback:** the steps in the description are
  complete. The previous image can be redeployed, or the description says
  why not.
