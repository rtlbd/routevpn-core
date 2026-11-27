# VPN Provisioning

- **Status:** Planned (Phase 5). Phase 3 implemented only the producer side
  of peer revocation: `vpn.revoke_peers` jobs on the `provisioning` queue,
  enqueued in the same transaction as the change that requires them
  (`internal/provisioning/outbox.go`, [devices.md](devices.md#revocation-outbox)).
  The Phase 5 handler must treat targets without peers as done. Phase 4
  added `vpn.reconcile_node` jobs (same queue), queued when a node recovers
  from `unhealthy` or is re-enrolled ([nodes.md](nodes.md#states)).
- **Purpose:** Make each node's peer set match the database, reliably.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Peer lifecycle state machine (see [control-plane.md](../architecture/control-plane.md))
- Create, update, revoke, get and list peers through the engine-neutral interface
- Client configuration generation (no private key; AWG obfuscation parameters from the node)
- Node assignment through the scheduler, address through IPAM
- Durable jobs (ProvisionPeer, RevokePeer, ReconcileNode) with retries, idempotency keys `peer:<id>:gen:<n>`, and `provisioning_events` history
- Reconciliation: periodic full diff per node; repairs missing and extra peers

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `vpn_allocations`
- `vpn_peers`
- `provisioning_jobs`
- `provisioning_events`

## Invariants and security rules

- **A successful provisioning response does not mean connected.** Connection comes from session telemetry.
- Every command carries a monotonically increasing `generation`. Agents ignore older generations, so commands can be safely retried or reordered.
- Domain changes and job enqueue share one transaction (outbox).
- Revocation always wins over provisioning for the same peer (generation ordering).

## API surface (planned)

- `POST /api/v1/vpn/connect (Idempotency-Key)`
- `GET /api/v1/vpn/connect/{peer_id} (config when active)`
- `POST /api/v1/vpn/disconnect`

## Background jobs

- ProvisionPeer
- RevokePeer
- ReconcileNode

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- idempotent retries
- agent unavailable → backoff → recovery
- reconciliation repairs drift
- revoke/provision race
- worker crash mid-provision

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
