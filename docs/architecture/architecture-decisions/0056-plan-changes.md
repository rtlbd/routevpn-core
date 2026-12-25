# ADR-0056: Changing the plan of a current subscription

- **Status:** Accepted
- **Date:** 2026-12-24
- **Migration:** `00078_plan_changes`
- **Extends:** [ADR-0054](0054-customer-wallet.md), [ADR-0055](0055-automatic-renewal.md)

## Context

A customer could buy another plan only after the current one ended. With a
prepaid wallet they can pay the difference, and with automatic renewal the
Core can buy another plan for the next term.

## Decision

1. **The price per day decides.** A plan that costs more per day than the
   current one starts now. Any other, the same price included, starts when
   the term ends. So plans of 30 and of 90 days compare properly. Prices
   are those of today for this customer (their own price counts).
2. **Now: the customer pays the difference** for the days left, the current
   one included, rounded up to a whole taka. The end stays.
3. **At the end: nothing is paid before.** The customer keeps the plan they
   paid for. In the last hour of the term the automatic renewal buys one
   full term of the new plan and starts it, in one transaction. A renewal of
   the same plan is bought a day before the end; a change is not, because
   the plan is replaced at that moment.
4. **No money goes back** for days of a dearer plan.
5. **A change at the end is an agreement**, like that to a renewal: the plan,
   the price and the length of the term the customer saw. It waits for money
   or a new agreement in the same way, and also while more devices are active
   than the plan allows. If that lasts until the end, the subscription ends.
6. **It needs no automatic renewal to be on**, and leaves the setting
   untouched beside it: taking the change back restores what was there.
   Turning automatic renewal off takes it back too. After the change
   automatic renewal is on, for the new plan.
7. **Too many devices are removed first**, by the customer. The Core never
   chooses which device goes.
8. **The subscription keeps its row.** Its snapshot is replaced by the new
   plan's, and the history has the event `plan_changed`. What refers to the
   subscription (the card it came from, the agreement to renew) stays valid,
   and no connection is taken down for it.
9. **The data follows the money.** A change now adds the difference between
   the data of the two plans for the days left to what the customer still
   has. A change at the end starts a full term of the new plan's data when
   the old term ends. Nobody has less data in total after a change than
   without it. Full traffic terms of the new plan end with the subscription
   and start when the current term is over; the days before the first of
   them are a term of their own (`terms_from`, `terms_base`, `terms_first_bytes`).
10. **Connections to nodes the new plan does not include end** (tier,
    regions); the next connect places the device on another.
11. **It is what the customer saw, or nothing.** The request repeats the
    quote, whether the plan then renews by itself, and the end of the term. If anything is another now, nothing
    happens.
12. **Not possible** for a suspended subscription, one that is set to end with
    its period, or one whose plan has no price in BDT: nothing says what its
    days are worth.

## Consequences

- Plans bought with a card or granted by staff change by the same rule: what
  was really paid for them is not looked at. A free plan counts as 0 per day.
- A customer who used up their data gets some again by paying the
  difference: from 100 to 500 GB with 18 of 30 days left, 240 GB. A whole
  term's data for the price of one day cannot be had.
- From an unlimited plan to a limited one the customer gets the new plan's
  data for the days left. A dearer plan with less data per day adds none.
  Through a plan without a limit that costs less than both, a customer can
  keep the share of the old plan that is otherwise deducted: at most one
  allowance they had already.
- Automatic renewal is on after a change at the end, also for a customer who
  never turned it on. The dialog says so before they agree, and they can turn
  it off at any time.
- Who takes a change back during the last day with automatic renewal on gets
  the renewal they agreed to before within minutes. The box above the plans
  says so.
- Refunding the difference does not bring the old plan back, as a refund
  never changes a subscription.
- If the worker does not run in the last hour, the change does not happen and
  the subscription ends. For a renewal that time is a day.
- Only the wallet pays for a change. Card redemption, reseller sales, manual
  and provider payments for another plan are refused as before.

## Alternatives considered

- **A new subscription for the new plan.** Rejected: it breaks what refers to
  the old one, and every connection would be removed and made again.
- **Giving the unused value back to the wallet and selling a full new term.**
  Rejected: card and granted plans would turn into money.
- **A full new term of data with every change.** Built first, rejected in the
  security review: on the last day of a term a customer could buy the whole
  data of the dearest plan for one day's difference, every month.
- **Charging a cheaper plan one day before, as a renewal.** Rejected: either
  the customer loses a day of the dearer plan, or a paid change has to wait
  in a second state between the payment and the switch.
- **Letting the cheaper plan start now, with a longer end.** Rejected: harder
  to explain, and the data already used belongs to the dearer plan.
