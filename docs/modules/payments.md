# Payments

- **Status:** Implemented (Phase 6), in `internal/payments`. **No real
  provider adapter exists yet**: the provider registry is empty in every
  deployment.
- **Purpose:** Take payments for plans and confirm them server-side.
- **Design:** [ADR-0020](../architecture/architecture-decisions/0020-payment-provider-interface-and-ledgers.md).

## Provider interface

```go
type Provider interface {
    Name() string                                   // ^[a-z][a-z0-9_]{1,31}$, not "manual" or "wallet"
    CreateCheckout(ctx, CheckoutRequest) (*Checkout, error)
    VerifyWebhook(ctx, http.Header, []byte) ([]WebhookEvent, error)
    FetchPayment(ctx, providerRef string) (*ProviderPayment, error)
    Refund(ctx, RefundRequest) error                // {ProviderRef, AmountMinor, Currency, IdempotencyKey}
}
```

- **Adapters own the provider details.** That covers authentication,
  signature schemes and the mapping of provider states to
  `pending | succeeded | failed`.
- **The Core checks adapter output.**
  - A checkout URL must be `https` and at most 2 000 bytes.
  - A reference must be 1–200 characters with no control characters.
  - An event ID must be at most 200 bytes, and the event type must be
    known.
- **Provider calls time out** after 20 s.
- **Refund idempotency.** `Refund` must honour `IdempotencyKey`, which is
  `<payment>:<refunded before>:<amount>`. If the transaction fails after the
  provider refunded, an identical retry does not refund twice.
- **Invalid provider data.** If `FetchPayment` reports a **succeeded**
  payment with an amount outside 0…10¹² or a currency that is not
  `^[A-Z]{3}$`, the job fails permanently
  without recording anything. It is dead-lettered and alerted
  (`RouteVPNDeadJobsIncreasing`), and the event stays unprocessed, so it can
  be replayed once the adapter is fixed.
- **Test double.** `internal/payments/paymenttest` is a test double with
  HMAC-signed webhooks (`X-Test-Timestamp`, `X-Test-Signature`, 5-minute
  tolerance). It exists only in tests.

## Payment states

```
pending ──▶ succeeded ──▶ refunded      (refunded = fully refunded)
   │  ╲
   │   ╲──▶ review ──▶ succeeded         (approved by an administrator)
   │              ╲──▶ returned          (money sent back, never applied)
   ▼
 failed ──▶ succeeded | review           (a late confirmation is honoured)
```

- **`review`:** the provider reports the money received, but it was not
  applied automatically. There are three causes:
  - the amount or currency differs from the invoice;
  - the invoice was already settled by another payment;
  - fulfilment was refused: the customer's current subscription is for
    another plan, the account is not active, or the plan is archived.

  The payment stores what was received (`received_minor`,
  `received_currency`) and the reason.
- **One success per invoice.** `payments_one_success_per_invoice_uq` allows
  at most one successful payment per invoice.

## Flows

### Checkout (customer)

`POST /api/v1/payments {plan_id, currency, provider?}`:

