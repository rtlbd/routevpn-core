# Known Limitations

Kept current at the end of each phase. As of **Phase 5**:

## Functional scope

- **Implemented:**
  - Phase 1: foundation.
  - Phase 2: authentication, users, RBAC, audit log.
  - Phase 3: plans, subscriptions, devices, Idempotency-Key.
  - Phase 4: node inventory, enrolment, node PKI, heartbeats and health.
  - Phase 5: provisioning, IPAM, scheduling, sessions, client configuration.
- **Designed but not implemented** (module docs only): usage, billing,
  payments, resellers, vouchers and notifications.
- **Worker jobs:** the authentication e-mail jobs, `subscriptions.expire`
  and the `vpn.*` provisioning jobs.
- **Periodic tasks:** `auth_cleanup`, `subscription_expiry_sweep`,
  `idempotency_cleanup`, `node_health_sweep`, `node_heartbeat_prune`,
  `vpn_reconcile_schedule`, `agent_command_prune` and `vpn_session_sweep`.
  CollectUsage and ProcessPayment arrive with their modules.
- **There is no RouteVPN Agent in this repository.** It is a separate
  program (`routevpn-agent`). The Core side of the protocol is exercised by
  test Agents only:
  - an in-process double over real gRPC;
  - an e2e test Agent against the compose stack.

  **No real AmneziaWG peer has been provisioned by the Core.** The
  Agent–3x-ui path was verified separately, by hand, in the ADR-0006 gate.

## Nodes (Phase 4)

- Health relies on the Agent's own report and heartbeat timing (threat model
  A10). Detection of a silent node takes 45–55 s.
- The enrolment rate limit is per source address as the gateway sees it;
  behind NAT or Docker's userland proxy callers share it (A9).
- Rotating the issuing CA or the trust bundle requires a gateway restart.
  With Compose file secrets, the gateway certificate must be overwritten in
  place to be hot-reloaded ([pki.md](../operations/pki.md)).
- Nodes cannot be deleted (no endpoint); disable them. Heartbeat history is
  kept 7 days.
- A single gateway instance was tested; several replicas behind a TCP load
  balancer should work (no in-memory state besides the certificate cache)
  but were not tested.

## Provisioning (Phase 5)

- **3x-ui resets every session on an inbound on any peer change.** That is
  a property of 3x-ui v3.10.0, measured at 0–28 s of client outage
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md#peer-findings-that-bind-the-agent-design)).
  The Core sends one command per peer change, so frequent connects and
  disconnects on a node disrupt its other clients. Batching belongs in the
  Agent; it is not designed yet.
- **Only the AmneziaWG 1.x/2.x obfuscation parameters are accepted.** The
  3x-ui 3.1 fields are rejected until a 3.1-capable official client is
  verified. Interoperability with the official Amnezia clients has **not**
  been verified at all.
- **IPv4 only.** One pool per node and no IPv6 tunnel addresses. The
  configuration still routes `::/0` into the tunnel, so the client's IPv6
  traffic is blocked rather than leaked outside it. IPv6 at runtime is not
  verified.
- **One engine per node.** A node is one 3x-ui inbound: one port, one
  subnet, one parameter set. Multiple inbounds per node are not modelled.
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
  that never returns must be cleaned up by hand: there is no node-deletion
  endpoint yet.
- **Sessions come from the Agent's handshake reports only**, so their
  accuracy depends on the Agent. Byte counters are not stored (usage is a
  later phase).
- **The connect rate limit** (60 per account per hour) is per account, not
  per device.
- **Plan tiers do not affect node selection.** Nodes have no tier yet; only
  allowed regions are enforced.
- **An invalid `EngineInfo` rejects the whole heartbeat.** This is
  deliberate (fail closed), but a misconfigured Agent therefore also loses
  its health.

## Entitlements (Phase 3)

- **Revocation reaches nodes from Phase 5 on.** `vpn.revoke_peers` jobs
  queued earlier find no peers and complete.
- Subscriptions are activated only by administrators. Payments, vouchers,
  customer self-service renewal and expiry reminders are Phase 6. No plan
  changes (upgrade/downgrade) of a current subscription; no future start dates.
