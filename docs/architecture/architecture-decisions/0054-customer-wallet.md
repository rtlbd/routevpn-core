# ADR-0054: Prepaid wallets for customers

- **Status:** Accepted
- **Date:** 2026-12-24
- **Migration:** `00076_customer_wallets`
- **Extends:** [ADR-0020](0020-payment-provider-interface-and-ledgers.md)

## Context

No payment provider is connected, so a customer cannot buy a plan in the
dashboard. Customers already pay with bKash and Nagad by sending money to a
person, who then records a manual payment for one plan. Every purchase
needs a member of staff, and money cannot be paid in advance. Automatic
renewal and plan changes, planned next, need money that is already there.

## Decision

1. **A prepaid balance per customer**, in BDT, in a new module
   `internal/wallet`. It never goes below zero. Every change is a row of an
   append-only ledger with the balance after it, as for reseller wallets.
   Reseller wallets stay as they are: they pay wholesale prices.
2. **Top-ups are requested by the customer and approved by staff.**
   - The customer sends the money to the bKash or Nagad number staff set,
     and submits the amount and the transaction ID (TrxID). The Core
     cannot check a TrxID, so a request changes no balance.
   - Staff compare it with their bKash or Nagad account and approve or
     reject it. They can also record a top-up themselves (bKash, Nagad,
     bank, cash).
   - **A TrxID is accepted once.** Every payment has its own, so while a
     top-up with it is open or approved, nobody can submit it again, the
     same customer or another, with any method. A reference used for a
     manual payment is refused too, and the other way round, and between
     manual payments. References are compared as capital letters and digits
     only (`payment_reference_key`), so spaces, dashes, hidden characters
     and a "TrxID:" in front make no difference. Rejecting or cancelling a
     top-up frees its TrxID.
3. **A purchase is an ordinary invoice and payment**, with the provider
   `wallet`: debit, invoice, payment, subscription term, ledger row,
   receipt and audit entry commit together through the existing
   `payments.settle` and `subscriptions.Fulfil`. The request names the
   price the customer saw; if it changed, nothing is bought.
4. **Refunding a wallet payment puts the money back in the wallet.**
5. **Limits:** 10–10,000 BDT per top-up, a balance of at most 50,000 BDT,
   3 open requests per customer. A refund may exceed the balance limit:
   the money is the customer's.
6. **Permissions are those of payments:** `payments:read` to look,
   `payments:write` to approve, reject, record, correct and to set the
   numbers. Nobody can act on their own wallet or on an account with more
   rights than their own (`users.CheckManage`).
7. **The numbers money is sent to are payment settings**, not app texts:
   changing them needs `payments:write`, and the audit log records the old
   and the new number. The caller confirms with their password and an
   authenticator code, so a stolen session cannot redirect customers'
   money. Only signed-in customers see them.
8. **Deleting an account forfeits its balance.** The ledger gets a
   `forfeit` row and stays; open requests are cancelled. The dashboard
   warns first. Customers cannot withdraw money; staff correct the balance
   and return money outside the system.
9. **The books are checked daily.** The worker compares every balance with
   its ledger; a difference raises a metric and an alert.

## Consequences

- `transactions` (ADR-0020) records what settled an invoice. With wallets
  it no longer equals the money that came in: that is the sum of wallet
  top-ups and of payments whose provider is not `wallet`.
- Approval is manual. A top-up waits until somebody looks; the overview
  shows how many wait, and an alert fires when one waits too long.
- Somebody who sees another customer's TrxID can submit it first. Staff
  find that the payment is not theirs and reject it; then its owner
  submits it.
- Staff can approve a TrxID that was never paid. The audit log names who
  did.
- Buying another plan while subscribed is still refused (plan changes
  follow), and there is no automatic renewal yet. Since then:
  [ADR-0055](0055-automatic-renewal.md), [ADR-0056](0056-plan-changes.md).
- A payment provider can later credit a wallet through the same ledger.

## Alternatives considered

- **Reusing the reseller wallet.** Rejected: its rows carry wholesale
  prices and margins, and it is unlocked by a reseller record.
- **Accepting the same TrxID from two customers and letting staff
  choose.** Rejected: a TrxID is unique, and a second one only makes work
  and room for mistakes.
- **Crediting at once and correcting later.** Rejected: a false TrxID
  would buy a plan.
- **Telling support the TrxID in a chat.** Rejected: it is typed twice and
  gets lost.
