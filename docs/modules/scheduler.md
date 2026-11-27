# Node Scheduler

- **Status:** Implemented (Phase 5), in `internal/scheduler`.
- **Purpose:** Choose the node for a new peer.

## Eligibility

`scheduler.Eligible` is the single place that decides whether a node may
receive a new peer. **Every** condition is required:

| Condition | Source |
|---|---|
| Enrolled | `vpn_nodes.enrolment_status` |
| `admin_state = enabled` (not disabled, maintenance or draining) | `vpn_nodes` |
| `health = healthy` | `vpn_node_status` |
| An Agent stream seen in the last 90 s | `vpn_node_status.stream_seen_at` |
| The Agent advertises `peers.v1` | heartbeat capabilities |
| The engine has reported its info | `vpn_node_engines` |
| The IP pool equals the engine's IPv4 subnet | `ip_pools`, `vpn_node_engines` |
| Live peers below `min(max_peers, pool size)` | `vpn_peers` |
| The region is in the subscription's `allowed_regions` (if any) | entitlement snapshot |
| The region equals the requested region (if any) | request |

On a full node, a device's *existing* live peer is still eligible
(`HoldsSlot`), because it already counts towards the live peers. It is not
eligible if the node is over capacity, for example after `max_peers` was
lowered.

## Choice

1. **Sticky.** The device's previous node is used if it is eligible.
2. **Spread.** Otherwise the eligible nodes are sorted by free share of
   capacity, and one of the top 3 is picked at random, weighted by free
   share. This spreads concurrent connects instead of piling them onto
   one node.

**The choice is advisory.** `scheduler.Lock` locks the node row
(`FOR NO KEY UPDATE`, the nodes module's mode) and re-checks eligibility
with fresh data, in the transaction that creates the peer. Concurrent
connects therefore cannot overbook a node. If the re-check fails, the
connect path tries another node, up to 3 times.

## Tests

- `internal/scheduler/scheduler_test.go` covers each eligibility condition,
  the existing-peer rule, stickiness and spreading. Its property test runs
  3000 random fleets and requests: Pick never returns an ineligible node,
  and it fails only when none is eligible.
- `internal/vpn/vpn_test.go` covers every condition through the database
  and concurrent connects against capacity (8 connects, 3 slots).
