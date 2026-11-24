# Billing

- **Status:** Planned (Phase 6). No code yet. The package boundary is reserved at `internal/billing`.
- **Purpose:** Keep the financial record: invoices and transactions.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Invoices with line items (plan, period, amount, tax placeholder)
- Transactions as an append-only ledger (charge, refund, adjustment, reseller credit/debit)
- Refund-ready: refunds are new negative transactions referencing the original

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `invoices`
- `invoice_lines`
- `transactions`

## Invariants and security rules

- Ledger rows are immutable. Corrections are new rows.
- Sum of transactions per invoice equals the invoice settlement state (enforced in the service and checked by a reconciliation query).
- Integer minor units everywhere.

## API surface (planned)

- `GET /api/v1/transactions`
- `GET /api/v1/invoices/{id}`
- `GET /api/v1/admin/transactions`

## Required tests

- ledger balance invariants
- refund flows

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
