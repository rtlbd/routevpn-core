# ADR-0028: Peers outlive a disconnect; idle peers are swept and the Agent batches peer changes

- **Status:** Accepted
- **Date:** 2026-11-30

## Context

On 3x-ui v3.10.0, every change of an AmneziaWG inbound's clients makes the
panel replace the inbound's whole peer set. The established session of every
client on the inbound is lost. Each client recovers only when WireGuard's own
timers give up on the old session: 10 s keepalive plus 5 s rekey timeout. 3x-ui
also restarts Xray within its 30 s check after each change.

Measured with a real AmneziaWG tunnel (a second 3x-ui as the client, an HTTP
request through the tunnel every 0.3 s). Each change was made after the tunnel
had been stable for at least 50 s:

| Change | Tunnel without traffic |
|---|---|
| add one client | 15 s |
| bulk add of ten clients (one `clients/bulkCreate`) | 16 s |
| delete one client | 15 s |
| bulk delete of ten clients (one `clients/bulkDel`) | 15 s |

The Xray restarts that followed caused no further gap in this measurement.
[ADR-0006](0006-vpn-engine-abstraction-and-3x-ui.md) recorded 0–28 s, which
matches one or two overlapping changes.

**3x-ui v3.12.0 (2026-12-06), which the Agent now requires, behaves the
same.** The same four changes, measured the same way, gave 15 s, 16 s, 15 s
and 15 s. Its in-place peer changes apply to plain WireGuard inbounds only.

Until now the Core removed a device's peer on every `POST /vpn/disconnect`. The
Agent applied each command with its own panel call. One app toggle (off, then
on) therefore cost every client on the inbound two outages of about 15 s. A
burst of connects or revocations cost one outage per peer. On a busy node,
users would be interrupted all the time.

The reset is 3x-ui's behaviour; neither the Core nor the Agent can stop it.
Both can change how often it happens.

## Decision

1. **A disconnect keeps the peer.**
   - `POST /api/v1/vpn/disconnect` no longer revokes. It checks that the device
     is the caller's and changes nothing on the node.
   - The next connect returns the same peer (the existing rule), so a reconnect
     costs no change at all.
   - Connect records the use in `vpn_peers.last_used_at` (migration 00024).
2. **Idle peers are swept.**
   - The worker's `vpn_idle_peer_sweep` runs every 5 minutes.
   - It revokes, with the new reason `idle`, active peers that have had neither
     a connect nor a reported handshake for `VPN_PEER_IDLE_TTL`. The default is
     24 h; the allowed range is 1 h to 90 days.
   - It takes at most 500 peers per transaction, with `FOR UPDATE SKIP LOCKED`.
     A connect that holds the peer keeps it. A connect that comes after the
     sweep's lock waits, finds the peer `revoking` and places a new one.
   - The sweep's removals are queued together, so the Agent can apply them as
     one change.
3. **Entitlement revocations are unchanged.** These remove the peer at once, as
   before:
   - a revoked device;
   - a suspended or ended subscription;
   - a suspended or deleted account;
   - a reached bandwidth limit;
   - an administrator;
   - a move to another node.
4. **The Agent batches peer commands** (routevpn-agent).
   - `EnsurePeer` and `RevokePeer` commands that arrive within `BATCH_WINDOW`
     (default 1 s, at most 5 s) are applied together. That is one `Inspect`,
     one `clients/bulkDel` and one `clients/bulkCreate`: one reset instead of
     one per peer.
   - A `Reconcile`, or a second command for a peer already in the batch, ends
     the batch, so order is kept.
   - Each command gets the result it would get alone.
   - The Core already sends the commands of concurrent jobs together: it claims
     pending commands every dispatch interval, and the worker runs
     `WORKER_CONCURRENCY` jobs at once.

## Consequences

- **Fewer resets.**
  - Reconnects cost nothing.
  - What remains are first connects of new devices, moves and revocations.
  - Those that arrive within one batch window share one reset per inbound.
  - Unused peers go in sweeps, many at once.
- **A disconnect no longer cuts access.** After a disconnect, the device's key
  keeps working until the idle sweep removes the peer. A disconnect was never a
  security control: the key is the device's own, and the device and its
  entitlement are still valid. Cutting access is what device revocation is for,
  and it remains immediate. Clients and documentation must say so.
- **Unused peers hold capacity.** They keep their address and node slot
  (`max_peers`) for up to `VPN_PEER_IDLE_TTL` after their last use. Size pools
  and `max_peers` with that in mind, or lower the TTL.
