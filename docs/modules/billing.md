# Billing

- **Status:** Implemented (Phase 6), in `internal/billing`.
- **Purpose:** Invoices and the append-only money ledger.
- **Design:** [ADR-0020](../architecture/architecture-decisions/0020-payment-provider-interface-and-ledgers.md).

## Money

- Every amount is an integer number of **minor units** (`bigint`) with an
  ISO 4217 currency code (`^[A-Z]{3}$`).
- `internal/platform/money` formats amounts for people, for example
  `BDT 300.00` or `JPY 1500`. Zero-decimal currencies are known to it.
- CHECK constraints bound every amount to ±10¹² minor units (wallets to
  10¹⁵), so no sum can overflow `bigint`.

## Invoices

`billing.CreatePlanInvoice` creates an invoice for one term of a plan, at
the plan's price in the requested currency:

- **Number.** Invoices get a sequential `number` (identity), shown on
  receipts.
- **Lines.** Line items (`invoice_lines`) are fixed at creation and
  append-only. A plan line records the plan and the term length bought.
- **Statuses.**

  | From | To | When |
  |---|---|---|
  | `open` | `paid` | a payment settled it |
  | `open` | `void` | the checkout failed or expired |
  | `void` | `paid` | a provider confirmed a payment after expiry: the money is real, so it is honoured |
  | `paid` | `refunded` | the payment was refunded in full |

  CHECK constraints keep `paid_at`, `voided_at` and `refunded_at`
  consistent with the status.

## Ledger (`transactions`)

- **Rows.** A row is one of two kinds:
  - `payment`: zero or positive, money received;
  - `refund`: negative, money returned.

  Each row references its invoice and payment.
- **Not the money that came in.** A plan bought with the customer's wallet
  has a `payment` row too (provider `wallet`), but its money came in
  earlier, with a top-up. Money received is the wallet top-ups plus the
  payments of other providers ([wallet.md](wallet.md#the-ledger)).
- **Append-only.** The `ledger_reject_change()` trigger rejects `UPDATE`,
  `DELETE` and `TRUNCATE`. A correction is a new row.
- **Once per payment.** `transactions_one_payment_uq` records each payment
  in the ledger at most once.
- **Actor.** `actor_id` is kept without a foreign key (as in `audit_logs`),
  so the ledger never depends on the actor's account row. It names the
  administrator who recorded, approved or refunded; it is null when the
  customer paid.

## Reconciliation

`billing.Reconcile` compares the ledger with invoices and payments.

**Per invoice:**
- every row is in the invoice's currency;
- open and void invoices have no payment row;
- paid and refunded invoices have exactly one;
- a refunded invoice nets to zero, and no invoice nets below zero.

**Per payment:**
- a `succeeded` or `refunded` payment has one `payment` row equal to
  `received_minor`, and `refund` rows summing to `−refunded_minor`;
- any other payment has no rows: `pending`, `failed`, `review`, and
  `returned`, which was never applied.

It returns every difference. The payments and wallet tests run it after every
scenario and expect none. One test also inserts a stray row and checks
that both levels report it.

## API

| Endpoint | Who |
|---|---|
| `GET /api/v1/invoices`, `GET /api/v1/invoices/{invoiceID}` | the customer (own invoices only; others' give `404`) |
| `GET /api/v1/transactions` | the customer (own rows) |
| `GET /api/v1/admin/invoices`, `GET /api/v1/admin/invoices/{invoiceID}` | `payments:read` |
| `GET /api/v1/admin/transactions` | `payments:read` |

Lists are newest first, at most 200 per page, paged with `before`. See the
[endpoint reference](../api/endpoint-reference.md#phase-6--payments-resellers-usage-notifications).

## Tests

`internal/payments/payments_test.go` covers:
- invoices;
- ledger rows;
- refunds (partial and full);
- reconciliation after each scenario.

The append-only triggers are tested in `migrations/schema_test.go`.
