# IP Address Management

- **Status:** Implemented in `internal/ipam`. IPv4 since Phase 5; IPv6
  pools and per-engine pools since Phase 8
  ([ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md)).
- **Purpose:** Give every peer unique tunnel addresses on its node, and
  every device with fleet installations one stable fleet address
  ([Fleet addresses](#fleet-addresses), ADR-0048 Phase 3).

## Pools

A pool belongs to one **engine** of a node and one address family
(`ip_pools`, unique per node, engine and family). An engine is identified
by the `engine_id` its Agent reports; a single-engine Agent's engine is
`default` ([nodes.md](nodes.md)). So an engine has one IPv4 pool and, when
it is dual stack, one IPv6 pool. There is no IPv6-only engine: 3x-ui
requires an IPv4 subnet on every inbound and treats IPv6 as an addition.

Pools are set by an administrator, or chosen by the Core when a node is set
up with one command ([Automatic pools](#automatic-pools)):

| Endpoint | Permission | Audit action |
|---|---|---|
| `GET /api/v1/admin/nodes/{nodeID}/ip-pools` (every pool of the node, with usage) | `nodes:read` | — |
| `PUT /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` (`ipv4` or `ipv6`) | `nodes:write` | `admin.node_ip_pool_set` (with `engine_id`, `family`, `cidr`) |
| `DELETE /api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | `nodes:write` | `admin.node_ip_pool_deleted` |
| `GET`, `PUT /api/v1/admin/nodes/{nodeID}/ip-pool` (Phase 5; the `default` engine's IPv4 pool) | `nodes:read` / `nodes:write` | `admin.node_ip_pool_set` (PUT) |

Rules:
- **IPv4 prefix.** `/16` to `/29`, inside `10.0.0.0/8`, `172.16.0.0/12`,
  `192.168.0.0/16` (RFC 1918) or `100.64.0.0/10` (RFC 6598).
- **IPv6 prefix.** `/64` to `/120`, inside `fd00::/8` (unique local
  addresses, RFC 4193). A `/128` would leave no room for peers.
- **Form.** A prefix is given as its network address (no host bits). The
  family in the path must match the prefix (`422` otherwise).
- **Usable range.** The first host (`.1`, `::1`) is the engine's own tunnel
  address. The network address, and for IPv4 the broadcast address, are
  never used. 3x-ui does not reserve these addresses itself (it accepts a
  client with the server's or the network address), so the Core excludes
  them. The last usable address (IPv4: the one before the broadcast
  address; IPv6: the last address) is the pool's **probe address**, kept
  for the connection probe ([ADR-0030](../architecture/architecture-decisions/0030-one-command-node-setup.md),
  `ipam.ProbeAddress`). Sizes:

  | Family | Peer addresses |
  |---|---|
  | IPv4 | `2^(32-bits) - 4` (252 for a `/24`, 65 532 for a `/16`) |
  | IPv6 | `2^(128-bits) - 3` (253 for a `/120`). Pools with 40 or more host bits (a `/64`, for example) are reported as `2^40 - 1`, the allocation bound. |

- **Must match the engine.** The IPv4 pool must equal the engine's
  `EngineInfo.ipv4_subnet`, and an IPv6 pool its `ipv6_subnet`. 3x-ui
  silently replaces a new client's **whole** address list (both families)
  when one address lies outside the inbound's subnets
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md),
  ADR-0025). The scheduler therefore:
  - places no peers on an engine whose IPv4 pool is missing or differs;
  - places no peers on an engine with an IPv6 pool that differs from its
    reported IPv6 subnet, or that reports none;
  - gives peers IPv6 addresses only while the IPv6 pool equals the
    reported subnet ([scheduler.md](scheduler.md)).

  An engine may report an IPv6 subnet outside `fd00::/8`; it then cannot
  get an IPv6 pool and stays IPv4 only.
- **No overlap.** Pools of the same family on one node must not overlap,
  across engines (`409 conflict`). 3x-ui enforces address uniqueness across
  a whole instance, not per inbound. The check runs under the node's row
  lock, so two concurrent requests cannot both pass it.
- **Changes.** A pool's prefix cannot change while a live peer
  (`provisioning`, `active`, `revoking`) uses it: `409 conflict`.
- **Removal.**
  - Refused while a live peer uses the pool (`409 conflict`).
  - An **IPv6** pool can be removed once no live peer uses it. This turns
    IPv6 off for the engine's new peers. Finished peers keep their IPv6
    address as history; their `pool_v6_id` is cleared.
  - An **IPv4** pool that earlier peers used cannot be removed
    (`409 conflict`, `ErrPoolHistory`); change its prefix instead. An
    unused one can.

### Automatic pools

A node created with `POST /admin/nodes/setup` (kind `standard`) gets its
`default` engine's IPv4 pool from the Core (`ipam.AutoPrefix`); a `fleet`
setup gets none, as its engine uses the IPv4 fleet range
([ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
decision 55):

- the lowest `/16` inside `NODE_SETUP_POOL_SUPERNET` (default
  `10.64.0.0/10`: `10.64.0.0/16` to `10.127.0.0/16`) that overlaps no
  existing IPv4 pool of any node;
- when every block overlaps one, the block with the fewest pools. A pool
  only has to be unique on its own node, so reusing a block is safe.

The choice runs under a transaction-scoped advisory lock, so concurrent
setups get different blocks. The supernet must be an IPv4 network of `/16`
or larger inside the allowed private ranges; the API refuses to start
otherwise. The node's server creates its inbound with this subnet, so the
pool and the engine match from the start.

## Allocation

`ipam.Allocate` runs in the transaction that creates the peer:

1. It locks the pool row (`FOR UPDATE`), which serialises allocation per
   pool. On a dual-stack engine the IPv4 pool is locked before the IPv6
   pool. The full order is: the `vpn_nodes` row (taken by the scheduler),
   the IPv4 pool, the IPv6 pool.
2. It returns the lowest offset from 2 upward, below the probe address,
   whose address is not held.
   An address is held if:
   - a live peer (`provisioning`, `active`, `revoking`) of the pool uses it,
     or
   - a `revoked` or `failed` peer **anywhere on the node** released it less
     than **24 h** ago (quarantine). The release time is `revoked_at`, or for
     failed peers `updated_at`. Quarantine is per node and address, not per
     pool: a pool deleted and created again, or a prefix moved to another
     engine of the node, does not hand out an address whose old peer may
     still be on the engine (3x-ui enforces uniqueness per instance). Only
     addresses inside the pool's current prefix count, so peers from before
     a renumbering are ignored (and their IPv6 offsets, which can exceed
     64 bits, are never computed).

   An IPv6 pool is too large to enumerate. Only offset 2 and the offsets
   just above held addresses are candidates, which gives the same result:
   the lowest free address.

The quarantine applies to both families. It means a stale client
configuration cannot collide with the address's next owner. An exhausted
pool returns `ErrPoolExhausted`; the connect path then tries another
placement.

**IPv6 only for new peers.** A peer gets an IPv6 address only when it is
created on an engine that is dual stack at that moment. Existing peers are
not back-filled when an engine gains IPv6. They keep their IPv4-only
address until the device is placed again.

**Database guarantees.**
- `vpn_peers_live_address_uq` (unique `(pool_id, address)`) and
  `vpn_peers_live_address_v6_uq` (unique `(pool_v6_id, address_v6)`), both
  over live peers, make duplicate live addresses impossible, whatever the
  application does.
- `vpn_peers_live_v6_has_pool`: a live peer with an IPv6 address always
  references its IPv6 pool, so that pool cannot be deleted under it.
  Since migration 00051 the rule is `vpn_peers_live_v6_has_any_pool`: the
  pool is the node's IPv6 pool for a `session` peer, the IPv6 fleet pool
  for a `fleet` installation.

## Fleet addresses

Fleet installations (ADR-0048 Phase 3, `vpn_peers.scope = 'fleet'`) do
not use per-node pools. A device has one fleet address per family that is
the same on every fleet node, across key rotations and renewals
(`internal/ipam/fleet.go`, migration 00050).

**Fleet pools** (`vpn_fleet_pools`, one row per family):
- IPv4 is fixed at `10.200.0.0/16` (`ipam.FleetIPv4`; the Agent
  hard-codes it), seeded by the migration. Offsets 0 (network), 1 (the
  fleet engines' own address `10.200.0.1`), the probe address
  `10.200.255.254` and broadcast are never handed out: **65,532** usable
  addresses (`ipam.PoolSize`), which fit on one engine interface (ADR-0048
  decision 19).
- IPv6 is the deployment's unique local `/64` (`VPN_FLEET_IPV6_CIDR`,
  generated once with `admin fleet-ula`). The API inserts it at start
  (`EnsureFleetPools`) and refuses to start if the configured value later
  differs. IPv6 addresses are allocated only while it is configured; nodes
  do not install them before the Debian 13 verification.
- The application may read and insert pools, never change a range or
  delete one; its only column grant is `last_allocated_at`, which also lets
  the allocator lock the row.

**Allocation** (`AllocateFleetCapped` from a device's fleet connect, the
only caller in production since the security review, ADR-0048 decision 53;
`AllocateFleet` is the uncapped form):
1. It locks the family's fleet pool row (`FOR UPDATE`): allocations are
   serialised per family. Lock order: the caller's rows (for example the
   device), the IPv4 fleet pool, the IPv6 fleet pool, the device's
   `device_addresses` rows.
2. A device that holds a live address gets it back (idempotent; a reclaim
   mark on it ends).
3. With a cap (`maxPerUser > 0`), an account that holds that many live
   addresses of the family (on any of its devices, revoked ones until
   released) gets `ErrFleetAddressLimit`. The count is taken under the
   pool lock, so concurrent allocations of one account cannot pass it.
4. A device whose address was released gets the same address back if no
   other device holds it and no other account's device has it in
   quarantine.
5. Otherwise an address another device of the **same account** released
   less than 24 h ago (the lowest first), if no device holds it and no
   other account's device has it in quarantine: a user who replaces a
   device reuses its address instead of taking a new one.
6. Otherwise the lowest offset from 2 upward that is neither live nor in
   quarantine (`quarantine_until` in the future). Only offset 2 and the
   offsets just above taken ones are candidates, as for IPv6 pools.
7. An exhausted pool returns a `*FleetExhaustedError` (matches
   `ErrFleetExhausted`), a family without a pool `ErrNoFleetPool`, a
   revoked device `ErrDeviceInactive`.

**Release and reclaim.** A released address goes into quarantine for
**24 h** (`released_at`, `quarantine_until`), never to another account's
device before then. The row is kept (the application cannot delete it) and
re-used by the same device, or the address by another device of the same
account.
- `ReleaseFleetAddresses` releases the addresses of a **revoked** device
  (`ErrDeviceNotRevoked` otherwise) only while **none of its fleet
  installations is live**, in particular `revoking`
  (`ErrFleetAddressInUse`): a node may accept the old address until its
  removal is confirmed.
- `IdleFleetAddresses` lists devices without a handshake on any node for
  `FleetReclaimAfter` (**30 days**; counted from the allocation for a
  device that never had one). The reclaim sweep (Phase 3D) revokes their
  fleet installations and then calls `ReclaimFleetAddresses`, which checks
  again that the device is still idle and that no installation is live.
- `FleetUsage` counts live and quarantined addresses of a pool.

**Database guarantees.** `device_addresses_live_address_uq` (unique
`address` among live rows) and the primary key (device, family) make two
holders of a live address, or two live addresses of one family per device,
impossible. Quarantine is enforced by the allocator under the pool lock.

**Overlap with per-node pools** (owner decision D1). A fleet range may not
overlap `NODE_SETUP_POOL_SUPERNET` or the pool of a 3x-ui node; the API
checks this at start (`CheckFleetOverlap`, which names the conflicting
pools). Pools of awg nodes are ignored: their engine subnets lie inside
the IPv4 fleet range by design, and pools with history cannot be deleted.
`Set` refuses a pool that overlaps a fleet range on any node other than an
awg node (`ErrFleetOverlap`), and any pool on a fleet node: one set up
as a fleet node (`vpn_nodes.setup_kind = 'fleet'`, migration 00066, even
before its Agent has reported anything), one that reports
`fleet_address.v1` with the `awg` backend, or one that still holds a live
fleet installation (`ErrFleetNodePool`); both also match
`ErrInvalidPrefix`, so the admin API answers them as validation errors. `AutoPrefix` refuses a supernet that overlaps a fleet
range.

## Tests

`internal/ipam/ipam_test.go` covers:
- prefix validation for both families (`TestParsePrefix`);
- lowest-free order, quarantine and its expiry, exhaustion
- quarantine across pools of a node, and allocation after renumbering an
  IPv6 pool far away (`TestQuarantineSpansThePoolsOfANode`)
  (`TestAllocateLowestFreeQuarantineAndExhaustion`);
- 20 concurrent allocations that must all be unique
  (`TestConcurrentAllocationIsUnique`);
- pool change refused while in use (`TestSetPool`);
- IPv6 allocation from `::2`, gap reuse, quarantine and exhaustion of a
  `/120`; overlap across engines; removal rules
  (`TestIPv6PoolsEnginesOverlapAndDeletion`);
- the database refusing to delete the IPv6 pool of a live peer
  (`TestLiveIPv6AddressNeedsItsPool`).

`internal/ipam/fleet_test.go` covers fleet addresses: lowest-free order
from `10.200.0.2`, idempotence and the database's uniqueness
(`TestFleetAllocateLowestFreeIdempotentAndUnique`); the release guard and
quarantine (`TestFleetReleaseGuardAndQuarantine`); the 30-day reclaim and
a returning device getting its own address
(`TestFleetReclaimIdleAndReuseOwnAddress`); exhaustion with a narrowed
range and at the real bounds, `10.200.255.253` being the last of 65,532
(`TestFleetExhaustion`); waiting allocations under the pool lock
(`TestFleetConcurrentAllocations`); the IPv6 pool
(`TestFleetIPv6Pool`); the overlap checks (`TestFleetOverlapChecks`); no
pool for a node set up as a fleet node (`TestFleetSetupBlocksNodePool`).

`internal/vpn/engines_test.go` (`TestIPv6AllocationIsUniqueUnderConcurrencyAndQuarantined`)
runs 24 concurrent connects on a dual-stack engine: every IPv4 and IPv6
address is unique, the IPv6 addresses are `::2` to `::19` (offsets 2 to
25) with no gaps, and a released IPv6 address is not reused.
- the probe address, the automatic choice of a block (the lowest free one,
  then the least used one) and supernet validation
  (`internal/ipam/auto_test.go`).
