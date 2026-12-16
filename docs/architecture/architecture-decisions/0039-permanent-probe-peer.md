# ADR-0039: The connection probe keeps its own peer on the node, so enabled nodes are probed routinely

- **Status:** Accepted
- **Date:** 2026-12-16

## Context

The connection probe ([ADR-0030](0030-one-command-node-setup.md)) is the only
check that a node works the way a customer uses it. It covers the UDP port
through every firewall, the inbound, the obfuscation parameters and traffic
leaving the node. Heartbeats only say that the Agent and 3x-ui are up. A
node whose UDP port is blocked by its provider, or whose inbound stopped
carrying traffic, keeps reporting healthy. The scheduler keeps placing
customers on it, and with the sticky placement of a device's previous node,
"auto" keeps sending the same customers back to it.

The probe added a temporary peer and removed it again. On 3x-ui every change
of an inbound's clients resets the sessions of all its clients for about
15 s ([ADR-0028](0028-peers-outlive-disconnect.md), measured on v3.10.0 and
v3.12.0). One probe therefore cost every customer on the inbound two
outages. ADR-0030 rejected probing live nodes for that reason, and named a
permanent probe peer as the follow-up.

The Agent's `EnsurePeer` changes nothing on the panel when the client exists
unchanged: it compares with the panel's own client list. Its reconciliation
removes every RouteVPN-managed client the Core does not send.

## Decision

1. **One probe peer per node stays on the node.** `vpn_probe_peers`
   (migration 00039) holds one row per node and engine; only the default
   engine is probed. The row stores:
   - the peer's ID, which is the `peer_id` the Agent knows;
   - the X25519 public key;
   - the private key, sealed (AES-256-GCM under HKDF of
     `AUTH_TOTP_ENCRYPTION_KEY`, label "routevpn probe peer private keys
     v1", additional data the row's ID);
   - the pool's probe address (the last usable address, already reserved
     by ADR-0030), and its IPv6 counterpart on a dual-stack engine;
   - `installed_at`, set once the Agent has confirmed the peer.

   The generation is always 1. A probe peer never changes: a new one, with
   a new ID, replaces it.
2. **Every probe ensures the peer, then connects with it.** The worker
   (`internal/nodeprobe`) loads the node's peer, or makes one when:
   - the node has none;
   - its addresses are not the current pools' probe addresses (the pool
     changed);
   - its key no longer opens (the secret was replaced without the rotation
     command).

   A replaced peer is removed from the node. The probe sends `EnsurePeer`:
   a no-op when the peer is there, and a repair when it went missing. It
   then opens the tunnel, sends the HTTP request, and leaves the peer in
   place. The first probe of a node adds the peer: one reset, which the
   setup flow takes before the node has customers. Every later probe
   changes nothing on the node.
3. **The peer is part of the node's desired state.** A reconciliation sends
   it with the node's `vpn_peers`, and records it as installed when the
   Agent applies it. A row whose addresses no longer match the pools is
   left out, so the Agent removes it. The peer is no `vpn_peers` row:
   - it holds no capacity;
   - the scheduler never sees it;
   - the idle sweep ignores it.
4. **Its telemetry is the probe's, not a customer's.** The node gateway
   drops the probe peers' handshakes and usage samples before sessions and
   usage see them. Otherwise they would count as foreign peers and set off
   `RouteVPNUsageSamplesIgnored` on every node.
5. **Routine probe.** The worker probes every enabled, healthy node with an
   installed probe peer every `NODE_PROBE_EVERY` (30 minutes by default; 0
   turns it off; 5 minutes to 24 hours). After a failure it probes again
   sooner (30 s, doubling up to 10 minutes).
   - Two failed probes in a row mark the node's tunnel as failing:
     `probe.failing` in the API, the `routevpn_nodes_tunnel_failing` gauge
     and the `RouteVPNNodeTunnelFailing` alert.
   - The node is not disabled: a false alarm would move every customer.
   - A node without an installed peer is not probed routinely: adding the
     peer would reset its customers' sessions. An operator's probe adds it,
     and the dashboard warns about that one reset.
6. **The key rotation covers the probe keys.** `admin rotate-totp-key`
   re-seals `vpn_probe_peers.private_key_sealed` with the other sealed keys,
   in the same transaction.

No protocol change: the probe uses `EnsurePeer`, `RevokePeer` and `Reconcile`
as they are, so every Agent version that provisions peers supports it.

## Consequences

- Enabled nodes are probed routinely without interrupting anyone. A node
  that stops carrying traffic while its Agent reports is detected within
  about `NODE_PROBE_EVERY` plus one retry.
- Nodes set up before this change get their peer from their next operator
  probe, at the cost of one reset; until then they are not probed
  routinely. The node page shows this and asks before the test.
- Each node has one extra client on its inbound. It counts in the Agent's
  `active_peers` while a probe holds its tunnel open (a few seconds every
  `NODE_PROBE_EVERY`).
- The probe peer's private key lets its holder use the node as a VPN.
  Like the device keys (ADR-0034), it is sealed, and the worker is the only
  process that opens it. It never leaves the worker, and it is never
  logged.
- Rolling back to the previous release is safe. Its reconciliation leaves
  the probe peers out, so the Agent removes them, and its probe adds and
  removes a temporary peer as before. The table stays until the migration
  is rolled back.
- The scheduler still places customers on a node whose tunnel is failing.
  Avoiding such nodes for new connections is a separate decision.

## Alternatives considered

- **Probe live nodes with a temporary peer, rarely.** Rejected: each probe
  costs every customer on the inbound two 15-second outages, whatever the
  interval.
- **Routine probe off by default.** Rejected: an operator who turns it on
  trades detection for regular outages, which is no real choice.
- **Derive the probe key from the server secret instead of storing it.**
  Rejected: replacing the secret would change every probe key at once, and
  every node's peer would be replaced (one reset per node) with no operator
  choice. Sealed keys are re-sealed by the rotation instead.
- **A probe inside the Agent (the node tests itself).** Rejected for the
  same reason as in ADR-0030: it would not cross the cloud firewall, the
  failure that matters most.
- **Skip `EnsurePeer` when the peer is recorded as installed.** Rejected:
  a peer lost from the panel (restored backup, manual edit) would make
  every probe fail until the next reconciliation. `EnsurePeer` costs one
  command and changes nothing when the peer is there.
