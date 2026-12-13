---
name: security-review-routevpn
description: Project-specific security review for RouteVPN Core changes — authentication and token flows, RBAC permissions and MFA, per-user and per-reseller isolation, audit logging, secrets and configuration, logging leaks, node/Agent trust boundaries, dashboard CSP and token storage, dependency hygiene. Use when reviewing a diff or designing anything that touches auth, permissions, money, customer data, nodes or secrets. Complements the built-in /security-review command with this repository's threat model.
---

# Security review (RouteVPN)

## Purpose
Find the vulnerabilities that matter in this system — broken authorisation,
cross-tenant access, token or key leakage, trust in node or client input —
and check them against the documented threat model.

## When to use
Before merging changes to `internal/auth`, `internal/admin`, any handler,
any query filtered by owner, payments/reseller/cards, `internal/app/nodegw`,
config/secrets, logging, `configs/nginx`, or `web/src/api|auth`.

## Project context
- Threat model with threat IDs and accepted risks:
  `docs/security/threat-model.md`; architecture: `docs/architecture/security-architecture.md`;
  checklist: `docs/security/security-checklist.md`; tokens:
  `docs/security/token-security.md`; secrets: `docs/security/secrets-management.md`.
- ADRs: 0011 (per-request session validation), 0012 (enumeration-safe flows),
  0013 (hash-chained audit), 0022 (DB roles), 0029 (web cookie transport, CSP),
  0031 (scratch cards, e-mail codes).

## Required workflow
1. Map the change to trust boundaries: Internet→Nginx→API, staff→admin API,
   reseller→reseller API, node→gateway, worker→mailbox, browser→SPA.
2. For each new/changed operation answer: who may call it, what do they own,
   what does the service re-check, what is audited, what is logged.
3. Walk the checklist below; read the code, do not trust names.
4. Look for a matching threat ID; if the change alters a boundary, update the
   threat model.
5. Report findings with file:line, a concrete exploit scenario, severity and
   a fix. Do not report style issues as security issues.

## Checks
**Authentication & sessions**
- Access JWT 15 min; refresh rotation with reuse detection; sessions checked in
  the DB per request (suspension/revocation immediate).
- Staff endpoints under `RequireMFA`; enumeration-safe responses for
  login/registration/recovery (ADR-0012); rate limits intact (`internal/auth/limits.go`).

**Authorisation & isolation**
- Admin routes only via `adminRoutes()` with a permission; the service checks
  again and respects the privilege hierarchy (role assignment escalation guards).
- Customer endpoints filter by the principal's user ID; other users'
  resources answer `404`. Reseller endpoints act only on invited customers
  and their own wallet; lock order preserved.
- No IDOR via path/body IDs; list filters cannot widen scope.

**Data & secrets**
- Secrets via `config.Secret` + `_FILE`; never in code, tests, fixtures,
  logs, audit metadata, error messages or the SPA bundle.
- No private VPN keys accepted from clients; Core-generated device keys
  only sealed at rest, wiped on revocation, readable only by their owner
  (ADR-0034); enrolment tokens and card numbers only hashed/sealed at rest.
- Money changes go through ledgers (append-only) in a transaction with audit.

**Input & output**
- Strict JSON decoding, explicit limits, parameterised SQL.
- Errors are `httpx.Error` with safe messages; no internals in 500s.
- Logs carry no query strings, bodies, tokens or passwords (CI greps for leaks).

**Nodes**
- Results/events bound to the authenticated node; cross-node data dropped;
  Agent input validated (threat model A10–A12 are accepted risks — do not widen them).

**Web**
- Tokens never in storage; CSP unchanged or tightened; no inline scripts or
  remote origins; no `dangerouslySetInnerHTML`.

**Supply chain**
- New dependencies justified and pinned; `make vuln` (govulncheck) and
  `npm audit` reviewed; Actions pinned to SHAs; images by digest.

## Quality checklist
- [ ] Each new endpoint has a forbidden/unauthenticated test and a
      cross-user (or cross-reseller) test
- [ ] Audit events for privileged state changes
- [ ] Threat model / security checklist updated if a boundary moved
- [ ] No new secret material in the diff (`make gitleaks` if Docker is available)

## Validation
`make golangci-lint` (gosec), `make vuln`, `make gitleaks`, targeted negative
tests with `make test-race` / `make test-integration`. The built-in
`/security-review` command can be run on the branch diff as a second pass.

## Common mistakes
- Trusting the dashboard hiding a button as authorisation.
- Returning `403` (existence leak) where the convention is `404`.
- Logging a struct that contains a token or e-mail code.
- Granting a new permission to `support` by default without review.
