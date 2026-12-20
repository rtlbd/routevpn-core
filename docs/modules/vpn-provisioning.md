# VPN Provisioning

- **Status:** Implemented (Phase 5), in `internal/provisioning` (state
  machine, jobs, command mailbox) and `internal/vpn` (the user and admin
  operations). It is tested against an in-process Agent double over real
  gRPC (`internal/app/nodegw`) and end to end against the compose stack
  (`tests/e2e/vpn_test.go`). The real Agent and its 3x-ui adapter live in
  the separate `routevpn-agent` repository and are not tested here
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md)).
- **Purpose:** Make each node's peer set match the database, reliably.
- **Phase 8:** several engines per node, dual-stack (IPv4 + IPv6) peers
  and node tiers
  ([ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md)).
  Tested against the Agent double and end to end
  (`TestDualStackEnginesThroughAgent`), not against a real Agent or a real
  client; see [Limitations](#limitations-phase-8).

Related: [control-plane.md](../architecture/control-plane.md) (state machine),
[ipam.md](ipam.md), [scheduler.md](scheduler.md), [sessions.md](sessions.md),
[ADR-0019](../architecture/architecture-decisions/0019-agent-command-mailbox.md) (command mailbox).

## Peers

A **peer** is one device key configured on one engine of one node
(`vpn_peers.node_id`, `engine_id`), with one IPv4 tunnel address and, on a
dual-stack engine, one IPv6 tunnel address (`address`, `address_v6`).
Peers created before Phase 8 are on engine `default` and IPv4 only.
- A device has at most one `provisioning` or `active` peer
  (`vpn_peers_one_live_per_device_uq`).
- While a device moves, its old peer may still be `revoking` next to the
  new one. Both hold their addresses until the old one is removed.

| Status | Meaning | Next |
|---|---|---|
| `provisioning` | Created by connect; `EnsurePeer` not yet confirmed by the Agent | `active`, `failed`, `revoking` |
| `active` | The Agent applied the peer; the client configuration is available | `revoking` |
| `revoking` | Removal requested; `RevokePeer` not yet confirmed | `revoked` |
| `revoked` | Removed from the node (final), or the node was decommissioned and the Core confirmed the removal itself | — |
| `failed` | The Agent rejected the peer, or retries ran out (final) | — |

- **Decommissioned nodes.** `provisioning.RetireNodePeers` (called by
  `nodes.Service.Decommission`) moves every live peer of a retired node to
  `revoked` in one transaction, through `revoking` with a new generation
  and reason `node_decommissioned` for peers that were live, with the same
  events as an Agent-confirmed removal ([nodes.md](nodes.md#decommissioning)).
  Their pending jobs then find them final and do nothing.
- **Generations.** `generation` starts at 1 and increases when revocation is
  requested. Every command carries it, and jobs are keyed
  `peer:<id>:gen:<n>`. A job whose peer has moved on to another status or
  generation does nothing, so retries, duplicates and reordering are safe.
  On the Agent, a `RevokePeer` tombstone stops a late `EnsurePeer` or
  `Reconcile` with a lower generation from re-adding the peer.
- **History.** Every transition is recorded in `vpn_peer_events`, with the
  previous and new status, the generation and a detail string.
- **Errors.** The last command error is kept in `vpn_peers.last_error`
  (at most 500 characters).
- **Revocation always wins.** Requesting a revocation bumps the generation
  in the same transaction, so a provisioning job still in flight cannot
  activate the peer: its update matches no row. Revocation jobs also run
  at a higher priority (50 against 40).
- **Addresses** are released by the status change itself; IPAM counts only
  live and quarantined peers ([ipam.md](ipam.md)).

## Operations

### Connect (`POST /api/v1/vpn/connect`, Idempotency-Key)

`region_code` absent, empty or `auto` (any case) asks the Core to choose
(`vpn.NormalizeRegion` maps `auto` to empty). Outside `legacy` mode, an auto
connect carries the client's approximate location
(`geo.FromHeaders`, put in the request context by the handler), unless the
client address is one of the nodes' public addresses (a device calling
through its tunnel): `vpn.NodeAddresses` keeps that set, resolving host
names with a short timeout and caching them for 5 minutes, before the
transaction begins. The location is never logged or stored.

One transaction, in the lock order **user → subscription → device → peer →
node → IPv4 pool → IPv6 pool**:

1. **Account and subscription.** The account must be `active` (FOR SHARE).
   The user must have an active subscription (FOR UPDATE); a requested
   region must be in its `allowed_regions`. If the plan has a bandwidth
   limit and the current term has reached it, connect is refused with
   `403 bandwidth_limit_reached` until the next term
   ([usage.md](usage.md#enforcement)).
2. **Device and key.** The device must be the caller's and `active`. Its
   current key is read in a separate statement after the device lock. A
   statement that waited for the lock would otherwise return the key rows
   of its old snapshot, so a key rotated meanwhile could still connect.
3. **Existing peer.** If the device has a live peer with the current key on
   an engine that is still eligible, that peer is returned (`200`). A node
   that is full still counts as eligible for it, because the peer already
   holds a slot there. Otherwise the existing peer is revoked with reason
   `moved` (another region, a rotated key, or the engine is no longer
   eligible, for example withdrawn or with an IPv6 mismatch) and a new one
   is placed. The reason is `key_rotated` for a rotated key, `moved`
   otherwise. An existing peer is returned as it is: it does not gain an
   IPv6 address when its engine has become dual stack since.
   With `SCHEDULER_AUTO_MODE=geo` the scheduler may also move a device whose
   node is still eligible but clearly worse: over a load limit, failing its
   routine probe, or (auto, location known) more than
   `SCHEDULER_MOVE_RTT_MS` farther than the best region
   (`Scheduler.ShouldMove`, ADR-0040 §6; [scheduler.md](scheduler.md#auto-placement-adr-0040)).
   It decides from the candidates read in this transaction, before the
   node is locked, so a moving connect never holds its old node's lock
   while it locks the new one. The revocation and the new placement run in
   a savepoint and never use the device's own node: if no other node can
   take the peer after all, both are rolled back and the existing peer is
   returned (`200`). A placement that is no longer eligible takes the
   ordinary path above, so another engine of the same node is still
   preferred. `routevpn_scheduler_moves_total` counts a move once the
   transaction has committed. Only a connect moves a device; nothing
   migrates peers in the background.
4. **Placement.**
   - The scheduler picks a node and engine, preferring the device's
     previous engine, then its previous node. The node must serve the
     subscription's tier ([scheduler.md](scheduler.md)).
   - `scheduler.Lock` re-checks eligibility under the node row lock. The
     lock is taken in a savepoint and released again when the engine does
     not qualify, so a connect holds at most the node it uses. Connects
     trying nodes in opposite orders therefore cannot deadlock.
   - IPAM allocates the lowest free IPv4 address under the IPv4 pool lock
     and, on a dual-stack engine, the lowest free IPv6 address under the
     IPv6 pool lock ([ipam.md](ipam.md)).
   - The peer is inserted in `provisioning` with its engine, and
     `vpn.provision_peer` is queued in the same transaction.
   - Up to 3 placements are tried; one that fails the re-check or has an
     exhausted pool is not tried again. With no eligible engine the request
     fails with `503 no_server_available` (`Retry-After: 30`).
5. **Rate limit.** 60 connects per hour **per device**
   (`vpn.connect.device`, keyed by account and device), and a ceiling of
   240 per hour per account (`vpn.connect.user`); both fail closed and are
   checked before the database. Each device has the allowance a whole
   account had before, so no device gets more than it did, and one busy
   device does not use up its siblings' allowance. The ceiling (four
   devices at their limit) keeps an account bounded whatever its device
   limit (up to 100), and also bounds calls with made-up device IDs, which
   are only found not to exist after the check. The device is checked
   first, so a device over its limit does not use the account's
   allowance. Either refusal is `429 rate_limited` with `Retry-After`;
   an unavailable limiter is `503`.

The response is the connection in `provisioning` (`201`). The client polls
`GET /api/v1/vpn/connections/{id}` until it is `active`, which then carries
the configuration.

### Disconnect (`POST /api/v1/vpn/disconnect`)

Leaves the device's peer on its node ([ADR-0028](../architecture/architecture-decisions/0028-peers-outlive-disconnect.md)).
Every peer added to or removed from a 3x-ui inbound resets the sessions of
all its clients for about 15 s, so removing the peer on every disconnect
would cost everyone on the inbound two outages per app toggle. The next
connect returns the same peer (`200`) and starts its idle clock again
(`last_used_at`).
Disconnecting checks that the device is the caller's and changes nothing
else; the response is `204` whether or not the device has a peer.

Peers that are not used are removed by the idle sweep (below), with reason
`idle`. Revoking the device, and every loss of entitlement, still removes
its peer at once.

### Idle sweep (`vpn_idle_peer_sweep`)

Every 5 minutes the worker revokes, with reason `idle`, the `active` peers
nobody used for `VPN_PEER_IDLE_TTL` (default 24 h, 1 h to 90 days): the
peer's idle clock (`last_used_at`) started that long ago, and its node has
reported no handshake since (`vpn_sessions.last_handshake_at`). Each
transaction takes at most 500 peers, locked with `SKIP LOCKED`: a connect
that holds a peer keeps it, and a connect that comes after the sweep's lock
finds the peer `revoking` and places a new one. The removals are queued
together, so the Agent applies them in one 3x-ui change.

**"The node reported no handshake" is not "the customer did not use the
VPN"** ([ADR-0028, amendment of 2026-12-13](../architecture/architecture-decisions/0028-peers-outlive-disconnect.md#amendment-nodes-that-could-not-report-2026-12-13)).
A customer who uses a saved configuration never calls connect again; only
the handshakes the node reports show the use. Two rules keep a node's
outage from looking like disuse:

1. **Only peers of a node that is reporting now are considered.** The
   node is `healthy`, and both its last heartbeat and the gateway's
   confirmation of its Connect stream are at most 90 s old
   (`provisioning.StreamFreshness`, the window the scheduler uses).
   - Handshakes arrive on the stream only, so a node that still sends
     heartbeats but has no stream is not reporting either.
   - A node whose Agent cannot use the panel reports `ENGINE_STATUS_DOWN`
     and is `unhealthy` ([nodes.md](nodes.md)).
   - Nothing is revoked on a node that is away, however long.
   - Nothing is revoked when the worker starts after an outage, or on a
     restored database, whose last stored heartbeats are more than 90 s
     old: the sweep runs at once at start, like every periodic task, and
     skips every node until it reports again. After a shorter outage, or a
     restore that goes back less than 90 s, the stored heartbeats still
     count as fresh and that first sweep runs as usual.
2. **Time in which the node could not report does not count.** The
   heartbeat that ends a gap of more than 5 minutes
   (`provisioning.MaxReportingGap`) starts the idle clocks of the node's
   `provisioning` and `active` peers again (`last_used_at = now()`), in the
   transaction that records the heartbeat. The sweep reads a node's status
   and its peers' clocks in one statement, so it never sees a reporting
   node with clocks from before the gap.

The gap is measured from when the node was last known to report.
`nodes.Service.Heartbeat` reads it from the status row before it
overwrites the row (`internal/nodes/reporting.go`):

| The node before the heartbeat | Gap | Covers |
|---|---|---|
| `healthy` | since `last_heartbeat_at` | what no health sweep saw: the gateway or the whole Core was down, the Agent was away while the worker was down, or the database was restored from a backup |
| `unhealthy` | since `health_changed_at`, or `last_heartbeat_at` if that is earlier | a disconnected Agent; an engine that was down while heartbeats continued; a silence the health sweep noticed late |
| `unknown`, or no heartbeat on record | not known: the clocks always restart | a node that was enrolled again (enrolment resets the status row) |

The first heartbeat after a silence therefore measures from the previous
heartbeat, not from when the health sweep noticed. If the node stays
`unhealthy` after it, the heartbeat that makes it healthy again finds
`last_heartbeat_at` already moved and measures from `health_changed_at`,
which for a silence is when the health sweep noticed it (45 to 55 s after
the last heartbeat before the silence).

- **Why 5 minutes.** The Core accepts a handshake up to 10 minutes old
  (`sessions.Timeout`), and after a shorter gap the Agent's next report
  still carries what happened meanwhile. `MaxReportingGap` is half that
  window: the gap is measured between heartbeats, while handshakes arrive
  on the stream, which comes back on its own schedule.
- **Short interruptions restart nothing**: a gateway restart during a
  deploy, an Agent that reconnects, one missed health sweep.
- **A node that stays unhealthy** restarts nothing on its heartbeats. The
  heartbeat that makes it healthy again does, and so does one that changes
  its reason (which moves `health_changed_at`, the record of the gap).
- **Cost.** One `UPDATE` per node (at most 20 000 rows), only on the
  heartbeat that ends a gap, never on every heartbeat. It also moves the
  peers' `updated_at`. At 20 000 peers it took 0.9 to 1.7 s on the local
  test database. It holds the node's `provisioning` and `active` peers for
  that time (connects and handshake reports of those peers wait), but not
  the node's status row: the gateway's stream marker refresh and other
  heartbeats are not held up. After an outage of the Core or of a gateway
  every node does this in the same round.
- **Locks.** Two transactions hold peer rows and a node's status row:
  decommissioning (the node's peers in ID order, the node row, tokens and
  certificates, the status row) and the heartbeat that restarts clocks.
  Connect locks peers and the node row, never a status row. A heartbeat
  learns that it must restart clocks while it holds the status row, so it
  is rolled back and run once more in this order: the node's
  `provisioning` and `active` peers (`FOR NO KEY UPDATE`, in ID order), the
  update of their clocks, then the status row (`FOR UPDATE`), where it
  decides again, the certificate re-check, the heartbeat sample (which
  takes `FOR KEY SHARE` on the node row through its foreign key), the
  status update, the engines and the reconcile job. All of it is one
  transaction, so the sweep sees the new clocks exactly when it sees the
  heartbeat that makes the node reporting. The status row is held only for
  the status update. A heartbeat of the same node that commits between the
  two runs makes the second run move the clocks once more without counting
  it; that is harmless (the first run saw a real gap, and clocks only move
  forward). Two gateways that receive heartbeats of the same node therefore
  count and log one restart. A heartbeat that cannot finish within the
  gateway's 10 s limit fails and changes nothing; the next one finds the
  same gap.
- **Visible to operators.** Each restart is logged by the gateway
  (`idle clocks restarted: the node could not report handshakes`, with
  `node_id`, `gap`, `peers` and `cause`: `heartbeats_stopped`, `unhealthy`
  or `enrolled`) and counted in
  `routevpn_node_events_total{event="idle_clocks_restarted"}`.

A peer is therefore removed as idle only after a full TTL in which its
node could have reported a handshake and did not, provided ended sessions
are kept at least that long: the sweep finds handshakes in `vpn_sessions`,
which `data_retention` prunes after `RETENTION_VPN_SESSIONS_DAYS`. The
worker therefore refuses to start when that retention is on (greater than
0) and shorter than `VPN_PEER_IDLE_TTL`
([configuration.md](../operations/configuration.md)). The price is capacity: a
node that is away for more than 5 minutes at least once per TTL never has
an idle peer swept. What the two rules do not cover is listed under
[Limitations](#limitations-phase-8).

### Revocation fan-out (`vpn.revoke_peers`)

- **Producers.** Phase 3's outbox queues these jobs: device revoked, key
  rotated, subscription suspended or ended, account suspended or deleted.
- **Handler.** It locks the target's live peers that were created at or
  before `requested_at` and requests their revocation. Peers created later
  belong to a newer entitlement and are left alone.
- **Clock.** `requested_at` is taken from the database clock at enqueue
  time, because `created_at` is database time too.
- **Old jobs.** Jobs queued before Phase 5 find no peers and complete at
  once.

### Client configuration

Built on read from:
- the peer;
- the node's `public_host`, and the port: the node's `vpn_port` for the
  `default` engine (it may be a NAT-mapped public port), the engine's own
  `listen_port` for any other engine;
- the peer's engine as the Agent reported it (server public key and
  AmneziaWG parameters, [ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md));
- the API settings `VPN_CLIENT_DNS`, `VPN_CLIENT_MTU` and
  `VPN_CLIENT_KEEPALIVE` ([configuration.md](../operations/configuration.md)).

The `Address` line lists the IPv4 `/32` and, on a dual-stack engine, the
IPv6 `/128`: `Address = 10.8.1.2/32, fd86:ea04:1115::2/128`. The rendered
`text` is a wg-quick/AmneziaWG file with `AllowedIPs = 0.0.0.0/0, ::/0`.
**It never contains a private key.** For a device-held key the app inserts
its own key, which the Core never sees ([ADR-0007](../architecture/architecture-decisions/0007-client-generated-keys.md)).
For a Core-held key, `GET /api/v1/devices/{deviceID}/config`
(`vpn.Service.DeviceConfig`) returns the same text with the `PrivateKey`
line ([ADR-0034](../architecture/architecture-decisions/0034-core-held-device-keys.md),
[devices.md](devices.md#core-held-keys)).

### Admin operations

| Endpoint | Permission | Audit action |
|---|---|---|
| `GET /api/v1/admin/peers`, `GET /api/v1/admin/peers/{peerID}` (with events) | `peers:read` | — |
| `POST /api/v1/admin/peers/{peerID}/revoke` | `peers:revoke` + may manage the owner | `admin.peer_revoked` |
| `GET /api/v1/admin/vpn-sessions` | `peers:read` | — |
| `GET/PUT /api/v1/admin/nodes/{nodeID}/ip-pool` (the `default` engine's IPv4 pool) | `nodes:read` / `nodes:write` | `admin.node_ip_pool_set` (PUT) |
| `GET /api/v1/admin/nodes/{nodeID}/ip-pools` | `nodes:read` | — |
| `PUT /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | `nodes:write` | `admin.node_ip_pool_set` |
| `DELETE /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | `nodes:write` | `admin.node_ip_pool_deleted` |
| `POST /api/v1/admin/nodes/{nodeID}/reconcile` | `nodes:write` | `admin.node_reconcile_requested` |

## Jobs (queue `provisioning`)

| Kind | Priority | Attempts | What it does |
|---|---|---|---|
| `vpn.provision_peer` | 40 | 30 | Sends `EnsurePeer`. **OK** with the right generation activates the peer; if it was revoked meanwhile, a `snapshot_superseded` reconciliation is queued instead, in case the `EnsurePeer` reached the Agent after the `RevokePeer`. **`INVALID_ARGUMENT`** fails it at once. Other errors retry; the last attempt fails the peer. |
| `vpn.revoke_peer` | 50 | 100 | Sends `RevokePeer`. **OK** marks the peer `revoked` and closes its open session. **`INVALID_ARGUMENT`** leaves the peer `revoking` for reconciliation. Other errors retry. |
| `vpn.revoke_peers` | 50 | 100 | The fan-out above. |
| `vpn.reconcile_node` | 20 | 50 | Sends the node's full desired set (`provisioning` + `active` peers, of every engine) as `Reconcile`; see below. |

When the node has no Agent stream (`ErrNodeOffline`):
- **provision and revoke** jobs retry after 30 s;
- **reconcile** jobs finish, because the Agent's next stream queues one.

A command that gets no result within 20 s times out and its job retries
with a new command.

### Reconciliation

**Reasons.**
- `node_recovered` and `node_re_enrolled` (Phase 4).
- `agent_connected`: every stream open, debounced to one per 10 s window.
- `engine_restarted` and `peer_drift`: Agent events, debounced the same
  way.
- `periodic`: every 15 min for connected nodes.
- `admin`: the admin endpoint.
- `snapshot_superseded`: see below.

**Debouncing.** Debounced jobs run at the *end* of their window. Several
requests in one window therefore share a job, but none is lost to the
queue's permanent idempotency keys.

**The Agent's result**, applied in one pass in peer-ID order (the lock order
of every multi-peer transaction):
- Applied `provisioning` peers become `active`.
- The snapshot's `revoking` peers, which were left out of the desired set,
  become `revoked`.

**Superseded snapshots.** The snapshot is read before the command is sent.
If, by the time the result arrives, a desired peer changed status or
generation, or a new live peer appeared on the node, a
`snapshot_superseded` reconciliation is queued. Without it:
- a peer revoked meanwhile could be re-added by the stale snapshot (if the
  Agent had lost its tombstone);
- a peer provisioned meanwhile could be removed.

**Size limit.** A `Reconcile` must fit one 4 MiB gRPC message, so a node
holds at most 20 000 peers (`max_peers`). A larger message fails
permanently (`ErrMessageTooLarge`).

### Periodic tasks (worker)

| Task | Interval | What it does |
|---|---|---|
| `vpn_reconcile_schedule` | 1 min | Queues `periodic` reconciliations, one per node per 15-min bucket. |
| `agent_command_prune` | 1 h | Deletes `agent_commands` rows older than 24 h. |
| `vpn_idle_peer_sweep` | 5 min | Revokes peers unused for `VPN_PEER_IDLE_TTL`, on nodes that are reporting (see [Idle sweep](#idle-sweep-vpn_idle_peer_sweep)). |
| `vpn_session_sweep` | 1 min | [sessions.md](sessions.md) |

## Node change log (ADR-0048 Phase 2)

Storage and writer for node revision sync
([ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
decisions 25 and 27; tables in [schema-reference](../database/schema-reference.md#00048_node_sync)).
A node syncs by revision exactly when it has a `vpn_node_sync` row.
**Inactive until Phase 2B:** no node has a sync row yet (the gateway will
create one when a node reports `peersync.v1`), so the writer inserts
nothing and every node stays on the mailbox path above. Code:
`internal/provisioning/changes.go`.

**Writer.** Every change of a peer's desired state inserts one pending
row (revision NULL) into `vpn_node_changes`, in the transaction (and
savepoint) that makes the change, if the peer's node has a sync row:

| Path | Kind | Generation | Priority |
|---|---|---|---|
| `CreatePeer` (Connect's placement, inside its savepoint) | `upsert` | 1 | 0 |
| `RequestRevoke` (Connect's replace and move, admin revoke, the `vpn.revoke_peers` outbox, the idle sweep) | `remove` | the new generation | by reason, below |
| `RetireNodePeers` (decommission; one set-based insert) | `remove`, for each peer that was provisioning or active | the new generation | 1 |

Priority 1 (enforcement, delivered first): `device_revoked`,
`key_rotated`, `subscription_suspended`, `subscription_ended`,
`account_suspended`, `account_deleted`, `bandwidth_exceeded`, `admin`,
`node_decommissioned` (`RevokePriority`). Priority 0: creates, `moved`,
`idle` and any other reason.

No row for bookkeeping that does not change what the node should have:
activation, the confirmed revocation, a recorded command error, a failed
peer, the idle clocks (`TouchPeer`, `RestartIdleClocks`), a revocation of a
peer that is already revoking (it reports false and changes nothing), and
probe peers (`vpn_probe_peers`).

The writer reads `vpn_node_sync` with a plain `EXISTS` and never locks it:
a transaction that touches several nodes (a connect that moves a device,
the outbox, the idle sweep) takes no node-level lock in any order, so it
cannot deadlock on them. Its only lock is the foreign key's `KEY SHARE`
on the `vpn_nodes` row, which a peer insert takes anyway.

**Sealer.** `SealChanges(ctx, tx, nodeID) (from, to, err)` runs in its own
short transaction (the gateway's, in Phase 2B; only tests call it now). It
locks the node's `vpn_node_sync` row (`FOR UPDATE`), locks and numbers up
to `MaxSealBatch` (10 000) pending rows `desired_revision + 1 …` in id
order, sets `sealed_at`, moves `desired_revision` on by the count and
returns the range (`from > to` when nothing was pending;
`ErrNodeNotSynced` without a sync row). Concurrent sealers of one node
wait for each other on the row lock, so revisions are gap-free and never
assigned twice. Revisions are assigned in id (insert) order within a seal
batch, not in commit order: a writer that commits after a seal, even with
a lower id, is sealed in a later batch. Per-peer order is carried by the
peer's generation, on which the Agent fences (two changes of one peer
also keep their order, since the second transaction must see the first
committed to lock the peer). The database seals a row once: the trigger
`vpn_node_changes_seal_once` allows only revision NULL to a value with
`sealed_at`, nothing else changed, so a revision a node may hold is never
un-sealed or re-numbered.

**Retention.** `data_retention` prunes the log after
`RETENTION_NODE_CHANGES_DAYS` (default 7, 1–3650, never forever), keeping
what a sync node still needs: sealed changes it has not durably stored
while it was in contact within the window (`last_heartbeat_at`), and
pending changes of any sync node. Hard cap: a sealed change older than
four windows is pruned whatever its node, so a node that heartbeats but
never stores gets a `cursor_pruned` snapshot instead of an unbounded log
([schema-reference](../database/schema-reference.md#00048_node_sync)).

**Left for Phase 2B.**
- Creating a sync row must not miss a writer that read "no sync row" just
  before and commits after the node's first snapshot was read; the
  snapshot must be taken once such writers have committed (for example
  under the node lock connects take, `scheduler.Lock`, plus the peer lock
  a revocation takes).
- Pending rows of a sync node are kept until sealed (they have no
  retention cap): Phase 2B adds a worker sealer that seals every sync node
  periodically (not only while it is connected) and an alert on the age
  of the oldest pending row, and deletes the sync row when a node is
  decommissioned, or a node that never returns keeps its pending rows.
- The gateway records the Agent's `store_id` and serves
  `full_requested_at` / `full_requested_reason` (columns present, unused
  until then).

## Invariants and security rules

- **A successful provisioning response does not mean connected.**
  Connection state comes only from handshake telemetry ([sessions.md](sessions.md)).
- **Client-reported status is never trusted.** Connect re-checks account,
  subscription, device and key every time; node eligibility is re-checked
  under lock.
- **The domain change and its job commit together** (outbox). A peer is
  never created without its provisioning job, and a revocation never
  without its removal job.
- **No private keys** are received or logged, and none is sent to a node.
  A Core-held device key is stored sealed and rendered only for its owner
  (ADR-0034). Device public keys are globally unique (Phase 3).
- **Commands carry only what the Agent needs:** the peer ID, public key,
  addresses (`allowed_ips`: the IPv4 `/32`, then the IPv6 `/128` on a
  dual-stack engine), generation and, for an engine other than `default`,
  `engine_id` ([command-reference.md](../grpc/command-reference.md)).

## Limitations (Phase 8)

- **No IPv6 back-fill.** IPv6 is given only to new peers, when the engine
  reports an IPv6 subnet and has an equal IPv6 pool. Existing peers keep
  IPv4 only until the device is placed again. Adding IPv6 to existing
  3x-ui clients would need one update per client, and enabling IPv6 on an
  inbound recreates its device.
- **Live peers are not moved automatically.** A peer on an engine that was
  withdrawn, or that now has an IPv6 mismatch, stays until the device's
  next connect, which moves it (`moved`). Reconciliations still include
  it.
- **Several engines do not isolate peer changes.** With 3x-ui v3.10.0 and
  v3.12.0,
  adding or changing a peer resets sessions only on its own inbound, but
  every peer change triggers a full Xray restart within 30 s. That
  restart closes in-flight relayed TCP connections on every inbound of the
  instance. Batching therefore has to be per instance, not per engine.
- **Idle clocks: what is not covered.** The idle sweep keeps a node's
  outage apart from disuse for every gap that heartbeats or health show
  ([Idle sweep](#idle-sweep-vpn_idle_peer_sweep)). It cannot in these
  cases:
  - *The stream is away while heartbeats stay healthy.* The sweep skips
    the node meanwhile, but no clock restarts when the stream returns: the
    status row has no record of when a stream was lost (a clean close
    clears the marker). A handshake that is more than 10 minutes old by
    then is dropped, so a peer that was used only early in such an outage
    can be removed as idle afterwards.
  - *The Agent reports `ENGINE_STATUS_OK` but cannot read handshakes.*
    The node looks like one on which nobody uses the VPN.
  - *Handshakes are delivered at most once.* If the Core fails to store a
    report, the Agent does not send it again; the peer's next handshake
    is reported as usual.
  - *The node's clock is wrong.* Handshake times come from the node. More
    than 10 minutes behind or 2 minutes ahead, they are ignored
    (`routevpn_vpn_handshakes_ignored_total`), while the node still counts
    as reporting.
  - *Gaps of at most 5 minutes that follow each other.* Every change of
    health or reason starts a new measurement, and the gaps are not added
    up. A silence of up to 5 minutes on a node that is still `healthy`,
    ended by a heartbeat that makes it `unhealthy`, then up to 5 minutes
    `unhealthy`, restarts nothing, although the node could not report for
    up to about 10 minutes; nor does an unhealthy node whose reason
    changes more often than every 5 minutes.
  - *A restore to a point less than 5 minutes back* restarts no clock; the
    handshakes reported in those minutes are lost with them. Between 90 s
    and 5 minutes the sweep waits for each node to report again; under
    90 s it runs as usual at worker start.
- **After a restore, peers removed as idle since the backup are `active`
  again.** Their clocks restart with all others, so the Core keeps them for
  at least one more TTL, although their node removed them. Before
  2026-12-13 the sweep revoked them again when the worker started, along
  with peers that had been in use since the backup.
- **A connect moves a device whose node is away.** A connect while the
  peer's node is not eligible places the device on another node and
  revokes the old peer (`moved`); a configuration saved from the old peer
  stops working. The idle rules do not change that.
- **Not verified end to end:** real IPv6 egress from a node, ICMPv6, and
  the official Amnezia apps (Android, iOS, Windows, macOS). The Phase 8
  gate carried IPv6 TCP only inside the tunnel, between two 3x-ui
  instances (ADR-0025). The official Linux client (amneziawg-go with
  awg-quick) runs the issued configuration in the Agent's end-to-end test
  (ADR-0006, amendment).

## Metrics

| Metric | Labels | Meaning |
|---|---|---|
| `routevpn_vpn_peer_transitions_total` | `status` | Status changes made by provisioning jobs |
| `routevpn_vpn_agent_commands_total` | `kind`, `outcome` (`ok`, `rejected`, `failed`, `offline`, `timeout`, `error`) | Agent commands |
| `routevpn_vpn_peer_ready_seconds` (histogram) | `path` (`provision`, `reconcile`) | Seconds from a peer's `created_at` to its `activated_at` (database time), observed once per peer after the activating transaction commits ([connect latency baseline](../operations/monitoring.md#connect-latency-baseline)) |
| `routevpn_node_events_total` | `event` = `idle_clocks_restarted` | Heartbeats that restarted the idle clocks of a node's peers (exported by the gateway with the other node events, [nodes.md](nodes.md)) |

Alerts: [monitoring.md](../operations/monitoring.md).

## Tests

- `internal/vpn/vpn_test.go` covers:
  - connect → provision → config → disconnect (the peer stays) →
    reconnect (the same peer) → idle sweep (revoked, removed);
  - every connect rule and every eligibility condition through the
    database;
  - concurrent connects against capacity;
  - reconnecting on a full node;
  - revocation fan-out, moves and ordering;
  - an offline Agent with backoff and recovery;
  - rejection, exhausted retries and quarantine;
  - reconciliation in both directions;
  - the superseded-snapshot race, reproduced deterministically;
  - sessions;
  - admin operations.
- Idle peers and nodes that could not report:
  - `internal/provisioning/idle_test.go`: which node states let the sweep
    consider a peer (healthy, fresh heartbeat, fresh stream; every other
    combination is left alone), handshakes on reporting nodes,
    `LockIdleClocks` and `RestartIdleClocks`, and the sweep against a
    heartbeat or a restart in flight.
  - `internal/nodes/reporting_test.go`: the decision table of
    `idleClockRestart`, and the relation of `MaxReportingGap` to the
    heartbeat, recovery and handshake timings.
  - `internal/nodes/idle_clocks_test.go`: one restart after each kind of
    long gap (Agent disconnected, Core down, database restored, silence
    noticed late, engine down with heartbeats continuing, reason changed
    during an outage, node enrolled again), with the peer surviving until
    a full TTL has passed; no restart after short interruptions; the log
    line and the counter; concurrent heartbeats restart once; the restart
    is atomic with the heartbeat (the sweep, run while the restart waits
    for a peer lock, revokes nothing); the lock order against
    Connect-like, decommission-like, handshake and sweep transactions
    (the only test that catches a wrong order in the heartbeat itself).
  - `internal/platform/config`: a session retention shorter than the idle
    TTL is refused.
  - `internal/vpn/idle_sweep_test.go`: the same through Connect and the
    Agent double: an idle peer on a reporting node is revoked and removed;
    nothing is revoked when the worker starts with old heartbeats
    everywhere, or on a node that does not report; a peer outlives its
    node's outage by a full TTL; restarts, connects, handshake reports and
    the sweep running at once.
  - `internal/app/nodegw/idle_clocks_test.go`: the path over gRPC with
    mutual TLS (Heartbeat and handshakes on the stream).
- `internal/sessions/lockorder_test.go`: a handshake report locks a
  peer's user and device before the peer, like Connect.
- `internal/provisioning/changes_test.go` covers the node change log:
  one pending row per create, revocation (every reason) and decommission
  on a sync node and none elsewhere; the outbox and the idle sweep;
  savepoint rollback; no row for bookkeeping; the sealer (contiguous from
  `desired_revision + 1` in id order, idempotent, batches, a node without
  a sync row); two sealers and many writers at once; a writer committing
  while a sealer holds the sync row; and two transactions writing to two
  sync nodes in opposite order (no deadlock).
- `internal/provisioning/commands_test.go` covers the mailbox.
- `internal/app/nodegw/stream_test.go` covers commands and events over a
  real gRPC stream.
- `internal/app/api/vpn_integration_test.go` covers the HTTP flow with a
  queue runner.
- `internal/vpn/engines_test.go`:
  - `TestDualStackEnginesAndTiers`: dual-stack addresses (`::2` first),
    the `allowed_ips` order sent to the Agent, the `Address` line and the
    endpoint port per engine, `engine_id` in commands and reconciliations,
    stickiness, IPv6 mismatch, IPv6 pool removal refused while in use,
    tiers and withdrawn engines;
  - `TestIPv6AllocationIsUniqueUnderConcurrencyAndQuarantined`.
- `internal/app/api/engines_integration_test.go` (`TestDualStackHTTPFlow`)
  covers the Phase 8 admin and client HTTP surface.
- `tests/e2e/vpn_test.go` runs the whole flow against the compose stack
  with a test Agent. `TestDualStackEnginesThroughAgent` reports a
  dual-stack engine `eu2` with `engines.v1` through the real gateway,
  places a tier-`gold` customer on it, then withdraws it.
