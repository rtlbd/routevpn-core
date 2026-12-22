# VPN Node Management

- **Status:** Implemented (Phase 4). Code: `internal/nodes`; Agent-facing
  gRPC: `internal/app/nodegw`; PKI: `internal/platform/pki`.
- **Purpose:** Keep the fleet inventory, enrol nodes with their own
  certificates, and track each node's health from heartbeats.

Decision records: [ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md)
(node gateway and PKI), [ADR-0018](../architecture/architecture-decisions/0018-agent-protocol-tooling.md)
(protocol tooling). Protocol: [agent-protocol.md](../grpc/agent-protocol.md).
Enrolment and certificates: [node-registration.md](../grpc/node-registration.md).
One-command setup and the connection probe:
[ADR-0030](../architecture/architecture-decisions/0030-one-command-node-setup.md),
[One-command setup](#one-command-setup) below.

## Data model

Migration 00011 ([schema-reference.md](../database/schema-reference.md)):

| Table | Holds |
|---|---|
| `vpn_nodes` | Inventory and administrative state: `name` (unique among the nodes that are not decommissioned, so a replacement server may reuse a decommissioned node's name; migrations 00067, 00068), `country_code` (ISO 3166-1 alpha-2), `city`, `region_code` (same format as plan regions), `public_host` (DNS name or IP address), `vpn_port`, capacity (`max_peers`, `bandwidth_mbps`), `tiers` (Phase 8), `latitude` / `longitude` (00041, optional), enrolment status, `admin_state` with reason, `fleet_enabled` (00062: the operator's fleet opt-in, `PUT /api/v1/admin/nodes/{id}/fleet`, [vpn-provisioning.md](vpn-provisioning.md#fleet-nodes)) |
| `vpn_node_status` | Live state, one row per node: `health`, `health_reason`, `consecutive_ok`, `last_heartbeat_at`, the Agent's version and capabilities, and (00041) the smoothed load figures auto placement reads ([below](#position-and-load-adr-0040)). Separate so heartbeats never rewrite the inventory row. |
| `vpn_node_enrolment_tokens` | SHA-256 of single-use tokens, expiry, used or revoked time |
| `vpn_node_certificates` | Every issued client certificate: serial, SHA-256 fingerprint (identity lookup), SPKI fingerprint (unique: a key is used once), validity, revocation |
| `vpn_node_heartbeats` | Heartbeat samples (engine status, CPU, memory, throughput, active peers, uptime), kept 7 days |

A node that had customers is never deleted: peers, sessions, the usage
ledger and the audit log refer to it. A node that will not come back is
[decommissioned](#decommissioning) instead (migration 00033:
`decommissioned_at`, `decommissioned_by`, `decommission_reason`). Only a
node no customer ever used can be [deleted](#deleting-an-unused-node).

**Engine info (Phase 5).** The Agent reports its VPN engine in heartbeats.
This is stored in `vpn_node_engines`:
- the kind;
- the server public key;
- the listen port;
- the IPv4 tunnel subnet;
- the AmneziaWG parameters.

The parameters are reported by the node, not entered by operators, so the
values clients receive always match the engine. Their validation follows
what 3x-ui enforces: v3.10.0, verified in
[ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md),
and v3.12.0 (the version the Agent requires), which also limits `Jc` to 128
and `Jmin`/`Jmax` to 65535 and defines the optional AmneziaWG 3.1 fields
(`HeaderProtectionKey`, padding and timing ranges, `RandomTrailers`,
`DisableCookies`; [ADR-0006 amendment](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#amendment-amneziawg-31-fields-2026-12-12));
the protocol side is in [agent-protocol.md](../grpc/agent-protocol.md#engine-info-heartbeatrequestengine).
The address pools are set separately, per engine ([ipam.md](ipam.md)).

**Several engines (Phase 8).** A node may run up to 16 engines, for example
two 3x-ui AmneziaWG inbounds with different ports, subnets or obfuscation
([ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md)).
- **Identity.** Each engine has an `engine_id` chosen by the Agent: 1–32
  characters of `a-z`, `0-9`, `_` and `-`, starting with a letter or
  digit. A single engine reported without an ID is `default`; so are all
  engines from before Phase 8. Rows are keyed by `(node_id, engine_id)`.
- **Capability.** Reporting an engine list, or one engine with an ID other
  than `default`, needs the capability `engines.v1`. Without it the
  heartbeat is refused (`INVALID_ARGUMENT`).
- **IPv6.** An engine may report an IPv6 tunnel subnet (`/64` to `/120`)
  in addition to its IPv4 subnet, never instead of it.
- **Set rules.** Engine IDs and listen ports must be unique within a
  heartbeat, and subnets of the same family must not overlap (3x-ui
  enforces address uniqueness across the whole instance). An invalid set
  is refused as a whole, and the stored engines are kept.
- **Withdrawal.** An engine missing from a heartbeat's set is withdrawn
  (`withdrawn_at`). It keeps its row while a peer (live or finished) or an
  administrator's pool refers to it, but gets no new peers. A withdrawn
  engine nothing refers to is deleted, so a node cannot grow the table by
  reporting ever new engine ids (tested: 20 heartbeats with 16 new ids each
  leave the latest 16 plus the referenced ones).
  Reporting it again clears `withdrawn_at`. Two engines may swap listen
  ports in one heartbeat. A heartbeat with no engine at all keeps the
  stored engines as they are.
- **Admin view.** `engines` lists every engine, withdrawn ones included,
  by engine ID. `engine` is still the `default` engine (or `null`), for
  clients of single-engine nodes.

**Tiers (Phase 8).** `tiers` is the set of plan tiers the node serves; a
subscription is placed only on nodes that serve its tier
([scheduler.md](scheduler.md)). It holds 1–16 names in the plans' tier
format (`^[a-z][a-z0-9_-]{0,31}$`). Input is trimmed, lower-cased,
de-duplicated and sorted. A node created without `tiers` serves
`["standard"]`, the default tier of plans; existing nodes got the same
default from migration 00023. The tiers are recorded in the
`admin.node_created` audit entry.

## States

```mermaid
stateDiagram-v2
  direction LR
  state "enrolment" as E {
    [*] --> pending: created by an operator
    pending --> enrolled: RegisterNode with a valid token
    enrolled --> enrolled: re-enrolment (new token)
  }
```

**Administrative state** (operator only; nodes cannot change it):

| State | Meaning (enforced by the scheduler, [scheduler.md](scheduler.md)) |
|---|---|
| `disabled` | Default for new nodes. No new peers. |
| `enabled` | Receives new peers. Only an enrolled node can be enabled (`409 conflict` otherwise; also a database CHECK). |
| `maintenance` | No new peers. |
| `draining` | No new peers; existing peers stay until they are moved. |

All four may be reached from any other; setting the current state again
changes nothing. A reason (≤ 500 characters) can be recorded. A
decommissioned node is `disabled` for good: no state change is accepted
(`409 conflict`), and a database CHECK keeps it disabled.

**Health** (derived from heartbeats only):

```mermaid
stateDiagram-v2
  [*] --> unknown: enrolled (or re-enrolled)
  unknown --> healthy: first heartbeat with engine OK
  unknown --> unhealthy: heartbeat with engine DEGRADED/DOWN
  healthy --> unhealthy: engine DEGRADED/DOWN, or 3 missed heartbeats (45 s)
  unhealthy --> healthy: 3 consecutive good heartbeats → vpn.reconcile_node queued
```

- Agents send a heartbeat every 15 s (`HeartbeatInterval`, returned to the
  Agent). The worker's `node_health_sweep` runs every 10 s and marks nodes
  whose last heartbeat is older than 45 s `unhealthy` with reason
  `heartbeat_missed`; for nodes that are already unhealthy it resets the
  recovery count. Detection therefore takes 45–55 s.
- An engine problem (`degraded` or `down`) makes the node unhealthy at once
  (reasons `engine_degraded`, `engine_down`).
- Recovery from `unhealthy` needs 3 consecutive good heartbeats and queues a
  `vpn.reconcile_node` job (reason `node_recovered`) on the `provisioning`
  queue in the same transaction. Re-enrolment of an enrolled node queues one
  with reason `node_re_enrolled`. The handler sends the node's full desired
  peer set ([vpn-provisioning.md](vpn-provisioning.md#reconciliation)).
- A node that never sent a heartbeat stays `unknown`.
- `health_changed_at` records the last change of health or reason.
- A heartbeat that ends a time of more than 5 minutes in which the node
  could not report handshakes starts the idle clocks of the node's
  `provisioning` and `active` peers again, in the same transaction
  ([vpn-provisioning.md](vpn-provisioning.md#idle-sweep-vpn_idle_peer_sweep)).
  The gap is measured from the previous heartbeat of a healthy node, or
  from `health_changed_at` or the previous heartbeat of an unhealthy one,
  whichever is earlier. After an enrolment it is unknown, and the clocks
  always restart.

### Position and load (ADR-0040)

Auto placement ([ADR-0040](../architecture/architecture-decisions/0040-location-and-health-aware-auto.md))
reads two things about a node besides its health (migration 00041):

- **Position.** `vpn_nodes.latitude` and `longitude`, set by an
  administrator on create, update or setup (both numbers, or both `null`
  to remove them; -90–90 and -180–180). A city's position is accurate
  enough. Without one the scheduler uses the centroid of the node's
  country.
- **Smoothed load.** Every heartbeat updates `vpn_node_status` in the
  transaction that records it (`nextLoad` in `internal/nodes/load.go`):
  `cpu_ewma` and `uplink_ratio_ewma` are exponentially weighted means with
  a 5-minute half-life (`alpha = 1 − 2^(−dt / 5 min)`, `dt` since
  `load_updated_at`); the first heartbeat, or one after a gap of more than
  15 minutes, starts them from the sample. The uplink sample is
  `min(1, max(rx, tx) × 8 / (bandwidth_mbps × 10⁶))`. `memory_ratio` is the
  latest `used / total` (NULL without a total), and `booted_at` is the
  receive time minus `uptime_seconds`. A heartbeat whose transaction
  started before the stored `load_updated_at` (two heartbeats that
  overlapped) leaves the means alone. Re-enrolment clears all five.

## Rules

- An enrolment token is single use, valid 1 hour, stored as SHA-256, shown
  once in the API response, and never written to logs, audit metadata or the
  Idempotency-Key store (the token endpoint is deliberately not idempotent).
  Issuing a new token revokes the node's previous unused one.
- Unknown, used, revoked and expired tokens are all rejected the same way.
  Reuse of a known token is audited (`nodes.enrolment_rejected` with the
  reason); attempts are limited to 10 per minute per source address (Valkey,
  fail closed).
- Enrolment consumes the token in the same transaction that records the
  certificate; a failed attempt (bad CSR, reused key, old Agent) leaves the
  token usable. Concurrent attempts with one token produce exactly one
  certificate (tested with 8 parallel attempts).
- Every certificate uses a new key (database unique index on the SPKI hash).
- Re-enrolment revokes all earlier certificates of the node (`re_enrolled`),
  resets health to `unknown` and queues a reconciliation.
- Every gateway call is authenticated against the database: unknown,
  revoked, expired or mis-bound certificates are refused (`Unauthenticated`).
  A certificate whose SAN names another node than its database row is a
  security incident and is audited (`nodes.identity_mismatch`).
- Renewal: allowed once half of the current certificate's lifetime has
  passed; earlier certificates except the presented one become `superseded`.
- The Agent version must be a semantic version not below
  `NODEGW_MIN_AGENT_VERSION` (pre-releases sort before their release);
  capabilities are lower-case identifiers, at most 32.
- Locking order: `vpn_nodes` row (always `FOR NO KEY UPDATE`, which does
  not block the foreign-key checks of concurrent heartbeats), then token or
  certificate rows, then the `vpn_node_status` row, `audit.Record` last.
  Heartbeats lock the status row and re-check their certificate under that
  lock, so a heartbeat that raced a revocation or re-enrolment is refused
  instead of overwriting the new state. The sweep skips rows locked by an
  in-flight heartbeat. A concurrency test runs heartbeats against
  re-enrolments and edits of the same node. Peer rows come before the
  status row (decommissioning is the other transaction that holds both), so
  a heartbeat that restarts idle clocks is run twice: the second run locks
  the node's `provisioning` and `active` peers first (in ID order,
  `FOR NO KEY UPDATE`) and restarts their clocks, then locks the status
  row, so the status row is held only for the status update, not for the
  restart.

## Decommissioning

`POST /api/v1/admin/nodes/{id}/decommission` (`Service.Decommission`)
retires a node that will not come back: the server was destroyed, its
provider is gone, or it is replaced for good. It needs `nodes:write`
(route) and `nodes:enrol` (service; it revokes the node's credentials), a
`reason` (1–500 characters), and a node that is not `enabled`: an operator
disables it, or puts it into maintenance or draining, first (`409
conflict` otherwise). In one transaction it:

1. marks the node decommissioned (`decommissioned_at`, `_by`,
   `decommission_reason`) and `disabled` (the reason also becomes
   `admin_state_reason`), and clears `auto_enable` and any probe request;
2. revokes the node's unused enrolment tokens and its active certificates
   (`revoked_reason: decommissioned`, `revoked_by` the administrator);
3. marks every live peer of the node `revoked` (`provisioning.RetireNodePeers`).
   Only the Agent can confirm a removal, and it never will again, so the
   Core confirms it. Peers that were `provisioning` or `active` go through
   `revoking` with a new generation and `revoke_reason:
   node_decommissioned`; peers already `revoking` keep their reason and
   generation. Each step is a peer event; `applied_generation` is left as
   the Agent last confirmed it. Open sessions are closed (`peer_revoked`).
   The addresses are released by the status change, as always (IPAM
   quarantine; the node gets no peers again anyway);
4. expires the node's undelivered Agent commands and clears its stream
   marker, so no worker waits on the node;
5. records `admin.node_decommissioned` with the reason, the previous
   state and the counts of peers, certificates, tokens and commands.

Decommissioning a decommissioned node changes nothing and returns it
(200, no audit entry). Afterwards:

- the node gateway refuses the Agent (`Unauthenticated`, reason
  `node_decommissioned` in `Authenticate`, besides the revoked
  certificates); an open `Connect` stream is closed by the 20-second
  re-check. A known token never enrols it again;
- the scheduler, the probe, the reconciliation schedule, the health sweep
  and the `routevpn_nodes` gauge leave it out; `GET /admin/nodes` lists it
  only with `include_decommissioned=true`; `GET /admin/nodes/{id}` shows
  it;
- editing, state changes, enrolment tokens, setup commands and probes are
  refused (`409 conflict`);
- the devices whose peers were revoked get a new peer on another eligible
  node on their next connect, as after any revocation (the client then
  fetches its new configuration). Nothing moves them before that.

The Core never connects to nodes, so it cannot remove the peers from a
server that is still running: an operator shuts the server down or
uninstalls 3x-ui. Until then, clients with their old configuration could
still connect through it (see
[known-limitations.md](../roadmap/known-limitations.md)).

Lock order: the node's live peers (ID order), the node row, its token and
certificate rows, peers created meanwhile, its status row, the audit log.
Peers come first because `vpn.Connect` locks a device's live peer before
the node row; a concurrency test runs both at once.

No periodic cleanup is needed for peers left `revoking` on a decommissioned
node: decommissioning revokes them in the same transaction, and no peer can
be placed on a node that is not enabled.

## Deleting an unused node

`DELETE /api/v1/admin/nodes/{id}` (`Service.Delete`) removes a node that no
customer ever used: an abandoned setup, a test node, a duplicate. It needs
`nodes:write` (route) and `nodes:enrol` (service), as decommissioning does,
and a node that

- never completed enrolment (`enrolment_status = pending`: no Agent ever
  held a certificate for it), or is decommissioned (its certificates and
  tokens are revoked, so its Agent is refused). An enrolled node is
  decommissioned first (`409 conflict`);
- never had a peer, a session or a usage record (`409 conflict`). The probe
  peer is not a `vpn_peers` row, so a probe leaves none.

In one transaction it locks the node row (`FOR UPDATE`, which waits for an
enrolment, heartbeat or peer insert in flight and then blocks them),
re-checks both conditions, deletes the row and records
`admin.node_deleted` (name, host, region, enrolment status, whether it was
decommissioned, and how many certificates and heartbeats went with it).
Its status, heartbeats, enrolment tokens, certificates, engines, IP pools,
managed engine settings and Agent commands go with it (`ON DELETE
CASCADE`); peers, sessions and the usage ledger are `ON DELETE RESTRICT`,
so a row the checks missed refuses the delete (`409`) instead of losing
history. Earlier audit entries keep the node's ID.

- An Agent that enrols with the deleted node's token gets the answer of an
  unknown token (`Unauthenticated`), also when the delete commits while
  the enrolment runs (a concurrency test runs both).
- Queued jobs for the node end without effect: the engine sync and the
  reconciliation find no node (offline), and the node had no peers.
- The Core does not touch the server: an operator uninstalls the Agent and
  3x-ui there if it is still running.
- In the dashboard the node page shows **Delete** under the same
  conditions; with `peers:read` it hides the button for a node that has
  connections.

## Admin API

| Endpoint | Permission |
|---|---|
| `GET /api/v1/admin/nodes` (`admin_state`, `health`, `region_code`, `include_decommissioned`) | `nodes:read` |
| `POST /api/v1/admin/nodes` (Idempotency-Key) | `nodes:write` |
| `GET`, `PATCH /api/v1/admin/nodes/{id}` | `nodes:read` / `nodes:write` |
| `POST /api/v1/admin/nodes/{id}/enable` \| `disable` \| `maintenance` \| `drain` (optional `reason`) | `nodes:write` |
| `POST /api/v1/admin/nodes/{id}/decommission` (`reason` required) | `nodes:write` and `nodes:enrol` |
| `DELETE /api/v1/admin/nodes/{id}` (only a node no customer used; 204) | `nodes:write` and `nodes:enrol` |
| `POST /api/v1/admin/nodes/{id}/enrolment-token` | `nodes:enrol` (and `nodes:write` for a `fleet` setup still waiting for its automatic enable) |
| `GET /api/v1/admin/nodes/{id}/certificates` | `nodes:read` |
| `POST /api/v1/admin/nodes/{id}/certificates/{certificateID}/revoke` | `nodes:enrol` |
| `GET /api/v1/admin/nodes/{id}/heartbeats?limit=` (1–500, default 100) | `nodes:read` |
| `GET /api/v1/admin/nodes/{id}/metrics?range=` (`1h`, `24h` default, `7d`; [charts](#host-details-and-charts)) | `nodes:read` |
| `GET /api/v1/admin/nodes/{id}/ip-pools`; `PUT`, `DELETE /api/v1/admin/nodes/{id}/engines/{engineID}/ip-pools/{family}` (Phase 8, [ipam.md](ipam.md)) | `nodes:read` / `nodes:write` |
| `POST /api/v1/admin/nodes/setup` (one-command setup) | `nodes:write` and `nodes:enrol` |
| `POST /api/v1/admin/nodes/{id}/setup-command` | `nodes:enrol` (and `nodes:write` for a `fleet` setup still waiting for its automatic enable) |
| `POST /api/v1/admin/nodes/{id}/probe` | `nodes:write` |

`support` holds `nodes:read`; `admin` and `superadmin` hold all three.
Details: [endpoint-reference.md](../api/endpoint-reference.md).

The client-facing server list is `GET /api/v1/vpn/servers` (Phase 5). It
shows regions, countries, cities and a load band (`low`, `medium`,
`high`), never hosts or node IDs.

### Sync state (ADR-0048)

Every admin node response (list, detail and the writes that return a node)
carries `sync`: the node's revision sync, or `null` for a node on the
mailbox path (no `vpn_node_sync` row; every node until Phase 2B). It is
read by `internal/nodes/sync.go` (`attachSync`): one set-based query for
the whole list or the one node, with the database's clock, never per node.
Fields: `desired_revision`, `durable_revision`, `behind` (their
difference), `last_ack_at`, `last_full_at`, `last_full_reason`,
`oldest_unstored_seconds` (age of the oldest change the Agent has not
stored: sealed above `durable_revision`, or pending; `null` when none) and
`failed_peers` (provisioning, active or revoking peers of the node with
`apply_failed_at` set). `state` is the first rule that holds:

| State | Rule |
|---|---|
| `snapshot` | a snapshot is in progress: `snapshot_id` set and `snapshot_revision < snapshot_target_revision` |
| `in_sync` | `durable_revision = desired_revision` and no pending change older than 10 s (`SyncPendingGrace`) |
| `lagging` | the oldest unstored change is older than 60 s (`SyncLagAfter`) |
| `catching_up` | otherwise |

The permission is unchanged (`nodes:read`); the view holds revisions,
times and counts only, never peer keys or apply error texts.

## One-command setup

[ADR-0030](../architecture/architecture-decisions/0030-one-command-node-setup.md).
Operator guide: [node-setup.md](../operations/node-setup.md).

1. `POST /admin/nodes/setup` (`Service.Setup`, `nodes:write` and
   `nodes:enrol`) takes the node's fields and `kind` (`standard`, the
   default, or `fleet`; `SetupOptions.Kind`). The port, `max_peers` and
   bandwidth default to 443 (UDP), 1000 and 1000 Mbit/s, and `auto_enable`
   defaults to true. In one transaction it:
   - creates the node, with `setup_kind` (migration 00066);
   - for `standard`, picks an IPv4 /16 for its `default` engine with
     `ipam.AutoPrefix` inside `NODE_SETUP_POOL_SUPERNET`, under an advisory
     lock ([ipam.md](ipam.md#automatic-pools)); for `fleet`, nothing: the
     engine uses the IPv4 fleet range `10.200.0.0/16`, which the answer's
     `ipv4_pool` shows;
   - issues an enrolment token.
   For `fleet` ([ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
   decision 55), `max_peers` is refused (422, fleet nodes add no session
   capacity; the node stores 1000) and so is port 51820, and the endpoint
   answers 503 unless the Agent release holds the AmneziaWG files and,
   when it has a `VERSION`, is v0.3.1 or later (`NodeSetup.fleetReady`).
   The answer holds the token (shown once) and the command twice:
   `command` (`curl -fsSL <PUBLIC_URL>/api/v1/node-setup/script | sudo sh -s -- <token>`)
   and `root_command`, the same without `sudo` for a root shell on a server
   that has no sudo.
2. On the server, the script reads the node's settings and the Agent release
   from three endpoints without a session. They are authorised by the token
   (`Authorization: Bearer`) until the Agent enrols with it:

   | Endpoint | Answers |
   |---|---|
   | `GET /api/v1/node-setup/script` | The setup script (no token: it holds only public data) |
   | `GET /api/v1/node-setup/manifest` | `NODE_ID`, `KIND`, `VPN_PORT`, `IPV4_POOL` (`standard`) or `FLEET_SUBNET=10.200.0.0/16` (`fleet`), `EXPIRES_AT` lines |
   | `GET /api/v1/node-setup/files/{name}` | `SHA256SUMS`, `install.sh`, `routevpn-agent.service`, `routevpn-agent-linux-amd64`, `routevpn-agent-linux-arm64` and, for fleet setups, `amneziawg-go-linux-amd64`, `amneziawg-go-linux-arm64`, `routevpn-awg@.service`, `routevpn-netbase.service`, `routevpn-awg-helper.sh`, `routevpn-awg.tmpfiles.conf` from `NODE_SETUP_AGENT_DIR` |

   An unknown, used or expired token gets 401 `invalid_token`. Missing
   configuration gets 503, naming what is missing; so does a gateway
   certificate (`NODE_SETUP_GATEWAY_CERT_FILE`) that does not hold the name
   Agents check it against, or is outside its validity. A missing
   AmneziaWG file gets 503 (not 500), and so does a fleet node's manifest
   while fleet setups are not available. A node without a kind is served
   as `standard` (it needs its pool, 409 otherwise).
3. For `standard`, the release's `install.sh` installs 3x-ui and creates
   the AmneziaWG inbound with the node's port and pool, then enrols and
   starts the Agent. For `fleet`, the script first checks the manifest
   (`FLEET_SUBNET` exactly `10.200.0.0/16`, not port 51820) and Debian 13,
   installs `nftables`, `iproute2` and `kmod` with `apt-get` if `nft`, `ip`
   or `modprobe` is missing, then runs `install.sh --engine awg --awg
   rvawg0:PORT:10.200.0.0/16` (no 3x-ui, no host-firewall option).
4. The worker probes the node and enables it (below); a `fleet` node is
   opted into the fleet in the same step.

`POST /admin/nodes/{id}/setup-command` (`Service.SetupToken`, `nodes:enrol`)
issues a new token for a node that has its default IPv4 pool (409
otherwise) or was set up as `fleet` (no pool needed); the earlier token
stops working. Readiness (`fleetReady` for a fleet node) is checked inside
the transaction before the token is issued, so a 503 leaves the earlier
token valid. While a `fleet` node still waits for its automatic enable,
this and `POST /admin/nodes/{id}/enrolment-token` also need `nodes:write`,
as the setup did, because the next successful probe opts the node into the
fleet (threat model T71); the token's audit record carries `kind` and
`fleet_opt_in_pending`. Once an operator changed the node's state or fleet
setting (which cancels the automatic enable), `nodes:enrol` is enough again.

`vpn_nodes.setup_kind` is shown as `setup_kind` in every admin node view
(`null` for nodes created with `POST /admin/nodes` or before migration
00066). It is fixed at setup. IPAM refuses a per-node pool for a `fleet`
node ([ipam.md](ipam.md#fleet-addresses)).

### Connection probe

`vpn_nodes.auto_enable` marks a node to enable after a successful probe.
`vpn_node_status` keeps the last probe (`last_probe_at`, `_ok`, `_stage`,
`_error`, `_ms`), `probe_failures`, `probe_next_at` and `probe_requested_at`
(migration 00028). The admin API shows them as `auto_enable` and `probe`.

The worker's `node_probe` task (`internal/nodeprobe`) takes up to four
nodes per run:

- nodes with a pending `POST /admin/nodes/{id}/probe` request;
- nodes with `auto_enable` that are disabled, enrolled and healthy, whose
  command stream is fresh, whose default engine is reported, and whose
  retry time has come;
- with `NODE_PROBE_EVERY` above 0 (the routine probe, ADR-0039): enabled
  nodes with an installed probe peer that are healthy, with a fresh
  stream and a reported default engine, whose last probe is older than
  `NODE_PROBE_EVERY` or whose failed probe is due for its retry, the
  longest unprobed first.

#### The probe peer (ADR-0039)

The probe has its own peer on each node, kept in `vpn_probe_peers`
(migration 00039): one row per node and engine (only `default` is probed),
with the pool's probe address and a key pair the worker generates. The
private key is sealed under `AUTH_TOTP_ENCRYPTION_KEY` (HKDF label
"routevpn probe peer private keys v1"); the worker alone opens it. The
peer stays on the node:

- The first probe of a node makes the row and adds the peer. On 3x-ui that
  resets the inbound's sessions for about 15 s once (ADR-0028); the setup
  flow does it before the node has customers. `installed_at` is set when
  the Agent confirms the peer (by the probe or a reconciliation).
- Every later probe sends `EnsurePeer` again. The Agent finds the client
  unchanged and does nothing, or adds it back if it went missing.
- A row whose addresses are not the current pools' probe addresses (the
  pool changed), or whose key no longer opens, is replaced by the next
  probe, and the old peer is revoked on the node.
- Reconciliations send the probe peers with the node's `vpn_peers`
  (leaving out rows for an earlier pool, which the Agent then removes).
- The node gateway drops the probe peers' handshakes and usage samples:
  they open no session and count no usage.
- A probe peer is not a `vpn_peers` row. It holds no capacity, and the
  scheduler and the idle sweep never see it. It goes with the node
  (`ON DELETE CASCADE`), so it does not stop the deletion of an unused node.

The API shows `probe.peer_installed`. Enabled nodes without it are not
probed routinely: an operator's probe installs it (the dashboard warns
about the one reset).

For each node, the probe:

- checks that the engine's subnet (and IPv6 subnet) is the pool and that
  no customer peer holds the pool's probe address;
- loads or makes the probe peer (above), ensures it with `EnsurePeer` and
  brings up a userspace AmneziaWG interface with the node's key and
  parameters;
- waits for a handshake, then fetches `NODE_PROBE_URL` through the tunnel,
  repeating a refused or failed request every second until
  `NODE_PROBE_TRAFFIC_TIMEOUT` (45 s): 3x-ui carries a new AmneziaWG
  inbound's traffic only after it restarts Xray, up to 30 s after the
  first client, and refuses connections through the tunnel until then;
- leaves the peer on the node.

`Service.RecordProbe` stores the outcome:

- A success on an `auto_enable` node enables it and clears `auto_enable`
  (audited as the system). On a node set up as `fleet` the same update
  also sets `fleet_enabled`, after the transaction checked again that the
  default engine is reported, not withdrawn and on the fleet range
  (`provisioning.ProbeRanges`' `fleet`); otherwise nothing changes. It is
  audited as `system.node_auto_enabled` with `fleet_enabled: true` and
  `system.node_fleet_auto_enabled` (`requested_by` = `vpn_nodes.created_by`,
  recorded even if that administrator has lost their roles since, `null`
  if the account was deleted; `from: false`, `to: true`) and counted as
  `fleet_auto_enabled`. A node of another kind never gets `fleet_enabled`
  from a probe. The probe's check fails a `fleet` target whose engine is
  not on the fleet range (`ProbeTarget.FleetSetup` without `Fleet`), so it
  backs off like any failure. `SetAdminState` and, on a waiting `fleet`
  node, `SetFleetEnabled` (even with the current value) cancel
  `auto_enable`, audited with `auto_enable_cancelled`.
- A failure on such a node, or on an enabled node, schedules a retry:
  30 s, doubling up to 10 min.
- Two failures in a row (`nodes.ProbeFailingAfter`) on an enabled node mark
  its tunnel as failing: `probe.failing` in the API, the
  `tunnel_failing` event (counted once) and the
  `routevpn_nodes_tunnel_failing` gauge. The node stays enabled.

Changing a node's state by hand clears `auto_enable`.

## Host details and charts

Each heartbeat carries the node's CPU, memory, network rates, active peers,
uptime and latency, and from Agent 0.1.3 its load averages, swap and root
filesystem (`latest_heartbeat.host`) and facts about the host: operating
system, kernel, architecture, CPU model and cores, the 3x-ui and Xray
versions, and the engine backend (`xui` or `awg`, ADR-0048) with the
amneziawg-go version (`system` on the node, overwritten by every heartbeat;
`null` from Agents that do not report them;
[agent-protocol.md](../grpc/agent-protocol.md#host-details)). Network rates
count all interfaces but loopback: the AmneziaWG engine runs in userspace
inside 3x-ui, so VPN traffic has no interface of its own.

`GET /api/v1/admin/nodes/{id}/metrics?range=` returns the stored heartbeats
of the last hour, day or week in buckets (60 s, 5 min, 30 min; aligned to
the bucket, so the first may be partial): the average CPU, memory used
(with the largest memory total), rx/tx, peers, latency and 1-minute load,
and the bucket's latest disk use. The charts' "max" is the largest bucket
average. Buckets without heartbeats are left
out, and host values are `null` in buckets without them. The node page
draws them as charts (CPU, memory, throughput, peers, latency, load with
the core count) and shows a System panel; the node list shows CPU, memory,
load and disk per node and marks a disk at 85% or more and a 1-minute load
above the core count.

The health sweep counts enabled, healthy nodes whose latest heartbeat has a
root filesystem at least 90% full (`routevpn_nodes_disk_high`) or a
15-minute load above their core count (`routevpn_nodes_load_high`); the
alerts `RouteVPNNodeDiskFilling` and `RouteVPNNodeOverloaded` follow them
([monitoring](../operations/monitoring.md)).

## Agent API (node gateway)

`RegisterNode`, `RenewCertificate`, `Heartbeat` — see
[agent-protocol.md](../grpc/agent-protocol.md).

## Background tasks

| Task | Interval | Does |
|---|---|---|
| `node_health_sweep` | 10 s | Marks silent nodes unhealthy; refreshes the `routevpn_nodes`, `routevpn_nodes_tunnel_failing`, `routevpn_nodes_latency_high`, `routevpn_nodes_disk_high` and `routevpn_nodes_load_high` gauges |
| `node_probe` | `NODE_PROBE_INTERVAL` (15 s) | Connection probes of new nodes, of requested ones and, every `NODE_PROBE_EVERY` (30 min), of enabled nodes with a probe peer (up to 4 a run, one after the other); enables `auto_enable` nodes that pass. A run may take longer than the interval: each probe has its own limit (handshake + traffic timeouts + 50 s), and the next run starts an interval after the last one ends |
| `node_heartbeat_prune` | 1 h | Deletes heartbeats older than 7 days (batches of 10 000) and enrolment tokens expired more than 7 days ago |

## Audit and metrics

Audit: `admin.node_created`, `admin.node_updated`, `admin.node_state_changed`,
`admin.node_enrolment_token_issued`, `admin.node_certificate_revoked`,
`nodes.enrolled`, `nodes.enrolment_rejected`, `nodes.certificate_renewed`,
`nodes.identity_mismatch`, `admin.node_probe_requested`,
`system.node_auto_enabled`, `system.node_fleet_auto_enabled`, `admin.node_fleet_changed`,
`admin.node_decommissioned`, `admin.node_deleted`. A setup's `admin.node_created` carries `setup`,
`kind`, `auto_enable` and, for `standard`, `ipv4_pool`; a manual state change (or, on a waiting
`fleet` node, a fleet setting) that cancels auto-enable carries `auto_enable_cancelled`;
`system.node_fleet_auto_enabled` carries `requested_by`, `from` and `to`. Heartbeats and health transitions are not audited
(logs and metrics instead).

Metrics: `routevpn_nodes{health,admin_state}` (enrolled nodes that are not
decommissioned), `routevpn_node_events_total{event}` (including
`probe_succeeded`, `probe_failed`, `tunnel_failing`, `auto_enabled`, `fleet_auto_enabled`, `decommissioned`, `deleted` and `idle_clocks_restarted`), `routevpn_node_health_transitions_total{health,reason}`,
`routevpn_nodes_tunnel_failing`, `routevpn_nodes_latency_high`, `routevpn_nodes_disk_high` and `routevpn_nodes_load_high` (refreshed by the health sweep),
gateway metrics in [monitoring.md](monitoring.md).

## Tests

- `internal/nodes/nodes_test.go`: validation and normalisation, authorization
  for every operation, state rules, token issuance, expiry, revocation and
  single use (with audit and metrics), concurrent enrolment, key reuse across
  nodes and on renewal, authentication failures (unknown, revoked, expired,
  identity mismatch), renewal policy and supersession, re-enrolment, the
  health state machine, the sweep, the fleet gauge and pruning.
  `TestHeartbeatEngineSetsAndTiers` covers engine sets: the `engines.v1`
  rule, each invalid set (duplicate ID or port, overlapping IPv4 or IPv6
  subnets, bad IPv6 prefixes, a bad engine ID, IPv6 without IPv4, more
  than 16 engines), withdrawal and return, swapped ports, a heartbeat
  without engines, and tier normalisation and validation.
- `internal/app/nodegw/nodegw_test.go`: real gRPC over TLS 1.3 with a test
  PKI — enrolment, mTLS heartbeats, revocation on an open connection,
  TLS 1.2 refused, foreign CA and server certificates refused as client
  certificates, rate limiting, server certificate reload, process start and
  stop.
- `internal/nodes/setup_fleet_test.go`: fleet setups (ADR-0048 decision
  55) — permissions (`nodes:enrol` without `nodes:write` refused), the
  `max_peers`, port 51820 and unknown-kind refusals, no pool and the
  audit, IPAM's refusal, `SetupToken` readiness before revocation,
  `InstallTarget`, the automatic opt-in with both audits and
  `requested_by` (also after the creator lost their roles), and the
  negatives (standard nodes, an engine off the fleet range, no
  `auto_enable`, `SetAdminState` and `SetFleetEnabled` cancelling).
  `internal/app/api/node_setup_integration_test.go` covers the endpoints
  over HTTP (401, 403 incl. MFA and a role without `nodes:write`, 422,
  201, the manifest and files with the token, 503 for a missing
  AmneziaWG file); `internal/app/api/v1/node_setup_fleet_test.go` runs the
  served script on stand-ins for both kinds.
- `internal/app/api/node_integration_test.go`: the admin API end to end;
  `TestNodePositionHTTP` covers setting, keeping and removing a position
  and the 422 answers (one coordinate, out of range, not a number).
  `TestNodeSyncHTTP` covers `sync` on the detail, the list and a write
  (`null` for a mailbox node) and the 401/403 answers.
- `internal/nodes/sync_test.go` (the state rules and their thresholds) and
  `internal/nodes/sync_integration_test.go` (each state, the `null` case,
  failed peers by status, the list, write responses, `nodes:read`).
- `internal/nodes/load_test.go` (the load arithmetic: half-life, reset
  after a gap, overlapping heartbeats, caps) and
  `internal/nodes/load_integration_test.go` (the figures a heartbeat
  stores, a bandwidth change, re-enrolment, and the service's position
  validation).
- `internal/nodes/decommission_test.go`: decommissioning — authorisation
  (`nodes:write` without `nodes:enrol` is refused), validation, the
  enabled-node conflict, peers in every live status revoked with their
  events and sessions, finished and other nodes' peers untouched,
  certificates, tokens, commands and the stream marker, authentication and
  heartbeats refused, pending provisioning jobs doing nothing, the
  scheduler, list, gauge and sweep exclusions, idempotency, the audit
  entry, every later change refused (and the database CHECK), and a
  concurrency test against Connect's peer-then-node locking.
  `internal/app/api/node_decommission_integration_test.go` covers the
  endpoint over HTTP (401, 403, 404, 409, 422, idempotency, the list
  filter, the device placed on another node on its next connect).
- `internal/nodes/setup_test.go`: setup (defaults, authorization, the
  automatic /16 skipping pools set by hand, concurrent setups), setup tokens
  and install targets, probe targets, retries, auto-enable, requested
  probes, and manual state changes cancelling auto-enable.
- `internal/nodeprobe`: the probe through a real AmneziaWG tunnel to an
  in-process node (userspace devices on loopback), its failure stages, and
  the worker task enabling a node set up in the database.
- `internal/app/api/v1/node_setup_test.go`: the setup endpoints'
  configuration checks, the script (`sh -n`, shellcheck, quoting, no private
  key), and token and file-name checks.
- `tests/e2e/node_test.go`: against the Compose stack.
