# Subscriptions

- **Status:** Implemented (Phase 3) for administrator grants. Activation from
  payments and vouchers arrives in Phase 6. Code: `internal/subscriptions`.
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
  status or entitlement from a client; Phase 3 activation is by an
  administrator, Phase 6 adds verified payments and vouchers.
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

## Not in Phase 3

- Activation from payments and vouchers, renewal by the customer (Phase 6).
- Expiry reminders (notifications, Phase 6).
- Changing the plan of a current subscription (upgrade/downgrade).
- Starting a subscription in the future.
