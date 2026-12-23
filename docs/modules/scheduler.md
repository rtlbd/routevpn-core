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
| The node's country equals the requested country (if any; a country connect has no region) | request |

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

## Auto placement (ADR-0040)

`SCHEDULER_AUTO_MODE` ([configuration.md](../operations/configuration.md#auto-placement-api-adr-0040))
selects the algorithm of `Scheduler.Pick`
([ADR-0040](../architecture/architecture-decisions/0040-location-and-health-aware-auto.md)):

| Mode | Placement | Moves a device (`ShouldMove`) |
|---|---|---|
| `legacy` (default) | as above | never (only the eligibility rule above) |
| `shadow` | as above; also computes the `geo` choice for auto requests with a known location and records only aggregates | never |
| `geo` | two stages, below | yes, below |

**Inputs.** The candidate query also reads, per node:
- **position:** `vpn_nodes.latitude`/`longitude`, else the centroid of
  `country_code` (`internal/geo`);
- **load:** `vpn_node_status.cpu_ewma`, `memory_ratio` and
  `uplink_ratio_ewma`, only when `load_updated_at` is under 90 s old
  (`LoadFreshness`); older figures count as no data;
- **probe:** `ProbeFailing` when the last routine probe failed (ADR-0039);
- **restart:** `JustBooted` when `booted_at` is under 5 minutes ago
  (`BootWindow`).

The client's location (`Request.Client`) comes from the handler
(Cloudflare's headers, [certificate-management.md](../security/certificate-management.md#visitor-location-headers-adr-0040))
through `internal/vpn`, which drops it for requests from a node's address.
It is used for one decision and never logged, stored or used as a metric
label.

**Placeable nodes.** A new peer goes to an eligible node within the hard
limits (`SCHEDULER_CPU_MAX`, `SCHEDULER_MEMORY_MAX`,
`SCHEDULER_UPLINK_MAX`) and, while any such node passes its probe, to one
that does. ADR-0040 §5 gives a failing probe a heavy penalty rather than a
hard limit, with "the same effect while healthy nodes exist"; leaving such
nodes out makes that hold across regions too, and matches the moves below.
Probe-failing nodes are used only when every node within the limits fails
its probe (the penalty then weighs them equally).

**Stage A: regions** (only for auto with a known location; a country
connect counts as auto, over that country's regions, but is left out of
the shadow measurement). Each region's
round trip is estimated from its nearest placeable node with a position:
`2 × km / 100 + 10` ms. A node over a limit or failing its probe does not
make its region look near. Stage B sees the regions within
`SCHEDULER_NEAR_BAND_MS` of the nearest one. This is the ADR's widening in
steps of the band, done at once: the band starts at the nearest region
where a node can take the peer. Regions of unknown distance join only when
no placeable node has a position.

**Stage B: nodes.** The placeable nodes of the band, scored
`score × cpu_f × mem_f × uplink_f × probe_f × uptime_f` (ADR-0040 §5), and
the same weighted draw among the top 3. The previous engine or node is
preferred when it is in the band. If the limits exclude every eligible
node, the legacy choice is used and
`routevpn_scheduler_limits_relaxed_total` counts it: load never causes
`no_server_available`.

**Moves (`ShouldMove`, geo only, on connect only).** A device with a live
peer moves when its placement is no longer eligible (`ineligible`, which
includes asking for another region), or, if another node is eligible,
within the limits and not failing its probe: its node is over a limit
(`limits`), fails its probe (`probe`), or, for auto with a known location,
its region is more than `SCHEDULER_MOVE_RTT_MS` above the best region
(`distance`). Regions are measured as in stage A, over the nodes that
could take the device, so a node Pick has just chosen is never left at the
next connect (`SCHEDULER_MOVE_RTT_MS` is at least the near band).
`internal/vpn` calls it before locking the node
([vpn-provisioning.md](vpn-provisioning.md#connect-post-apiv1vpnconnect-idempotency-key)).
For `ineligible` it takes the ordinary path (another engine of the same
node first, as in `legacy`); for the other reasons it never puts the device
back on its own node. `ShouldMove` only decides: `internal/vpn` calls
`RecordMove` once the move is committed, so a move rolled back because no
other node could take the peer is not counted.

**Metrics:** `routevpn_scheduler_decisions_total{mode}`,
`…_shadow_total{agree}`, `…_shadow_rtt_saved_ms`,
`…_limits_relaxed_total`, `…_moves_total{reason}`
([monitoring.md](monitoring.md#scheduler-auto-placement)).

### Fleet installations on Auto (ADR-0048 decision 56)

Fleet nodes are never candidates for a session peer (`Eligible` refuses
`FleetNode`), and every eligible device already has an installation on
every usable fleet node, so `Pick` does not place fleet devices.
`Scheduler.PlaceFleet(cands, nodes, current, client)` orders the usable
fleet nodes for an Auto connect instead; `internal/vpn` returns the
device's active installation on the first node of that order that has
one, else a provisioning one, and creates a row (on the first node) only
when the device has none
([vpn-provisioning.md](vpn-provisioning.md#connect-fleet-branch)). `nodes` comes
in the device's rendezvous order; `current` is the node of the
installation used last; a usable node without a candidate row counts as
one of unknown position and load.

| Mode | `PlaceFleet` |
|---|---|
| `legacy` | `nil`: the installation used last, else the rendezvous node |
| `shadow` | `nil`, after recording `…_fleet_shadow_total{agree}` and `…_fleet_shadow_rtt_saved_ms` (the legacy choice is the node used last, else the first by preference) |
| `geo` | the order below; `nil` when the location is unknown (`no_location`) or every node is over a limit (`relaxed`) |

In `geo`: the near band of the placeable nodes (`nearBand`: limits, then
probe, then regions within `SCHEDULER_NEAR_BAND_MS`); the device's node
first unless `moveFrom` (shared with `ShouldMove`) moves it for limits,
probe or distance; otherwise the band by load factor, highest first, ties
in preference order, then the other nodes in preference order. A node the
device moves off for distance comes right after the band (it is still
sound, and nearer than a node outside the band may be); one it moves off
for limits or probe comes last. Each outcome counts in
`routevpn_scheduler_fleet_placements_total{outcome}`.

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
- `internal/scheduler/placement_test.go` and `candidates_test.go`: modes,
  limits, the two stages, band widening, relaxing, `ShouldMove`, shadow
  metrics, and the extended candidate query against the database. Regions
  are measured by placeable nodes; probe-failing regions are passed over
  (no move back and forth between two failing nodes); a property test over
  random fleets checks that a fresh geo placement is never moved at the
  next connect.
- `internal/scheduler/fleetplace_test.go`: `PlaceFleet` in each mode,
  the band, load and limits, probe failures, keeping and moving off the
  node used last (distance, limits, probe), nodes without a candidate row,
  shadow aggregates, and that every order is a permutation of the nodes.
- `internal/vpn/fleetauto_test.go`: through `Connect` and the database,
  Auto from Dhaka lands on the Mumbai fleet node whatever rendezvous
  prefers; a device that used Frankfurt moves back once its Mumbai
  installation is active (an active row wins over a provisioning one, and
  nothing is created beside existing installations); an explicit region,
  no location, a request through a node's address, `legacy` and `shadow`
  answer as before; `scope=fleet` places the same way; a node over its CPU
  limit is passed over. `TestConnectFleetAutoRevokedMeanwhile`: without a
  location and in shadow mode, a row a revoker holds is waited for and
  skipped. `TestConnectFleetAutoKeyRotation`: a row of the previous key
  never answers.
- `internal/vpn/geo_test.go`: through `Connect` and the database, auto
  (`auto`, any case, or empty) lands in the nearest region; distance and
  probe moves; no move without a location or from a node's address; shadow
  never moves; a withdrawn engine moves the device to another engine of
  its node; a rolled-back move is not counted. `internal/vpn/nodeaddrs_test.go`: the node address set
  (fake resolver and clock: caching, failures, slow DNS, concurrency).
- `internal/app/api/vpn_geo_integration_test.go`: the Cloudflare headers
  steer placement over HTTP (needs Valkey).
- `internal/vpn/engines_test.go` (`TestDualStackEnginesAndTiers`) covers,
  through the database: engines other than `default` used only with
  `engines.v1`; stickiness to an engine; an IPv6 mismatch taking an engine
  out of use and moving its device on the next connect; tiers; withdrawn
  engines.
