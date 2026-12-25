# ADR-0048: Instant Connect — node revision sync, fleet-wide peers and local switching

- **Status:** Accepted (direction and owner decisions). Implemented in
  phases; each phase lands only when its gate passes. All owner decisions
  are taken (see the table).
- **Date:** 2026-12-20
- **Plan:** [docs/roadmap/instant-connect-final-plan.md](../../roadmap/instant-connect-final-plan.md)
  holds the full design, the verified facts it rests on, the tests and the
  rollout. This ADR records the decisions; where the two differ, this ADR
  wins and the plan is corrected.
- **Amends (as each phase lands):**
  [ADR-0006](0006-vpn-engine-abstraction-and-3x-ui.md),
  [ADR-0019](0019-agent-command-mailbox.md),
  [ADR-0025](0025-multi-engine-nodes-ipv6-and-tiers.md),
  [ADR-0028](0028-peers-outlive-disconnect.md),
  [ADR-0030](0030-one-command-node-setup.md),
  [ADR-0039](0039-permanent-probe-peer.md),
  [ADR-0040](0040-location-and-health-aware-auto.md).

  Each of these gets a dated `## Amendment` section, an *Amended by
  ADR-0048* note and an updated README row in the pull request that
  changes the behaviour it describes, not before.

## Context

Switching country in the app takes about 15–20 s, and every switch
interrupts other customers. The causes, verified in code (plan §2):

- `POST /api/v1/vpn/connect` revokes the device's peer and creates a new
  one on a node of the new region (`internal/vpn/service.go`). A device
  has at most one live peer (`vpn_peers_one_live_per_device_uq`).
- The new peer travels through:
  - the job queue (worker poll 1 s);
  - the `agent_commands` mailbox (result poll 150 ms);
  - the node gateway (dispatch every 250 ms);
  - the Agent's batch window (1 s, `routevpn-agent`).

  Together these take about 2–3 s.
- 3x-ui applies every client change by resetting **all** sessions on the
  inbound for about 15 s (ADR-0006, peer finding 6). This is the main
  delay, and it hits every other customer on the old and the new node.
- The Android app polls `GET /api/v1/vpn/connections/{connectionID}`
  every second and holds no configuration for any other region. This is
  reported from the `routevpn-android` repository; it cannot be verified
  here.

The product owner asked for an instant region switch, with the Core kept
as the only source of truth and every node holding the peers it may need.
The design was reviewed by the architecture and security roles before
this ADR was accepted. Their required changes are part of the decision
below.

## Decision

### Architecture

1. **The Core stays the single source of truth.** Agents and apps hold
   copies derived from it, each with a revision.

2. **Direct AmneziaWG engine on each node.**
   - The Agent drives `amneziawg-go` over the WireGuard UAPI and changes
     one peer without `replace_peers`.
   - A multi-peer `set` is **not** assumed to be atomic. Changes go in
     bounded batches, and the Agent reads the engine back. Each peer is
     reported from what the engine actually holds, and no public key
     outside the desired set may remain in the engine.
   - 3x-ui stays a supported engine during the migration.

3. **Node-scoped revision sync** on the existing mTLS `Connect` stream:
   - **Revisions and deltas:**
     - Every desired-state change writes a per-node revision.
     - The gateway sends snapshot-consistent deltas, with a chunked,
       resumable snapshot as the fallback.
     - Removes are never held back: a removes-only message may be sent
       while a snapshot is being transferred.
   - **Acknowledgement:**
     - The Agent persists before it acknowledges.
     - A **durable receipt** (`SyncAck`, `durable_revision`) is kept apart
       from **engine apply results** (`PeerApplyStatus`).
     - Only an engine result activates or revokes an installation.
     - Results count only for installations on the reporting node.
   - **Generations:** operations are generation-aware. A remove older than
     the desired generation is ignored, and tombstones keep a removed peer
     from coming back at an older generation.
   - **Desired set:** the node's desired set includes its permanent probe
     peers (ADR-0039).
   - **Cursor safety:**
     - On every stream open the gateway resumes from the cursor the Agent
       *reports*.
     - A cursor below the Core's stored value, or a changed `store_id`
       (random, created with the Agent's store), forces a snapshot and an
       alert. This covers a node or `agent.db` restored from an old copy.
     - The heartbeat carries a digest of the desired set at
       `durable_revision`, and a mismatch forces a snapshot. This replaces
       the 15-minute full reconcile as anti-entropy on sync nodes.
   - **Abuse limits:** `SyncRequest` snapshots are rate-limited per node.

4. **Fleet-wide installations.**
   - Each eligible device is installed on each eligible node with one
     stable address per family.
   - `vpn_peers` stays the per-(device, node, engine) row, so sessions,
     usage and events keep working.
   - The eligibility reconciler re-checks eligibility inside the inserting
     transaction, under the same locks and lock order as `Connect`. It runs
     below the revocation job priority (50).

5. **Local switching on Android.**
   - The app caches a network profile from
     `GET /api/v1/devices/{deviceID}/network`.
   - The profile holds no private keys and lists only nodes in regions the
     plan allows. An ineligible device gets 404.
   - A switch only reconfigures the tunnel and never waits for the network.
   - `POST /api/v1/vpn/connect` remains the fallback and stays for older
     apps. Its fleet branch re-checks entitlement under row locks.

6. **Mixed fleet.**
   - Nodes without `peersync.v1`, and every 3x-ui engine, keep today's
     mailbox path unchanged.
   - Revision sync needs `peersync.v1` only.
   - Fleet installations additionally need `fleet_address.v1` and an awg
     engine.
   - Revision sync is decided **per node**, not per engine (decision 24):
     an Agent advertises `peersync.v1` only with `ENGINE_BACKEND=awg`, so a
     node with a 3x-ui engine (ADR-0025) stays entirely on the legacy
     mailbox and reconcile path.
   - Proto changes are additive within v1, and migrations are
     expand/contract.

7. **Revocation.**
   - **Priority:** every revoking reason has priority 1 — device removal,
     key rotation, subscription suspend or end, bandwidth limit, account
     suspend or delete, and plan downgrade (region or tier removed). Drain
     and other operational removals have priority 0.
   - **Key rotation** is a revoke followed by new installations, never an
     in-place upsert. A leaked key opens every node, so it must leave every
     node.
   - **Expiry on the node.** Each installation carries `not_after`, the
     subscription's `ends_at`. The Agent removes the peer itself when that
     time passes, using the Core's clock (the offset the heartbeat already
     measures), even with no connection to the Core. A renewal sends an
     upsert at a higher generation with the new `not_after`.
   - **Decommission** stays one transaction (decision 28): it revokes the
     node's certificates, clears its stream and records a priority remove
     per live peer in the change log. No "remove all" message is sent and
     nothing waits for an engine result. The guaranteed removal is the
     node lease below: once the gateway refuses the certificate, the Agent
     removes every peer (about 50–65 s). A decommissioned awg node must
     still be destroyed (runbook).
   - **Node lease** (decision 16): when the gateway refuses the node's
     certificate, the Agent removes every peer at once; after 24 h without
     any successful contact with the Core, it stops the engine.
   - **Key sharing** (decision 17): the Core detects a device with recent
     handshakes on more than one node and raises a metric and an alert. It
     does not block automatically.

