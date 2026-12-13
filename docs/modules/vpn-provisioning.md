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
connect returns the same peer (`200`) and records the use (`last_used_at`).
Disconnecting checks that the device is the caller's and changes nothing
else; the response is `204` whether or not the device has a peer.

Peers that are not used are removed by the idle sweep (below), with reason
`idle`. Revoking the device, and every loss of entitlement, still removes
its peer at once.

### Idle sweep (`vpn_idle_peer_sweep`)

Every 5 minutes the worker revokes, with reason `idle`, the `active` peers
with neither a connect (`last_used_at`) nor a reported handshake
(`vpn_sessions.last_handshake_at`) for `VPN_PEER_IDLE_TTL` (default 24 h,
1 h to 90 days). Each transaction takes at most 500 peers, locked with
`SKIP LOCKED`: a connect that holds a peer keeps it, and a connect that
comes after the sweep's lock finds the peer `revoking` and places a new
one. The removals are queued together, so the Agent applies them in one
3x-ui change.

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
| `vpn_idle_peer_sweep` | 5 min | Revokes peers unused for `VPN_PEER_IDLE_TTL` (see [Idle sweep](#idle-sweep-vpn_idle_peer_sweep)). |
| `vpn_session_sweep` | 1 min | [sessions.md](sessions.md) |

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
