# Agent Protocol (Core ↔ RouteVPN Agent)

- **Status:** v1 is implemented on the Core side:
  - Phase 4: `RegisterNode`, `RenewCertificate` and `Heartbeat`.
  - Phase 5: the `Connect` stream with `EnsurePeer`, `RevokePeer`,
    `Reconcile`, events, and the heartbeat's `EngineInfo`. These were
    additive changes; `buf breaking` checks them against `main`.
  - Phase 8: several engines per node and IPv6 tunnel subnets
    (`HeartbeatRequest.engines = 7`, `EngineInfo.engine_id = 6`,
    `EngineInfo.ipv6_subnet = 7`, `Peer.engine_id = 5`), with the
    capability `engines.v1`. Also additive
    ([ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md)).
  - Core-managed engine settings and server keys
    ([ADR-0035](../architecture/architecture-decisions/0035-core-managed-engine-settings.md)):
    `HeartbeatRequest.sealing_public_key = 8`, the commands
    `ensure_engine = 13` and `export_engine_key = 14` and their results,
    with the capability `engine_settings.v1`. Additive.
  - Revision sync messages
    ([ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md),
    capability `peersync.v1`): served by the gateway since ADR-0048
    Phase 2B, for Agents with the `awg` engine backend. See
    [Revision sync](#revision-sync-peersyncv1). Additive.
- **Contract (canonical):** [`api/proto/routevpn/agent/v1/agent.proto`](../../api/proto/routevpn/agent/v1/agent.proto),
  linted with `buf` (`STANDARD` rules). Generated Go code is committed under
  `api/gen/go/routevpn/agent/v1` (package `agentv1`) and checked for drift in
  CI (`make proto-check`). This document explains the semantics.
- **Server:** the node gateway process (`cmd/nodegw`, [ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md)).
  Tooling: [ADR-0018](../architecture/architecture-decisions/0018-agent-protocol-tooling.md).

## Transport and security

- gRPC over HTTP/2 with **TLS 1.3 only** (TLS 1.2 handshakes fail). The
  Agent trusts only the RouteVPN root CA (pinned bundle), never the system
  roots, and checks the gateway's name or IP against its certificate.
- The gateway requests a client certificate and verifies it against the
  RouteVPN root when one is presented. **`RegisterNode` is the only method
  that may be called without one**; every other method needs a certificate
  issued to the calling node, checked against the database on every call
  (unknown, revoked, expired or mis-bound certificates → `UNAUTHENTICATED`).
  A node can never act as another node.
- Message size limit 4 MiB in both directions, at most 64 concurrent
  streams per connection, handshake timeout 10 s, server-side deadline 10 s
  per unary call (the `Connect` stream has no deadline; only its
  authentication is bounded). Keepalive: the server pings every 30 s; client pings more often
  than every 10 s are refused. Connections are closed after one hour (with
  30 s grace) so Agents spread across gateway replicas; Agents reconnect.
- `Connect` is authenticated like the unary calls, once when the stream
  opens. The gateway re-checks the certificate every 20 s and closes the
  stream if it was revoked. Any other streaming method is `UNIMPLEMENTED`.
- Enrolment, certificates and keys: [node-registration.md](node-registration.md),
  [certificate-management.md](../security/certificate-management.md).

## Connection model

Nodes may be behind NAT and must not expose a management port, so the
**Agent dials out** to the gateway (default port 9443, a separate service,
not routed through Nginx):

1. `RegisterNode` once, with an enrolment token, over TLS without a client
   certificate.
2. `Heartbeat` every `heartbeat_interval` (15 s) with mutual TLS.
3. `RenewCertificate` after `renew_after` (two thirds of the lifetime), with
   a new key pair.
4. On errors the Agent retries with exponential backoff (1 s → 60 s, with
   jitter).

5. `Connect` once enrolled, kept open and reopened with the same backoff.
   - **Commands.** The Core sends `ConnectResponse` messages, each one
     command with a `command_id` and a `deadline`
     ([command-reference.md](command-reference.md)). The Agent answers
     every command with exactly one `CommandResult` carrying the same
     `command_id`. It applies commands in the order received.
   - **Events.** The Agent sends `Event`s on the same stream: handshakes,
     engine restarts, drift, and usage ([PeerUsage](#peerusage)).
   - **Where a peer connects from** (`PeerHandshake.endpoint_ip`,
     [ADR-0058](../architecture/architecture-decisions/0058-vpn-connection-origin.md)).
     The address of the peer's endpoint as the engine shows it, in text form:
     IPv4 or IPv6, no port, no brackets, no zone. Empty when the engine does
     not report one (3x-ui) or the peer has none. It is personal data: the
     Agent neither logs it nor writes it to disk. The field is optional and
     needs no capability. The Core drops a value that is malformed, zoned,
     unspecified, loopback, multicast or link-local, without an error; the
     handshake still counts.
   - **One stream per node.** A new stream from the same node replaces the
     old one, on any gateway; the old one ends with `ABORTED`. On gateway
     shutdown, streams end with `UNAVAILABLE`.
   - **Reconcile on open.** Every stream open queues a reconciliation of
     the node (`agent_connected`, debounced to 10 s). For a node that syncs
     by revision ([below](#revision-sync-peersyncv1)) that job sends
     nothing: the gateway resumes from the cursor in the Agent's first
     `Event.sync_status` instead, and `EngineRestarted` and `PeerDrift`
     queue no reconciliation (the Agent restores its engine from its
     store and reconciles the engine against its complete store itself,
     every 15 minutes and on local drift; the desired-set digest covers
     the store, not the engine).
   - **Probe peers.** A `Reconcile`'s desired set also holds the node's
     connection-probe peer (generation 1, ADR-0039), which the Agent treats
     like any other peer. The gateway drops handshakes and usage samples
     that name a probe peer: they open no session and count no usage, and
     are not reported as foreign peers. No message changed.

Commands in flight during a disconnect expire after their 20 s deadline and
are retried by the Core's durable jobs; they are idempotent. How commands
travel between workers and gateways:
[ADR-0019](../architecture/architecture-decisions/0019-agent-command-mailbox.md).

### Engine info (`HeartbeatRequest.engine`)

An Agent that serves peers sends `EngineInfo` in its heartbeats and
advertises the capability `peers.v1`.

| Field | Rule |
|---|---|
| `kind` | `amneziawg` |
| `server_public_key` | 32 bytes |
| `engine_id` | Empty, or 1–32 characters of `a-z`, `0-9`, `_` and `-`, starting with a letter or digit. Empty means `default`. Any other value needs `engines.v1`. Peers name it in `Peer.engine_id`. |
| `listen_port` | 1–65535. For the `default` engine, the port clients connect to is the node's `vpn_port`, set by the operator (it may be NAT-mapped). For any other engine, clients connect to `listen_port`. |
| `ipv4_subnet` | The engine's IPv4 tunnel subnet in CIDR form (no host bits). Required. The engine gets peers only while its Core IPv4 pool equals it. |
| `ipv6_subnet` | Empty when the engine has no IPv6. Otherwise an IPv6 network in CIDR form, `/64` to `/120`, no host bits. IPv6 is an addition to IPv4, never instead of it (3x-ui has no IPv6-only inbound). Peers get an IPv6 address only while the Core's IPv6 pool for the engine equals it; an IPv6 pool the engine does not report takes the engine out of scheduling ([scheduler.md](../modules/scheduler.md)). |
| `params` | AmneziaWG client parameters by configuration-file key: `Jc`, `Jmin`, `Jmax`, `S1`, `S2` (required), `S3`, `S4`, `H1`–`H4`, `I1`–`I5` (optional), and the optional AmneziaWG 3.1 fields `HeaderProtectionKey`, `ContentPaddingAddition`, `RekeyAfterTime`, `RekeyTimeout`, `RejectAfterTime`, `KeepaliveTimeout`, `MaxHandshakeAttempts`, `RandomTrailers` and `DisableCookies` (`on` or `off`). The rules are in [ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#parameter-rules-as-enforced-by-3x-ui-v3100-and-by-the-core) and its [3.1 amendment](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#amendment-amneziawg-31-fields-2026-12-12); any other key is rejected. |

- **An invalid `EngineInfo` rejects the whole heartbeat** with
  `INVALID_ARGUMENT`, and the stored engine info is kept. Missed
  heartbeats then make the node unhealthy, which takes it out of
  scheduling.
- **A heartbeat without `engine`** (and without `engines`) keeps the last
  reported engines.

### Several engines (`HeartbeatRequest.engines`, Phase 8)

An Agent that manages several engines (for example two 3x-ui inbounds
with different ports or obfuscation) advertises `engines.v1` and sends
all of them in `engines`. When `engines` is non-empty it replaces
`engine`.
- **Set rules.** At most 16 engines. Engine IDs and listen ports are
  unique, and subnets of the same family do not overlap: 3x-ui enforces
  address uniqueness across a whole instance. A set that breaks a rule is
  refused as a whole with `INVALID_ARGUMENT`; the stored engines are kept.
- **Capability.** `engines`, or an `engine` with an ID other than
  `default`, without `engines.v1` is refused with `INVALID_ARGUMENT`. The
  Core places peers on engines other than `default` only while the Agent
  advertises `engines.v1`: an older Agent would ignore `Peer.engine_id` and put every
  peer on its one inbound. For the same reason, a `Reconcile` to an Agent
  without `engines.v1` (for example after a downgrade) contains only the
  `default` engine's peers, so the Agent removes the others; their devices
  are placed again on their next connect.
- **Withdrawal.** An engine missing from a heartbeat's set is withdrawn:
  it gets no new peers. It is kept while peers or pools refer to it, and
  deleted otherwise. Reporting it again restores it.
- **Peers.** Each `Peer` carries `engine_id`, empty for `default`.
  `allowed_ips` holds one IPv4 `/32`, then one IPv6 `/128` on a
  dual-stack engine, inside that engine's subnets. The Agent applies them
  exactly and in this order ([command-reference.md](command-reference.md)).

### Core-managed engines (`engine_settings.v1`, ADR-0035)

An Agent that advertises `engine_settings.v1` lets the Core decide each
engine's AmneziaWG parameters and server key
([engine-settings.md](../modules/engine-settings.md)).

- **Sealing key.** The Agent sends its X25519 sealing public key (32 bytes)
  in every heartbeat (`sealing_public_key`). A heartbeat with the
  capability and without a valid key is refused with `INVALID_ARGUMENT`.
  The Agent generates the key once and keeps the private half on the node.
- **Keys are HPKE-sealed both ways.** No server private key is ever in
  clear in a command or a result.
  - The suite is RFC 9180 DHKEM(X25519, HKDF-SHA256), HKDF-SHA256,
    AES-256-GCM, single-shot, with an empty AAD.
  - `info` is `routevpn engine key v1 ` + `core-to-agent` or
    `agent-to-core` + `\x00` + node ID (UUID, lower case) + `\x00` +
    engine ID.
  - The payload is the raw 32-byte X25519 private key. The ciphertext is
    the encapsulated key (32 bytes) followed by the sealed key (48 bytes).
- **After `EnsureEngine`** the Agent reports, in `EngineInfo`, the applied
  public key and exactly the parameters it was given. The Core compares
  them with its own to decide whether the engine is in sync.

With 3x-ui, the Agent must read back each client's addresses per inbound
and compare them exactly. On add, one address outside the inbound's
subnets makes 3x-ui silently replace the whole list; on update it is
silently ignored. Also, every peer change on any inbound restarts Xray for
the whole instance within 30 s, which closes in-flight relayed TCP
connections on all inbounds (ADR-0025).

### PeerUsage

Added in Phase 6. It is an additive field (`Event.peer_usage = 4`), so
older Agents that never send it remain compatible.

The Agent reports each peer's **cumulative** traffic counters, at most
1 000 samples per message. Each `PeerUsageSample` has:

| Field | Meaning |
|---|---|
| `peer_id` | The peer, which must be on the reporting node; others are ignored |
| `rx_bytes`, `tx_bytes` | Bytes from and to the client since the epoch began, at most 2⁶²−1 |
| `epoch` | Increases whenever the counters restart from zero (peer re-created, engine counters lost) |
| `sequence` | Increases with every sample of the peer within an epoch |
| `observed_at` | When the Agent read the counters |

Use the engine's **persistent** per-peer totals (with 3x-ui, the client
traffic totals), not live interface counters that reset on every peer
change.

The Core turns samples into deltas. Duplicates, stale epochs and replays
never count twice, and a counter that goes down within an epoch counts as
a reset ([ADR-0021](../architecture/architecture-decisions/0021-reset-safe-usage-accounting.md),
[usage.md](../modules/usage.md)). There is no reply; a rejected message is
logged and counted like any other.

**Recommended cadence:** every 60 s for peers whose counters changed.
Accounting and limit enforcement lag by that interval.

## Unary methods

| Method | Client certificate | Request | Response |
|---|---|---|---|
| `RegisterNode` | not required | `enrolment_token`, `csr_der` (PKCS#10, ECDSA P-256/P-384 or Ed25519), `agent_version`, `capabilities` | `node_id`, `certificate` (leaf DER, chain DER, `not_after`, `renew_after`), `heartbeat_interval` |
| `RenewCertificate` | required | `csr_der` for a **new** key pair | `certificate` |
| `Heartbeat` | required | `agent_version`, `engine_status` (`OK`, `DEGRADED`, `DOWN`), `engine_message` (≤ 200 characters, no secrets), `metrics` (CPU %, memory used/total, rx/tx bytes per second over all interfaces but loopback, active peers, uptime; optional `host`: load, swap, disk), `host_info` (optional, see below), `capabilities`, `engine` or `engines` (optional, see above), `previous_round_trip` (optional, see below) | `server_time`, `heartbeat_interval`, `admin_state`, `health`, `certificate_renew_after` |

The Core ignores everything in a CSR except its public key: subject, SANs
and extensions of the issued certificate are set by the Core.

Health semantics (unknown → healthy → unhealthy → recovery) are described in
[modules/nodes.md](../modules/nodes.md#states). The response tells the Agent
its administrative state, so a node in `maintenance` or `draining` knows it
(enforcement is on the Core side).

## Errors

| gRPC code | When | Agent should |
|---|---|---|
| `UNAUTHENTICATED` | Enrolment token unknown, used, revoked or expired; no client certificate; certificate unknown, revoked, expired or bound to another node | Stop; an operator must issue a new token (re-enrolment) |
| `INVALID_ARGUMENT` | Malformed CSR or unsupported key type; malformed version or capabilities; heartbeat without `metrics`, with `ENGINE_STATUS_UNSPECIFIED`, out-of-range values, or a too-long message; an invalid `engine` or `engines` set, or engines without `engines.v1` | Fix the request; do not retry unchanged |
| `ALREADY_EXISTS` | The CSR's key was already used for a certificate | Generate a new key pair |
| `FAILED_PRECONDITION` | Agent version below the minimum; renewal before half of the lifetime | Upgrade; renew later (after `renew_after`) |
| `RESOURCE_EXHAUSTED` | More than 10 `RegisterNode` calls per minute from one address | Back off |
| `UNAVAILABLE` | Rate limiter or issuing CA temporarily unusable; also TLS handshake failures seen by the client (wrong CA, TLS 1.2, a certificate from another CA) | Retry with backoff; check trust configuration |
| `DEADLINE_EXCEEDED` | The call took longer than 10 s | Retry |
| `INTERNAL` | Unexpected server error (details only in the gateway log) | Retry with backoff |

## Versioning

- The package is versioned (`routevpn.agent.v1`). Only additive changes are
  allowed within v1; field numbers are never reused.
- `RegisterNodeRequest` and `HeartbeatRequest` carry `agent_version` and
  `capabilities`. The gateway rejects Agents below `NODEGW_MIN_AGENT_VERSION`
  (semantic versions; a pre-release sorts before its release).
- **Peer commands need `peers.v1`.** The Core places peers only on nodes
  whose Agent advertises `peers.v1` (and reports `EngineInfo`). It sends
  peer commands only to those nodes' peers.
- **Engines other than `default` need `engines.v1`** (Phase 8, above).
- **Engine settings and keys need `engine_settings.v1`** (ADR-0035,
  above). The Core sends `EnsureEngine` and `ExportEngineKey` only to
  Agents that advertise it; other engines are `unmanaged` and keep the
  values they report.
- **Revision sync needs `peersync.v1`** (ADR-0048, below). Only Agents
  with `engine_backend` `awg` advertise it; 3x-ui nodes stay on the
  mailbox commands.

## Observability

- Gateway metrics:
  - `routevpn_nodegw_requests_total{method,code}`;
  - `routevpn_nodegw_request_duration_seconds{method}`;
  - `routevpn_nodegw_certificate_expiry_timestamp_seconds{certificate}`;
  - `routevpn_nodegw_streams` (open `Connect` streams on this gateway);
  - `routevpn_nodegw_stream_messages_total{type}` (`result`,
    `peer_handshakes`, `peer_usage`, `engine_restarted`, `peer_drift`,
    `sync_status`, `peer_apply`, `sync_request`, `unknown`);
  - revision sync: `routevpn_nodegw_sync_*` and
    `routevpn_vpn_peer_ready_seconds{path="sync"}`,
    `routevpn_vpn_peer_revoke_seconds{path="sync"}`
    ([monitoring.md](../operations/monitoring.md#revision-sync)).

  Node metrics are in [modules/nodes.md](../modules/nodes.md#audit-and-metrics);
  provisioning metrics in [modules/vpn-provisioning.md](../modules/vpn-provisioning.md#metrics).
- Every call is logged with method, status code, duration, remote address
  and node ID (successful heartbeats at debug level). Request bodies are
  never logged: they carry enrolment tokens and CSRs.
- Stream opens and closes are logged with the node ID. Commands are
  identified by `command_id` (`agent_commands.id`). The originating job's
  correlation ID is **not** sent to the Agent yet; the worker logs it with
  the job.

## Node latency

`HeartbeatRequest.previous_round_trip` (field 9) is how long the Agent's
previous `Heartbeat` call took, from sending the request to receiving the
response, as the Agent measured it. It is the node's round trip to the Core
with TLS and the Core's handling included, not a customer's latency to the
node. The Agent leaves it unset on its first heartbeat after starting and
after a failed call.

The Core rejects a heartbeat whose value is not a valid duration or lies
outside 0–60 s (`InvalidArgument`), stores it in
`vpn_node_heartbeats.round_trip_ms` rounded to whole milliseconds, and the
admin API returns it as `round_trip_ms` on `latest_heartbeat` and in the
heartbeat history (`null` when not reported). The dashboard shows it as
the node's latency.

No capability gates it: the Core sends nothing new and depends on nothing
new, so an Agent that never sets the field keeps working and its latency
shows as unknown. Agent side: `routevpn-agent` 0.1.3 and later measure
and send it.

## Host details

`NodeMetrics.host` (field 8, `HostMetrics`) carries the host's load
averages (1, 5 and 15 minutes), swap used/total and the root filesystem
used/total as df shows it (total = used + what unprivileged users may
still use). The Agent sends it only when it read all of them.
`HeartbeatRequest.host_info` (field 10, `HostInfo`) describes the host:
os-release `PRETTY_NAME`, kernel release, architecture (as `uname -m`),
CPU model and cores, the 3x-ui and Xray versions the panel reports, the
engine backend the Agent drives (`engine_backend`, field 8: `xui` for
3x-ui or `awg` for the direct AmneziaWG engines of ADR-0048) and, with
`awg`, the pinned amneziawg-go release (`awg_version`, field 9, e.g.
`3.1.20261116`). Both go with every heartbeat. Agents from before fields
8 and 9 leave them empty, and the Core shows them as unknown; it does not
reject an `engine_backend` it does not know (a newer Agent may report
another backend) but validates it like the other texts.

The Core rejects a heartbeat (`InvalidArgument`) whose load is negative,
NaN or above 10000, whose swap or disk used exceeds its total, whose disk
total is 0, whose core count is above 4096, or whose texts are longer
than 200 characters, not UTF-8 or contain control characters. Empty texts
and 0 cores mean unknown. It stores the metrics with the heartbeat
(`vpn_node_heartbeats`) and the facts on `vpn_node_status` (migrations
00040 and 00047), which every heartbeat overwrites. The admin API returns
them as `latest_heartbeat.host` and `system` on a node, and in the heartbeat history and
`GET /api/v1/admin/nodes/{nodeID}/metrics`.

`rx_bytes_per_sec`/`tx_bytes_per_sec` count every interface but loopback:
the AmneziaWG engine runs in userspace inside 3x-ui (no TUN device,
ADR-0006), so there is no separate VPN interface to count.

No capability gates them, as with latency: an Agent that never sets them
keeps working and its host details show as not reported. Agent side:
`routevpn-agent` 0.1.3 and later send them.

## Revision sync (`peersync.v1`)

- **Status:** served by the gateway (ADR-0048 Phase 2B, tasks 2.4 and
  2.8); the Agent's client is in the private `routevpn-agent` repository.
  See [Gateway behaviour](#gateway-behaviour) below and
  [vpn-provisioning.md](../modules/vpn-provisioning.md#revision-sync-adr-0048-phase-2b)
  for the Core's side. Design:
  [ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
  and the [plan](../roadmap/instant-connect-final-plan.md) (§6–§8).
- **Capability.** An Agent advertises `peersync.v1` only with
  `ENGINE_BACKEND=awg` (ADR-0048 decision 24), and the gateway also
  requires `host_info.engine_backend` `awg`. Without both nothing
  changes: the node keeps `EnsurePeer`, `RevokePeer` and `Reconcile`.
  The capability string versions the protocol; there is no version field.

| Field or message | Number | Direction | Meaning |
|---|---|---|---|
| `Event.sync_status` (`SyncStatus`) | 7 | Agent → Core | The cursor. Sent first after the stream opens, after each snapshot commit, and every 60 s. The gateway acts only on this. |
| `HeartbeatRequest.sync` (`SyncStatus`) | 11 | Agent → Core | The same message, for display and metrics only. |
| `SyncStatus` | 1–8 | | `durable_revision` 1, `snapshot_revision` 2, `failed_peers` 3, `pending_peers` 4, `node_id` 5, `store_id` 6 (UUID text), `desired_digest` 7 (32 bytes), `desired_count` 8 |
| `Peer.not_after` | 6 | Core → Agent | Local expiry in the Core's clock; only in `PeerSync`. The Core leaves it unset until Phase 3 (renewal upserts); the Agent enforces it only when set. |
| `ConnectResponse.peer_sync` (`PeerSync`) | 15 | Core → Agent | `node_id` 1, `mode` 2, `from_revision` 3, `to_revision` 4, `snapshot_id` 5, `chunk_index` 6, `chunk_count` 7, `upsert` 8 (`Peer`), `remove` 9 (`PeerRemove{peer_id 1, generation 2}`), `priority` 10 (0, or 1 for enforcement) |
| `CommandResult.sync_ack` (`SyncAck`) | 15 | Agent → Core | Durable receipt: `node_id` 1, `durable_revision` 2, `snapshot_id` 3, `chunks_stored` 4 |
| `Event.peer_apply` (`PeerApplyStatus`) | 5 | Agent → Core | Engine outcomes: `node_id` 1, `results` 2 (`PeerApplyResult{peer_id 1, generation 2, op 3, ok 4, retryable 5, reason 6}`, `reason` a free code of at most 64 characters), at most 1000 per message |
| `Event.sync_request` (`SyncRequest`) | 6 | Agent → Core | Asks for a snapshot: `reason` 1 (`SyncRequestReason`: `SNAPSHOT_INVALID` 1, `STORE_CORRUPT` 2). Rate-limited per node. |

`PeerSyncMode`: `DELTA` 1 (changes in `(from_revision, to_revision]`),
`SNAPSHOT_BEGIN` 2, `SNAPSHOT_CHUNK` 3, `SNAPSHOT_END` 4, and
`REMOVE_ONLY` 5 (enforcement removes sent while a snapshot is in transfer
or waits for the per-node build limit, accepted at any cursor; they move
neither the cursor nor the stored desired set, only the engine and the
tombstones). `PeerApplyOp`: `UPSERT` 1, `REMOVE` 2.

**Rules the contract fixes:**
- **Receipt and apply are separate.** `SyncAck` is sent after the fsync
  and before any engine change; only `PeerApplyStatus` results make an
  installation active or revoked.
- **Cursor.** A delta is applied only when `from_revision` equals the
  Agent's `durable_revision`. A delta at or below the cursor is
  acknowledged without change. Any other delta is answered with a
  non-`OK` `FAILED_PRECONDITION` result whose `SyncAck` carries the
  actual cursor, and the gateway resumes from it; a gap is not a
  `SyncRequest`.
- **No deadline.** The `ConnectResponse` of a `PeerSync` carries no
  `deadline`: cursor contiguity makes a late message harmless.
- **Revisions** are `uint64` on the wire; the Core rejects any value
  above 2⁶³−1 (they are `bigint` in the database).
- **Generations.** An upsert not above the peer's desired generation or
  tombstone is ignored; a `PeerRemove` below the desired generation is
  ignored. Removes are applied before upserts.
- **Snapshots.** Chunks are numbered from 0 and carry peers ordered by
  `peer_id`: upserts for the desired peers and removes, at their
  generation, for peers being revoked. A retry keeps the `snapshot_id`
  and resumes after `chunks_stored`; a new ID discards staged chunks. At
  `SNAPSHOT_END` the Agent validates all chunks, then in one transaction
  replaces its desired set, records the removes' tombstones and sets the
  cursor.
- **Node binding.** Every `node_id` must equal the authenticated node. A
  `PeerSync` for another node is answered `INVALID_ARGUMENT`; the Core
  binds `SyncAck`, `PeerApplyStatus`, `SyncRequest` and `SyncStatus` to
  the authenticated node and ignores peers that are not the node's.
- **Cursor safety.** On every stream open the Core resumes from the
  cursor in `Event.sync_status`. A cursor below the Core's, a changed
  `store_id`, a foreign `node_id` or a digest mismatch forces a snapshot.
- **Decommission.** A decommissioned node gets no "remove all" message;
  the Agent's wipe when the gateway refuses its certificate covers it.

### Gateway behaviour

- **Rollout switch.** Nothing below happens unless the gateway runs with
  `NODE_SYNC_ENABLED=true`. With it off, no node joins, and a node that
  has a sync row leaves (as under **Leave**) as soon as its stream opens;
  its Agent then gets mailbox commands only. An Agent with `peersync.v1`
  must keep working on the mailbox alone.
- **Join.** The gateway waits for the Agent's first `sync_status`. With
  `peersync.v1`, the `awg` backend in the latest heartbeat and the stream
  held by this gateway, the node joins (its `vpn_node_sync` row is
  created; a new node starts at revision 1, the empty initial state, so a
  snapshot target is never 0). Otherwise the gateway retries every second
  for 30 s and then leaves the node on the mailbox. Eligibility is read
  first; only then, just before the join, are `EnsurePeer`, `RevokePeer`
  and `Reconcile` no longer sent on that stream; they expire, and their
  jobs see the expiry at once and write the change log instead.
- **Leave.** A node that syncs but whose Agent sends no `sync_status`
  within 5 s of opening the stream leaves revision sync (its sync row
  and change log are deleted) and is reconciled by the mailbox.
- **Contact delta.** When a stream resumes by delta and there is nothing
  to send (the cursor is `desired_revision`), the gateway sends one empty
  `DELTA` with `from_revision` = `to_revision` = the cursor and no peers.
  The Agent answers `OK` + `SyncAck` (nothing changes) and counts it as
  the first sync contact of the stream.
- **Window 1.** One `PeerSync` per node is in flight. With no answer in
  20 s it is sent again with a new `command_id`, from the recorded
  cursor; a late answer to an earlier `command_id` is dropped.
- **Answers.**

| Answer | Gateway |
|---|---|
| `OK` + `SyncAck` (`DELTA`, `durable_revision` = `to_revision`) | records the cursor, sends the next delta |
| `OK` + `SyncAck` (`DELTA`, `durable_revision` above `to_revision`: the delta was at or below the cursor) | after a backoff (1 s doubling to 30 s until progress), resumes from the Agent's cursor (adopts it up to `desired_revision`; above it, `node_mismatch`) |
| `OK` + `SyncAck` (`DELTA`, `durable_revision` below `to_revision`) | success without progress: a contract violation, treated as invalid |
| `OK` + `SyncAck` (`SNAPSHOT_BEGIN`, `SNAPSHOT_CHUNK`) | continues at chunk `chunks_stored` (fewer than before is accepted: the Agent dropped its staging); only an answer that counts more chunks of that snapshot than ever before on the stream resets the transfer's retry backoff, never the resume backoff |
| `OK` + `SyncAck` (`SNAPSHOT_CHUNK` *i*, `chunks_stored` ≤ *i*) | success without progress: a contract violation, treated as invalid |
| `OK` + `SyncAck` (`SNAPSHOT_END`, cursor = target) | records the snapshot as durable |
| `OK` + `SyncAck` (`SNAPSHOT_END`, cursor ≠ target) | a contract violation (a committed snapshot, also one committed before, is answered at its target): treated as invalid |
| `OK` + `SyncAck` (`REMOVE_ONLY`) | continues the snapshot (or the wait for it); the cursor does not move, so it does not reset a backoff |
| `FAILED_PRECONDITION` (`SNAPSHOT_CHUNK` without `BEGIN`, `SNAPSHOT_END` with a chunk missing) | after a backoff (1 s, doubling to 30 s until progress), sends the transfer again from `SNAPSHOT_BEGIN` (same ID), which says how many chunks are stored |
| `FAILED_PRECONDITION` + `SyncAck` (`DELTA` whose `from_revision` is not the cursor) | after the backoff, resumes from the cursor in the `SyncAck` |
| `FAILED_PRECONDITION` + `SyncAck` reporting exactly the delta's `from_revision`, or `FAILED_PRECONDITION` to `REMOVE_ONLY` | no disagreement: a contract violation, treated as invalid |
| `UNAVAILABLE` or `INTERNAL`, `SyncAck` not needed (the store write failed) | sends again after a backoff of 1 s doubling to 30 s |
| `UNAVAILABLE` to `SNAPSHOT_BEGIN`/`CHUNK`/`END` (for example `SNAPSHOT_END` while the Agent runs its local engine reconcile, with `SyncAck.chunks_stored`) | transient, not counted as invalid: after the same backoff, `SNAPSHOT_BEGIN` of the same snapshot again (it reports the chunks stored), then the rest and `SNAPSHOT_END` |
| `INVALID_ARGUMENT` (malformed, another `node_id`, invalid snapshot) | counted, logged at warn without the Agent's text, backs off 1 minute, then rebuilds from the recorded cursor; an Agent that found a snapshot invalid also sends `SyncRequest{SNAPSHOT_INVALID}` |
| `OK` without a `SyncAck`, a `SyncAck` for another node, a revision above 2⁶³−1, an unknown status | treated as invalid: counted, backs off 1 minute |

Two backoffs, both 1 s doubling to 30 s. Every resume that follows an
answer without progress uses the resume backoff, which resets only when
the node really moves forward: a recorded delta ack or a committed
snapshot. Transient failures and `FAILED_PRECONDITION` to snapshot
messages use the retry backoff, which also resets when a transfer stores
more chunks of its snapshot than ever before on the stream. A new
transfer therefore never resets the resume backoff, and no sequence of
answers makes the gateway seal, read, start snapshots and send at
round-trip speed. A
backoff never shortens one already running. While the gateway backs off,
enforcement removes not yet sent still go out, as one `REMOVE_ONLY` at
most every 10 s.

- **Cursor reports.** A `sync_status` whose `node_id` is not the
  authenticated node's (compared as UUIDs; an empty one included) is a
  contract violation: ignored, counted, and the gateway backs off a
  minute (before the join: no join attempt for a minute). A `sync_status`
  whose `store_id` changed, or (with nothing in flight) whose cursor is
  not the Core's, makes the gateway decide again: a `cursor_regressed`,
  `cursor_unknown`, `cursor_pruned` or (a cursor above
  `desired_revision`) `node_mismatch` snapshot, or a delta. Otherwise, at the
  node's `desired_revision` with nothing in flight and no pending change,
  its digest is checked; a mismatch requests a `digest_mismatch`
  snapshot, at most one per 15 minutes per node.
- **Snapshot limit.** Whatever the reason, at most one snapshot is read
  per node and minute (checked in the database, so across streams,
  gateways and leaves: the start is also kept on the node's status row);
  only the very first snapshot of a node is never held back, and leaving
  revision sync and joining again does not bring another. While a
  snapshot waits, deltas continue from a cursor that passed every check;
  otherwise the Agent gets only enforcement removes, as `REMOVE_ONLY`,
  until the snapshot. The same snapshot is sent again without a new read
  while the desired revision is unchanged.
- **Requests.** `SyncRequest` (either reason) requests an `agent_request`
  snapshot, at most one started per minute per node; others are counted
  as `rate_limited`. A request is served after the `sync_status` sent before
  it on the stream.
- **Engine results.** `PeerApplyStatus` is accepted from the stream's
  node only, at most 1 000 results, applied only while this gateway holds
  the stream; results are idempotent and may be resent on every stream.
  An OK `REMOVE` confirms only a peer the Core is revoking at that
  generation. Results from a node without a sync row change nothing.
  Reasons are stored as printable text cut to 64 bytes and never logged
  at info level; a failure writes one `command_failed` peer event per
  peer and generation, and the same failure again within a minute writes
  nothing. If the gateway cannot record a message (a
  database error), it ends the stream with `UNAVAILABLE` and the Agent
  must send its unconfirmed results again on the next stream (see the
  Agent requirements below).
- **Event limits.** Per node on each gateway, kept across the node's
  streams (a reconnect does not refill them): `peer_apply` counted in
  results (a message costs its result count): 80 000, then 2 000 per
  second; `sync_status` 10 then one per 5 s; `sync_request` 5 then one
  per 10 s (token buckets). Events over the limit are dropped whole and
  counted. The Agent paces results at 80 events, then 16 per second, of
  up to 1 000 results each; the full result set of a node at the 65 536
  address limit fits in the burst, which refills in about 33 s, so its
  resend after a reconnect and its periodic resend of unconfirmed results
  (every 60 s for about 10 minutes) pass.
- **Membership failures.** If the gateway cannot read the node's sync
  membership when the stream opens, or cannot move a node off revision
  sync, it ends the stream with `UNAVAILABLE`; the Agent reconnects with
  its usual backoff.
- **Takeover.** Every gateway write is guarded by the node's stream
  marker: a gateway that lost the stream stops writing. The next gateway
  resumes from the Agent's cursor; a snapshot of unchanged content at the
  same target keeps its ID, so stored chunks are not sent again.

### What the Core relies on from the Agent

The Core's safety arguments above assume these Agent behaviours (the
Agent lives in the private `routevpn-agent` repository; only the
`agent-e2e` workflow exercises them together with this repository):

- **Results survive a failed stream.** A `PeerApplyResult` sent on a
  stream that then ends with an error (the gateway ends it with
  `UNAVAILABLE` when it cannot record results) is sent again on the next
  stream; unconfirmed results are also resent every 60 s for about
  10 minutes. Results are batched, at most 1 000 per event, paced at
  80 events, then 16 per second.
- **Answers report the truth.** A `SyncAck` carries the Agent's durable
  cursor; `FAILED_PRECONDITION` to a `DELTA` only when `from_revision` is
  not that cursor; `OK` to a `DELTA` only with a cursor at or above
  `to_revision`; `OK` to `SNAPSHOT_CHUNK` *i* only with `chunks_stored`
  above *i*; `OK` to `SNAPSHOT_END` only at the snapshot's target;
  `REMOVE_ONLY` is accepted at any cursor.
- **The engine follows the store.** The Agent reconciles its engine
  against its complete store every 15 minutes and on local drift, and a
  restarted engine waits for the first sync contact (an answered
  `PeerSync`, the contact `DELTA` included) before restoring peers from
  the store, except while the Core is unreachable.
- **Mailbox fallback.** An Agent with `peersync.v1` whose node never
  joins, or leaves (the rollout switch off, a refused join), works on
  mailbox commands alone, and a mailbox `Reconcile`, `RevokePeer` or
  `EnsurePeer` must not be undone by its local engine reconcile from an
  older sync store.
- **`node_id` is its own** in every `SyncStatus`, `SyncAck` and
  `PeerApplyStatus`.

### Desired-set digest

`SyncStatus.desired_digest` is SHA-256 over the Agent's desired set at
`durable_revision`: one line `<peer_id> <generation>\n` per desired peer
(generation in decimal), sorted by `peer_id` in byte order of the
canonical lower-case UUID text. Probe peers are included; tombstoned and
removed peers are not. `desired_count` is the number of lines; an empty
set hashes the empty string. The Core can only check the digest when the
Agent's `durable_revision` equals the node's current `desired_revision`,
read in the same transaction as the peers, because it keeps no older
desired states.
