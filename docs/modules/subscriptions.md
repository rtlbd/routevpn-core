# Subscriptions

- **Status:** Implemented. Administrator grants came in Phase 3; Phase 6
  added activation from payments, scratch cards and reseller sales
  (`Fulfil`). Code: `internal/subscriptions`.
- **Purpose:** Track entitlement to VPN service over time.

## Model

A subscription belongs to one user and one plan, and holds a **snapshot** of
the plan's limits (see [plans](plans.md)). Timestamps are set by the
database clock: `starts_at` is the activation time and `ends_at` the end of
the period.

```mermaid
stateDiagram-v2
  [*] --> active: grant
  active --> suspended: suspend
  suspended --> active: reactivate (period not over)
  suspended --> expired: reactivate after the end / expiry
  active --> expired: period over
  active --> cancelled: cancel now / period over with cancel_at_period_end
  suspended --> cancelled: cancel now / account deleted
  active --> cancelled: account deleted
  expired --> [*]
  cancelled --> [*]
```

`active` and `suspended` are **current**; `expired` and `cancelled` are
terminal. `end_reason` says why a subscription ended: `expired`,
`cancelled`, `cancelled_at_period_end` or `account_deleted`.

## Rules

- **Status comes only from server-side records.** No endpoint accepts a
  status or entitlement from a client. A subscription comes from one of
  four sources: an administrator, a confirmed payment, a scratch card, or a
  reseller sale (`source`: `admin`, `payment`, `card`, `reseller`; `card`
  was `voucher` before migration 00030).
- **At most one current subscription per user**, enforced by a partial unique
  index; a second grant returns `409 conflict` (extend instead). Ten
  concurrent grants produce exactly one subscription (tested).
- **Grant** requires an `active` account (verified e-mail, not suspended) and
  an active plan.
- **Extend** adds days to `max(now, ends_at)`: a period that is over but not
  yet processed does not get time back retroactively. Active or suspended
  subscriptions only.
- **Suspend** (reason required) keeps the period running; **reactivate**
  returns to active, or ends the subscription if the period finished
  meanwhile.
- **Cancel** now, or at the end of the period (`cancel_at_period_end`; the
  subscription stays usable). A scheduled cancellation can be withdrawn.
- **Expiry** is idempotent: running it again, or for a subscription that was
  extended since the job was scheduled, does nothing.
