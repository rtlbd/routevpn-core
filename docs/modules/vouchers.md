# Vouchers

- **Status:** Implemented (Phase 6), in `internal/vouchers`.
- **Purpose:** Prepaid codes that give one term of a plan.

## Codes

- **Format.** 128 random bits (`crypto/rand`) in Crockford base32
  (26 symbols), plus Crockford's mod-37 check symbol, grouped for reading:
  `XXXXX-XXXXX-XXXXX-XXXXX-XXXXX-XX`.
- **Input.** Case does not matter, hyphens and spaces are ignored, and
  `I`/`L` read as `1`, `O` as `0`.
- **Check symbol.** Every single-symbol typo and every swap of adjacent
  symbols is caught before the database is queried (tested exhaustively
  for both).
- **Storage.** Only `SHA-256(normalised code)` is stored. The codes carry
  128 random bits, so a slow hash is not needed. Each voucher also keeps
  its last 4 symbols (`code_hint`), so support staff can recognise it.
- **Shown once.** Plaintext codes appear only in the batch creation
  response. That response is **never** stored by the Idempotency-Key
  middleware: the creation routes are deliberately not idempotent, and a
  retried request creates a new batch.

## Batches

- **Create.** `POST /api/v1/admin/voucher-batches {plan_id, count, expires_at, note?}`
  needs `vouchers:write`:
  - `count` is 1–1 000;
  - `expires_at` is 1 hour to 5 years ahead;
  - the plan must be active.

  The response holds the codes. Audited as `admin.voucher_batch_created`,
  without the codes.
- **Resellers** buy batches the same way from their wallet
  ([reseller](reseller.md)).
- **Read.** `GET /api/v1/admin/voucher-batches[?reseller_id=]` and
  `GET …/{batchID}` need `vouchers:read`. They show counts by status and
  each voucher's hint, status, redeemer and subscription, never a code.
- **Revoke.** `POST …/{batchID}/revoke {reason}` needs `vouchers:write`.
  It revokes the batch's unredeemed vouchers. Redeemed ones keep their
  effect, and reseller batches are not refunded. Audited as
  `admin.voucher_batch_revoked`.

## Redemption

`POST /api/v1/vouchers/redeem {code}`, by a signed-in customer:

1. **Rate limits.** 10 per user per hour and 30 per IP per hour. Over
   either: `429`.
2. **Code check.** A code that fails the check symbol is rejected without
   a database query.
3. **Account check.** The account must be active (`409 conflict`
   otherwise). This is checked **before** the code is looked up, so the
   answer cannot show whether a code is valid.
4. **Lookup.** The voucher is locked (`FOR UPDATE`) by its hash. Three
   conditions apply:
   - it must be `available`, its batch not revoked, and not expired;
   - an **administrator's batch cannot be redeemed by the administrator who
     created it**, because that would bypass the rule against granting
     yourself a subscription.
5. **Fulfilment.** `subscriptions.Fulfil`, with source `voucher`, either
   creates a subscription or adds one term to the current subscription to
   the same plan. A different current plan gives `409 conflict`. Archived
   plans are still honoured, because the voucher was sold.
6. **Mark redeemed.** `UPDATE … WHERE status = 'available'` must affect
   exactly one row.
7. **Notify and audit.** A `voucher_redeemed` notification is queued, and
   the redemption is audited as `vouchers.redeemed`.

Any unusable code gets the **same** `422 invalid_voucher`, whatever the
reason: unknown, malformed, redeemed, revoked or expired. So the response
cannot tell an attacker anything. One case does differ: a **valid** code
for another plan than the caller's current subscription gives `409
conflict`, because the customer must be told why. Probing this way needs
an active subscription and 128-bit codes; it only helps someone who already
holds a code to check it without spending it. This is an accepted
limitation.

## Metrics

| Metric | Counts |
|---|---|
| `routevpn_vouchers_redeemed_total` | successful redemptions |
| `routevpn_vouchers_rejected_total` | rejections |

The alert `RouteVPNVoucherGuessing` fires on bursts of rejections.

## Tests

- `internal/vouchers/code_test.go`:
  - the format;
  - normalisation;
  - every single-symbol typo and every adjacent swap is rejected.
- `internal/reseller/reseller_test.go`:
  - batch rules;
  - expiry, revocation and a redeemed code;
  - extension of the same plan;
  - **10 parallel redemptions of one code: exactly one wins**;
  - the per-user and per-IP limits.
- The HTTP flow and e2e tests cover the endpoints.
