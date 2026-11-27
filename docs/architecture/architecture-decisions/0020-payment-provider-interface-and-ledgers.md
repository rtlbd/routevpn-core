# ADR-0020: Payment provider interface, server-side confirmation and append-only ledgers

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Phase 6 adds payments, invoices, vouchers and reseller wallets. Several
forces apply:

- **No provider is chosen.** No payment provider has been contracted, and
  none can be tested end to end from this repository. The project rules
  forbid fake integrations.
- **Money must still flow.** Customers pay by bank transfer or cash today,
  and staff record those payments.
- **Client status is never trusted.** A client or a webhook body must never
  be able to mark a payment successful on its own.
- **Money records must be auditable.** That covers both customer payments
  and reseller wallets. Mistakes are corrected by new entries, never by
  edits.

## Decision

1. **Provider interface only.** `internal/payments` defines:

   ```go
   type Provider interface {
       Name() string
       CreateCheckout(ctx, CheckoutRequest) (*Checkout, error)
       VerifyWebhook(ctx, header, body) ([]WebhookEvent, error)
       FetchPayment(ctx, providerRef) (*ProviderPayment, error)
       Refund(ctx, RefundRequest) error // carries an idempotency key
   }
   ```

   The production registry is **empty**:
   - `POST /api/v1/payments` (checkout) answers `503 payment_provider_unavailable`;
   - every webhook URL answers `404`.

   The test double `internal/payments/paymenttest` (HMAC-signed webhooks)
   is compiled into tests only.
2. **Manual payments.** An administrator with `payments:write` records a
   payment received outside the system, with a unique reference. It is
   applied in the same transaction, with the same code path as a
   provider payment.
3. **Two-step confirmation.**
   - The webhook endpoint stores verified events only. Each event is
     deduplicated by `(provider, provider_event_id)` and queues a
     `payments.process` job.
   - The job asks the provider for the payment (`FetchPayment`) and acts
     only on that answer, never on the webhook body.
   - If the amount or currency differs from the invoice, the payment is
     **held for review**. The same happens when the invoice was already
     settled, or when fulfilment is refused (plan change, inactive
     account).
   - An administrator then approves the payment (with the received
     amount), or **returns** it in full (status `returned`).

     A returned payment never reaches the money ledger, because it was
     never applied.
4. **One fulfilment path.** Payments, vouchers and reseller sales all call
   `subscriptions.Fulfil`. It grants a term of the plan, or extends the
   current subscription to the same plan by one term. A different current
   plan is refused (`ErrPlanChange`): plan changes are not supported yet.
   For provider payments, fulfilment runs in a savepoint. A refusal can
   then hold the payment for review without losing the event.
5. **Append-only ledgers.** The trigger `ledger_reject_change()` rejects
   `UPDATE`, `DELETE` and `TRUNCATE` on four tables:
   - `transactions` (customer money);
   - `invoice_lines`;
   - `reseller_transactions` (wallet, with `balance_after` on every row);
   - `usage_ledger`.

   Corrections are new rows: refunds and wallet adjustments.
   `billing.Reconcile` and `reseller.Reconcile` recompute balances from the
   ledgers and report differences.
6. **Prepaid reseller wallets.**
   - The balance has `CHECK (balance_minor >= 0)`, and every purchase
     locks the reseller row.
   - A sale or a voucher purchase debits the wholesale price. The
     suggested retail value and the margin are recorded for information.
7. **Money is integer minor units** (`bigint`) with an ISO 4217 code.
   Amounts are bounded by CHECK constraints, so sums cannot overflow.

## Consequences

- **What is safe now.**
  - Forged webhooks, replayed events and client-reported statuses cannot
    grant a subscription.
  - Concurrent confirmations settle an invoice once: there is a unique
    index on successful payments per invoice, and the invoice row is
    locked.
  - A wallet cannot be overdrawn.
- **What a provider adapter needs.** Adding a real provider means one
  adapter, registered in `api.go` and `worker.go`, with its secrets loaded
  through `_FILE` variables. It also needs a documented test against the
  provider's sandbox.
- **Admin work on refunds.** A refund does not end the subscription. The
  administrator cancels it separately if the refund means that.
- **Plan changes.** Upgrades and downgrades with proration are a follow-up.

## Alternatives considered

- **Integrate a specific provider now.** Rejected: no contract, no sandbox
  credentials, and it could not be tested. That would be a fake
  integration.
- **Trust the webhook payload after signature verification.** Rejected. A
  valid signature proves who sent the event, but not the payment's current
  state; events also arrive out of order. Re-fetching costs one request.
- **Mutable balance rows without a ledger.** Rejected: an error could not
  be explained or reconciled afterwards.
- **Postpaid (credit) reseller accounts.** Rejected for now: they need
  invoicing of resellers and credit limits. Prepaid needs neither.