- Bandwidth limits and tiers are stored and snapshotted but not enforced
  (usage ledger: Phase 6). Allowed regions are enforced by the scheduler
  (Phase 5).
- `devices.last_seen_at` is set from handshake telemetry (Phase 5); devices
  that never connected keep it null.
- Device listings return at most 500 devices; subscription history at most
  1000 entries (far above realistic sizes).
- Idempotency-Key covers the endpoints listed in
  [api-conventions.md](../api/api-conventions.md#idempotency), not the Phase 2
  endpoints. A crash between a handler's commit and storing its response
  blocks that key for 24 hours (accepted risk A8).

## Identity (Phase 2)

- Changing the e-mail address is not supported (needs verification of the new
  address).
- Invitations create a `customer`; other roles are assigned in a second call
  (`PUT /admin/users/{id}/roles`).
- Reseller scoping is not implemented (Phase 6); the `reseller` role grants nothing yet.
- Audit chain verification is a CLI command (`admin audit-verify`), not a
  scheduled worker task; schedule it externally. The chain does not protect
  against a database superuser rewriting it end to end.
- Lockout is a fixed 15-minute window per address (no progressive delay, no
  CAPTCHA). Fixed windows allow up to twice a limit across a window boundary.
- Small timing differences remain on `forgot-password` and on registration of
  an existing address (threat model A4).
- No notification e-mail on security events (new sign-in, password changed,
  refresh token reuse); audit entries are written. Notifications are Phase 6.
- No WebAuthn/passkeys; TOTP only.
- Losing `AUTH_TOTP_ENCRYPTION_KEY` disables every enrolled authenticator.
  There is no key-rotation command for it yet (rotation would re-encrypt
  `user_totp`).
- E-mails are plain text in English only.

## Engine compatibility risk

- 3x-ui **v3.10.0** was verified on 2026-11-27 in containers: API, auth,
  peers, counters, and a real handshake between two 3x-ui instances
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md)).
- **Not verified:**
  - the official Amnezia clients;
  - IPv6 at runtime;
  - 3x-ui's release notes;
  - the bulk client endpoints;
  - versions other than v3.10.0. The Agent must pin it.
- The fallback is still direct `awg` management in the Agent.

## Operations

- Single-host Compose topology only. No HA, and no automated backups or
  WAL archiving configured (procedures documented, not exercised).
- No Grafana dashboards are committed. Alert thresholds are initial guesses.
- PostgreSQL and Valkey traffic inside the Docker network is plaintext.
  Production requires the explicit `DATABASE_ALLOW_INSECURE=true` waiver
  for this topology. The Valkey password is passed on the command line
  (visible via `docker inspect`). Use an ACL file in hardened deployments.
- Upgrading an existing PostgreSQL volume to a newer major image (17 → 18 → 19) needs a dump and restore (the new container refuses to start on old data). See [deployment.md](../operations/deployment.md#postgresql-major-version-upgrades).
- One database role is used for both migrations and the application (least-privilege split planned for Phase 7).
- No deployment workflow yet. CI only verifies.
- Cross-workflow ordering is not possible (`needs` works only inside one file), so all workflows run independently and in parallel. The `e2e` workflow builds its own image instead of reusing the `docker` workflow's.
- GitHub Actions are pinned to version tags (v7), not commit SHAs. Their latest versions could not be verified from this environment (GitHub access is limited to this repository). They are the versions Dependabot proposed.
- `github.com/sethvargo/go-retry` is held at v0.6.0: v0.7.0 removed `retry.BackoffFunc`, which goose v3.30.1 needs (Dependabot is told to ignore it).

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

- Load testing has not been performed. **No performance or capacity claims**
  (in particular for Argon2id under concurrent logins: 64 MiB per hash, at
  most `AUTH_PASSWORD_HASH_CONCURRENCY` at a time per API instance).
- The Phase 5 stack was built locally from the unmodified Dockerfile. The
  image CVE scan (Trivy) could not run locally in Phase 5, because its
  database could not be downloaded; it runs in the CI `docker` workflow.
- Real SMTP relays have not been tested; delivery was verified against
  Mailpit (plain SMTP) and the STARTTLS refusal path with a fake server.
- No external security review yet (Phase 7).
- **Production readiness is not claimed.**
