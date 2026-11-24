# Vouchers

- **Status:** Planned (Phase 6). No code yet. The package boundary is reserved at `internal/vouchers`.
- **Purpose:** Prepaid codes that activate or extend subscriptions.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Batch generation (count, plan, expiry, reseller owner)
- Codes: 128-bit random, Crockford base32 with check digit, stored as a hash plus a short display prefix
- Activation and redemption history
- Expiration

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `voucher_batches`
- `vouchers`
- `voucher_redemptions`

## Invariants and security rules

- Single redemption under concurrency: `UPDATE vouchers SET redeemed_at=now() WHERE id=$1 AND redeemed_at IS NULL` must affect exactly one row, plus `UNIQUE(voucher_id)` on redemptions.
- Redemption attempts are rate limited per account and per IP (code guessing).
- Plaintext codes are shown once at generation and never stored.

## API surface (planned)

- `POST /api/v1/vouchers/redeem`
- `POST /api/v1/admin/voucher-batches`
- `GET /api/v1/admin/voucher-batches/{id}`

## Required tests

- parallel redemption of the same code (exactly one wins)
- expired code
- brute-force limits

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
