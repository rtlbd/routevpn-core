# Resellers

- **Status:** Implemented (Phase 6), in `internal/reseller`.
- **Purpose:** Partners who sell RouteVPN to their own customers from a
  **prepaid wallet**.
- **Design:** [ADR-0020](../architecture/architecture-decisions/0020-payment-provider-interface-and-ledgers.md);
  onboarding, plans without a reseller price and optional 2FA:
  [ADR-0046](../architecture/architecture-decisions/0046-reseller-onboarding.md);
  API keys:
  [ADR-0052](../architecture/architecture-decisions/0052-reseller-api-keys.md).

## Model

- **Account.** A reseller is a user account (`resellers.user_id`, unique)
  with a name, a status (`active`/`suspended`), a wallet currency and
  `balance_minor`. The account is either an existing one or created in the
  same step (see `POST /admin/resellers` below).
- **Plans.** A reseller may sell every plan it is **offered**, each at a
  **wholesale price** (in the wallet currency, debited per term or card)
  and an optional suggested **retail price**. The price comes from the
  first of (`price_source`):
  1. `custom`: the reseller's own price in `reseller_plans`;
  2. `default`: the plan's default reseller price in
     `plan_reseller_prices` for the wallet currency (active plans);
  3. `retail`: for an **active, public** plan with a price in the wallet
     currency, that price, as the wholesale and the suggested retail price.

  So every active public plan priced in the wallet's currency can be sold
  without per-plan set-up; without a reseller price (set in the price
  manager) the reseller pays the plan's price and earns nothing on it.
- **Customers.** `reseller_customers` links customers to their reseller.
  A customer belongs to at most one reseller, and **only accounts the
  reseller invited** are ever linked. Existing accounts cannot be claimed.

## Wallet

- **Never negative.** `CHECK (balance_minor >= 0)`, and every change runs
  under `SELECT … FOR UPDATE` on the reseller row. Concurrent purchases are
  serialised, and one that does not fit fails with
  `409 insufficient_balance`. The CHECK is a second guard.
- **Lock order.** Every path locks the reseller's **user row** first, then
  the reseller row:
  - administrative actions lock it `FOR UPDATE` (through `CheckManage`);
  - the reseller's own purchases and invites lock it `FOR KEY SHARE`.

  A purchase inserts rows that reference that user (`granted_by`,
  `created_by`). Their foreign-key checks would otherwise lock the user
  after the reseller row, and deadlock against an administrator crediting
  the wallet at the same moment (tested).
- **Ledger.** Every change appends a row to `reseller_transactions`
  (append-only) with the new `balance_after`:

  | Kind | Amount | By |
  |---|---|---|
  | `credit` | > 0 | an administrator, for money the reseller paid |
  | `adjustment` | ≠ 0 | an administrator, to correct a balance (never below zero) |
  | `subscription` | −wholesale | the reseller, selling one term |
  | `card_batch` | −wholesale × count | the reseller buying scratch cards, or staff issuing a batch to the reseller (`voucher_batch` rows from before migration 00030 remain) |

- **Margin.** Purchases record the quantity, the wholesale unit price, the
  suggested retail value and the margin (retail − wholesale). The margin
  is informational: resellers set their own prices.
- **Reconciliation.** `reseller.Reconcile` checks two things for every
  wallet: that the ledger sums to the balance, and that each row's
  `balance_after` follows from the previous row.

## Reseller endpoints (`/api/v1/reseller/…`)

- **Who can call them.** Each endpoint is authorised by the caller's own
  reseller record: a caller who is not a reseller gets `403 forbidden`.
  Two-factor authentication is **optional** for resellers (ADR-0046); the
  dashboard offers a guided set-up. Staff endpoints still require it.
- **Suspended resellers** can still read, but not invite, sell or buy.
  Their customers keep their service.

