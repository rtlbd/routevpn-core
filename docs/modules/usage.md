# Usage

- **Status:** Implemented (Phase 6), in `internal/usage`, with enforcement
  in `internal/vpn`.
- **Purpose:** Account for VPN traffic per peer, device, user and
  subscription term, and enforce plans' bandwidth limits.
- **Design:** [ADR-0021](../architecture/architecture-decisions/0021-reset-safe-usage-accounting.md).

## Reports

Agents send `PeerUsage` events on the `Connect` stream
([agent protocol](../grpc/agent-protocol.md#peerusage)):

- **Samples.** Each event holds up to 1 000 `PeerUsageSample`s:
  - `peer_id`;
  - cumulative `rx_bytes` (from the client) and `tx_bytes` (to the
    client);
  - `epoch`, which changes whenever the counters restart;
  - `sequence`, which increases within an epoch;
  - `observed_at`.
- **Gateway.** The gateway passes the samples to `usage.Record` with the
  node ID from the stream's mTLS identity.
- **Rejected samples.** Some samples are dropped and counted in
  `routevpn_usage_samples_ignored_total{reason}`:
  - `invalid`: a nil peer ID, a counter above `MaxCounter` (2⁶²−1 bytes,
    about 4.6 EB, so any two counters sum within `int64`), or an epoch or
    sequence above 2⁶³−1;
  - `foreign_peer`: the peer is not on the reporting node.
- **Several samples for one peer.** Within one report, only the latest is
  used.

There is no polling job: Agents push reports, so the planned
`CollectUsage` job is not needed.

## Deltas

For each sample, `usage_counters` (the peer's last accepted sample)
decides the delta. A peer's first sample is stored with `INSERT … ON
CONFLICT DO NOTHING`. A concurrent report for the same peer waits on the
unique key and then compares against it, so two reports can never both
count as the first. Later samples lock the row `FOR UPDATE`.

| Case | Delta | Ledger flag |
|---|---|---|
| First sample of the peer | the values | — |
| Epoch lower than the last | none (`stale`) | — |
| Same epoch, sequence ≤ last | none (`duplicate`) | — |
| Higher epoch (Agent or engine restarted) | the values | — |
| Same epoch, a counter went down (reset or wrap-around) | that counter's new value | `reset` |
| Same epoch, counters went up | the difference | — |

A delta is never negative.

- **Ledger.** Accepted samples with traffic are appended to `usage_ledger`
  (append-only, unique `(peer_id, epoch, sequence)`). Each row records the
  user, device, node and the subscription the traffic counted against.
- **Daily totals.** `usage_daily` holds per user, device and UTC day
  totals.
- **Term totals.** `usage_terms` holds per subscription term totals.
  Term `k` covers `starts_at + k·duration_days` up to the next term, so
  extending a subscription simply adds terms.
  A term ends with the subscription at the latest.
- **After a plan change** (ADR-0056) a new term starts at that moment. Full
  terms of the new plan are laid out backwards from the end of the
  subscription: they start at `terms_from`, numbered from `terms_base`. The
  days before it are term `terms_base - 1`, with `terms_first_bytes` of data:
  what was left, plus the difference between the plans, and never so little
  that the customer has less in total than without the change (`internal/subscriptions/data.go`). NULL is unlimited.

All of this happens in one transaction:
- **Peers** are processed in ID order.
- **Before anything is written**, each peer's user, current
  subscription, device and peer row are locked `FOR KEY SHARE`, in that
  order. It is the global order used by `vpn.Connect`, Disconnect and
  administrative actions (user → subscription → device → peer). Otherwise
  the inserts' foreign-key checks would lock the peer and the device
  first. Without it, the report deadlocked with connect, disconnect and
  administrative revocation (tested).
- **Daily rows, then subscription terms,** are updated in key order after
  all peers, so concurrent reports from different nodes lock them in one
  order.
- **Totals saturate** at 2⁶³−1 instead of overflowing: in Go and in SQL,
  `LEAST(a, max − b) + b`.
- **Clamped term index.** A subscription that started after the
  transaction's snapshot gets term 0, never a negative index.

## Enforcement

- **Reaching the limit.** When a term's total first reaches the
  subscription's `bandwidth_limit_bytes` (the plan's snapshot):
  - `usage_terms.exceeded_at` is set;
  - a `vpn.revoke_peers` job revokes all of the user's peers with reason
    `bandwidth_exceeded`;
  - a `bandwidth_limit_reached` notification is queued;
  - the event is audited as `usage.limit_reached`.
- **Connect refused.** `vpn.Connect` refuses with **`403
  bandwidth_limit_reached`** while the current term's total is at or over
  the limit. Connecting works again from the next term.
- **No race with Connect.** Connect holds the subscription `FOR UPDATE`
  while it checks the limit. The report's `KEY SHARE` on it serialises the
  two:
  - either Connect sees the limit reached;
  - or its peer exists before the revocation is requested, and is revoked
    with the others.
- **Unlimited plans** (no limit) are counted but never enforced.
- **Lag.** Enforcement lags by one report interval plus the revocation
  time; that traffic is recorded.

## API

Both endpoints default to the last 30 days, limited to 366, and return:
- `current_term`: subscription, term, start, end, bytes, limit,
  `limit_reached`, `exceeded_at`;
- `daily`: per day and device.

| Endpoint | Who |
|---|---|
| `GET /api/v1/usage[?from=YYYY-MM-DD&to=YYYY-MM-DD]` | the customer, own traffic |
| `GET /api/v1/admin/users/{userID}/usage[?from=&to=]` | `usage:read` |

## Metrics

| Metric | Labels or meaning |
|---|---|
| `routevpn_usage_bytes_total` | `direction`: `rx` or `tx` |
| `routevpn_usage_samples_ignored_total` | `reason`: `invalid`, `foreign_peer`, `stale` or `duplicate` |
| `routevpn_usage_limits_reached_total` | terms that reached their limit |

Usage is recorded in the node gateway, so these metrics are on its ops
listener. Alert: `RouteVPNUsageSamplesRejected`.

## Tests

- `internal/vpn/usage_test.go`:
  - `TestUsageDeltas`, a table of steps: first sample, a redelivered
    report, growth, a reset within the epoch, a new epoch, a stale old
    epoch, the latest of a batch, another node's report, values beyond
    int64, and no change;
  - `TestBandwidthLimitEnforced`: limit, revocation, notification, refused
    connect, and the next term.
- `TestUsageEdgeCases` covers:
  - saturation at the maximum counters, with an invalid sample in the same
    batch;
  - concurrent first reports;
  - a report waiting for the subscription lock;
  - a subscription that starts in the future.
- `TestUsageAndConnectDoNotDeadlock` races reports with
  disconnect/connect cycles.
- `TestUsageLockOrderAgainstOtherTransactions` holds the locks of
  Disconnect, an administrative revocation and Connect around a report.
  All three deadlocked before the lock order was complete.
- `internal/app/nodegw`: the stream test sends a real `PeerUsage` event
  and checks the ledger.
