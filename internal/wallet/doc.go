// Package wallet keeps the prepaid balance of customers.
//
// Money enters as a top-up: the customer sends it to the bKash or Nagad
// number staff set (Settings) and submits the amount and the transaction
// ID, and staff approve it once they see the money; or staff record a
// top-up themselves. The Core cannot check a transaction ID, so a request
// changes no balance. Money leaves as the purchase of a plan term, which
// the payments module makes through Debit, for the customer
// (payments.PayWithWallet) or by itself (payments.RenewDue, ADR-0055), and
// comes back through Refund.
//
// Every change of a balance goes through one function (change), which
// locks the wallet, keeps it at or above zero and appends the ledger row
// with the balance after it.
//
// Lock order, for everything that changes a wallet: the customer's user
// row (FOR UPDATE), then the top-up or the payment, then the reference
// (billing.LockReference), then the wallet, and the audit chain last. All
// changes of one wallet therefore wait for each other on the user row,
// and account deletion, which holds that row too, never meets a half-made
// change.
//
// Design: docs/modules/wallet.md, ADR-0054, ADR-0055.
package wallet