- **Connect latency.** A new device waits up to `BATCH_WINDOW` (1 s by default)
  longer before its peer is applied. The Core waits 20 s for a command's
  result, so `BATCH_WINDOW` is capped at 5 s.
- **Still reset by:**
  - a new device's first connect;
  - a move;
  - every revocation.
  Each resets all sessions on the peer's inbound, once per batch. More inbounds
  (engines) per node spread this: a change resets only its own inbound's
  sessions. Xray's restart within 30 s, shared by all inbounds of the instance,
  caused no measurable gap.
- **The e2e tests** connect two devices and revoke them together, and check
  that each pair reached 3x-ui as one change. Disconnect checks now expect the
  peer to stay; removal is tested with an administrator's revocation.

## Alternatives considered

- **Agent-side batching only.** Rejected as the whole fix. It merges bursts, but
  changes spread over time still cost one reset each, and every app toggle
  would still cost two.
- **A minimum interval between changes per inbound** (for example one per
  minute). Rejected. A new device would wait up to that long, past the Core's
  20 s command deadline. With steady churn, everyone would still lose 15 s
  every interval.
- **Configuring the AmneziaWG interface directly** (adding peers without
  `replace_peers`). Rejected: 3x-ui owns the interface and replaces its peers
  on its next change. It would also need the Agent to hold `CAP_NET_ADMIN`.
- **Provisioning a peer when a device is registered.** Rejected for now. The
  node is chosen at connect time from the requested region and the scheduler's
  state, so it would only move the change, not remove it.

## Amendment: nodes that could not report (2026-12-13)

**Problem.** Decision 2 reads "no reported handshake for the TTL" as "not
used for the TTL". That holds only while the node can report. Handshakes
reach the Core over the Agent's Connect stream only, and the Core drops a
handshake that is more than 10 minutes old when it arrives
(`sessions.Timeout`). After a longer interruption the Core cannot tell "not
used" from "used, but the node could not say so", and the sweep took the
first reading:

- An Agent that was disconnected for longer than the TTL lost every peer
  whose owner had not called connect meanwhile, although the tunnels kept
  working.
- After an outage of the Core, or a restore from a backup, the sweep ran
  when the worker started (periodic tasks run at once), before any node had
  reported, and revoked every peer whose recorded use was older than the
  TTL.
- A node that sent heartbeats while its engine was down for the Agent was
  treated like a node on which nobody used the VPN.

A customer who uses a saved configuration
([ADR-0034](0034-core-held-device-keys.md)) never calls connect again. The
reported handshake is the only sign of their use, and a revoked peer is a
configuration that stops working without a message.

**Invariant.** Time during which a peer's node could not report handshakes
does not count as idle time, and the sweep never revokes a peer whose node
is not reporting now.

**Decision.**

1. **The sweep considers only peers of a node that is reporting now.** The
   node is `healthy`, and its last heartbeat and the gateway's confirmation
   of its stream are both at most 90 s old (`StreamFreshness`, the window
   the scheduler already uses). A node whose Agent cannot use the panel
   reports `ENGINE_STATUS_DOWN` and is not healthy. A node with heartbeats
   but no stream is not reporting either.
2. **The heartbeat that ends a long gap restarts the idle clocks of the
   node's peers.** `vpn_peers.last_used_at` of its `provisioning` and
   `active` peers is set to now, in the transaction that records the
   heartbeat, so the sweep never sees a reporting node with clocks from
   before the gap.
   - "Long" is more than 5 minutes: half of `sessions.Timeout`, derived from
     it in code (`provisioning.MaxReportingGap`). After a shorter gap the
     Agent's next report still arrives inside the window. Half, because the
     gap is measured between heartbeats, while handshakes come back with
     the stream, on its own schedule.
   - The gap is measured from when the node was last known to report, read
     from the status row before the heartbeat overwrites it: the previous
     heartbeat of a healthy node (an outage of the gateway or of the whole
     Core, a restored database), or the last change of health or reason of
     an unhealthy one, whichever is earlier. The first heartbeat after an
     enrolment always restarts, because enrolment erases the record.
   - A gateway restart during a deploy, an Agent reconnect and other short
     interruptions restart nothing.
3. **`last_used_at` now means "start of the idle clock"**: the last connect
   that created or returned the peer, or the end of the last long gap of
   its node, whichever is later. The column is read by the sweep only and
   is not part of any API.
4. **No change to the schema, the API or the Agent protocol.** The Agent
   needs no change for this.

**Consequences.**