8. **Node network baseline** (a separate nftables table
   `inet routevpn_awg`; **no engine interface exists unless the table is
   loaded**: the engine unit requires the baseline unit and checks the
   table before it starts):
   - **Scoped verdicts:** the table judges only traffic that touches an
     engine interface (`rvawg*`) or a fleet range. Everything else, such
     as an operator's own WireGuard or Docker, is left untouched, because
     a drop in any nftables base chain is final.
   - **Forward:** engine interface → uplink is allowed; towards an engine
     interface only `ct state established,related`; nothing else involving
     an engine interface or a fleet range is forwarded.
   - **Uplink:** packets that arrive on any non-engine interface for a
     fleet address are dropped at `prerouting` priority `raw`, before
     conntrack reverses NAT (in the forward chain this would drop every
     reply).
   - **Customer isolation:** traffic from an engine interface to an engine
     interface is dropped (IPv4 and IPv6). Customers cannot reach each
     other.
   - **The node itself:** input from an engine interface is dropped except
     established/related traffic (and ICMP echo, if enabled). sshd, the
     panel and every other local service are unreachable through the
     tunnel, on the server address and on the node's public addresses.
   - **Egress:** customers cannot reach these destinations:
     - private, CGNAT, link-local and ULA ranges;
     - the RFC 6890 special-purpose ranges (IPv4 `0.0.0.0/8`,
       `127.0.0.0/8`, `192.0.0.0/24`, `198.18.0.0/15`, `224.0.0.0/4`,
       `240.0.0.0/4`, `255.255.255.255`; IPv6 `::1`, `fe80::/10`,
       `ff00::/8`, `::ffff:0:0/96`, `64:ff9b::/96`, `64:ff9b:1::/48`,
       `100::/64`, `2002::/16`);
     - TCP port 25 on any address (decision 18).
   - **IPv6 router advertisements:** `accept_ra=2` on the uplink is set
     before forwarding is enabled.
   - **Never touched:** `/etc/nftables.conf`, other tables, `wg*`/`awg*`
     interfaces. The table is reloaded when `nftables.service` restarts
     or reloads.
   - **Host overlap:** the Agent reports the engine not ready if the
     host's own addresses or routes overlap a fleet range.

9. **Engine privilege.**
   - **The engine process:** `amneziawg-go` runs as a dedicated non-root
     user with `CAP_NET_ADMIN` only and a hardened unit (`NoNewPrivileges`,
     `ProtectSystem=strict`, `PrivateTmp`, `DeviceAllow=/dev/net/tun`,
     restricted address families and system calls). Running it with no
     capabilities is not possible on the pinned build: it always sets the
     TUN's MTU (`SIOCSIFMTU`), which needs `CAP_NET_ADMIN`.
   - **The UAPI socket** is owned by the engine user, group
     `routevpn-uapi`, mode 0660, in `/run/amneziawg` (mode 2750, owner
     the engine user, group `routevpn-uapi`; the setgid bit gives the
     socket its group). The engine would create it with umask 077, and it
     exits when anything changes the socket's mode or owner after it
     starts (it watches the socket for attribute changes). So the unit's
     launcher, already running as the engine user, binds the socket with
     mode 0660 and passes it to the engine (`WG_UAPI_FD`); nothing changes
     it afterwards. No root step changes ownership inside that directory,
     which would allow a symlink attack. Only the Agent is in the group, and the Agent checks
     the directory and socket modes and the engine's uid (`SO_PEERCRED`,
     never uid 0) before it sends anything.
   - **Keys and logging:**
     - The UAPI client drops `private_key` and `preshared_key` while
       parsing and never logs raw UAPI text.
     - The engine receives its key only over UAPI; no config file holds
       it.
   - **Validation:** the Agent accepts a peer only with exactly one /32
     inside the fleet range (plus exactly one /128 when the engine has an
     IPv6 range), unique across peers. The engine would otherwise move a
     duplicate address to the newest peer silently.
   - **Peer limit:** the pinned engine refuses more than 65,536 peers per
     interface (`MaxPeers`); the Agent refuses them first.
   - **Node clock:** nodes run NTP.

### Owner decisions (2026-12-20)

Numbered as in plan §18.

