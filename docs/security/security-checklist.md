# Security Checklist

Use this for every pull request, and fully before each release. Items marked
✅ are enforced by code or tests (Phases 1–8 are implemented).

## Every change

- [ ] No secrets, tokens, private keys or real customer data in code, tests, fixtures or docs
- [ ] New config secrets use `config.Secret` and support `_FILE`
- [ ] New log attributes contain no sensitive values (redaction is a safety net, not a licence)
- [ ] SQL is parameterised. Dynamic identifiers use `pgx.Identifier`.
- [ ] Input is validated (strict JSON decoding, field validation, limits)
- [ ] Node gateway code that accepts Agent messages compares every `node_id` with the certificate identity, filters every peer update by the node, guards gateway writes by the node's stream marker, bounds batch sizes and request rates, cuts node-reported text before storing it and never logs it at info level, and uses only fixed metric label values (ADR-0048 revision sync)
- [ ] Agent-triggered expensive operations (snapshots) are rate-limited in the database, so the limit holds across streams, reconnects and gateway replicas
- [ ] Code that creates fleet installations holds the entitlement rows FOR SHARE, then the node's `vpn_node_sync` row FOR KEY SHARE, in a bounded transaction (`boundFleetTx`), creates nothing before the node's first snapshot or within 10 minutes of its joining sync, and every revocation path (user, device, key, subscription, data limit) also catches fleet installations created concurrently: no `created_at` cut-off for fleet rows, and a follow-up device job.
- [ ] `agent.proto` `Peer` carries no user, device, account or plan identifier; fleet profile responses carry no private key or node ID, answer every refusal with the same `404`, never allocate, are rate-limited failing closed, and are sent `private, no-store` with `Vary: Authorization`.
- [ ] A fleet address is allocated only on a fleet connect, within the per-account cap, and released only when the device has no provisioning, active or revoking installation; quarantined addresses go back only to the same account; `.0.0`, `.0.1`, `.255.254` and `.255.255` are never allocated.
- [ ] A node holds fleet installations only when an operator opted it in (`fleet_enabled`, audited).
- [ ] Fleet periodic work uses bounded batches; heavy gauge queries run in their own periodic task, not in a request or under the reconciler's advisory lock, and are linear in devices and installations (no scan per device and node pair).
- [ ] Agent: the engine-free (renewal) path changes only generation and `not_after`; every write of a desired record maintains the expiry index; every store write invalidates the cached digest or is listed as digest-neutral.
- [ ] Logs and metric labels never carry a device's fleet address, public key or `not_after`.
- [ ] Events from nodes are rate-limited per node, across its streams, in units of the work they cause (results, not messages; drop and count the excess); repeated results are idempotent and write nothing; an Agent's protocol violation, including an answer that claims no progress (a cursor or a chunk count that does not move), is counted and backed off, never turned into extra work; only real progress of the node (a recorded cursor, a committed snapshot) resets the resume backoff, and starting new work (a fresh transfer) never counts as progress; leaving and rejoining (membership changes) never resets an expensive-operation limit; revocations still go out (bounded) while backing off, and pending revocations alert on every path (sync and mailbox)
- [ ] Every new endpoint declares auth and permission requirements in OpenAPI and code, with a negative (forbidden) test
- [ ] Client address and location reach records only through `internal/origin` (ADR-0049), never logs, errors or metric labels; new personal data has a bounded retention, is erased with the account, and is named in the public texts (landing page, location notes) in both languages
- [ ] Staff reads of another account's personal data (addresses, locations, histories) apply the privilege hierarchy (`checkTarget` / the users module's check), as sessions do
- [ ] A change to a hashed canonical form (the audit chain) keeps the previous release's verifier working, or is switched on separately after the release (`AUDIT_RECORD_LOCATION`)
- [ ] Code that confirms an e-mail address, signs in or writes credentials keeps the rules of `internal/auth/claim.go` (ADR-0031, amendment of 2026-12-13): proof of the mailbox (a code, a link) is not proof of who set the account up; the `users` row is locked first; and what was verified before the transaction (the password hash, the caller's session) is checked again under that lock
- [ ] A new reseller endpoint is a row in `resellerRoutes`; it names a scope only when an API key may use it (ADR-0052), money it spends goes through `checkSpend`, its answer never holds the number of an activated card, and a key gets only the numbers of cards it bought
- [ ] A new long-lived credential is revoked by a password reset (`auth.PasswordResetHook`)
- [ ] Errors returned to clients are `httpx.Error` values with safe messages
- [ ] New background work is idempotent and uses the durable queue
- [ ] New dependencies are justified, maintained and pinned. govulncheck is clean.
- [ ] Docs updated (threat model if a boundary changed)

## Platform

- ✅ Containers run as non-root, read-only, with capabilities dropped and `no-new-privileges`
- ✅ Distroless runtime image, Trivy scan in CI (fails on fixable HIGH/CRITICAL)
- ✅ govulncheck and npm audit (`web/`) in CI, `go mod verify`, Dependabot for Go, npm, Docker and Actions
- ✅ Structured logs with redaction. No query strings in API or Nginx access logs (e2e leak probe in CI).
- ✅ Security headers on all responses. `server_tokens off`.
- ✅ Client IP from `X-Forwarded-For` only via trusted proxies
- ✅ Request and correlation ID validation (no header or log injection)
- ✅ Body size limits, timeouts, per-IP edge rate limiting
- ✅ Internal endpoints (`/readyz`, `/metrics`) not exposed publicly
- ✅ Readiness and errors do not disclose internals
- ✅ Production config validation (Valkey password, DB TLS unless waived, https CORS only)
- ✅ Migrations: rollback guarded in production
- ✅ gosec (via golangci-lint) and secret scanning of the full git history (gitleaks) in CI
- ✅ No application container shares a Docker network with Alertmanager, whose API has no login: only Prometheus does (`alerting`, internal in production), and Mailpit on `alert-egress` in development; `make compose-config` fails otherwise
- ✅ CI uses least-privilege `permissions: contents: read`, no secrets, `persist-credentials: false`; the workflow files are linted (actionlint)

## Before production (Phase 7 gate)

Status after Phase 7. Ticked items are implemented and tested; unticked ones
are open.

- [ ] **Penetration test or external review.** Not done: it needs a third
  party. Phase 7 ran an independent **internal** white-box review
  ([security-testing.md](../testing/security-testing.md#phase-7-hardening))
  and added an OWASP ZAP baseline workflow (`dast.yml`), which runs daily
  (first run 2026-11-30).
- [x] **Separate database roles.** A migration owner and an application
  role (no DDL, append-only tables INSERT/SELECT only). Refused in
  production otherwise
  ([ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md)).
- [x] **TLS to PostgreSQL, and a Valkey ACL file.** Production requires
  `sslmode=verify-full`/`verify-ca` unless explicitly co-located, which was
  tested against a TLS-only server. Valkey uses an ACL file with a hashed
  password and no dangerous commands except `INFO`, which the System page
  reads (ADR-0044).
- [x] **Backups encrypted and the restore tested.** `scripts/backup.sh`
  (age) and `scripts/restore.sh`, drilled
  ([backup-restore.md](../operations/backup-restore.md#testing)).
- [ ] **Certificate expiry alerting.** Node gateway certificates: alerted.
  The edge (Nginx) certificate needs an external probe, which is not
  included.
- [ ] **Incident response.** The runbook is written
  ([incident-response.md](../operations/incident-response.md)); an on-call
  rota is an organisational step.
- [ ] **GitHub.** Actions are pinned to commit SHAs (done). Branch
  protection with required checks needs a plan that offers it for private
  repositories; the ruleset and settings are ready in
  [branch-protection.md](../development/branch-protection.md).