- A peer is removed as idle only after a full TTL in which its node could
  have reported a handshake and did not, as long as ended sessions are kept
  at least one TTL: the sweep finds handshakes in `vpn_sessions`, which
  `data_retention` prunes. The worker's configuration is refused when
  `RETENTION_VPN_SESSIONS_DAYS` is on (greater than 0) and shorter than
  `VPN_PEER_IDLE_TTL`.
- After a long outage of a node, or of the Core, every peer of the nodes
  concerned gets a full TTL again. After a restore that is every peer of
  every node.
  Unused peers hold their address and slot that much longer. A node that
  is away for more than 5 minutes at least once per TTL never has an idle
  peer swept.
- The restart is one `UPDATE` of at most 20 000 rows per node, on the
  heartbeat that ends a gap only. For a node at that limit it took 0.9 to
  1.7 s on the local test database (an ordinary heartbeat takes
  milliseconds). The gateway allows 10 s; a heartbeat that fails changes
  nothing and the next one finds the same gap. After an outage of the Core
  or of a gateway every node restarts in the same round.
- Only decommissioning and this heartbeat hold peer rows and a node's
  status row (Connect never locks a status row), and both take the peers
  first. A heartbeat holds the status row when it learns that it must
  restart clocks, so it is rolled back and run again: the node's
  `provisioning` and `active` peers in ID order, the update of their
  clocks, then the status row, where it decides again, and the rest of the
  heartbeat, all in one transaction. The status row is held only for the
  status update, not for the restart, so the gateway's stream marker
  refresh (and with it command dispatch on that gateway) does not wait
  behind it. A heartbeat of the same node that commits between the two
  runs makes the second run move the clocks once more, uncounted; that is
  harmless. Heartbeats of one node on two gateways count and log one
  restart.
- Each restart is logged (`idle clocks restarted`, with the node, the gap,
  the number of peers and the cause) and counted
  (`routevpn_node_events_total{event="idle_clocks_restarted"}`).
- **After a restore**, peers that were removed as idle between the backup
  and the restore are `active` again in the Core and now stay so for at
  least one more TTL; before, the sweep revoked them again when the worker
  started, together with peers that had been in use since the backup. Their
  node has removed them. Whether it applies them again is a matter of
  reconciliation after a restore, not of this decision.

**Not covered.**

- **A stream that is away while heartbeats stay healthy.** The sweep skips
  the node meanwhile (rule 1), but nothing restarts when the stream
  returns: a clean close clears the stream marker, so the status row has no
  record of how long the stream was away. A peer that was used only early
  in such an outage can be removed afterwards.
- **An Agent that reports a working engine but cannot read handshakes.**
  The Core cannot tell this from a node nobody uses.
- **Lost reports.** The Agent sends a handshake once. If the Core fails to
  store that report, the peer's next handshake is the next evidence.
- **A node with a wrong clock.** Its handshake times are dropped as stale
  or future while it counts as reporting.
- **Gaps of at most 5 minutes that follow each other.** Every change of
  health or reason starts a new measurement, and gaps are not added up. A
  silence of up to 5 minutes on a node still recorded as healthy, ended by
  a heartbeat that makes it unhealthy, then up to 5 minutes unhealthy,
  restarts nothing; nor does an unhealthy node whose reason changes more
  often than every 5 minutes.
- **A restore that goes back less than 5 minutes.** Nothing restarts; the
  handshakes reported in those minutes are lost with them. Under 90 s the
  stored heartbeats still count as fresh, and the sweep at worker start
  runs as usual.

**Alternatives considered.**

- **Restart only after the full 10 minutes.** Rejected: a handshake from
  the start of a gap of 8 to 10 minutes can be older than 10 minutes when
  the stream is back and the Agent's next report is sent. It would be lost
  without a restart.
- **A new column for "not reporting since".** It would also cover a stream
  that is away alone, and a "clock floor" per node would make the restart
  one row instead of one per peer. Not done now: this amendment had to work
  without a migration. It is the next step if the cases above matter in
  practice.
- **Restart from the worker's health sweep.** Rejected: the worker does not
  run during the outages that matter most (the whole Core down, a restore),
  and the restart has to commit together with the change that makes the
  node count as reporting.
- **Count a handshake that arrives late as use** (move the idle clock to
  its time instead of dropping it). Not done now. It is more exact where
  the Agent still has the handshake, and would cover the stream that is
  away alone, but it cannot replace the restart: after a restore the
  handshakes were delivered before and are not sent again.
- **Only rule 1, no restart.** Rejected: once the node is back, the next
  sweep would revoke a peer that was used during the outage but not in its
  last 10 minutes, and it can run before the node's first report arrives.