| # | Question | Decision |
|---|---|---|
| 1 | Engine data plane | **Userspace `amneziawg-go`**, pinned by version and commit (v3.1.20261116 @08fe3d3, the build the Agent's tests use). The kernel module is not used. |
| 2 | Supported node OS and kernel | **Debian 13 (trixie) with its stock kernel**, on every node and on the Core host. Engine and nftables packaging target Debian 13 only. Phase 1 CI runs the engine tests in a `debian:13` container; since a container uses the runner's kernel, the kernel-dependent results (TUN, nftables, forwarding, reboot order) count only when repeated on the Debian 13 test nodes, whose `uname -r` goes in the Phase 1 report. |
| 3 | Xray routing rules to rebuild | **None.** 3x-ui was used only to manage AmneziaWG. The node gets the network baseline above (decision 8 of the Architecture list). |
| 4 | First test | **Several nodes from the start.** CI runs the Core with two Agents (a two-node e2e added in Phase 2). The first real rollout is a test group of nodes in different regions with staff devices only, then a canary, then node by node. |
| 5 | Billing counters | **The most exact count available:** the engine's per-peer byte counters, which count every byte the tunnel carries for that peer, with the existing reset-safe epochs (ADR-0021). Phase 1 test 10 calibrates them against transfers of known size, including whether AmneziaWG junk packets are counted. The result is added to this ADR before usage from awg nodes is billed. |
| 6 | Installation scope | **All eligible nodes.** |
| 7 | Fleet address ranges | **IPv4 `10.200.0.0/16`:** 65,536 addresses, 65,532 usable after the network, server, probe and broadcast addresses (`ipam.PoolSize`). **IPv6:** one ULA `/64`, generated at random per RFC 4193 when Phase 3 starts. **Overlap checks:** the Core refuses to start if a fleet range overlaps an existing node pool or `NODE_SETUP_POOL_SUPERNET`; creating or changing a node pool, and automatic pool choice, reject any prefix that overlaps a fleet range. |
| 8 | Retention, active window, revocation objective | **Retention:** change log kept **7 days**, and the active-node window is also 7 days, so a node seen within it never loses unreceived changes; an older cursor gets a full snapshot. **Revocation:** within **15 seconds**, measured end to end from the entitlement change's commit (`RevokePeers.RequestedAt`; for expiry, the subscription's `ends_at`) until every online node (stream fresh within 90 s) has reported `PeerApplyStatus` for the remove. Pending revocations are alerted on online **and** offline nodes. An offline node stays visibly *revocation pending*; there is no offline exception. A burst test (1,000 devices revoked at once across two nodes) is part of the Phase 2 gate. |
| 9 | Profile validity | **As long as the plan is active.** `expires_at` is the active subscription's `ends_at`, which moves when the plan is renewed or extended. The app refreshes the profile (with `ETag`, so normally a 304) at sign-in and app start, when the tunnel comes up, on network change and periodically while in use. A switch never waits for a refresh. |
| 10 | `pg_notify` wake-up | **Not now.** The gateway's existing 250 ms tick checks for new revisions. Phase 2 measures whether it meets the targets. |
| 11 | Push (FCM) invalidation | **Not now.** Enforcement does not depend on the profile; refresh and expiry are used. |
| 12 | Android key storage hardening | A separate Android task, independent of this work. |
| 13 | Selection reporting endpoint | **Not added.** |
| 14 | `CLAUDE.md` in `routevpn-agent` | **Added** in Phase 0. |
| 15 | Fleet pool model | **Separate fleet pool** (plan §5.4.1, option B). Per-node `ip_pools` and the 3x-ui path's IPAM stay exactly as they are. |
| 16 | Node lease (enforcement while a node is cut off from the Core) | **Decided:** the Agent removes all peers at once when the gateway refuses its certificate, and stops the engine after **24 h** without any successful contact with the Core. Expiry (`not_after`) is already enforced locally. A Core outage longer than the lease would stop service on every node. |
| 17 | One device key used on several nodes at once (device-limit bypass) | **Decided:** detect it (the same device with recent handshakes on more than one node), and add a metric and an alert. Enforcement can follow later. |
| 18 | Outbound TCP port 25 (mail) from customers | **Decided:** block it in the node baseline, to protect the reputation of the nodes' addresses. |
| 19 | Peers per engine interface (Phase 1 design review) | **65,536**, the pinned engine's limit; plan test 8 runs at 65,536. The fleet's 65,532 addresses fit on one interface. |
| 20 | Key of a new awg engine | The Agent generates a server key once, at generation 0, so that the engine can be reported; the Core then adopts the engine under [ADR-0035](0035-core-managed-engine-settings.md) and may replace the key. An exception to ADR-0035's "no local generation" (see its amendment). |
| 21 | Installing Phase 1 awg nodes | By hand from the Agent's GitHub release (Debian 13). The Core's one-command node setup keeps serving the 3x-ui files until Phase 5. Amended 2026-12-21 by decision 55: the one-command setup also installs fleet nodes (`kind: fleet`); hand installation stays possible. |
| 22 | Generation fencing of an older `RevokePeer` | On awg engines in Phase 1; on 3x-ui with the Phase 2 capability gate. |
| 23 | Host firewalls | The awg installer refuses a node with Docker, ufw, firewalld or a drop policy on the host `FORWARD` chain unless the operator passes an explicit flag; it never edits their rules. |
| 24 | Scope of revision sync (Phase 2) | Only awg engines: the Agent reports `peersync.v1` only with `ENGINE_BACKEND=awg`. 3x-ui nodes stay on the mailbox path (no `replace_peers` resets are added to them). Decided 2026-12-20. |
| 25 | Writing the change log | A transaction that changes a peer's desired state only **inserts** a pending row (revision NULL) into `vpn_node_changes`, and only for nodes that have a `vpn_node_sync` row; it takes no lock on `vpn_node_sync`. A sealer assigns the node's revisions later, in its own short transaction holding that node's `vpn_node_sync` row lock, in id order. This supersedes the plan's write algorithm (§5.2), which bumped `desired_revision` inside the writer's transaction: transactions that touch two nodes (a connect that moves a device, the idle sweep, the revocation outbox) would take the node rows in no fixed order and could deadlock. Revisions stay gap-free per node and are assigned in id (insert) order within a seal batch; a writer that commits after a seal is sealed in a later batch; per-peer order is guaranteed by the peer's generation, which the Agent fences on. A rolled-back savepoint takes its rows with it. Migration 00048. |
| 26 | Change priorities | Priority 1 (enforcement): `device_revoked`, `key_rotated`, `subscription_suspended`, `subscription_ended`, `account_suspended`, `account_deleted`, `bandwidth_exceeded`, `admin`, `node_decommissioned`. Priority 0: `moved`, `idle` and new peers. A peer that becomes `failed` writes no change in Phase 2A; on sync nodes, failures come from `PeerApplyStatus` (Phase 2B). Probe peers are logged too (amended 2026-12-20, Phase 2B): replacing a probe peer writes an upsert for the new one and a remove for the old one, so snapshots and deltas stay reproducible; on sync nodes the prober skips the mailbox. |
| 27 | Retention guard and the two-node test | The active-node window equals the retention window (decision 8): a change is pruned after `RETENTION_NODE_CHANGES_DAYS` (default 7, 1–3650; 0 "forever" is refused) unless its node was in contact within that window and has not durably stored it yet. A pending change (no revision yet) of a sync node is never pruned, because its loss could not be detected as a gap. A sealed change older than 4× the window is pruned regardless of the node (a node that never acknowledges cannot grow the log without limit); the node then gets a `cursor_pruned` snapshot. Sealing can be reversed by no one: a trigger lets `revision`/`sealed_at` go only from NULL to a value, once. The Phase 2 two-node end-to-end test lives in the Agent repository's `e2e.yml`, which already sets up awg engines. |
| 28 | Phase 2B design (design review 2026-12-20) | **Cursor:** the gateway takes the Agent's cursor only from `Event.sync_status`, sent first on every stream; `HeartbeatRequest.sync` is for display and metrics. **Switch-over:** mailbox jobs are still queued for sync nodes; on a sync node a job does not use the mailbox but writes the missing change row for its (peer, generation) if there is none, so a change that committed while the node joined sync is never lost (index `vpn_node_changes_peer_generation_idx`). **Snapshots** carry removes for peers being revoked, at their generation. **`Peer.not_after`** is defined now and left unset by the Core until Phase 3 sends renewal upserts. **Decommission** needs no "remove all" message (item 7). **Migration 00048** also records the Agent's `store_id`, a requested full sync (`full_requested_at`/`_reason`) and the snapshot reasons `cursor_regressed` and `digest_mismatch`. Revisit the job fallback at Phase 3 scale. |
| 29 | Fleet range and existing awg pools (Phase 3 design review, D1) | The overlap check compares the fleet ranges only with 3x-ui (session) pools and the fleet supernet. A per-node pool on a fleet node is refused. Existing awg pools inside `10.200.0.0/16` that have history are ignored: they cannot be deleted and must not stop startup. This narrows decision 7's startup check. Decided 2026-12-20. |
| 30 | When a device gets a fleet address (D2) | Lazily, on the first profile request or connect. An address is reclaimed after 30 days without a handshake and kept in a 24 h quarantine before reuse. Decided 2026-12-20. Amended by decision 53 (connect only). |
| 31 | `max_peers` on fleet nodes (D3) | Fleet installations do not count; the CHECK is unchanged. Decided 2026-12-20. |
| 32 | Fleet rollout switch (D4) | `VPN_FLEET_MODE` = `off` (default), `staff` or `all`. A plan allow-list for the canary comes later (plan §16.1). Turning it off revokes fleet rows, throttled. Decided 2026-12-20. |
| 33 | IPv6 (D5) | The deployment's ULA /64 (`VPN_FLEET_IPV6_CIDR`, generated once by `cmd/admin fleet-ula`) is stored now. IPv6 installations stay off until the Debian 13 nodes verify the engine's IPv6 path. Decided 2026-12-20. |
| 34 | Admin states that remove installations (D6) | `disabled` and `draining` remove a node's fleet installations; `maintenance` and an unhealthy node keep them, and health gates only the profile list. Decided 2026-12-20. |
| 35 | Profile version (D7) | `GET /api/v1/devices/{id}/network` carries an opaque ETag; the app sends `If-None-Match`. Decided 2026-12-20. |
| 36 | Connections and config with several fleet rows (D8) | `GET /vpn/connections` and `GET /devices/{id}/config` show session rows plus the most recently used fleet installation per device. Decided 2026-12-20. |
| 37 | `not_after` (D9) | Stored on `vpn_peers`, equal to the subscription's exact `ends_at`, and part of deltas, snapshots and the fingerprint. Decided 2026-12-20. |
| 38 | Key sharing (D10) | Handshakes on two or more nodes within the same 3-minute window, twice in a row: a metric and an alert, no automatic block. Session overlap is not used, because sessions stay open 10 minutes after a switch. Decided 2026-12-20. |
| 39 | Fleet nodes are fleet-only (D11) | A fleet node serves only fleet installations and its probe peer. During the canary, devices outside the canary cannot use fleet nodes. Decided 2026-12-20. |
| 40 | Plan change (D12) | A plan change creates a new subscription, so installations churn on every eligible node. Accepted and documented. Decided 2026-12-20. Superseded by decision 49; since ADR-0056 the subscription keeps its row and installations stay. |
| 41 | Phase 3 load test (D14) | Core `tests/load/fleet` (build tag `load`, 65,000 devices × 20 in-process sync Agents) and the Agent's `test-awg` scale test at 65,533 peers on Debian 13. Plan task 3.4's "100k installations" is replaced by 65,000 devices (decision 19). Decided 2026-12-20. |
| 42 | Lock order for fleet installations (step 3D) | Creators of fleet installations hold the node's `vpn_node_sync` row FOR KEY SHARE; the sealer takes it FOR NO KEY UPDATE, so the two do not block each other; Decommission takes it FOR UPDATE before the node's peers. The reconciler locks devices FOR KEY SHARE SKIP LOCKED; the per-device job locks the device, then sync rows in node-ID order; renewals and removals lock only peer rows, in ID order. The fleet pool row is locked FOR NO KEY UPDATE. A concurrent test of reconciler, device jobs and connects against Decommission shows no deadlock and no live row left. Decided 2026-12-20. Completed by decision 49. |
| 43 | Install gate and throttle (step 3D) | No fleet installation is created on a node before its Agent has stored a first snapshot, nor while the node holds 4,096 provisioning fleet rows. Decided 2026-12-20. Amended by decision 54. |
| 44 | Address reclaim (step 3D) | Two-phase through `device_addresses.reclaim_requested_at`: after 30 days without a handshake the address is marked and the device's installations are revoked (`idle`); it is released into the 24 h quarantine once nothing is live. A handshake, a profile request or a connect cancels the mark. Decided 2026-12-20. Amended by decision 53 (a connect, not a profile request, cancels the mark). |
| 45 | "Staff" for `VPN_FLEET_MODE=staff` (step 3D) | An account that holds at least one permission, as in the dashboard. Decided 2026-12-20. |
| 46 | Key sharing (step 3D, refines decision 38) | Handshakes on two or more nodes within one 3-minute window, in two windows in a row, put the device in `vpn_key_share_suspects` (pruned after 24 h), a gauge and a warning alert. A device that switches back and forth within about 6 minutes can be counted; nothing is blocked. Decided 2026-12-20. |
| 47 | Sync details for fleet rows (step 3C) | `not_after` is sent in PeerSync upserts and is part of the Core's snapshot fingerprint for fleet rows only; the desired-set digest shared with the Agent stays `<peer_id> <generation>` (a renewal bumps the generation). Priority-1 removes beyond the next delta are sent as REMOVE_ONLY first. Leaving sync moves a node's fleet rows to revoking (`node_drained`) in one statement. A fleet snapshot chunk of 16,384 entries is at most about 3.1 MiB (dual stack, `not_after`, a 32-character engine ID), under the 4 MiB message limit. The fleet engine is `default`, IPv4 `10.200.0.0/16`, without IPv6; the capability is held for 10 minutes after it is last reported. Decided 2026-12-20. |
| 48 | Fleet API (step 3E) | `GET /api/v1/devices/{id}/network` is owner only (no staff or reseller path) and answers one identical 404 for every refusal, a full fleet pool included. Four rate limits fail closed: 120/hour per device and 600/hour per account on every request, and 6/hour per device and 100/hour per account on requests that allocate the address. Responses carry `Cache-Control: private, no-store` and `Vary: Authorization`; the ETag comparison is weak, and `expires_at` is part of the tagged content, so a renewal changes the ETag. `POST /vpn/connect` takes an optional `scope` (`session`, `fleet`). Admin nodes gain a `fleet` object, `/admin/peers` a scope filter, and `GET /admin/vpn/fleet` reports pools, installations and coverage (`nodes:read`; coverage is bounded to 5 s and may be `null`). `GET /app/config` reports `features.local_switching` only for mode `all`. Decided 2026-12-20. Amended by decisions 50 (coverage from the stored snapshot) and 53 (no allocation, so no allocate limits). |
| 49 | Revoking fleet installations (security review B1; amends decisions 40 and 42) | `revoke_peers` selects a target's **fleet** rows by current eligibility (the device active, its account active, the key the row was made with still active, an active subscription within its data limit), not by creation time, so a row a creator committed after the entitlement changed is revoked too; session rows keep the `RequestedAt` cut-off. Every revocation queues a follow-up device job 10 s later (`FleetRevokeFollowUp`), which removes what a still-open creator commits afterwards and what no longer matches tier, regions or mode (`node_drained`). Creator transactions are bounded (`statement_timeout` 5 s, `transaction_timeout` 8 s, both shorter than the follow-up delay). Creators hold the entitlement rows FOR SHARE in Connect's order (users → subscriptions → devices → device keys, ID order; the reconciler with SKIP LOCKED), so a suspension or device revocation waits for an open creator and its revocation job sees the new row. Usage terms are not locked; the follow-up covers the data limit. Lock order, complete: user → subscription → device → device key → `vpn_node_sync` (KEY SHARE) → per-node creation lock (`pg_advisory_xact_lock(480043, hashtext(node_id))`) → fleet pool → peer rows. A plan change no longer churns installations on nodes that still serve the new plan (decision 40 superseded). Decided 2026-12-20. |
| 50 | Fleet health off the hot paths (security review B2; amends decision 48) | Coverage (missing installations, the coverage gap), installation counts and late renewals are measured by their own periodic task `vpn_fleet_health` (every minute, 2-minute timeout), never by the reconciler or an API request. The coverage statement is linear: eligible devices are grouped by (tier, allowed regions) before the join with the nodes, and installations are counted with one index probe per eligible device's key. The result is stored in `vpn_fleet_health` (one row, migration 00065); `GET /admin/vpn/fleet` reads it and reports `missing`/`coverage_gap` as `null` when it is missing, older than 10 minutes or measured under another mode, with `coverage_measured_at`. Every periodic task exports its last success and an overdue threshold (`RouteVPNPeriodicTaskOverdue`). Decided 2026-12-20. **Amended 2026-12-21** ([Phase 3 load-test fixes](#phase-3-load-test-fixes-2026-12-21), finding 1): installations are counted per (node, device class) from one probe per eligible device's key, and only those counts are matched with the nodes; no statement joins devices with nodes. |
| 51 | Operator opt-in per fleet node (security review S1) | `vpn_nodes.fleet_enabled` (default `false`, migration 00062) is required for fleet eligibility (reason `not_enabled`, checked right after the admin state). It is set by `PUT /api/v1/admin/nodes/{nodeID}/fleet` `{"enabled": bool}` (`nodes:write`, MFA, audited as `admin.node_fleet_changed`; 409 for a decommissioned node). A node's Agent can no longer make it a fleet node by reporting `fleet_address.v1`. Turning it off revokes the node's installations like draining (`node_drained`, throttled to 4,096 per node and run). Decided 2026-12-20. |
| 52 | Sync hold (security review S2) | No fleet installation is created on a node, and no fleet connect is placed on it, until its `vpn_node_sync` row is 10 minutes old (`FleetSyncHold`, database clock). The row is deleted when a node leaves sync, so its age is the time in sync without interruption. The hold gates creation only; the reconciler reports such nodes as `sync_hold`. The gateway counts leave cycles per node class (`routevpn_nodegw_sync_cycles_total{class="fleet"|"standard"}`, no node IDs) and alerts on more than 3 an hour (`RouteVPNNodeSyncCycling`). Decided 2026-12-20. |
| 53 | Fleet address on connect only, capped per account (security review S3; amends decisions 30, 44 and 48) | Only a fleet connect allocates a device's fleet address or ends a reclaim mark; `GET /devices/{id}/network` reads only and answers the shared 404 while the device has no live address or its address is marked (the app then calls `POST /vpn/connect`). The allocate rate limits of decision 48 are removed with the allocation (the two read limits stay). An account holds at most `VPN_FLEET_ADDRESSES_PER_USER` live fleet addresses per family (default 0 = the plan's device limit), counted under the pool lock; addresses of revoked devices count until released. Over the cap a connect takes the session path (503 for `scope=fleet`) and `routevpn_vpn_fleet_address_limited_total` counts it. An address in quarantine goes back to a device of the account that released it (the lowest first), never to another account. Decided 2026-12-20. |
| 54 | Pending limit under concurrency (security review L4; amends decision 43) | Creators take the per-node creation lock (decision 49) before they count the node's provisioning rows and hold it to commit, so concurrent device jobs and reconciler runs cannot pass 4,096 together; a device job creates at most the room left. Fleet connects are exempt (one row per device, needed for the connect to work) and do not take the lock. Decided 2026-12-20. **Refined 2026-12-21** ([Phase 3 load-test fixes](#phase-3-load-test-fixes-2026-12-21), finding 3): a device job takes a node's lock only where its devices miss an installation, in one short transaction per node. |
| 55 | Fleet nodes in the one-command setup (2026-12-21; amends decision 21 and [ADR-0030](0030-one-command-node-setup.md)) | `POST /api/v1/admin/nodes/setup` takes `kind` (`standard`, the default and the earlier behaviour, or `fleet`; another value is `422`). `fleet` creates the node with **no pool** (no IPAM choice) and the command runs the release's `install.sh --engine awg --awg rvawg0:PORT:10.200.0.0/16`: the Agent with one AmneziaWG engine `default` on the IPv4 fleet range, no 3x-ui, Debian 13 only, no host-firewall override (`--allow-host-firewall` is never passed). `max_peers` is refused (`422`, fleet nodes add no session capacity, decision 31; the node stores the default 1000) and so is port 51820. `vpn_nodes.setup_kind` (migration 00066, `standard`/`fleet`, `NULL` for nodes created without the setup) records the kind, fixed at setup; IPAM refuses a pool for a `fleet` node, `setup-command` needs none for it. **Automatic opt-in:** with `auto_enable`, the probe success that enables a `fleet` node also sets `fleet_enabled` in the same update, only after the same transaction checked again that the default engine is on the fleet range (the probe's `check` already fails a `fleet` target whose engine is not, so it backs off); it is audited as the system, `system.node_auto_enabled` (`fleet_enabled: true`) and `system.node_fleet_auto_enabled` (`requested_by` = `vpn_nodes.created_by`, `from: false`, `to: true`), metric event `fleet_auto_enabled`. A node of another kind never gets `fleet_enabled` from a probe. An operator's earlier choice wins: changing the admin state or calling `PUT .../fleet` (even with the current value) on a waiting `fleet` node cancels `auto_enable`, audited `auto_enable_cancelled`. **Owner decisions:** the opt-in still happens when the creating administrator has since lost their roles or account (`requested_by` is recorded anyway, `null` if the account was deleted); on the fleet path the script installs `nftables`, `iproute2` and `kmod` with `apt-get` when `nft`, `ip` or `modprobe` is missing. The setup answers `503` for `fleet` unless `NODE_SETUP_AGENT_DIR` holds the six AmneziaWG files and, when it has a `VERSION`, Agent **v0.3.1** or later: v0.3.0's engine unit cannot bind UDP ports below 1024 (the default port 443); v0.3.1 adds `CAP_NET_BIND_SERVICE`. Devices still get fleet installations only with `VPN_FLEET_MODE` on and after the sync hold (decision 52). |
| 56 | Fleet placement on Auto (2026-12-22; amends [ADR-0040](0040-location-and-health-aware-auto.md)) | Every eligible device is installed on every usable fleet node, so a connect that returned the installation used last (else the rendezvous node) kept a device on its first node for good, wherever it connected from. With `SCHEDULER_AUTO_MODE=geo`, a connect **without a region** and with a known client location now chooses the node with ADR-0040's rules (`scheduler.PlaceFleet`): usable fleet nodes over the CPU, memory or uplink limit, or failing their probe while another passes, are left out; of the rest, the regions within `SCHEDULER_NEAR_BAND_MS` of the nearest form the band; the device keeps the node it used last unless that node's region is more than `SCHEDULER_MOVE_RTT_MS` farther than the best, over a limit or failing its probe while another node could take it (the move rule shared with session peers); otherwise the band's node with the highest load factor answers, ties in the device's rendezvous order (stable per device, spread over equal nodes). After the band come, for a distance move, the device's own node (still sound, and nearer than a node outside the band may be), then the other nodes; a node left for limits or probe comes last. Fleet nodes have no slot share, so the load factor alone ranks them. The connect answers with the device's **active** installation on the first node of that order that has one, else a provisioning one in the same order (a node just added is used once its row is active); it **creates** a row only when the device has none on a usable node (first use, so decision 54's exemption still covers exactly one row per device), on the first node of the order, then queues the device job. It reads the installations without a lock and locks and re-checks only the row it returns, so it never holds two peer rows (decision 42); when the rules do not choose, the installation used last is read again under its lock, as before. A row of the device's previous key (a rotation whose revocation job has not run) never answers, also when the new key's insert conflicts with it (security review of this decision, M1, L1, L2). `shadow` answers as before and records `routevpn_scheduler_fleet_shadow_total{agree}` and `…_fleet_shadow_rtt_saved_ms`; `geo` counts `routevpn_scheduler_fleet_placements_total{outcome}` (`kept`, `nearest`, `moved_limits`, `moved_probe`, `moved_distance`, and `no_location`/`relaxed`, where the earlier choice stands). With an unknown location (no Cloudflare location, or a request through one of the nodes' own addresses, as when the app reconnects with the tunnel up), with a region, in `legacy` mode or when every node is over a limit, the connect answers as before. A fleet node still never receives a session peer (decision 39). The location is used for this decision only and is never logged or stored. |

