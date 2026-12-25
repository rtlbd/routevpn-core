# ADR-0057: A lost answer never charges twice

- **Status:** Accepted
- **Date:** 2026-12-24
- **Migration:** `00079_idempotency_applied`
- **Amends:** [ADR-0015](0015-idempotency-key-store.md)
- **Extends:** [ADR-0052](0052-reseller-api-keys.md)

## Context

A request with an `Idempotency-Key` that ended with a 5xx released its key,
so that a retry could run. But a 5xx does not prove that nothing happened: a
connection to PostgreSQL that is lost while a transaction commits gives an
error although the transaction may be committed. A retry then charged a
second time.

The dashboard had a second way to the same result. Several forms made a new
key for every click, so a click after a lost answer was a new request. The
purchase of cards in the dashboard sent neither a key nor a `reference`.

## Decision

1. **The operation says itself that it was carried out.** An operation that
   moves money or adds time runs in `idempotency.Apply`. The last statement
   of its transaction sets `applied_at` on the row of the request's key.
   Charge and mark commit together or not at all.
2. **A key is released only while it is not marked.** The release waits for
   the row lock of a commit that is still on its way, so it sees how it
   ended. If that takes longer than 5 seconds, the key stays blocked, as for
   every unknown outcome in ADR-0015.
3. **`409 already_done`** is the answer when the operation was carried out
   and its response was lost: for the request itself, and for every repeat
   with the key within 24 hours. The original response is not rebuilt; the
   client reads the current state.
4. **An order of cards is paid once per `reference`**, also when an
   administrator issues cards to a reseller. Card numbers must not be stored
   for a replay, so `Idempotency-Key` stays unsupported there.
5. **The dashboard repeats the same request** while it does not know the
   outcome, and does not let a form of the staff be edited in between. It
   treats `already_done` as success, and says that nothing was charged
   again. The forms that create an account say so and stay open, because
   they hold its password.

## Consequences

- Services that change money or time import `internal/platform/idempotency`.
  It knows nothing about responses: only the row's ID travels in the
  request's context. Outside a request (worker, CLI) `Apply` is a plain
  transaction.
- One more UPDATE by primary key in such a transaction.
- `TestLostAnswersAreNotChargedTwice` cuts the connection during the commit
  of each of these routes. A route added to the list must be added there, or
  be named as one that a repeat does no harm.
- A checkout with a payment provider (`POST /payments`) does not use it: the
  provider is called after the first commit, and the customer pays there for
  one payment only.
- A client that sends no key, or a new one for each try, is not protected.
  Buying with `expected_ends_at` still protects a customer's renewal.

## Alternatives considered

- **Ask the database for the transaction's status** (`pg_xact_status`)
  after a failed commit: needs a working connection at that moment, and
  leaves a crash of the API uncovered.
- **Never release a key after a 5xx:** safe, but an ordinary failure would
  then block the same request for 24 hours.
- **Store the response in the operation's transaction:** exact replays, but
  every service would have to know its HTTP response (rejected in ADR-0015).
