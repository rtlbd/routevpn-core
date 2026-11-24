# IP Address Management

- **Status:** Planned (Phase 5). No code yet. The package boundary is reserved at `internal/ipam`.
- **Purpose:** Allocate unique tunnel addresses.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Per-node pools (CIDR, gateway, reserved ranges)
- IPv4 allocation now. The schema stores `inet` and family, so IPv6 pools are added without migration rework.
- Reservation (admin), allocation (provisioning), release (revocation, after a quarantine period)
- Allocation tracking linked to the peer

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `ip_pools`
- `ip_allocations`

## Invariants and security rules

- `UNIQUE (pool_id, address)` plus an exclusion constraint against overlapping pools on the same node. Duplicates are impossible at the database level.
- Allocation picks the lowest free address with `FOR UPDATE SKIP LOCKED` or an advisory lock per pool, inside the provisioning transaction.
- Released addresses are quarantined (for example 24h) before reuse, so stale configs cannot collide.
- Network, gateway and broadcast addresses are never allocated.

## API surface (planned)

- `GET/POST /api/v1/admin/ip-pools`

## Required tests

- concurrent allocation uniqueness
- pool exhaustion error
- quarantine
- IPv6 pool round-trip

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
