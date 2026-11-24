# Known Limitations

Kept current at the end of each phase. As of **Phase 1**:

## Functional scope

- **No business endpoints exist yet.** `/api/v1/*` returns `404 not_found`.
  Authentication, users, RBAC, subscriptions, devices, nodes, provisioning,
  usage, billing, payments, resellers, vouchers, notifications and audit
  logging are designed (module docs) but **not implemented**. Their
  packages contain only `doc.go`.
- The worker has **no job handlers registered**. It runs lease recovery,
  retention and queue metrics only. ProvisionPeer, RevokePeer, ReconcileNode,
  CollectUsage, ExpireSubscription, ProcessPayment, SendNotification and
  CleanupExpiredSessions arrive with their modules.
- The gRPC Agent contract is a design document. No `.proto` file, no gRPC
  server, no mTLS yet (Phase 4).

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
- The CI workflows have not run on GitHub yet. Cross-workflow ordering is not possible (`needs` works only inside one file), so all workflows run independently and in parallel. The `e2e` workflow builds its own image instead of reusing the `docker` workflow's.
- GitHub Actions are pinned to version tags (v7), not commit SHAs. Their latest versions could not be verified from this environment (GitHub access is limited to this repository). They are the versions Dependabot proposed.
- `github.com/sethvargo/go-retry` is held at v0.6.0: v0.7.0 removed `retry.BackoffFunc`, which goose v3.30.1 needs (Dependabot is told to ignore it).

## Job queue

- Polling-based (default 1 s idle interval). No LISTEN/NOTIFY wake-up yet.
- Running jobs cannot be cancelled (only pending ones, via `Store.Cancel`).
  There is no admin API for the queue yet.
- No recurring (cron-style) job scheduler. Periodic jobs (reconciliation,
  usage collection) will be added with an idempotent scheduler in Phase 4/5.
- Queue statistics use `count(*)` over non-terminal and dead jobs every
  reaper interval. That is fine at control-plane volumes, but should be
  revisited if dead jobs accumulate into the millions.

## Verification gaps in Phase 1

- Load testing has not been performed. **No performance or capacity claims.**
- The Docker image was built locally from a variant of the Dockerfile that
  only adds the sandbox's TLS-inspection CA. The unmodified Dockerfile is
  exercised by the CI `docker` job.
- Trivy (0.76.2) was run locally against the built image: 0 HIGH/CRITICAL
  findings. The GitHub Actions workflow itself has not run on GitHub yet.
  It was validated with `actionlint` only, and each step's commands were run
  locally.
- **Production readiness is not claimed.**
