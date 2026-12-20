# Control Plane Design

**Status:** Implemented in Phases 4–5. The Agent side lives in the
separate `routevpn-agent` repository.

## Desired state vs. actual state

The Core is a **desired-state** system:

- **Desired state.** PostgreSQL records which peers *should* exist on which
  node: `vpn_peers`, with allocated addresses and public keys. Domain logic
  decides this (subscriptions, devices, scheduler).
- **Actual state.** Nodes hold it in AmneziaWG, managed by 3x-ui or, on
  `awg` nodes (ADR-0048), by the Agent directly.
- **Convergence.** The worker brings actual state to desired state:
  - through idempotent Agent commands (`EnsurePeer`, `RevokePeer`);
  - through `Reconcile` jobs, which send a node's full desired set and
    repair drift in both directions. They run when an Agent connects, on
    engine-restart and drift events, every 15 minutes, and on request.
- **Revision sync (ADR-0048 Phase 2B).** A node whose Agent reports
  `peersync.v1` with the `awg` backend converges differently: every
  change of its desired state is a row in the node change log, sealed
  into gap-free node revisions, and the node gateway streams them as
  `PeerSync` deltas (or a staged snapshot) from the cursor the Agent
  stores durably. The Agent acknowledges receipt (`SyncAck`) separately
  from the engine result (`PeerApplyStatus`); only the result makes a
  peer `active` or `revoked`. The desired-set digest the Agent reports
  replaces the periodic reconciliation. The decision to sync is per
  node and is taken by the gateway on the node's first `sync_status`;
  3x-ui nodes and older Agents keep the commands above unchanged. Jobs
  for peers of sync nodes still run: they write the change row their
  (peer, generation) needs if it is missing, so a change that committed
  while the node switched over is not lost.
  [modules/vpn-provisioning.md](../modules/vpn-provisioning.md#revision-sync-adr-0048-phase-2b)
- **Fleet installations (ADR-0048 Phase 3).** A peer has a scope:
  `session` (one per device, placed by Connect, the rules above) or
  `fleet` (the device's installation on every fleet node, at its one fleet
  address, created by the fleet reconciler of Phase 3D). Fleet rows travel
  only by revision sync: they get no per-peer jobs, are never in a mailbox
  `Reconcile`, never count against `max_peers` and are never taken by the
  idle peer sweep (the address reclaim revokes them as `idle` after 30
  days without a handshake on any node); deltas and snapshots carry their
  `not_after`. A node that leaves revision sync has its fleet rows revoked
  (`node_drained`) in one statement, and the mailbox reconciliation that
  follows removes and confirms them. Fleet nodes (`fleet_address.v1`, held
  with a 10-minute hysteresis, one engine named `default` on
  `10.200.0.0/16`) never receive session peers.
  [modules/vpn-provisioning.md](../modules/vpn-provisioning.md#fleet-installations-in-existing-paths-adr-0048-phase-3c)
- **The fleet reconciler (Phase 3D)** converges the fleet rows towards
  the desired state behind `VPN_FLEET_MODE` (`off`, `staff`, `all`): a
  periodic run every minute, a per-device job after a renewal, a first
  profile request or a connect, and a 15-minute renewal sweep, all
  idempotent. It creates only on nodes whose Agent stored a first snapshot,
  at most 4,096 pending rows per node; it removes set-based with a reason
  (entitlements priority 1, `fleet_disabled`, `node_drained`, `idle`
  priority 0) and renews by a new generation with the new `not_after`.
  Decommission takes the node's sync row first, so no creator can leave a
  live installation on a decommissioned node. With the mode on, Connect
  answers from a usable fleet node when there is one and falls back to a
  session peer otherwise.
  [modules/vpn-provisioning.md](../modules/vpn-provisioning.md#fleet-reconciler-adr-0048-phase-3d)

```mermaid
stateDiagram-v2
  [*] --> provisioning: connect (peer created, ProvisionPeer queued)
  provisioning --> active: Agent confirms EnsurePeer (or Reconcile applies it; on sync nodes an OK upsert result)
  provisioning --> provisioning: transient failure (retry with backoff)
  provisioning --> failed: Agent rejects it, or attempts exhausted
  provisioning --> revoking: move / entitlement revoked
  active --> revoking: move / entitlement revoked / admin / idle (ADR-0028)
  revoking --> revoked: Agent confirms RevokePeer (or Reconcile omits it; on sync nodes an OK remove result)
  revoking --> revoking: retry until confirmed
  revoked --> [*]
  failed --> [*]
```

- **What "active" means.** The peer is *configured on the node*. Whether a
  client is *connected* is a separate fact. It comes from AWG handshake
  telemetry and is recorded in `vpn_sessions`
  ([modules/sessions.md](../modules/sessions.md)).
- **A peer missing on its node** is repaired by reconciliation without a
  status change: the Agent re-adds the `active` peer. On a sync node the
  Agent restores its engine from its own durable store; a store that
  differs from the Core's is found by the digest and replaced by a
  snapshot.
- **`idle` needs a node that reports** (and applies to session peers
  only). Whether a peer is used is known
  from the handshakes its node reports, so a node that cannot report must
  not make its peers look unused. A peer is revoked as `idle` only after a
  full `VPN_PEER_IDLE_TTL` in which its node could have reported a
  handshake and did not:
  - the idle sweep leaves the peers of a node alone unless it is healthy
    and its heartbeat and stream are fresh;
  - the heartbeat that ends a gap of more than 5 minutes (a disconnected
    Agent, an outage of the gateway or of the whole Core, a restored
    database, an engine that was down) starts the idle clocks of the
    node's `provisioning` and `active` peers again;
  - ended sessions, where the sweep finds handshakes, must be kept at
    least one TTL: the worker refuses a `RETENTION_VPN_SESSIONS_DAYS` that
    is on and shorter than `VPN_PEER_IDLE_TTL`.

  See [ADR-0028](architecture-decisions/0028-peers-outlive-disconnect.md#amendment-nodes-that-could-not-report-2026-12-13)
  and [modules/vpn-provisioning.md](../modules/vpn-provisioning.md#idle-sweep-vpn_idle_peer_sweep).
- **Details** are in [modules/vpn-provisioning.md](../modules/vpn-provisioning.md).

## Engine independence

The Core never speaks 3x-ui. The layers are:

| Layer | Interface | Implementation |
|---|---|---|
| Core domain | `provisioning.Executor` (send one command, wait for its result) | `provisioning.Mailbox` ([ADR-0019](architecture-decisions/0019-agent-command-mailbox.md)) |
| Core → node transport | gRPC `AgentService.Connect` with `EnsurePeer`, `RevokePeer` and `Reconcile`, or `PeerSync` on sync nodes ([grpc/agent-protocol.md](../grpc/agent-protocol.md)) | the node gateway |
| Agent → engine | `VPNEngine` interface inside the Agent | 3x-ui adapter (first implementation, `routevpn-agent`) |

Swapping 3x-ui for direct `awg` management, or another engine, changes only
the Agent's adapter. See [ADR-0006](architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md).

## 3x-ui and AmneziaWG compatibility: verification gate

**The gate was run on 2026-11-27 against 3x-ui v3.10.0.** The Agent has
required **v3.12.0** since 2026-12-06; what changed is in
[ADR-0006's amendment](architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#amendment-3x-ui-v3120-2026-12-06).
The full results of the original gate,
including what was **not** verified, are in
[ADR-0006](architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#verification-results-3x-ui-v3100-2026-11-27).
In short:

- **Pin.** 3x-ui v3.10.0, release tarball sha256
  `b647a3e7d6695600bdd18cbfd34959991be09d4b1ad1e05efa790c0cf69ca40d`.
  AmneziaWG runs inside the x-ui process in userspace: no kernel module,
  no TUN.
- **Verified:**
  - binding the panel to loopback;
  - Bearer-token authentication (admin scope);
  - the inbound and its parameter validation;
  - public-key-only peers;
  - idempotency behaviour;
  - handshake and counter endpoints, and their reset semantics;
  - a real handshake with traffic between two 3x-ui instances.
- **Not verified:**
  - interoperability with the official Amnezia clients;
  - IPv6 at runtime;
  - the release notes.
- **Findings that bind the design:**
  - The Core accepts only the 1.x/2.x obfuscation parameters.
  - A node gets peers only while its pool equals the engine's subnet.
  - The Agent must validate keys and read back addresses (3x-ui accepts
    bad keys and silently replaces out-of-subnet addresses).
  - Every peer change resets all sessions on a 3x-ui inbound.

## Trust model

- Android clients reach only Nginx. They never see node management
  interfaces or 3x-ui credentials.
- 3x-ui listens on localhost on each node. Only the Agent talks to it, with
  credentials stored locally on the node.
- The Agent authenticates to the Core with a node-unique client certificate.
  The Core authenticates to the Agent with its server/client certificate
  (mTLS both ways).
- The Agent opens an **outbound** connection to the Core for heartbeats
  and the `Connect` stream, so nodes need no inbound management port from
  the internet. Commands are delivered over that persistent stream (see
  [grpc/agent-protocol.md](../grpc/agent-protocol.md#connection-model)).
- A node can affect only its own peers. Results are accepted only for
  commands addressed to it, and handshakes only for its own peers.
