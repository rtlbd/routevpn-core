# Control Plane Design

**Status:** Implemented in Phases 4–5. The Agent side lives in the
separate `routevpn-agent` repository.

## Desired state vs. actual state

The Core is a **desired-state** system:

- **Desired state.** PostgreSQL records which peers *should* exist on which
  node: `vpn_peers`, with allocated addresses and public keys. Domain logic
  decides this (subscriptions, devices, scheduler).
- **Actual state.** Nodes hold it in AmneziaWG, managed by 3x-ui.
- **Convergence.** The worker brings actual state to desired state:
  - through idempotent Agent commands (`EnsurePeer`, `RevokePeer`);
  - through `Reconcile` jobs, which send a node's full desired set and
    repair drift in both directions. They run when an Agent connects, on
    engine-restart and drift events, every 15 minutes, and on request.

```mermaid
stateDiagram-v2
  [*] --> provisioning: connect (peer created, ProvisionPeer queued)
  provisioning --> active: Agent confirms EnsurePeer (or Reconcile applies it)
  provisioning --> provisioning: transient failure (retry with backoff)
  provisioning --> failed: Agent rejects it, or attempts exhausted
  provisioning --> revoking: move / entitlement revoked
  active --> revoking: move / entitlement revoked / admin / idle (ADR-0028)
  revoking --> revoked: Agent confirms RevokePeer (or Reconcile omits it)
  revoking --> revoking: retry until confirmed
  revoked --> [*]
  failed --> [*]
```

- **What "active" means.** The peer is *configured on the node*. Whether a
  client is *connected* is a separate fact. It comes from AWG handshake
  telemetry and is recorded in `vpn_sessions`
  ([modules/sessions.md](../modules/sessions.md)).
- **A peer missing on its node** is repaired by reconciliation without a
  status change: the Agent re-adds the `active` peer.
- **Details** are in [modules/vpn-provisioning.md](../modules/vpn-provisioning.md).

## Engine independence

The Core never speaks 3x-ui. The layers are:

| Layer | Interface | Implementation |
|---|---|---|
| Core domain | `provisioning.Executor` (send one command, wait for its result) | `provisioning.Mailbox` ([ADR-0019](architecture-decisions/0019-agent-command-mailbox.md)) |
| Core → node transport | gRPC `AgentService.Connect` with `EnsurePeer`, `RevokePeer` and `Reconcile` ([grpc/agent-protocol.md](../grpc/agent-protocol.md)) | the node gateway |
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
