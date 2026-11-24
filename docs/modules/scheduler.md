# Node Scheduler

- **Status:** Planned (Phase 5). No code yet. The package boundary is reserved at `internal/scheduler`.
- **Purpose:** Choose the node for a new peer.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Pluggable `Strategy` interface: `Select(ctx, Request) (NodeID, error)`
- Default strategy: filter (healthy, enabled, not maintenance or draining, region allowed by plan, below capacity), then score (free capacity, active peers, network load, priority, geographic distance to the requested region), then weighted pick among the top K to avoid thundering herds
- Sticky preference: reuse the device's previous node if it is still eligible

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- (reads) vpn_nodes, vpn_node_capacity, vpn_node_health

## Invariants and security rules

- **Never selects an unhealthy, disabled, maintenance or draining node.** Enforced in the filter and tested by property tests.
- Capacity is re-checked inside the allocation transaction (row lock on node capacity) to prevent overbooking.

## API surface (planned)

- (internal)

## Required tests

- filter excludes ineligible nodes (property-based)
- capacity race
- plan region restrictions

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