### Phase 1 measurements (2026-12-20)

Measured by the Agent's `make test-awg` gate (`AWG_GATE_SCALE=65536`) on
the pinned `amneziawg-go` over raw UAPI, in a container (Ubuntu 24.04.5
image, host kernel 6.18.44). The container uses the runner's kernel, so
these numbers do **not** replace the Debian 13 node run that decision 2
requires; that run, with its `uname -r`, is still to be recorded here.

| Measure | Result |
|---|---|
| Peers per interface | 65,536 accepted; peer 65,537 refused (`EINVAL`) |
| Fill to 65,536 (batches of 256) | 9.8 s for 64,534 peers, about 6,570 peers/s, 16.5 s CPU |
| Memory | RSS 1.69 GB at 65,536 peers, about 26 KB per peer |
| Read-back at 65,536 peers | 17.9 MB `get`, 190–320 ms |
| 1,000-peer change at 65,536 | 400 ms apply; an existing peer lost no packets and kept its handshake; a new peer handshook in 1.4 ms |
| Remove all 65,534 peers | 0.72 s |
| No reset for other peers (test 2) | 10 and 1,000 peers added, updated and removed: 0 packets lost, handshake unchanged on both sides |
| Batch size | 256 peers per set; a 1,000-peer add took 135 ms in batches of 256 and 143 ms in one set |
| Failed set (test 9) | An invalid peer at position 500 fails the set: peers 1–499 stay, 501–1,000 are absent; the Agent's read-back corrects this |
| Engine restart (test 9) | After `kill -9` during a 20,000-peer set, a new engine started in 2.1 s with no peers; restoring 20,001 peers took 2.0 s |
| Counter calibration (test 10) | The counters include the AmneziaWG framing: a 1,000-byte datagram counts 1,072 bytes (44 bytes over the inner packet) and 1,104 with `s4=32`; junk packets before a handshake are counted too (180 bytes received, 122 sent for a handshake alone) |

