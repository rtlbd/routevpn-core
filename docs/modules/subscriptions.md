# Subscriptions

- **Status:** Planned (Phase 3). No code yet. The package boundary is reserved at `internal/subscriptions`.
- **Purpose:** Track entitlement to VPN service over time.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Activation (from verified payment, voucher redemption or admin grant)
- Renewal (extends from max(now, current_end))
- Expiry (ExpireSubscription job → peers revoked)
- Suspension and reactivation, cancellation (at period end or immediate)
- Full history of state changes

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `subscriptions`
- `subscription_history`

## Invariants and security rules

- **Subscription status is never taken from the client.** It derives only from server-side records.
- At most one active subscription per user (partial unique index).
- Every state change writes `subscription_history` and an audit record in the same transaction.
- Expiry is idempotent: re-running ExpireSubscription is a no-op.

## API surface (planned)

- `GET /api/v1/subscriptions`
- `GET /api/v1/subscriptions/current`
- `POST /api/v1/admin/subscriptions`
- `POST /api/v1/admin/subscriptions/{id}/suspend|cancel|extend`

## Background jobs

- ExpireSubscription (scheduled per subscription end)
- SendNotification (expiry reminders)

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- state machine transitions
- renewal arithmetic
- expiry triggers revocation
- double activation from a duplicate payment webhook

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
