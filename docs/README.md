# RouteVPN Core — Documentation Index

This directory holds all of the project's documentation. The repository root
`README.md` is only a pointer to this page.

**Current phase:** Phases 1–8 are implemented; production readiness is not
claimed. See [roadmap/implementation-plan.md](roadmap/implementation-plan.md)
and [roadmap/known-limitations.md](roadmap/known-limitations.md).

Status legend used throughout: **Implemented** (code and tests exist),
**Planned (Phase N)** (design only, no code yet).

## Start here

| Document | Purpose |
|---|---|
| [project-overview.md](project-overview.md) | What RouteVPN Core is, scope, and current status |
| [requirements.md](requirements.md) | Functional and non-functional requirements |
| [development/development-setup.md](development/development-setup.md) | Run the stack and tests locally |
| [roadmap/implementation-plan.md](roadmap/implementation-plan.md) | Phased plan and the report of each phase |
| [roadmap/known-limitations.md](roadmap/known-limitations.md) | What does not exist yet, and known risks |

## Architecture

- [architecture/system-architecture.md](architecture/system-architecture.md): components, boundaries, code layout
- [architecture/control-plane.md](architecture/control-plane.md): Core ↔ Agent ↔ 3x-ui ↔ AmneziaWG control model
- [architecture/data-flow.md](architecture/data-flow.md): request, job and provisioning flows (sequence diagrams)
- [architecture/security-architecture.md](architecture/security-architecture.md): trust zones and controls
- [architecture/deployment-architecture.md](architecture/deployment-architecture.md): containers, networks, topology
- [architecture/architecture-decisions/](architecture/architecture-decisions/README.md): ADR log
- [architecture/repository-assessment.md](architecture/repository-assessment.md): point-in-time review (Dec 2026): documentation drift, technical debt, gaps

## Dashboard

- [dashboard/design-system.md](dashboard/design-system.md): tokens, components and patterns of `web/` as implemented
- [dashboard/ux-assessment.md](dashboard/ux-assessment.md): module coverage, UX findings and the ordered redesign proposals

## Modules