Usage from awg nodes counts these framed bytes. Billing stays off for awg
nodes until the owner accepts that rule (decision 5).

### Phase 3 load test (2026-12-20)

The Core side of decision 41 is `tests/load/fleet` (build tag `load`;
[how to run it](../../testing/load-testing.md#fleet-load-test-adr-0048-phase-3)).
One process runs the real gateway (revision sync, sealing, deltas,
snapshots, engine results), the real worker code (`vpn_fleet_reconcile`,
`vpn_fleet_health`, `vpn_fleet_renewal_sweep`, the `revoke_peers` outbox
and `vpn.fleet_reconcile_device` jobs on a queue runner with the worker's
defaults) and one in-process sync Agent per node over mTLS. There is no
engine and no network. Fleet-eligible accounts, subscriptions, devices,
keys and fleet addresses are inserted in bulk. The sync hold is skipped by
ageing the sync rows. The periodic tasks run back to back under their
production time limits.

**Hardware: container run.** PostgreSQL 19.0 in a Docker container with
default settings (`shared_buffers` 128 MB, `work_mem` 4 MB,
`max_wal_size` 1 GB), on the same host as the test process (4 CPUs,
15 GB RAM, Go 1.27.5). The host's disk and CPU are shared with other work,
so these numbers show orders of magnitude and plan shapes, not capacity.

**Scale:** 65,000 devices × 20 nodes = 1,300,000 installations, in five
runs. Run 1 stopped at the sweep's first overrun, which then failed the
test at once (the test now records an overrun and goes on). Runs 2 and 4
were cut off by Docker daemon restarts during the sweep. Run 3 lost an
Agent stream to the gateway's one-hour `MaxConnectionAge` (the test's
Agent now reconnects, as a real Agent does). Run 5 completed. Single
values are from run 2, ranges are over the runs that reached the
measure, and the sweep, final check and end sizes are from run 5. Smoke
scale: 2,000 × 5.

| Measure | 65,000 × 20 | 2,000 × 5 |
|---|---|---|
| Backfill from an empty fleet to full coverage | **507–605 s**, 16 `vpn_fleet_reconcile` runs (81,920 a run, the pending limit), run time median 27.3 s, max 30.5 s (run 5: 31.7 s, 34.8 s); about 16 min at one run a minute | 3.7 s, 1 run |
| Backfill statements (mean per node) | insert 596 ms, missing 607 ms, unwanted 151 ms, pending count 1.3 ms | 107, 17, 4.4, 0.8 ms |
| `vpn_fleet_reconcile` with nothing to do | 11.4–21.2 s (run 1, before `ANALYZE` was added: 19.5–21.5 s) | 0.10 s |
| **`vpn_fleet_health`** (limit 2 min) | **33.3–38.6 s** over five runs, almost all of it the coverage statement (mean 33.7 s in run 2) | 0.07 s |
| `FleetRenewalDue`, nothing due | 1.6 s | 0.02 s |
| EXPLAIN ANALYZE: coverage / pending count / missing (one node) / unwanted (one node) | 34.9 s / 0.12 ms / 520 ms / 219 ms | 76 / 0.05 / 5.3 / 4.4 ms |
| Snapshot of one node (`BuildSnapshot`) | 0.28 s, 65,000 entries in 4 chunks; largest chunk **1.60 MiB (40 % of 4 MiB)**, all chunks 6.33 MiB | 0.01 s, 1 chunk of 0.19 MiB |
| Snapshot end to end (Agent's `SyncRequest` → Agent committed) | 0.30 s (BEGIN → commit 0.06 s) | 0.02 s |
| Largest delta message | 0.40 MiB | 0.19 MiB |
| Revocation, one account at a time (n = 10): commit → removed on every node | median 982 ms, max 1,229 ms (queue pick-up 505–937 ms, seal 12–273 ms, sealed → engine result 26–54 ms) | median 978 ms |
| **Revocation burst:** 1,000 accounts suspended at once (20,000 removes, issued in 0.61 s) | all applied **14.75 s** after the first commit; per account median 7.7 s, p95 13.4 s, **max 14.1 s**; queue pick-up up to 13.9 s, sealed → engine result at most 196 ms. Over five full-scale runs the per-account maximum was 14.95, 14.13, 13.96, **15.31** and 13.97 s (wall clock 15.68, 14.75, 14.67, 15.84, 14.63 s) | 100 accounts: 2.33 s, max 2.15 s |
| Renewal by device jobs (`subscriptions.Extend` path), 2,000 accounts sampled | **316 s, 6 jobs/s** at concurrency 8 (about 3 h for 65,000 accounts) | 1,895 accounts in 65 s, 29 jobs/s |
| Renewal of every subscription by `vpn_fleet_renewal_sweep` alone (1,279,940 due) | **5 runs, 2,682 s (477/s)**: runs 1–4 cancelled at the 10-minute limit after 229,376, 249,856, 278,528 and 335,872 renewals, run 5 renewed the last 186,308 in 282 s; a 4,096-row batch took 8.4 s on average (max 13.5 s; EXPLAIN ANALYZE 9.4–9.7 s). With a run every 15 minutes, the last renewal comes after about 65 min | 9,475 in 0.68 s, one run |
| Database after the backfill | 1,980 MiB: `vpn_peers` 949 MiB (heap 322, indexes 627; the largest `one_live_per_device_node_engine_uq` 148, `fleet_live_address_uq` 127, `device_idx` 81, `pkey` 78, `user_idx` 75), `vpn_peer_events` 487 MiB (2.6 M rows), `vpn_node_changes` 430 MiB (1.3 M rows) | 34 MiB |
| Database at the end (run 5, after revocations and two renewals) | 2,746 MiB: `vpn_peers` 1,062 MiB, `vpn_node_changes` 800 MiB (2.6 M rows), `vpn_peer_events` 746 MiB (3.9 M rows) | 48 MiB |
| Gateway (run 5) | 6,504 deltas, 24 snapshot chunks, 1,300,000 activations and 20,060 removals applied; no PeerSync answer timed out, no event dropped by the per-node limits, no refused PeerSync, 634 digest checks and no mismatch; 15 streams closed at the one-hour `MaxConnectionAge` and reopened; no warning logged | no answer timed out, nothing dropped or refused, no mismatch, no warning |

All sanity checks passed: full coverage, no change by a no-op run, the
Agents' stored sets equal the database, and no suspended account's
installation is live or held by an Agent. Three results do not meet the
design:

1. **Coverage is not linear (decision 50).** The coverage plan probes
   `vpn_peers` once per (device, node) pair, not once per device:
   1,300,000 probes and 30.5 million index rows at full scale, against
   the test's bound of 1,365,080 rows (devices + installations + 4 ×
   nodes, the bound of `TestFleetCoverageIsLinear`). The smoke scale
   fails the same way: 10,000 probes, 98,400 rows, bound 12,020. The
   cause is in the `have` CTE. The planner estimates `e` × `vpn_nodes`
   under the tier and region join filter (`e.tier = ANY(n.tiers)`, the
   region test) at 26 rows where there are 10,000 (1.3 M at full
   scale). It then nests the LATERAL probe under that join, reads all
   of a device's installations for every node and drops the other
   nodes' rows by `p.node_id = n.id` ("Rows Removed by Join Filter":
   24.7 M). The cost is devices × nodes², and the task is at 34 s of its
   2-minute limit at 20 nodes. `TestFleetCoverageIsLinear` (120 devices
   of mixed tiers and regions on 8 nodes) gets a different plan and does
   not catch this. All devices in the load test have one tier and every
   region, which is the common case in production.
