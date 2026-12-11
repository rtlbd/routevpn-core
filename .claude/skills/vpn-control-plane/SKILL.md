---
name: vpn-control-plane
description: Working on RouteVPN's VPN control plane in the Core — AmneziaWG peers, provisioning jobs and the peer state machine, reconciliation, IPAM pools (IPv4/IPv6), node scheduling and tiers, node lifecycle, health and one-command setup, sessions from handshakes, usage accounting and bandwidth enforcement, client configuration rendering. Use for changes in internal/provisioning, nodes, ipam, scheduler, vpn, sessions, usage, nodeprobe.
---

# VPN control plane (Core side)

## Purpose
Change peer/node behaviour without breaking convergence, idempotency or the
binding 3x-ui/AmneziaWG constraints.

## When to use
Changes to `internal/{provisioning,nodes,ipam,scheduler,vpn,sessions,usage,nodeprobe,devices}`
or the related admin/customer endpoints. For the wire protocol also load
`agent-protocol`.

## Project context
- Desired state in PostgreSQL (`vpn_peers`, `ip_pools`, `vpn_node_engines`);
  actual state on nodes (AmneziaWG inside 3x-ui, driven by the Agent — **not
  in this repository**). Read `docs/architecture/control-plane.md` first.
- Module docs: `docs/modules/{vpn-provisioning,nodes,ipam,scheduler,sessions,usage,devices}.md`,
  `docs/operations/node-setup.md`.
- ADRs: 0006 (engine abstraction, 3x-ui verification gate + v3.12.0
  amendment), 0007 (client-generated keys), 0016 (entitlement snapshots,
  revocation outbox), 0019 (command mailbox), 0021 (reset-safe usage),
  0025 (multi-engine, IPv6, tiers), 0028 (peers outlive disconnect), 0030
  (one-command setup, probe).
- Jobs (queue `provisioning`): `vpn.provision_peer`, `vpn.revoke_peer`,
  `vpn.revoke_peers`, `vpn.reconcile_node`. Periodic: `vpn_reconcile_schedule`,
  `vpn_idle_peer_sweep`, `vpn_session_sweep`, `node_health_sweep`,
  `node_heartbeat_prune`, `agent_command_prune`.

## Required workflow
1. Identify which state you change: desired (DB), command (mailbox), or
   observed (heartbeats, handshakes, usage events).
2. Trace the state machine `provisioning → active → revoking → revoked | failed`
   and the `generation` rule (revocation bumps generation; stale results are ignored).
3. Write the change so it is correct under retries, reordering, Agent
   disconnects and a concurrent reconcile.
4. Test at service level with `dbtest`, and with the in-process Agent double
   over real gRPC where commands are involved (`internal/app/api/*_integration_test.go`,
   `internal/app/nodegw`).
5. Update the module doc's invariants/limitations sections.

## Technical rules
- The domain change and its job commit in one transaction (outbox).
- Commands are idempotent and carry only what the Agent needs (peer ID,
  public key, addresses, generation, engine ID) — never private keys or
  customer PII.
- "Active" means configured on the node; "connected" comes only from
  handshake telemetry (`vpn_sessions`). Never infer one from the other.
- Never trust client-reported status: connect re-checks account,
  subscription, device and entitlement server-side.
- IPAM: a node gets peers only while its pool equals the engine subnet;
  addresses are released by status change; the probe reserves one address
  (ADR-0030). Dual-stack allocation per ADR-0025; no IPv6 back-fill.
- Scheduler respects admin state (`enabled` only), health, capacity
  (`max_peers` ≤ 20 000), region and plan tiers.
- 3x-ui findings (ADR-0006): only 1.x/2.x obfuscation parameters; every peer
  change resets all sessions on an inbound — do not add periodic peer
  churn (this is why the probe is not periodic).
- Usage is pushed by Agents (`PeerUsage`); accounting must be reset-safe
  (ADR-0021); enforcement revokes with reason `bandwidth_exceeded`.
- Node health derives from heartbeats (silent detection 45–55 s).

## Security requirements
- A node may only affect its own peers: results accepted only for commands
  addressed to it, handshakes/usage only for its peers.
- Enrolment tokens (`rvn_enrol_…`) and node keys never appear in logs or
  responses beyond the single issuance.
- Admin node actions are audited and permission-gated (`nodes:*`, `peers:*`).

## Quality checklist
- [ ] Idempotent under retry and duplicate delivery; generation-safe
- [ ] Outbox transaction; no job enqueued after commit
- [ ] Works when the node is offline (`ErrNodeOffline` → retry), and on reconnect reconcile
- [ ] Metrics/alerts updated if a new failure mode exists (`docs/modules/*#metrics`)
- [ ] Known-limitations updated when behaviour is not verified end to end

## Validation
`make test-race`; `make test-integration` (provisioning, IPAM and scheduler
tests need PostgreSQL); `make e2e` for node enrolment/heartbeat. The real
Agent + 3x-ui path is only covered by the `agent-e2e` workflow — say so
when you could not run it.

## Common mistakes
- Treating a successful `EnsurePeer` as "user connected".
- Moving live peers automatically (not supported; documented limitation).
- Adding work that touches every peer on a node frequently (session resets).
- Assuming the Core dials nodes — it never does; the Agent dials out.