- Every change writes, in one transaction: the new state, an append-only
  `subscription_history` row (database triggers reject UPDATE, DELETE and
  TRUNCATE), an audit entry and any follow-up job. Losing access (suspension,
  cancellation, expiry) queues a `vpn.revoke_peers` job for the user (see
  [devices](devices.md#revocation-outbox)).
- Administrative actions follow the privilege hierarchy: no action on your
  own subscription, none on a more privileged account
  (`users.Service.CheckManage`).
- Locking order: the user row (through `CheckManage`), then the subscription
  row, audit last. The same order is used by device registration, so the
  modules cannot deadlock against each other.

## Fulfilment (purchased terms)

`subscriptions.Fulfil(ctx, tx, FulfilRequest)` is the single path for
purchased terms. It is used by payments, scratch cards and reseller sales, and
runs inside the caller's transaction. The caller authorises the operation
and writes the audit event.

- **New subscription.** If the user has no current subscription, `Fulfil`
  creates one: `active`, starting now, one term long.
- **Extension.** If the user has a current subscription to the **same
  plan**, it is extended by one term from `max(now, ends_at)`.
  - A scheduled cancellation is withdrawn, because the user paid to
    continue.
  - A suspended subscription stays suspended, with its period extended.
- **Another plan.** If the current subscription is for **another plan**,
  `Fulfil` returns `ErrPlanChange`. A payment is then held for review; a card
  or a sale gets `409 conflict`.
- **Plan change** (ADR-0056). Only the customer's wallet asks for one
  (`FulfilRequest.Change`, [wallet.md](wallet.md#changing-the-plan)). The
  subscription must be active. It keeps its row, start and history:
  - The snapshot of the plan is replaced (name, limits, tier, regions,
    `duration_days`). `ChangeKeepingEnd` keeps the end, `ChangeAddingTerm`
    adds a term. The history event is `plan_changed`.
  - A new traffic term starts, with the data that was left and the difference
    between the plans for the days left ([usage.md](usage.md)).
  - Connections to nodes outside the new tier and regions are revoked
    (`provisioning.RevokeUnserved`); the fleet reconciler does the same for
    fleet installations and brings back those a used-up data limit removed.
- **Eligibility.**
  - The account must be `active`.
  - The plan must be active. Cards and provider confirmations may use
    an archived plan, because the term was already sold.
- **Bookkeeping.** History rows (`activated`, `extended`,
  `cancellation_withdrawn`) and the expiry job are written as for
  administrator actions.
- **Locks,** in order: the user row (`FOR UPDATE`), then the plan
  (`FOR SHARE`), then the current subscription (`FOR UPDATE`).

## Expiry scheduling

- Every grant and extension enqueues `subscriptions.expire` with
  `run_at = ends_at` and the idempotency key `<subscription id>:<ends_at µs>`,
  so each end time has exactly one job and earlier jobs become no-ops.
- The worker task `subscription_expiry_sweep` (every 5 minutes, one instance
  at a time) expires anything overdue, covering a job that was
  dead-lettered or a database restored without its jobs.
- Expiry ends the subscription as `expired`, or as `cancelled` when
  cancellation at period end was scheduled, and queues peer revocation.
  Its audit entry is `subscriptions.ended` with the `system` actor.

## Account lifecycle

The users module calls hooks inside its own transaction: deleting an
account cancels its current subscription (`end_reason = account_deleted`).
Suspending an account leaves the subscription unchanged (its period keeps
running); VPN access is revoked by the devices hook.

## API

| Endpoint | Access |
|---|---|
| `GET /api/v1/subscriptions/current` | owner; `data: null` without one; includes `devices_used` |
| `GET /api/v1/subscriptions` | owner, cursor-paginated |
| `GET /api/v1/admin/subscriptions` (`user_id`, `status`, cursor), `GET …/{id}`, `GET …/{id}/history` | `subscriptions:read` |
| `POST /api/v1/admin/subscriptions` (grant; Idempotency-Key) | `subscriptions:write` |
| `POST …/{id}/extend` (Idempotency-Key), `…/suspend`, `…/reactivate`, `…/cancel`, `…/withdraw-cancellation` | `subscriptions:write` |

The owner's view omits who granted the subscription and the internal
suspension reason.

## Audit and metrics

Audit: `admin.subscription_granted`, `admin.subscription_extended`,
`admin.subscription_suspended`, `admin.subscription_reactivated`,
`admin.subscription_cancelled`, `admin.subscription_cancellation_withdrawn`,
`subscriptions.ended` (system). Metric:
`routevpn_subscription_events_total{event}`.

## Tests

`internal/subscriptions/subscriptions_test.go`: snapshot and history,
concurrent grants, extension arithmetic (future and lapsed ends), every
state transition and the invalid ones, expiry and the sweep (including
cancellation at period end and suspended subscriptions), reactivation after
the end, authorization (permission, self, hierarchy), pagination, account
deletion. The worker processing a real `subscriptions.expire` job was
verified on the compose stack.

Phase 6 paths are tested in the payments, reseller and cards packages.
Those tests cover grant and extension, plan-change refusal, withdrawal of a
scheduled cancellation, and archived plans.

Automatic renewal and plan changes from the wallet are decided and paid for by
[payments](payments.md#automatic-renewal-worker); here a
renewal is an ordinary extension by the system (`Fulfil`).

Expiry reminders are sent by [notifications](notifications.md). Traffic per
term is accounted by [usage](usage.md).

## Not implemented yet

- Recurring payments through a provider. A plan can renew by itself from the
  customer's wallet ([wallet.md](wallet.md#automatic-renewal)).
- Starting a subscription in the future.
