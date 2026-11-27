# Known Limitations

Kept current at the end of each phase. As of **Phase 3**:

## Functional scope

- Implemented: foundation (Phase 1); authentication, users, RBAC, audit log
  (Phase 2); plans, subscriptions, devices, Idempotency-Key (Phase 3). Nodes,
  provisioning, usage, billing, payments, resellers, vouchers and
  notifications are designed (module docs) but **not implemented**.
- The worker runs the authentication e-mail jobs, `subscriptions.expire`,
  and the periodic tasks `auth_cleanup`, `subscription_expiry_sweep` and
  `idempotency_cleanup`. ProvisionPeer, RevokePeer, ReconcileNode,
  CollectUsage and ProcessPayment arrive with their modules.
- The gRPC Agent contract is a design document. No `.proto` file, no gRPC
  server, no mTLS yet (Phase 4).

## Entitlements (Phase 3)

- **No VPN access exists yet**, so nothing is enforced on nodes:
  `vpn.revoke_peers` jobs wait on the `provisioning` queue for the Phase 5
  handlers (excluded from the job-backlog alert until then).
- Subscriptions are activated only by administrators. Payments, vouchers,
  customer self-service renewal and expiry reminders are Phase 6. No plan
  changes (upgrade/downgrade) of a current subscription; no future start dates.
- Bandwidth limits, tiers and regions are stored and snapshotted but not
  enforced (usage ledger: Phase 6; node selection: Phase 5).
- `devices.last_seen_at` is not tracked yet (session telemetry, Phase 5).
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

- 3x-ui's native AmneziaWG support (per upstream v3.7.0 release notes) has
  **not been verified** by this project. Endpoints, authentication, counters
  and handshake telemetry are unknown until the Phase 5 verification gate
  ([ADR-0006](../architecture/architecture-decisions/0006-vpn-engine-abstraction-and-3x-ui.md)).
  The fallback is direct `awg` management in the Agent.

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
  are fixed-interval loops, not a cron scheduler with catch-up; reconciliation
  and usage collection (Phase 4/5) may need more.
- Queue statistics use `count(*)` over non-terminal and dead jobs every
  reaper interval. That is fine at control-plane volumes, but should be
  revisited if dead jobs accumulate into the millions.

## Verification gaps

- Load testing has not been performed. **No performance or capacity claims**
  (in particular for Argon2id under concurrent logins: 64 MiB per hash, at
  most `AUTH_PASSWORD_HASH_CONCURRENCY` at a time per API instance).
- Locally the Docker image is built from a variant of the Dockerfile that only
  adds the sandbox's TLS-inspection CA. The unmodified Dockerfile is
  exercised by the CI `docker` job.
- Real SMTP relays have not been tested; delivery was verified against
  Mailpit (plain SMTP) and the STARTTLS refusal path with a fake server.
- No external security review yet (Phase 7).
- **Production readiness is not claimed.**
