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