1. **Preconditions.**
   - The account must be active.
   - The plan must be public, active and priced above zero in that
     currency. Free plans are granted by administrators.
   - The customer must have no current subscription to another plan
     (`409 conflict`); they change it from their wallet
     ([wallet.md](wallet.md#changing-the-plan)).
2. **Invoice and payment.** An invoice and a `pending` payment are created.
3. **Provider call.** `CreateCheckout` is called outside the transaction.
   - **On success:** the reference and the checkout URL are stored, and the
     client is sent to `checkout_url`.
   - **On failure:** the payment fails and the invoice is voided.

   Both outcomes are recorded even if the client disconnects meanwhile: the
   writes do not use the request's cancellation.

With no provider configured, the answer is **`503
payment_provider_unavailable`** with `Retry-After`. Checkouts are limited
to 20 per user per hour.

### Purchase with the wallet (customer)

`POST /api/v1/wallet/purchases {plan_id, amount_minor}` pays with the
customer's prepaid balance ([wallet.md](wallet.md#buying)). No provider is
involved: the payment (`provider` `wallet`) is made and settled in the
transaction that debits the wallet, so it is never `pending` or in
`review`. It is audited as `payments.wallet_purchase`. Unlike a checkout it
is refused while the current subscription is suspended, or when it does not
end at the optional `expected_ends_at` any more (`409 conflict`).

### Automatic renewal (worker)

`internal/payments/autorenew.go` keeps what customers agreed to
(`wallet_auto_renewals`), decides whether a plan renews, and buys the term
with the same code as a purchase by hand (`buyTerm`), without an actor. The
task `wallet_auto_renew` runs it every 5 minutes. For this the worker has
the ledger of the wallet (`wallet.Ledger`), but no rate limiter: it cannot
sell to a customer or change their setting. Rules:
[wallet.md](wallet.md#automatic-renewal).

The names `manual` and `wallet` are reserved: the registry refuses a
provider adapter with one of them.

### Webhook → `payments.process`

`POST /api/v1/payments/webhooks/{provider}` is unauthenticated:

1. **Unknown provider:** `404`.
2. **Body limit:** the body is read up to 64 KiB.
3. **Verification:** `VerifyWebhook` checks the signature. An invalid
   signature or event gives `400 invalid_request`, and nothing is stored.
4. **Recording:** each verified event is stored in `payment_events`.
   Only normalised fields are kept: type, reference, event ID; never the
   raw payload.
   - **Duplicates:** an event already stored for `(provider,
     provider_event_id)` is ignored.
   - **New events:** each queues a `payments.process` job (idempotency
     key `provider:event_id`).
   - **Response:** `200 {accepted}`.

The job never trusts the event body:

1. **Find the payment** by `(provider, provider_ref)`. If it is not there
   yet, the job retries every 30 s, because a webhook can overtake the
   checkout response. When retries run out, the event's outcome is
   `unknown_payment`.
2. **Ask the provider** with `FetchPayment`. What happens next depends on
   the state it reports:
   - **`pending`:** retry every minute; `still_pending` when retries run
     out.
   - **`failed`:** a pending payment becomes `failed`.
   - **`succeeded`:** the confirmation step below.
3. **Confirmation.** It locks the payment, then the invoice, then:
   - **Amount or currency mismatch:** the payment goes to `review`.
   - **Invoice already paid or refunded:** the payment goes to `review`.
   - **Otherwise:** the payment is settled in a savepoint. Settling covers
     the subscription term (`subscriptions.Fulfil`), the `succeeded`
     status, the ledger row, the paid invoice, the receipt notification
     and the `payments.succeeded` audit event. If fulfilment is refused,
     the savepoint is rolled back and the payment goes to `review`.
4. **Outcome.** The event is marked processed with its outcome.

### Administrator actions

| Endpoint | Permission | Effect |
|---|---|---|
| `POST /api/v1/admin/payments` | `payments:write` | Record a **manual payment** (bank transfer, cash) for one term of a plan at its list price. Needs a `reference` no other manual payment has (`409 conflict`) and that was not credited to a wallet (`409 reference_already_used`), however it is typed: both compare capital letters and digits only ([wallet.md](wallet.md#adding-money)). A reference with fewer than four of them, such as `নগদ`, is compared only as it was typed. It is settled at once; plan changes, archived plans and inactive accounts are refused. Audited as `admin.payment_recorded`. |
| `POST /api/v1/admin/payments/{id}/approve` | `payments:write` | Settle a `review` payment with the amount **received**, for an invoice no other payment settled. Audited as `admin.payment_approved`. |
| `POST /api/v1/admin/payments/{id}/refund` | `payments:refund` | For a `succeeded` payment: refund part or all of what was received, through the provider (`Refund`), for manual payments as a record only, or for `wallet` payments into the customer's wallet, in the same transaction (refused for a deleted account). A negative ledger row is added; a full refund makes the payment and the invoice `refunded`. Audited as `admin.payment_refunded`. For a payment held for `review`: **return** it in full (the amount must equal what was received). It becomes `returned`, and the ledger and invoice stay unchanged because the money was never applied. Audited as `admin.payment_returned`. This is the way out for a review that cannot be approved, such as a second payment for a paid invoice or another currency. |
| `GET /api/v1/admin/payments[?status=&user_id=&provider=]`, `GET …/{id}` | `payments:read` | Lists and details, including the payment's webhook events. |

- **No self-administration.** Every action on a user's payment applies the
  usual rule (`users.CheckManage`): no acting on your own account, and no
  acting on accounts with equal or higher roles.
- **Refunds do not end the subscription.** An administrator cancels it
  separately when the refund means that.

### Expiry

The worker task `payments_expire` runs every 10 minutes:
- it fails provider checkouts still `pending` after 24 h;
- it voids their invoices.

A confirmation that arrives later is still honoured, or held for review if
the invoice was paid meanwhile.

## Customer reads

| Endpoint | Shows |
|---|---|
| `GET /api/v1/payments` | own payments |
| `GET /api/v1/payments/{id}` | own payment, otherwise `404` |

The customer view leaves out:
- the provider reference;
- review and failure reasons;
- the administrator's note.

## Security rules

- **Server-side confirmation only.** Only a server-side confirmation
  (`FetchPayment`) or an administrator can make a payment `succeeded`.
  There is no client-facing status field to set.
- **Duplicates are harmless.** Webhook retries and duplicate events are
  absorbed (unique event ID, idempotent job).
- **No secrets in storage or logs.** Webhook secrets are an adapter's
  concern, loaded from `_FILE` variables; no provider secret exists today.
  Raw payloads are never stored or logged.
- **Bounded metric labels.** Labels never include user input; an unknown
  provider is counted as `unknown`.

## Metrics

| Metric | Labels |
|---|---|
| `routevpn_payments_outcomes_total` | `provider`, `outcome` (`succeeded`, `review`, `failed`, `refunded`, `returned`, `expired`, `checkout_failed`) |
| `routevpn_payments_webhooks_total` | `provider`, `result` (`accepted`, `duplicate`, `invalid_signature`, `unknown_provider`, `error`) |

Purchases with the wallet are also counted by
`routevpn_wallet_purchases_total`, automatic renewals by
`routevpn_wallet_auto_renewals_total` ([wallet.md](wallet.md#metrics)).

Alerts: `RouteVPNPaymentsHeldForReview`, `RouteVPNWebhookInvalidSignatures`
and `RouteVPNWebhookErrors`.

## Tests

`internal/payments/payments_test.go`, with the test double:
- **Webhooks.**
  - Forged, stale, tampered and unsigned webhooks are rejected and leave
    no trace.
  - A duplicate webhook is accepted once.
  - A webhook for an unknown payment ends as `unknown_payment` once its
    retries run out.
- **Review.** An amount mismatch, a plan change and a second payment for
  a paid invoice each go to review. Approval uses the received amount.
- **Failure and expiry.** A failure, an expiry and a late success are
  handled.
- **Concurrency.** Concurrent confirmations settle the invoice once.
- **Manual payments.** Manual payments (with an idempotent reference) and
  refunds work, including refusal of an over-refund.
- **Returns and invalid data.**
  - A currency mismatch is held for review and cannot be approved.
  - A partial return is refused; a provider failure changes nothing.
  - The full return reaches the provider once, writes no ledger rows,
    notifies and audits, and survives a redelivered event.
  - Invalid provider amounts and currencies are dead-lettered without
    being recorded.
  - Reconciliation catches a stray ledger row.

Purchases and refunds with the wallet are tested in
`internal/wallet/wallet_test.go`, automatic renewal in
`internal/payments/autorenew_test.go`.

The HTTP flow (`internal/app/api/business_integration_test.go`) and the e2e
test cover the endpoints and their permissions.
