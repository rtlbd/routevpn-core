# ADR-0021: Reset-safe usage accounting from cumulative counters

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Plans can carry a bandwidth limit per term. Agents read per-peer byte
counters from the VPN engine. Three problems follow:

- **Counters are cumulative and fragile.** They restart from zero when the
  engine or the Agent restarts, and can in theory wrap.
- **Reports are not delivered exactly once.** A report can be delivered
  twice after a stream reconnect, or arrive late and out of order.
- **Agents are not fully trusted.** A compromised or buggy Agent must not
  be able to charge traffic to peers on another node.

## Decision

1. **Report format.** The Agent sends `PeerUsage` events on the `Connect`
   stream. Each carries `PeerUsageSample{peer_id, rx_bytes, tx_bytes, epoch,
   sequence, observed_at}`:
   - the byte counts are cumulative values;
   - `epoch` changes whenever the counters restart (for example the engine
     start time);
   - `sequence` increases within an epoch.
2. **The Core turns samples into deltas.** It compares each sample with the
   last accepted one, kept in `usage_counters` and locked `FOR UPDATE`:
   - **First sample:** the whole value counts.
   - **Lower epoch:** ignored as stale.
   - **Same epoch, sequence not higher:** ignored as a duplicate.
   - **Higher epoch:** the new value counts.
   - **Same epoch, a counter went down:** that counter's new value counts,
     and the ledger row is flagged `reset`.

   A delta is never negative. The unique index
   `(peer_id, epoch, sequence)` on the append-only `usage_ledger` is a
   second guard against double counting.

   **The first sample** is stored with `INSERT … ON CONFLICT DO NOTHING`,
   so two concurrent first reports cannot both count in full.

   **Counters are bounded** at 2⁶²−1 bytes. Larger values are invalid,
   and totals saturate instead of overflowing.
3. **Peers are checked against the node.** A sample counts only if its
   peer is on the reporting node: the gateway passes the node identity
   from the mTLS certificate. Other samples are dropped and counted in a
   metric.
4. **Aggregates in the same transaction.** Each report updates:
   - `usage_daily`, per user, device and UTC day;
   - `usage_terms`, per subscription term. Term `k` covers
     `starts_at + k·duration_days` up to the next term.

   Term rows are updated in subscription-ID order, to avoid deadlocks
   between concurrent reports, and daily rows in (user, device) order.
   Before writing anything, the report locks each peer's user,
   subscription, device and peer row `FOR KEY SHARE`, in that order. That
   is the global order user → subscription → device → peer used by
   `vpn.Connect`, Disconnect and administrative actions. It also
   serialises enforcement with Connect's limit check.
5. **Enforcement.** When a term's total first reaches the plan's limit:
   - `exceeded_at` is set;
   - all of the user's peers are revoked (`bandwidth_exceeded`) through
     the revocation outbox;
   - the user is notified and the event is audited.

   `vpn.Connect` refuses with `403 bandwidth_limit_reached` until the
   next term starts.

## Consequences

- Restarts, replays and reordering cannot inflate or lose accounted
  traffic, except for traffic since the last report before a restart.
  That traffic is lost, not double counted.
- Enforcement lags by at most one report interval plus the revocation
  time. Traffic over the limit in that window is recorded but not
  prevented.
- The ledger grows with every report. Retention and partitioning are
  follow-ups ([known limitations](../../roadmap/known-limitations.md)).

## Alternatives considered

- **Agents send deltas.** Rejected: a lost or duplicated delta is
  invisible, and replay safety would depend on the Agent keeping state.
- **Treat every decrease as a restart without epochs.** Rejected: a
  delayed old report would then count as a reset and double count.
- **Read counters from the engine through the Core.** Rejected: the Core
  never talks to engines directly
  ([ADR-0006](0006-vpn-engine-abstraction-and-3x-ui.md)).
