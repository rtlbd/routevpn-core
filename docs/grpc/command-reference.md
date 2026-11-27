# Agent Command Reference

- **Status:** Design (Phase 5). Not part of the v1 contract yet: Phase 4
  implements enrolment, renewal and heartbeats ([agent-protocol.md](agent-protocol.md));
  these commands arrive with the `Connect` stream. Every command is **idempotent**. The Agent
  stores the last applied `generation` per peer locally and treats
  duplicate `command_id`s as replays (returning the cached result for 10 min).

| Command | Input | Agent behaviour | Result | Idempotency |
|---|---|---|---|---|
| `EnsurePeer` | `Peer{peer_id, public_key, allowed_ips, generation}` | If `generation` < last applied: no-op, report current. Else create the peer in the engine if missing, or update it if it differs. | `applied_generation`, `engine_peer_ref` | Repeating gives the same end state |
| `RevokePeer` | `peer_id, generation` | Remove the peer if present and `generation` ≥ last applied. Record a tombstone so a late `EnsurePeer` with a lower generation cannot resurrect it. | `revoked: bool` (false = already absent) | Deleting a missing peer is success |
| `GetPeer` | `peer_id` | Read from the engine | `Peer` + `PeerStats` or `not_found` | read-only |
| `ListPeers` | page token | Enumerate engine peers managed by RouteVPN (tagged/prefixed in 3x-ui) | `[]Peer`, next page | read-only |
| `GetStatistics` | optional peer filter | Read cumulative counters and latest handshake per peer, plus node metrics | `[]PeerStats`, `NodeStats{cpu, mem, rx/tx, peers}` | read-only |
| `Reconcile` | `desired: []Peer` (full set) and `snapshot_id` | Diff against the engine: create missing, update changed, remove RouteVPN-managed extras. Never touches unmanaged peers. | counts (created, updated, removed), errors | Converges to the desired set |

## Error model

Results carry a status: `OK`, `INVALID_ARGUMENT` (permanent, so the Core
dead-letters the job), `UNAVAILABLE` (engine or 3x-ui down, retry with
backoff), `FAILED_PRECONDITION` (for example node draining), or `INTERNAL`.
The Core maps these to `queue.Permanent` or a retryable error.

## Events (Agent → Core)

| Event | Meaning |
|---|---|
| `peer_handshake` | latest-handshake advanced for a peer (session telemetry) |
| `peer_drift` | the engine has a peer the Agent did not expect, or lacks one it applied |
| `engine_restarted` | counters reset (new `counter_epoch`). The Core schedules ReconcileNode. |
| `health` | degraded/healthy transitions between heartbeats |