2. **The renewal sweep does not fit its limit at full scale.**
   Renewing every subscription at once took five sweep runs, and the
   first four were cancelled at the 10-minute limit. Each 4,096-row batch
   of `renewFleet` re-reads the whole due set to take the first 4,096 by
   `p.id`. With 1.04 M rows still due, the plan:
   - scans every live fleet installation;
   - joins it to devices, subscriptions, users and addresses by
     nested-loop index probes (1.28 M probes each);
   - sorts the 1.04 M due rows on disk (86 MiB) and keeps 4,096.

   That is 18.5 M buffer hits and 9.4–9.7 s per batch; the planner
   estimates 19 rows. The cost of a batch grows with the rows still due,
   so a mass renewal is quadratic: 317 batches, 2,682 s. Batches commit
   one by one, so a cancelled run keeps its work and nothing is lost.
   But the renewal gauge stays high for about an hour, and each
   cancelled run ends in an error. An installation whose old
   `not_after` passes before its batch comes stops on its node, because
   the Agent enforces expiry locally. Renewals made through
   `subscriptions.Extend` also queue device jobs and do not depend on
   the sweep alone (see finding 3 for their speed).
3. **Device jobs serialise on the creation locks.** A
   `vpn.fleet_reconcile_device` job walks every eligible node in ID
   order in one transaction. On each node it takes the creation lock
   (decision 54) and runs the gate and the candidate query, and it holds
   every lock to commit, even when nothing is missing (a job that only
   renews, in its own earlier transaction, still walks every node). Concurrent jobs
   therefore queue behind the first node's lock. At full scale one job
   spends about 160 ms in statements (renew 13 ms, unwanted 6 ms, 21 node
   state reads of 1.4 ms, 20 gates of 0.5 ms, 20 candidate queries of
   5.2 ms). Fully serialised, that is about 6 jobs/s, which is what was
   measured at concurrency 8. A mass renewal or plan change through
   device jobs takes hours.

