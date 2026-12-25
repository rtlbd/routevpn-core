# Agent Command Reference

- **Status:** Implemented on the Core side (Phase 5; engine commands
  ADR-0035).
- **Transport.** Commands are sent on the `Connect` stream
  ([agent-protocol.md](agent-protocol.md#connection-model)) as
  `ConnectResponse` messages, each with:
  - `command_id`: a UUID;
  - `deadline`: the Core stops waiting after it, 20 s after sending;
  - exactly one command.
- **Results.** The Agent answers each command with one `CommandResult` with
  the same `command_id`, applying commands in the order it receives them.
- **Idempotency.** Every command is idempotent:
  - the Agent stores the last applied `generation` per peer, plus
    tombstones for revoked peers;
  - it treats a repeated `command_id` as a replay and returns the cached
    result, for at least 10 minutes.

| Command | Input | Agent behaviour | Result |
|---|---|---|---|
| `EnsurePeer` | `Peer{peer_id, public_key (32 bytes), allowed_ips, generation, engine_id}` (see below) | If `generation` is below the last applied, or not above a tombstone: no-op, report the current state. Otherwise create the peer in the engine, or update it if it differs. With 3x-ui: read back the assigned address and fail if it differs ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#peer-findings-that-bind-the-agent-design)). | `applied_generation` |
| `RevokePeer` | `peer_id`, `generation` | Remove the peer if present. Record a tombstone with `generation`, so a late `EnsurePeer` or `Reconcile` with a lower generation cannot re-add it. Removing an absent peer succeeds. | `removed` (false = already absent) |
| `Reconcile` | `desired` (the node's full set: `provisioning` and `active` peers) and `snapshot_id` | Make the RouteVPN-managed peers equal to `desired`: create missing, update changed, remove extras. Skip desired peers whose generation is not above a tombstone. Never touch peers RouteVPN does not manage. | `created`, `updated`, `removed`, `applied[]` (every applied peer with its generation) |
| `EnsureEngine` (ADR-0035, `engine_settings.v1`) | `engine_id`, `sealed_private_key` (HPKE to the Agent's sealing key), `params` (configuration-file key → value), `settings_generation` | Open the key; write it and exactly `params` to the engine's inbound (absent optional fields blank or off); restart it only if something changed; cache the command (still sealed) on disk, mode 0600. Repeating it changes nothing. Then report the key and `params` in `EngineInfo`. | `settings_generation` (the one applied) |
| `PeerSync` (ADR-0048, `peersync.v1`; sent by the gateway's sync runner, not the mailbox, one per node in flight; see [Gateway behaviour](agent-protocol.md#gateway-behaviour)) | `node_id`, `mode` (`DELTA`, `SNAPSHOT_BEGIN`, `SNAPSHOT_CHUNK`, `SNAPSHOT_END`, `REMOVE_ONLY`), `from_revision`, `to_revision`, `snapshot_id`, `chunk_index`, `chunk_count`, `upsert` (`Peer`), `remove` (`PeerRemove{peer_id, generation}`), `priority`. No `deadline`. | Reject another node's message (`INVALID_ARGUMENT`). Store it durably (fsync), then answer, then change the engine. A delta applies only if `from_revision` equals the cursor; otherwise `FAILED_PRECONDITION` with the actual cursor. Removes before upserts, fenced by generation and tombstones. Snapshot chunks are staged and committed at `SNAPSHOT_END`; `REMOVE_ONLY` changes only the engine and tombstones ([agent-protocol.md](agent-protocol.md#revision-sync-peersyncv1)). | `SyncAck` in `sync_ack`: `durable_revision`, `snapshot_id`, `chunks_stored`. A receipt only; engine outcomes come as `PeerApplyStatus`. |
| `ExportEngineKey` (ADR-0035, `engine_settings.v1`) | `engine_id`, `recipient_public_key` (the Core's X25519 export key) | Read the inbound's current server private key and seal it to `recipient_public_key` (HPKE, `agent-to-core`). Never send it in clear. Changes nothing. | `sealed_private_key` |

**`Peer` fields** (also used in `Reconcile.desired`):
- `allowed_ips`: one IPv4 `/32`, then one IPv6 `/128` when the peer's
  engine is dual stack (Phase 8). Both lie inside the engine's subnets.
  Apply them exactly and in this order; 3x-ui keeps the order as sent.
- `engine_id` (Phase 8): the engine the peer belongs to
  (`EngineInfo.engine_id`). Empty means `default`; the Core leaves it
  empty for `default` peers, so an Agent with one engine need not know the
  field. The Core places peers on other engines only while the Agent
  advertises `engines.v1`
  ([agent-protocol.md](agent-protocol.md#several-engines-heartbeatrequestengines-phase-8)).
  A `Reconcile` carries the peers of every engine of the node.

The Core's use of each result is described in
[vpn-provisioning.md](../modules/vpn-provisioning.md#jobs-queue-provisioning).

`GetPeer`, `ListPeers` and `GetStatistics`, from the original design, are
**not part of v1**:
- The Core does not need to read engine state; it sends the full desired
  set instead.
- Telemetry arrives as events.

They can be added later as additive commands.

## Result status

| Status | Meaning | Core behaviour |
|---|---|---|
| `OK` | Applied | Advances the peer (`active` or `revoked`) |
| `INVALID_ARGUMENT` | The command is malformed | Permanent. A provisioning peer becomes `failed`; a revoking peer is left to reconciliation. Counted as `rejected`, and it raises an alert. |
| `UNAVAILABLE` | Engine or 3x-ui down | Retry with backoff |
| `FAILED_PRECONDITION` | The node cannot apply it now (for example the engine is not set up) | Retry with backoff |
| `INTERNAL` | Agent error | Retry with backoff |

`message` carries a short detail for non-`OK` results: at most 500
characters and no secrets. It is stored in `vpn_peers.last_error` (in
`vpn_managed_engines.last_error` for the engine commands, where every
non-`OK` status is retried by the next scan, with backoff).

## Events (Agent → Core)

| Event | Meaning | Core behaviour |
|---|---|---|
| `PeerHandshakes` | Peers whose latest handshake advanced, at most 1000 per message, with cumulative counters and `counter_epoch`, and the address each connects from (`endpoint_ip`, may be empty) | Opens or extends sessions ([sessions.md](../modules/sessions.md)) and keeps their first and latest address with its country ([ADR-0058](../architecture/architecture-decisions/0058-vpn-connection-origin.md)). Counters are not stored yet. |
| `EngineRestarted` | The engine restarted: counters reset, peers may be missing | Queues a reconciliation (`engine_restarted`); nothing on a node that syncs by revision |
| `PeerDrift` | Managed peers differ from what the Agent last applied | Queues a reconciliation (`peer_drift`); nothing on a node that syncs by revision |
| `PeerApplyStatus` (ADR-0048, `peersync.v1`) | Engine outcomes from read-back, one `PeerApplyResult{peer_id, generation, op, ok, retryable, reason}` per peer and generation, at most 1000 per message; resent after a reconnect | Applied only while this gateway holds the stream, filtered by the node: an OK `UPSERT` at the peer's generation activates a `provisioning` peer (or marks the probe peer installed); an OK `REMOVE` confirms only a `revoking` peer at that generation, otherwise nothing; a failure records `last_apply_error` (printable, at most 64 bytes) on a live peer. Older generations are stale, newer ones and other nodes' or unknown peers are dropped; a message for another `node_id` or with more than 1000 results is refused whole; nothing changes for a node without a sync row; one `command_failed` event per peer and generation, and a repeated identical failure within a minute writes nothing; a message that cannot be recorded ends the stream (`UNAVAILABLE`) so the Agent resends; at most 80 000 results, then 2 000 per second, per node and gateway, kept across streams |
| `SyncRequest` (ADR-0048, `peersync.v1`) | The Agent asks for a snapshot: `SNAPSHOT_INVALID` or `STORE_CORRUPT` | Sends a snapshot (reason `agent_request`), at most one started per minute per node, and no snapshot read more than once per minute per node for any reason; served after the `SyncStatus` before it; at most 5, then one per 10 s, per stream |
| `SyncStatus` (ADR-0048, `peersync.v1`) | The Agent's cursor, `store_id`, desired-set digest and count, apply health; first after the stream opens, after each snapshot commit, every 60 s | The first one joins the node to revision sync (with `peersync.v1` and the `awg` backend) and resumes from its cursor; later ones snapshot on a regression, a changed `store_id` or a cursor above the desired revision, and on a digest mismatch (at most one per 15 minutes); one for another `node_id` is a contract violation (ignored, one-minute backoff). A sync node that sends none within 5 s goes back to the mailbox. At most 10, then one per 5 s, per stream |
| `PeerUsage` | Peers' cumulative traffic counters with `epoch` and `sequence`, at most 1000 per message (Phase 6) | Usage accounting: deltas in the ledger, daily and per-term totals, and bandwidth-limit enforcement ([usage.md](../modules/usage.md)) |

**Debouncing.** Event-driven reconciliations are debounced per node and
reason: one per 10 s window, run at the end of the window.

**Rejected messages.** A malformed, empty or oversized message is logged
(`agent message rejected`), counted (`unknown` for an empty message) and
ignored; the stream stays open. The same applies to a result for a command
that was not addressed to the node, or is no longer open.
