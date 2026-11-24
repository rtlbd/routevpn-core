# Reseller Management

- **Status:** Planned (Phase 6). No code yet. The package boundary is reserved at `internal/reseller`.
- **Purpose:** Let partners sell RouteVPN to their own customers.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Reseller accounts (a user with the reseller role plus a reseller record)
- Customers linked to a reseller
- Wallet with balance (minor units) and append-only wallet transactions
- Package assignment (which plans a reseller may sell, at what price)
- Commission calculation (percentage or fixed, recorded as ledger entries)
- Reseller activity logs (via audit)

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `resellers`
- `reseller_wallets`
- `reseller_transactions`
- `reseller_plans`

## Invariants and security rules

- The wallet balance is derived from, or reconciled against, `reseller_transactions`. Updates use `SELECT … FOR UPDATE`, and `CHECK (balance >= 0)` unless credit is allowed.
- A reseller can read and modify only their own customers.

## API surface (planned)

- `GET /api/v1/reseller/customers`
- `POST /api/v1/reseller/customers`
- `GET /api/v1/reseller/wallet`
- `GET /api/v1/admin/resellers`

## Required tests

- concurrent debits never overdraw
- scope isolation
- commission math

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
