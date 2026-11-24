# Payments

- **Status:** Planned (Phase 6). No code yet. The package boundary is reserved at `internal/payments`.
- **Purpose:** Accept payments through external providers and verify them server-side.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Provider adapter interface: `CreateCheckout`, `VerifyWebhook`, `FetchPayment`, `Refund`
- Payment records with a provider reference and status (`pending → succeeded|failed|refunded`)
- Webhook endpoint with signature verification and idempotent processing (ProcessPayment job)

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `payments`
- `payment_events`

## Invariants and security rules

- **A payment is never marked successful because the client says so.** Only a verified provider webhook or a server-side provider API lookup can do that.
- Webhooks are deduplicated by provider event ID (unique constraint).
- Provider amount and currency must equal the expected amount, otherwise the payment goes to manual review.
- Webhook signing secrets are loaded via `_FILE` secrets and never logged.

## API surface (planned)

- `POST /api/v1/payments (create checkout)`
- `GET /api/v1/payments/{id}`
- `POST /api/v1/payments/webhooks/{provider} (unauthenticated, signature-verified)`

## Background jobs

- ProcessPayment

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- forged webhook rejected
- duplicate webhook idempotent
- amount mismatch
- client-side status ignored

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
