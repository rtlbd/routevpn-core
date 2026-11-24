# Notifications

- **Status:** Planned (Phase 6). No code yet. The package boundary is reserved at `internal/notifications`.
- **Purpose:** Tell users about things that matter.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Email through an SMTP or provider adapter
- Push notification provider interface (FCM adapter later)
- Templates: verification, password reset, expiry reminders (7d/1d), payment receipts, security alerts (new login, password changed, 2FA changes)
- Notification history with delivery status

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `notifications`

## Invariants and security rules

- Delivery is asynchronous through SendNotification jobs. Delivery failures never fail the triggering business transaction.
- Idempotency key per (user, template, subject entity), so reminders are not sent twice.
- Message bodies never contain secrets other than the intended single-use link.

## API surface (planned)

- `GET /api/v1/notifications`
- `PATCH /api/v1/notifications/{id} (read)`

## Background jobs

- SendNotification

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- dedup
- provider failure → retry → dead
- template rendering escapes user input

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
