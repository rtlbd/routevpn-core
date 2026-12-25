# Known Limitations

Kept current at the end of each phase. As of **Phase 8**, with the changes
since (ADR-0028; the Agent's move to 3x-ui v3.12.0 on 2026-12-06):

## Functional scope

- **Implemented:**
  - Phase 1: foundation.
  - Phase 2: authentication, users, RBAC, audit log.
  - Phase 3: plans, subscriptions, devices, Idempotency-Key.
  - Phase 4: node inventory, enrolment, node PKI, heartbeats and health.
  - Phase 5: provisioning, IPAM, scheduling, sessions, client configuration.
  - Phase 6: billing ledger, payments (interface and manual payments),
    vouchers (replaced by scratch cards, ADR-0032), reseller wallets, usage accounting with bandwidth
    enforcement, notifications.
  - Phase 7: least-privilege database roles, data retention, daily audit
    chain verification, verified PostgreSQL TLS in production, a Valkey ACL,
    dashboards, load tests, backup and restore scripts (drilled), a release
    workflow, Actions pinned to SHAs.
  - Phase 8: IPv6 tunnel addresses, several engines per node, node tiers,
    PostgreSQL point-in-time recovery, the single-host HA overlay.
  - Since: peers outlive a disconnect and idle peers are swept
    ([ADR-0028](../architecture/architecture-decisions/0028-peers-outlive-disconnect.md)).
- **Worker jobs:**
  - the authentication e-mail jobs;
  - `subscriptions.expire`;
  - the `vpn.*` provisioning jobs;
  - `payments.process` and `notifications.send`.
- **Periodic tasks:** `auth_cleanup`, `subscription_expiry_sweep`,
  `idempotency_cleanup`, `node_health_sweep`, `node_heartbeat_prune`,
  `vpn_reconcile_schedule`, `agent_command_prune`, `vpn_idle_peer_sweep`,
  `vpn_session_sweep`, `payments_expire`, `subscription_reminders`,
  `data_retention`, `audit_chain_verify`, `backup_status`,
  `wallet_reconcile`, `wallet_status` and `wallet_auto_renew`. Usage is
  pushed by Agents, so there is no CollectUsage job.
- **The RouteVPN Agent is a separate repository** (`routevpn-agent`). This
  repository tests its side of the protocol with an in-process double over
  real gRPC and an e2e test Agent against the compose stack. The
  `agent-e2e` workflow runs the real Agent against this Core, with a real
  3x-ui node and real AmneziaWG clients: real peers are provisioned, carry
  traffic, and are reported (sessions and usage) and revoked.

## Business (Phase 6)

- **No payment provider is integrated.**
  - Online checkout answers `503 payment_provider_unavailable`, and every
    webhook URL `404`.
  - The provider interface and the full confirmation path are tested only
    against an in-repository test double.
  - A real adapter needs its own ADR, `_FILE` secrets, and a test against
    the provider's sandbox.
  - Payments today are manual (recorded by staff), scratch cards, reseller
    sales and customers' wallets, which staff top up or approve.
- **Customer wallets (ADR-0054).**
  - Top-ups wait for staff: the Core cannot check a bKash or Nagad TrxID.
  - The same transfer is recognised however its reference is typed, also
    after `bKash`, `TrxID` or `বিকাশ`, but not with other Latin words or
    digits around it, or words after it. Manual payments with fewer than
    four Latin letters and digits in the reference are compared as typed.
  - Card accounts have no e-mail: their owners get no message about top-ups
    and purchases.
  - BDT only; the limits (10–10,000 BDT per top-up, 50,000 BDT per wallet)
    are constants in the code.
  - No withdrawals: staff return money outside the system and correct the
    balance. Deleting an account forfeits its balance.
  - Plan changes (ADR-0056) are paid from the wallet only, and by today's
    prices, not by what was paid for the current term. A change at the end
    of a term happens in its last hour: if the worker does not run then, the
    subscription ends. Refunding the difference does not bring the old plan
    back.
  - Automatic renewal (ADR-0055) uses the wallet only and buys nothing after
    the term ended. If the worker does not run during a term's last day, the
    term ends. A card account's owner gets no e-mail when money or agreement
    is missing: the wallet page shows it.
  - Reports of the `transactions` ledger count a purchase with the wallet as
    a payment; the money came in with the top-up.
  - Staff get no message for a new top-up: the dashboard shows how many
    wait, and an alert fires after two hours.
- **Payments.**
  - Buying a different plan while one is current is refused, except as a plan
    change from the wallet (ADR-0056). A provider payment in that state is
    held for review.
  - No recurring payments through a provider; plans renew by themselves from
    the wallet only.
  - One currency per invoice; no taxes, discounts or coupons.
  - Refunds do not end the subscription: an administrator cancels it
    separately.
- **Invoices** have no PDF and no legal invoice format. They are records,
  not tax documents.
- **Resellers.**
  - Prepaid wallets only; credit and postpaid accounts are not supported.
  - Wallet credits are recorded by staff; resellers have no self-service
    top-up.
  - Resellers cannot set their own retail prices in the system:
    `retail_minor` is a suggestion used for margin reporting.
  - A reseller cannot take over an existing account; customers must be
    invited.
  - A public plan without a reseller price is offered to resellers at its
    plan price, with no margin (ADR-0046); to keep a plan from resellers,
    make it non-public.
  - Two-factor authentication is optional for resellers (ADR-0046); there
    is no switch to require it for one reseller, or only for showing card
    numbers (threat model A28).
  - API keys (ADR-0052) do not expire, there are no webhooks and no alert
    on unusual use, and a refunded or removed batch still counts towards
    the 24-hour limit.
  - The dashboard repeats a sale, a card order or a wallet credit whose
    answer was lost as the same request (ADR-0057), but only until the page
    is loaded again. After that the customer's end date, the batch list or
    the wallet's history shows whether it went through.
- **Scratch cards** (ADR-0032).
  - One plan term per card. Removing a reseller's batch does not refund the
    wallet; adjust it by hand.
  - **Legacy vouchers were removed** by migration 00030: their unused codes
    stopped working, and unused codes a reseller had bought were not
    refunded automatically.
  - **Exporting again** returns only cards that are still not active, and
    only those made after migration 00031 (older cards have no sealed copy
    of their number).
  - The PDF's fonts cover Latin-1 only: Bangla batch or plan names are left
    out of the printed cards, and names too long for the card are shortened.
  - Spreadsheet programs may show 12-digit numbers in scientific notation;
    format the column as text.
  - Card states are derived on every read; lists and statistics stay quick
    for tens of thousands of cards, but have not been measured at millions.
  - **Administrators can see any card's number** (ADR-0041): superadmin and
    admin can reveal the number of a card in any state, one at a time with
    a reason, audited and limited to 20 an hour. That number signs the
    card's account in on another phone (threat model A21). Cards made
    before migration 00031 cannot be revealed.
  - **A superadmin's batches need no second approver** (ADR-0041,
    `cards:approve_own`); an admin's still do (threat model A22).
  - **Suspending one card does not pause its plan:** the subscription's
    period keeps running, and reactivating after the end date ends it.
  - A card account's view names only its **first** card. The card list
    cannot be filtered by account: the other cards it redeemed are found by
    their digits or serial.
  - Resellers cannot suspend one card or reveal numbers; they use reset
    and ask staff.
- **Usage.**
  - Accounting and enforcement depend on the Agent's `PeerUsage` reports.
    The Agent sends them; the `agent-e2e` test checks the bytes of a
    download through the tunnel are counted, in the right direction.
  - Enforcement lags by one report interval plus revocation time.
  - A compromised node can misreport its own peers' traffic (A12).
  - `usage_ledger` rows are pruned by `data_retention`
    (`RETENTION_USAGE_LEDGER_DAYS`: 400 days by default, at least 90, or 0
    to keep them forever), but the table is not partitioned: revisit before
    large fleets.
  - No per-connection statistics endpoint (`/api/v1/vpn/statistics`) and
    no fleet-wide usage reports.
- **Notifications.**
  - E-mail only, plain text, English only.
  - Push is an interface without a provider, and nothing queues push
    notifications.
  - No user preferences or unsubscribe for non-security notices.

## Scratch cards and e-mail sign-in codes (ADR-0031)

- **Unused cards can be guessed, slowly.** 12-digit cards leave 10^11
  numbers; with N unused cards, one guess in 10^11/N finds one. Activation
  is limited per client address (10 an hour) and by a fleet-wide budget
  of failed attempts (250 per 15 minutes for activation, 1000 for signed-in
  redemption), which caps guessing at about 24k numbers a day.
  `RouteVPNCardGuessing` fires on bursts of rejections and
  `RouteVPNCardGlobalLimitReached` when the budget refuses requests. The
  trade-off: an attacker with many addresses can keep anonymous activation
  refused for everyone while they guess (threat model A16); signed-in
  redemption keeps working. Not built: cards usable only once a reseller
  marks them sold.
