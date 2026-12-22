# ADR-0040: "Auto" places a device on a nearby, healthy node

- **Status:** Proposed. §2's "never stored or logged" is superseded in part by
  [ADR-0049](0049-client-ip-and-location-records.md) (the location is now
  recorded on sessions, devices, the connect history and audit records; it
  is still never logged).
- **Date:** 2026-12-16

## Context

When a customer chooses "auto" in an app, the app sends `POST vpn/connect`
without `region_code`, and the scheduler (`internal/scheduler`) chooses the
node:

1. `Eligible` drops nodes that are not enrolled, enabled and `healthy`, whose
   stream is stale, that are full, or that are outside the customer's tier
   or plan regions.
2. `score` is the node's free share times the engine pool's free share.
3. `Pick` draws one of the `TopK` (3) best by weight.
4. A device that still has a live peer keeps its node while that node is
   eligible (sticky placement, ADR-0028).

That leaves four gaps:

- **Distance is ignored.** A customer in Dhaka is as likely to land in
  `us-east` as in `sg` when both have room. Most of the latency a customer
  feels comes from this choice.
- **Load beyond peer slots is ignored.** Heartbeats already store
  `cpu_percent`, `memory_used_bytes`/`memory_total_bytes` and
  `rx_bytes_per_sec`/`tx_bytes_per_sec` (`vpn_node_heartbeats`), and every
  node has `bandwidth_mbps`. None of it reaches the scheduler: `health`
  comes only from the engine status and missed heartbeats. A node at 98 %
  CPU or with a saturated uplink stays "healthy" and keeps receiving
  customers.
- **A failing probe does not affect placement.** The routine probe
  (ADR-0039) finds nodes whose tunnel does not work, but ADR-0039 lists
  "the scheduler still places customers on a node whose tunnel is failing"
  as a consequence.
- **Sticky placement never re-evaluates.** A device stays on a distant or
  overloaded node for as long as that node is eligible.

There are three constraints:

- **Moving a device has a cost.** Every change of an inbound's clients
  resets all sessions on that inbound for about 15 s (ADR-0028). Moving a
  device costs two such resets, one on the old node and one on the new.
- **No new tracking of customers.** The client's address and location may
  be used for this decision only, never stored or logged.
- **The client's address is known.** The API is served only through
  Cloudflare (ADR-0036), which already passes it to the edge as
  `CF-Connecting-IP`. With IP geolocation on, Cloudflare adds the country
  (`CF-IPCountry`). With the "Add visitor location headers" managed
  transform, it also adds `cf-iplatitude`, `cf-iplongitude` and
  `cf-ipcontinent`.

Apps also want to send the literal `"auto"`. Today that fails: `"auto"`
does not match the `region_code` pattern (`^[A-Za-z]{2}(-…)?$`).

## Decision

### 1. `"auto"` is accepted

`region_code` absent, empty, or `"auto"` (any case) means "auto".
`NormalizeRegion` maps `"auto"` to `""`, and the OpenAPI pattern allows it.
Apps that omit the field keep working, so the Core is deployed before any
app sends `"auto"`.

### 2. The client's location comes from Cloudflare's headers

The edge Nginx forwards `CF-IPCountry`, `cf-iplatitude` and
`cf-iplongitude` to the API. The API reads them into a request-scoped
`ClientGeo{Country, Lat, Lon, Known}`. It holds them only for the request
and never writes them to the database, logs, audit entries or traces.
`ClientGeo` falls back in this order:

1. **Latitude and longitude** when both headers parse and are in range.
2. **The country alone.** Its position comes from a small built-in table of
   country centroids (ISO 3166 alpha-2 → lat/lon, about 250 rows, public
   domain data in `internal/geo`).
3. **Unknown.** This happens when the country is `XX` or `T1` (Tor; also
   when coordinates are present, as they locate the exit), or
   the header is missing (local development, a request not through
   Cloudflare). Unknown means today's behaviour.

**Spoofing is harmless.** A client can send its own `cf-ip*` headers, and
Cloudflare does not promise to overwrite every one of them. But the values
only steer that client's own placement, inside its plan and the nodes it
may use anyway. Lying moves the liar to a worse node and nobody else.

