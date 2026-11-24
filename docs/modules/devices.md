# Device Management

- **Status:** Planned (Phase 3). No code yet. The package boundary is reserved at `internal/devices`.
- **Purpose:** Register client devices and their **public** keys, and enforce device limits.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Device registration (name, platform, app version, client-generated public key)
- Device limit from the active subscription's plan, enforced transactionally
- Public key rotation (new key → old peer revoked)
- Device revocation (triggers RevokePeer jobs)
- Status and last-active tracking (from authenticated API calls and session telemetry)
- Connection history (via sessions)

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `devices`
- `device_keys`

## Invariants and security rules

- **The Core never receives or stores client private keys** ([ADR-0007](../architecture/architecture-decisions/0007-client-generated-keys.md)).
- Public keys: 32-byte Curve25519, base64, unique across active devices, low-order points rejected.
- Device count check and insert happen in one transaction with `SELECT … FOR UPDATE` on the subscription row, so concurrent registrations cannot exceed the limit.

## API surface (planned)

- `GET/POST /api/v1/devices`
- `GET/PATCH/DELETE /api/v1/devices/{id}`
- `POST /api/v1/devices/{id}/keys`

## Background jobs

- RevokePeer (on revoke or key rotation)

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- concurrent registration at the limit
- invalid and low-order key rejection
- revocation enqueues RevokePeer atomically

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
