# ADR-0055: Automatic renewal from the wallet

- **Status:** Accepted
- **Date:** 2026-12-24
- **Migration:** `00077_wallet_auto_renewals`
- **Extends:** [ADR-0054](0054-customer-wallet.md)
- **Extended by:** [ADR-0056](0056-plan-changes.md) (the next term can be another plan)

## Context

A plan ends unless the customer buys the next term in time. With a prepaid
balance the money is already there, so the Core can buy it for them. It
must never take money the customer did not agree to, and never twice for
one term.

## Decision

1. **The customer turns it on, for themselves only.** It is off for
   everybody at first. Staff see it and cannot change it.
2. **The customer agrees to a price.** Turning it on names the plan, the
   price and the length of the term shown; if one has changed, nothing is
   saved. A lower
   price is simply charged. With a higher price, a shorter term or another
   plan nothing is bought until the customer agrees again. Buying a term by
   hand with the wallet while it is on counts as agreeing to that plan,
   its price and its term.
3. **It renews one day before the end**, so that the VPN never stops and
   there is time to add money. The new term starts where the old one ends:
   no day is lost. Terms shorter than four days renew in their last
   quarter.
4. **It is an ordinary purchase** with the provider `wallet` (ADR-0054):
   the same invoice, payment, debit, ledger and audit entry, in one
   transaction. The ledger row has no actor, which marks it as automatic.
5. **Once per term.** The worker decides again under the lock of the user
   row: the subscription must still end when it was due to. A renewal moves
   the end, so a second run, another worker or a purchase by hand at the
   same moment finds nothing to do. A purchase by hand can name the end the
   customer saw; if it moved, nothing is bought.
6. **Without enough money it keeps trying** every few minutes until the
   term ends, so a top-up approved in time is enough. After the end it buys
   nothing: the customer decides whether to come back.
   It is turned on for one subscription. Whoever comes back after the end,
   by hand, with a card or through staff, starts with it off and turns it on
   again if they want.
7. **Nothing is bought** for a subscription that is suspended or set to end
   with its period, for a plan that is no longer on sale, or for an account
   that is not active. The setting stays as long as the subscription does.
8. **Messages:** a renewal sends its own message in place of the receipt.
   The reminders 7 days and 1 day before the end say how much money is
   missing and what waits for approval, or that the renewal needs
   agreement; when all is ready there is none. A customer whose plan cannot
   renew, or whose renewal is due and lacks nothing for more than an hour,
   gets the ordinary reminder.

## Consequences

- `payments` decides and buys; the worker runs it as the periodic task
  `wallet_auto_renew`. The worker can now debit wallets.
- A customer who agreed to a price is charged without being asked again.
  The wallet page always shows the date and the amount, and it can be
  turned off at any time before.
- A renewal can be refunded like any purchase; the money goes back to the
  wallet.
- If the worker is down for the whole last day, the plan ends. The alerts
  for periodic tasks report that long before.

## Alternatives considered

- **Columns on the subscription.** Rejected: `subscriptions` knows nothing
  about prices. The agreement names its subscription instead.
- **Keeping it on after the plan ended.** Rejected: a customer who comes back
  months later would be charged for a decision they no longer remember.
- **Renewing when the term ends.** Rejected: the peers are removed at that
  moment, and a late top-up would always interrupt the VPN.
- **Charging the current price without asking.** Rejected: a price could
  double without the customer noticing.
- **Buying a new term after the end, once money arrives.** Rejected: a
  customer who left would be charged weeks later.
