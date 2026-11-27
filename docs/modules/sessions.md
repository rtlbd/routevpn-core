# VPN Sessions

- **Status:** Implemented (Phase 5), in `internal/sessions`.
- **Purpose:** Record when devices are actually connected.

## Source of truth

**Connection state comes only from engine telemetry.**
- The Agent sends `PeerHandshakes` events on its stream: peers whose latest
  handshake advanced, at most 1000 per message.
- Provisioning success and client claims are never used.
- A node can only report its own `provisioning` or `active` peers.
  Handshakes for any other peer (another node's, a revoked one, an unknown
  ID) are ignored and counted as `foreign_peer`.

## Sessions

`vpn_sessions` holds one row per connected period of a peer. At most one
row is open per peer (partial unique index).

- **Open.** A handshake opens a session if none is open; otherwise it
  advances `last_handshake_at`, which only moves forward. A handshake
  already covered by a closed session (not newer than its last handshake)
  does not reopen it.
- **Ignored handshakes** (counted by reason):
  - `invalid`: no peer ID or time;
  - `future`: more than 2 minutes ahead of the database clock;
  - `stale`: older than the 10-minute timeout, or already covered.
- **Status** is derived on read from the latest handshake's age.
  WireGuard re-handshakes about every 2 minutes during traffic.

  | Status | Condition |
  |---|---|
  | `connected` | at most 3 minutes |
  | `idle` | at most 10 minutes |
  | `disconnected` | older, or the session ended |
- **Close.**
  - Timeout: the worker's `vpn_session_sweep` runs every minute and closes
    sessions without a handshake for 10 minutes. `ended_at` is set to the
    last handshake, `end_reason` to `timeout`.
  - Revocation: when a peer is revoked, its open session closes in the
    same transaction (`peer_revoked`).
- **Device activity.** Each accepted handshake also advances the device's
  `last_seen_at`. That update runs in its own transaction after the session
  transaction, in device-ID order, so no peer lock is held while device
  rows are locked.
- **Revocation race.** Reported peers are locked `FOR SHARE` in ID order. A
  concurrent revocation either commits first, and the handshake is ignored,
  or waits until the session exists and then closes it. A handshake can
  never open a session for a peer that was just revoked.

## API

- `GET /api/v1/vpn/sessions` returns the caller's 50 most recent
  sessions. It takes no filters.
- `GET /api/v1/admin/vpn-sessions` returns all sessions (`peers:read`).
  - Filters: `user_id`, `device_id`, `node_id`, `connection_id` and `open`.

## Metrics

| Metric | Meaning |
|---|---|
| `routevpn_vpn_sessions_opened_total` | Sessions opened from telemetry |
| `routevpn_vpn_handshakes_ignored_total{reason}` | Ignored handshakes (`invalid`, `foreign_peer`, `future`, `stale`) |
| `routevpn_vpn_sessions_open` | Open sessions (refreshed by the sweep) |

## Not yet

Byte counters (`rx_bytes`, `tx_bytes`, `counter_epoch`) are accepted on the
wire but not stored. Usage accounting is a later phase. It must bill from
3x-ui's persistent counters, because the live engine counters reset on
every peer change
([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md)).

## Tests

`internal/vpn/vpn_test.go` (`TestSessionsFromHandshakes`) covers:
- open, extend and idle;
- timeout and reopen;
- foreign, future and stale handshakes;
- close on revocation;
- device `last_seen_at`.

The gateway stream test covers the event path over gRPC, and the e2e test
the whole path.