| Endpoint | Effect |
|---|---|
| `GET /reseller/account` | Wallet and status |
| `GET /reseller/transactions` | Wallet ledger; each row names its plan, customer and card batch as they are called now |
| `GET /reseller/business` | How many customers (all, ending within 7 days, without a plan) and what the purchases of this month and last month cost, see [Figures](#figures) |
| `GET /reseller/plans` | Offered plans with prices |
| `GET /reseller/customers?term&q&cursor&limit` | Own customers with their current subscription, in pages. `term`: `any`, `ending` (within 7 days, the first to end first) or `none` (no current subscription), each without deleted accounts; `q`: part of the e-mail address |
| `GET /reseller/customers/{userID}` | One own customer (others: `404`) |
| `POST /reseller/customers {email, name?, password?, plan_id?}` | Create a **new** account (ADR-0045). With `password` the account is `active` at once (its address counts as confirmed on the reseller's word; no e-mail about the password) and audited as `reseller.customer_created`; `plan_id` then sells it one term of an offered plan in the same transaction, like the endpoint below (not enough balance: `409 insufficient_balance`, nothing created). Without `password` it uses `auth.Service.Invite`: the customer gets an invitation e-mail to choose a password, audited as `reseller.customer_invited`. An existing address gives `409 conflict`. Resellers can therefore tell whether an address has an account. This is accepted: resellers are vetted partners, the rate limit is 50 per reseller per hour for both, and every creation is audited. |
| `POST /reseller/customers/{userID}/subscriptions {plan_id}` | Sell one term of an offered plan to an own customer, through `subscriptions.Fulfil` with source `reseller`. Debits the wholesale price. The customer must be active: created with a password, or an invitation accepted. Audited as `reseller.term_sold`. |
| Card manager: `GET /reseller/card-stats`, `GET /reseller/card-batches[/{batchID}]`, `POST /reseller/card-batches {name, plan_id, count}`, `GET /reseller/cards`, `POST /reseller/cards/reset`, `POST /reseller/cards/{cardID}/reset`, `POST /reseller/cards/{cardID}/reveal` | Buy scratch cards for an offered plan (debits wholesale × count; the numbers are returned once, with the balance before and after; audited as `reseller.cards_bought`), and follow and reset the cards of its own batches. Each card shows its owner: the full address for the reseller's own customers, a partly hidden one otherwise. The number of an unused card can be shown again, one card at a time (`reseller.card_revealed`, 20 per hour). See [cards.md](cards.md). |

### Figures

`Business` (`customers.go`) counts customers with the same conditions as
the listing, so each count is the length of the list it stands for. The
money is summed from the ledger per calendar month in `Asia/Dhaka`: plans
sold, cards bought, and the margin at the **suggested** retail prices. The
Core does not know what a reseller really charged; purchases without a
suggested price count as no margin. Corrections by staff
(`adjustment`) are not subtracted. Index `reseller_transactions_time_idx`
(00080) keeps the sums to the rows of two months.

## API keys (00073, ADR-0052)

A reseller's website or bot can use the endpoints above with a key,
`Authorization: Bearer rvk_…`, once an administrator turned the API on.

| Endpoint | Effect |
|---|---|
| `GET /reseller/api-keys` | The settings, what the keys spent in 24 hours, and the keys |
| `POST /reseller/api-keys {name, scopes?, daily_limit_minor?, allowed_ips?, password, code?}` | Make a key; the answer shows it once. E-mailed, audited `reseller.key_created` |
| `POST /reseller/api-keys/{keyID}/revoke` | Turn it off for good. Audited `reseller.key_revoked` |

- **What a key may do** is declared per endpoint in `resellerRoutes`
  (`internal/app/api/v1/routes.go`), equal to the spec's `resellerKey`
  requirement (tested), and checked again in this module:

  | Permission | Opens |
  |---|---|
  | every key | account, business, transactions, plans, customers, card statistics, batches and cards |
  | `cards` | `POST /reseller/card-batches`, `…/{batchID}/export` |
  | `customers` | `POST /reseller/customers`, `…/{userID}/subscriptions` |
  | none (session only) | card reset, showing a card's number, everything about keys |

- **Spending limits.** `checkSpend` sums the ledger rows with an
  `api_key_id` of the last 24 hours under the reseller's lock: the key's
  own limit and the reseller's, `409 spend_limit_reached`. `liveKey` reads
  in the same transaction that the key and the switch are still on. Lock
  order: user, reseller, key.
- **Requests.** 300 a minute for each key from all its addresses together
  (`ruleAPIKey`, `429 rate_limited`), on top of Nginx's limit per address.
  It lets requests through while Valkey is unavailable.
- **`reference`** (required with a key, optional in a session) makes a card
  order safe to repeat: `reseller_card_orders` holds it with the batch. A
  repeated order returns the numbers of the cards still unused
  (audited, 30 an hour) and debits nothing; the same reference with other
  contents, or from another key, is `409 conflict`. Administrators can send
  one too when they issue cards to a reseller (`IssueCards`, ADR-0057); the
  dashboard always does. Both name orders in the same list: a reference
  the reseller used for the same name, plan and count answers with that batch.
- **A key's reach into the stock.** It exports only batches it bought
  (`boughtWithKey`; others are `404`) and finds cards by their last 1–4
  digits, not by the full number.
- **Selling a term** with a key needs an `Idempotency-Key`.
- **Deleting the account or resetting its password** revokes its keys
  (`reseller.keys_revoked`).
- **`api_key_id`** on `…/transactions` (the reseller's and the
  administrator's) lists what one key bought.
- **Dashboard.** `/reseller/api` has the keys and a guide with samples in
  six languages; `/admin/resellers/{id}` has the switch, the limit and the
  keys. The guide's address is `base_url` (`PUBLIC_URL` + `/api/v1`), or
  the dashboard's own when `PUBLIC_URL` is not set. The guide is data in
  `web/src/lib/apidocs.ts`: its bodies and answers are typed by the
  specification, `apidocs.test.ts` compares permissions, headers and error
  codes with it, and `e2e/support/resellerApi.ts` runs every Node sample
  as shown. **Change it together with the endpoints it describes.**

## Administrator endpoints (`/api/v1/admin/resellers/…`)

| Endpoint | Permission |
|---|---|
| `GET /admin/resellers?q&status&balance&currency&sort&cursor&limit` | `resellers:read`. Search (shop name or e-mail), filters and sort, cursor-paginated |
| `GET /admin/resellers/summary` | `resellers:read`. Total, active, suspended and zero-balance counts |
| `GET /admin/resellers/default-plans?currency=` | `resellers:read`. What a new reseller in that currency would be offered, at what price |
| `GET /admin/resellers/{id}`, `…/transactions`, `…/plans`, `…/customers`, `…/business` | `resellers:read` |
| `POST /admin/resellers {user_id \| account, name, currency, deposit?}` | `resellers:write`, plus `users:create` for `account`. One transaction: an existing active account (`user_id`) or a new one with a password (`account {email, password, name?}`, created as in ADR-0045), the `reseller` role, the wallet and an optional opening `deposit {amount_minor, reason}` recorded as a `credit` |
| `PATCH /admin/resellers/{id} {name}`, `POST …/suspend {reason}`, `POST …/reactivate` | `resellers:write` |
| `POST …/credit {amount_minor, reason}`, `POST …/adjust {amount_minor, reason}` | `resellers:write` |
| `PUT …/plans/{planID} {wholesale_minor, retail_minor?}`, `DELETE …/plans/{planID}` | `resellers:write` |
| `GET …/api` | `resellers:read`. API settings and keys (ADR-0052) |
| `PUT …/api {enabled, daily_limit_minor?, reason}`, `POST …/api-keys/{keyID}/revoke` | `resellers:write`. Audited `admin.reseller_api_changed`, `admin.reseller_key_revoked` |

- **No self-administration.** Every write applies `users.CheckManage` to the
  reseller's account. Nobody manages their own reseller record or credits
  their own wallet, and the usual role hierarchy applies.
- **Audited.** All writes are audited (`admin.reseller_*`), with amounts
  and reasons.
- **Account hooks.** Deleting a reseller's account suspends the reseller.
  A suspended account needs nothing extra, because it cannot sign in.

## Tests

`internal/reseller/reseller_test.go`:
- administration: no self-administration, validation, plans, credit and
  adjustment;
- **scope isolation**: another reseller's customer and pre-existing
  accounts are refused;
- sales and the margin calculation;
- an insufficient balance;
- **concurrent purchases never overdraw**: 12 sales and 3 card batch
  purchases race for a wallet that covers 5 terms; the final balance and
  the ledger reconcile;
- card batches: purchases, staff issuing to a reseller, listings, statistics and resets scoped to the reseller;
- **administrative wallet actions racing purchases do not deadlock**: 25
  rounds of credits, card purchases, sales and renames; without the
  lock order the same test hit 49 deadlocks;
- an administrator cannot redeem their own batch, and an inactive account
  is refused before the code is looked up;
- the deleted-account hook.

`internal/reseller/apikeys_test.go` covers API keys: making, limits under
concurrent purchases, the 24-hour window, networks, revoking, repeated
orders. `internal/app/api/reseller_apikeys_integration_test.go` sends a key
to every reseller and admin route.

The HTTP flow and e2e tests cover the endpoints, including that a reseller
without 2FA is allowed and a non-reseller is refused.

## Prices (00027)

A plan's **default reseller price** (Price manager, or the plan's
`reseller_prices`) offers it to every reseller in that currency; a row in
`reseller_plans` is the reseller's **own price** and overrides it. See
[pricing.md](pricing.md).
