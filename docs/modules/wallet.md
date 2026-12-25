# Customer wallets

- **Status:** Implemented, in `internal/wallet` (the balance) and
  `internal/payments` (buying a plan, renewing it automatically and
  refunding it).
- **Purpose:** A customer keeps a prepaid balance and buys plan terms with
  it, without staff for every purchase.
- **Design:** [ADR-0054](../architecture/architecture-decisions/0054-customer-wallet.md);
  automatic renewal: [ADR-0055](../architecture/architecture-decisions/0055-automatic-renewal.md).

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
| Turning automatic renewal on | 30 per hour per account (`wallet.auto_renew.user`); turning it off is not limited |

The rate limits fail closed: without Valkey the answer is `503`.

## Adding money

1. Staff set the bKash or Nagad number customers send money to
   ([below](#the-numbers)). Without a number a method is not on offer;
   without any, customers cannot submit top-ups.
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

**References** are stored and compared as capital letters and digits only
(`billing.NormalizeReference`, in SQL `payment_reference_key`), so one ID
typed or pasted in two ways is the same:

- small letters, spaces, no-break spaces, dashes and hidden characters make
  no difference, and Bangla digits count as digits;
- `bKash`, `Nagad`, `TrxID` and `TxnID` in front are left out. So are all
  letters that are not `A`–`Z`: `বিকাশ 9KD3XY71QA` is `9KD3XY71QA`;
- **not recognised:** other words with Latin letters or digits, and words
  after the ID (`9KD3XY71QA bKash`). A look-alike letter of another alphabet
  is left out, so an ID with one is another ID. Staff compare the stored
  form with the bKash or Nagad account, where such an ID does not exist.

After that a TrxID (bKash, Nagad) has 6–40 characters, a reference for bank
or cash 4–64. `FT-12/34` and `FT1234` are the same reference.

- **Submitted once.** A TrxID belongs to one payment. While a top-up with a
  reference is pending or approved, nobody can submit or record another
  with it (`409 reference_already_used`), whatever the customer and the method
  (`wallet_topups_reference_uq`). A rejected or cancelled top-up frees its
  reference.
- **Not twice as a payment.** A reference a manual payment has is refused,
  and `POST /admin/payments` refuses one that was credited, whatever the
  method, or that another manual payment has. A top-up is checked when it is submitted and again when it is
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
customer whose current subscription is suspended is refused (`409
conflict`): they would pay for days they cannot use. So is one whose current
subscription is for another plan: that is a [change](#changing-the-plan).

`expected_ends_at` is optional: the end of the subscription the customer
saw. If the subscription does not end exactly then any more, nothing is
bought (`409 conflict`, counted as `refused`). So a customer who presses the
button on an old page does not buy a second term after an automatic renewal.
Without it there is no such check.

**Once.** Every operation of the wallet records in its own transaction that
the request's `Idempotency-Key` was carried out. If the answer is lost, a
repeat with the key gets `409 already_done` and pays nothing
([ADR-0057](../architecture/architecture-decisions/0057-charge-once.md)).

**Refunds.** `POST /admin/payments/{id}/refund` of a `wallet` payment puts
the money back into the wallet in the same transaction. The subscription
stays, as for every refund.

## Automatic renewal

A customer can let their plan renew by itself. It is off until they turn it
on, and only they can change it; staff see it.

**Agreement.** `PUT /wallet/auto-renew {enabled: true, plan_id,
amount_minor, duration_days}` agrees to the price and the length of the term
the customer saw. If one of them is another now, nothing changes
(`price_changed`). Both are kept in `wallet_auto_renewals` (`agreed_minor`,
`agreed_days`). A lower price or a longer term is bought without
asking; anything else waits until they agree again. Buying a term by hand
while it is on agrees to that plan, price and term. `{enabled: false}`
always works, also without Valkey.

**One decision.** `decide` in `internal/payments/autorenew.go` gives the
state. The customer's page, the staff's, the reminders and the worker all
use it. The first line that applies counts:

| Status | When |
|---|---|
| `unavailable` | no current subscription, or it is suspended, over or set to end with its period; the plan is archived, hidden or has no BDT price above 0; the account is not active |
| `off` | turned off, or never turned on for this subscription |
| `needs_agreement` | another plan, a higher price or a shorter term than agreed |
| `needs_devices` | only for a [change of plan](#changing-the-plan): more devices are active than the next plan allows; `excess_devices` is how many |
| `needs_money` | the balance is lower than the price; `missing_minor` is the difference. Top-ups that wait for approval do not count; `pending_minor` is their sum |
| `scheduled` | it renews at `renews_at` |

**When.** `renews_at` is 24 hours before `ends_at`, the end of the current
subscription, or a quarter of its term if that is shorter than four days.
The term is that of the current subscription, not of the plan today. The new
term starts where the old one ends.

**The purchase.** The worker task `wallet_auto_renew` (`payments.RenewDue`)
runs every 5 minutes. It lists the terms that are due and handles each
customer in a transaction of its own:

1. It locks the customer's `users` row, then the subscription and the plan.
2. The subscription must be the one listed, with the same end. A renewal or
   a purchase by hand moves the end, so nothing is bought twice.
3. It decides again, with the time of that moment (`clock_timestamp()`, not
   the start of the transaction). After the end nothing is bought.
4. It buys the term with the code a purchase by hand uses. The rows of the
   wallet, of the money ledger and of the subscription's history have no
   actor. A purchase without an actor is what the API shows as `automatic`.

Without enough money it tries again at every run until the term ends. If the
purchase of one customer fails, all of it rolls back, the others go on, and
the task ends as failed (alert `RouteVPNPeriodicTaskFailing`).

**It ends with the subscription.** The row names the subscription it was
turned on for (`subscription_id`). Extensions, a suspension and a cancellation
that is taken back keep the subscription, and with it the setting. After the
end the next one starts with it off, however the customer comes back; the
ordinary reminders then come again.

## Changing the plan

Design: [ADR-0056](../architecture/architecture-decisions/0056-plan-changes.md),
code: `internal/payments/planchange.go`.

`GET /wallet/plan-changes` lists the public plans the customer's
subscription can change to, with what that costs now. The dashboard shows
these figures and computes none itself. The list is empty when the plan
cannot change: no active subscription, one that ends with its period, or a
current plan without a BDT price.

| `starts` | When | Paid | End |
|---|---|---|---|
| `now` | the plan costs more per day | `amount_minor`, now | stays |
| `next_term` | any other plan | `price_minor`, in the last hour of the term | one term later |

**The difference.** (price ÷ days of the new plan − price ÷ days of the
current plan) × days left, rounded up to a whole taka (`changeAmount`, exact
integers). Days left count the current one. Example: from 300 to 700 BDT for
30 days with 18 days left: 240 BDT. Both prices are the customer's prices of
today, whatever was paid for the current term.

**The data** goes the same way: `extra_bytes` is (data ÷ days of the new plan
− data ÷ days of the current one) × days left, on top of what is left. From
100 to 500 GB with 18 of 30 days left: 240 GB more
([usage.md](usage.md)).

**The request.** `POST /wallet/plan-changes` repeats the quote and the end of
the term. Under the locks of a purchase the Core makes the quote again: if it
differs, nothing happens (`price_changed`, or `conflict` for another end).
`extra_bytes` is part of the quote, and `renews` says whether the customer
saw a renewal after the change.
More active devices than the plan allows give `device_limit_reached`.

- **`now`:** an invoice for the difference, the payment, the debit and the
  change commit together. Automatic renewal that is on goes on with the new
  plan at the price shown. A change that waited for the next term is dropped.
- **`next_term`:** the agreement is stored beside the one to the current plan
  (`next_plan_id`, `next_minor`, `next_days` in `wallet_auto_renewals`).
  While it is there, `GET /wallet/auto-renew` is about that plan:
  `changes_plan` and `enabled` are true and `renews_at` is one hour before
  the end. `wallet_auto_renew` buys it like a renewal. Buying a term of the
  current plan by hand moves the change to the new end.
- **Taking it back:** `DELETE /wallet/plan-changes`; automatic renewal is then
  as it was before. Turning automatic renewal off takes it back too.

What the change does to the subscription:
[subscriptions.md](subscriptions.md#fulfilment-purchased-terms).

Audit: `payments.plan_changed`, `payments.plan_change_scheduled`,
`payments.plan_change_cancelled`; the change at the end of a term is
`payments.auto_renewed` with `from_plan_id`. A change now counts in
`routevpn_wallet_purchases_total`.

## Staff

| Action | Permission |
|---|---|
| Summary, settings, top-ups, a customer's wallet, ledger and automatic renewal | `payments:read` |
| Approve, reject, record, correct, set the numbers | `payments:write` |
| Refund a purchase | `payments:refund` |

Nobody can act on their own wallet or on an account with more rights than
their own (`users.CheckManage`: the caller holds every permission the
account holds, so two administrators can act on each other's). A correction (`adjust`) needs a reason, never
takes the balance below zero, and above the limit only a negative one is
accepted.

Customers see neither who acted nor the description or reason of a
correction; they see the reason a top-up was rejected.

### The numbers

`PUT /admin/wallet/settings` replaces both numbers. A wrong one sends
customers' money to a stranger, so the caller confirms with their password
and, with two-factor authentication on (as for all staff), an authenticator
code, like a reseller who makes an API key (`auth.Passkeys.Reauthenticate`;
10 attempts in 15 minutes, shared with passkeys). A session started with a
passkey needs the password only.

`updated_at` is the one of the settings the caller read (`null` when they
were never saved). If somebody saved them since, the answer is `409
conflict` and nothing changes. The audit log has the old and the new
numbers, never the password or the code.

## The ledger

`customer_wallet_transactions` is append-only. Every row has the balance
after it.

| Kind | Amount | Made by |
|---|---|---|
| `topup` | + | an approved top-up |
| `purchase` | − | a plan term; without an actor: an automatic renewal |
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
compares, in one snapshot:

- every balance with the sum of its rows, and every `balance_after` with the
  sum up to it;
- every approved top-up with its one ledger row (customer, amount); any
  other top-up must have none;
- every payment with the wallet with its debit (the amount) and its refunds
  (`refunded_minor`); a payment of another provider must have no row.

It changes nothing: it sets `routevpn_wallet_unreconciled` to the number of
customers concerned and logs the first 20 of them (`wallet does not match
its ledger`).

## Audit events

| Action | Actor |
|---|---|
| `wallet.topup_submitted`, `wallet.topup_cancelled` | the customer |
| `payments.wallet_purchase` (`auto_renew_agreed` when it changed what the customer agreed to) | the customer |
| `payments.auto_renew_enabled` (plan, price, days; again for a new agreement), `payments.auto_renew_disabled` | the customer |
| `payments.auto_renewed` (with `user_id`) | the system |
| `admin.wallet_topup_approved`, `admin.wallet_topup_rejected` | staff |
| `admin.wallet_topped_up`, `admin.wallet_adjusted` | staff |
| `admin.wallet_settings_updated` (the old and the new numbers) | staff |

## Notifications

`wallet_topped_up` after an approval or a staff top-up, and
`wallet_topup_rejected` with the reason ([notifications.md](notifications.md)).
Corrections send nothing.

An automatic renewal sends `subscription_renewed` in place of
`payment_receipt`. When it waits for the customer, the reminders 7 days and
1 day before the end are `renewal_needs_money` or `renewal_needs_agreement`
in place of `subscription_expiring`; when all is ready there is none. A
renewal that is due and lacks nothing for more than an hour keeps failing:
its customer gets the ordinary reminder.

## Metrics

| Metric | Process | Meaning |
|---|---|---|
| `routevpn_wallet_topups_total{method,outcome}` | api | `submitted`, `approved`, `rejected`, `cancelled`, `recorded` (by staff) |
| `routevpn_wallet_purchases_total{outcome}` | api | `succeeded`, `insufficient_balance`, `price_changed`, `refused`, `error` |
| `routevpn_wallet_auto_renewals_total{outcome}` | worker | `renewed`: terms bought; `error`: attempts that failed, one per run until it works. Customers without the money or the agreement are not counted: every run would count them again |
| `routevpn_wallet_unreconciled` | worker | customers whose balance, ledger, top-ups or payments do not match, at the last run |
| `routevpn_wallet_oldest_pending_topup_seconds` | worker | how long the oldest pending top-up waits (task `wallet_status`, every minute) |

Alerts: `RouteVPNWalletUnreconciled` (critical) and
`RouteVPNWalletTopupsWaiting` (over two hours).

## API

[Endpoint reference](../api/endpoint-reference.md#customer-wallets-adr-0054).

## Tests

- `internal/wallet/wallet_test.go`, against a real database with the
  application role: crediting once under concurrent approvals, one top-up
  per TrxID also under concurrent submissions, a TrxID freed by a
  rejection, cancelling against approving, the pending limit and the
  overdraft under concurrency, the limits, the cross-check with manual
  payments in both directions and among themselves, however the reference is
  typed, purchases, refunds, deletion, permissions, the confirmation for new
  numbers.
- `internal/wallet/tasks_test.go`: the reconciliation finds a changed
  balance, forged, changed and missing rows, and top-ups and payments that
  do not match them.
- `internal/payments/autorenew_decide_test.go` and `autorenew_test.go`:
  every status, the agreement, renewal from the old end and once under
  concurrency, also with purchases by hand, a late top-up, nothing after the
  end (also when the end passes while the worker waits for a lock), one
  failing customer among others, the reminders, and the books after renewals
  and their refund.
- `internal/billing/references_test.go`: Go and the database normalise
  references alike.
- `internal/app/api/wallet_integration_test.go`: the HTTP flow, negative
  authorisation cases, idempotent replays, and what customers do not see;
  `autorenew_integration_test.go` the same for automatic renewal.
