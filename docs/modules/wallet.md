# Customer wallets

- **Status:** Implemented, in `internal/wallet` (the balance) and
  `internal/payments` (buying a plan and refunding it).
- **Purpose:** A customer keeps a prepaid balance and buys plan terms with
  it, without staff for every purchase.
- **Design:** [ADR-0054](../architecture/architecture-decisions/0054-customer-wallet.md).

Reseller wallets are separate ([reseller.md](reseller.md)).

## Limits

| Rule | Value |
|---|---|
| Currency | BDT |
| One top-up | 10–10,000 BDT, whole taka |
| Balance | at most 50,000 BDT; a refund may exceed it |
| Pending top-ups per customer | 3 |
| Submissions | 10 per hour per account (`wallet.topup.user`) |
| Purchases | 20 per hour per account (`wallet.purchase.user`) |

Both rate limits fail closed: without Valkey the answer is `503`.

## Adding money

1. Staff set the bKash or Nagad number customers send money to
   (`PUT /admin/wallet/settings`). Without a number a method is not on
   offer; without any, customers cannot submit top-ups.
2. The customer sends the money and submits the method, the amount and the
   transaction ID (TrxID). **A submission changes no balance:** the Core
   cannot check a TrxID.
3. Staff look for the payment in their bKash or Nagad account and decide.

```
pending ──▶ approved      the ledger row and the balance, in one transaction
   │  ╲──▶ rejected       the customer is told the reason
   ╲─────▶ cancelled      by the customer, or when the account is deleted
```

Staff can also record money themselves (`bkash`, `nagad`, `bank`, `cash`):
the top-up is made approved.

**References.** White space is removed and letters are made upper case, so
one ID typed in two ways is the same. A TrxID (bKash, Nagad) is 6–40
letters and digits; other references are 4–64 characters, also with
`.`, `/`, `_` and `-`.

- **Submitted once.** A TrxID belongs to one payment. While a top-up with a
  reference is pending or approved, nobody can submit or record another
  with it (`409 conflict`), whatever the customer and the method
  (`wallet_topups_reference_uq`). A rejected or cancelled top-up frees its
  reference.
- **Not twice as a payment.** A reference a manual payment has is refused,
  and `POST /admin/payments` refuses one that was credited, whatever the
  method. A top-up is checked when it is submitted and again when it is
  approved or recorded. Approvals and manual payments first take an
  advisory lock on the reference (`billing.LockReference`), so they cannot
  pass each other.
- **Somebody else's TrxID.** A customer could submit a TrxID they saw before
  its owner does; the owner is then refused. Staff compare the sender of
  the payment, reject the false top-up, and the owner submits again.

## Buying

`POST /wallet/purchases {plan_id, amount_minor}` buys one term of a public
plan at the customer's price. `amount_minor` is the price the customer saw;
if it is not the price now, nothing is bought (`price_changed`). The
invoice, the payment (`provider` `wallet`), the debit, the subscription
term, the money ledger, the receipt (`payment_receipt`) and the audit event
commit together. A free plan, or one without a BDT price, is not on sale. A
customer with a current subscription for another plan is refused.

**Refunds.** `POST /admin/payments/{id}/refund` of a `wallet` payment puts
the money back into the wallet in the same transaction. The subscription
stays, as for every refund.

## Staff

| Action | Permission |
|---|---|
| Summary, settings, top-ups, a customer's wallet and ledger | `payments:read` |
| Approve, reject, record, correct, set the numbers | `payments:write` |
| Refund a purchase | `payments:refund` |

Nobody can act on their own wallet or on an account with equal or higher
roles (`users.CheckManage`). A correction (`adjust`) needs a reason, never
takes the balance below zero, and above the limit only a negative one is
accepted.

Customers see neither who acted nor the description or reason of a
correction; they see the reason a top-up was rejected.

## The ledger

`customer_wallet_transactions` is append-only. Every row has the balance
after it.

| Kind | Amount | Made by |
|---|---|---|
| `topup` | + | an approved top-up |
| `purchase` | − | a plan term |
| `refund` | + | the refund of a purchase |
| `adjustment` | ± | staff |
| `forfeit` | − | the deletion of the account |

One function (`change` in `internal/wallet/wallet.go`) writes the row and
the balance. It makes the wallet when the first row needs it.

**Lock order**, everywhere: the customer's `users` row, then the top-up or
payment, then the reference, then the wallet row; the audit log last. The
user row makes all changes of one customer's wallet follow one another.

**Deleted accounts.** Deletion cancels the pending top-ups and forfeits the
balance. Nothing can be credited or refunded to the wallet afterwards.

**What came in.** The `transactions` ledger ([billing.md](billing.md))
records what settled an invoice, so with wallets it is not the money that
came in: that is the wallet top-ups and the payments whose provider is not
`wallet`.

## Reconciliation

The worker task `wallet_reconcile` runs once a day and at start-up. It
compares every balance with the sum of its rows, and every `balance_after`
with the sum up to it. It changes nothing: it sets
`routevpn_wallet_unreconciled` and logs the first 20 accounts
(`wallet does not match its ledger`).

## Audit events

| Action | Actor |
|---|---|
| `wallet.topup_submitted`, `wallet.topup_cancelled` | the customer |
| `payments.wallet_purchase` | the customer |
| `admin.wallet_topup_approved`, `admin.wallet_topup_rejected` | staff |
| `admin.wallet_topped_up`, `admin.wallet_adjusted` | staff |
| `admin.wallet_settings_updated` (the old and the new numbers) | staff |

## Notifications

`wallet_topped_up` after an approval or a staff top-up, and
`wallet_topup_rejected` with the reason ([notifications.md](notifications.md)).
Corrections send nothing.

## Metrics

| Metric | Process | Meaning |
|---|---|---|
| `routevpn_wallet_topups_total{method,outcome}` | api | `submitted`, `approved`, `rejected`, `cancelled`, `recorded` (by staff) |
| `routevpn_wallet_purchases_total{outcome}` | api | `succeeded`, `insufficient_balance`, `price_changed`, `refused`, `error` |
| `routevpn_wallet_unreconciled` | worker | wallets that do not match their ledger, at the last run |
| `routevpn_wallet_oldest_pending_topup_seconds` | worker | how long the oldest pending top-up waits (task `wallet_status`, every minute) |

Alerts: `RouteVPNWalletUnreconciled` (critical) and
`RouteVPNWalletTopupsWaiting` (over two hours).

## API

[Endpoint reference](../api/endpoint-reference.md#customer-wallets-adr-0054).

## Tests

- `internal/wallet/wallet_test.go`, against a real database with the
  application role: crediting once under concurrent approvals, one top-up
  per TrxID also under concurrent submissions, a TrxID freed by a rejection, cancelling against approving, the pending limit
  and the overdraft under concurrency, the limits, the cross-check with
  manual payments in both directions, purchases, refunds, deletion,
  permissions.
- `internal/wallet/tasks_test.go`: the reconciliation finds a changed
  balance and a forged row.
- `internal/app/api/wallet_integration_test.go`: the HTTP flow, negative
  authorisation cases, idempotent replays, and what customers do not see.
