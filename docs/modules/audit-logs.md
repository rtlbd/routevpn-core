# Audit Logging

- **Status:** Planned (Phase 2). No code yet. The package boundary is reserved at `internal/audit`.
- **Purpose:** Keep an attributable, tamper-evident record of security-relevant actions.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Events: authentication (login, failures, logout, refresh reuse), admin actions, subscription changes, device revocations, node changes, provisioning events, payment events, security events
- Fields: actor (user, staff, system, node), action, target type and ID, request and correlation IDs, client IP, user agent, before/after (redacted), timestamp
- Hash chain: `hash = SHA-256(prev_hash || canonical_json(record))`. A verification job reports breaks.

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `audit_logs`

## Invariants and security rules

- Written in the same transaction as the change it records.
- The application DB role gets INSERT and SELECT only on `audit_logs` (no UPDATE or DELETE), enforced with GRANTs in Phase 7 hardening plus a trigger that rejects UPDATE and DELETE.
- Sensitive fields are redacted before persistence.

## API surface (planned)

- `GET /api/v1/admin/audit-logs (filter by actor, target, action, time)`

## Background jobs

- (periodic) audit chain verification

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- chain verification detects modification
- UPDATE/DELETE rejected
- events emitted for each audited action

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
