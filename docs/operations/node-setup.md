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
     AGENT_RELEASE_IMAGE=ghcr.io/rtlbd/routevpn-agent-release:v0.1.2
     GHCR_USER=your-github-account
     GHCR_TOKEN=…                       # classic token, read:packages only
     ```

     To upgrade, change the tag and run `make agent-release` (or `make up`).
   - **with the GitHub CLI**, from the release's downloads:

     ```bash
     gh auth login                      # an account that can read rtlbd/routevpn-agent
     scripts/fetch-agent-release.sh v0.1.0
     ```

     The script checks every file against the release's `SHA256SUMS` and
     verifies the binaries' build attestations
     (`AGENT_SKIP_ATTESTATION=1` for a release built without them). It then
     replaces the folder in one step, so restart the API afterwards
     (step 4).

   Either way, new nodes get the new release, and running nodes keep theirs.
   Agent v0.1.1 and earlier have no release-files image.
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

## When the connection test fails

The panel shows the failed stage and the error. A failed test is retried
after 30 s, then less and less often, up to every 10 minutes.

| Stage | Usual cause | Fix |
|---|---|---|
| `prepare` | The Agent has not reported its inbound, or the inbound's subnet differs from the node's pool | Check `journalctl -u routevpn-agent` on the node. Do not change the inbound's subnet by hand. |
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
