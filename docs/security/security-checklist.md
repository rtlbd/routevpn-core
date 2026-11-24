# Security Checklist

Use this for every pull request, and fully before each release. Items marked
✅ are enforced by code or tests as of Phase 1.

## Every change

- [ ] No secrets, tokens, private keys or real customer data in code, tests, fixtures or docs
- [ ] New config secrets use `config.Secret` and support `_FILE`
- [ ] New log attributes contain no sensitive values (redaction is a safety net, not a licence)
- [ ] SQL is parameterised. Dynamic identifiers use `pgx.Identifier`.
- [ ] Input is validated (strict JSON decoding, field validation, limits)
- [ ] Every new endpoint declares auth and permission requirements in OpenAPI and code, with a negative (forbidden) test
- [ ] Errors returned to clients are `httpx.Error` values with safe messages
- [ ] New background work is idempotent and uses the durable queue
- [ ] New dependencies are justified, maintained and pinned. govulncheck is clean.
- [ ] Docs updated (threat model if a boundary changed)

## Platform (Phase 1)

- ✅ Containers run as non-root, read-only, with capabilities dropped and `no-new-privileges`
- ✅ Distroless runtime image, Trivy scan in CI (fails on fixable HIGH/CRITICAL)
- ✅ govulncheck in CI, `go mod verify`, Dependabot for Go, Docker and Actions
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
- ✅ CI uses least-privilege `permissions: contents: read`, no secrets, `persist-credentials: false`

## Before production (Phase 7 gate)

- [ ] Penetration test / external review
- [ ] Separate DB roles: migration owner vs. application (no DDL, audit append-only)
- [ ] TLS to PostgreSQL if not co-located. Valkey ACL file instead of command-line password.
- [ ] Backups encrypted and restore tested ([backup-restore.md](../operations/backup-restore.md))
- [ ] Certificate expiry alerting
- [ ] Incident response runbook and on-call
- [ ] GitHub Actions pinned to commit SHAs. Branch protection with required checks.