**A device connecting through our own VPN.** A device that is connected and
changes location calls the API through a node, so Cloudflare geolocates the
node's egress address. If the client address (`CF-Connecting-IP`) equals
the resolved address of any node's `public_host`, `ClientGeo` is unknown
for that request. The API keeps a cached set of node addresses, refreshed
with the candidate list.

### 3. Nodes have a position

`vpn_nodes` gains `latitude` and `longitude`. The columns are nullable,
with range checks and an expand-only migration. The admin API and the
node setup flow set them. When they are null, the city's country centroid
is used. Positions only need to be accurate to a city.

### 4. The heartbeat keeps smoothed load figures

On each heartbeat, the node gateway updates new columns in
`vpn_node_status`:

| Column | Value |
|---|---|
| `cpu_ewma` | exponentially weighted mean of `cpu_percent` (half-life 5 min) |
| `memory_ratio` | `memory_used_bytes / memory_total_bytes`, latest sample |
| `uplink_ratio_ewma` | EWMA of `max(rx, tx) × 8 / (bandwidth_mbps × 10⁶)`, capped at 1 |

The candidate query reads them with the rest of the node's status, so the
scheduler does not scan the heartbeat history. A node whose heartbeat is
older than the stream-freshness window is already ineligible.

The latest routine probe result (ADR-0039) joins the candidate as
`ProbeFailing`. This is true when the last probe failed, and stays true
until a probe passes.

### 5. Placement happens in two stages

**Stage A: regions.** This stage runs only when `ClientGeo` is known and
the request did not name a region.

- A node is **placeable** when it is eligible and within Stage B's hard
  limits. While any placeable node passes its probe, probe-failing nodes are
  not placeable either. Each region with at least one placeable node gets an
  estimated round-trip time:

  ```
  rtt_ms = 2 × great_circle_km(client, nearest placeable node in region)
             / 100 km per ms     -- light in fibre ≈ 200 km/ms, ×2 for indirect routes
           + 10 ms               -- access network and processing
  ```

- The **near band** is every region with `rtt_ms ≤ best + SCHEDULER_NEAR_BAND_MS`
  (default 30 ms). Stage B sees only placeable nodes in near-band regions.
- Because regions are measured by their placeable nodes, the band never has
  to be widened step by step: a region whose nodes are all over a limit is
  simply not in it. `ShouldMove` (§6) measures regions the same way, so a
  fresh placement is never immediately "clearly worse".

**Stage B: nodes.** These are today's eligibility rules plus hard limits,
then a score:

| Signal | Hard limit (excluded) | Penalty factor in the score |
|---|---|---|
| `cpu_ewma` | > `SCHEDULER_CPU_MAX` (95 %) | `1 − max(0, cpu − 70) / 30 × 0.8` |
| `memory_ratio` | > `SCHEDULER_MEMORY_MAX` (0.95) | `0.5` above 0.85 |
| `uplink_ratio_ewma` | > `SCHEDULER_UPLINK_MAX` (0.90) | `1 − max(0, r − 0.6) / 0.3 × 0.8` |
| `ProbeFailing` | not placeable while a node within the limits passes its probe (a probe can raise a false alarm, ADR-0039, so it is never a hard limit) | n/a |
| node uptime < 5 min (latest heartbeat) | none | `0.5` (slow start after a restart) |

```
score = free_share × pool_free_share × cpu_f × mem_f × uplink_f × uptime_f
```

- `Pick` still draws one of the `TopK` best by weight, so equal nodes share
  load and a recovered node is not hit by every connect at once.
- The **hard limits are relaxed before a connect fails.** If they exclude
  every node in every region, the scheduler places as it does today, and
  increments `routevpn_scheduler_limits_relaxed_total`. Load figures are
  never the reason a customer gets `no_server_available`.

### 6. Sticky placement only moves a device when its node is clearly worse

This rule applies only on `POST vpn/connect`, which is a user action. It
never runs as background migration. A device with a live peer keeps its
node unless one of these is true:

- the node now fails today's eligibility or a Stage B hard limit;
- the node is `ProbeFailing`;
- auto was requested with a known `ClientGeo`, and the node's region is
  more than `SCHEDULER_MOVE_RTT_MS` (default 80 ms) above the best region's
  estimate.

Small differences never move a device, so the 15 s resets stay rare.

