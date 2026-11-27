# IP Address Management

- **Status:** Implemented (Phase 5), in `internal/ipam`.
- **Purpose:** Give every peer a unique tunnel address on its node.

## Pools

Each node has at most one IPv4 pool (`ip_pools`, unique per node and
family), set by an administrator:

- `GET /api/v1/admin/nodes/{nodeID}/ip-pool` needs `nodes:read`.
- `PUT /api/v1/admin/nodes/{nodeID}/ip-pool` needs `nodes:write` and is
  audited as `admin.node_ip_pool_set`.
- **Prefix.** `/16` to `/29`, inside `10.0.0.0/8`, `172.16.0.0/12`,
  `192.168.0.0/16` (RFC 1918) or `100.64.0.0/10` (RFC 6598). It is given as a network address
  (no host bits).
- **Usable range.** The first host is the node's own tunnel address.
  Network and broadcast are never used, so a pool has `2^(32-bits) - 3`
  peer addresses (253 for a `/24`).
- **Must match the engine.** The pool must equal the subnet the node's
  engine reports (`EngineInfo.ipv4_subnet`). Until it does, the scheduler
  places no peers on the node. 3x-ui silently replaces addresses outside
  its inbound subnet
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md)).
- **Changes.** A pool cannot be changed while the node has live peers:
  the request fails with `409 conflict`.
- **IPv6.** Not yet. The schema stores `family` and `cidr`, so IPv6 pools
  need no migration rework.

## Allocation

`ipam.Allocate` runs in the transaction that creates the peer:

1. It locks the pool row (`FOR UPDATE`), which serialises allocation per
   pool.
2. It returns the lowest offset from 2 upward whose address is not held.
   An address is held if:
   - a live peer (`provisioning`, `active`, `revoking`) uses it, or
   - a `revoked` or `failed` peer released it less than **24 h** ago
     (quarantine). The release time is `revoked_at`, or for failed peers
     `updated_at`.

The quarantine means a stale client configuration cannot collide with the
address's next owner. An exhausted pool returns `ErrPoolExhausted`; the
connect path then tries another node.

**Database guarantee.** `vpn_peers_live_address_uq` (unique `(pool_id, address)`
over live peers) makes duplicate live addresses impossible, whatever the
application does.

## Tests

`internal/ipam/ipam_test.go` covers:
- prefix validation;
- lowest-free order;
- quarantine and its expiry;
- exhaustion;
- 20 concurrent allocations that must all be unique;
- pool change refused while in use.
