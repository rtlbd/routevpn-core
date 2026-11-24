# Plans

- **Status:** Planned (Phase 3). No code yet. The package boundary is reserved at `internal/plans`.
- **Purpose:** Define what a subscription grants.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Duration (days), device limit, bandwidth limit (bytes per period or unlimited), allowed node regions and tiers
- Price per currency (minor units, integer)
- Active/archived flag. Archived plans keep existing subscriptions valid.

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `plans`
- `plan_prices`

## Invariants and security rules

- Plans are never hard-deleted once referenced.
- Money is stored as integer minor units with an ISO-4217 code. Never floats.
- Subscriptions snapshot plan limits at activation, so editing a plan does not silently change existing contracts.

## API surface (planned)

- `GET /api/v1/plans`
- `GET/POST/PATCH /api/v1/admin/plans`

## Required tests

- limit snapshotting
- archived plan behaviour

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