- **The card key comes from `AUTH_TOTP_ENCRYPTION_KEY`.** Losing that key
  makes every unused card unusable. `admin rotate-totp-key`
  ([key-rotation.md](../operations/key-rotation.md)) re-keys cards through
  their sealed numbers; cards made before migration 00031 have none, so a
  rotation abandons them (it refuses unless told to while any are in a live
  batch).
- **Resets are unlimited per card** (60 an hour per reseller or
  administrator); `reset_count` and the audit log show them.
- **A card account cannot add an e-mail address.** Since the amendment of
  2026-12-12 it signs in on a new phone with its card, which signs the old
  phone out; whoever knows the number can do the same (threat model A19).
- **`auth/identify` reveals registered e-mail addresses** to anyone, within
  its limits (5 a minute per address, 10 per client address; threat model
  A18).
- **Refresh tokens are not bound to a device.** A refresh token works from
  any device until it is revoked. A card account signed in with its number
  keeps its earlier sessions too (ADR-0031, amendment of 2026-12-18); only
  a card reset by the seller or support ends them all.
- **The mobile app is not in this repository** (`routevpn-android`). Its
  endpoints are covered by integration tests
  (`internal/app/api/mobile_integration_test.go`) and the card flow by an
  e2e test through Nginx (`tests/e2e/cards_test.go`); the app has not been
  tested against them. The web dashboard signs in with a card number
  (amendment of 2026-12-18), but does not offer code sign-in or the e-mail
  codes to customers (it uses the links).
- **`GET /api/v1/app/config` knows only Android.** Its build numbers are
  settings (`APP_ANDROID_*`); its links and texts (`links`, `about`) are
  stored in the database and changed by administrators
  (`PUT /api/v1/admin/app-info`, ADR-0038). There is one set for every
  app and platform, and taglines in English and Bengali only.
- **Login screen notice and banner (ADR-0050), main screen banner
  (ADR-0051).** One of each at a time, the same for every app, country and
  customer, with an end time but no start time. A banner has a fixed
  choice of colours and pictures. Taps on it are not counted.
- **FAQ, privacy policy and terms (ADR-0053).** English and Bengali only,
  plain text without links. The audit entry does not hold the text, so an
  earlier version of a page cannot be recovered from the Core. The public
  pages `/faq`, `/privacy` and `/terms` need JavaScript. The dashboard
  tab and the public pages were checked with unit tests and, against a
  mocked API, in a browser at phone and desktop width; not against a
  running stack.
- **App links and texts.** The dashboard page `/admin/app-info` was
  checked with unit tests (Vitest, against a mocked API), not against a
  running stack, in Playwright or at phone width in a browser. The record
  is read on every request, without a cache; if the read fails the apps
  get `links`, `about`, `login`, `home` and `pages` as `null` and keep the copy they stored from an
  earlier answer (an app that never had one shows no links until the
  record can be read). The audit entry names the
  changed fields but not the old and new values (the audit log's 16 KiB
  metadata limit), so a past value cannot be recovered from the log. A
  change takes effect the next time an app asks; a malicious link set by
  a compromised `app:write` account reaches every app until it is
  corrected (mitigations: MFA, a permission only `superadmin` and `admin`
  hold, the audit entry, `https://` only).
- Sign-in, verification and reset codes are e-mailed in English only, like the other e-mails.

## Nodes (Phase 4)

- Health relies on the Agent's own report and heartbeat timing (threat model
  A10). Detection of a silent node takes 45–55 s.
- The enrolment rate limit is per source address as the gateway sees it;
  behind NAT or Docker's userland proxy callers share it (A9).
- Rotating the issuing CA or the trust bundle requires a gateway restart.
  With Compose file secrets, the gateway certificate must be overwritten in
  place to be hot-reloaded ([pki.md](../operations/pki.md)).
- Only a node no customer used can be deleted (`DELETE /admin/nodes/{id}`:
  never enrolled, or decommissioned, and without peers, sessions or usage).
  A node that had customers is decommissioned and kept for history; it
  keeps its name, which a new node may reuse (names are unique only among
  nodes that are not decommissioned).
  Heartbeat history is kept 7 days, so the node charts reach back at most
  a week.
- Load, swap, disk and the system facts need Agent 0.1.3 or later; older
  Agents' nodes show them as not reported. The node's network rates count
  every interface but loopback (the userspace AmneziaWG engine has no
  interface of its own), so they include the node's other traffic. Only the
  root filesystem is measured.
- A single gateway instance was tested; several replicas behind a TCP load
  balancer should work (no in-memory state besides the certificate cache)
  but were not tested.

## One-command node setup (ADR-0030)

- **Enabled nodes are probed routinely only once they hold the probe's own
  peer** (ADR-0039). The first probe of a node adds that peer, which resets
  the inbound's sessions for about 15 s once (ADR-0028). The setup flow
  does this before the node has customers. Nodes set up earlier get the
  peer from their next operator probe; until then a node that stops
  carrying traffic while its Agent stays healthy is not detected.
- **A failing tunnel only alerts.** Two failed routine probes in a row mark
  the node's tunnel as failing (`RouteVPNNodeTunnelFailing`). The node
  stays enabled, and the scheduler still places new customers on it,
  including "auto" connects that return to their previous node.
- **The routine probe runs one node at a time**, at most four per run of
  `node_probe`, each within its own time limit (about two minutes when
  it fails). A large fleet whose probes all fail is covered more slowly than
  `NODE_PROBE_EVERY`.
- **Only the default engine is probed.** Other engines of a node are not
  tested.
- **A new node's data path starts late.** 3x-ui answers the tunnel at once
  but carries its traffic only after restarting Xray, which its 30-second
  check does after an inbound's first client is added. The probe waits up
  to `NODE_PROBE_TRAFFIC_TIMEOUT` (45 s) for it; before that change it gave
  up after one refused request, so a working node failed its test. A
  customer who is the first client of an inbound can see the same delay.
- **The probe proves the path from the worker**, not from every customer
  network. A node reachable from the Core's host but filtered elsewhere
  still passes.
- **The script installs 3x-ui v3.12.0 itself** (or keeps one that is there)
  and supports Linux with systemd on amd64 and arm64, with ufw or firewalld
  (or neither). It was run in an Ubuntu container with stubbed systemd and
  ufw, not yet on a real host, and not on RHEL- or Arch-family systems.
  Another 3x-ui version is refused.
- **The Core serves one Agent release** (`AGENT_RELEASE_DIR`), fetched by
  the operator. Running nodes are not upgraded when it changes.
- **Pools from before ADR-0030** whose last usable address a peer already
  holds cannot be probed until that peer is gone (the probe reports it).
- **When the supernet's 64 blocks are used up**, new nodes reuse the least
  used block. This is safe (pools are per node), but it makes addresses
  less telling in logs.
- **Fleet setups (`kind: fleet`, ADR-0048 decision 55)**:
  - **Debian 13 only**, amd64 and arm64; the script refuses anything else
    before it downloads. The host must not run Docker, ufw or firewalld nor
    have a `FORWARD` drop policy (the installer refuses it; the setup never
    passes `--allow-host-firewall`), and must not use `10.200.0.0/16` for
    any address or route.
  - **The fleet branch of the script is not run in CI** against a real
    server: the unit test runs the served script on stand-ins (curl,
    apt-get, a fixture os-release and a recording `install.sh`), and the
    Agent's `install.sh --engine awg` is tested in the Agent repository.
  - **Agent v0.3.1 or later**: v0.3.0 cannot bind UDP ports below 1024
    (the default 443). The Core checks the release's `VERSION` when there
    is one; a release copied by hand without `VERSION`, or with a
    `VERSION` that is not a release tag, is not checked.
  - **The kind is fixed at setup.** `setup_kind` is `null` for nodes
    created with `POST /admin/nodes` or installed by hand, even awg fleet
    nodes; those are opted in with `PUT .../fleet` as before.
  - **IPv4 only**: the setup installs no IPv6 subnet.
  - **Devices get installations only** with `VPN_FLEET_MODE` on and after
    the 10-minute sync hold, even though the probe enabled the node and
    opted it in.
  - The automatic opt-in still happens when the creating administrator
    lost their roles before the probe (owner decision; audited with
    `requested_by`).

## Provisioning (Phase 5)

