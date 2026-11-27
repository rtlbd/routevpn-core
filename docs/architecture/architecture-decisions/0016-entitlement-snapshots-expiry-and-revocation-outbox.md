# ADR-0016: Entitlement snapshots, scheduled expiry and the revocation outbox

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Subscriptions must keep their terms when plans change, end on time even if
a job is lost, and remove VPN access when they end. Peer provisioning
(Phase 5) does not exist yet, but revocations requested now must not be
lost.

## Decision

- **Snapshot:** a subscription copies the plan's limits (duration, device
  limit, bandwidth, tier, regions, code and name) at activation. Plans are
  archived, never deleted.
- **Clock:** all period arithmetic uses the database clock (`now()` in SQL).
- **Expiry:** each grant or extension enqueues `subscriptions.expire` at
  `ends_at`, keyed by subscription and end time. The handler re-checks the
  period under a row lock and is a no-op unless it is over. A 5-minute sweep
  expires anything overdue. Renewal counts from `max(now, ends_at)`.
- **Device limit:** registration locks the user's active subscription row
  `FOR UPDATE` before counting devices.
- **Revocation outbox:** every change that removes access enqueues a
  `vpn.revoke_peers` job (target: user, device or device key; a reason) in
  the same transaction, on a dedicated `provisioning` queue that has no
  consumer until Phase 5. The Phase 5 handler must treat targets without
  peers as done.
- **Lock order** across modules: user row, then subscription or device row,
  then `audit.Record` last. Hooks called inside another module's
  transaction never write audit records.

## Consequences

- Editing a plan cannot change existing contracts.
- Expiry survives worker restarts and lost jobs; the worst case is a delay
  of one sweep interval.
- Revocation intent is durable from day one; Phase 5 consumes the backlog
  without a data migration. Until then the jobs accumulate on the
  `provisioning` queue (excluded from the backlog alert).
- Device registration for one user is serialised; different users do not
  contend.

## Alternatives considered

- **Reading limits from the plan at use time:** simpler, but changes
  customers' terms silently.
- **A cron job only (no per-subscription job):** fewer jobs, but expiry
  latency equals the cron interval.
- **Revoking peers synchronously in the request:** impossible before Phase 5
  and fragile afterwards (node outages must not fail a user's request).
- **A no-op revocation handler in Phase 3:** would mark work as done that was
  never done.
