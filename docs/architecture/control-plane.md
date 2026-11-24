# Control Plane Design

**Status:** Design. The node-facing parts are implemented in Phases 4–5.

## Desired state vs. actual state

The Core is a **desired-state** system:

- PostgreSQL records which peers *should* exist on which node (`vpn_peers`
  with allocated IPs and public keys), as decided by domain logic
  (subscriptions, devices, scheduler).
- Nodes hold the *actual* state in AmneziaWG, managed by 3x-ui.
- The worker converges actual to desired through idempotent Agent commands
  (`EnsurePeer`, `RevokePeer`). It also runs periodic `Reconcile` jobs that
  compare the full peer list on a node with the database and repair drift
  in both directions.

```mermaid
stateDiagram-v2
  [*] --> requested: device activated
  requested --> provisioning: ProvisionPeer job claimed
  provisioning --> active: Agent confirms EnsurePeer
  provisioning --> requested: transient failure (retry with backoff)
  provisioning --> failed: attempts exhausted (dead job, operator alert)
  active --> revoking: device revoked / subscription expired
  revoking --> revoked: Agent confirms RevokePeer
  revoking --> revoking: retry until confirmed
  active --> requested: reconciliation finds peer missing on node
  revoked --> [*]
```

"Active" means *configured on the node*. Whether a client is *connected* is a
separate fact, taken from AWG handshake telemetry and recorded in
`vpn_sessions` (see [modules/sessions.md](../modules/sessions.md)).

## Engine independence

The Core never speaks 3x-ui. The layers are:

| Layer | Interface | Implementation |
|---|---|---|
| Core domain | `vpn.Engine` interface (`EnsurePeer`, `RevokePeer`, `GetPeer`, `ListPeers`, `GetStatistics`) | `provisioning` calls it |
| Core → node transport | gRPC `AgentService` ([grpc/agent-protocol.md](../grpc/agent-protocol.md)) | Agent client in Core |
| Agent → engine | `VPNEngine` interface inside the Agent | 3x-ui adapter (first implementation) |

Swapping 3x-ui for direct `awg` management (or another engine) changes only
the Agent's adapter. See [ADR-0006](architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md).

## 3x-ui and AmneziaWG compatibility — verification gate

Upstream 3x-ui (MHSanaei) release **v3.7.0** release notes say it adds
*native AmneziaWG protocol support* that runs **outside Xray** (Xray has no
AmneziaWG inbound). Later commits add DKMS kernel module installation and
dual-stack IPv6 for AWG inbounds.

This has **not** been verified by this project. Before any adapter code is
written (Phase 5), the following must be done and recorded in ADR-0006:

1. Pin an exact 3x-ui release and record its version and checksum.
2. Install it on a test node. Confirm that AWG inbounds come up with the
   expected obfuscation parameters (Jc, Jmin, Jmax, S1, S2, H1–H4).
3. Document the exact HTTP endpoints, authentication (session cookie or API
   token), request and response schemas used for: create/update/delete AWG
   client (peer), list clients, read per-client traffic counters, read
   last-handshake time.
4. Confirm idempotency behaviour (create an existing peer, delete a
   missing peer) and counter semantics (reset on restart? on inbound edit?).
5. Confirm 3x-ui can bind its panel and API to `127.0.0.1` only.

If step 3 or 4 fails, the fallback is an Agent adapter that manages AWG
directly through `awg`/`awg-quick` and the kernel module. The domain is
unaffected either way.

## Trust model

- Android clients reach only Nginx. They never see node management
  interfaces or 3x-ui credentials.
- 3x-ui listens on localhost on each node. Only the Agent talks to it, with
  credentials stored locally on the node.
- The Agent authenticates to the Core with a node-unique client certificate.
  The Core authenticates to the Agent with its server/client certificate
  (mTLS both ways).
- The Agent opens an **outbound** connection to the Core for heartbeat and
  event streams, so nodes need no inbound management port from the
  internet. Command delivery happens over that persistent connection (see
  [grpc/agent-protocol.md](../grpc/agent-protocol.md#connection-model)).