- **3x-ui resets every session on an inbound on any peer change.** That is
  a property of 3x-ui v3.10.0 and of v3.12.0, which the Agent now requires
  (measured the same on both): about 15 s without traffic for every client
  on the inbound, for each change, whether it adds or removes one client or
  ten in one bulk call
  ([ADR-0028](../architecture/architecture-decisions/0028-peers-outlive-disconnect.md)).
  Two measures limit how often it happens: a disconnect no longer removes
  the peer (unused peers are swept after `VPN_PEER_IDLE_TTL`), and the
  Agent applies the peer commands that arrive within its `BATCH_WINDOW` in
  one change. A new device's first connect, a move and every revocation
  still cost one reset of its inbound (shared with whatever arrives in the
  same window). More inbounds per node spread the effect: a change resets
  only its own inbound's sessions.
- **The Core holds device private keys (ADR-0034).** Devices added from the
  dashboard get a Core-generated key so their QR code and `.conf` file can be
  shown again. The keys are sealed under `AUTH_TOTP_ENCRYPTION_KEY`: a
  database copy together with that secret exposes the tunnels of active
  devices, and a stolen customer session can read its devices'
  configurations (each view is audited). There is no separate secret for
  device keys yet, no rate limit on configuration views, and no way for an
  administrator to see a customer's configuration. Devices registered
  before the change keep device-held keys until their next "New
  configuration". The dashboard flow (QR code shown again) was checked by
  unit and API tests, not against a real node.
- **AmneziaWG 3.1 fields are accepted on the operator's report.** The Core
  accepts and hands out `HeaderProtectionKey` and the other 3.1 fields
  (ADR-0006 amendment, 2026-12-12). They work in the official apps by the
  operator's report; no test here or in the Agent has run them with an
  official client yet. The Agent now reports them and writes them to the
  inbound like the other parameters (a real 3x-ui v3.12.0 panel stored and
  ran them without a device failure); no tunnel has been tested with them. Changing them on an inbound invalidates every
  existing configuration of that inbound, and the Core does not warn about
  it. A Core older than this change refuses heartbeats with them.
- **Core-managed engine settings and server keys (ADR-0035) are not
  finished.** In place in the Core:
  - the worker side: it adopts and seals server keys, the HPKE
    transport, the `vpn.sync_engine` job, the scheduling gate, and the
    sealing key in heartbeats;
  - the admin API (`/api/v1/admin/vpn/settings`), the customer e-mail and
    the dashboard page `/admin/vpn-settings`. The page was checked against
    a mocked API at desktop and phone sizes, not against a running stack:
    no Playwright test covers it yet.

  Still missing:
  - a way to generate fresh random values. An administrator types them,
    or copies a running engine's;
  - a release of the Agent side. It is on `main` of `routevpn-agent`,
    but the latest Agent release (v0.1.0) is older and does not contain
    it; its end-to-end test ran it with this Core (see below). Until
    nodes run a release of it, every engine is `unmanaged` and behaves as
    before.

  Further limits:
  - The server keys are sealed under `AUTH_TOTP_ENCRYPTION_KEY`, which the
    worker now also holds. A database copy together with that secret
    exposes every managed node's VPN identity.
  - Listen port, tunnel subnet, DNS and MTU stay Agent-reported or fixed;
    they are not part of the settings.
  - Core and Agent ran together once, in the Agent's end-to-end test
    (2026-12-12, Docker, one node with a real 3x-ui v3.12.0 and the
    official Linux client; 65/65 checks, both the adopted and the
    generated key). Not covered: several nodes, a node offline during a
    change, Agent and Core of different versions, and the official mobile
    and desktop apps. The run found that settings saved with `S3`/`S4` = 0
    never matched what the engine reports; fixed (the canonical form drops
    them).
- **Cloudflare edge (ADR-0036).** The site and the API are served only
  through Cloudflare, and Cloudflare sees their traffic in plaintext,
  device configurations with private keys included (threat model A17).
  - The origin trusts Cloudflare's shared origin-pull CA, which every
    Cloudflare zone presents; a per-hostname origin-pull certificate of our
    own is not set up yet.
  - Cloudflare's ranges are refreshed on each deploy (ADR-0037) or when
    someone runs `scripts/cloudflare-ips.sh`; nothing alerts when they go
    stale between deploys.
  - The Origin Certificate's expiry is not monitored.
  - Tested with the real Nginx image and a stand-in CA and ranges
    (`make test-edge`), not through Cloudflare itself.
  - The split into `APP_HOST` (dashboard, admin API) and `API_HOST`
    (external API) is enforced by Nginx only; the API serves every route
    on whichever name reaches it. The reseller API stays on both names.
