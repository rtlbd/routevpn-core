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
  (`vpn_peers_one_live_per_device_uq`; since migration 00055 the index is
  `vpn_peers_one_live_session_per_device_uq`, which applies to `session`
  peers only: a device's fleet installations (ADR-0048 Phase 3, scope
  `fleet`) are limited to one live row per node and engine by
  `vpn_peers_one_live_per_device_node_engine_uq`).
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
(`vpn.NormalizeRegion` maps `auto` to empty). `country_code` (ISO 3166-1
alpha-2, `vpn.NormalizeCountry` upper-cases it; not with a region) asks
for any node in that country (`scheduler.Request.Country`, matched against
`vpn_nodes.country_code`), chosen as for auto; the fleet branch keeps only
the country's usable nodes. With a plan that restricts regions, the
country must have a node in one of them (`403` otherwise); a country with
no node at all answers `503 no_server_available`. Outside `legacy` mode, an auto
connect carries the client's approximate location: the request's origin
(`origin.From`, resolved once per request by the API middleware from
Cloudflare's headers), whose location is dropped when the client address
is one of the nodes' public addresses (a device calling through its
tunnel; `vpn.NodeAddresses` reloads that set every 5 minutes in the
background, so no request waits on DNS). Without a location of its own,
Auto uses the device's last known point, else its last known country,
when it was recorded at most 7 days ago (read with the device lock;
[ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md)).
Every successful connect records the address and, when known, the
location on the device and in `device_connections`, in the same
transaction ([devices](devices.md#connect-history-and-last-location));
the location is never logged.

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
else; the response is `204` whether or not the device has a peer. A
device counts as connected when it has a live session peer or a live
fleet installation ([Fleet installations](#fleet-installations-in-existing-paths-adr-0048-phase-3c));
neither is changed.

Peers that are not used are removed by the idle sweep (below), with reason
`idle`. Revoking the device, and every loss of entitlement, still removes
its peer at once.

### Idle sweep (`vpn_idle_peer_sweep`)

Every 5 minutes the worker revokes, with reason `idle`, the `active`
session peers nobody used for `VPN_PEER_IDLE_TTL` (default 24 h, 1 h to 90 days): the
peer's idle clock (`last_used_at`) started that long ago, and its node has
reported no handshake since (`vpn_sessions.last_handshake_at`). Each
transaction takes at most 500 peers, locked with `SKIP LOCKED`: a connect
that holds a peer keeps it, and a connect that comes after the sweep's lock
finds the peer `revoking` and places a new one. The removals are queued
together, so the Agent applies them in one 3x-ui change. Fleet
installations (scope `fleet`) are never swept, however long unused: they
are the device's standing entitlement on every fleet node and leave only
with it (ADR-0048 Phase 3); their idle clocks are neither locked nor
restarted (`LockIdleClocks` and the sweep filter on `scope = 'session'`).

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
- **Handler.** It locks the target's live **session** peers that were
  created at or before `requested_at` and requests their revocation;
  session peers created later belong to a newer entitlement and are left
  alone. The target's live **fleet** installations are selected by current
  eligibility instead (`fleetEntitledSQL`: device and account active, the
  installation's key still active, an active subscription within its data
  limit), whatever their creation time, so an installation a creator
  committed after the change is revoked too (ADR-0048 decision 49,
  security review B1). Then it queues a follow-up `vpn.fleet_reconcile_device`
  (reason `revoked`) `FleetRevokeFollowUp` (10 s) later, for the user or
  device (a key target: the key's device), which catches a creator still
  open while the job ran and installations that no longer match tier,
  regions or mode.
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
[devices.md](devices.md#core-held-keys)). Its connection is the device's
session peer when that is `active`, else the device's most recently used
`active` fleet installation (ADR-0048 decision 36, below).

### Admin operations

| Endpoint | Permission | Audit action |
|---|---|---|
| `GET /api/v1/admin/peers`, `GET /api/v1/admin/peers/{peerID}` (with events) | `peers:read` | — |
| `POST /api/v1/admin/peers/{peerID}/revoke` | `peers:revoke` + may manage the owner | `admin.peer_revoked` |
| `GET /api/v1/admin/vpn-sessions` ([what else it needs](sessions.md#api)) | `peers:read` | — |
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
| `vpn.fleet_reconcile_device` | 30 | 20 | Reconciles the fleet installations of one device or every device of a user (renew, remove, create); sends nothing itself: the rows travel by revision sync ([Fleet reconciler](#fleet-reconciler-adr-0048-phase-3d)). |

On a node that syncs by revision the provision and revoke jobs take the
[job fallback](#revision-sync-adr-0048-phase-2b) instead of the mailbox,
and a reconciliation sends nothing (`admin` and `node_re_enrolled` request
a snapshot). Fleet installations get no per-peer jobs (`RequestRevoke`
queues none for them); a provision or revoke job of one (queued by an
older release) takes the job fallback on a sync node and otherwise ends
without a mailbox command (`outcome="fleet_refused"`, logged as a
warning): fleet rows are never sent by the mailbox.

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

The desired set holds session peers only. A node without a sync row may
still have fleet rows from before it left revision sync: they are never
desired, so the full `Reconcile` removes them from the engine, and the
result confirms the snapshot's `revoking` fleet rows set-based (one
statement: `revoked`, their open sessions ended, a `revoked` event each),
after locking them in ID order before the session peers. A live fleet row
on such a node (which `LeaveSync` revokes) is only logged as a warning.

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
| `vpn_reconcile_schedule` | 1 min | Queues `periodic` reconciliations, one per node per 15-min bucket (not for sync nodes). |
| `node_sync_seal` | 30 s | Seals the pending changes older than 10 s of every sync node and sets the `routevpn_vpn_node_sync_*` gauges ([Revision sync](#revision-sync-adr-0048-phase-2b)). |
| `agent_command_prune` | 1 h | Deletes `agent_commands` rows older than 24 h. |
| `vpn_idle_peer_sweep` | 5 min | Revokes peers unused for `VPN_PEER_IDLE_TTL`, on nodes that are reporting (see [Idle sweep](#idle-sweep-vpn_idle_peer_sweep)). |
| `vpn_session_sweep` | 1 min | [sessions.md](sessions.md) |

Every periodic task (also those of other modules) exports
`routevpn_periodic_last_success_timestamp_seconds{task}` and
`routevpn_periodic_overdue_after_seconds{task}` (twice interval plus
timeout); `RouteVPNPeriodicTaskOverdue` fires when a task has not
succeeded within that time.

## Node change log (ADR-0048 Phase 2)

Storage and writer for node revision sync
([ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
decisions 25 and 27; tables in [schema-reference](../database/schema-reference.md#00048_node_sync)).
A node syncs by revision exactly when it has a `vpn_node_sync` row. The
gateway creates the row when the node's Agent reports `peersync.v1` with
the `awg` engine backend ([Revision sync](#revision-sync-adr-0048-phase-2b));
every other node, and every 3x-ui node, has none and stays on the mailbox
path above, unchanged. Code: `internal/provisioning/changes.go`.

**Writer.** Every change of a peer's desired state inserts one pending
row (revision NULL) into `vpn_node_changes`, in the transaction (and
savepoint) that makes the change, if the peer's node has a sync row:

| Path | Kind | Generation | Priority |
|---|---|---|---|
| `CreatePeer` (Connect's placement, inside its savepoint) | `upsert` | 1 | 0 |
| `RequestRevoke` (Connect's replace and move, admin revoke, the `vpn.revoke_peers` outbox, the idle sweep) | `remove` | the new generation | by reason, below |
| `RetireNodePeers` (decommission; one set-based insert) | `remove`, for each peer that was provisioning or active | the new generation | 1 |
| `ReplaceProbePeer` (ADR-0039 probe peer) | `upsert` for the new probe peer, `remove` for the old one | 1, and 2 for the remove | 0 |
| The job fallback (`vpn.provision_peer`, `vpn.revoke_peer` on a sync node) | the job's `upsert` or `remove` | the job's | as above |

Priority 1 (enforcement, delivered first): `device_revoked`,
`key_rotated`, `subscription_suspended`, `subscription_ended`,
`account_suspended`, `account_deleted`, `bandwidth_exceeded`, `admin`,
`node_decommissioned` (`RevokePriority`). Priority 0: creates, `moved`,
`idle` and any other reason.

No row for bookkeeping that does not change what the node should have:
activation, the confirmed revocation, a recorded command error, a failed
peer, the idle clocks (`TouchPeer`, `RestartIdleClocks`), and a revocation
of a peer that is already revoking (it reports false and changes nothing).

The writer reads `vpn_node_sync` with a plain `EXISTS` and never locks it:
a transaction that touches several nodes (a connect that moves a device,
the outbox, the idle sweep) takes no node-level lock in any order, so it
cannot deadlock on them. Its only lock is the foreign key's `KEY SHARE`
on the `vpn_nodes` row, which a peer insert takes anyway.

**Sealer.** `SealChanges(ctx, tx, nodeID) (from, to, err)` runs in its own
short transaction: the gateway's sync runner seals its node before every
read (`SealPending`), and the worker's `node_sync_seal` task seals every
sync node, connected or not, whose oldest pending row is older than 10 s
(`SealDue`, every 30 s). It
locks the node's `vpn_node_sync` row (`FOR NO KEY UPDATE`, which does not
conflict with the `FOR KEY SHARE` of `LockNodeSyncShared`, below), locks
and numbers up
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

**Fleet writers (Phase 3D).** `LockNodeSyncShared(ctx, tx, nodeID)` takes
the node's sync row `FOR KEY SHARE` and reports whether it exists. A
transaction that creates fleet installations on a node takes it before
locking or inserting any of the node's fleet rows (lock order: sync row,
then fleet peers in ID order). It never waits for the sealer, but it holds
`LeaveSync` (which deletes the row) until it commits, so a leave cannot
miss a fleet row created at the same time: `LeaveSync` revokes every
live fleet row of the node after the delete.

**Retention.** `data_retention` prunes the log after
`RETENTION_NODE_CHANGES_DAYS` (default 7, 1–3650, never forever), keeping
what a sync node still needs: sealed changes it has not durably stored
while it was in contact within the window (`last_heartbeat_at`), and
pending changes of any sync node. Hard cap: a sealed change older than
four windows is pruned whatever its node, so a node that heartbeats but
never stores gets a `cursor_pruned` snapshot instead of an unbounded log
([schema-reference](../database/schema-reference.md#00048_node_sync)).

### Revision sync (ADR-0048 Phase 2B)

The gateway delivers a sync node's revisions on its Connect stream as
`PeerSync` messages (protocol: [agent-protocol.md](../grpc/agent-protocol.md#revision-sync-peersyncv1)).
Code: `internal/provisioning/sync.go` (membership, cursor, delta,
snapshot, digest, sealing), `internal/provisioning/applystatus.go`
(engine results), `internal/app/nodegw/sync.go` (the per-stream runner).

**Rollout switch (`NODE_SYNC_ENABLED`, default off).** A gateway with the
switch off joins no node, whatever its Agent reports, and moves a node
that has a sync row back to the mailbox (`LeaveSync`, below) as soon as
its next stream opens. Turning it off is therefore the rollback: every
node is reconciled in full by the mailbox on its next stream. Set the
same value on every gateway replica; the upgrade order is in
[deployment.md](../operations/deployment.md#revision-sync-rollout).

**Membership.**
- **Join.** The Agent sends `Event.sync_status` first on every stream.
  The gateway first reads the node's eligibility (`SyncEligible`: the
  switch on, `peersync.v1` and `awg`) and only then holds back mailbox
  peer commands and calls `JoinSync`, which needs the stream marker
  (`stream_gateway` = this gateway), `peersync.v1` in the node's
  capabilities and `engine_backend = 'awg'`, and a node that is not
  decommissioned (it takes the node row `FOR SHARE`, the order
  Decommission uses). In one transaction it inserts the sync row and
  expires the node's pending `ensure_peer`, `revoke_peer` and `reconcile`
  commands. A new row starts at revision 1, the empty initial state
  without a change row, so a snapshot's target is never 0 (an Agent's
  cursor 0 means "no sync state"). The gateway retries every second for
  up to 30 s while the first heartbeat with the capability is on its way;
  after that the node stays on the mailbox
  (`routevpn_nodegw_sync_membership_total{event="refused"}`).
- **Mailbox commands.** From just before the join, the dispatcher expires
  instead of sending any `EnsurePeer`, `RevokePeer` or `Reconcile` claimed
  for that stream (`routevpn_nodegw_sync_legacy_commands_dropped_total`);
  their jobs then take the job fallback below. A worker waiting for such
  a command sees it expired at once (`ErrCommandExpired`, counted as
  `routevpn_vpn_agent_commands_total{outcome="expired"}`) and the job
  retries immediately. Other commands (`EnsureEngine`, `ExportEngineKey`,
  `Probe`) still use the mailbox.
- **Leave.** A node with a sync row whose Agent sends no `sync_status`
  within 5 s of opening the stream (a downgrade, a reinstall with 3x-ui)
  leaves: `LeaveSync` deletes the sync row and the node's change rows,
  moves every `provisioning` or `active` fleet installation of the node
  to `revoking` with reason `node_drained` (one set-based statement: a new
  generation, `revoke_requested_at`, one `revoke_requested` event each, in
  ID order; no change rows, no jobs), and queues an `agent_connected`
  reconciliation, which sends the full desired set (session peers) by the
  mailbox, so no revocation is lost and the fleet rows are removed and
  then confirmed by its result. The reconciliation is
  debounced (`ReconcileDebounce`, 10 s, shared with the reconciliation of
  the stream's open): a node that leaves and joins again repeatedly gets
  at most one per window, and one that synced again by the time it runs
  skips it. A leave does not reset the snapshot build limit (below).
- **Membership failures.** If the node's membership cannot be read when
  the stream opens, or a leave fails (the database), the gateway ends the
  stream `UNAVAILABLE` (`routevpn_nodegw_sync_state_failures_total`):
  nothing would retry it on that stream, and the next stream reads and
  leaves again, so a node never stays half-joined or synced when it
  should have left.
- **Decommission** deletes the sync row in its own transaction
  (`DropNodeSync`); the removals it logged are never sent (the Agent
  removes every peer when its certificate is refused, ADR-0048 item 7)
  and retention prunes them.

**Job fallback (decision 28).** Provisioning jobs are still queued for
peers of sync nodes. On a sync node, `vpn.provision_peer` and
`vpn.revoke_peer` do not use the mailbox: after their usual status and
generation check they insert the change row for their (peer, generation)
if there is none (one statement, `syncFallback`, index
`vpn_node_changes_peer_generation_idx`) and finish. A writer that read "no
sync row" just before the join, and committed after the node's first
snapshot was read, is therefore never lost: its job writes the missing
row, which goes out in the next delta. The decision is per (peer,
generation), never per node. `routevpn_vpn_node_sync_jobs_total{kind,
outcome}` counts `present` (the row was there) and `written` (the job
wrote it, logged at info).

**Resume.** On join, and whenever the Agent's cursor (from
`sync_status`, or from a `SyncAck` that disagrees) differs from what the
Core expects, `ResumeSync` locks the sync row, decides (`DecideSync`,
pure) and records the result:

| Condition, in order | Decision |
|---|---|
| a cursor above 2^63−1 | `node_mismatch` snapshot |
| a new sync row, or cursor 0 | `cursor_unknown` snapshot |
| (`sync_status` only) another `store_id` than the recorded one | `cursor_regressed` snapshot |
| a cursor below `durable_revision` | `cursor_regressed` snapshot |
| a cursor above `desired_revision` (the Core was restored) | `node_mismatch` snapshot |
| a revision in (cursor, desired] missing from the log | `cursor_pruned` snapshot |
| a requested full sync (`full_requested_at`) | its reason |
| otherwise | delta from the cursor; a cursor above `durable_revision` (a lost ack) is adopted |

The `store_id` is recorded; a snapshot decision sets `full_requested_at`
and `_reason` unless a request is already pending. The update carries the
stream owner guard. A `sync_status` that names another `node_id` (or
none) is not a resume reason but a contract violation: nothing is
recorded, it is counted (`routevpn_nodegw_sync_violations_total`) and the
runner backs off a minute. A resume that decides a delta with nothing to
send sends one empty `DELTA` at the cursor (`from_revision` =
`to_revision`): the Agent's ack is its first sync contact (a restarted
engine waits for it before restoring peers) and moves nothing.

**Deltas.** One `PeerSync` in flight per node (window 1, 20 s ack
timeout, then sent again from the recorded cursor). `BuildDelta` reads,
in one `REPEATABLE READ READ ONLY` transaction, up to 4 096 revisions after
the cursor and groups them by peer: a peer that is live now is an upsert
of its current state, any other peer a remove at its current generation;
a current probe peer is an upsert. Priority is the highest of the peer's
rows. An OK `SyncAck` moves `durable_revision` only from the delta's
start (`RecordDeltaAck`); every write of the gateway is guarded by
`stream_gateway` = this gateway, so a gateway that lost the stream writes
nothing. Answers that claim no disagreement or no progress are contract
violations (`acks{outcome="invalid"}`, one minute's backoff):
`FAILED_PRECONDITION` for a delta whose `SyncAck` reports exactly the
delta's `from_revision`, `OK` for a delta whose `SyncAck` reports a
cursor below its `to_revision`, and `FAILED_PRECONDITION` for
`REMOVE_ONLY` (accepted at any cursor). Every resume that follows an
answer without progress (another cursor in `FAILED_PRECONDITION`, an
`OK` with a cursor above `to_revision` or one the Core had not recorded)
uses the resume backoff: 1 s, doubling to 30 s, reset only by a recorded
delta ack or a committed snapshot, so an Agent cannot make the gateway
seal, read, start snapshots and send at round-trip speed. Snapshot
answers are checked the same way: an `OK` to `SNAPSHOT_CHUNK` *i* must
count chunk *i* stored (`chunks_stored` > *i*), and an `OK` to
`SNAPSHOT_END` must report the target (a committed snapshot always does);
both are invalid otherwise. Fewer chunks than before is accepted (the
Agent dropped its staging, for example after leaving sync) but is no
progress. `FAILED_PRECONDITION` to a snapshot message and transient
failures double the separate retry backoff, which also resets when more
chunks of the snapshot are stored than ever before on the stream (the
runner keeps that high-water mark per snapshot ID across transfers); a
new transfer, a contact `DELTA`, a `REMOVE_ONLY` and a `SNAPSHOT_BEGIN`
that reports no more chunks reset nothing. A backoff never shortens one
already running. While the runner
backs off, enforcement removes not yet sent still go out as one
`REMOVE_ONLY` at most every 10 s (`syncBackoffRemoveEvery`).

**Removes ahead of a backlog.** A node more than one delta behind (its
desired revision more than 4 096 above its cursor, as after the first
installation of tens of thousands of fleet peers) gets the enforcement
removes (priority 1) sealed beyond the next delta's range first, as one
`REMOVE_ONLY` (`sendRemovesAhead`), and only then that delta: a
revocation never waits for the deltas sealed before it. Removes already
sent are not sent again (`heldRemovesUpTo`, raised by the ack); at most
`heldRemoveReads` ranges are read per step. A node within one delta of its
desired revision gets the removes in the delta, as before.

**`not_after`.** Upserts of fleet installations in deltas and snapshots
carry the peer's `not_after` (`Peer.not_after`, ADR-0048 decision 37);
session peers carry none. The snapshot fingerprint covers it (` na=<unix
nanoseconds>` appended to the peer's line only when set, so a node with
session peers only keeps its fingerprints), so a renewal that moves only
`not_after` gets a new snapshot ID. The desired-set digest is unchanged
(`<peer_id> <generation>` lines, a protocol contract): a renewal bumps the
peer's generation. `EnsurePeer` and `Reconcile` never carry `not_after`.
A full chunk of 16 384 fleet upserts at their largest (dual stack,
`not_after`, a 32-character engine ID) is about 3.1 MiB, under the 4 MiB
message limit.

**Snapshots.** `BuildSnapshot` reads the desired set (live peers and the
node's desired probe peers as upserts, revoking peers as removes at their
generation) in one `REPEATABLE READ READ ONLY` transaction at
`desired_revision`, after sealing; pending rows make it seal and read
again (at most 5 times). It is cut into chunks of 16 384 entries
(`SNAPSHOT_BEGIN`, `SNAPSHOT_CHUNK` …, `SNAPSHOT_END`). The snapshot ID is
a UUIDv8 of the time and a fingerprint of the content: a retry of the
same content at the same target keeps the ID, so the Agent (or another
gateway after a takeover) resumes after the chunks it stored; different
content always gets a new ID. While a snapshot is on the way,
enforcement removes (priority 1) sealed above its target go out first as
`REMOVE_ONLY`. `RecordSnapshotStart` records the ID, the target and
`last_full_reason`/`last_full_at` (the start), and the start again in
`vpn_node_status.sync_snapshot_started_at`, which outlives the sync row; `RecordSnapshotDone` sets
`durable_revision` and `snapshot_revision`, and clears the request only if
it is not newer than the content. A `SNAPSHOT_END` answered `UNAVAILABLE`
(the Agent is running its local engine reconcile) is transient: after a
backoff (1 s doubling to 30 s) the transfer continues with `SNAPSHOT_BEGIN`
of the same ID, which reports every chunk stored, then `SNAPSHOT_END`.

**Snapshot build limit.** Reading a snapshot reads the node's whole
desired state, and the Agent controls most reasons for one (its cursor,
its `store_id`, its requests). So at most one snapshot is read per node
and minute (`SnapshotStartInterval`), whatever the reason, checked in the
database against the later of `last_full_at` and
`vpn_node_status.sync_snapshot_started_at` (`SnapshotWait`, database
clock; it holds across streams, gateways and leaves). Only the very first
snapshot of a node (both NULL) is never held back; a node that leaves and
joins again gets a new sync row but not a free snapshot. While a snapshot
waits, deltas continue if the Agent's cursor passed every check (the
pending request was made for a valid cursor: `digest_mismatch`,
`agent_request`, `admin`); otherwise only enforcement removes (priority
1) go out, as `REMOVE_ONLY`, from the lower of the Agent's reported
cursor and `durable_revision` (`BuildPriorityRemoves`), so the limit never
holds back a revocation that is still in the change log. A runner sends the snapshot it read last again,
without a new read, while the desired revision is still its target
(not for `digest_mismatch` or `admin`, which ask for a fresh read).
`routevpn_nodegw_sync_snapshot_builds_total{result}` counts `built`,
`reused` and `rate_limited`.

**Requests and anti-entropy.** A `SyncRequest` asks for an
`agent_request` snapshot, at most one started per minute per node. The
digest covers the Agent's **store**, not its engine: the Agent reconciles
its engine against its complete store itself (every 15 minutes and on
local drift), so `PeerDrift` and `EngineRestarted` from a sync node queue
nothing. When the
Agent is at `desired_revision` with nothing in flight, the digest of its
`sync_status` (SHA-256 over the sorted lines `"<peer_id> <generation>\n"`
of its stored desired set) is compared with the Core's; a mismatch asks
for a `digest_mismatch` snapshot, at most one per 15 minutes. The
periodic reconciliation is not scheduled for sync nodes;
`vpn.reconcile_node` jobs for them change nothing, except `admin` and
`node_re_enrolled`, which request an `admin` snapshot.

**Engine results (`PeerApplyStatus`).** `ApplyResults` applies up to
1 000 results per message, for the gateway that holds the stream and
only while the node has a sync row (otherwise every result is dropped as
`not_sync_node`), with every update filtered by the node, in one
transaction that locks the node's peers in ID order:
- an OK `UPSERT` at the peer's generation activates a `provisioning`
  peer (event `activated`, detail `peersync`) or records
  `applied_generation` of an active one; an OK `UPSERT` of the node's
  probe peer marks it installed;
- an OK `REMOVE` confirms only a `revoking` peer at that generation
  (`revoked`, its open session closed); for any other peer it is a no-op;
- a failure records `last_apply_error` (the reason, printable characters
  only, cut to 64 bytes) and `apply_failed_at` on a live peer; a
  `command_failed` event is written only on the transition into failure
  (`apply_failed_at` was NULL) and at most once per peer and generation,
  so a node alternating results cannot grow the history; the same reason
  again within `FailureRefreshInterval` (1 minute) writes nothing
  (`repeated`), so resent failures do not rewrite the row; the peer stays
  live;
- results for an older generation are `stale`, for a newer one
  `future_generation`, for another node's or an unknown peer
  `foreign_peer`; a message for another `node_id` or with more than
  1 000 results is refused whole. Results are resent on every new stream
  (and unconfirmed ones every 60 s for about 10 minutes); they are
  idempotent, and a repeat writes no row (only the peers' row locks).

If recording the results fails (the database), the gateway ends the
stream with `UNAVAILABLE` (`routevpn_nodegw_sync_apply_failures_total`):
the Agent reconnects and sends its unconfirmed results again. The worker
gauge `routevpn_vpn_node_sync_revoke_pending_seconds` (alert
`RouteVPNNodeSyncRevokePending`, critical, above 5 minutes for 2) is the
age of the oldest `revoking` peer of any sync node, read from `vpn_peers`
only: it covers an offline node, stuck delivery, a failing engine and
lost results alike, and retention pruning the change row does not clear
it. `routevpn_vpn_node_sync_revoke_unconfirmed_seconds` narrows it to
removals a connected node has stored but not confirmed.
`routevpn_vpn_mailbox_revoke_pending_seconds` (alert
`RouteVPNMailboxRevokePending`, critical, above 15 minutes for 5) is the
same age for nodes without a sync row, including the window after a
leave. A failed `REMOVE` at the generation of a peer that is already
`revoked` or `failed` is dropped as `remove_failed` (not `stale`) and
warns (`RouteVPNNodeSyncRemoveFailed`).

**Event limits.** Token buckets bound the revision sync events of each
node on each gateway, kept across the node's streams (reconnecting does
not refill them): `peer_apply` counted in results, not messages (each
message costs its result count): 80 000, then 2 000 per second;
`sync_status` 10 then one per 5 s; `sync_request` 5 then one per 10 s.
Events over the limit are dropped whole and counted
(`routevpn_nodegw_sync_events_dropped_total{event}`). The `peer_apply`
budget is sized for the Agent's pacing (80 messages, then 16 per second,
of up to 1 000 results each): the full result set of a node at the
65 536-peer address limit fits in the burst, which refills in about 33 s,
so a full resend after every reconnect, or every minute, passes. A
dropped `peer_apply` is recovered only when the Agent sends the results
again.

## Fleet installations in existing paths (ADR-0048 Phase 3C)

Phase 3D creates fleet installations (`vpn_peers.scope = 'fleet'`); step
3C made the existing paths correct while they exist, with session peers
handled exactly as before. Code: `internal/provisioning/peers.go`,
`fleetnodes.go`.

**Lookups.** `LiveSessionPeerForDevice` (Connect, Disconnect, DeviceConfig)
reads the device's live session peer only; before 3C the device lookup
would have returned any live row. `LiveFleetPeer` reads the device's
installation on one node and engine, `FleetPeersForDevice` all its
`provisioning` or `active` installations by node, and
`RecentFleetPeerForDevice` its most recently used one (decision 36: the
newest handshake of its sessions, then `last_used_at`, `created_at` and
the ID, newest first; `activeOnly` limits it to `active`).

**Connections.** `GET /api/v1/vpn/connections` (`ListConnections`) shows
the user's session peers and, per device, only the most recently used
fleet installation, not one row per fleet node; the admin peer list shows
every row. Connect never replaces or revokes an installation and never
places a session peer on a fleet node; with `VPN_FLEET_MODE` on it may
answer with an installation ([Connect](#connect-fleet-branch)).

**Capacity.** The scheduler counts session peers only
(`vpn_peers_session_live_idx`: the counts' predicate matches the partial
index), so installations never make a node look full (decision 31), and a
node that reports `fleet_address.v1` never receives a session peer
(`Candidate.FleetNode`, decision 39).

**Revocation.** `RequestRevoke` writes the change row of a fleet
installation as for a session peer (priority by reason; `node_drained`
and `fleet_disabled` are priority 0) and queues no job. The idle sweep
skips installations. Decommission retires them with every other peer.

### Fleet nodes

`FleetNodeStates` / `FleetEligibleNodes` decide whether a node can hold
fleet installations; `FleetNodeState.Ineligible` returns the first reason
it cannot, in this order:

| Reason | Condition |
|---|---|
| `not_enrolled` | not enrolled |
| `decommissioned` | decommissioned |
| `admin_state` | `draining` or `disabled` (`enabled` and `maintenance` keep it; health does not matter) |
| `not_enabled` | an operator has not opted the node in (`vpn_nodes.fleet_enabled`, below) |
| `not_synced` | no `vpn_node_sync` row |
| `no_capability` | `fleet_address.v1` not held (below) |
| `not_awg` | the latest heartbeat's `engine_backend` is not `awg` |
| `engine_count` | not exactly one reported engine |
| `engine_not_default` | the one engine is not `default` (step 3D: the Agent advertises `fleet_address.v1` only for its single `default` engine, and installations and the probe peer are only placed there) |
| `engine_subnet` | the engine's IPv4 subnet is not the IPv4 fleet range `10.200.0.0/16` |
| `engine_ipv6` | the engine has an IPv6 subnet and IPv6 fleet mode is off, or the subnet is not the IPv6 fleet range |
| `session_peers` | the node has a live session peer (provisioning, active or revoking) |

**Operator opt-in** (ADR-0048 decision 51, security review S1). A node
holds fleet installations only after an operator opted it in:
`PUT /api/v1/admin/nodes/{nodeID}/fleet` with `{"enabled": true|false}`
(`nodes:write`, MFA; `nodes.Service.SetFleetEnabled`; audited as
`admin.node_fleet_changed` with `from` and `to`; a repeat changes and
audits nothing; 409 for a decommissioned node). The node view has
`fleet_enabled`. New nodes start opted out, so an Agent that reports
`fleet_address.v1` cannot make its node a fleet node. Turning it off
revokes the node's installations as draining does (`node_drained`, 4,096
per node and run).

**One-command setup of a fleet node** (decision 55). `POST
/api/v1/admin/nodes/setup` with `"kind": "fleet"` creates a node with no
pool and `vpn_nodes.setup_kind = 'fleet'` (migration 00066), and its
command installs the Agent with one engine `default` (`rvawg0`) on
`10.200.0.0/16` (Debian 13, Agent v0.3.1 or later;
[node-setup.md](../operations/node-setup.md#fleet-nodes-amneziawg)). With
`auto_enable`, the probe that enables the node also opts it in
(`fleet_enabled`, audited `system.node_fleet_auto_enabled` with
`requested_by`, the creating administrator), only after checking in the
same transaction that the engine is on the fleet range; an operator who
changes the node's state or fleet setting first cancels it. This is the
only path on which the system, not an operator's request, sets
`fleet_enabled`, and it acts only on a node an administrator created as a
fleet node. The node then passes the rest of the order above as any
fleet node (sync, capability, the sync hold) before it gets
installations.

**Sync hold** (decision 52, security review S2). The reconciler, the
device job and a fleet connect create nothing on a node whose
`vpn_node_sync` row is younger than `FleetSyncHold` (10 minutes, database
clock; `FleetNodeState.SyncHeld`). The row is deleted on every leave, so a
node that cycles in and out of sync never receives installations. The
hold gates creation only (`routevpn_vpn_fleet_nodes{state="sync_hold"}`);
the gateway counts leaves per node class in
`routevpn_nodegw_sync_cycles_total{class="fleet"|"standard"}` (fleet: the
node is opted in), and `RouteVPNNodeSyncCycling` fires at more than 3
leaves of a class in an hour.

**Capability hysteresis.** The heartbeat records the node's
`fleet_address.v1` period in `vpn_node_status.fleet_capable_since` and
`fleet_capable_lost_at` (migration 00057). The capability is held while it
is reported and for `FleetCapabilityHysteresis` (10 minutes) after the
first heartbeat without it; a return within that time keeps the period, a
later one starts a new one. An Agent restart or a quick rollback
therefore does not remove the node's installations.

**Probe peer.** A fleet engine has no pool. `ProbeRanges` gives an
engine whose IPv4 subnet is the fleet range, and which has no pool equal
to its subnet, the fleet ranges: its probe peer gets `10.200.255.254`
(the IPv4 fleet range's probe address, which fleet IPAM never hands out)
and, if its IPv6 subnet is the IPv6 fleet range, that range's probe
address. Node probes (`nodes.ProbeTargets`, `ProbeTarget.Fleet`), the
desired probe peers of snapshots and reconciliations, and the node view's
"probe peer installed" all read it. The choice follows the engine's
subnet, not the capability, so a flapping capability never replaces the
probe peer. A fleet engine with an IPv6 subnet other than the IPv6 fleet
range is not probed (`nodeprobe`: no `/128` per peer).

**Addresses.** `vpn_peers_fleet_live_address_uq` (migration 00058) refuses
two `provisioning` or `active` fleet rows with one address on one engine
of one node.

## Fleet reconciler (ADR-0048 Phase 3D)

Code: `internal/provisioning/fleet.go` (desired state, creation, removal,
renewal), `fleetjobs.go` (job, tasks, metrics), `fleetreclaim.go`,
`keyshare.go`; `internal/vpn/fleetconnect.go`, `profile.go`.

**Desired state.** Every fleet-eligible device has one `provisioning` or
`active` installation on the `default` engine of every fleet-eligible node
(above) that serves its subscription's tier and lies in its allowed
regions, with the device's fleet address and `not_after` = the
subscription's exact `ends_at` (decision 37). A device is fleet-eligible
when `VPN_FLEET_MODE` includes its account (`all`; `staff`: the account
holds at least one permission, as the dashboard's staff check), the
device and the account are active, the device has an active key, the
subscription is active and before `ends_at`, the current term has data
left, and the device holds a live IPv4 fleet address that is not being
reclaimed. Addresses are allocated only by a fleet connect (decision 53,
amending decision 30): neither the reconciler nor the profile allocates
one, so a device that never connected through the fleet gets nothing. Fleet installations do not count against
`max_peers` (decision 31).

**Where it runs.** All three are idempotent.

| Path | When | Does |
|---|---|---|
| task `vpn_fleet_reconcile` | every minute | node by node: on a node that is not eligible (or with the mode `off`) revokes up to 4,096 live installations (`node_drained`; `fleet_disabled`); on an eligible node revokes the unwanted ones (up to 4,096) and creates the missing ones (up to the node's room) |
| job `vpn.fleet_reconcile_device` (priority 30, queue `provisioning`) | Extend and Fulfil (`renewed`, every device of the user), a connect that created an installation (`connect`), 10 s after every `vpn.revoke_peers` (`revoked`) | renews, removes and creates for those devices at once (creating at most the room each node has left) |
| task `vpn_fleet_health` | every minute (timeout 2 min) | [fleet health](#fleet-health): the fleet gauges and the stored snapshot |
| task `vpn_fleet_renewal_sweep` | every 15 minutes | renews whatever the jobs missed: reads the due devices once per run, soonest old `not_after` first (lapsed first), and renews them in batches of up to 4,096 installations, one short transaction each, so a batch's cost does not grow with what is still due |
| task `vpn_fleet_address_reclaim` | hourly | [address reclaim](#fleet-address-reclaim) |
| task `vpn_fleet_key_share` | every minute | [key sharing](#key-sharing-detection) |

**Gates.** Nothing is created on a node in its sync hold (`sync_hold`,
above), nor until its Agent has stored a first snapshot
(`vpn_node_sync.snapshot_revision > 0`; `waiting_snapshot`), nor while the
node holds `FleetPendingLimit` (4,096, one delta) provisioning
installations (`throttled`): a backfill of 65,532 devices reaches a node as
about 16 deltas and never holds up its enforcement removes for long. The
limit holds under concurrency (decision 54, security review L4): every
creator but Connect takes the node's creation lock
(`pg_advisory_xact_lock(480043, hashtext(node_id))`) before it counts and
keeps it until commit. A fleet connect creates one row without the lock and
may pass the limit by the number of concurrent connects.

**Bounded creators** (decision 49). Creator transactions set
`statement_timeout` 5 s and `transaction_timeout` 8 s
(`FleetCreatorStatementTimeout`, `FleetCreatorTxTimeout`), shorter than
the revocation follow-up delay, so the follow-up job sees every
installation a creator that read the old entitlement could still commit.

**Removal reasons and priorities.** An entitlement (`device_revoked`,
`key_rotated`, `account_suspended`, `account_deleted`,
`subscription_suspended`, `subscription_ended`, `bandwidth_exceeded`)
revokes at priority 1, as the revocation outbox does: the outbox stays the
primary path; the reconciler only catches what it could not see. Mode
`off` or an account no longer included: `fleet_disabled`. Node no longer
eligible, or no longer serving the tier or regions: `node_drained`. A
reclaimed address: `idle`. These three are priority 0. Removals are
set-based (one statement per batch: rows locked in ID order, generation
+ 1, a `revoke_requested` event and a remove change row each). Live rows on
a node without a sync row are revoked by the reconciler and logged; the
mailbox reconciliation only leaves them out and counts them
(`routevpn_vpn_fleet_mailbox_live_total`).

**Renewal.** A renewal bumps the generation, sets `not_after` to the new
`ends_at`, writes a `renewed` peer event (detail `not_after <time>`) and a
priority-0 upsert change row. The Agent must update the expiry without
recreating the engine peer (Agent requirement A2): on 3x-ui every peer
change resets the inbound's sessions. Extend and Fulfil queue the job in
their own transaction; the 15-minute sweep is the safety net and
`RouteVPNFleetRenewalLate` pages when an installation expires within the
hour while its subscription runs on.

**Locks** (no deadlock with Decommission, Connect, LeaveSync or one
another; `TestFleetDecommissionRace`):

- the order, for every path: user → subscription → device → device key →
  `vpn_node_sync` (KEY SHARE) → the node's creation lock (advisory) → fleet
  pool → peer rows (decision 49);
- creating on a node: the node's sync row `FOR KEY SHARE`
  (`LockNodeSyncShared`) and its creation lock, then the devices with
  their account, subscription and key `FOR SHARE … SKIP LOCKED` (a device
  a connect or an entitlement change holds waits for the next run), then
  `INSERT … ON CONFLICT DO NOTHING`; nothing waits for an existing peer
  row. Holding the entitlement rows `FOR SHARE` makes a suspension, a
  device revocation or a key rotation wait for an open creator, so the
  revocation job it queues sees the creator's rows;
- the device job: first, without locks, which eligible nodes (past their
  sync hold, with a first snapshot) miss an installation of its devices;
  then, only for those nodes and in node ID order, one bounded transaction
  per node: the users, their active subscriptions, the devices and their
  active keys `FOR SHARE` (waiting, ID order within each table), the
  node's sync row and creation lock, the candidates read again, then the
  inserts. A job with nothing missing takes no creation lock; a node that
  fails does not undo the others, and the job retries;
- Connect: the device `FOR UPDATE`, its installation, the fleet pool row
  (`FOR NO KEY UPDATE`) and address row, then one node's sync row;
- Decommission: the node's sync row `FOR UPDATE` **first** (it waits for
  every creator holding it, and later creators find no sync row), then the
  node's peers, then the node row;
- renewals and removals lock peer rows in ID order and read the sync row
  without a lock, as every change-row writer.

### Connect (fleet branch)

With the mode including the account, `POST /api/v1/vpn/connect` first
looks for usable fleet nodes: fleet-eligible, `admin_state = enabled`,
healthy, first snapshot stored, serving the plan's tier and allowed
regions, and in the requested region if one is given. If there are any it
answers with the device's installation there (active first, then the most
recently used; its idle clock is touched), or, when it has none, allocates
the device's fleet address if needed (within the account's cap, below) and
creates one installation on the node ranked first by rendezvous hashing (SHA-256 of device and node ID:
stable per device, spread over the nodes), then queues the device job that
installs the rest. The device's session peer is left alone (the idle sweep
removes it): no 3x-ui session reset. Without a usable fleet node, with
the fleet address pool exhausted (`routevpn_vpn_fleet_address_exhausted_total`)
or with the account at its address cap
(`routevpn_vpn_fleet_address_limited_total`), the connect takes the
session path as before. A connect is the only place that allocates a
fleet address or ends a reclaim mark (decision 53).

**Auto in geo mode** (decision 56). With `SCHEDULER_AUTO_MODE=geo`, a
connect without a region and with a known client location (its own, or
the device's last known one) asks
`scheduler.PlaceFleet` for the order of the usable nodes
([scheduler.md](scheduler.md#fleet-installations-on-auto-adr-0048-decision-56)):
the node used last unless the device is moved (distance, limits, probe),
else the least loaded node of the near band. It answers with the
device's active installation on the first node of that order that has
one, else a provisioning one in the same order; it creates a row only
when the device has none on a usable node (first use), on the first node
of the order, and queues the device job. It reads the installations
without a lock and locks and re-checks only the row it returns, so a
connect never holds two peer rows (decision 42). `scope=fleet` is placed
the same way. With an unknown location, a region, in `legacy` or
`shadow`, or when every node is over a limit, it answers as above: the
installation used last, read again under its lock (so a row being
revoked is waited for and skipped). A row of the device's previous key,
left until a key rotation's revocation job runs, never answers, also
when the new key's insert on that node conflicts with it.

**Address cap** (security review S3). An account holds at most
`VPN_FLEET_ADDRESSES_PER_USER` live fleet addresses per family (0, the
default: its plan's device limit), counted under the fleet pool lock
(`ipam.AllocateFleetCapped`, `ErrFleetAddressLimit`), so concurrent
connects cannot pass it together. Addresses of revoked devices count
until released. A device that holds an address keeps it at the cap. An
address in quarantine goes back to a device of the account that released
it (the lowest such address first), never to another account's device. The response has the same
shape: the installation's peer (`scope` is not shown).

The optional request field `scope` (step 3E) selects the kind explicitly:
absent is the behaviour above; `session` never uses the fleet (the session
path as before Phase 3); `fleet` never takes the session path and answers
`503 no_server_available` (`vpn.ErrNoServer`) when the fleet cannot serve
the request: no usable fleet node (in the region), the address pool
exhausted, the account at its address cap, the mode off or excluding the
account (all alike, so the answer
does not tell which). An unknown scope is `422`.

### Fleet profile

`vpn.Service.Profile` returns, for a
device of the caller: its IPv4 fleet address (IPv6 only once enabled,
decision 33: never in 3D), DNS, MTU, keepalive, the tunnel routes
(`allowed_ips`, as in a session configuration), `expires_at` (the active
subscription's `ends_at`, decisions 9 and 37), and for each usable fleet
node on which the device's current key has an **active** installation:
region, country, city, endpoint (`public_host:vpn_port`), server public key
(base64) and the engine's AWG parameters, sorted by region, country, city
and endpoint. It carries no node ID and no private key. `ETag` is the
quoted hex SHA-256 of the canonical JSON: equal content, equal tag. A
profile request only reads: it takes no lock, writes nothing and queues
nothing (decision 53, security review S3). Another user's device:
`ErrDeviceNotFound`; mode off or excluding the account, an inactive
account, device or key, no active subscription, the data limit reached,
no live fleet address yet, or an address marked for reclaim:
`ErrProfileUnavailable`. The app then calls `POST /vpn/connect`, which
allocates the address (or ends the mark) and installs the device.
`expires_at` is part of the tagged content, so a renewal changes the tag.

**`GET /api/v1/devices/{deviceID}/network`** (step 3E) serves it through
`vpn.Service.RequestProfile`:

- **Owner only.** The device must belong to the caller, as for
  `GET /devices/{id}/config`; no permission lets staff read another
  account's profile. `ErrDeviceNotFound` and `ErrProfileUnavailable` both
  answer `404 not_found` with the same body, so the answer never tells
  whether the device exists, why it has no profile, or anything about the
  pool; the app falls back to `POST /vpn/connect`.
- **Rate limits** before anything else (also for `304` and `404`):
  `vpn.profile.device` 120 per hour per account and device, and
  `vpn.profile.user` 600 per hour per account (bounds made-up device IDs).
  (The allocate limits of step 3E went with the allocation, decision 53.)
  Both fail closed (`503 service_unavailable` when Valkey cannot
  decide). Nginx's per-IP `/api/` limit applies in front.
- **ETag and caching.** The response carries `ETag`; `If-None-Match` is
  compared weakly (`httpx.ETagMatches`: a `W/` tag an intermediary added
  still matches, `*` matches any profile, lists are accepted) and a match
  is `304` with the `ETag` and no body. 200 and 304 are
  `Cache-Control: private, no-store` with `Vary: Authorization`: the
  profile lists server endpoints and keys, so no HTTP cache (shared or
  private) keeps it; the app stores it itself and sends `If-None-Match`
  explicitly (decision 35). Nginx does not cache (`configs/nginx` has no
  `proxy_cache`) and passes the headers through.
- **Cost.** A request reads a constant number of rows, whatever the node
  count: the eligibility checks, the address, the usable nodes
  (`FleetEligibleNodes` and one filter query), and one query for the
  active installations joined with their engines (no read per node),
  about eight statements and two Valkey calls. A `304` costs the same as a
  `200`: the profile is rebuilt to compute its tag (no tag cache, so a
  stale tag can never be answered `304`); only the transfer is saved.
- **Logging.** Nothing of the profile (address, endpoints, keys) is
  logged; errors carry no profile data.
- **View.** The JSON names the fleet nodes `servers` (as the client API
  does elsewhere); no node ID, no private key, no user ID.
- **Metric** `routevpn_vpn_fleet_profile_requests_total{outcome}`
  (pre-initialised; no device or user label): `ok`, `not_modified`,
  `not_found` (no such device of the caller), `unavailable` (no profile
  now, including no fleet address yet), `rate_limited`, `error`.

`GET /vpn/connections` and `GET /devices/{id}/config` follow decision 36
since step 3C/3D: session rows as before plus, per device, only its most
recently used fleet installation (`provisioning.ListConnections`,
`activeConnectionOf`); the configuration file of a fleet installation names
that one node.

`GET /api/v1/app/config` (public, no account) has `features.local_switching`:
`true` only with `VPN_FLEET_MODE=all`. With `staff` it is `false` for
everyone, staff included, because the answer is the same for every
caller; a staff app learns it from a `200` profile.

### Server list (ADR-0048 Phase 4)

`GET /api/v1/vpn/servers` (`vpn.Service.Servers`) is where the app builds
its region list. The scheduler never offers a fleet node (decision 39), so
before Phase 4 a region served only by fleet nodes was missing. The list
now also has the regions of the fleet nodes that a fleet connect could
use for the caller:

- **Same rule as connect and profile.** The fleet regions are added only
  when `VPN_FLEET_MODE` includes the account (`FleetIncludes`: `all`, or
  `staff` and the account holds a role with a permission) and the account
  has an active subscription. The nodes are those of
  `provisioning.FleetUsableNodes` on the plan's tier: fleet-eligible
  (opted in, capable, in revision sync), `enabled`, `healthy`, past
  `FleetSyncHold` and with a first snapshot. An account that the fleet
  does not serve never sees a region that only the fleet serves. Without
  a subscription no fleet region is listed, because a fleet node is chosen
  by the plan's tier. Session regions are still listed for such an
  account, with `allowed: false`, as before.
- **Merged per region.** A region served by session and fleet nodes is one
  entry, and its cities are the union of both, without duplicates. Entries
  stay sorted by region code and cities by name. `country_code` comes from
  the session nodes when the region has any, otherwise from the first
  usable fleet node by ID.
- **`allowed`** works as for session regions. Plan regions are not used to
  filter fleet nodes here (the list is called with no region restriction).
  A fleet region outside the plan's regions is listed with
  `allowed: false`, in the same way as a session region.
- **`load`** counts session nodes only. Fleet installations never make a
  node look full (decision 31), so a fleet node adds no use and no
  capacity. A region served only by fleet nodes is therefore `low`.
- **Cost.** Mode `off` and accounts without a subscription cost nothing
  extra. Otherwise there are two extra statements, plus one for `staff`
  (the role check). They are `FleetEligibleNodes` (one query over the
  nodes) and one filter query using `vpn_nodes_pkey` and
  `vpn_node_sync_pkey` lookups over `id = ANY(...)`. Both are bounded by
  the node count, and neither runs a query per node. The response shape
  is unchanged.

### Fleet administration (step 3E)

- `GET /admin/nodes` and `GET /admin/nodes/{nodeID}` (`nodes:read`) add a
  `fleet` object while the mode is on, or while the node still holds live
  fleet installations: `eligible`, `reason` (the first failed condition of
  `FleetNodeState.Ineligible`, `null` when eligible), `installations`
  (active), `provisioning`, `revoking` and `failed` (live installations
  whose latest apply the Agent reported as failed). The counts come from
  one grouped query over `vpn_peers_node_live_idx`
  (`provisioning.FleetNodeInstallations`). Write answers (create, update,
  state changes) do not include it.
- `GET /admin/peers` (`peers:read`) accepts `scope=session|fleet`, and
  every item has `scope`.
- `GET /admin/vpn/fleet` (`nodes:read`, like the VPN settings) returns the
  mode, each fleet pool (family, CIDR, capacity, live, quarantined; IPv6
  only when its range is stored), the eligible nodes, the installations by
  status, `missing`, `coverage_gap`, `coverage_measured_at`,
  `renewal_late` and `key_shared_devices`. The coverage counts are not
  computed on request (decision 50, security review B2): they come from
  the worker's last [fleet health](#fleet-health) snapshot
  (`vpn_fleet_health`, one primary-key read) and are `null` before the
  first run, when the snapshot was measured under another mode, or when
  it is older than `vpn.FleetHealthStale` (10 minutes);
  `coverage_measured_at` is the snapshot's time (null without one). With
  the mode off they are 0.
- `PUT /admin/nodes/{nodeID}/fleet` (`nodes:write`): the operator opt-in
  ([Fleet nodes](#fleet-nodes)).

### Fleet health

The worker's `vpn_fleet_health` task (every minute, timeout 2 minutes;
`provisioning.ReadFleetHealth`, then `StoreFleetHealth`) sets the fleet
gauges (addresses, installations by status, `coverage_gap`, the `create`
backlog, `renewal_late`) and stores the counts in `vpn_fleet_health`
(migration 00065) for the API. It never runs inside the reconciler. The
coverage statement is linear in devices, nodes and installations: the
eligible devices are counted per (tier, allowed regions) class and only
the classes are joined with the nodes; each eligible device's
installations are read once, by one probe of `vpn_peers_device_key_idx`
per device key (`LATERAL … OFFSET 0`), and counted per (node, class);
only those counts are matched with the nodes that serve the class, so no
step joins devices with nodes. `TestFleetCoverageIsLinear` (mixed tiers
and regions) and `TestFleetCoverageIsLinearUniform` (one tier, every
region) check the result against the pairwise count, with statistics
taken as the table owner, that no plan node handles more rows than
devices plus installations plus 4 × nodes, and that `vpn_peers` is probed
at most once per eligible device.

### Fleet address reclaim

A device's fleet address is reclaimed after 30 days without a handshake on
any node (from its allocation if it never had one; decision 30), by the
hourly task, in steps, each its own short transaction per device:

1. **mark**: `device_addresses.reclaim_requested_at` is set (migration
   00061) and the device's live installations are revoked (`idle`,
   priority 0) in the same transaction; the reconciler installs nothing
   for a marked device, so nothing is created again in between;
2. **release**, on a later run: a device used again (a handshake) is
   unmarked and installed again; otherwise, once none of its installations
   is live (revoking included), the address goes into the 24 h quarantine.
   A fleet connect before that unmarks it too (a profile request no
   longer does, decision 53);
3. **revoked devices**: the address of a revoked device is released once
   its installations are gone.

### Key-sharing detection

Decision 38: a device key with handshakes on two or more nodes within one
3-minute window, in two windows in a row, counts as shared
(`vpn_key_share_suspects`, `routevpn_vpn_fleet_key_shared_devices`, alert
`RouteVPNFleetKeyShared`). Detection only: nothing is blocked. The
handshake times are the Agents' (`vpn_sessions.last_handshake_at`, the
newest of each open session). A switch from one node to another shows
both nodes in at most one window; a device switching back and forth within
about six minutes can still count. Rows not seen for a day are deleted.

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
| `routevpn_vpn_agent_commands_total` | `kind`, `outcome` (`ok`, `rejected`, `failed`, `offline`, `timeout`, `expired` (the gateway expired it unsent because the node joined revision sync; retried at once), `error`) | Agent commands |
| `routevpn_vpn_peer_ready_seconds` (histogram) | `path` (`provision`, `reconcile`) | Seconds from a peer's `created_at` to its `activated_at` (database time), observed once per peer after the activating transaction commits ([connect latency baseline](../operations/monitoring.md#connect-latency-baseline)) |
| `routevpn_vpn_node_sync_nodes`, `routevpn_vpn_node_sync_oldest_pending_seconds`, `routevpn_vpn_node_sync_lag_seconds`, `routevpn_vpn_node_sync_revoke_unconfirmed_seconds` (gauges, worker) | none | Sync nodes; age of the oldest unsealed change; the largest age of a sealed change a connected sync node has not stored; the age of the oldest removal a connected sync node stored without confirming it ([monitoring.md](../operations/monitoring.md#revision-sync)) |
| `routevpn_vpn_node_sync_jobs_total` | `kind`, `outcome` (`present`, `written`, `fleet_refused`) | Provisioning jobs of sync nodes that used the change log instead of the mailbox; `fleet_refused`: a fleet installation's job on a node without a sync row, ended without a mailbox command |
| `routevpn_vpn_fleet_addresses`, `routevpn_vpn_fleet_address_capacity` (gauges, worker) | `family`; `state` (`live`, `quarantined`) | Fleet address use and the usable addresses (65,532 for IPv4) |
| `routevpn_vpn_fleet_installations` (gauge, worker) | `status` | Fleet installations by status |
| `routevpn_vpn_fleet_nodes` (gauge, worker) | `state` (`eligible`, `sync_hold`, `waiting_snapshot`, `throttled`) | Fleet nodes by reconciler state |
| `routevpn_vpn_fleet_coverage_gap` (gauge, worker) | none | Pairs of an eligible device and a healthy fleet node serving it without an active installation |
| `routevpn_vpn_fleet_reconcile_backlog` (gauge, worker) | `kind` (`create`, `revoke`, `renew`) | Installations still to write |
| `routevpn_vpn_fleet_reconcile_duration_seconds` (histogram, worker) | none | Duration of `vpn_fleet_reconcile` runs |
| `routevpn_vpn_fleet_reconcile_changes_total` (worker) | `action` (`created`, `renewed`, `revoked`) | Installations written by the reconciler |
| `routevpn_vpn_fleet_renewal_due`, `routevpn_vpn_fleet_renewal_late` (gauges, worker) | none | Live installations whose `not_after` differs from `ends_at`; those of them expiring within the hour while the subscription runs on |
| `routevpn_vpn_fleet_key_shared_devices` (gauge), `routevpn_vpn_fleet_key_shared_detections_total` (worker) | none | Devices counting as sharing their key; devices that started to |
| `routevpn_vpn_fleet_address_reclaims_total` (worker) | `step` (`marked`, `released`, `cancelled`, `revoked_device`) | Reclaim steps |
| `routevpn_vpn_fleet_mailbox_live_total` (worker) | none | Live installations a mailbox reconciliation found on a node without a sync row |
| `routevpn_vpn_fleet_address_exhausted_total` (API) | `family` | Fleet address allocations refused because the pool is full (the connect fell back to a session peer, or answered 503 for `scope=fleet`) |
| `routevpn_vpn_fleet_address_limited_total` (API) | none | Fleet address allocations refused because the account holds its cap (`VPN_FLEET_ADDRESSES_PER_USER` or the plan's device limit) |
| `routevpn_vpn_fleet_profile_requests_total` (API) | `outcome` | `GET /devices/{id}/network` requests: `ok`, `not_modified`, `not_found`, `unavailable`, `rate_limited`, `error` |
| `routevpn_nodegw_sync_cycles_total` (gateway) | `class` (`fleet`, `standard`) | Nodes that left revision sync, by whether they were opted into the fleet (no node ID) |
| `routevpn_periodic_last_success_timestamp_seconds`, `routevpn_periodic_overdue_after_seconds` (gauges, worker) | `task` | Last success of every periodic task (process start until the first); the age after which it counts as overdue |
| `routevpn_vpn_peer_ready_seconds{path="fleet"}` (gateway) | | Creation-to-activation of fleet installations, from the PeerApplyStatus results |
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
- `internal/provisioning/sync_test.go` covers revision sync against the
  database: the resume decision table, snapshot IDs, the digest (golden
  vector), join and leave (eligibility, ownership, decommissioned nodes,
  expired mailbox commands, revision 1), deltas (grouping, gaps, writers
  committing during the read), delta acks, snapshots (removes, probe
  peers, chunking, pending rows), resume, snapshot requests and their
  rate limits (including the build limit kept across a leave and a new
  join, and the debounced reconciliation of a leave), enforcement removes, the job fallback during a join (a
  writer that commits after the first snapshot), reconciliations of sync
  nodes, probe peers in the log, and the sealer task and its gauges.
  `applystatus_test.go` covers engine results: activation, revocation
  with its session closed, failures (one event per peer and generation,
  under 100 alternating results; a repeated identical failure leaves the
  row's `xmin` unchanged), stale, future and foreign results, another
  node's results, another gateway's stream, a node without a sync row,
  the unconfirmed- and pending-removal gauges (the latter offline and
  after the change row is pruned), the mailbox pending-removal gauge (a
  node without a sync row, and a node after its leave), and a failed
  remove of a revoked peer (`remove_failed`).
- `internal/app/nodegw/sync_test.go` runs the gateway over real gRPC with
  mutual TLS against an in-process fake Agent that follows the contract:
  join, snapshot, deltas, results, digest match, a delta answered
  `INTERNAL` and resent, mailbox commands expired; `REMOVE_ONLY` during a
  snapshot; a takeover by a second gateway that resumes the same snapshot
  ID without resending stored chunks; digest mismatch, Agent requests and
  their rate limit, a new `store_id`, a cursor above the desired revision
  and a foreign `node_id` (a violation, no snapshot); an ineligible node
  staying on the mailbox (its `RevokePeer` commands are not held back) and
  a silent Agent leaving revision sync; `NODE_SYNC_ENABLED` off (no join,
  a sync node leaves, results dropped); the snapshot build limit against
  an Agent that keeps changing its `store_id`; the empty contact `DELTA`;
  `SNAPSHOT_END` answered `UNAVAILABLE`; results that fail to record
  ending the stream and arriving again; the per-node event limits (a full
  65 536-peer resend passes, a flood is cut, a reconnect does not refill);
  an Agent that answers every delta at the Core's cursor
  (`FAILED_PRECONDITION` or `OK` without progress: at most two `PeerSync`
  in 3 s, against hundreds before); membership reads and leaves that
  fail ending the stream `UNAVAILABLE`; alternating streams with and
  without `sync_status` (one snapshot build in two leave/join cycles,
  debounced reconciliations); and `REMOVE_ONLY` while a snapshot waits
  for its build limit; lying snapshot chunk answers (`OK` without the chunk
  counted: at most a handful of `PeerSync` in 3 s against over a thousand
  before; `FAILED_PRECONDITION` to every chunk: a doubling backoff); and
  an enforcement removal sent during a contract violation's minute of
  backoff without ending it; an `OK` to every `SNAPSHOT_END` at another
  cursor (one transfer in 15 s, against a new one about every second
  before); a dropped staging (fewer chunks after `FAILED_PRECONDITION`,
  not a violation); and the sync counters starting every fixed label at 0.
  The real Agent is exercised only by the `agent-e2e` workflow.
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
- Fleet installations in existing paths (ADR-0048 Phase 3C):
  - `internal/provisioning/fleet_scope_test.go`: the scope-aware lookups
    and the connection list (one installation per device, the most
    recently used by handshake, then idle clock); the idle sweep and
    `LockIdleClocks` skipping installations; revocation writing the change
    row and no job (also through the outbox fan-out); per-peer jobs of
    installations (job fallback on a sync node, `fleet_refused` and no
    mailbox command elsewhere); `LeaveSync` revoking a node's
    installations set-based and the mailbox reconciliation confirming
    them; `LockNodeSyncShared` against the sealer and `LeaveSync`;
    `not_after` in deltas and snapshots, the fingerprint and the unchanged
    digest; the size of a full fleet snapshot chunk; `node_drained` and
    `fleet_disabled` at priority 0; every fleet node eligibility rule and
    the hysteresis; the probe peer of a fleet node.
  - `internal/scheduler/fleet_test.go`: session-only capacity counts,
    fleet nodes not eligible, and the plan of the counts
    (`vpn_peers_session_live_idx`).
  - `internal/vpn/fleet_test.go`: Connect, Disconnect, DeviceConfig and
    the connection list with installations.
  - `internal/nodes/fleet_test.go`: the heartbeat's capability period and
    the probe target of a fleet node; `internal/nodeprobe/fleet_test.go`:
    the fleet probe address and the IPv6 check.
  - `internal/app/nodegw/sync_ahead_test.go`: `REMOVE_ONLY` ahead of a
    backlog of more than one delta.
  - `migrations/fleet_scope_test.go`: 00057 and 00058, up and down.
- The fleet reconciler (step 3D):
  - `internal/provisioning/fleet_test.go`: creation and the first-snapshot
    gate, the modes, every removal reason with its priority, the
    4,096 throttle, renewal (sweep and device job), the device job,
    address reclaim, key sharing, a repeated `REMOVE` ok (no event, no
    failure), the idle sweep's plan (`vpn_peers_session_active_last_used_idx`),
    pre-initialised metrics, and a throughput run (2,000 devices on 3
    nodes, timings logged).
  - `internal/vpn/fleetconnect_test.go`: the Connect fleet branch and its
    fallbacks, the profile and its ETag, and a race of the reconciler,
    device jobs and connects against Decommission (no deadlock, nothing
    live left on the node); `rendezvous_test.go`: the node order;
    `fleetauto_test.go`: Auto in geo mode (decision 56).
  - `internal/ipam/fleet_test.go`: the reclaim mark, a node pool refused
    while fleet rows live; `internal/engines/fleet_impact_test.go`: a
    device's installations count once; `internal/subscriptions/fleet_renewal_test.go`:
    Extend and Fulfil queue the renewal; `migrations/fleet_reconcile_test.go`:
    00059–00061, up and down.
- The fixes of the Phase 3 security review:
  - `internal/provisioning/fleet_review_test.go`:
    `TestFleetRevocationCatchesConcurrentCreators` (B1: a suspension while
    a device job is open waits for it and its revocation removes the new
    row; a data limit reached while a creator is open is caught by the
    10 s follow-up; a row created after `RequestedAt` is revoked; a key
    target queues the follow-up for its device), `TestBoundFleetTx` (the
    creator timeouts, enforced by PostgreSQL),
    `TestFleetPendingLimitUnderConcurrency` (L4: four concurrent device
    jobs never pass the limit), `TestFleetSyncHold` (S2),
    `TestFleetNodeOptOut` (S1: an opted-out node is revoked
    `node_drained`, throttled) and `TestFleetCoverageIsLinear` (B2: the
    linear coverage equals the pairwise count, and the plan handles no
    more rows than devices plus installations).
  - `internal/vpn/fleetapi_test.go`: `TestProfileNeverAllocates`,
    `TestFleetConnectAddressCap` (S3), `TestAdminFleetSnapshot` (B2);
    `internal/ipam/fleet_test.go`: `TestFleetAddressCap` (with concurrent
    allocations), `TestFleetQuarantineSameAccount` (S3);
    `internal/nodes/fleet_test.go`: `TestSetFleetEnabled`;
    `internal/app/api/node_fleet_integration_test.go`:
    `TestAdminNodeFleetHTTP` (401, 403 for a customer, support and an
    admin without 2FA, 422, 404, 409, audit);
    `internal/platform/periodic`: `TestLastSuccessGauges`;
    `migrations/fleet_review_test.go`: 00062–00065, and
    `TestFleetMigrationDown` for the refusing Downs of 00050, 00061 and
    00062.
