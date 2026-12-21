# Instant Connect: final architecture plan

- **Status:** Direction and owner decisions accepted in
  [ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
  (2026-12-20). Implemented phase by phase; a section describes existing
  behaviour only where it is marked **Verified**.
- **Date:** 2026-12-19
- **Repositories:** `rtlbd/routevpn-core` (this repository),
  `rtlbd/routevpn-agent`, `rtlbd/routevpn-android`.
- **Sources merged:**
  - the original plan "instant region switching (fleet-wide peers)";
  - the review "RouteVPN Instant Connect — Architecture Review & Recommended
    Amendments".

  Both were checked against the code of the three repositories: Core at
  `faeeed9`, Agent at `b4ad453`, Android at `04eca01`. Where they disagreed
  with the code, the code wins, and this document says so (§19).
- **Convention:** **Verified** marks existing behaviour, with a file
  reference. **Proposed** marks a change. A proposed name (table, column,
  message, metric, endpoint) does not exist today unless it is marked
  Verified.

---

## Contents

1. [Executive summary](#1-executive-summary)
2. [Existing architecture and verified bottlenecks](#2-existing-architecture-and-verified-bottlenecks)
3. [Final target architecture](#3-final-target-architecture)
4. [Diagrams](#4-diagrams)
5. [Core database schema changes](#5-core-database-schema-changes)
6. [Agent local state and reconciliation](#6-agent-local-state-and-reconciliation)
7. [gRPC protocol changes](#7-grpc-protocol-changes)
8. [Revision and sync algorithms](#8-revision-and-sync-algorithms)
9. [Peer lifecycle and revocation flow](#9-peer-lifecycle-and-revocation-flow)
10. [Android local switching flow](#10-android-local-switching-flow)
11. [Security and failure recovery](#11-security-and-failure-recovery)
12. [Observability and performance targets](#12-observability-and-performance-targets)
13. [Phases and tasks](#13-phases-and-tasks)
14. [Repository-specific file and module impact](#14-repository-specific-file-and-module-impact)
15. [Testing and acceptance](#15-testing-and-acceptance)
16. [Deployment and rollback](#16-deployment-and-rollback)
17. [Risks](#17-risks)
18. [Owner decisions](#18-owner-decisions)
19. [Corrections to the source documents](#19-corrections-to-the-source-documents)

---

## 1. Executive summary

**Problem.** When a customer switches country (for example Bangladesh to
India), the new connection is usable only after about 15–20 s. The cause
is verified in §2. Most of the delay is the node's 3x-ui panel: it applies
every client change by resetting all sessions of the inbound for about
15 s (ADR-0006, finding 6). The Core's own command path adds about 2–3 s.
The same reset also interrupts **every other customer** on the old and the
new node.

**Decision (proposed).** Keep the Core as the single source of truth, and
make a region switch a local operation on the phone. This is the model
used by WireGuard providers such as Mullvad:

1. **Direct AmneziaWG engine on the node (Agent).** The Agent drives
   `amneziawg-go` through the WireGuard UAPI and adds or removes one peer
   without `replace_peers`. 3x-ui stays available as an engine during the
   migration.
2. **Node-scoped revision sync (proto, Core, Agent).**
   - The Core records every desired-state change per node, with a
     node-scoped revision.
   - The Agent persists the desired state and reports two things
     separately: the revision it has durably stored (`durable_revision`,
     `SyncAck`) and, per peer, what the engine actually holds
     (`PeerApplyStatus`).
   - The Agent tracks failed peers and retries each one on its own.
   - Deltas are snapshot-consistent, generation-aware and idempotent,
     with a bounded full snapshot as fallback.
   - Revocation has its own priority path and is complete only when each
     node's engine confirms the removal.
3. **Fleet-wide installations (Core).**
   - Every eligible device is installed on every eligible fleet node.
   - Each device has one stable address per family, valid on every node.
4. **Local switching (Android).**
   - The app caches a signed-in, expiring network profile: device
     addresses plus the eligible nodes' endpoints and keys.
   - A switch reconfigures the tunnel at once.
   - The legacy `POST /api/v1/vpn/connect` stays as the fallback.

**What does not change:**
- existing REST endpoints, which only get additive changes;
- the mTLS trust model (ADR-0017);
- the rule that a node learns only its own peers (ADR-0019);
- reset-safe usage accounting (ADR-0021);
- the entitlement/revocation outbox (ADR-0016);
- 3x-ui provisioning for nodes and Agents that are not migrated.

**Targets** (measured, not promised; §12):
- a region switch on a ready fleet node completes with the handshake only, in
  under 1 s;
- an on-demand connect on an awg node takes ≤ 1.5 s;
- no existing session is reset by another customer's change;
- revocation is enforced on every online node within the agreed SLO.
  Offline nodes are shown as *revocation pending*.

**Phases** (detail in §13):

| Phase | Name | In short |
|---|---|---|
| 0 | Architecture and ADR | Owner decisions, ADR-0048, baseline metrics |
| 1 | Direct AWG engine | UAPI, live peer update, restart recovery, no-reset proof |
| 2 | Revision sync | Core → Agent versioned delta, snapshot, retry, reconciliation |
| 3 | Fleet-wide peers | Stable IP, eligibility reconciler, capacity test |
| 4 | Android | Cached profile, local region switching |
| 5 | Production | Test node group (several regions) → canary → node-by-node migration |

**Hard gate.** Phase 1 must prove on the pinned `amneziawg-go` build that
peer changes do not disturb other sessions. If the proof fails, the
rollout stops (§13, §17).

---

## 2. Existing architecture and verified bottlenecks

Everything in this section is **Verified** from code.

### 2.1 Connect and region switch today

| Step | Where | Verified behaviour |
|---|---|---|
| 1 | `internal/vpn/service.go` `Service.Connect` (line 167) | Same region and key: reuses the live peer (ADR-0028). Otherwise `provisioning.RequestRevoke` on the old peer (reason `moved`, lines 267–271, 334), then placement and `provisioning.CreatePeer`. The new peer is `provisioning` with generation 1 (`internal/provisioning/peers.go:280-283`). |
| 2 | `internal/provisioning/peers.go:219-225` | `vpn.provision_peer` job, queue `provisioning`, priority 40. Revoke jobs have priority 50 (`peers.go:228-234`). |
| 3 | `internal/platform/queue/runner.go`; `config.go:418` | The worker polls every `WORKER_POLL_INTERVAL` (default 1 s, minimum 50 ms). It claims by `priority DESC, run_at, id` (`queue/store.go:210,232`). |
| 4 | `internal/provisioning/commands.go:76-134` | `Mailbox.Execute`: node must have `stream_seen_at` within 90 s (`StreamFreshness`), inserts into `agent_commands`, polls the row every 150 ms, `CommandTimeout` 20 s. Offline: the job retries after 30 s (`jobs.go:110-113`). |
| 5 | `internal/app/nodegw/stream.go:29-38, 166-199` | The gateway claims pending commands every 250 ms (`dispatchInterval`), `claimBatch` 100, oldest first, only for nodes whose `vpn_node_status.stream_gateway` is this gateway. If the 64-entry send queue is full, the command is dropped and expires. |
| 6 | Agent `internal/config/config.go:56-60,159-160`; `internal/agent/agent.go:549-581` | The Agent gathers EnsurePeer/RevokePeer for `BATCH_WINDOW` (default 1 s, 0–5 s, at most 500 commands) and applies them in one `Engine.Apply`. |
| 7 | Agent `internal/engine/xuiengine.go`; Core ADR-0006 finding 6 | `engine.XUI` is the only engine. Every inbound client change makes 3x-ui reset **all** sessions of the inbound: 0–28 s on v3.10.0, about 15 s on v3.12.0. Xray also restarts within 30 s of a change. |
| 8 | `internal/provisioning/jobs.go` `handleProvision` | The peer becomes `active` when the Agent answers OK with `applied_generation ≥ generation`. A race with a revoke triggers a debounced `snapshot_superseded` reconcile. |
| 9 | Android `account/AccountRepository.kt:368-400,424-425` | The app sends `POST vpn/connect`, then polls `GET vpn/connections/{id}` every 1 s for up to 30 s, then builds and starts the tunnel. |
| 10 | Android `vpn/VpnController.kt:162-183` | `selectLocation` cancels the running connect and calls `runConnect()` again. **Every switch is a full connect.** No other region's config is held. |

Breakdown: the Core and Agent part is about 2–3 s. It is made of the
worker poll (≤ 1 s), gateway dispatch (≤ 250 ms), result polling (≤ 150 ms),
the Agent batch window (1 s) and the app poll (≤ 1 s). The data-plane part
is the 3x-ui reset, about 15 s, during which WireGuard retries the handshake
every 5 s.

### 2.2 Verified facts the design depends on

**Core: peers and scheduling**
- **`vpn_peers`** (`migrations/00013_provisioning.sql:73-117`, `00023`,
  `00024`):
  - one row per peer, with `node_id`, `engine_id`, `pool_id`, `address`
    (IPv4 /32), `address_v6`;
  - `status ∈ {provisioning, active, revoking, revoked, failed}`;
  - `generation ≥ 1`, `applied_generation ≤ generation`;
  - `last_used_at`.
  - `vpn_peers_one_live_per_device_uq` is `UNIQUE (device_id) WHERE status
    IN ('provisioning','active')`, so **a device has at most one live peer,
    and therefore one node**.
- **Generation:** it increases with every desired-state change and fences
  commands on the Agent (`00013:5-7`, `agent.proto:113-115`).
  `RequestRevoke` bumps it (`peers.go:296`).
- **Node capacity:** `vpn_nodes.max_peers` CHECK is **1..20000**. Migration
  00013 lowered it from 100000 so that a full `Reconcile` fits in the
  4 MiB gRPC message (`00013:37-40`; `commands.go:34` `MaxMessageBytes =
  4<<20`; `nodegw.go:142-143`).

**Core: addresses and accounting**
- **IPAM:** pools are per (node, engine, family) (`ip_pools`, `UNIQUE
  (node_id, engine_id, family)`). Addresses live on `vpn_peers`.
  `ipam.Allocate` takes the lowest free address. Revoked addresses are
  quarantined for 24 h (`internal/ipam/ipam.go:36, 412-472`). **No address
  is stable across nodes today.**
- **Sessions and usage** are keyed by `peer_id`:
  - `vpn_sessions.peer_id` has one open session per peer;
  - `usage_counters` has PK `peer_id`;
  - `usage_ledger` has `UNIQUE (peer_id, epoch, sequence)`.

  The epoch increases when counters restart, and a lower epoch is ignored
  (ADR-0021).

**Core: revocation and reconcile**
- **Revocation:**
  - **Revocation outbox (ADR-0016):** a change and its `vpn.revoke_peers`
    job are written in the same transaction (priority 50, 100 attempts).
    Writers:
    - subscription suspend and end (`subscriptions.go:434,464`);
    - bandwidth limit (`usage.go:348`);
    - device key rotation, device removal, account suspend and account
      delete (`devices.go:548,577,681,701`).
  - **Expiry** has a per-subscription job and a 5-minute sweep.
  - **Decommission** revokes peers directly, without the queue
    (`nodes/decommission.go:103`, `provisioning/retire.go:63`).
- **Reconcile:**
  - `vpn.reconcile_node` has priority 20 and a 10 s debounce
    (`jobs.go:460`).
  - A periodic reconcile runs every 15 min (`jobs.go:496`) for nodes with
    `peers.v1` and a fresh stream.
  - Triggers: `agent_connected`, `engine_restarted`, `peer_drift`,
    `node_recovered`, `node_re_enrolled`, `admin`, `snapshot_superseded`
    (`outbox.go:108-120`).
  - It sends the **full desired set** in one message with a UUIDv7
    `snapshot_id` (`jobs.go:329-456`). There is no revision and no delta.

**Core: gateway and node data**
- **Gateway HA:**
  - The gateway that last opened a node's stream wins: it writes
    `vpn_node_status.stream_gateway` and `stream_seen_at`
    (`stream.go:93-128`).
  - A refresh every 20 s closes streams that another gateway took over.
  - **No LISTEN/NOTIFY exists anywhere in the Go code.** The queue and
    the mailbox both poll.
- **Node status and engine data:**
  - `vpn_node_status` holds health, `agent_version`, `capabilities`
    (`peers.v1`, `engines.v1`, `engine_settings.v1`), system info and the
    stream marker.
  - Engines are in `vpn_node_engines`, PK (node_id, engine_id), with
    `kind` CHECK `'amneziawg'`, key, port, subnets and params.
  - There is **no sync or revision column**, and the node page shows no
    stream or sync state (`internal/nodes/nodes.go:189-201`,
    `web/src/pages/admin/Node.tsx`).

**Core: client configuration and keys**
- **Client config** (`internal/vpn/config.go`, `config/vpn.go`):
  - `VPN_CLIENT_DNS` defaults to 1.1.1.1 and 1.0.0.1, at most 4 servers;
  - `VPN_CLIENT_MTU` is 1280 (1280–1420);
  - `VPN_CLIENT_KEEPALIVE` is 25.
- **Device keys (ADR-0034):**
  - The Core can generate and seal a device key; the dashboard always
    does this.
  - An app may bring its own key, whose private key then never reaches the
    Core. **The Android app always brings its own** (§2.4).

**Core: existing metrics**
- `routevpn_vpn_peer_transitions_total{status}`
- `routevpn_vpn_agent_commands_total{kind,outcome}`
- `routevpn_nodegw_*`
- `routevpn_jobs_*`
- `routevpn_retention_deleted_total{table}`

### 2.3 Verified Agent facts (`routevpn-agent` @ `b4ad453`)

- **No `CLAUDE.md` or `AGENTS.md` exists in the Agent repository.** Its
  rules are in `docs/testing.md`:
  - `make test`, `make test-xui`, `make test-e2e`;
  - static checks `make vet staticcheck golangci-lint vuln fmt-check
    tidy-check proto-check shellcheck`;
  - `make proto-sync-check`;
  - install.sh changes are tried on a throwaway VM, and a second run must
    change nothing.
- **Store:** one bbolt file `STATE_DIR/agent.db` (default
  `/var/lib/routevpn-agent`, mode 0600, JSON values).
  - Buckets:
    - `applied` {gen, engine, at};
    - `tombstones` {gen, at}, 30-day retention, pruned hourly;
    - `usage` {epoch, seq, rx, tx, reported};
    - `meta`;
    - `engines` (ADR-0035).
  - Every write is a synchronous bbolt transaction with fsync (default
    `NoSync=false`).
  - `SetApplied` and `Revoke` finish **before** the OK result is sent
    (`commands.go:248-275`, `batch.go:191-208`).
  - A failed `NewUsageEpoch` is only logged.
- **The replay cache is in memory only** (`commands.go:35-56`, 10 min). It
  is lost on restart.
- **Generation fencing:**
  - `EnsurePeer` with `gen ≤ tombstone` or `gen < applied` is ignored and
    answered OK with the current generation (`commands.go:223-233`).
  - **`RevokePeer` does not compare against the applied generation.** An
    older revoke still removes the peer; only the tombstone never lowers
    (`commands.go:256-276`, `store.go:149-167`).
  - `Reconcile` skips desired peers at or below their tombstone.
- **Startup:** the Agent does **not** restore peers from its store. The
  peers live in 3x-ui, and the store only fences and tracks them
  (`store.go:3-4`). Reconcile is driven by the Core (`agent_connected`).
- **Restart detection:** `observeRestart` detects Xray restarts from
  uptime. It sends `EngineRestarted{counter_epoch}` and runs a drift check
  (`agent.go:583-637`).
- **Drift:** `driftLoop` runs every `DRIFT_INTERVAL` (default 5 min). It
  reports `PeerDrift{peer_ids}` (at most 1000) and does not repair.
- **`Engine` interface** (`commands.go:20-33`): `Inspect`, `Ensure`,
  `Remove`, `Reconcile`, `Apply`, `Clients`, `Handshakes`, `SetEngine`,
  `PrivateKey`. `engine.XUI` is the only implementation. There is no UAPI
  or wgctrl code.
- **Capabilities** go in every `HeartbeatRequest`: `peers.v1`,
  `engines.v1`, and `engine_settings.v1` when a sealing key exists. The
  stream itself carries no hello.
- **Stream:** reconnect backoff runs from 1 s up to 1 min with ±20 %
  jitter. The heartbeat starts at 15 s and follows the Core's interval
  (`nodes.HeartbeatInterval` = 15 s).
- **install.sh:**
  - Flags: `--core`, `--ca-file`, `--server-name`, `--token-file`,
    `--engines`, `--panel-url`, `--panel-server-name`, `--panel-ca-file`,
    `--reconfigure`, `--secure-panel`, `--install-xui`, `--inbound`,
    `--open-firewall`, `--uninstall`.
  - The Agent runs as `routevpn-agent` with an **empty
    `CapabilityBoundingSet`**, `PrivateDevices=yes` and
    `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`. As deployed today,
    it cannot create or configure a WireGuard interface.
- **Pinned AmneziaWG in tests:** `amneziawg-go` v3.1.20261116 (@08fe3d3)
  and `amneziawg-tools` v3.1.20260812 (@ee0f0a9) (`test/awg/image.sh`).
  These are clients only; they are used in `test/e2e` through `e2e.yml`.
- **IPv6, MTU and DNS:**
  - Peers may carry one /128 next to the /32.
  - MTU and DNS are not handled by the Agent.

### 2.4 Verified Android facts (`routevpn-android` @ `04eca01`, v1.1.3)

- **Repository rules (`CLAUDE.md`):**
  - keep the AmneziaWG engine and the JNI ABI;
  - put RouteVPN logic in new classes;
  - every connect or disconnect goes through `TunnelManager.setTunnelState`;
  - never log keys or configs;
  - minSdk 21 stays;
  - dependencies only through `libs.versions.toml`.
- **Keys** (`account/store/DeviceKeyStore.kt`):
  - The key pair is generated on the phone.
  - The private key is sealed with Android Keystore AES-GCM on API ≥ 23,
    and **unsealed on API 21–22** (`UnencryptedSecretBox`).
  - Only the public key is sent.
  - `RouteConfig.withPrivateKey` inserts the local key.
- **Saved config:** the tunnel config, private key included, is written
  by `FileConfigStore` to the app's private `filesDir/<name>.conf`,
  **unencrypted** (upstream behaviour).
- **Regions:** `GET vpn/servers` is kept in memory only and reloaded at
  most every 30 s while the screen is visible. Only the selected region is
  persisted (DataStore `selected_location`).
- **Background work:** no WorkManager, no FCM or push, no Room. Network
  changes trigger a down/up reconnect.
- **Engine:** `RouteTunnel.save` calls `setTunnelConfig` on the running
  tunnel, and the engine switches to the new config.
- **Mock backend:** `MockBackendInterceptor` serves debug builds without
  `API_BASE_URL`.

---

## 3. Final target architecture

### 3.1 Principles (all proposed changes must keep these)

1. **The Core is the single source of truth.** PostgreSQL holds the
   desired state. Agents and apps hold caches derived from it, with a
   revision.
2. **A node learns only its own peers** (ADR-0019). Deltas and snapshots
   are built for one node and sent only on that node's mTLS stream.
3. **Desired state converges idempotently.** Every operation carries a
   generation and is safe to repeat. Older generations never overwrite
   newer ones.
4. **Enforcement before convenience.** Revocation outranks provisioning
   everywhere: queue, delta order and Agent apply order. It is acknowledged
   per node, and an unacknowledged revocation is visible.
5. **Mixed fleet.** Nodes without the new capability, and every 3x-ui
   engine, keep the current mailbox and `Reconcile` path unchanged.
6. **Additive only:** REST v1, proto v1 and expand/contract migrations.

### 3.2 Components (target)

| Component | Role in the target | Status |
|---|---|---|
| Core API | Unchanged connect path, plus `GET /api/v1/devices/{deviceID}/network` (the profile). | Proposed addition |
| Core worker | Eligibility reconciler writes installations and node changes. Revocation outbox unchanged. | Proposed addition |
| Core node gateway | Sends deltas and snapshots to sync-capable nodes, records acknowledgements, keeps the mailbox for other nodes. | Proposed addition |
| PostgreSQL | `vpn_peers` (installations), node change log, node sync state, device addresses. | Proposed schema (§5) |
| Agent | Durable desired state, revision cursor, per-peer apply state, awg engine via UAPI. | Proposed |
| `amneziawg-go` on node | Data plane, one interface per engine, separate systemd unit. | Proposed |
| Android app | Cached profile, local switching, legacy fallback. | Proposed |

### 3.3 The two paths during migration

| Node kind | Command path | Peers per device |
|---|---|---|
| 3x-ui engine, or Agent without `peersync.v1` | **Existing**: `agent_commands` mailbox, `EnsurePeer`/`RevokePeer`/`Reconcile`. | One live peer on one node (existing index). |
| awg engine with `peersync.v1` | **New**: node revision sync (§8). | One live peer per device until Phase 3. |
| awg engine with `peersync.v1` and `fleet_address.v1` (Phase 3) | Node revision sync. | One installation per eligible fleet node. |

---

## 4. Diagrams

### 4.1 Today: region switch (verified)

```mermaid
sequenceDiagram
    autonumber
    participant App as Android app
    participant API as Core API
    participant DB as PostgreSQL
    participant W as Worker
    participant GW as Node gateway
    participant AG as Agent (India)
    participant X as 3x-ui / Xray
    App->>API: POST /api/v1/vpn/connect {device_id, region_code=in}
    API->>DB: RequestRevoke(old peer) + CreatePeer(new, provisioning) + jobs
    API-->>App: connection (provisioning)
    loop every 1 s, up to 30 s
        App->>API: GET /api/v1/vpn/connections/{id}
    end
    W->>DB: poll queue (≤1 s), insert agent_commands(ensure_peer)
    GW->>DB: claim commands (every 250 ms)
    GW->>AG: EnsurePeer (stream)
    AG->>AG: batch window (1 s)
    AG->>X: add client (3x-ui API)
    X-->>X: replace_peers: all sessions on inbound reset (~15 s)
    AG-->>GW: CommandResult OK (applied_generation)
    W->>DB: poll result (150 ms) → peer active
    App->>App: start tunnel, handshake retried until 3x-ui settles
```

### 4.2 Target: components

```mermaid
flowchart LR
    subgraph Core["RouteVPN Core (truth)"]
        API[API] --> DB[(PostgreSQL:<br/>vpn_peers installations<br/>vpn_node_changes<br/>vpn_node_sync<br/>device_addresses)]
        WK[Worker: eligibility reconciler<br/>+ revocation outbox] --> DB
        GW[Node gateway:<br/>delta / snapshot builder] --> DB
    end
    subgraph Node["Each fleet node"]
        AG[Agent: bbolt desired state,<br/>cursor, per-peer apply state] -->|UAPI set, no replace_peers| AWG[amneziawg-go<br/>rvawg0]
        NFT[nftables: NAT + egress blocks]
    end
    GW <-->|mTLS gRPC stream:<br/>PeerSync / SyncAck / PeerApplyStatus| AG
    APP[Android app:<br/>cached network profile] -->|GET /devices/id/network| API
    APP -->|AmneziaWG handshake| AWG
```

### 4.3 Target: change propagation

```mermaid
sequenceDiagram
    autonumber
    participant SVC as Core service (tx)
    participant DB as PostgreSQL
    participant GW as Gateway holding node N
    participant AG as Agent N
    participant E as amneziawg-go
    SVC->>DB: BEGIN; update vpn_peers (generation+1);<br/>bump vpn_node_sync(N).desired_revision;<br/>insert vpn_node_changes(N, rev, peer, gen, kind); COMMIT
    GW->>DB: wake-up tick (≤250 ms) sees desired > sent for its node
    GW->>DB: REPEATABLE READ: read rev range + peer state
    GW->>AG: PeerSync{node, from, to, upserts, removes, priority}
    AG->>AG: persist desired state + cursor (fsync)
    AG-->>GW: SyncAck{node, durable_revision = to}  (durable receipt only)
    GW->>DB: durable_revision = to
    AG->>E: UAPI set in bounded batches (removes first, then upserts)
    AG->>E: UAPI get: verify each peer
    AG-->>GW: Event PeerApplyStatus{peer, generation, op, ok/failed}
    GW->>DB: peer applied_generation / status; failures
```

`SyncAck` and `PeerApplyStatus` are two separate messages. The first says
"stored durably"; the second says "the engine has it". Only the second
activates or revokes a peer (§8.4).

### 4.4 Target: region switch on the phone

```mermaid
sequenceDiagram
    autonumber
    participant U as User
    participant App as Android app
    participant E as AWG engine (phone)
    participant N as India fleet node
    participant API as Core API
    U->>App: select India
    App->>App: profile valid? pick ready India node by weight
    App->>E: setTunnelConfig(endpoint, server key, params; same address)
    E->>N: handshake (peer already installed)
    N-->>E: handshake response (< 1 s target)
    Note over App: no handshake in 3 s → next node → refresh profile → legacy POST /vpn/connect
```

### 4.5 Target: revocation

```mermaid
flowchart TD
    A[Entitlement change in tx:<br/>suspend / expire / bandwidth / device removed] --> B[vpn.revoke_peers outbox job<br/>priority 50, existing]
    B --> C[RequestRevoke each installation:<br/>status revoking, generation+1]
    C --> D[vpn_node_changes kind=remove, priority=high<br/>per affected node]
    D --> E{node stream open?}
    E -- yes --> F[gateway sends removes first,<br/>separate from bulk upserts]
    F --> G[Agent: persist tombstone, SyncAck,<br/>UAPI remove, verify, PeerApplyStatus]
    G --> H[peer revoked when its node reports<br/>the remove applied; sessions closed]
    E -- no --> I[revocation pending on dashboard,<br/>alert after SLO]
    I --> J[on reconnect: removes sent first,<br/>before any upsert]
    J --> G
```

---

## 5. Core database schema changes

All changes are **Proposed**. They use new migrations starting at
`00048` (00047 is the node engine backend of Phase 1; 00048 holds §5.1,
§5.2 and the `vpn_peers` apply-error columns), expand/contract
only, with named constraints. The application role `routevpn_app` gets
least privilege (ADR-0022). Every change is documented in
`docs/database/schema-reference.md`. No merged migration is edited.

### 5.1 Node sync state: `vpn_node_sync` (new table, expand)

The review suggested columns on `vpn_nodes`. A separate table is chosen
for two reasons:
- `vpn_nodes` is operator-edited configuration, while sync state changes
  many times a second;
- keeping them apart avoids row-lock contention with admin edits and
  `updated_at` churn.

The same reasoning already separates `vpn_node_status` from `vpn_nodes`.

| Column | Type | Meaning |
|---|---|---|
| `node_id` | uuid PK, FK `vpn_nodes` | |
| `desired_revision` | bigint NOT NULL DEFAULT 0 | Node-scoped. +1 for every change that affects this node. |
| `sent_revision` | bigint NOT NULL DEFAULT 0 | Highest revision sent on the current stream. Reset on stream open. |
| `durable_revision` | bigint NOT NULL DEFAULT 0 | Highest contiguous revision whose desired state the Agent has **durably stored** (a durable receipt, §8.4). It says nothing about the engine. |
| `snapshot_revision` | bigint NOT NULL DEFAULT 0 | Revision of the last full snapshot the Agent durably stored. |
| `snapshot_id` | uuid NULL | ID of the snapshot in progress or last completed (§8.5). |
| `snapshot_target_revision` | bigint NULL | Revision that `snapshot_id` was built at. |
| `last_full_reason` | text NULL, CHECK | `cursor_unknown`, `cursor_pruned`, `node_mismatch`, `agent_request`, `admin`. |
| `last_full_at`, `last_ack_at` | timestamptz NULL | |
| `updated_at` | timestamptz | |

Constraints:
- `durable_revision ≤ desired_revision`;
- `sent_revision ≤ desired_revision`.

A row is created when a node first reports `peersync.v1`. Old nodes never
get a row, and so stay on the mailbox path.

**Two kinds of progress.** They are tracked separately:

| Question | Where | Meaning |
|---|---|---|
| Has the node *received and stored* the change? | `vpn_node_sync.durable_revision` | Durable receipt. |
| Does the *engine* have the peer? | `vpn_peers.applied_generation`, `status`, `last_apply_error` per installation | Engine apply, from `PeerApplyStatus` (§7). |

The name `applied_revision` (used in both source documents) is not used,
because the Agent's cursor proves storage, not engine application.

**Why node-scoped.** A change to another node must not make this node
look out of sync. Receipt lag is `desired − durable` for this node only.
Apply lag is the number and age of this node's installations whose
`applied_generation < generation`. A global sequence (§5.2) is kept for
ordering and audit, but it is never used as a node's cursor.

### 5.2 Node change log: `vpn_node_changes` (new table, append-only)

| Column | Type | Meaning |
|---|---|---|
| `id` | bigint identity PK | Global, increasing, for audit and ordering only. |
| `node_id` | uuid NOT NULL FK | |
| `revision` | bigint NOT NULL | Node-scoped. UNIQUE (`node_id`, `revision`). |
| `peer_id` | uuid NOT NULL | Installation (`vpn_peers.id`). |
| `generation` | bigint NOT NULL | Peer generation after the change. |
| `kind` | text CHECK (`upsert`, `remove`) | Intended effect on the node. |
| `priority` | smallint CHECK (0, 1) | 1 is enforcement (revoke, expire, suspend, bandwidth, device removal). |
| `created_at` | timestamptz DEFAULT now() | |

Rules:
- **Insert-only.** `routevpn_app` gets SELECT, INSERT and DELETE (for
  retention), and UPDATE only on the sealer's columns `revision` and
  `sealed_at` (column privileges, 00048). Every other column is fixed once
  written.
- **Indexes:** unique (`node_id`, `revision`) for sealed rows; (`node_id`,
  `id`) for pending rows; `created_at` for retention.
- **The log carries identities and generations, not peer data.** The
  peer's state is always read from `vpn_peers` inside the delta's snapshot
  (§8.2), so no key material is duplicated.

**Writing a change (superseded, see the next paragraph).** The proposal
below wrote the change in the same transaction as the `vpn_peers` update,
in `internal/provisioning` service code, not in a trigger:

```sql
UPDATE vpn_node_sync
   SET desired_revision = desired_revision + 1
 WHERE node_id = $1
RETURNING desired_revision;

INSERT INTO vpn_node_changes (node_id, revision, peer_id, generation, kind, priority)
VALUES ($1, $rev, $2, $3, $4, $5);
```

The row lock on `vpn_node_sync` serialises revisions per node. Revisions
are therefore gap-free per node and committed in order. Contention is per
node, not global.

**Decided instead (ADR-0048 decision 25, step 2A).** Several transactions
change peers on more than one node: a connect that moves a device revokes
on one node and creates on another, the idle sweep and the revocation
outbox work across nodes. Taking `vpn_node_sync` row locks inside them, in
no fixed order, can deadlock. So:
- the writer (still in `internal/provisioning`, same transaction as the
  `vpn_peers` change) only **inserts** a pending row with `revision` NULL,
  and only for nodes that have a `vpn_node_sync` row; it takes no lock on
  `vpn_node_sync`, and a rolled-back savepoint takes its row with it;
- a **sealer** (`SealChanges`, used by the gateway in Phase 2B) assigns the
  revisions in its own short transaction holding that one node's
  `vpn_node_sync` row lock: `desired_revision + 1 …` to the node's pending
  rows in `id` order, then bumps `desired_revision`.

Revisions stay gap-free per node and are assigned in id (insert) order
within a seal batch; the sealer sees committed rows only, so a writer that
commits after a seal is sealed in a later batch. Two changes of one peer are ordered by
the peer's generation, which the Agent fences on.

### 5.3 Installations: `vpn_peers` (expand, then contract)

`vpn_peers` stays the per-(device, node, engine) entity, so sessions,
usage, peer events and the admin peer pages keep working unchanged.

1. **Expand (migration A):** add the following.
   - `scope text NOT NULL DEFAULT 'session'`, CHECK (`session`, `fleet`).
     `session` is today's one-live-peer behaviour.
   - `last_apply_error text NULL` (≤ 500) and `apply_failed_at
     timestamptz NULL`. These record the Agent-reported per-peer failure
     for display. The existing `last_error` keeps its meaning.
   - A new partial unique index
     `vpn_peers_one_live_per_device_node_engine_uq` on (`device_id`,
     `node_id`, `engine_id`) WHERE status IN (`provisioning`, `active`)
     AND scope = `fleet`.
   - The old `vpn_peers_one_live_per_device_uq` is **narrowed**:
     - created anew as `vpn_peers_one_live_session_per_device_uq` WHERE
       status IN (…) AND scope = `session`, with `CREATE UNIQUE INDEX
       CONCURRENTLY` in its own migration;
     - the old index is dropped only after the new one is valid.

     Until then, both apply and no `fleet` row exists.
2. **Code switch:** a release writes `fleet` rows only for sync-capable,
   fleet-addressed nodes.
3. **Contract:** nothing to drop. `session` stays for 3x-ui engines for as
   long as they exist.

**Rejected:** a separate `vpn_installations` table. It would duplicate the
peer state machine, sessions, usage and events, which are all keyed by
`peer_id`.

### 5.4 Stable device addresses: `device_addresses` (new table)

| Column | Type | Meaning |
|---|---|---|
| `device_id` | uuid FK `devices` | |
| `family` | smallint CHECK (4, 6) | PK (`device_id`, `family`). |
| `address` | inet | IPv4 /32 or IPv6 /128 from the fleet pool. |
| `allocated_at`, `released_at` | timestamptz | |

Rules:
- UNIQUE `address` WHERE `released_at IS NULL`.
- A released address stays quarantined for the existing 24 h
  (`ipam.Quarantine`) before reuse.
- **Fleet ranges** come from configuration (`VPN_FLEET_IPV4_CIDR`,
  `VPN_FLEET_IPV6_CIDR`, both proposed, §18 decision 7). Changing them is
  an operator action, never automatic.
- `vpn_peers.address` and `address_v6` of a `fleet` installation equal
  the device address.
- `vpn_peers_live_address_uq` (`pool_id`, `address`) must **not** apply to
  `fleet` rows, because the same address is live on many nodes. It is
  narrowed to `scope = 'session'` in the same expand step as 5.3.
- Per-node pools (ADR-0030) remain for 3x-ui engines.

#### 5.4.1 Fleet pool model: decided before Phase 3 starts

**Verified constraints:**
- `vpn_peers.pool_id` is `NOT NULL REFERENCES ip_pools (id)`
  (`00013:79`).
- `ip_pools.node_id` is per node, with `UNIQUE (node_id, engine_id,
  family)`.
- `ipam.Allocate` reserves the network address, the first host (server)
  and the last IPv4 host (probe) per pool.

Two models are possible. **One of them must be chosen, recorded in
ADR-0048 and approved before any Phase 3 migration is written** (§18
decision 15; Phase 3 entry gate, §13).

| | A: `ip_pools.node_id` nullable | B: separate fleet pool |
|---|---|---|
| Schema | `ip_pools.node_id` becomes NULL-able with a CHECK that only fleet pools have NULL; a partial unique index for one fleet pool per family (NULLs are distinct in `UNIQUE (node_id, engine_id, family)`). | New `vpn_fleet_pools (id, family, cidr)`. `vpn_peers.pool_id` becomes NULL-able with a CHECK: `scope = 'fleet'` ⇔ `pool_id IS NULL` and `fleet_pool_id IS NOT NULL`. |
| `vpn_peers` FK | Unchanged (`pool_id` → fleet row). | New nullable `fleet_pool_id`. |
| Code reuse | `ipam.Allocate` reused, but every query that joins `ip_pools` to `vpn_nodes` or filters by `node_id` must handle NULL (pool admin pages, node setup, decommission, `pool_released_idx`). | Per-node IPAM untouched. Fleet allocation is new code in `internal/ipam` working on `device_addresses`. |
| Meaning | Mixes a device attribute (fleet address) into a node table. | The address belongs to the device, the pool to the fleet. |
| Risk | Higher: NULL in a column that existing code assumes is set. | Lower for existing paths; one more table. |
| Rollback | Down needs all fleet pools gone. | Down needs all fleet rows gone; per-node data never touched. |

**Recommendation: B.** It keeps the 3x-ui path's IPAM exactly as it is,
which is a stated requirement ("preserve the existing 3x-ui provisioning
path"). The server and probe addresses of the fleet subnet are reserved
the same way as today, once per fleet pool instead of per node.

### 5.5 Revocation acknowledgement

No new table is needed. A peer is `revoked` only when its node reports
that the **engine** has removed it (`PeerApplyStatus` for the remove at
that generation, §8.4). A durable receipt (`SyncAck`) is not enough,
because the peer could still pass traffic. Today `markRevoked` runs after
the command result in the same way. For a device or subscription:

> *revocation complete* = no installation of it is in `revoking`.

This is queryable from `vpn_peers`. The dashboard shows *revocation
pending* per node and per device (§12).

### 5.6 Capacity

Fleet installations make the number of peers on a node equal to the
number of eligible devices, not the number of connected devices.

- **Expand migration:** raise `vpn_nodes_max_peers_range` to 1..65536
  for nodes on the new path (the pinned engine's per-interface limit,
  ADR-0048 decision 19).
- **Reason:** snapshots are chunked (§8.5), so the 4 MiB single-message
  limit that motivated 20000 no longer applies there.
- **3x-ui nodes keep 20000.** This is enforced in the service layer by
  engine kind, because a CHECK cannot see the engine.
- The final limit comes from the Phase 1 scale test (§15).

### 5.7 Rollback of schema

Every migration has a Down. Downs of the expand steps are safe only
before `fleet` rows exist. After that, rollback is done by switching the
nodes back (§16), not by running Down. The Down refuses (fails) while
`fleet` rows exist, so data cannot be lost silently.

---

## 6. Agent local state and reconciliation

All **Proposed**, in `routevpn-agent`. The existing store
(`internal/store`, bbolt, fsync per transaction) is extended. There is no
new dependency.

### 6.1 New buckets

| Bucket | Key | Value |
|---|---|---|
| `sync` | `cursor` | `{node_id, durable_revision, snapshot_revision, protocol, updated_at}` |
| `desired` | `peer_id` | `{generation, public_key, allowed_ips, engine_id, updated_at}`: the node's desired peers, written **before** the ack. |
| `peerstate` | `peer_id` | `{desired_generation, applied_generation, op: upsert\|remove, status: pending\|applied\|failed, last_error, retryable, attempts, retry_after, reported}` |
| `staging` | `snapshot_id` → chunks | Chunks of an incoming snapshot (§8.5). Kept across a stream break so a retry with the **same** `snapshot_id` resumes; deleted after commit, or when a snapshot with a different ID begins. |

The existing `applied`, `tombstones`, `usage`, `meta` and `engines`
buckets keep their meaning. `tombstones` becomes authoritative for
removals on the new path too.

### 6.2 Rules

1. **Persist before ack.** A `SyncAck` for revision R is sent only after
   two writes have committed (fsync): the desired state for ≤ R and the
   cursor R. An operation that cannot be recovered after a crash is never
   acknowledged.
2. **Durable receipt and engine apply are separate messages.**
   - `SyncAck{durable_revision = R}` means only "the desired state through
     R is stored and will survive a crash". It is sent right after the
     fsync, **before** the engine is touched, so a slow engine never holds
     the cursor back.
   - Engine results are sent separately, as `PeerApplyStatus` events
     (§7), one result per peer and generation, after the engine change has
     been verified (rule 7).
   - Only a `PeerApplyStatus` result moves an installation to `active` or
     `revoked` in the Core.
   - A peer whose engine apply failed stays in `peerstate` as `failed`
     until it succeeds or is removed from the desired state.
3. **Per-peer retry.**
   - A retry loop applies only failed peers, with exponential backoff and
     full jitter, from 1 s up to 5 min.
   - Each outcome is sent as a `PeerApplyStatus` event. It never replays
     the whole delta and never needs a new revision.
   - Results not yet delivered are marked `reported = false` and resent
     when the stream reopens, as `resendUsage` does today for usage
     (`agent.go:519-523`). The Core applies them idempotently: a result
     never lowers `applied_generation`.
4. **Generation fencing:**
   - An upsert with `generation ≤ tombstone` or `< desired.generation` is
     ignored (existing rule).
   - **New:** a remove with `generation < desired.generation` is also
     ignored. This closes the verified gap in which an older `RevokePeer`
     can delete a newer re-created peer (§2.3). The same check is added to
     the legacy `RevokePeer` handler behind the capability, so both paths
     agree.
5. **Revocation is applied first.** Inside one delta, removes are applied
   before upserts. A delta with `priority = 1` bypasses `BATCH_WINDOW`.
6. **Tombstones** keep 30 days (existing). On the new path the Core
   never sends a removed peer again at an older generation, because the
   change log carries the generation. The tombstone is a second fence
   against stale snapshots.
7. **No assumed atomicity in the engine.**
   - The design does **not** assume that one UAPI `set` with many peers is
     applied atomically. That is unproven for the pinned `amneziawg-go`
     and is measured in Phase 1 (§15.2 test 9).
   - Changes are sent in bounded batches (batch size set from the Phase 1
     results). Removes go first.
   - After each batch the Agent reads the engine state back with UAPI
     `get` and compares it per peer with `desired`. Each peer is reported
     `applied` or `failed` from what the engine actually holds, not from
     whether the `set` call returned OK.
   - A partial application (some peers in, some not, or a `set` that
     failed half way) is therefore harmless. The missing peers are simply
     `failed` and go through rule 3.
   - Correctness depends only on per-peer idempotent operations and this
     read-back, never on all-or-nothing behaviour.

### 6.3 Startup and crash recovery (awg engine)

1. Open the store. Load the cursor, the `desired` set and `peerstate`.
2. Bring up or inspect the engine:
   - `Inspect` checks interface, port, key and params, using the engine
     settings from the `engines` bucket (ADR-0035).
3. **Local reconcile.** Make the engine's peers equal to `desired`, with
   tombstones applied:
   - UAPI add for missing peers;
   - UAPI remove for extra peers;
   - no `replace_peers`;
   - bounded batches with read-back verification (§6.2 rule 7).

   This restores service without waiting for the Core, which matters
   because the Core may be unreachable.
4. Open the stream, then send a heartbeat with capabilities and the sync
   status (`durable_revision`, `snapshot_revision`, failed count).
5. The Core resumes from `durable_revision + 1`, or sends a snapshot
   (§8.3).
6. Unreported `PeerApplyStatus` results are resent (§6.2 rule 3).

**Independent engine restart:** the Agent detects it, reloads the engine
settings, re-applies `desired` (step 3), opens a new usage epoch
(`NewUsageEpoch`) and reports `EngineRestarted` (existing event).

**3x-ui engine:** keeps today's behaviour. Its peers live in 3x-ui, and
the Core drives the reconcile.

### 6.4 Drift (awg)

- `driftLoop` compares `desired` with the engine (UAPI `get`).
- **Proposed change:** on the awg engine the Agent **repairs** drift
  locally, then reports it. Today it only reports; the 3x-ui behaviour is
  kept, because a repair there would reset the inbound.

---

## 7. gRPC protocol changes

All **Proposed**, additive within `routevpn.agent.v1`:
- new field numbers only, never reused;
- `make proto` and `make proto-check` (buf lint and breaking);
- the generated code in `api/gen/go` is never edited by hand;
- the Agent repository's copy is checked with `make proto-sync-check`.

The highest numbers used today are:
- `ConnectRequest` 2;
- `ConnectResponse` 14 (the command oneof uses 10–14);
- `Event` oneof 4;
- `HeartbeatRequest` 10;
- `Peer` 5;
- `CommandResult` oneof 10–14.

| Change | Fields (proposed) | Why |
|---|---|---|
| Capability strings | `peersync.v1`, `fleet_address.v1`, `engine.awg.v1` (in the existing `HeartbeatRequest.capabilities`) | Selects the new path per node. Without them, nothing changes for that node. |
| `HeartbeatRequest.sync = 11` | `SyncStatus{durable_revision=1, snapshot_revision=2, failed_peers=3, pending_peers=4, node_id=5}` | Cursor and health on every heartbeat, and after a restart. |
| `HostInfo` additions | `engine_backend = 8`, `awg_version = 9` | Node page and readiness (§12). |
| `ConnectResponse.peer_sync = 15` (command oneof) | `PeerSync{node_id=1, mode=2 (DELTA\|SNAPSHOT_BEGIN\|SNAPSHOT_CHUNK\|SNAPSHOT_END), from_revision=3, to_revision=4, snapshot_id=5, chunk_index=6, chunk_count=7, repeated Peer upsert=8, repeated PeerRemove remove=9, priority=10, protocol=11}` | Delta and chunked snapshot. Reuses the existing `Peer` (generation=4). |
| New `PeerRemove` | `peer_id=1, generation=2` | A generation-aware remove (§6.2 rule 4). |
| `CommandResult.result` oneof `peer_sync = 15` | `SyncAck{node_id=1, durable_revision=2, snapshot_id=3, chunks_stored=4}` | **Durable receipt only**: sent after the fsync, before any engine change. Carries no per-peer result. `chunks_stored` lets a retried snapshot resume (§8.5). |
| New `PeerApplyResult` | `peer_id=1, generation=2, op=3 (UPSERT\|REMOVE), ok=4, retryable=5, reason=6` | Engine outcome for one peer at one generation, from read-back verification (§6.2 rule 7). Separates retryable from permanent failures. `reason` is a short code, never key material. |
| `Event` oneof `peer_apply = 5` | `PeerApplyStatus{node_id=1, repeated PeerApplyResult results=2}` | **Engine apply results**, for first applies and retries alike. A separate event from `SyncAck`, so storage and engine progress are never confused. |
| `Event` oneof `sync_request = 6` | `SyncRequest{reason=1}` | The Agent asks for a snapshot, for example after a corrupt store. |

**Transport.** These messages travel as commands and results on the
existing `Connect` stream. That stream is already mTLS-authenticated, and
the node identity is bound to its certificate (ADR-0017). There is no new
channel, port or token.

**Message size and validation.**
- Every message stays under `MaxMessageBytes` (4 MiB) by chunking.
- The Agent rejects a `PeerSync` whose `node_id` is not its own, with
  `INVALID_ARGUMENT`.
- The gateway also never builds one for another node.

**Command durability (open point).** `PeerSync` messages are generated by
the gateway from the change log, not inserted into `agent_commands`. The
change log itself is durable. Generating on demand avoids millions of
mailbox rows, and the cursor makes a lost message harmless. The mailbox
stays for the legacy commands. ADR-0019 is amended accordingly.

---

## 8. Revision and sync algorithms

### 8.1 Change production (Core, Proposed)

Every code path that changes an installation's desired state does three
things in one transaction (steps 2 and 3 as decided in §5.2: a pending
row, sealed later):
1. updates `vpn_peers` (generation + 1 when the desired state changes);
2. bumps `vpn_node_sync.desired_revision` for that node;
3. inserts one `vpn_node_changes` row.

The paths are: create, activate on a new key, revoke (all reasons), engine
move, address change, and reconciler add/remove.

The existing provisioning job (`vpn.provision_peer`) is **not** used for
sync nodes; the gateway delivers the change. The revocation outbox stays
as it is (ADR-0016). Its `RequestRevoke` writes the change row too.

### 8.2 Snapshot-consistent delta (gateway, Proposed)

For node N with stream cursor C (the last acked or sent revision):

```
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
  to := SELECT desired_revision FROM vpn_node_sync WHERE node_id = N;
  IF to = C: COMMIT; nothing to send.
  IF C < oldest retained revision for N, or C > to: → snapshot (8.3).
  ids := SELECT DISTINCT peer_id FROM vpn_node_changes
         WHERE node_id = N AND revision > C AND revision <= to;
  state := SELECT id, generation, status, public key, addresses, engine_id, scope
           FROM vpn_peers (+ device_keys) WHERE id = ANY(ids);
COMMIT;
for each id:
  if state says "should be on N" (live, fleet or session on N, not revoking):
      upsert {peer, generation}
  else:
      remove {peer_id, generation}
send removes (priority first), then upserts; from=C, to=to, node=N.
```

- **Consistency.** `to`, the changed IDs and the peer state are all read
  in one snapshot. A delta therefore never contains state newer than its
  declared `to_revision`. A change that commits during the read gets a
  revision greater than `to`, and the next delta carries it.
- **Wake-up.** There is no LISTEN/NOTIFY today, and adding it would be
  new infrastructure. Instead the gateway's existing 250 ms
  `dispatchInterval` tick also checks `desired_revision > sent_revision`
  for its own nodes. That is one indexed query per tick per gateway.
  - Worst-case pickup is 250 ms.
  - `pg_notify` is recorded as a later optimisation (§18 decision 10).
- **HA.** Only the gateway in `vpn_node_status.stream_gateway` builds
  deltas for N (existing ownership rule). On a takeover the new gateway
  starts from the Agent's reported `durable_revision`.

### 8.3 Choosing delta or snapshot

| Condition | Action |
|---|---|
| Cursor = `desired_revision` | Nothing. |
| Retained log covers `(cursor, desired]` | Delta (chunked if large). |
| Cursor below retained history (pruned) | Snapshot, reason `cursor_pruned`. |
| Cursor unknown or 0, Agent store empty or new | Snapshot, reason `cursor_unknown`. |
| Cursor > desired, or `node_id` mismatch | Snapshot, reason `node_mismatch`, plus an alert. This can happen after a Core restore from backup (PITR). |
| Agent `SyncRequest` | Snapshot, reason `agent_request`. |
| Admin reconcile on a sync node | Snapshot, reason `admin`. |

The reason and time are written to `vpn_node_sync` and counted in a metric.

### 8.4 Durable receipt and engine apply (Agent → Core)

Two independent progress signals, in two message types:

| Signal | Message | Core update | Drives |
|---|---|---|---|
| Durable receipt | `SyncAck{durable_revision, snapshot_id}` (command result) | `vpn_node_sync.durable_revision`, `last_ack_at` | The sync cursor, receipt lag, retention safety |
| Engine apply | `PeerApplyStatus{results}` (event) | Per installation: `applied_generation`, `status`, `last_apply_error`, `apply_failed_at` | Activation, revocation complete, readiness, apply lag |

**Durable receipt:**
- The Agent sends `SyncAck` for `to_revision` only after the durable
  write (§6.2 rule 1), and before touching the engine.
- Deltas on one stream are processed strictly in order. A delta whose
  `from` is not the current cursor is rejected: the Agent sends
  `SyncRequest{reason=gap}`.
- The Core sets `durable_revision = to` only if `from` equals the stored
  `durable_revision`. This keeps the cursor contiguous.

**Engine apply:**
- For each `PeerApplyResult` with `ok = true`:
  - `op = UPSERT`: `applied_generation = max(applied_generation,
    generation)`. A `provisioning` installation becomes `active` when
    `applied_generation ≥ generation`, as today.
  - `op = REMOVE`: a `revoking` installation at that generation becomes
    `revoked`, and `sessions.CloseForPeer` runs, as `markRevoked` does
    today.
- A result for an older generation than the installation's current one
  is recorded in metrics and otherwise ignored.
- A failure sets `last_apply_error` and `apply_failed_at`; the
  installation keeps its status. `retryable = false` marks it for operator
  attention (dashboard *apply failed*).
- Results may arrive more than once (they are resent after a reconnect).
  Every update above is idempotent.

### 8.5 Bounded, staged full snapshot

**Snapshot identity.** A UUIDv7 is time-based and random, so it is not
derived from the content. The plan therefore does not call it
deterministic. Instead:

- **A new snapshot gets a new unique ID.** When the Core decides to
  snapshot node N, it generates `snapshot_id` (UUIDv7, as `handleReconcile`
  does today) and records it with its target revision T in
  `vpn_node_sync.snapshot_id` / `snapshot_target_revision`.
- **A retry keeps the same ID.** If the transfer breaks (stream drop,
  gateway takeover, Agent restart) and N's `desired_revision` is still T,
  the Core sends the snapshot again with the **same** `snapshot_id`.
  - The content is identical, because every desired-state change for N
    writes a change row and so moves `desired_revision` (§8.1); this is
    tested (§15.3).
  - Chunking is deterministic: peers ordered by `peer_id`, a fixed chunk
    byte limit. So chunk *k* is the same on every attempt.
  - The Agent reports `chunks_stored` for that ID, and the Core resumes
    from there.
- **A superseded snapshot gets a new ID.** If `desired_revision` has moved
  past T, the old content can no longer be rebuilt (the database does not
  keep old states). The Core starts a new snapshot with a new ID at the
  new target. The Agent discards any `staging` with a different ID.

**Transfer:**
1. `SNAPSHOT_BEGIN{snapshot_id, to_revision, chunk_count}`, then the
   chunks (each at most `MaxMessageBytes` minus headroom, each carrying
   `snapshot_id` and `chunk_index`), then `SNAPSHOT_END`. Each attempt is
   built in one REPEATABLE READ transaction.
2. The Agent writes each chunk to `staging` under (`snapshot_id`,
   `chunk_index`). A duplicate chunk is a no-op. At `SNAPSHOT_END` it
   validates all chunks: count, node, revision, peer validity.
3. Only then, in one bbolt transaction, does it replace `desired`, set the
   cursor to T and clear `staging`.
4. It sends `SyncAck{durable_revision = T, snapshot_id}` (durable receipt).
5. It reconciles the engine in bounded batches with read-back (§6.2 rule
   7; adds and removes only, no `replace_peers`), and sends
   `PeerApplyStatus` results.
6. A validation failure discards `staging`, and the Agent sends
   `SyncRequest{reason=snapshot_invalid}`. The old desired set stays in
   force until a complete snapshot is stored.
7. Deltas are not sent during a transfer. After the `SyncAck` the Core
   sends the delta from T.

### 8.6 Retention (Proposed, `internal/retention` style)

- `vpn_node_changes` rows are deleted when they are older than
  `RETENTION_NODE_CHANGES_DAYS`, with a default and a minimum proposed in
  §18. The deletion is batched and counted in
  `routevpn_retention_deleted_total{table}`.
- **Never** prune `revision > durable_revision` of a node that was seen
  within the active window (`NODE_SYNC_ACTIVE_WINDOW`, §18).
- A node offline longer than the window does not block cleanup. It gets a
  snapshot when it returns, and the reason `cursor_pruned` is recorded.
- Retention and snapshot fallback are tested together (§15).

### 8.7 Legacy path coexistence

- Nodes without `peersync.v1` keep using `provision_peer`, `revoke_peer`,
  `Reconcile`, the mailbox and the 15-minute periodic reconcile.
- `handleReconcile` and `ScheduleReconciles` skip sync nodes; for those,
  a snapshot replaces the full reconcile.

---

## 9. Peer lifecycle and revocation flow

### 9.1 Installation states (reusing existing statuses)

```mermaid
stateDiagram-v2
    [*] --> provisioning: reconciler: device eligible on node<br/>(change upsert, gen n)
    provisioning --> active: PeerApplyStatus ok (UPSERT), applied_generation ≥ n
    provisioning --> provisioning: apply failed (retryable), Agent retries
    provisioning --> failed: permanent failure (invalid key, etc.)
    active --> active: address change (gen+1, upsert)
    active --> revoking: not eligible / revoked (gen+1, change remove, priority 1)
    provisioning --> revoking: revoked before applied
    revoking --> revoked: PeerApplyStatus ok (REMOVE), sessions closed
    failed --> revoking: cleanup
    revoked --> [*]
```

`failed` and `revoked` keep their existing meaning and CHECK constraints.
No new status values are needed.

### 9.2 Eligibility (Proposed, `internal/provisioning` reconciler)

A device has an installation on fleet node N when **all** of these hold:
- the device is active and has an active key;
- the account is active;
- the subscription is active, its term has not reached its bandwidth
  limit, and the plan allows N's region and tier (ADR-0025 tiers);
- N is enabled and not draining or decommissioned;
- N is sync-capable and fleet-addressed;
- the engine is ready (§12.3).

**Triggers:**
- device added, removed or key rotated;
- subscription granted, expired, suspended, reactivated or plan changed;
- bandwidth limit reached or term reset;
- node enabled, drained, decommissioned or made ready.

There is also a periodic sweep (for example every 15 min, matching
`ReconcileInterval`). It is idempotent: it computes the difference and
writes only the changes.

**Scope** is decided by the owner (§18 decision 6). The plan assumes the
owner's stated preference: **all eligible nodes**.

### 9.3 Revocation (Proposed changes to existing flow)

1. **Unchanged.** The entitlement change and the `vpn.revoke_peers` outbox
   job commit together (priority 50). `RequestRevoke` runs for every live
   installation of the target. The `created_at <= RequestedAt` guard stays.
2. **New.** `RequestRevoke` on a sync node writes a `remove` change with
   `priority = 1`. The gateway sends priority removes in their own delta
   as soon as they are seen, before any queued bulk upserts. On the
   Agent:
   - the delta bypasses `BATCH_WINDOW`;
   - the tombstone and desired state are persisted, then `SyncAck`
     (durable receipt);
   - UAPI remove runs, and the Agent reads the engine back to confirm the
     peer is gone;
   - the Agent sends `PeerApplyStatus{op = REMOVE, ok}`.
3. **Acknowledgement.** The installation becomes `revoked` only on that
   engine result, not on the durable receipt. Then
   `sessions.CloseForPeer` runs, as today. A node that has stored the
   remove but not yet applied it still shows *revocation pending*.
4. **Offline nodes.** The installation stays `revoking`; the node and the
   device show *revocation pending*. An alert fires when the oldest
   pending revocation, on online or offline nodes, exceeds 15 s (ADR-0048
   decision 8). On reconnect, priority removes are sent before anything
   else, also while a snapshot is being transferred.
5. **Reporting.** No API or dashboard view reports a fleet-wide revocation
   as complete while any affected installation is `revoking`. There is no
   offline-node exception (ADR-0048 decision 8).
6. **Decommission** of a sync node first sends a priority "remove all" and
   waits (with a timeout) for the engine result, then revokes the node's
   certificates. A decommissioned awg node must be destroyed (ADR-0048).
7. **Key rotation** is a revoke (priority 1) plus new installations, never
   an in-place upsert (ADR-0048).
8. **Local expiry.** Installations carry `not_after` (the subscription's
   `ends_at`); the Agent removes the peer itself at that time, in the
   Core's clock, even when offline (ADR-0048).

### 9.4 Usage and sessions

- Usage stays per installation (`peer_id`), so a device used on several
  nodes sums correctly.
- Epochs advance on counter reset (existing Agent logic, §2.3).
- A device may be connected to several nodes at once (one per region
  attempt). Device limits stay per device, not per connection; this
  matches common provider practice.
- Whether billing uses AWG wire counters is §18 decision 5.

---

## 10. Android local switching flow

All **Proposed**, in `routevpn-android`. New classes go in RouteVPN
packages; upstream files stay untouched (repository `CLAUDE.md`).

### 10.1 Network profile (Core API, Proposed)

**Endpoint:** `GET /api/v1/devices/{deviceID}/network`.
- Only for the caller's own device. 404 for another user's device,
  matching the existing device endpoints; 401 without a session.
- Specified OpenAPI first. `TestOpenAPICoversRoutes` keeps router and
  spec equal.

**Response (`data`):**

| Field | Notes |
|---|---|
| `profile_revision` | Increases when anything in the profile changes. Also sent as `ETag`; `If-None-Match` gives 304. |
| `issued_at`, `expires_at` | Expiry per §18 decision 9. |
| `device_id`, `address_v4`, `address_v6` | From `device_addresses`. |
| `dns[]`, `mtu`, `keepalive` | From `VPN_CLIENT_DNS`, `VPN_CLIENT_MTU`, `VPN_CLIENT_KEEPALIVE` (existing). |
| `nodes[]` | Each with `node_id`, `region_code`, `country_code`, `city`, `endpoint_host`, `endpoint_port`, `server_public_key`, `params` (the AWG obfuscation values), `node_config_revision`, `weight`. |

**Contents rules:**
- Only *ready* nodes (§12.3) where the device's installation is applied
  are listed.
- **No private key** is ever in it. The phone's key never leaves the
  phone, and server private keys never leave the Core sealing (ADR-0035).

### 10.2 App behaviour

1. **Fetch the profile**:
   - at sign-in and app start;
   - when the tunnel comes up;
   - on network change;
   - periodically while the app is in use.

   There is no WorkManager or FCM today. Adding push for invalidation is a
   new dependency and is §18 decision 11. Without push, invalidation relies
   on expiry and refresh.
2. **Store the profile** in the existing DataStore. It has no secrets: it
   holds public keys and AWG parameters. **Open point:** the AWG `H*`/`I*`
   values must not be logged (repository rule). Storing them follows the
   same rule as the existing saved tunnel config.
3. **Switching region** (profile valid, `now < expires_at`):
   - pick a node of that region by weight;
   - build the config with `RouteConfig` (local private key, the device
     address, the node's endpoint, key and params);
   - call `RouteTunnel.save`, which already calls `setTunnelConfig` on a
     running tunnel;
   - start a handshake timer.
4. **Fallback chain:**
   - no handshake within 3 s → the next node in the region;
   - then refresh the profile and retry once;
   - then the legacy `POST /api/v1/vpn/connect` and polling (existing
     code, unchanged).
5. **Expired or stale profile.** Use the legacy path until a refresh
   succeeds. With no network at all, the existing `useSavedConfig`
   behaviour stays.
6. **No selection reporting** (ADR-0048 decision 13). The node's own
   handshake telemetry already shows which node a device uses.
7. **Old app versions** keep calling `POST /vpn/connect`.
   - On a fleet node, `Connect` returns the device's existing applied
     installation in the requested region, with status `active`, with no
     new provisioning.
   - On 3x-ui nodes it behaves as today.

### 10.3 Android security notes (verified gaps, not caused by this plan)

- On API 21–22 the private key is stored unsealed, and the saved tunnel
  config (private key included) is an unencrypted file in app-private
  storage. This plan does not change either.
- Under fleet installations one device key opens every eligible node, so
  the impact of a leaked key grows. Recorded as a risk (§17); hardening is
  §18 decision 12.

---

## 11. Security and failure recovery

### 11.1 Security

| Topic | Design |
|---|---|
| Trust boundary | Unchanged: TLS 1.3 mTLS, the Agent dials out, node identity from its certificate (ADR-0017). Sync uses the existing stream. No new port, token or channel. |
| Isolation | A node receives only installations with its own `node_id`. The gateway builds per node, and the Agent checks `node_id`. |
| Key material | Device private keys are never sent to nodes or apps. Server keys stay sealed (ADR-0035). The change log stores identities only. Logs and metrics never contain keys, configs or AWG `H*`/`I*` values. |
| Authorisation | `GET /devices/{id}/network` is checked in the route table and in the service (owner only). No admin permission is needed for customers. Admin sync views use the existing `PermNodesRead`/`PermPeersRead`. |
| Privilege on node | **Verified today:** the Agent has no capabilities. **Proposed:** `amneziawg-go` runs as its own systemd unit with `CAP_NET_ADMIN` only. The Agent stays unprivileged and reaches the UAPI socket through a dedicated group. `RestrictAddressFamilies` is unchanged, because AF_UNIX is already allowed. `install.sh` sets this up. |
| Egress and isolation | No Xray rules to rebuild (ADR-0048 decision 3). The node network baseline of ADR-0048 (Architecture item 8) applies: verdicts scoped to engine interfaces and fleet ranges (an operator's WireGuard or Docker is untouched), customer-to-customer drop, input from the engine dropped, RFC 6890 special ranges, private ranges and TCP port 25 dropped, uplink traffic to fleet addresses dropped at raw prerouting, no engine interface without the table, host overlap check. |
| DNS | The client gets `VPN_CLIENT_DNS` (default 1.1.1.1 and 1.0.0.1). No resolver on the node. Phase 1 tests resolution through the tunnel on IPv4 and IPv6. |
| MTU | Client `VPN_CLIENT_MTU` is 1280 (existing). The node interface MTU is set by the unit (proposed 1420), and Phase 1 tests it with path MTU on IPv4 and IPv6. |
| Billing | Usage comes from per-peer UAPI rx/tx (wire bytes), not Xray payload counters. §18 decision 5. |
| Blast radius | One device key opens every eligible node. Revocation removes it everywhere (§9.3). |

### 11.2 Failure recovery

| Failure | Behaviour |
|---|---|
| Agent process crash | Restart, load store, local reconcile (§6.3), resume from cursor. |
| Engine (`amneziawg-go`) crash | systemd restarts it; the Agent re-applies desired peers, starts a new usage epoch and reports `EngineRestarted`. |
| Host reboot | Same as Agent and engine crash. Peers are restored before the Core is reachable. |
| Lost or duplicated stream message | Cursor and generation make it harmless: a gap gives `SyncRequest`, a duplicate is a no-op. |
| Gateway failover | The new gateway takes over by the existing marker and continues from the Agent's `durable_revision`. Engine results not yet delivered are resent by the Agent. |
| Agent store corrupt or lost | The Agent opens an empty store, then gets a `cursor_unknown` snapshot. Tombstones are lost, but the Core never sends a removed peer at an older generation, because the snapshot is current state. |
| Core restored from backup (PITR) | Agent cursor > Core desired: a `node_mismatch` snapshot plus an alert. Peers created after the restore point disappear, as the restored truth requires. |
| Single peer apply failure | Peer-level retry (§6.2). The revision is not blocked. Shown as *apply failed*. |
| Node offline during revocation | Pending, alerted, first on reconnect (§9.3). |
| Profile stale on phone | Expiry, then the fallback chain (§10.2). |

---

## 12. Observability and performance targets

### 12.1 Metrics (Proposed; names follow the existing `routevpn_` style)

**Core**
- `routevpn_node_sync_desired_revision{node}`
- `routevpn_node_sync_durable_revision{node}`
- `routevpn_node_sync_receipt_lag_revisions{node}`: `desired − durable`.
- `routevpn_node_sync_receipt_lag_seconds{node}`: age of the oldest change
  not yet durably received.
- `routevpn_vpn_peer_apply_pending{node}` (gauge): installations whose
  `applied_generation < generation`; with
  `routevpn_vpn_peer_apply_pending_oldest_seconds{node}`.
- `routevpn_node_sync_delta_build_seconds` (histogram)
- `routevpn_node_sync_messages_total{mode}`
- `routevpn_node_sync_snapshots_total{reason}`
- `routevpn_node_sync_snapshot_seconds` (histogram)
- `routevpn_node_sync_commit_to_receipt_seconds{priority}` (histogram):
  change commit to `SyncAck`.
- `routevpn_node_sync_commit_to_apply_seconds{op,priority}` (histogram):
  change commit to the `PeerApplyStatus` result. For `op = remove`,
  priority 1, this is the **revocation enforcement time**.
- `routevpn_vpn_peer_apply_failures{node}` (gauge, failed installations)
- `routevpn_vpn_revocations_pending{node}` (gauge)
- `routevpn_vpn_revocation_pending_oldest_seconds{node,online}` (gauge,
  age of the oldest unconfirmed revocation; ADR-0048 decision 8)
- `routevpn_vpn_peer_ready_seconds{path}` (histogram, created → active;
  **implemented in Phase 0**, see
  [monitoring](../operations/monitoring.md#connect-latency-baseline))
- `routevpn_vpn_first_handshake_seconds` (histogram, active → first
  session, from `vpn_sessions`; **implemented in Phase 0**)

**Agent**
- `routevpn_agent_sync_apply_seconds{mode}`
- `routevpn_agent_peer_retries_total`
- `routevpn_agent_engine_restarts_total`

These are sent in the existing heartbeat metrics.

**Existing and kept:**
- `routevpn_vpn_agent_commands_total`
- `routevpn_nodegw_streams`
- `routevpn_nodegw_stream_messages_total{type}`
- `routevpn_jobs_*`

### 12.2 Alerts (Proposed, with promtool unit tests in `configs/prometheus`)

- Receipt lag above 0 for more than 5 min on an enabled, connected node.
- Apply pending for more than 5 min on an enabled, connected node.
- Oldest pending revocation older than 15 s, on online or offline nodes (`routevpn_vpn_revocation_pending_oldest_seconds{node,online}`, ADR-0048 decision 8).
- Cursor regression or `store_id` change (snapshot reason `cursor_regressed`), and desired-set digest mismatch.
- Failed installations above 0 for more than 15 min.
- Snapshot rate above N per hour per node, which suggests a cursor problem.
- `node_mismatch` snapshot (any).

### 12.3 Node readiness (Proposed, computed in `internal/nodes`)

A node is **ready** for the app's profile when all of these hold:
- `admin_state = enabled`;
- health `healthy` (existing);
- stream fresh (`stream_seen_at` within 90 s, existing);
- capabilities `peersync.v1` and `fleet_address.v1` reported;
- the engine reports the fleet subnet, and `engine_backend = awg` at a
  supported version;
- receipt lag and apply lag within the threshold;
- no critical engine or routing failure;
- endpoint and server key valid.

The device-level check is separate: the installation is `active`.

### 12.4 Dashboard (Proposed)

The node page and the node list show a sync badge with dot and text. The
values are: **In sync**, **Syncing**, **Behind**, **Apply failed**,
**Agent offline**, **Engine unhealthy**, **Revocation pending**. Each one
links to the failing installations.

Rules:
- use existing tokens and components;
- write both `en` and `bn` strings;
- use only fields the API returns (additive fields on the admin node
  view).

### 12.5 Performance targets (targets, not promises, until measured)

| Measure | Target | Condition |
|---|---|---|
| Region switch (app) | < 1 s, handshake only | Ready fleet node, valid profile, real device |
| On-demand connect, awg node | ≤ 1.5 s end to end | Legacy connect API, awg node |
| Change commit → durable receipt (`SyncAck`) | p95 ≤ 500 ms | Online node, priority 1 |
| Change commit → engine applied (`PeerApplyStatus`) | p95 ≤ 1 s | Online node, priority 1 |
| Existing session impact | 0 resets, 0 lost packets attributable to changes | 10 and 1000 peer changes |
| Scale | 65 536 peers on one node (the engine's limit) | Record memory, CPU, apply time, handshake latency |

---

## 13. Phases and tasks

### Phase overview

| Phase | Name | Scope | Exit gate |
|---|---|---|---|
| 0 | Architecture and ADR | Finalise the owner decisions (§18), write ADR-0048, capture the baseline metrics. | Decisions recorded, ADR merged, baseline measured |
| 1 | Direct AWG engine | UAPI adapter, live peer updates without `replace_peers`, read-back verification, restart recovery, routing (NAT, egress blocks, DNS, MTU), **no-reset proof**, UAPI atomicity measured. | **Hard gate:** every test in §15.2 passes |
| 2 | Revision sync | Core → Agent versioned deltas, full snapshot fallback, per-peer retry and reconciliation, priority revocation. | §15.3 passes; lag visible and alerted |
| 3 | Fleet-wide peers | Stable device IP, eligibility reconciler, network profile API, capacity and load test. | **Entry:** fleet pool model chosen (§5.4.1, decision 15). **Exit:** §15.4 passes; 65,000-device load test recorded |
| 4 | Android | Cached network profile, local region switching, fallback to the legacy connect. | §15.5 passes; real-device switch measured |
| 5 | Production | Test node group (several regions, staff devices only) → canary → node-by-node migration, with drain and rollback (§16). | Each step has its own go/no-go; legacy path kept |

**General rules:**
- Each phase uses separate PRs per repository, following each repo's PR
  template.
- Each phase starts only after owner approval.
- Each task lists **repo/module · why · depends on · acceptance ·
  migration/rollback risk**.

### Phase 0: decisions, ADR, baseline (Core)

| Task | Repo / module | Why | Depends on | Acceptance | Risk |
|---|---|---|---|---|---|
| 0.1 Record owner decisions (§18) | Core `docs/` | Everything depends on them | Owner | All of §18 answered | None |
| 0.2 ADR-0048 "Node revision sync and fleet-wide installations", amending ADR-0006, 0019, 0025, 0028, 0030 and 0040 | Core `docs/architecture/architecture-decisions/` | Record decisions and rejected options: per-region warm peers, keeping 3x-ui with batching, token-authenticated protocols, LISTEN/NOTIFY now, a separate installations table | 0.1 | ADR merged | None |
| 0.3 Baseline metrics `routevpn_vpn_peer_ready_seconds` and `routevpn_vpn_first_handshake_seconds` | Core `internal/provisioning`, `internal/sessions` | Show the improvement | none | Metrics in Prometheus; values recorded for BD→IN today | Low; additive |

### Phase 1: direct AmneziaWG engine (Agent). **HARD GATE**

| Task | Repo / module | Why | Depends on | Acceptance | Risk |
|---|---|---|---|---|---|
| 1.1 `internal/engine/awg` adapter implementing `agent.Engine` over the UAPI socket (`set` without `replace_peers`, in bounded batches; `get` for read-back verification, clients, handshakes and counters) | Agent | No inbound reset | 0.2 | Unit tests with a fake UAPI, including a fake that applies only part of a `set` | None in production; opt-in |
| 1.2 Engine selection `ENGINE_BACKEND=xui\|awg` (default `xui`); `BATCH_WINDOW` default 0 for awg | Agent `internal/config` | Mixed fleet | 1.1 | Config tests; 3x-ui default unchanged | Low |
| 1.3 Systemd unit `routevpn-awg@.service` (CAP_NET_ADMIN only), UAPI socket group, nftables table, sysctl | Agent `deploy/install.sh`, `deploy/` | Privilege separation, routing | 1.1, §18 decisions 1–3 | Second install run changes nothing; `--uninstall` removes all of it; shellcheck clean | Medium: install script; tried on a throwaway VM |
| 1.4 Local restore of desired peers at start and after engine restart | Agent `internal/agent` | Recovery without the Core | 1.1 | Restart test passes | Low |
| 1.5 Integration and e2e on the pinned `amneziawg-go` | Agent `test/`, CI | Prove the gate | 1.1–1.4 | All tests in §15.2 pass in CI | None |
| 1.6 `HostInfo.engine_backend=8`, `awg_version=9` | Core `api/proto`, then Agent sync | Node page, readiness | 0.2 | `make proto-check` clean; shown on the node page | Low; additive |

**Gate:** if §15.2 tests 2 or 8 fail, stop and evaluate the kernel module
or another engine strategy (§17).

### Phase 2: node revision sync (Core, proto, Agent)

| Task | Repo / module | Why | Depends on | Acceptance | Risk |
|---|---|---|---|---|---|
| 2.1 Migrations: `vpn_node_sync`, `vpn_node_changes`, `vpn_peers.last_apply_error`/`apply_failed_at`, grants | Core `migrations/` | Durable node-scoped revisions | 0.2 | `make migrate-validate`; up/down/up | Low; expand only |
| 2.2 Change writer in every desired-state path | Core `internal/provisioning` | One transaction per change | 2.1 | dbtest: every path writes exactly one change per node | Medium: touches the revoke path; covered by tests |
| 2.3 Proto messages (§7) | Core `api/proto`, Agent copy | Transport | 0.2 | buf breaking clean; `proto-sync-check` | Low |
| 2.4 Gateway delta/snapshot builder, ack handler, priority removes | Core `internal/app/nodegw`, `internal/provisioning` | Sync | 2.1–2.3 | dbtest: consistency, ordering, HA, takeover | Medium: new gateway code; only for capable nodes |
| 2.5 Agent sync client, store buckets, per-peer retry, staged snapshot, remove fencing | Agent `internal/agent`, `internal/store` | Converge locally | 2.3, 1.4 | Unit and e2e (§15.3) | Medium; behind the capability |
| 2.6 Retention rule for `vpn_node_changes` | Core `internal/retention`, config docs | Bounded storage | 2.1 | Test with snapshot fallback | Low |
| 2.7 Metrics, alerts, promtool tests, admin sync badge (en/bn) | Core `configs/prometheus`, `internal/nodes`, `web/` | Operators see lag | 2.4 | promtool tests pass; UI tests | Low |
| 2.8 Legacy path skips sync nodes | Core `internal/provisioning` jobs | Avoid double delivery | 2.4 | Tests for both paths | Medium; tested in mixed-fleet e2e |

### Phase 3: fleet-wide installations (Core)

| Task | Repo / module | Why | Depends on | Acceptance | Risk |
|---|---|---|---|---|---|
| 3.0 **Entry gate:** choose the fleet pool model (§5.4.1: A nullable `ip_pools.node_id`, or B separate fleet pool) and record it in ADR-0048 | Core `docs/` | Every Phase 3 migration depends on it | 0.2, §18 decisions 7 and 15 | Owner approval recorded before any Phase 3 migration is written | None; a decision |
| 3.1 Fleet ranges config, `device_addresses`, fleet pool per the 3.0 decision | Core `internal/ipam`, `migrations/`, `internal/platform/config` | Stable address | 3.0, 2.x, §18 decision 7 | Uniqueness and quarantine tests; per-node pool tests unchanged | Medium: IPAM; expand only |
| 3.2 `scope` column and index swap (§5.3) | Core `migrations/` | Several live installations per device | 3.1 | Index migration up and down; `CONCURRENTLY` | Medium; staged migrations |
| 3.3 Eligibility reconciler (event and sweep) | Core `internal/provisioning`, hooks in `subscriptions`, `devices`, `usage`, `nodes` | Installations = eligibility | 3.1, 3.2 | dbtest for every transition (§15.4) | Medium; only fleet nodes |
| 3.4 Capacity: `max_peers` expand, scheduler weights | Core `migrations/`, `internal/scheduler` | 100k installations | Phase 1 scale result | Tests; load test | Low |
| 3.5 `GET /api/v1/devices/{deviceID}/network` (OpenAPI first) | Core `api/openapi`, `internal/app/api/v1`, `internal/vpn` | App profile | 3.3 | Negative tests (other user 404, unauthenticated 401); `make api-docs` | Low; additive |
| 3.6 `Connect` returns an existing fleet installation | Core `internal/vpn/service.go` | Old apps stay fast | 3.3 | Tests for fleet and 3x-ui nodes | Medium; existing endpoint behaviour preserved for 3x-ui |

### Phase 4: Android local switching

| Task | Repo / module | Why | Depends on | Acceptance | Risk |
|---|---|---|---|---|---|
| 4.1 API model and client for the network profile, mock backend support | Android `account/api`, `account/mock` | Data | 3.5 | Unit tests with mock | Low |
| 4.2 Profile store and refresh policy | Android new `account/network` package | Cache | 4.1 | Expiry and refresh tests | Low |
| 4.3 Local switch, handshake timer, fallback chain | Android `vpn/` (new classes; `VpnController` wiring) | Instant switch | 4.2 | `VpnControllerTest` additions; real-device measurement | Medium; legacy path kept |
| 4.4 Strings (en, bn), CHANGELOG | Android | Repo rules | 4.3 | Lint and tests | None |

### Phase 5: rollout (operations)

See §16.

---

## 14. Repository-specific file and module impact

Planned only; none of these files are changed by this document.

### routevpn-core

| Path | Change |
|---|---|
| `migrations/00048…` onward | §5 tables, columns and indexes (several migrations; `CONCURRENTLY` steps separated) |
| `api/proto/routevpn/agent/v1/agent.proto`, `api/gen/go` (generated) | §7 |
| `internal/provisioning/` (`peers.go`, `jobs.go`, `outbox.go`, new `sync.go`, `eligibility.go`) | Change writer, legacy skip, reconciler |
| `internal/app/nodegw/` (`stream.go`, new `sync.go`) | Delta and snapshot builder, ack handling |
| `internal/nodes/` (`agent.go`, `nodes.go`) | Sync status from heartbeat, readiness, node view |
| `internal/ipam/` | Fleet pools and device addresses |
| `internal/vpn/service.go`, `config.go` | Fleet-aware `Connect`, profile builder |
| `internal/scheduler/` | Weights for fleet nodes |
| `internal/retention/retention.go` | `vpn_node_changes` rule |
| `internal/platform/config/` + `docs/operations/configuration.md` | Fleet CIDRs, retention, sync window |
| `internal/app/api/v1/` + `api/openapi/openapi.yaml` (+ `make openapi-sync`, `make api-docs`) | Profile endpoint, admin node view fields |
| `web/src/pages/admin/Node.tsx`, `Nodes.tsx`, `web/src/i18n/{en,bn}.ts` | Sync badge |
| `configs/prometheus/` rules and tests | Alerts |
| `internal/app/api/v1/node_setup_handlers.go` | Engine choice in one-command setup (install line). **Done** 2026-12-21: `kind: fleet` (ADR-0048 decision 55, migration 00066) |
| `docs/architecture/architecture-decisions/0048-…`, `docs/architecture/control-plane.md`, `docs/database/schema-reference.md`, `docs/security/threat-model.md`, `docs/roadmap/known-limitations.md`, `docs/operations/node-setup.md` | Documentation |

### routevpn-agent

| Path | Change |
|---|---|
| `internal/engine/awg/` (new) | UAPI adapter |
| `internal/agent/` (`agent.go`, `commands.go`, `batch.go`, `events.go`, new `sync.go`) | Sync client, local reconcile, remove fencing, drift repair (awg) |
| `internal/store/store.go` | New buckets (§6.1) |
| `internal/config/config.go` | `ENGINE_BACKEND`, `AWG_ENGINES`, batch default |
| `cmd/routevpn-agent/main.go` | Engine selection |
| `deploy/install.sh`, `deploy/routevpn-awg@.service` (new), `deploy/routevpn-agent.service` (group only) | Install, privilege separation, nftables, sysctl |
| `test/` and `.github/workflows/ci.yml`, `e2e.yml` | awg integration job (NET_ADMIN, `/dev/net/tun`) |
| `docs/` (`architecture.md`, `install.md`, `security.md`, `testing.md`, new `awg.md`) | Documentation |
| `CLAUDE.md` | Added in Phase 0 (ADR-0048 decision 14) |

### routevpn-android

| Path | Change |
|---|---|
| `ui/src/main/java/org/amnezia/awg/account/api/` (`RouteApi.kt`, `ApiModels.kt`) | Profile endpoint |
| `…/account/network/` (new) | Profile store and refresh |
| `…/vpn/` (new switch class; `VpnController.kt` wiring) | Local switch and fallback |
| `…/account/mock/MockBackendInterceptor.kt` | Profile mock |
| `ui/src/test/…` | Tests |
| `ui/src/main/res/values*/strings.xml` | en and bn |
| `CHANGELOG.md`, `docs/api/core-api.md` | Docs |

---

## 15. Testing and acceptance

**No result below exists yet.** Every test must be run and its output
seen before it is reported. Skipped integration tests are reported as
skipped.

### 15.1 Core (per phase)

Standard checks:
- `make fmt-check vet`, `make golangci-lint`, `make test-race`;
- `make test-integration` (dbtest, real PostgreSQL), `make migrate-validate`;
- `make proto-check`;
- web `lint`/`typecheck`/`test`/`build`/`check:api`;
- promtool tests.

### 15.2 Phase 1 hard gate (Agent, CI with `NET_ADMIN` and `/dev/net/tun`)

1. Handshake and traffic on a Core-issued config (official
   `amneziawg-tools` client).
2. **No-reset proof:**
   - while tunnel A moves traffic continuously, add, update and remove
     10 peers, then 1000 peers (in the batch sizes the Agent will use,
     and once as a single 1000-peer `set`);
   - A must show 0 lost packets attributable to the change and no new
     handshake.
3. A new peer completes a handshake in under 1 s after `Ensure` returns OK.
4. A removed peer's traffic stops within 2 s.
5. Restart the Agent and the engine independently: every desired peer is
   restored.
6. Usage epochs advance on counter reset; there is no double counting.
7. **Network baseline** (ADR-0048, Architecture item 8):
   - private, CGNAT, link-local, ULA and the RFC 6890 special ranges are
     blocked, and so is outbound TCP port 25;
   - peer A cannot reach peer B (IPv4 and IPv6);
   - SSH, the panel and any other local service are unreachable through
     the tunnel, on the server address and on the node's public IPv4 and
     IPv6;
   - traffic for the fleet ranges arriving on the uplink is dropped;
   - after a reboot, nothing is forwarded before the nftables table is
     loaded;
   - IPv4 and IPv6 forwarding, NAT, DNS resolution and MTU (path MTU)
     work;
   - the engine runs with the hardened unit, the UAPI socket has mode
     0660 in the `routevpn-uapi` group, and no raw UAPI text or key
     appears in the logs.
8. Scale: 65 536 configured peers, the pinned engine's `MaxPeers`
   (ADR-0048 decision 19). Record memory, CPU, apply time and the
   handshake latency of an existing peer during a 1000-peer change.
9. **UAPI atomicity and partial application** (measured, not assumed):
   - send a 1000-peer `set` that contains one invalid entry part way
     through, and record which peers the engine holds afterwards;
   - kill the engine in the middle of a large `set`, and record the state
     after restart;
   - check that read-back verification (§6.2 rule 7) reports exactly the
     peers the engine holds, and that the retry loop completes the rest;
   - record the batch size at which apply time and existing-session
     impact stay within targets. ADR-0048 records the results and the
     chosen batch size.

   The test passes when the Agent ends with engine state = desired state
   and correct per-peer results **whatever** the engine's atomicity turns
   out to be.
10. **Counter calibration** (ADR-0048 decision 5): transfers of known
    size in both directions. Record the counters against the payload,
    including whether AmneziaWG junk packets are counted, and add the
    result to ADR-0048 before awg usage is billed.

### 15.3 Phase 2

dbtest integration:
- the delta is consistent under concurrent commits;
- ordering and contiguity;
- duplicate and replay safety;
- older-generation removes are ignored;
- failed peers are retried without a new revision;
- the snapshot is staged and interrupted mid-transfer;
- retention plus snapshot fallback;
- offline catch-up;
- two gateways and a takeover race;
- `node_mismatch` after a simulated Core restore;
- an Agent store restored from an old copy (cursor regression, changed
  `store_id`, digest mismatch) leads to a snapshot that removes the
  revoked peers;
- removes are delivered while a snapshot is being transferred;
- the eligibility reconciler racing a revocation never leaves a live
  installation behind;
- `PeerApplyStatus` for another node's installation is dropped and
  counted; `SyncRequest` is rate-limited;
- mixed fleet: a legacy node and a sync node at the same time.

End to end (new two-node e2e; whether it lives in the Core's
`agent-e2e.yml` or the Agent's `e2e.yml` is decided in Phase 2):
- the Core with two Agents on awg engines;
- revocation reaches both engines within 15 s of the entitlement commit;
- **burst:** 1,000 devices revoked at once across the two nodes, all
  within the objective;
- probe peers stay installed through deltas, snapshots and drift repair.

### 15.4 Phase 3

- **Eligibility transitions:** device add, remove and key rotation;
  subscription expire, suspend, reactivate and plan change; bandwidth
  limit and term reset; node drain, enable and decommission.
- **Addresses:** uniqueness and quarantine.
- **Index migration:** both directions.
- **Endpoint:** negative and unauthenticated tests for the network
  endpoint.
- **Load** (`tests/load`): 65,000 devices (the fleet IPv4 capacity) × 20 nodes, measuring reconciler
  time and delta sizes.

### 15.5 Phase 4

- Unit tests for selection, fallback and an expired profile, with the mock
  backend.
- A measured real-device switch BD→IN, recorded.

### 15.6 Acceptance summary

| Area | Acceptance |
|---|---|
| Region switch | < 1 s handshake only on a ready fleet node, real device, measured |
| On-demand connect | ≤ 1.5 s end to end on an awg node |
| Existing sessions | No unintended reset; packet-loss test passes |
| Revocation | Online nodes within the SLO; offline nodes visibly pending |
| Delta sync | Ordered, duplicate-safe, resumable |
| Failed peer | Retried and reconciled without an unrelated new revision |
| Agent restart | Desired peers restored before the Core is reachable; sync resumed |
| Snapshot fallback | Correct after cursor expiry or pruning |
| Scale | 100k peers tested, numbers recorded in ADR-0048 |
| Migration | Canary and per-node drain/rollback proven on the test node |

---

## 16. Deployment and rollback

### 16.1 Order

1. Core releases with the new schema and code. They are inert until a node
   reports `peersync.v1`.
2. An Agent release with the awg engine opt-in; `xui` stays the default.
3. **Test node group:** several nodes in different regions (ADR-0048
   decision 4), installed with the awg engine and the fleet subnet. There
   are no customers at first, only staff devices. Compare against the
   Phase 0 baseline.
4. **Canary:** a limited set of devices, by an operator-controlled
   allow-list for fleet installations (a proposed config flag).
5. **Per node, one at a time:**
   - drain (existing `draining` admin state);
   - reinstall the Agent with the awg engine;
   - wait for readiness;
   - enable;
   - the reconciler installs eligible devices.
6. The node setup page offers the engine choice: the install line in
   `node_setup_handlers.go`, in en and bn. **Done (Core API, 2026-12-21):**
   `POST /admin/nodes/setup` takes `kind: fleet` and the script runs
   `install.sh --engine awg` (ADR-0048 decision 55); the dashboard form is
   the web change.
7. 3x-ui stays installed and supported until the whole fleet is proven.
   Removing it is a separate, later decision.

### 16.2 Rollback

| Level | How | Effect |
|---|---|---|
| Phone | App keeps the legacy `POST /vpn/connect` path; a feature flag in `app/config` (existing endpoint) can turn local switching off. | Back to today's behaviour |
| Node | Drain; reinstall the Agent with `xui`. The reconciler removes the fleet installations of that node, and the legacy path takes over. | One node at a time |
| Core | Stop creating `fleet` rows (config flag). Existing ones are revoked by the reconciler. Schema Downs only once no `fleet` rows exist (§5.7). | Fleet path off |
| Agent | The previous release still speaks the old commands. A node without `peersync.v1` falls back to the mailbox at once. | Mixed fleet |

`make up`, deploy and release commands are run by the owner. This plan
runs none of them.

---

## 17. Risks

| Risk | Likelihood / impact | Mitigation |
|---|---|---|
| `amneziawg-go` disturbs other sessions on peer change after all | Unknown / critical | Phase 1 test 2 is a hard gate; stop and evaluate the kernel module. |
| Userspace performance at 100k peers | Medium / high | Phase 1 test 8; kernel module fallback; cap per node from measured results. |
| Customers reaching each other or the node itself (new with the direct engine) | High without the baseline / high | ADR-0048 network baseline; §15.2 test 7. |
| Node or `agent.db` restored from an old copy skips removes | Medium / high | Agent-reported cursor, `store_id`, desired-set digest (ADR-0048). |
| Node cut off from the Core keeps revoked devices | Medium / high | Local `not_after` expiry; node lease (ADR-0048 decision 16, open). |
| One key used on several nodes at once | Medium / medium | Detection and alert (ADR-0048 decision 17, open). |
| Billing changes from payload to wire bytes | High / medium | §18 decision 5; document in billing docs; test epochs. |
| Revocation not confirmed on offline nodes | Certain over time / high | Per-node ack, *revocation pending*, alert, priority on reconnect; the owner defines the SLO. |
| Larger blast radius of one device key (all nodes) | Certain / medium | Fast fleet revocation; Android key-storage hardening (§18 decision 12). |
| Change-log growth and contention | Medium / medium | Per-node row lock (not global); retention; load test. |
| Snapshot size for big nodes | Medium / medium | Chunked and staged snapshot (§8.5). |
| Mixed-fleet bugs (double delivery, wrong path) | Medium / high | Capability gate; legacy skip with tests; mixed e2e. |
| Agent today runs with no capabilities | Certain / medium | Separate engine unit with CAP_NET_ADMIN; documented in the threat model. |
| A multi-peer UAPI `set` is not atomic (partial application, or failure half way) | Unknown / medium | Never relied on: bounded batches, per-peer read-back, per-peer retry (§6.2 rule 7); measured in §15.2 test 9. |
| Fleet pool model chosen late, after Phase 3 code starts | Medium / high | Phase 3 entry gate (task 3.0). |
| Durable receipt mistaken for enforcement | Low / high | Separate `SyncAck` and `PeerApplyStatus`; revocation completes only on the engine result (§8.4, §9.3). |
| Core PITR restore moves truth backwards | Low / high | `node_mismatch` snapshot and alert (§11.2). |
| Android API 21–22 keeps keys unsealed | Existing / medium | Out of scope; decision 12. |

---

## 18. Owner decisions

**Decided on 2026-12-20.** The owner's answers are recorded in
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md#owner-decisions-2026-12-20):
userspace `amneziawg-go`; no Xray routing rules to rebuild; several test
nodes from the start; engine per-peer counters, calibrated, for billing;
all eligible nodes; IPv4 `10.200.0.0/16` and a random ULA `/64`; 7-day
change-log retention; revocation within 15 s on online nodes; the profile
valid while the plan is active; fleet pool B; Debian 13 with its stock
kernel on every node and the Core. Decisions 16–18 follow the
recommendations below. The table below keeps the questions and the original
recommendations for the record; the ADR holds the decided values.

The first nine come from both source documents. Decisions 10–14 are new
from code verification; decision 15 comes from the owner's review (§19);
decisions 16–18 come from the security review (§20).

| # | Decision | Recommendation |
|---|---|---|
| 1 | Engine data plane: userspace `amneziawg-go` or kernel module? | Userspace first (pinned build already used in tests); kernel later if Phase 1 numbers demand it. |
| 2 | Supported node OS and kernel versions | List the production nodes' OS and kernel versions; Phase 1 CI matches them. |
| 3 | Xray routing or blocking rules that must be reproduced | Inventory each node's 3x-ui routing before Phase 1.3. |
| 4 | First test node | A separate India test node. |
| 5 | Billing on AWG wire bytes instead of Xray payload | Accept, and document. |
| 6 | All eligible nodes, or one per region | All eligible nodes (owner's stated preference); confirm after the Phase 1 scale numbers. |
| 7 | Fleet IPv4 and IPv6 ranges | For example `10.64.0.0/10` and a ULA `/48`; must not overlap existing node pools, Docker or customer LANs. |
| 8 | Change-log retention, active-node window, revocation SLO, offline-node exception | For example 14 days retention, 7-day active window, revocation p95 ≤ 5 s on online nodes, no offline exception (pending stays visible). |
| 9 | Profile expiry and maximum stale-node window | For example `expires_at` = 24 h, refresh every 15 min while in use. |
| 10 | `pg_notify` wake-up now or later | Later: the 250 ms gateway tick is enough for the targets, and it adds no infrastructure. |
| 11 | Push (FCM) for profile invalidation | Not now (new dependency); expiry and refresh first. |
| 12 | Android key hardening (API 21–22 unsealed key; unencrypted saved config) | A separate Android task, independent of this plan. |
| 13 | Selection reporting endpoint | Optional; only if the statistics are wanted. |
| 14 | Add a `CLAUDE.md` to `routevpn-agent` | Yes, before Phase 1, so agents follow the same rules. |
| 15 | Fleet pool model (§5.4.1): A `ip_pools.node_id` nullable, or B separate fleet pool. **Must be decided before Phase 3 starts.** | B: it leaves the 3x-ui path's per-node IPAM untouched. |
| 16 | Node lease: what a node does when it cannot reach the Core (§20) | Wipe all peers when the Core refuses the certificate; stop the engine after 24 h without Core contact. **Decided as recommended.** |
| 17 | One device key active on several nodes at once (§20) | Detect from handshakes and alert; no automatic block. **Decided as recommended.** |
| 18 | Outbound TCP port 25 from customers | Block in the node baseline. **Decided as recommended.** |
| 19–23 | Phase 1 design review (§21) | Decided; see ADR-0048 decisions 19–23. |

---

## 19. Corrections to the source documents

Verification against the code changed these points:

1. **`max_peers` is 1..20000, not 1..100000** (original plan §4 Phase 3).
   Migration 00013 lowered it so a full `Reconcile` fits in 4 MiB. Raising
   it depends on chunked snapshots (§5.6).
2. **The Agent does not restore peers from its store today** (the original
   plan implied it did). Local restore is new work (§6.3).
3. **Older `RevokePeer` is not generation-fenced on the Agent** (the
   review's §2.4 assumed fencing). The fix is proposed in §6.2 rule 4.
4. **The replay cache is in memory**, not durable. The cursor and
   generations make durability unnecessary on the new path.
5. **No LISTEN/NOTIFY exists.** The original plan proposed `pg_notify`.
   This plan uses the existing gateway tick to avoid new infrastructure
   (§8.2), and leaves `pg_notify` as a decision.
6. **Android does not use the Core-held key** (ADR-0034 allows both). It
   generates its own key. The Keystore is used only on API ≥ 23.
7. **The Android app calls `/api/v1/vpn/connect` and
   `/api/v1/vpn/connections/{id}`.** The original plan's `/connections` and
   `GET /devices/{id}/network` path forms were adjusted to the real
   routes.
8. **The Agent repository had no `CLAUDE.md`** (the original plan pointed
   to it). One is added in Phase 0 (decision 14).
9. **The Agent runs with no Linux capabilities.** A direct engine needs a
   separate privileged unit (§11.1); the original plan said only "through
   a group".
10. **Review §5 proposed columns on `vpn_nodes`.** Sync state goes in a
    new `vpn_node_sync` table instead (§5.1), because `vpn_nodes` is
    operator configuration.
11. **Review §5 proposed `desired_generation`/`desired_state` on
    `vpn_peers`.** `generation`/`applied_generation`/`status` already
    exist and serve that purpose, so they are not duplicated.
12. **Reconcile runs every 15 min, with a 10 s debounce.** These verified
    values replace assumptions in the original.

### 19.1 Owner review amendments (2026-12-20)

The owner's review of the first draft required five corrections. They are
applied throughout this document:

| # | Topic | Correction | Where |
|---|---|---|---|
| 13 | Revision semantics | The Agent's cursor proves a **durable receipt**, not an engine apply. It is renamed `durable_revision` everywhere (`vpn_node_sync`, `SyncStatus`, `SyncAck`, metrics). Engine progress is tracked per installation. | §5.1, §6, §7, §8.4, §12 |
| 14 | Snapshot ID | A UUIDv7 is not deterministic. Each new snapshot gets a new unique ID, stored with its target revision. A retry of the same snapshot keeps the same ID and resumes; a superseded snapshot gets a new ID. | §5.1, §7, §8.5 |
| 15 | SyncAck | The durable ACK (`SyncAck`, command result) and the engine apply result (`PeerApplyStatus`, event) are separate messages. Only the engine result activates or revokes an installation. | §4.3, §4.5, §6.2, §7, §8.4, §9 |
| 16 | UAPI atomicity | A 1000-peer UAPI `set` is not assumed to be atomic. Bounded batches, per-peer read-back verification and per-peer retry make correctness independent of it. Atomicity is measured in Phase 1. | §6.2 rule 7, §15.2 test 9, §17 |
| 17 | Fleet IPAM | Nullable `ip_pools.node_id` vs a separate fleet pool is compared and must be decided before Phase 3 starts (entry gate, task 3.0, decision 15). | §5.4.1, §13, §18 |

## 20. Architecture and security review (2026-12-20)

Before ADR-0048 was accepted, the architecture and security roles
reviewed this plan. Their required changes are decided in
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
(Architecture items 3, 6–9), and where the two documents differ, the ADR
wins. In short:

| Area | Change | Sections affected |
|---|---|---|
| Capability gating | Revision sync needs `peersync.v1` only; fleet installations also need `fleet_address.v1`; mixed 3x-ui/awg nodes use sync for awg engines only. | §3.3, §8.7 |
| Probe peers | The node's desired set (delta, snapshot, local reconcile, digest) includes its permanent probe peers (ADR-0039). | §6, §8.2, §8.5 |
| Cursor safety | The gateway resumes from the Agent-reported cursor; a regression or a changed `store_id` forces a snapshot (`cursor_regressed`) and an alert; the heartbeat carries a desired-set digest. Proto: `SyncStatus.store_id`, `SyncStatus.desired_digest` (new field numbers in Phase 2). | §7, §8.3, §11.2 |
| Revocation | Priority 1 for every revoking reason (including key rotation and plan downgrade); drain priority 0; 15 s measured from the entitlement commit; removes allowed during a snapshot; reconciler re-checks under locks and runs below priority 50. | §5.2, §8.5, §9.2, §9.3, §12 |
| Local expiry | `Peer.not_after` (new proto field in Phase 2); the Agent removes the peer itself at `ends_at`. | §6.2, §7, §9.3 |
| Node lease | Owner decision 16: wipe on certificate refusal, engine stops after 24 h without Core contact. | §11.2 |
| Decommission | Priority "remove all" before certificates are revoked; destroy the node. | §9.3 |
| Network baseline | Scoped forward rules (see §21), customer isolation, input drop, RFC 6890 list, uplink inbound drop, boot order, host overlap check. | §11.1, §12.3, §15.2 |
| Engine privilege | Hardened non-root engine with CAP_NET_ADMIN (none is not possible, see §21), socket 0660, `SO_PEERCRED`, no key or raw UAPI in logs, Agent validates allowed IPs. | §11.1, task 1.3 |
| Addresses | 65,532 usable IPv4 fleet addresses cap fleet devices; an address is released only when none of its installations is `revoking`; overlap checks at start-up and on pool changes. | §5.4, §15.4 |
| Profile | Only allowed regions; 404 for an ineligible device; legacy `Connect` fleet branch re-checks under locks. | §10.1, task 3.6 |
| Multi-node key sharing | Owner decision 17: detect and alert. | §9.4 |
| Outbound port 25 | Owner decision 18: blocked in the node baseline. | §11.1 |
| Threat model | Updated when Phases 1 and 2 land (node data plane, revision sync, A7, A10/A11, T14/T36, T29, T47, Assets). | §14 |

## 21. Phase 1 design review (2026-12-20)

Before Phase 1 code started, the architecture and security roles read the
pinned `amneziawg-go` source (v3.1.20261116, commit `08fe3d3`) and the
Agent. Their findings changed ADR-0048 items 8 and 9 and added owner
decisions 19–23:

| Finding | Change |
|---|---|
| The engine refuses more than 65,536 peers per interface (`MaxPeers = 1<<16`). | Test 8 runs at 65,536; the new-path `max_peers` range is 1..65536 (decision 19). |
| A "default drop" forward chain in our table would also drop an operator's WireGuard and Docker forwarding, because a drop in any nftables base chain is final. | Verdicts are scoped to engine interfaces and fleet ranges. |
| Conntrack reverses NAT in prerouting, so an uplink drop for fleet addresses in the forward chain would drop every reply. | The uplink drop moves to `prerouting` priority `raw`. |
| A host that already forwards (WireGuard, Docker) cannot keep "baseline before forwarding". | The invariant becomes "no engine interface without the table". |
| The engine creates its socket with umask 077; a root step that changes ownership inside a directory the engine user can write is a symlink attack. | Setgid directory owned by the engine user, group `routevpn-uapi`; the launcher, as the engine user, binds the socket 0660 and passes it in with `WG_UAPI_FD`. A later chmod would stop the engine (it watches the socket for attribute changes). |
| The pinned build always sets the TUN's MTU (`SIOCSIFMTU`). | Running the engine without `CAP_NET_ADMIN` is dropped. |
| The engine silently moves an allowed IP that another peer holds. | The Agent refuses duplicate addresses before any write. |
| A `set` is applied line by line with no rollback, and after an error the engine logs the next payload line. | Per-peer results only from read-back; secrets are sent alone in a device-only `set`, `private_key` first. |
| A fresh awg engine has no server key, and the Core adopts only reported engines. | The Agent generates one key at generation 0; the Core adopts and may replace it (decision 20, ADR-0035 amendment). |
| The refusal wipe lived only in memory, so a reboot would restore peers on a refused node. | The refusal is persisted and checked before any local restore. |

## 22. Phase 2A design (2026-12-20)

Read-only analysis of the Core's write paths before step 2A, and what was
decided (ADR-0048 decisions 24–27):

| Finding (verified in the code) | Decision |
|---|---|
| Only `CreatePeer`, `RequestRevoke` and `RetireNodePeers` change a peer's desired state; engine moves and address changes are revoke plus create; keys never change in place. | The writer runs in those three; bookkeeping updates (activation, `markRevoked`, errors, idle clocks) write nothing. |
| `Connect`, the idle sweep and the revocation outbox touch several nodes in one transaction, in no node order. | Pending rows plus a sealer (decision 25); no `vpn_node_sync` lock in the writer. |
| `markFailed` does not bump the generation, so a `remove` could not be fenced. | No change for `failed` in 2A; failures on sync nodes come from `PeerApplyStatus` (2B). |
| Probe peers live in `vpn_probe_peers` with a fixed generation. | Not logged in 2A; logged from 2B (decision 26 as amended, §23). `peer_id` has no foreign key. |
| `vpn_peer_events` is not append-only by grants, so it is no precedent. | `vpn_node_changes`: SELECT, INSERT, DELETE, and UPDATE on `revision`/`sealed_at` only. |
| The retention rule passes only the cutoff and a batch size. | The active window equals the retention window (decision 27), so the guard uses the same cutoff. |
| For outbox revocations the change row is written when the worker runs `vpn.revoke_peers` (priority 50, polled every second). | Counted against the 15 s objective; measured in the Phase 2 gate. |
| `RetireNodePeers` revokes a whole node in one statement, and the node's certificates are revoked in the same transaction. | Set-based rows for previously live peers. No "remove all" message: the Agent's refusal wipe is the guarantee (§23). |
| A pending row has no revision, so pruning it could never be detected as a gap. | Pending rows of sync nodes are never pruned; a sealed row older than 4× the window is pruned regardless (decision 27). `0` ("forever") is refused. |
| The app's column grant would allow un-sealing a row. | A trigger lets `revision`/`sealed_at` go only from NULL to a value, once. |

## 23. Phase 2B design review (2026-12-20)

Read-only review of both repositories before step 2B, reconciled with the
proto draft (task 2.3) and recorded in ADR-0048 decisions 26–28. Where
this section differs from §6–§9, this section wins.

| Finding | Decision |
|---|---|
| `HeartbeatRequest` is a separate RPC that may reach another gateway replica, so the stream cannot resume from it (§7). | `Event.sync_status = 7` is sent first on every stream, after a snapshot commit and every 60 s; the gateway acts only on it. `HeartbeatRequest.sync = 11` is for display and metrics. |
| `HostInfo.engine_backend`/`awg_version` (§7 table) already exist from task 1.6. | Not added again. |
| §8.5 forbids deltas during a snapshot transfer, ADR item 3 allows removes. | `PEER_SYNC_MODE_REMOVE_ONLY`: removes only, the cursor does not move; the next delta repeats them. |
| §8.4 answers a gap with `SyncRequest{gap}`: an extra round trip. | A delta whose `from_revision` is not the cursor gets `FAILED_PRECONDITION` with `SyncAck{durable_revision}`; `SyncRequest` only for an invalid snapshot or a corrupt store (`SyncRequestReason`). |
| A protocol number field duplicates the capability string. | Dropped; `peersync.v1` versions the protocol. |
| ADR item 3 needs a store identity and a digest. | `SyncStatus.store_id`, `desired_digest` (SHA-256 over `"<peer_id> <generation>\n"`, sorted, probe peers included) and `desired_count`. A changed `store_id` or a lower cursor forces a `cursor_regressed` snapshot; a digest mismatch a `digest_mismatch` snapshot. |
| A writer can read "no sync row" just before a node joins sync and commit after its first snapshot is read; that change would reach neither path. | Mailbox jobs are still queued; on a sync node a job writes the missing change row for its (peer, generation) instead of using the mailbox (decision 28). |
| A snapshot that omits revoking peers can never confirm their revocation (`markRevoked` needs the generation). | Snapshots carry removes for revoking peers at their generation. |
| Decommission revokes certificates and clears the stream in one transaction; waiting for an engine result would change API behaviour. | No "remove all" message; the Agent's refusal wipe (about 50–65 s) is the guarantee (ADR item 7 amended). |
| On the Agent, deleting the desired record before the engine remove loses the key the engine needs. | The Agent keeps the public key in its pending per-peer state until the remove is read back (task 2.5). |
| Renewals write no upsert before Phase 3, so a `not_after` set now would remove renewed customers. | `Peer.not_after` is defined and left unset until Phase 3. |
| Probe peers sent outside the log would make snapshots irreproducible. | Probe peers are logged; on sync nodes the prober skips the mailbox (decision 26 as amended). |
| Pending rows of an offline sync node are sealed only while it is connected. | A worker sealer seals every sync node, with an alert on the oldest pending row (task 2.4/2.7). |