- **CI deploy (ADR-0037).** A release tag deploys the Core over SSH.
  - Covered by a Docker test that CI runs (`make test-deploy`: bootstrap
    with its backup units and `backup.env`, forced command, first deploy,
    upgrade with an encrypted backup, the backup jobs' commands and what a
    restore ends with, renewal of the gateway certificate, the refusals,
    lock, rollback, a failed migration, pruning). Not yet run from GitHub
    against a real host, and the GitHub Environment, its secret and the tag
    ruleset must be set up by hand (`ci-deploy.md`).
  - `bootstrap-server.sh` installs the backup timers and enables each one
    in the run that installs its unit file; a later run changes no timer
    and lists their state. They have not run under a real systemd. The
    deploy does not install units: after a release that changes one, run
    the bootstrap again.
  - Root runs scripts and reads state that the deploy user owns (the
    backup timers, the gateway-certificate renewal, `sudo` on release
    scripts). Nothing new while that user is in the `docker` group;
    narrowing Docker access must include this (ADR-0037, amendment).
  - The copy of the secrets is encrypted, not signed: compare its SHA-256
    with the one recorded when it was made before restoring it.
  - Off-host copies need the operator (a bucket, its credentials,
    `offsite.env`). Until then every backup is on the database's host; the
    bootstrap, each deploy and two alerts say so.
  - The copy of the secrets (`scripts/secrets-backup.sh`) is made by hand,
    and nothing checks that one exists or is current. Without it the loss
    of the host loses the TOTP key and all it seals: unused scratch cards,
    authenticators, Core-held device configurations, engine keys.
  - The gateway certificate is renewed by hand
    (`bootstrap-server.sh --renew-gateway-cert`, 397 days at most). After
    its last day nodegw does not start and deploys are refused. The issuing
    CA ends after 730 days by default; replacing it needs the offline root
    key. `--generate-pki` is not exercised by the test.
  - Restore and host rebuild on this layout are written from the scripts
    and the test, not drilled
    ([disaster-recovery.md](../operations/disaster-recovery.md#host-rebuild-on-a-host-that-ci-deploys-to)).
  - The deploy command on a host changes only when the bootstrap is run
    again from a newer checkout. A host prepared by an earlier release has
    none of its checks until then
    ([ci-deploy.md](../operations/ci-deploy.md#a-host-prepared-by-an-earlier-release)).
  - One host only; the HA overlay is not deployed by it.
  - A rollback restarts the previous images but does not undo migrations.
  - The deploy user is in the `docker` group (root-equivalent); whoever can
    push a `v*` tag can deploy (threat model T51).
  - The first administrator, the Agent release for node setup and the
    Cloudflare settings stay manual. Old images are not removed from the
    host.
- **Official clients.** The official Linux client (amneziawg-go v3.1.20261116
  with awg-quick from amneziawg-tools v3.1.20260812) brings the issued
  configuration up, with only the private key added, and moves traffic, in
  the Agent's end-to-end test. In its CI run (2026-12-06, a kernel with
  IPv6) the file was used exactly as issued, dual-stack; on a kernel
  without IPv6 the test leaves the IPv6 half out and says so. **The official Amnezia apps (Android, iOS, Windows,
  macOS) have not been verified.**
- **IPv6 tunnel addresses and several engines per node** were added in
  Phase 8 (see [below](#engines-ipv6-and-tiers-phase-8)). The configuration
  routes `::/0` into the tunnel, so an IPv4-only peer's IPv6 traffic is
  blocked rather than leaked.
- **A failed AmneziaWG device is seen only when 3x-ui logs it.** 3x-ui
  v3.12.0 has no per-inbound device state in its API. The Agent reads the
  failures 3x-ui logs on each retry (every 10 s) and reports the node
  DEGRADED (some engines) or DOWN (all), which takes it out of scheduling
  until the failures stop. One case logs nothing: when an inbound's UDP
  port is already taken as its first client is added, 3x-ui sometimes
  starts the device without that port, and its clients cannot connect.
  Keep the engines' ports free of other services.
- **The client fetches its configuration by polling.**
  `GET /api/v1/vpn/connections/{id}` returns it once the connection is
  active; there is no push.
- **`max_peers` is capped at 20 000**, so a full `Reconcile` fits one 4 MiB
  message.
- **Command delivery polls the database** (250 ms claim, 150 ms poll),
  adding up to about 0.4 s per command
  ([ADR-0019](../architecture/architecture-decisions/0019-agent-command-mailbox.md)).
- **An Agent offline for a long time** leaves its `revoking` peers in
  `revoking`, with their addresses held. Their revoke jobs dead-letter after
  100 attempts (about 50 minutes), which raises the dead-job alert. The
  reconciliation queued when the Agent reconnects completes them. A node
  that never returns is retired with `POST /admin/nodes/{id}/decommission`
  ([nodes.md](../modules/nodes.md#decommissioning)), which marks its live
  peers `revoked` without the Agent's confirmation.
- **Idle peers: an outage is not disuse, within limits.** The idle sweep
  removes a peer only after a full `VPN_PEER_IDLE_TTL` in which its node
  could have reported a handshake (ADR-0028, amendment of 2026-12-13): it
  skips nodes that are not reporting (not healthy, or no heartbeat or
  stream confirmation in the last 90 s), and the heartbeat that ends a gap
  of more than 5 minutes starts the idle clocks of the node's peers again
  ([vpn-provisioning.md](../modules/vpn-provisioning.md#idle-sweep-vpn_idle_peer_sweep)).
  Not covered:
  - a Connect stream that is away while heartbeats stay healthy (the sweep
    waits, but no clock restarts when the stream returns);
  - an Agent that reports a working engine while it cannot read handshakes;
  - a node whose clock is more than 10 minutes behind or 2 minutes ahead
    (its handshakes are ignored);
  - a handshake report the Core failed to store (the Agent sends it once);
  - gaps of at most 5 minutes that follow each other: they are measured one
    by one and not added up. A silence of up to 5 minutes on a node still
    recorded as healthy, ended by a heartbeat that makes it unhealthy, then
    up to 5 minutes unhealthy, restarts nothing, although the node could not
    report for up to about 10 minutes; nor does an unhealthy node whose
    reason changes more often than every 5 minutes;
  - a restore or outage whose last stored heartbeats are less than 90
    seconds old when the worker starts: it is not seen as an outage, and
    the first sweep runs as usual.

  Ended VPN sessions are the sweep's evidence of use: the worker refuses to
  start when `RETENTION_VPN_SESSIONS_DAYS` is on (greater than 0) and
  shorter than `VPN_PEER_IDLE_TTL`.

  In these cases a configuration that is in use can still be removed as
  idle.
- **Idle peers hold capacity longer after outages.** Every gap of more than
  5 minutes gives all peers of the node a full TTL again. A node with one
  such gap per TTL never has an idle peer swept; with
  `VPN_PEER_IDLE_TTL=720h` that is one gap a month. Size address pools and
  `max_peers` for every entitled device that may connect to a node, not for
  the devices in use.
- **Cost of handshake reports and idle-clock restarts.** A handshake report
  locks each peer's user and device (`FOR KEY SHARE`) before the peer and
  holds them for the rest of the batch: six statements per reported peer
  instead of three. A 1000-peer report took 2.6–3.1 s against 1.6–1.9 s
  before (local test database). The gateway handles a stream's messages one
  at a time, so command results wait behind handshake batches; about seven
  full batches reach the 20 s command timeout, and the job retries.
  Follow-up: lock per class per batch (users in ID order, then devices,
  then peers). A heartbeat that restarts idle clocks updates every
  provisioning and active peer of its node: 1.4–1.7 s at 20 000 peers
  (local test database), during which connects and handshake reports of
  those peers wait. The node's status row is held only for the status
  update, so stream marker refreshes and command dispatch are not held up.
  After an outage of the Core or a gateway, every node restarts in the same
  round, and one TTL later the truly idle peers of a node come due in the
  same sweep (a burst of revocations; each 3x-ui peer change resets the
  inbound's sessions).
- **After a restore, peers removed as idle since the restore point are
  `active` again in the Core while their node does not have them.** The
  Agent keeps a tombstone for a revoked peer for 30 days and skips a
  desired peer whose generation is not above it, so reconciliation does
  not put them back, and the Core does not notice: the dashboard shows the
  device as connected, the configuration does not work, and connecting
  again returns the same peer. Since the amendment of 2026-12-13 the sweep
  at worker start no longer revokes them again (their idle clocks restart
  with all others), so they stay like this for up to 30 days unless the
  connection is replaced: another region, a key rotation or a new device
  by the customer, or a revoke by staff. Nothing lists them and nothing
  repairs them in bulk. With point-in-time recovery to the end of the WAL
  these are a few minutes of sweeps; with a day-old dump, a day
  ([backup-restore.md](../operations/backup-restore.md#idle-peers-after-a-restore)).
- **Decommissioning does not touch the server.** The Core never connects
  to nodes, and decommissioning revokes the node's certificates, so a
  server that is still running keeps the peers 3x-ui had configured:
  clients with an old configuration could still connect through it until
  an operator shuts it down or uninstalls 3x-ui. Its traffic is no longer
  counted (the Agent cannot report usage). Devices are moved only on
  their next connect, and need their new configuration then.
- **Sessions come from the Agent's handshake reports only**, so their
  accuracy depends on the Agent. Byte counters are not stored (usage is a
  later phase).
- **Plan tiers select nodes since Phase 8** (`vpn_nodes.tiers`); allowed
  regions are enforced as before.
- **An invalid `EngineInfo` rejects the whole heartbeat.** This is
  deliberate (fail closed), but a misconfigured Agent therefore also loses
  its health.

## Entitlements (Phase 3)

- **Revocation reaches nodes from Phase 5 on.** `vpn.revoke_peers` jobs
  queued earlier find no peers and complete.
- Since Phase 6, subscriptions are activated by administrators, payments,
  scratch cards and reseller sales.
  - Cards, reseller sales and staff cannot change the plan of a current
    subscription (the customer can, ADR-0056), and there are no future start
    dates.
  - Expiry reminders are e-mailed 7 days and 1 day before the end.
- Bandwidth limits are enforced per term from Phase 6, given Agent usage
  reports. Since Phase 8 the plan's tier must be one the node serves, and
  allowed regions are enforced by the scheduler (Phase 5).
- `devices.last_seen_at` is set from handshake telemetry (Phase 5); devices
  that never connected keep it null.
- Device listings return at most 500 devices; subscription history at most
  1000 entries (far above realistic sizes).
- Idempotency-Key covers the endpoints listed in
  [api-conventions.md](../api/api-conventions.md#idempotency), not the Phase 2
  endpoints. A crash between a handler's commit and storing its response
  blocks that key for 24 hours, or answers `already_done` when the operation
  records that it was carried out (ADR-0057; accepted risk A8).

## Identity (Phase 2)

- Changing the e-mail address is not supported (needs verification of the new
  address).
- Invitations and accounts created with a password create a `customer`;
  other roles are assigned in a second call (`PUT /admin/users/{id}/roles`),
  after the user has enrolled 2FA (Phase 7: roles
  with permissions need it).
- **Accounts created with a password (ADR-0045) are not forced to change
  it.** The administrator or reseller who chose it knows it until the
  customer changes it (threat model A27). Not built: a forced change at
  first sign-in, e-mailing the sign-in details, bulk creation.
- Reseller scoping is by the reseller record (Phase 6); the `reseller` role grants nothing.
- The audit chain is verified daily by the worker (Phase 7) and on demand
  with `admin audit-verify`. The chain does not protect against a database
  superuser rewriting it end to end.
- **Lockout can be abused.** It is a fixed 15-minute window per address,
  with no progressive delay and no CAPTCHA, and it counts every attempt.
  Anyone who knows an address can keep its owner from signing in with a
  password (the per-account limit's price; reset links still work).
  Second-factor guesses are limited to 10 per hour per account, which can
  likewise delay its owner's sign-in. Fixed windows allow up to twice a
  limit across a window boundary.
- **Reseller invitations reveal registered addresses.** A reseller inviting
  or creating an existing address gets `409`. This is limited to 50 invitations per hour
  per reseller; resellers are vetted partners.
- **`HTTP_TRUSTED_PROXIES` defaults to every private range** in the
  development compose stack. In production the override trusts only the
  edge network's fixed subnet (`EDGE_SUBNET`, Nginx and the API), and the
  API refuses ranges wider than /24 (IPv4) or /64 (IPv6).
- **Pre-registration.** Anyone can register an address they do not own,
  with a password of their choice, and can sign in before the address is
  confirmed. What protects the owner (threat model T58):
  - the unconfirmed account cannot enrol 2FA, and cannot hold a
    subscription, a device or a VPN connection;
  - confirming the address **with a code** (`auth/verify-email/code`, or
    `auth/email-code/verify`) makes whoever enters the code the owner: the
    registrant's password, sessions and anything else set up before are
    removed (ADR-0031, amendment of 2026-12-13);
  - a password reset by the owner does the same for an unconfirmed
    account.

  What remains is the **link** of the verification e-mail, which confirms
  the address and changes nothing else, because the dashboard registers
  with a password and confirms with the link (accepted risk A20):
  - every verification e-mail for the address carries the link: the one
    sent at registration, the one `resend-verification` sends, and the
    one `resend-code` sends when the owner asks the app for a new code.
    The link's page confirms as soon as it loads, without a click, so
    anything that opens the link in a browser confirms the address. If
    the owner opens it, the account is confirmed and the registrant still
    knows its password and keeps any open session;
  - the registrant can keep a live "Confirm" e-mail in the owner's mailbox
    with `resend-verification` (3 an hour), and anyone, without the
    mailbox, can make `verify-email/code` and `reset-password/code` answer
    `429` for the address with ten requests an hour (the per-address
    counter is hit before anything is checked). That pushes the owner
    towards the link;
  - the e-mail says this (since 2026-12-13): the code comes first, the link
    second; the link is for someone who registered the account
    themselves, for example on the website, and keeps the password chosen
    by the person who registered it; a reader who did not register the
    account is told not to open the link and to use the code or "Forgot
    password" (whose page the e-mail gives), with which a password someone
    else chose stops working. A reader who follows the link anyway is not
    protected;
  - the registrant can then enrol an authenticator, since the address is
    confirmed. A password reset by the owner signs the registrant out but
    keeps that authenticator: the owner cannot sign in until staff remove
    it. There is no endpoint for that; a database operator deletes the
    account's `user_totp` and `user_recovery_codes` rows, or an
    administrator deletes the account so that the address can register
    again;
  - a sign-in code used after such a link only signs the owner in: the
    account is confirmed, so nothing is removed and the registrant's
    password keeps working until the owner resets it. (No code is sent
    once the account has a second factor.)
  - the link also confirms the address of a **suspended** account that was
    never confirmed (a code does not: the account is not claimable). This
    is unchanged; after staff reactivate the account, it is active with
    the registrant's password.

  Not built: a link page that asks for the password (a match confirms,
  anything else claims the account as a code does), a staff action that
  removes an account's second factor, and an e-mail with the code only for
  `resend-code` (it needs a new job kind, because job payloads are decoded
  strictly and an older worker would fail on a new field).

  Accounts that a code confirmed before 2026-12-13 kept their password;
  they are not repaired in code. ADR-0031 gives the audit-log query that
  lists them.
- **An account confirmed in the Android app has no password afterwards.**
  The app registers with a password and then confirms with the code, but
  does not send the password again with the code, so the claim removes it
  (the account's owner is whoever reads the mailbox, and the Core cannot
  know that this is the person who typed the password). The user is
  signed in, gets an e-mail that says the password was removed, and
  signs in later with an e-mail code or sets a password with "Forgot
  password". This affects the released app (v1.0.7 to v1.1.0, the latest
  on 2026-12-13) and ends when the app sends `password` with the code
  (follow-up in `routevpn-android`).
- **A reused refresh token can collide with a credential change.**
  `refresh` locks the token and its session before it needs the account's
  row (for the "session revoked" notice), while these lock the account's
  row first and then revoke sessions: a claim, a password reset, a
  password change, turning 2FA on or off, self-deletion, a suspension or
  deletion by staff, and for card accounts a card sign-in on a new device
  and a card reset. If a reused refresh token is presented at the very
  moment one of them runs, PostgreSQL ends one of the two transactions
  (deadlock) and that request answers `500`. Nothing is left half done,
  but a claim with a verification code (`auth/verify-email/code`) that
  loses has already used up its code: the owner asks for a new one. This
  existed before codes could claim an account for all of them except the
  claim itself and turning 2FA off, which takes the account's row first
  since 2026-12-13.
  Not built:
  `refresh` taking a key-share lock on the account's row before the token
  when the token was already used.
- Small timing differences remain on `forgot-password` and on registration of
  an existing address (threat model A4).
- Since Phase 6, password changes and resets and turning 2FA on or off are
  e-mailed; since migration 00026 also sign-ins from a new device or
  network and refresh-token reuse
  ([auth.md](../modules/auth.md#security-notices)). A browser update
  changes the user agent, so it can trigger a new sign-in e-mail.
- Passkeys (ADR-0043) work on the web dashboard only; the Android app
  does not offer them yet (it needs Credential Manager and a Digital Asset
  Links file on `APP_HOST`). They are bound to `APP_HOST`: renaming the
  dashboard's host invalidates every passkey. The backup restore step-up
  still asks for an authenticator code, so a staff member with passkeys but
  no TOTP cannot restore. Administrators cannot list or remove another
  account's passkeys (a password or card reset removes them all).
- Losing `AUTH_TOTP_ENCRYPTION_KEY` disables every enrolled authenticator.
  Rotating it (`admin rotate-totp-key`,
  [key-rotation.md](../operations/key-rotation.md)) is offline: every API
  instance is stopped while `user_totp` and `cards` are re-encrypted in one
  transaction. There is no dual-key (old and new) online rotation, and the
  admin compose service does not mount the key (the runbook mounts it per
  run).
- E-mails are plain text in English only.

## Engine compatibility risk

- 3x-ui **v3.10.0** was verified on 2026-11-27 in containers: API, auth,
  peers, counters, and a real handshake between two 3x-ui instances
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md)).
- Phase 8 re-ran the gate for IPv6 and two inbounds per instance: IPv6
  inside the tunnel worked between two 3x-ui instances
  ([ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md)).
- **The Agent requires 3x-ui v3.12.0** (from 2026-12-06) and refuses any
  other version. Its integration and end-to-end tests run against a real
  v3.12.0 panel, the bulk client endpoints included
  ([ADR-0006, amendment](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#amendment-3x-ui-v3120-2026-12-06)).
  A newer 3x-ui needs the Agent's tests re-run and a new Agent release.
- **Not verified:**
  - the official Amnezia apps (Android, iOS, Windows, macOS);
  - real IPv6 egress from a node, ICMPv6, and an IPv6 outer transport;
  - 3x-ui's release notes (the source of the parameter checks was read
    instead).
- The fallback is still direct `awg` management in the Agent.

## Operations

- **System page (ADR-0044).** It shows **one** server: the host the
  worker runs on (every supported topology is one host). The OS name needs
  `/etc/os-release` on the host; the disk figure is the filesystem that
  holds Docker's volumes, not every mount. Container limits, per-container
  CPU and network traffic are not shown (Grafana, now optional, has
  them). Charts keep
  `SYSTEM_SAMPLES_DAYS` (30) days; a process unseen for 7 days disappears.
- **Single host.** The supported topologies are the single-host compose
  stack and the HA overlay **on one host**
  ([high-availability.md](../operations/high-availability.md)). See
  [High availability (Phase 8)](#high-availability-phase-8).
- **Backups.** `deployments/systemd/` schedules the base backups, the
  retention and the logical backup
  ([backup-restore.md](../operations/backup-restore.md#scheduling-with-systemd));
  on a host that CI deploys to `bootstrap-server.sh` installs them and
  enables each timer when it installs it; on a manual checkout
  `sudo make backup-setup` does
  ([one-command setup](../operations/backup-restore.md#one-command-setup)):
  `make up` itself installs nothing and only says when the runner is not
  running. `make backup-setup` is tested with a stand-in `docker` and
  `systemctl` (`make test-backup-setup`), and every unit with
  `systemd-analyze verify` (`make test-systemd-units`), not on a host with
  systemd. The deploy test runs their commands the way systemd starts
  them. The first run on a systemd host found the runner's unit of v0.2.4
  to v0.2.10 refused by systemd (fixed; a rerun replaces it,
  [backup-restore.md](../operations/backup-restore.md#the-runner-of-v024-to-v0210)).
  With the corrected unit, `make backup-setup` succeeded on that host
  (2026-12-19) and the runner reported to the database; the scheduled
  timers have not been observed firing there yet. On a bootstrapped
  host dumps are kept 14 days (`BACKUP_KEEP_DAYS`); without that setting
  nothing removes them.
  `scripts/offsite-copy.sh` copies the WAL every 5 minutes and the base
  backups and dumps daily to S3-compatible storage, encrypted
  ([off-host copies](../operations/backup-restore.md#off-host-copies)).
  The round trip (copy, loss of every volume, fetch, recovery) runs in CI
  against an S3-compatible test server, not against a cloud provider.
  Object lock, write-only credentials and lifecycle rules are set on the
  bucket by the operator.
  Limits of the off-host copy:
  - It trusts object names. A WAL file whose name is in the bucket counts
    as copied, so one prefix holds one database cluster. A new cluster
    (after a restore from a logical dump, or any `initdb`) starts again at
    the first WAL file name and needs a new `OFFSITE_S3_PREFIX`; nothing
    detects a prefix that another cluster used. A point-in-time recovery
    continues on a new timeline and keeps its prefix.
  - An interrupted copy of a base backup leaves its archive in the bucket
    without metadata. It is never used and never overwritten: the backup
    is uploaded again as `<id>.2.tar.age`, and the leftover is stored
    until the lifecycle rule removes it. Fetching such a copy needs
    `scripts/offsite-fetch.sh` of the release that made it, or newer.
  - The archive of a base backup is uploaded as a stream, which S3 cannot
    refuse to overwrite. The script writes only to a name the bucket does
    not list and runs one copy at a time on a host (a lock in
    `OFFSITE_STATE_DIR`). Two hosts writing to one prefix, or a run
    started in the moments after another was killed (its rclone container
    may still be finishing), can still write the same name twice.
  - The handling of unfinished runs is tested in CI as the runner's user.
    The capability rclone keeps when the scripts run as root (to read the
    dump directory of a host made by `scripts/bootstrap-server.sh`) has
    been checked at the kernel level only, not through Docker on such a
    host.
- **Backups from the dashboard** (ADR-0042,
  [backup-restore.md](../operations/backup-restore.md#the-dashboard)):
  - The runner applies the schedule only on a host with systemd
    (`/etc/systemd/system` drop-ins); elsewhere it reports why it could not.
    Its end-to-end test runs in CI with a stand-in for `systemctl` and an
    S3-compatible test server, not against R2 or Garage. Its unit of
    v0.2.4 to v0.2.10 did not start under systemd (see Backups above).
  - While a restore runs the API is down: the dashboard says so and waits,
    but shows no progress until the API is back. The e-mail sent when the
    restore was requested can be lost if the restore replaces the database
    before the worker sends it; the e-mail at the end is always sent.
  - The age recipient is set only on the host (`BACKUP_AGE_RECIPIENT`); the
    dashboard shows it but cannot change it.
  - The WAL copies to dashboard destinations are not listed as operations;
    they appear in `backup_runs` and in the metric
    `routevpn_backup_destination_last_success_timestamp_seconds`.
  - Every conflict (an operation already running, a restore already
    queued, the runner offline) is a `409` with a generic code; the
    dashboard shows the message.
  - A base backup on the host does not say whether it is encrypted, and a
    destination's listing shows names only, without sizes or dates.
  - The runner trusts its own release: it runs the scripts of
    `/opt/routevpn/current`, which the deploy user can write on a host CI
    deploys to (threat model T51).
  - **Test restores** (migration 00046,
    [backup-restore.md](../operations/backup-restore.md#test-restores))
    cover logical dumps only: a point-in-time chain (base backups and WAL)
    is not test-restored, since replaying it needs a second PostgreSQL
    instance. They run only when someone asks: the age identity is not kept
    on the host, so the runner cannot open an encrypted dump by itself;
    `RouteVPNBackupVerifyStale` reminds after 35 days. A test restore
    checks the row counts of the counted tables, the migrations and the
    audit chain, not every row. It needs free space for a copy of the
    database beside it and loads the database host for about as long as a
    restore. The dashboard path was run on a development machine with the
    runner's step done by hand; the runner itself runs it only in the
    `backups` CI job.
- **Alerts notify, they do not page.** Alertmanager (in the
  `observability` profile) mails every alert to `ALERT_EMAIL_TO` and posts
  it to an optional webhook
  ([monitoring.md](../operations/monitoring.md#alert-delivery)). There is
  no acknowledgement, escalation or rota: a `critical` alert at night is a
  mail repeated every hour. Waking someone needs a paging service behind
  the webhook.
- **Alerts and customer mail share one SMTP relay.** When it is down
  neither arrives, and `RouteVPNAlertNotificationsFailing` reaches the
  operator only through a webhook, if one is set. The relay's password is
  kept twice (`SMTP_PASSWORD` in `.env`,
  `secrets/alertmanager/smtp_password`) and must be changed in both.
- **Nothing outside the host watches it by default.** The heartbeat needs
  an external dead man's switch and is off until
  `secrets/alertmanager/heartbeat_url` exists; without it a dead host,
  Docker, Prometheus or Alertmanager is silent. Reachability from the
  internet is not measured.
- **No host or database metrics.** There is no exporter for the host
  (disk, memory, CPU), PostgreSQL, Valkey or Nginx; a full disk shows only
  through `RouteVPNWALArchiveFailing` or `RouteVPNDependencyDown`, after
  the fact
  ([what is not measured](../operations/monitoring.md#what-is-not-measured)).
- **Container logs are bounded, not kept.** 5 x 20 MB per container (about
  1 GB on one host with the `observability` profile). They are deleted
  with the container, which a deploy creates again, and nothing ships them
  off the host
  ([container logs](../operations/monitoring.md#container-logs)).
- **Alert delivery has not run against real services.** The configuration,
  the routing and the delivery test were run with the Alertmanager v0.35.1
  binaries on loopback, and in containers by CI (`make prom-check`,
  `make test-alerting`, with Mailpit as the relay). TLS to a real relay, a
  real mailbox and a real webhook are untested: run `test-delivery.sh` on
  the host
  ([testing the delivery](../operations/monitoring.md#testing-the-delivery)).
- **One Alertmanager, with an experimental option.** It is a single
  instance in every overlay and runs with
  `--enable-feature=receiver-name-in-metrics`; an image that drops the
  option stops the service at start.
- **Alert thresholds** are initial guesses, and so are the grouping and
  repeat intervals (30 s, 5 minutes, 1 hour, 12 hours); tune them with
  production data.
- **Plaintext inside Docker.** PostgreSQL and Valkey traffic inside the
  Docker network is plaintext. Production requires the explicit
  `DATABASE_ALLOW_INSECURE=true` waiver for this topology; a remote
  database must use `verify-full`/`verify-ca`. Passwords are still in the
  containers' environment (`docker inspect`).
- **Edge certificate expiry.** It is not monitored in the stack: that
  needs an external probe.
- Upgrading an existing PostgreSQL volume to a newer major image (17 → 18 → 19) needs a dump and restore (the new container refuses to start on old data). See [deployment.md](../operations/deployment.md#postgresql-major-version-upgrades).
- **Owner needs CREATEROLE.** The migration owner needs CREATEROLE to
  provision the application role. On a managed database without it, a DBA
  creates `routevpn_app` and the login role.
- **Releases and deployment.** `release.yml` builds, scans, pushes and
  attests images and has published releases since v0.0.4. Its deploy job
  can then deploy the tag to one host (ADR-0037; see "CI deploy" above for
  what was and was not tested); it is off until `DEPLOY_ENABLED` is set.
  `dast.yml` runs daily (first run 2026-11-30).
- **Prepared releases** (ADR-0024, amendment of 2026-12-17). The
  prepare-release and release-draft workflows have not run on GitHub yet:
  their scripts are tested (`make test-release`) and their steps were run
  locally against a stand-in `gh` and a local remote, not against GitHub's
  API. Run prepare-release with `dry_run` first. The notes group pull
  requests by their title or branch name, so a change named neither way
  lands under "Other"; they come from merge commits and squash-merge
  titles, and name no authors. The release pull request's checks are
  started by prepare-release with `workflow_dispatch` (no token is stored),
  so they show as runs of its commit rather than of the pull request; a
  check that could not be started must be started by hand. The version is
  kept only in the tags and
  `web/package.json`; the Go binaries take theirs from the tag at build
  time.
- Cross-workflow ordering is not possible (`needs` works only inside one file), so all workflows run independently and in parallel. The `e2e` workflow builds its own image instead of reusing the `docker` workflow's.
- GitHub Actions are pinned to commit SHAs (Phase 7). Docker images in workflows and compose are pinned by tag, not digest.
- **OpenAPI 3.2 features are not usable yet.** The contract is OpenAPI
  3.2.1, but the dashboard's type generator (`openapi-typescript` 7.13.0)
  reads it as 3.1, so the spec keeps to constructs both versions share
  ([ADR-0033](../architecture/architecture-decisions/0033-openapi-3-2.md)).
- **TypeScript 7 is held back.** The dashboard stays on TypeScript 5.9:
  `openapi-typescript` 7.13.0, which generates the API types, accepts only
  `typescript@^5`, so `npm ci` fails with 7. Dependabot ignores TypeScript
  major updates until a release accepts 7 (`.github/dependabot.yml`).
- **Branch protection is not enforced.** GitHub offers neither branch protection nor rulesets for this private repository on the organisation's Free plan. The ruleset to import and the other settings are in [branch-protection.md](../development/branch-protection.md); until then the merge rules in CONTRIBUTING.md are a team agreement.
- `github.com/sethvargo/go-retry` is held at v0.6.0: v0.7.0 removed `retry.BackoffFunc`, which goose v3.30.1 needs (Dependabot is told to ignore it).

## Engines, IPv6 and tiers (Phase 8)

- **No IPv6 back-fill.** Existing peers stay IPv4 only; only new placements
  on an engine with an IPv6 pool get an IPv6 address. Enabling IPv6 on an
  existing 3x-ui inbound also resets that inbound's sessions.
- **IPv6 pools are `fd00::/8` only**, so tunnel IPv6 needs NAT66 or routing
  on the node. Neither is verified, and real IPv6 egress was not possible in
  the gate.
- **Engines on one 3x-ui instance share its Xray restarts.** A peer change on
  any inbound restarts Xray within 30 s and cuts in-flight relayed TCP on
  every inbound. A second engine does not isolate its users from the first
  one's changes.
- **3x-ui does not reject wrong addresses**: it silently replaces or keeps
  them. The Core detects a reported subnet that differs from its pools, but
  checking each peer's addresses after a change is the Agent's job.
- **Rolling back migration 00023** refuses while non-default engines or IPv6
  data exist, and drops node tiers.
- **The connection response still has one endpoint**: a client cannot be
  offered several engines of the same node to choose from.

## Fleet installations (ADR-0048 Phase 3D and 3E)

- **The profile discloses fleet endpoints and server keys.** Since step 3E,
  `GET /api/v1/devices/{deviceID}/network` gives every eligible customer
  the host, port, public key and AmneziaWG parameters of every fleet node
  that serves the plan (threat T68), where a session configuration shows
  one node. A paying account can map the fleet and its obfuscation
  parameters, and a blocklist can be built from one account. Mitigations
  are partial: owner only, `404` for everyone else and for ineligible
  devices, rate limits (120/hour/device, 600/hour/account), a metric of
  outcomes, no node IDs. Rotating a leaked endpoint means moving the node.
- **A `304` costs as much as a `200`.** The profile is rebuilt to compute
  its tag (about eight statements, independent of the node count); the
  tag is not cached.
- **The app is not using it yet.** The Android app's local switching is
  Phase 4; `features.local_switching` in `GET /app/config` is `true` only
  with `VPN_FLEET_MODE=all`.
- **The server list shows fleet regions with less detail.** Since Phase 4,
  `GET /vpn/servers` also lists the regions of usable fleet nodes when the
  fleet mode includes the caller. A region served only by fleet nodes
  always reports `load: low`, because the load counts session capacity
  only (decision 31). Fleet regions are not listed for an account without
  an active subscription, which still sees the session regions with
  `allowed: false`.
- **Fleet overview coverage is up to a few minutes old, or missing.**
  `GET /admin/vpn/fleet` shows the worker's last `vpn_fleet_health`
  snapshot (every minute) with `coverage_measured_at`, and `null` for
  `missing` and `coverage_gap` before the first run, after a mode change
  until the next run, or when the snapshot is older than 10 minutes (the
  task is failing; `RouteVPNPeriodicTaskOverdue`).
- **IPv4 only.** No IPv6 fleet installation is made (decision 33), and a
  fleet node whose engine has an IPv6 subnet is not eligible.
- **65,532 fleet devices per deployment.** The IPv4 fleet range is a fixed
  /16; beyond it new devices take session peers (alerts
  `RouteVPNFleetAddressesLow`, `RouteVPNFleetAddressesExhausted`).
- **Renewals touch every node of a device.** A renewal sends each fleet
  node an upsert at a new generation. The Agent must update the expiry
  without recreating the engine peer (Agent requirement A2); an Agent that
  recreates it resets sessions there.
- **Key sharing is detected, not prevented.** A key copied to another
  device works on every fleet node; the Core only raises an alert. A
  device switching nodes back and forth within about six minutes can be
  counted as sharing.
- **Fleet health takes about 16 s at full scale.** `vpn_fleet_health`
  counts coverage in one statement, every minute with a 2-minute timeout.
  Since the fix of ADR-0048 decision 50 (amended 2026-12-21) the statement
  is linear: one probe of `vpn_peers` per eligible device's key. The load
  test measured 16.2–16.6 s at 65,000 devices on 20 nodes (33–39 s before
  the fix), in a container with default PostgreSQL settings. The cost
  grows with devices × nodes (the installations it counts). A run past
  the timeout leaves the gauges and the overview at the last snapshot,
  and `RouteVPNPeriodicTaskOverdue` fires.
- **A mass renewal by the sweep takes about 4 minutes.** Renewing every
  subscription at once (1,279,800 installations, 65,000 devices × 20
  nodes) took the sweep 250 s in one run, within its 10-minute limit
  (before the fix: about 65 minutes over five runs, four cancelled). A
  sweep reads the due devices once per run and renews them in 4,096-row
  batches that read only their own devices, soonest expiry first, so an
  installation close to its old `not_after` is renewed first. An
  installation that falls due after a run started waits for its device
  job or the next run (up to 15 minutes). Renewals through
  `subscriptions.Extend` and `Fulfil` also queue device jobs.
- **Device jobs that create still serialise per node.** A
  `vpn.fleet_reconcile_device` job takes a node's creation lock only
  where one of its devices misses an installation, one short transaction
  per node. Renewal jobs ran at 62 jobs/s at concurrency 8 at 65,000 × 20
  (about 6 jobs/s before the fix), and took no creation lock. Jobs that
  do create still serialise per node on the creation lock (decision 54);
  their throughput was not measured at full scale. A job's installations on several nodes are no
  longer created all at once: a failure on one node leaves the others
  created, and the job retries.
- **Fleet probes read a key's whole peer history.** The coverage count
  and the renewal batches read each device's installations by device and
  key. That returns every `vpn_peers` row ever made with the key, on
  every node: session rows and revoked rows too, which are never deleted.
  The cost per device therefore grows with the key's history. The
  connect rate limits bound how fast it grows, and a key rotation starts
  it again from nothing.
- **Throttled nodes still take device jobs' creation locks.** A device
  job skips a node's creation lock only when its devices miss nothing
  there. A node at its pending limit (4,096 provisioning rows) still
  counts as missing in the job's unlocked read. While it is throttled,
  such jobs take its lock in turn, only to find no room.
- **Backfill and reconcile cost at full scale.** Filling an empty
  20-node fleet for 65,000 devices takes 16 reconcile runs (the pending
  limit lets a run create 81,920 installations), about 16 minutes in
  production. Each run took 22–35 s against its 5-minute limit. A
  `vpn_fleet_reconcile` run with nothing to do still takes 11–21 s every
  minute. The database is about 2 GB after the backfill (`vpn_peers`
  about 950 MiB, two thirds of it indexes) and grows with the change log
  and peer events: 2.7–2.9 GB after one mass renewal.
- **A 1,000-account revocation burst is at the objective.** Suspending
  1,000 accounts at once (20,000 removes on 20 nodes) was measured six
  times. The slowest account's removes were applied 13.8–15.3 s after its
  commit, against the 15 s objective, which one run missed. Nearly all of
  it is the `revoke_peers` outbox queue (8 jobs at a time, 1 s poll);
  sealing and delivery took at most 0.2 s.
- **A creator can commit after a revocation ran.** A fleet installation
  committed by a creator that read the old entitlement (bounded to 8 s)
  is removed by the follow-up device job 10 s after the revocation, not by
  the revocation itself; the data limit is not locked, so this is the path
  for `bandwidth_exceeded`. A queue backlog delays the follow-up like any
  job.
- **Connect may pass the pending limit.** A fleet connect creates one
  installation without the node's creation lock, so concurrent connects
  can put a node a little above its 4,096 provisioning rows.
- **The address cap counts revoked devices until release.** An account
  that revokes a device and registers a new one can be over its fleet
  address cap until the old address is released (after its installations
  are removed); its connects take the session path meanwhile.
- **New and re-synced nodes wait 10 minutes.** A node gets no fleet
  installation for 10 minutes after it joins revision sync, after every
  leave, and only once an operator opted it in.
- **Not run against a real Agent.** The Core side is tested with dbtest
  and in-process doubles; the Agent's fleet support (`fleet_address.v1`,
  `not_after`, renewals without a session reset) is verified only by the
  Agent's own end-to-end workflow.

## Auto placement (ADR-0040)

- **Distance is an estimate.** The round trip is computed from great-circle
  distance (`2 × km / 100 + 10` ms), not measured. Routing that is much
  worse than the distance suggests (or peering that is much better) is not
  seen; learned latency from the apps is a follow-up in the ADR.
- **Country centroids are a poor guess for large countries** (US, RU, IN,
  BR, CN, CA, AU). Without Cloudflare's "Add visitor location headers"
  transform only `CF-IPCountry` arrives and a customer is placed from the
  centre of the country. Nodes without their own `latitude`/`longitude`
  use their country's centroid too.
- **Node-address detection covers `public_host` only.** A device that calls
  the API through its tunnel is recognised when Cloudflare sees one of the
  addresses `public_host` resolves to (reloaded every 5 minutes in the
  background). A node whose egress address differs from that (NAT, a
  separate egress IP, IPv6 egress with an IPv4-only `public_host`) is not
  recognised: the connect is placed for the node's location **and, since
  ADR-0049, that location is recorded** as the customer's (see "Client
  location records" below).
- **Moves happen on connect only.** A device on a node that became
  overloaded or failing stays there until its next `POST vpn/connect`;
  nothing migrates peers in the background, by design (each move resets two
  inbounds for about 15 s, ADR-0028).
- **Load figures need the new node gateway.** During a rolling deploy, a
  node whose heartbeats go through an older gateway has no fresh load
  figures (treated as no data) and `booted_at` is not written, so the slow
  start after a restart does not apply to it.
- **No alert** on `routevpn_scheduler_limits_relaxed_total` or on the move
  rate yet; no Grafana panel.
- **Auto with the tunnel up uses the device's last known location**
  (ADR-0049). The Android app's own API calls go through the tunnel, so a
  connect made while it is up comes from a node's address and has no
  location of its own; placement uses the device's last recorded point or
  country when it is at most 7 days old, and otherwise keeps the
  installation used last (ADR-0048 decision 56). A device that has only
  ever connected with the tunnel up has no location to fall back on.
- **Fleet Auto ranks the near band by load, not by distance.** Regions
  within `SCHEDULER_NEAR_BAND_MS` count as equally near (as for session
  peers), so a device can be answered from a slightly farther region of
  the band whose node is less loaded or ranks first for it.
- **A fleet move waits for the new installation to be active.** A device
  whose installation on the nearer node is still provisioning (a node just
  added, or the device job not run yet) keeps an active one elsewhere
  until then; the connect never creates a second row for a device that
  already has one.
- **Fleet connects during a key rotation.** Until the rotation's
  revocation job runs, a node that still holds the previous key's row
  cannot take a row of the new key; a device with no row of its new key
  on any usable node takes the session path then (`scope=fleet`: 503),
  instead of getting the old key's row, which would not work.
- **On Auto, Android does not fall back to another fleet node** when the
  chosen one does not complete a handshake; it reports the failure. Local
  switching applies to an explicit location only.

## Client location records (ADR-0049)

- **The location is Cloudflare's estimate**, by IP address, and can be
  wrong (mobile carriers, CGNAT, corporate proxies, other VPNs). It is
  shown as "as reported by Cloudflare".
- **Spoofable outside Cloudflare.** Production accepts only Cloudflare's
  connections, and Cloudflare sets the location headers. A development
  or test stack without Cloudflare stores whatever `cf-ipcountry` and
  `cf-ipcity` a client sends (bounded and validated, but not true).
- **A node's egress address that is not its `public_host`** is not
  recognised as a node, so a connect or sign-in through such a node is
  recorded with the node's location (see "Node-address detection" above).
  Before the API has loaded the node addresses once after start, every
  request's location is dropped (recorded as unknown, not as through a
  node).
- **Audit records keep their location forever** (the audit log is never
  pruned and survives account deletion); sessions, devices and the connect
  history are pruned or erased.
- **Audit records carry no location until `AUDIT_RECORD_LOCATION=true`.**
  The switch is off by default so a rollback to an earlier release keeps
  verifying the audit chain. Once it is on, rolling back to a release from
  before ADR-0049 makes that release report the chain broken at the first
  version-2 record (`RouteVPNAuditChainBroken`) and stop verifying after
  it, until the newer release is back.
- **A card number shows the card account's locations.** Whoever holds the
  number signs the account in (A19) and sees its sign-in and connect
  locations and connect history, like the customer does.
- **Failed connects are not recorded** in the connect history.
- **Customers cannot open the history of a removed device** (the device
  menu is shown for active devices only); staff can.
- **Retention may drop a fresh `last_ip`.** A connect committing while the
  retention rule runs can lose the address it just wrote on the device
  (the history row stays); the next connect writes it again.

## Where VPN connections come from (ADR-0058)

- **Needs a new Agent, on `awg` nodes.** Sessions show no address until the
  node's Agent sends `PeerHandshake.endpoint_ip`. The 3x-ui API does not
  return a peer's endpoint, so nodes with that backend never show one. The
  Core side is tested with an in-process Agent; the real one only by the
  `agent-e2e` workflow, once its release sends the field.
- **The country is an estimate** from the DB-IP Lite list of the release
  (mobile carriers, CGNAT and other VPNs show their own country). It is not
  evidence of who or where somebody is, and there is no city.
- **Only the first and the latest address of a session are kept.** The
  networks in between are not. The latest one is as new as the latest
  handshake (about every 2 minutes during traffic).
- **An open session keeps its addresses.** Their retention counts from the
  session's end, so the first address of a tunnel that never drops stays as
  long as the tunnel does.
- **A stored answer can outlast a deleted account by up to 24 hours.** The
  answer to `POST /api/v1/devices/{id}/keys` sent with an `Idempotency-Key`
  contains the device with its addresses (`last_ip`, `vpn_ip`) and is kept in
  `idempotency_keys` until it expires. Nobody can read it through the API
  after the deletion.
- **An account deleted by the previous release** (a rollback, or during a
  rolling upgrade) keeps its sessions' addresses until a worker of this
  release runs `data_retention` (hourly).

## High availability (Phase 8)

- **Drilled on one host only.** Fencing uses `docker compose stop` and
  `standby.signal`. Across hosts this is not enough: it needs STONITH or a
  cloud API, and the nodes need a network between them.
- **Database failover is manual.** No writes are possible until an operator
  runs `scripts/ha-failover.sh`. Replication is asynchronous: a crash can
  lose transactions the standby had not received. In the drills, none were
  lost.
- **A network partition was not tested.** A primary cut off from the
  standby, but still reachable by some services, keeps accepting their
  writes.
- **A fenced old primary blocks `docker compose up`** (through `depends_on`)
  when it cannot follow the new timeline, until it is rebuilt with
  `scripts/ha-rebuild-standby.sh`.
- **One `nginx` and one `nodegw-lb`.** They are still single instances.
- **No TLS between the services and the database nodes** in the overlay
  (`DATABASE_SSLMODE=disable` by default); each node would need its own
  certificate.
- **Valkey keeps no data on disk.** A primary that restarts before the
  Sentinels notice comes back empty, and the replica re-syncs that empty
  state, so rate-limit counters reset.
- **A promotion waits for the WAL summarizer** (`summarize_wal=on`, for
  incremental backups). `ha-failover.sh` wakes it with configuration
  reloads. A manual `pg_promote` without that can take up to about 30 s.
- **The first base backup after a failover should be a full one**: WAL
  summaries are local to each node.

## Job queue

- Polling-based (default 1 s idle interval). No LISTEN/NOTIFY wake-up yet.
- Running jobs cannot be cancelled (only pending ones, via `Store.Cancel`).
  There is no admin API for the queue yet.
- Periodic tasks (`internal/platform/periodic`) run in every worker with a
  PostgreSQL advisory lock so that one instance runs each task at a time. They
  are fixed-interval loops, not a cron scheduler with catch-up. Periodic
  reconciliation uses 15-minute buckets, so a missed run is picked up by the
  next one.
- Queue statistics use `count(*)` over non-terminal and dead jobs every
  reaper interval. That is fine at control-plane volumes, but should be
  revisited if dead jobs accumulate into the millions.

## Verification gaps

- **Load testing.** It was performed on one shared host only, with 200
  customers, 4 nodes and 3 minutes; every agreed threshold passed
  ([load-testing.md](../testing/load-testing.md)). **There are no capacity
  claims at production scale**, and there were no soak tests. The fleet
  load test (`tests/load/fleet`, ADR-0048 Phase 3) ran the Core's fleet
  code at 65,000 devices on 20 in-process Agents. It ran in containers on
  one shared host, without real Agents, engines or a network.
- The Phase 7 stack was built locally from the unmodified Dockerfile. The
  image CVE scan (Trivy) could not run locally, because its database could
  not be downloaded; it runs in the CI `docker` workflow.
- Payment flows were tested only against the in-repository test double;
  no real provider has been exercised.
- Real SMTP relays have not been tested; delivery was verified against
  Mailpit (plain SMTP) and the STARTTLS refusal path with a fake server.
- **No external security review or penetration test.** Phase 7 ran an
  internal review. The OWASP ZAP baseline (`dast.yml`) runs daily; it is
  passive and unauthenticated.
- **Production readiness is not claimed.**
