# Node Scheduler

- **Status:** Implemented (Phase 5), in `internal/scheduler`. Since Phase 8
  it places peers on (node, engine) pairs and honours node tiers and IPv6
  pools ([ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md)).
- **Purpose:** Choose the node and engine for a new peer.

## Candidates

A candidate is one **engine** of a node (`vpn_node_engines`, one row per
`(node_id, engine_id)`). A node with one engine yields one candidate, with
engine `default`. A node whose Agent reports several engines (for example
two 3x-ui inbounds on different ports) yields one candidate per engine
([nodes.md](nodes.md)).

## Eligibility

`scheduler.Eligible` is the single place that decides whether a candidate
may receive a new peer. **Every** condition is required:

| Condition | Source |
|---|---|
| Enrolled | `vpn_nodes.enrolment_status` |
| `admin_state = enabled` (not disabled, maintenance or draining) | `vpn_nodes` |
| `health = healthy` | `vpn_node_status` |
| An Agent stream seen in the last 90 s | `vpn_node_status.stream_seen_at` |
| The Agent advertises `peers.v1` | heartbeat capabilities |
| The engine is `default`, or the Agent advertises `engines.v1` | heartbeat capabilities |
| The engine is reported and not withdrawn | `vpn_node_engines.withdrawn_at` |
| If the Core manages the engine (`engine_settings.v1`, ADR-0035), it runs the Core's server key and, once settings exist, the current settings and generation | `vpn_managed_engines`, `vpn_engine_settings`, `vpn_node_engines` ([engine-settings.md](engine-settings.md#states)) |
| The engine's IPv4 pool exists and equals its IPv4 subnet | `ip_pools`, `vpn_node_engines` |
| No IPv6 mismatch: if the engine has an IPv6 pool, the engine reports exactly that IPv6 subnet | `ip_pools`, `vpn_node_engines.ipv6_subnet` |
| The node's live peers (all engines) below `max_peers` | `vpn_peers` |
| The engine's live peers below its pool capacity: the IPv4 pool size, or on a dual-stack engine the smaller of both pool sizes | `vpn_peers`, `ip_pools` |
| The node serves the subscription's tier (`vpn_nodes.tiers`) | entitlement snapshot |
| The region is in the subscription's `allowed_regions` (if any) | entitlement snapshot |
| The region equals the requested region (if any) | request |

Notes:
- **`engines.v1`.** An Agent without it knows only one inbound and ignores
  `Peer.engine_id`, so it would put every peer on that inbound. Its
  engines other than `default` are therefore never used.
- **IPv6 mismatch.** 3x-ui replaces every address of a new client whose
  IPv6 address lies outside the inbound's IPv6 subnet, without an error.
  An engine with an IPv6 pool it does not report (or reports differently)
  is therefore not used at all, rather than used as IPv4 only.
- **Dual stack.** An engine is dual stack when it has an IPv6 pool equal
  to its reported IPv6 subnet. Its peers get an IPv6 address too. An
  engine that reports an IPv6 subnet but has no IPv6 pool is eligible and
  IPv4 only.
- **Tiers.** The tier is the subscription's snapshot of its plan's `tier`
  ([plans.md](plans.md)). The server list (`GET /api/v1/vpn/servers`)
  passes no tier, so it shows nodes of every tier.
- **Existing peer.** On a full node or engine, a device's *existing* live
  peer is still eligible (`HoldsSlot`), because it already counts towards
  both totals. It is not eligible if the node or engine is over capacity,
  for example after `max_peers` was lowered.

## Choice

1. **Sticky.** The device's previous engine is used if it is eligible. An
   empty previous engine (a peer from before Phase 8) means `default`.
2. **Same node.** Otherwise, if another engine of the previous node is
   eligible, the best-scored one is used.
3. **Spread.** Otherwise the eligible candidates are sorted by score, and
   one of the top 3 is picked at random, weighted by score. This spreads
   concurrent connects instead of piling them onto one node.

**Score** = node free share × engine free share, that is
`(1 − node live / max_peers) × (1 − engine live / pool capacity)`. Equally
loaded nodes thus prefer their emptier engine, and a nearly full pool
weighs as much as a nearly full node. `max_peers` is shared by all of a
node's engines.

**The choice is advisory.** `scheduler.Lock` locks the node row
(`FOR NO KEY UPDATE`, the nodes module's mode) and re-checks the chosen
engine's eligibility with fresh data, in the transaction that creates the
peer. Concurrent connects therefore cannot overbook a node or an engine's
pools. If the re-check fails, or a pool turns out to be exhausted, the
connect path excludes that (node, engine) pair and tries again, up to
3 times.

**Server list.** `GET /api/v1/vpn/servers` counts each node once: its live
peers, and as capacity the smaller of `max_peers` and its live peers plus
the free room of its eligible engines.

## Tests

- `internal/scheduler/scheduler_test.go`:
  - `TestEligibleRequiresEveryCondition`: each condition on its own,
    including engine not allowed, IPv6 mismatch, a full IPv6 pool, a node
    full through another engine, and tiers; the existing-peer rule.
  - `TestPickNeverReturnsIneligible`: a property test over 3000 random
    fleets of nodes with one or more engines, tiers and requests. Pick
    never returns an ineligible pair, and it fails only when none is
    eligible.
  - `TestPickPrefersPreviousPlacementAndSpreadsLoad`: stickiness and
    spreading.
  - `TestPickWithSeveralEngines`: the previous engine wins; another engine
    of the same node beats an emptier node; the score order; `max_peers`
    shared by engines.
- `internal/vpn/vpn_test.go` covers every condition through the database
  and concurrent connects against capacity (8 connects, 3 slots).
- `internal/vpn/engines_test.go` (`TestDualStackEnginesAndTiers`) covers,
  through the database: engines other than `default` used only with
  `engines.v1`; stickiness to an engine; an IPv6 mismatch taking an engine
  out of use and moving its device on the next connect; tiers; withdrawn
  engines.
