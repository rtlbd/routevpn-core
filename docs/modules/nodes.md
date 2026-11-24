# VPN Node Management

- **Status:** Planned (Phase 4). No code yet. The package boundary is reserved at `internal/nodes`.
- **Purpose:** Maintain the fleet inventory and each node's health.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Node registration via a one-time enrolment token, then an mTLS client certificate ([grpc/node-registration.md](../grpc/node-registration.md))
- Identity (UUID, certificate fingerprint), location (country, city, region code), public IP or hostname, AWG endpoint port and obfuscation parameters (Jc, Jmin, Jmax, S1, S2, H1–H4)
- Capacity: max peers, bandwidth class. Live metrics: CPU, memory, network throughput, active peers
- Health from heartbeats (missed heartbeats → `unhealthy`)
- Administrative state: `enabled | disabled | maintenance | draining`
- Recovery: unhealthy → healthy after N consecutive good heartbeats, then a Reconcile job

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `vpn_nodes`
- vpn_node_health (time series, retention-pruned)
- `vpn_node_capacity`

## Invariants and security rules

- A node's certificate fingerprint is unique and bound to exactly one node ID.
- Disabled, maintenance and draining nodes get no new peers. Draining nodes keep existing peers until they move.
- Health is derived from heartbeats. Nodes cannot set themselves enabled.

## API surface (planned)

- `GET /api/v1/vpn/servers (client-safe view: region, load bucket; no IPs of disabled nodes)`
- `GET/POST/PATCH /api/v1/admin/nodes`
- `POST /api/v1/admin/nodes/{id}/maintenance|drain|enable|disable`
- `POST /api/v1/admin/nodes/{id}/enrolment-token`

## Background jobs

- ReconcileNode

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- heartbeat timeout → unhealthy
- state transitions
- enrolment token single use
- certificate/node binding

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
