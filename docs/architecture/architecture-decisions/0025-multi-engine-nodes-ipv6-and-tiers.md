# ADR-0025: Several engines per node, dual-stack tunnel addresses and node tiers

- **Status:** Accepted
- **Date:** 2026-11-28

## Context

Until Phase 8 a node had exactly one VPN engine (one 3x-ui AmneziaWG
inbound), tunnel addresses were IPv4 only, and every node served every
plan. Three needs came together:

- **IPv6 tunnel addresses** for clients (dual stack).
- **Several inbounds per node**, for example a second port with other
  obfuscation parameters.
- **Plan tiers in placement**: a premium plan should only land on nodes
  that serve it.

A verification gate against a real 3x-ui v3.10.0 (two containers, the same
method as ADR-0006) settled what the engine does. The findings that bind
this design:

1. **IPv4 is mandatory; IPv6 is an optional add-on** (`ipv6Enabled` plus one
   `ipv6Subnet` per inbound). There is no IPv6-only inbound.
2. **Peer addresses keep their order** as sent, in both families.
3. **An address outside the inbound's subnet is not rejected.** On add,
   3x-ui silently replaces the whole list with fresh addresses; on update it
   silently keeps the old ones. `allowedIPsByInbound` bypasses the subnet
   check entirely.
4. **The server address (`.1`, `::1`) and the network address are not
   reserved** by 3x-ui.
5. A prefix that leaves no room (for example `/128`) makes allocation fail.
6. **Session resets are per inbound, but the Xray restart is per instance**:
   a peer change on any AmneziaWG inbound restarts Xray within 30 s and cuts
   in-flight relayed TCP on every inbound of that instance.
7. Several inbounds per instance work: the ports must differ, the
   obfuscation parameters are per inbound, and the same public key may be on
   two inbounds at once.

Real IPv6 egress (host IPv6 and an IPv6 outbound), ICMPv6 and the official
clients could not be verified in the gate.

## Decision

1. **Engines are keyed by `(node_id, engine_id)`.** An Agent with the
   `engines.v1` capability reports a list of up to 16 engines in its
   heartbeat (`HeartbeatRequest.engines`, protocol v1, additive). An Agent
   without it reports one engine, stored as `default`, so old Agents keep
   working unchanged. A non-default id or a list without the capability is
   refused. An engine missing from a report is marked `withdrawn_at`. It is
   kept while peers or pools refer to it, and deleted otherwise, so a node
   cannot grow the table without bound. For an Agent without `engines.v1`
   (one that was downgraded), a reconciliation leaves out peers of other
   engines: such an Agent would put them on its only engine with another
   engine's addresses.
2. **IP pools are per `(node, engine, family)`.** IPv4 pools stay private
   ranges. IPv6 pools must be inside `fd00::/8` with a prefix length of
   `/64` to `/120`. Pools of one node may not overlap, checked in Go under the
   node lock. The network address and the first host of each prefix are
   never allocated (finding 4).
3. **An engine's reported subnets must equal its pools, family by family**
   (the ADR-0006 rule, extended). An engine that reports IPv6 but has no
   IPv6 pool gives IPv4-only peers. A mismatch in either family makes the
   engine ineligible, because 3x-ui would silently rewrite the addresses
   (finding 3).
4. **Dual stack per peer.** A peer placed on an engine with both pools gets
   one IPv4 `/32` and one IPv6 `/128` (`vpn_peers.address_v6`,
   `pool_v6_id`). `allowed_ips` is sent IPv4 first, then IPv6 (finding 2),
   and the client configuration's `Address` lists both. Released IPv6
   addresses are quarantined like IPv4 ones.
5. **Node tiers.** `vpn_nodes.tiers` lists the plan tiers a node serves
   (1–16 lowercase names; default `{standard}`). A subscription's tier must
   be in the list. The server list (no tier) shows every node.
6. **Scheduling over `(node, engine)` candidates.**
   - Capacity is checked both node-wide (`max_peers` is shared by the
     node's engines) and per engine pool.
   - Score = free share of the node × free share of the engine's pool.
   - Placement is sticky to the previous engine, then to the previous node.
   - Non-default engines are only used for Agents with `engines.v1`.
7. **Endpoint port.** The default engine keeps `vpn_nodes.vpn_port`; any
   other engine uses its own reported `listen_port`.

## Consequences

- Old Agents and existing data keep working: everything becomes engine
  `default`, IPv4 only.
- **No IPv6 back-fill.** Existing peers stay IPv4 only; only new placements
  are dual stack. Enabling IPv6 on an existing inbound also recreates its
  device and resets its sessions (gate finding).
- Several engines on one 3x-ui instance do **not** isolate users from each
  other's peer changes: the Xray restart is per instance (finding 6). The
  Agent must batch per instance, not per inbound.
- The Agent must read addresses back per inbound and compare them exactly,
  in order and in canonical form. If it uses `allowedIPsByInbound`, it must
  check subnet membership itself (finding 3).
- Real IPv6 egress through a node, and the official clients with an IPv6
  address, are **not verified**. They are listed in
  [known-limitations.md](../../roadmap/known-limitations.md).
- The down migration refuses while non-default engines, IPv6 pools or IPv6
  peer addresses exist, so a rollback cannot silently drop them. It does
  drop `vpn_nodes.tiers`: after a rollback every node serves every plan
  again.

## Alternatives considered

- **One node record per inbound.** Rejected: capacity, health, the Agent
  connection and the certificate belong to the node, not to an inbound.
- **IPv6 addresses derived from the IPv4 address** (a fixed mapping).
  Rejected: pool sizes differ, released addresses need their own
  quarantine, and an engine may have no IPv6 at all.
- **Global (ULA or GUA) IPv6 tunnel addresses.** Rejected for now. Egress
  through the node is NAT66 or routed, and neither is verified. `fd00::/8`
  keeps tunnel addresses private, like the IPv4 pools.
- **Tiers on engines instead of nodes.** Rejected: a node's location and
  hardware decide its tier; engines differ in obfuscation only.
