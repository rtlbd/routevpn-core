# VPN Sessions

- **Status:** Planned (Phase 5). No code yet. The package boundary is reserved at `internal/sessions`.
- **Purpose:** Record when devices are actually connected.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Session creation on the first handshake observed after inactivity
- Status (`connected | idle | disconnected`) from latest-handshake age (WireGuard re-handshakes about every 2 minutes during traffic, so idle is above 3 minutes and disconnected is above a configurable timeout)
- Duration, last handshake, node and device association
- Explicit disconnect API (user intent) plus telemetry-based closure

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `vpn_sessions`

## Invariants and security rules

- Connection state comes from engine telemetry (handshake time), never from provisioning success or client claims.
- At most one open session per peer (partial unique index).

## API surface (planned)

- `GET /api/v1/vpn/sessions`
- `GET /api/v1/admin/sessions`

## Background jobs

- CleanupExpiredSessions

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- handshake → session open
- timeout → closed
- node restart

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
