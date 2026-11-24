# Usage & Statistics

- **Status:** Planned (Phase 6). No code yet. The package boundary is reserved at `internal/usage`.
- **Purpose:** Account for traffic per peer, device, user and node.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- CollectUsage jobs pull per-peer cumulative counters (rx/tx) with a counter epoch
- `usage_snapshots` holds raw observations. `usage_ledger` holds append-only deltas.
- Daily and monthly aggregates (materialised tables refreshed by jobs)
- Bandwidth limit enforcement (plan limit reached → peer suspended via RevokePeer, notification)

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `usage_snapshots`
- `usage_ledger`
- `usage_daily`
- `usage_monthly`

## Invariants and security rules

- Counter reset handling: if the epoch changes or the counter decreases, the delta is the new value (counted from zero), never negative.
- 64-bit unsigned rollover is treated as a reset.
- Deltas are idempotent on `(peer_id, epoch, sample_seq)`, so redelivered reports never double count.
- Ledger rows are immutable.

## API surface (planned)

- `GET /api/v1/usage`
- `GET /api/v1/vpn/statistics`
- `GET /api/v1/admin/usage`

## Background jobs

- CollectUsage

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- reset, restart and rollover cases (table-driven)
- duplicate report
- aggregation correctness

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
