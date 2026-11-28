# Plans

- **Status:** Implemented (Phase 3). Code: `internal/plans`.
- **Purpose:** Define what a subscription grants.

## Model

A plan has a stable `code` (`^[a-z0-9][a-z0-9-]{1,49}$`), a display `name`
and `description`, and the entitlement it grants:

| Field | Meaning | Range |
|---|---|---|
| `duration_days` | length of one subscription period | 1–3660 |
| `device_limit` | maximum active devices | 1–100 |
| `bandwidth_limit_bytes` | data per subscription period; `null` = unlimited | > 0 |
| `tier` | node tier for node selection: the node must list it in its `tiers` (since Phase 8, [ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md)) | `^[a-z][a-z0-9_-]{0,31}$`, default `standard` |
| `allowed_regions` | regions such as `sg`, `us-east`; empty = every region (enforced by the scheduler since Phase 5) | ≤ 50, normalised, sorted, unique |
| `prices` | one integer amount in minor units per ISO 4217 currency | ≤ 20 currencies, 0–10¹² |
| `public` | listed in the public catalogue | default `true` |
| `status` | `active` or `archived` | |
| `sort_order` | catalogue order | −1000…1000 |

Money is always integer minor units (cents, paisa) with a currency code,
never a float. Inputs are normalised (codes and currencies change case,
regions are de-duplicated and sorted) and validated in Go; the database
repeats every rule as a CHECK constraint
([schema-reference.md](../database/schema-reference.md#00007_plans)).

## Rules

- **Never deleted.** There is no delete endpoint, and subscriptions reference
  plans with `ON DELETE RESTRICT`. Retire a plan by archiving it.
- **Archived** plans leave the catalogue and cannot be granted; existing
  subscriptions on them stay valid. Restoring (`status: active`) makes them
  available again.
- **Snapshots.** A subscription copies the plan's code, name, duration,
  device limit, bandwidth limit, tier and regions when it is activated.
  Editing a plan therefore never changes an existing contract (tested). The
  grant reads the plan `FOR SHARE`, so an edit cannot interleave with the
  snapshot.
- Bandwidth enforcement needs the usage ledger (Phase 6). Allowed regions
  are enforced by the scheduler (Phase 5), and so are tiers since Phase 8:
  a subscription is placed only on nodes that serve its tier.

## API

| Endpoint | Access |
|---|---|
| `GET /api/v1/plans` | public (active, public plans; no internal fields) |
| `GET /api/v1/admin/plans`, `GET /api/v1/admin/plans/{id}` | `plans:read` (all plans) |
| `POST /api/v1/admin/plans` (Idempotency-Key) | `plans:write` |
| `PATCH /api/v1/admin/plans/{id}` (fields, `prices` replaces the list, `status`, `bandwidth_limit_bytes: null` = unlimited) | `plans:write` |

## Audit

`admin.plan_created`, `admin.plan_updated` (names of the changed fields).

## Tests

`internal/plans/plans_test.go`: validation of every field, normalisation,
duplicate codes, catalogue filtering, archive and restore, price
replacement, authorization. Snapshot behaviour:
`internal/subscriptions` `TestGrantSnapshotAndHistory`.