| Module | Status |
|---|---|
| [auth.md](modules/auth.md) | **Implemented** (Phase 2) |
| [users.md](modules/users.md) | **Implemented** (Phase 2) |
| [admin-rbac.md](modules/admin-rbac.md) | **Implemented** (Phase 2; business permissions Phase 6) |
| [audit-logs.md](modules/audit-logs.md) | **Implemented** (Phase 2) |
| [plans.md](modules/plans.md) | **Implemented** (Phase 3) |
| [subscriptions.md](modules/subscriptions.md) | **Implemented** (Phase 3; purchased terms through `Fulfil`, Phase 6) |
| [devices.md](modules/devices.md) | **Implemented** (Phase 3; last-seen tracking Phase 5) |
| [nodes.md](modules/nodes.md) | **Implemented** (Phase 4; server list and engine info Phase 5) |
| [scheduler.md](modules/scheduler.md) | **Implemented** (Phase 5) |
| [ipam.md](modules/ipam.md) | **Implemented** (Phase 5) |
| [vpn-provisioning.md](modules/vpn-provisioning.md) | **Implemented** (Phase 5) |
| [engine-settings.md](modules/engine-settings.md) | **Implemented** (ADR-0035; the Agent side in `routevpn-agent`, not yet released; run with the Core in the Agent's end-to-end test) |
| [app-info.md](modules/app-info.md) | **Implemented** (ADR-0038: the links and texts the mobile apps show; ADR-0050: the notice and banner on their login screen; ADR-0051: the banner on their main screen; ADR-0053: the FAQ, privacy policy and terms; API and dashboard page `/admin/app-info`) |
| [backups.md](modules/backups.md) | **Implemented** (ADR-0042: backups, off-host destinations and restores from `/admin/backups`, carried out by the backup runner on the database host) |
| [sessions.md](modules/sessions.md) | **Implemented** (Phase 5) |
| [usage.md](modules/usage.md) | **Implemented** (Phase 6) |
| [billing.md](modules/billing.md) | **Implemented** (Phase 6) |
| [payments.md](modules/payments.md) | **Implemented** (Phase 6; interface and manual payments, no real provider) |
| [wallet.md](modules/wallet.md) | **Implemented** (ADR-0054: customers' prepaid balance; top-ups approved by staff; ADR-0055: automatic renewal from it) |
| [reseller.md](modules/reseller.md) | **Implemented** (Phase 6) |
| [cards.md](modules/cards.md) | **Implemented** (scratch cards and the card manager; replaced vouchers, ADR-0032) |
| [notifications.md](modules/notifications.md) | **Implemented** (Phase 6; e-mail only) |
| [monitoring.md](modules/monitoring.md) | **Implemented** (foundation: health, metrics, logging, job queue) |

## Database

- [database/database-design.md](database/database-design.md): principles and conventions
- [database/er-diagram.md](database/er-diagram.md): current and planned ER diagrams
- [database/schema-reference.md](database/schema-reference.md): every table, column and constraint, by migration
- [database/migration-policy.md](database/migration-policy.md): how migrations are written, reviewed and applied

## API

- [api/openapi.yaml](api/openapi.yaml): OpenAPI 3.2.1 spec ([ADR-0033](architecture/architecture-decisions/0033-openapi-3-2.md); copy of `api/openapi/openapi.yaml`; kept in sync by test)
- [api/api-conventions.md](api/api-conventions.md): envelopes, pagination, idempotency, versioning
- [api/authentication.md](api/authentication.md): token model, sign-in and refresh flows, revocation semantics
- [api/error-codes.md](api/error-codes.md): error code catalogue
- [api/reference/README.md](api/reference/README.md): every endpoint with
  parameters, request and response examples and errors, generated from the
  spec (`make api-docs`)
- [api/endpoint-reference.md](api/endpoint-reference.md): hand-written
  walkthroughs and access requirements

## Agent gRPC protocol

- [grpc/agent-protocol.md](grpc/agent-protocol.md): service contract (v1: enrolment, renewal, heartbeats implemented)
- [grpc/node-registration.md](grpc/node-registration.md): node enrolment and identity
- [grpc/command-reference.md](grpc/command-reference.md): command semantics and idempotency

## Security

- [security/threat-model.md](security/threat-model.md)
- [security/secrets-management.md](security/secrets-management.md)
- [security/token-security.md](security/token-security.md)
- [security/certificate-management.md](security/certificate-management.md)
- [security/security-checklist.md](security/security-checklist.md)

## Operations

- [operations/installation.md](operations/installation.md)
- [operations/configuration.md](operations/configuration.md): every environment variable
- [operations/pki.md](operations/pki.md): Core ↔ Agent PKI runbook (root, issuing CA, gateway certificate, rotation)
- [operations/key-rotation.md](operations/key-rotation.md): rotating `AUTH_TOTP_ENCRYPTION_KEY` (TOTP secrets and scratch cards)
- [operations/deployment.md](operations/deployment.md)
- [operations/ci-deploy.md](operations/ci-deploy.md): a release tag deploys the Core over SSH; one-time host bootstrap (ADR-0037)
- [operations/node-setup.md](operations/node-setup.md): adding a node with one command (ADR-0030)
- [operations/backup-restore.md](operations/backup-restore.md)
- [operations/disaster-recovery.md](operations/disaster-recovery.md)
- [operations/high-availability.md](operations/high-availability.md): the HA overlay, failover and rebuild runbook, drill results
- [operations/monitoring.md](operations/monitoring.md)
- [operations/troubleshooting.md](operations/troubleshooting.md)

## Development and testing

- [development/development-setup.md](development/development-setup.md)
- [development/coding-standards.md](development/coding-standards.md)
- [development/testing-strategy.md](development/testing-strategy.md)
- [development/git-workflow.md](development/git-workflow.md)
- [development/contribution-guide.md](development/contribution-guide.md), with [CONTRIBUTING.md](../CONTRIBUTING.md) and [CODE_REVIEW.md](../CODE_REVIEW.md) at the repository root
- [development/branch-protection.md](development/branch-protection.md): required checks and the GitHub settings for `main` (manual)
- [development/claude-code-workflow.md](development/claude-code-workflow.md): Claude Code skills, agents, multi-agent feature workflow, optional official plugins
- [testing/unit-testing.md](testing/unit-testing.md)
- [testing/integration-testing.md](testing/integration-testing.md)
- [testing/load-testing.md](testing/load-testing.md)
- [testing/security-testing.md](testing/security-testing.md)

## Roadmap

- [roadmap/implementation-plan.md](roadmap/implementation-plan.md)
- [roadmap/milestones.md](roadmap/milestones.md)
- [roadmap/known-limitations.md](roadmap/known-limitations.md)

## Documentation rules

1. All detailed documentation lives in `docs/`. Nowhere else.
2. Update the relevant document in the same change that alters behaviour,
   configuration, schema or API. Stale documentation counts as a defect.
3. Every schema change gets an entry in `database/schema-reference.md`.
4. Every significant architectural decision gets an ADR.
5. `api/openapi/openapi.yaml` is the canonical spec. Run `make openapi-sync`
   to refresh `docs/api/openapi.yaml` and `make api-docs` to regenerate
   `docs/api/reference/`. A test fails if any of them differ, or if the
   spec and the router disagree.
6. Use Mermaid for diagrams.
