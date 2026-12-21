# Adding a node with one command

[ADR-0030](../architecture/architecture-decisions/0030-one-command-node-setup.md)
explains the design; [nodes.md](../modules/nodes.md#one-command-setup) has
the API.

The admin panel's **Add node** form creates the node and gives you one
command. Pasted on a fresh server, the command:

1. installs 3x-ui and the RouteVPN Agent;
2. creates the AmneziaWG inbound with a subnet the Core picked;
3. opens the UDP port in the host firewall;
4. enrols the node.

The Core then tests a real VPN connection through the node and enables it
when the test passes.

A **fleet node** ([below](#fleet-nodes-amneziawg), ADR-0048) gets no 3x-ui:
the command installs the Agent with one AmneziaWG engine on the fleet range
`10.200.0.0/16`, and a passing test also adds the node to the fleet.

## Once per Core

1. **Set `PUBLIC_URL`** in `.env` to the Core's public https URL, for
   example `https://api.rtlbd.com`: behind Cloudflare that is the external
   API's name, `API_HOST` (ADR-0036). The API and the worker both read it.
   The command downloads its script from there, and the worker's
   connection test fetches `PUBLIC_URL/healthz` through each new node.
2. **Check the gateway address.** Agents dial `NODE_SETUP_GATEWAY`, by
   default PUBLIC_URL's host and `NODEGW_PORT` (9443). The gateway's
   server certificate must hold that name ([pki.md](pki.md)). If it holds
   another one, set `NODE_SETUP_GATEWAY_SERVER_NAME`; otherwise leave it
   empty. The API reads the gateway's certificate (the `nodegw_tls_cert`
   secret, public; never its key) and refuses the setup when the
   certificate does not hold that name or has expired, so the panel shows
   the reason instead of the new server failing with `x509: certificate
   is valid for …, not …`. The node gateway's port must be reachable from
   the nodes ([deployment.md](deployment.md#node-gateway)).
3. **Get an Agent release** into `AGENT_RELEASE_DIR` (default
   `./agent-release`). The API serves it to new nodes. Either:

   - **with `make up`** (production): set the Agent's release-files image
     and the registry login in the env file. `make up` copies the release
     from the image, checked against its `SHA256SUMS`
     ([deployment.md](deployment.md#agent-release)):

     ```bash
     AGENT_RELEASE_IMAGE=ghcr.io/rtlbd/routevpn-agent-release:v0.3.1
     GHCR_USER=your-github-account
     GHCR_TOKEN=…                       # classic token, read:packages only
     ```

     To upgrade, change the tag and run `make agent-release` (or `make up`).
   - **with the GitHub CLI**, from the release's downloads:

     ```bash
     gh auth login                      # an account that can read rtlbd/routevpn-agent
     scripts/fetch-agent-release.sh v0.3.1
     ```

     The script checks every file against the release's `SHA256SUMS` and
     verifies the binaries' build attestations
     (`AGENT_SKIP_ATTESTATION=1` for a release built without them). It then
     replaces the folder in one step, so restart the API afterwards
     (step 4).

   Either way, new nodes get the new release, and running nodes keep theirs.
   Agent v0.1.1 and earlier have no release-files image. Fleet nodes need
   Agent **v0.3.1** or later, whose release also holds the six AmneziaWG
   files (`amneziawg-go-linux-amd64`, `amneziawg-go-linux-arm64`,
   `routevpn-awg@.service`, `routevpn-netbase.service`,
   `routevpn-awg-helper.sh`, `routevpn-awg.tmpfiles.conf`); both ways copy
   them when the release's `SHA256SUMS` lists them, and remove old ones
   when it does not.
4. **Restart the API and the worker** (`docker compose up -d api worker`).
   The root CA reaches the API as the `node_ca_bundle` secret, which
   `compose.yaml` already mounts.

Until all of this is in place, **Add node** answers 503 and names what is
missing, for example `the Agent release in NODE_SETUP_AGENT_DIR is missing
install.sh` or `the node gateway's certificate is for nodegw.example.com,
not app.example.com: Agents would refuse it; fix
NODE_SETUP_GATEWAY_SERVER_NAME`. The API also logs the reason once when it
starts (`node setup is unavailable`).

Optional: `NODE_SETUP_POOL_SUPERNET` (default `10.64.0.0/10`) is where each
node's /16 is chosen. Change it only if it collides with a network your
nodes or clients use ([configuration.md](configuration.md#one-command-node-setup-api-adr-0030)).

## For each node

1. **Get a server**: Linux with systemd, amd64 or arm64, a public IPv4
   address, root access, and `curl`, `tar`, `gzip` and `sha256sum`.
   Ubuntu and Debian are what the installer was tried on; RHEL- and
   Arch-family systems get 3x-ui's unit for their family but are not
   tested.
2. **Open the VPN port in the provider's firewall** (security group,
   cloud firewall): UDP 443, or the port you choose under the form's
   advanced options. The script opens ufw or firewalld on the server, but
   it cannot reach the provider's firewall. UDP 443 is the HTTP/3 (QUIC)
   port, so networks that block unknown UDP ports usually leave it open;
   a few block it to force browsers back to TCP. Nothing else on the
   server may use UDP 443 (for example a Hysteria2, TUIC or HTTP/3 inbound
   in 3x-ui; TCP 443 is separate and does not conflict). If something
   does, choose another port: the connection test then fails and says so.
   Nodes added while the default was UDP 51820 keep that port.
3. **Admin panel → Nodes → Add node.** Give the name, the server's public
   IP or DNS name, the city, country and region. Leave "Enable
   automatically" on unless you want to enable the node yourself.
4. **Copy the command** and run it on the server. The panel shows it two
   ways; pick the one for how you are logged in:

   ```sh
   # Logged in as root (also on servers without sudo, such as minimal Debian):
   curl -fsSL https://api.rtlbd.com/api/v1/node-setup/script | sh -s -- rvn_enrol_…
   # Logged in as another user with sudo:
   curl -fsSL https://api.rtlbd.com/api/v1/node-setup/script | sudo sh -s -- rvn_enrol_…
   ```

   On a server without sudo, the sudo form ends with `sudo: command not
   found` and curl's `(23) Failure writing output`; nothing ran and the
   token is still unused, so run the root form instead.

   It works once, for one hour. If you lose it or it expires, open the
   node and click **New setup command**; the old command stops working.
5. **Watch the progress** in the panel (it refreshes by itself):

   | Step | Done when |
   |---|---|
   | Command run, agent installed | The Agent enrolled with the token |
   | Agent connected, VPN inbound created | The Agent's first healthy heartbeat, with its inbound |
   | Real connection test | The worker got an HTTP answer through a tunnel to the node |
   | Node enabled | The node takes customers |

The 3x-ui panel listens on `127.0.0.1` only. Its random admin credentials
are in `/root/routevpn-xui-credentials` on the node; reach it through an
SSH tunnel.

## Fleet nodes (AmneziaWG)

A fleet node serves the fleet-wide device installations of
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
(decision 55). In the **Add node** form choose the kind **Fleet
(AmneziaWG)**; the API takes `"kind": "fleet"`
([nodes.md](../modules/nodes.md#one-command-setup)). The Core picks no pool:
the node's engine uses the fleet range `10.200.0.0/16`. Session capacity
(`max_peers`) does not apply to a fleet node and is refused, and so is UDP
port 51820.

1. **The Agent release** in `AGENT_RELEASE_DIR` must be **v0.3.1** or later
   with its AmneziaWG files (step 3 above). Otherwise the form answers 503
   (`fleet node setup is not available: the Agent release has no …` or
   `… is v0.3.0`), and the API logs `fleet node setup is unavailable` once
   at start. v0.3.0 cannot bind UDP ports below 1024, so it cannot use the
   default port 443.
2. **Get a server** with **Debian 13** (amd64 or arm64), systemd, a public
   IPv4 address, root access, `curl` and `sha256sum`. The installer refuses
   any other system before it downloads anything. The server must not run
   **Docker, ufw or firewalld**, nor have a `FORWARD` policy of drop: the
   installer refuses such a host and never changes their rules (the setup
   never passes `--allow-host-firewall`; install by hand for that, below).
   No address or route of the host may lie in `10.200.0.0/16`.
3. **Open the VPN port in the provider's firewall**: UDP **443** by default
   (or the port you chose; not 51820). Nothing on the host opens it for
   you, and nothing else on the server may use that UDP port.
4. **Run the command** as for any node. On the fleet path it also:
   - installs `nftables`, `iproute2` and `kmod` with `apt-get` when `nft`,
     `ip` or `modprobe` is missing (it says so; it stops with a message if
     `apt-get` fails);
   - downloads the AmneziaWG files with the Agent; `install.sh` checks
     them against `SHA256SUMS` and the engine against the sha256 it pins;
   - runs `install.sh --engine awg --awg rvawg0:PORT:10.200.0.0/16`: the
     engine `rvawg0` in its own hardened unit, the network baseline and
     its nftables table, then the Agent, enrolled.
5. **Watch the progress.** With "Enable automatically" on, the passing
   connection test enables the node **and** opts it into the fleet
   (`fleet_enabled`), audited as `system.node_fleet_auto_enabled` with the
   administrator who created the setup. If you change the node's state or
   its fleet setting before the test passes, the Core leaves both to you.
   The test refuses a fleet node whose engine is not on the fleet range.

Devices get installations on the node only once `VPN_FLEET_MODE` is on and
10 minutes after the node first synced (the sync hold); IPv4 only. The kind
cannot be changed later: a node created with `POST /admin/nodes` or
installed by hand has no kind (`setup_kind` null), and a new setup command
for a fleet node needs no pool. To reinstall the server, use **New setup
command**.

## When the connection test fails

The panel shows the failed stage and the error. A failed test is retried
after 30 s, then less and less often, up to every 10 minutes.

| Stage | Usual cause | Fix |
|---|---|---|
| `prepare` | The Agent has not reported its inbound, or the inbound's subnet differs from the node's pool; on a fleet node, the engine is not on `10.200.0.0/16` | Check `journalctl -u routevpn-agent` on the node. Do not change the inbound's subnet by hand. |
| `add_peer` | The Agent is offline, or refused the probe peer | Check that the Agent is running and connected (the node's health in the panel) |
| `handshake` | **UDP port closed** in the provider's firewall, or a wrong public host | Open UDP `<port>` in the cloud firewall; check the node's public host |
| `traffic` | The node cannot reach the internet, or forwarding/NAT is off. The test asks every second for `NODE_PROBE_TRAFFIC_TIMEOUT` (45 s), because 3x-ui starts carrying the tunnel's traffic only after it restarts Xray, up to 30 s after the first client; the error says how many attempts were made | Check the node's outbound connectivity, and that the worker can reach `NODE_PROBE_URL`. On the node, `journalctl -u x-ui` shows `RelayTCP: SOCKS5 CONNECT … connection refused` while Xray is not carrying the inbound yet |

Click **Test connection** on the node's page to try again at once.

The test uses a peer of its own, which stays on the node
([ADR-0039](../architecture/architecture-decisions/0039-permanent-probe-peer.md)).
Only the first test of a node adds it, and on 3x-ui that briefly
interrupts the sessions of customers already on the node (about 15 s,
[ADR-0028](../architecture/architecture-decisions/0028-peers-outlive-disconnect.md));
a new node has none. Later tests do not touch the node's peers. Nodes
that were live before this change get their probe peer only when you
click **Test connection** once; the page warns about the interruption.

## Routine test of enabled nodes

Once a node has its probe peer, the worker tests it again every
`NODE_PROBE_EVERY` (30 minutes;
[configuration.md](configuration.md#connection-probe-worker-adr-0030-adr-0039)).
Two failures in a row mark its tunnel as **failing**: the node list and
the node page show it, and the `RouteVPNNodeTunnelFailing` alert fires
([monitoring.md](monitoring.md)). The node is not disabled; take it out of
rotation yourself if the stages above point at a lasting problem. The
next successful test clears the mark.

## Removing a node

- **A setup you will not use** (the command was never run, or it failed
  before the Agent enrolled): open the node and click **Delete**. The node,
  its setup token and its address pool are removed, and the setup command
  stops working.
- **A node that enrolled but never had customers** (a test node): click
  **Decommission**, then **Delete**.
- **A node that had customers**: **Decommission** only. It is kept for
  history and left out of the node list.

Neither touches the server. If it is still running, remove the Agent
there (the installer's `--uninstall`, then delete `/etc/routevpn-agent` and
`/var/lib/routevpn-agent`) and 3x-ui (`x-ui uninstall`), or shut the server
down ([nodes.md](../modules/nodes.md#deleting-an-unused-node)).

## Without the script

The manual steps still work: create the node, set its pool, issue an
enrolment token, and install the Agent by hand
([routevpn-agent docs/install.md](https://github.com/rtlbd/routevpn-agent/blob/main/docs/install.md)).
Use them when a server's 3x-ui must keep settings the script would change.
The setup script installs 3x-ui v3.12.0 when there is none. It keeps a
3x-ui v3.12.0 that is already there, but replaces a default `admin/admin`
login with a random one and binds the panel to `127.0.0.1`. It refuses
any other 3x-ui version.