The revocation burst sits at the 15 s objective (decision 8) at
1,000 accounts × 20 nodes. Four of five runs met it, and one missed it
by 0.3 s for its slowest accounts. Nearly all of the time is the queue:
the `revoke_peers` outbox jobs run 8 at a time with a 1 s poll. Sealing
and the gateway took at most 0.2 s per account. In the follow-up device
jobs after one burst, a job waited more than 5 s for a node's creation
lock. It hit the creator statement timeout and succeeded on retry
(finding 3).

Run 5 also showed that a full-scale run outlives the gateway's
one-hour `MaxConnectionAge`. 15 of the 20 Agent streams were closed and
reopened during the sweep, with no lost change, no refused PeerSync and
no digest mismatch.

### Phase 3 load-test fixes (2026-12-21)

The Phase 3 load test (decision 41; 65,000 devices × 20 nodes) found three
results that did not meet the design. The owner approved the fixes below.
Integration tests verify them on small databases with fresh statistics,
and the load test passed at full scale after them
([rerun](#full-scale-rerun-after-the-fixes-2026-12-21-run-6)). No schema change and no new index; the lock order of decision 49 is
unchanged.

1. **Coverage statement not linear (decision 50 amended).**
   - *Cause:* `fleetCoverageSQL` matched each eligible device with the
     nodes serving its class before it probed the device's installations.
     The planner estimated that product at 26 rows where there were 10,000
     (1.3 M at full scale) and nested the probe under it. Each device's
     installations were read once per node.
   - *Change:* each eligible device's installations are read once (the
     same LATERAL probe by device and key) and counted per (node, tier,
     allowed regions). Only those counts, nodes × classes rows, are matched
     with the nodes that serve the class.
   - *Tests:* `TestFleetCoverageIsLinear` (mixed tiers and regions) and
     `TestFleetCoverageIsLinearUniform` (one tier, every region, every node
     serving every device) compare the count with the pairwise count. They
     fail if a plan node handles more rows than devices + installations +
     4 × nodes, or if `vpn_peers` is probed more often than there are
     eligible devices.
   - *Test harness:* the plan tests had run `ANALYZE` as the application
     role, which PostgreSQL skips with only a warning, so they planned
     without statistics and missed this. They now run `VACUUM (ANALYZE)` as
     the owner. With statistics, the old statement fails both cases (480
     probes for 120 devices; 900 for 300); the new one probes once per
     device.
2. **Renewal sweep quadratic.**
   - *Cause:* every 4,096-row batch of `renewFleet` re-read and sorted
     every installation still due.
   - *Change:* a sweep reads the due devices once (one pass, like
     `FleetRenewalDue`). It orders them by their earliest old `not_after`,
     lapsed ones first, so the installations closest to their
     node-enforced expiry are renewed first. It then packs them into
     batches of up to 4,096 installations.
   - *Batch statement:* reads only its own devices. Eligibility and
     installations are read by per-device probes, and the rows are locked
     by primary key in ID order. The `UPDATE` renews a locked row only if
     it is still at the generation the statement read, still live and
     still due. A row another writer changed in between is skipped, for
     example a device job that renewed it, perhaps to a later `ends_at`
     than the sweep read. So a renewal never moves `not_after` back. The
     next sweep or device job renews the row if it is still due.
   - *Unchanged:* one short transaction per batch, generation + 1, the
     `renewed` event, the priority-0 upsert on sync nodes, and only peer
     rows locked, in ID order (decision 42).
   - *Device job:* uses the same statement with its own devices.
   - *New limit:* an installation that falls due after the sweep's read
     waits for its device job or the next run (15 minutes).
   - *Tests:*
     - `TestFleetRenewalSweepIsLinear` (16,000 installations of 8,000
       devices due on 2 nodes) explains the sweep's first batch statement
       again with everything due. No plan node may handle more rows than
       the batch itself (its 2,048 devices or its 4,096 installations,
       whichever is more) plus 16. The check of the change rows against
       `vpn_node_sync` is left out: it costs rows written × sync nodes,
       as for every change writer. The new statement's largest node is
       4,096 rows; the old one's is 16,000. The batches follow the old
       `not_after`; the old code renewed in ID order.
     - `TestFleetRenewalDueIsLinear` explains the two statements that read
       the whole due set: the sweep's batch list and the renewal gauge
       (`FleetRenewalDue`). It covers one device class and several, with
       nothing due and with everything due. Each statement reads
       `vpn_peers` in one scan, and no plan node handles more rows than
       the installations. They join no nodes, so they needed no change.
     - `TestFleetRenewalSweepBatches` covers a device with more
       installations due than a batch, and a sweep running at the same
       time as device jobs (each installation is renewed once).
     - `TestFleetRenewalNeverMovesBack`: a sweep that waits for a row a
       device job renews to a later `ends_at` skips it. Without the
       generation check it moved `not_after` back.
3. **Device jobs serialised on creation locks (decision 54 refined).**
   - *Cause:* a job walked every eligible node in one transaction and held
     each node's creation lock until commit, even with nothing to create.
   - *Change:* the job first reads, without locks, which eligible nodes
     (past their sync hold, holding a first snapshot) miss an installation
     of its devices. Only on those does it open one bounded transaction
     per node, in node ID order, taking the locks in the order of decision
     49: entitlement rows FOR SHARE, sync row FOR KEY SHARE, creation
     lock. It reads the candidates again under the locks.
   - *Unchanged:* the pending limit, the first-snapshot gate, the sync
     hold, and the B1 follow-up. Every creator transaction is still
     bounded to 8 s, so it ends before the follow-up runs.
   - *New:* a job with nothing to create takes no creation lock. A node
     that fails no longer rolls back the job's other nodes; the job
     retries.
   - *Not changed:* a node at its pending limit still counts as missing
     in the unlocked read. So while it is throttled, a job whose devices
     miss it still takes its creation lock, only to find no room.
   - *Test:* `TestFleetDeviceJobLocksOnlyMissingNodes`. Jobs with nothing
     to create, and a renewal-only job, finish while another transaction
     holds every creation lock. A job missing one node does not wait for
     another node's lock. A job does wait for the lock of a node it
     creates on. The old code fails at the first case: it waited for the
     lock until its deadline. `TestCreateForDevicesRechecksUnderLocks`: a
     device revoked, or an account suspended, after the unlocked read
     named the node gets no installation there.

#### Full-scale rerun after the fixes (2026-12-21, run 6)

Same container host and settings as runs 1–5 (`FLEET_LOAD_DEVICES=65000
FLEET_LOAD_NODES=20 FLEET_LOAD_REVOKE_SAMPLES=10
FLEET_LOAD_REVOKE_BURST=1000 FLEET_LOAD_RENEW_JOBS=2000`). The test
**passed**: every sanity check, the coverage-plan bound and every task's
time limit. The whole run took 1,009 s (runs 1–5: about 62 minutes).
After the backfill the test now runs `VACUUM (ANALYZE)` instead of
`ANALYZE`: the backfill leaves a dead index entry per installation
(`provisioning` → `active`) until it is vacuumed, as autovacuum would do,
and an index probe would otherwise count every installation twice.

| Measure | Before the fixes (runs 1–5) | After (run 6) |
|---|---|---|
| `vpn_fleet_health` (limit 2 min) | 33.3–38.6 s | 16.2–16.6 s |
| Coverage plan: largest node / bound | 26–30.5 M rows / 1.37 M | 1.30 M rows / 1.37 M |
| Coverage plan: probes of `vpn_peers` | 1.3 M (one per device and node) | 65,000 (one per device) |
| Mass renewal by the sweep (1,279,800 installations) | 2,682 s over 5 runs, 4 cancelled at 10 min | **250 s in one run** (5,113/s); due read 4.4 s, 314 batches of mean 0.77 s |
| Device jobs, 2,000 renewals (40,000 installations) | 5–6 jobs/s | **62 jobs/s** at concurrency 8; no job took a creation lock |
| Revocation burst, 1,000 accounts: slowest account | 13.96–15.31 s | 13.80 s (wall clock 14.40 s) |
| Revocation, one account: median / max | about 0.94–0.98 s | 0.98 s / 1.24 s |
| Backfill to full coverage | 507–605 s, 16 runs | 498 s, 16 runs of 22.5–30.5 s |
| Reconcile with nothing to do | 11.4–21.2 s | 12.3–20.3 s |
| `FleetRenewalDue`, nothing due | about 1.6 s | 2.2 s |
| Database after backfill / at the end | 1,969–1,980 MiB / 2,746 MiB | 1,978 MiB / 2,877 MiB |
| Gateway | 0 timeouts, drops, refusals or mismatches | 0 timeouts, drops, refusals or mismatches; 219 digest checks matched |

The revocation burst still sits close to its 15 s objective (decision 41);
nearly all of it is the `revoke_peers` outbox queue, which this work did
not change. The reconciler's idle run (12–20 s a minute) and the
database size are unchanged.

### Phases and gates

| Phase | Name | Gate to pass before the next phase depends on it |
|---|---|---|
| 0 | Architecture and ADR | This ADR; the Agent's `CLAUDE.md`; baseline metrics `routevpn_vpn_peer_ready_seconds` and `routevpn_vpn_first_handshake_seconds` in Prometheus |
| 1 | Direct AWG engine | **Hard gate:** plan §15.2 tests 1–10. They include no session reset for other peers, the network baseline (isolation, input, special ranges, boot order), UAPI atomicity, 65,536 peers (the engine's limit) and counter calibration. Tests 7 and 8 must pass on the Debian 13 test nodes (decision 2) |
| 2 | Revision sync | Plan §15.3, including the two-node e2e, the 15 s revocation objective and the burst test, a restored Agent store, and the reconciler race |
| 3 | Fleet-wide peers | Entry: fleet pool B (decided). Exit: plan §15.4 and the load test (65,000 devices) |
| 4 | Android | Plan §15.5; a measured real-device switch |
| 5 | Production | Test node group (several regions, staff devices only) → canary → node by node, with drain and rollback (plan §16) |

If the Phase 1 no-reset test (2) or scale test (8) fails on the pinned
build, the work stops at Phase 1 and this ADR is revisited.

## Consequences

**Better:**
- A region switch becomes a local tunnel change on the phone.
- Once the Phase 1 hard gate passes, no customer's session is reset by
  anyone else's change.
- Offline nodes catch up by themselves.
- Revocation has its own priority path, a measured objective, local expiry
  on the node and anti-entropy.
- Customers are isolated from each other and from the node, which was not
  written down for the 3x-ui path.

**Harder:**
- **Capacity:**
  - Every node holds every eligible device's peer, so it holds far more
    peers than today.
  - At most 65,532 devices (minus addresses in the 24 h quarantine) can
    hold a fleet address. Beyond that a device stays on the legacy connect
    path until an operator widens the range.
- **Keys and privacy:**
  - One device key opens every eligible node, so revocation speed and key
    rotation matter more.
  - Every node now learns every eligible device's public key and address.
    These are public data, but a seized node exposes the device inventory.
- **Billing:** usage on awg nodes is counted on the engine instead of
  through 3x-ui.
- **Node operations:** nodes need a privileged engine unit, an nftables
  baseline and NTP, separate from the unprivileged Agent.

**Follow-ups:**
- Phase 1 measurements are recorded above (container run); the Debian 13
  node run of tests 7 and 8 is still to be added.
- The Core's Phase 3 load test is recorded above (container run, before
  the fixes): it failed on the coverage plan and the renewal sweep's time
  limit and reported the device-job lock serialisation. The three
  findings are fixed in the Core (*Phase 3 load-test fixes* above), and
  the full-scale rerun passed, so the Core's load-test part of the Phase 3
  exit gate is met in a container run. The Agent's scale test on Debian
  13 (A3) and a run with real Agents are still to come.
- When Phases 1 and 2 land, `docs/security/threat-model.md` gets:
  - a node data-plane row and a revision-sync row;
  - amended A7, A10/A11, T14/T36, T29 and T47;
  - updated Assets.

  `docs/security/security-checklist.md` gets the node items.
- The amended ADRs listed above are updated with each phase.
- `docs/roadmap/known-limitations.md` is updated when awg nodes ship.

## Alternatives considered

- **Keep 3x-ui and batch harder.** Every change still resets the inbound
  for about 15 s, for every customer on it. Rejected.
- **Warm one peer per region, not per node.** A switch within a region
  would still need the Core, and failover between nodes would stay slow.
  Rejected in favour of all eligible nodes (decision 6).
- **Global revision as the Agent's cursor.** Changes to other nodes would
  make a node look behind, and lag would be meaningless. Rejected for
  node-scoped revisions; a global ID is kept for audit only.
- **One acknowledgement for "stored" and "applied".** A node could report
  a revocation complete while the peer still passes traffic. Rejected:
  durable receipt and engine result are separate messages.
- **Trust the gateway's stored cursor.** A node restored from an old copy
  would silently skip removes. Rejected: the Agent's reported cursor,
  `store_id` and a digest decide.
- **Key rotation as an in-place upsert.** It could leave the old public
  key in the engine. Rejected: rotation is a revoke plus new
  installations.
- **`LISTEN/NOTIFY` now.** It adds a new wake-up mechanism, and the
  existing 250 ms gateway tick is expected to meet the targets. Deferred
  (decision 10); Phase 2 measures it.
- **A separate `vpn_installations` table.** It would duplicate the peer
  state machine, sessions, usage and events, which are all keyed by
  `peer_id`. Rejected.
- **A token-authenticated protocol (as some providers use).** It would add
  a second, weaker control channel next to mTLS. Rejected.
- **Nullable `ip_pools.node_id` for the fleet pool.** It puts NULL into a
  column that existing node and pool code assume is set. Rejected in
  favour of a separate fleet pool (decision 15).
