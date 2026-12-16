# ADR-0030: One-command node setup, with a Core-chosen /16 and a real-connection probe before enabling

- **Status:** Accepted; superseded in part by
  [ADR-0039](0039-permanent-probe-peer.md) (2026-12-16): the probe's peer
  now stays on the node, so enabled nodes are probed routinely.
- **Date:** 2026-12-10

## Context

Adding a node took about a dozen manual steps spread over the Core and the
server:

- In the Core: create the node, choose and set an IPv4 pool, issue an
  enrolment token, and copy the root CA.
- On the server:
  - install 3x-ui and change its default credentials;
  - create an AmneziaWG inbound whose subnet matches the pool;
  - open the UDP port;
  - download the Agent and run `install.sh` with the right flags.
- In the Core again: enable the node by hand once it looks healthy.

Each step was a chance to get it wrong. Two mistakes were easy to make and
hard to see:

- an inbound subnet that differs from the pool, so clients get addresses the
  node does not route;
- a cloud firewall that drops the UDP port. The Agent stays healthy (its
  stream is TCP to the Core), but no client can connect.

A healthy heartbeat proves neither. Only a real VPN connection through the
node does.

## Decision

1. **One request in the Core.** `POST /api/v1/admin/nodes/setup` creates the
   node, its IPv4 pool and an enrolment token in one transaction. It returns
   the command to paste on the server:

   ```sh
   curl -fsSL https://core.example.com/api/v1/node-setup/script | sudo sh -s -- rvn_enrol_…
   ```

   `POST /admin/nodes/{id}/setup-command` issues a new token, for a lost or
   expired command; the old token stops working.

2. **The Core picks a /16 per node.** The pool is the lowest /16 inside
   `NODE_SETUP_POOL_SUPERNET` (default `10.64.0.0/10`, 64 blocks) that
   overlaps no existing IPv4 pool. When every block is in use, the least used
   one is reused: a pool only has to be unique per node and engine, since
   each node routes its own subnet. An advisory lock serialises the choice, so
   concurrent setups get different blocks.

3. **The script.** `GET /node-setup/script` is the same for every node and
   holds nothing secret: the Core's URL, the gateway address and the root CA.
   With the token it:
   - fetches the node's settings (`GET /node-setup/manifest`: node ID, port,
     pool);
   - downloads the Agent release the Core serves
     (`GET /node-setup/files/{name}`, from `NODE_SETUP_AGENT_DIR`) and checks
     `install.sh` against `SHA256SUMS`;
   - runs the release's `install.sh` with `--install-xui --secure-panel
     --inbound PORT:POOL --open-firewall`. That installs a pinned, checksummed
     3x-ui and gives it random credentials, creates the AmneziaWG inbound with
     exactly the pool's subnet and random obfuscation parameters, opens the
     port in ufw or firewalld, enrols, and starts the Agent.

   The token authorises the downloads until the Agent consumes it by
   enrolling (one hour at most). The script passes it to curl in a header
   file, never on a command line.

4. **A real connection gates enabling.** A node created this way has
   `auto_enable` set and stays `disabled`. The worker's `node_probe` task
   (every `NODE_PROBE_INTERVAL`, 15 s) picks nodes that are enrolled,
   healthy, connected to a gateway and have reported their engine, and
   probes each one:
   - It adds a temporary peer through the normal command path, at the pool's
     reserved **probe address** (the last usable IPv4 address, and the last
     IPv6 address of an IPv6 pool). IPAM never gives that address to a
     device.
   - It brings up a userspace AmneziaWG interface (amneziawg-go with a gVisor
     netstack: no root, no kernel module) with the node's public key and
     obfuscation parameters.
   - It waits for a handshake (`NODE_PROBE_HANDSHAKE_TIMEOUT`, 30 s), then
     fetches `NODE_PROBE_URL` (default `PUBLIC_URL/healthz`) through the
     tunnel (`NODE_PROBE_TRAFFIC_TIMEOUT`, 15 s). Any HTTP answer counts.
   - It removes the peer, even when it failed.

   A pass enables the node (audited as the system, `system.node_auto_enabled`)
   and clears `auto_enable`. A failure is recorded with its stage (`prepare`,
   `add_peer`, `handshake`, `traffic`) and error, and retried after 30 s,
   doubling up to 10 min. An operator who changes the node's state by hand
   cancels `auto_enable`.

5. **Probes on demand.** `POST /admin/nodes/{id}/probe` asks the worker to
   probe any enrolled node once. It never changes the node's state unless
   `auto_enable` is set.

## Consequences

- **Adding a node** is one form in the admin panel and one paste on the
  server. The panel shows the progress live: command run, Agent connected,
  connection tested, node enabled. A failed test shows its stage, most often
  "handshake" for a closed cloud firewall.
- **Customers only reach nodes that carried a real connection**, from the
  worker's network. That proves the node, its port and its parameters. It does
  not prove every customer's network.
- **The Core serves the Agent release.** An operator downloads one into
  `AGENT_RELEASE_DIR` with `scripts/fetch-agent-release.sh vX.Y.Z`, which
  checks its checksums and build attestations. Until then the setup endpoints
  answer 503 and name what is missing. The Agent repository can stay private.
- **The probe address is reserved.** A pool now has one usable address less:
  a /16 holds 65 532. A pool from before this ADR whose last address a peer
  already holds cannot be probed until that peer goes; the probe says so.
- **The worker needs UDP egress** to the nodes' VPN ports. Its egress network
  already allows it.
- **A probe briefly interrupts the node's clients**, like every peer change
  on 3x-ui (ADR-0028). That is why the probe runs only before a node takes
  customers, and on an operator's request. It does not run periodically on
  live nodes.
- **Setup needs `PUBLIC_URL`** (https in production), the root CA
  (`NODE_SETUP_CA_FILE`) and the gateway address. `NODE_SETUP_GATEWAY`
  defaults to PUBLIC_URL's host and `NODEGW_PORT`.
- **Leftover probe peers** are removed by the Agent's reconcile: the Core
  does not know them.

## Alternatives considered

- **The operator picks the subnet.** Rejected: it was the most common
  mistake, and the Core already knows every pool.
- **A smaller block per node.** Rejected: a /16 never fills (`max_peers` is
  at most 20 000), and 64 of them fit in the default supernet.
- **Enable on the first healthy heartbeat.** Rejected: a healthy Agent proves
  nothing about the UDP port or the inbound (see Context).
- **Periodic probes of live nodes.** Rejected for now: each probe adds and
  removes a peer, which resets every session on the inbound for about 15 s
  (ADR-0028). A permanent probe peer per node would avoid the reset and is a
  possible follow-up. (Built by ADR-0039.)
- **Download the Agent from GitHub on the node.** Rejected: the repository
  is private, and nodes would need credentials. Serving it from the Core also
  pins the version the operator chose.
- **A probe in the Agent (the node tests itself).** Rejected: it would not
  cross the cloud firewall, which is the failure that matters most.