### 7. Rollout through a mode switch

`SCHEDULER_AUTO_MODE`:

- **`legacy`** (default at first): today's algorithm.
- **`shadow`**: places with `legacy`, also computes the new choice, and
  records only aggregates: `routevpn_scheduler_shadow_total{agree}` and a
  histogram of the estimated RTT saved. There are no per-request logs and
  no addresses.
- **`geo`**: the new algorithm.

The thresholds above are configuration with the listed defaults, documented
in `docs/operations/configuration.md`.

### Amendment (2026-12-22): fleet installations on Auto

ADR-0048 gives every eligible device an installation on every usable
fleet node, so placing a fleet device means choosing which installation
a connect returns. Since [ADR-0048 decision 56](0048-instant-connect-fleet-wide-peers.md#owner-decisions-2026-12-20),
`SCHEDULER_AUTO_MODE` also applies to Auto fleet connects
(`scheduler.PlaceFleet`): the limits and probe rule of §5, the near band
of §5 stage A, the move rule of §6 (the same code as for session peers),
and, in the band, the highest load factor (fleet nodes have no slot
share), ties in the device's rendezvous order. `shadow` records only
aggregates, as in §7. A fleet node still never receives a session peer.

## Consequences

**Better:**
- Auto chooses a nearby region and, inside it, the least loaded node that
  actually works.
- CPU, memory, uplink and probe data that the Core already collects now
  steer placement.
- Apps can send `"auto"` explicitly, and the apps' "searching for the
  fastest server" text becomes true.

**Worse or new work:**
- The candidate query and `Candidate` grow. Scheduler tests need cases for
  geo, limits, relaxing and stickiness.
- **Operations.** The Cloudflare zone needs IP geolocation and the "Add
  visitor location headers" managed transform turned on. The edge must
  forward the three headers: add them to
  `configs/nginx/site-https.conf.template` and to
  `docs/security/certificate-management.md`. Without the headers, auto
  quietly stays as it is today.
- Admins must give new nodes a position, or accept the country centroid.
- A country centroid is a poor guess for large countries (US, RU, IN, BR).
  The latitude/longitude headers fix that once the managed transform is on.
- **Privacy text.** The privacy policy gains one sentence: "the approximate
  location of your IP address is used once to pick a nearby server and is
  not stored."

**Follow-ups (not part of this decision):**
- **Learned latency.** Apps report measured RTT to regions as hints on
  `vpn/connect`. The Core keeps only aggregates per (ASN, region) and uses
  them in place of the distance estimate. This needs an ASN header from a
  Cloudflare transform rule, and its own ADR.
- **Blocking by network.** If peers created for one ASN on one node never
  complete a handshake, avoid that node for that ASN. This needs handshake
  reporting from the Agent.
- The probe result could also feed `health`, which is ADR-0039's open
  point.

## Alternatives considered

- **A GeoIP database in the Core (MaxMind GeoLite2 or DB-IP Lite).**
  - It works without Cloudflare and gives the ASN.
  - It adds a dependency, a monthly update job, and licence terms (an
    account and EULA for GeoLite2, attribution for DB-IP).
  - It duplicates what the edge already gives us.
  - Kept as the fallback if the API ever stops being served through
    Cloudflare. `ClientGeo` is the seam.
- **Let the app choose the region (client-side latency probes).**
  - The app cannot see capacity, health or plan rules, and many apps would
    rush the same region.
  - Client measurements are better used as hints (follow-up), with the Core
    deciding.
- **Probes from nodes to the client.**
  - Pings to every customer reveal node addresses to the customer's network
    before connecting, and are often blocked.
  - They also cost a round trip on every connect.
- **Health thresholds only, no geography.** Cheap, but it leaves the
  largest source of latency untouched. Taken into Stage B instead.
- **Re-place every connect from scratch (no stickiness).** Every
  reconnect would then risk a move, and each move costs every customer on
  two inbounds a 15 s outage. Rejected for the hysteresis rule in §6.
- **Exclude probe-failing nodes outright.** A false alarm would empty a
  region. Leaving them out only while a node within the limits passes its
  probe has the same effect while healthy nodes exist, and still places
  customers when none do. A score penalty alone (the first draft) let
  placement and the move rule disagree, so a device could move back and
  forth on every connect.
