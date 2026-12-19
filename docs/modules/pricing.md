# Pricing

Migration 00027. Every price follows one rule: **an account's own price if
it has one, else the plan's default for its role.** The model follows
routedns-web's price manager: a role price per plan (customer and reseller
side by side) and per-account overrides with "reset to default".

| Who pays | Default (per plan and currency) | Own price (overrides the default) |
|---|---|---|
| Customer | `plan_prices` (00007), the plan's `prices` | `customer_plan_prices` (00027) |
| Reseller | `plan_reseller_prices` (00027), the plan's `reseller_prices` | `reseller_plans` (00016) |

## Customers

- **Where it applies.** `billing.CreatePlanInvoice` prices every plan
  invoice with `billing.PriceFor`: the customer's own price in the currency,
  else the plan's. That covers online checkout (`POST /api/v1/payments`) and
  payments recorded by staff (`POST /api/v1/admin/payments`). A plan with an
  own price for the customer can be sold to them in that currency even
  without a plan price in it.
- **A free own price** (0) cannot be checked out, like a free plan: grant the
  term instead.
- **Already issued** invoices and payments keep their amounts.
- **Endpoints.** `GET /api/v1/admin/users/{userID}/prices` (`plans:read`);
  `PUT …/prices/{planID}` `{currency, amount_minor}` and
  `DELETE …/prices/{planID}?currency=` (`plans:write`), audited as
  `admin.customer_price_set` and `admin.customer_price_removed`. The customer
  sees their own prices with `GET /api/v1/profile/prices`; the plans page
  shows the plan price struck through beside theirs.

## Resellers

- **Default.** A plan with a reseller price in a reseller's wallet currency
  is offered to **every** reseller in that currency while the plan is
  active, with no per-reseller setup.
- **Own price.** `PUT /api/v1/admin/resellers/{resellerID}/plans/{planID}`
  sets the reseller's own wholesale (and suggested retail) price, overriding
  the default; for a plan without a default it offers the plan to that
  reseller only (the behaviour before 00027).
- **Plan price** (ADR-0046). An active **public** plan without a reseller
  price but with a price in the wallet's currency is offered too, at that
  price as both the wholesale and the suggested retail price (no margin)
  until a reseller price is set here.
- **Reset.** `DELETE …/plans/{planID}` removes the own price: the default
  (or the plan price) applies again, or, without either, the reseller
  can no longer sell the plan.
- `GET /api/v1/reseller/plans` and `GET /api/v1/admin/resellers/{id}/plans`
  return the effective prices with `custom`, `price_source` (`custom`,
  `default` or `retail`) and the plan's `default_wholesale_minor` /
  `default_retail_minor`. `GET /api/v1/admin/resellers/default-plans?currency=`
  shows what a new reseller in that currency would be offered.
- A sale or card batch purchase locks the reseller's own row and the plan row
  (`FOR SHARE`), so a price change waits for a sale in progress and the
  wallet is debited the price the sale saw.

## Web

- **Admin → Price manager** (`/admin/pricing`, `plans:read`; editing needs
  `plans:write`): one row per plan with the customer price, the reseller
  price and the suggested retail price in one currency. Saving changes only
  that currency; prices in other currencies stay.
- **Plan editor:** the customer price and the reseller price.
- **User page → Customer prices:** own prices, with "Reset to plan price".
- **Reseller page → Plans and prices:** every plan the reseller can sell,
  marked *Default* or *Own price*, with "Reset to default".

## Not included

- Percentage discounts, coupons, or prices that change over time.
- Excluding one reseller from a plan that has a default reseller price
  (give it an own price instead, or remove the default).

## Tests

`TestCustomerPrices` (`internal/payments`): permissions, validation, checkout
and staff payments at the own price, other customers and currencies
unaffected, reset, a free own price, audit. `TestDefaultAndOwnResellerPrices`
(`internal/reseller`): the default reaches every reseller in the currency,
the own price overrides it and survives a default change, reset, removal
without a default, other currencies, archived plans, validation.
