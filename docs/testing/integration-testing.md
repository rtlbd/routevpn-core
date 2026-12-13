# Integration Testing

```bash
make test-integration
```

This starts `postgres` and `valkey` from `compose.yaml`, then runs every test
with `-race` and coverage, with:

| Variable | Value |
|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | admin URL to the compose PostgreSQL (needs `CREATE DATABASE` and `CREATEROLE`) |
| `ROUTEVPN_TEST_VALKEY_ADDR` / `_PASSWORD` | compose Valkey |

## Isolation

`internal/platform/database/dbtest`:

- `NewDatabase(t)` creates `routevpn_test_<random>` and drops it (`WITH (FORCE)`) in `t.Cleanup`.
- `NewMigratedPool(t)` also applies all migrations **as the owner** and
  returns a pool connected as **`routevpn_test_app`**. That is a
  least-privileged member of `routevpn_app`, created once per cluster
  (Phase 7), so the whole integration suite runs with the production
  privileges
  ([ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md)).
- Tests that tamper with append-only tables on purpose use
  `NewMigratedOwnerPool(t)` or `OwnerPool(t, url)`.

Each test therefore gets a pristine schema, so tests are independent and
parallel-safe.

## What is covered against real services

- Migrations: up, idempotent re-up, full down, re-up, status and version
  output, schema checker before and after.
- Job queue: transactional enqueue (rollback means no job), idempotency
  (including 20 concurrent enqueues → 1 row), claim ordering and filtering,
  8 concurrent claimers over 200 jobs with no double assignment, retry,
  backoff and dead transitions, lease expiry, reaping and stale-worker
  fencing, crash recovery by a replacement worker, graceful and forced
  shutdown, concurrency limit, pruning with history cascade, CHECK
  constraints.
- Process lifecycle: `api.Run` and `worker.Run` start against real
  dependencies and shut down cleanly. The worker refuses an unmigrated schema.
- Valkey: connect, ping, wrong password rejected; the rate limiter (windows,
  peek versus hit, reset, fail-closed and fail-open rules, hashed keys).
- Identity (Phase 2): every auth flow against PostgreSQL in `internal/auth`
  (see [security-testing.md](security-testing.md#identity-phase-2-implemented));
  users, RBAC and audit services; append-only and CHECK constraints in
  `migrations/schema_test.go`; the admin CLI (`cmd/admin`).
- Entitlements (Phase 3): plans, subscriptions (state machine, concurrent
  grants, expiry and sweep), devices (key validation, the limit under 12
  concurrent registrations, rotation, revocation, lifecycle hooks), the
  revocation outbox, and the Idempotency-Key store (replay, mismatch,
  concurrency, release on 5xx and panic, expiry) in
  `internal/{plans,subscriptions,devices,provisioning}` and
  `internal/platform/idempotency`; constraint tests for the new tables in
  `migrations/schema_test.go`.
- Nodes (Phase 4): `internal/nodes` against PostgreSQL (node CRUD and
  admin states with authorization, enrolment tokens, a token used once under
  concurrent registrations, authentication, renewal and revocation,
  re-enrolment, the heartbeat health state machine); `internal/app/nodegw`
  with a real gRPC server over TLS on a migrated database
  (`TestEnrolHeartbeatRenewRevoke`, `TestTLSPolicy`: TLS 1.2, a foreign CA,
  a stray certificate from the right CA and a server certificate used as
  client certificate are all refused; the enrolment rate limit and its
  fail-closed path; certificate hot reload; the issuer-chain startup check),
  and `TestRunStartsAndStopsCleanly` (`nodegw.Run` against real PostgreSQL
  and Valkey; skips without `ROUTEVPN_TEST_VALKEY_ADDR`). `internal/platform/pki`
  and `cmd/admin` (`admin pki`) have unit tests that need no services.
- HTTP end to end inside the test process
  (`internal/app/api/identity_integration_test.go`): the real router with the
  real services, the Valkey rate limiter and a real queue runner delivering
  e-mails to a capturing sender. A random client IP and e-mail suffix per run
  keep the shared Valkey's counters independent between runs. These tests skip
  without `ROUTEVPN_TEST_VALKEY_ADDR`.
- Black box (`tests/e2e`, build tag `e2e`): the compose stack through Nginx,
  reading e-mails from Mailpit's API (`ROUTEVPN_E2E_MAILPIT_URL`), plus the
  CLI-bootstrapped superadmin flow (`ROUTEVPN_E2E_ADMIN_EMAIL/_PASSWORD`),
  and the plan → grant → device → rotation → suspension → cancellation flow
  (`tests/e2e/entitlement_test.go`), node enrolment and heartbeats through
  the node gateway (`tests/e2e/node_test.go`), and a VPN connection through
  a test Agent (`tests/e2e/vpn_test.go`); both are described below. The
  superadmin's 2FA enrolment runs once per test binary (`adminSession`), so
  the e2e tests can run in any order.
- Dashboard (`web/e2e`, Playwright, desktop and phone): the same stack in a
  browser. `e2e.yml` gives the staff test two superadmins of its own
  (`E2E_WEB_ADMIN_EMAIL` creates a card batch, `E2E_WEB_APPROVER_EMAIL`
  approves it), because it turns their 2FA on and the Go tests skip when
  theirs already has it. See `web/README.md`.

## Node gateway end to end

`TestNodeEnrolmentAndHeartbeat` (`tests/e2e/node_test.go`) acts as a
RouteVPN Agent against the running stack: it dials the gateway with TLS 1.3,
trusting only the RouteVPN root CA, and uses the admin API through Nginx.

1. Creates a node (`POST /api/v1/admin/nodes`); enabling it before
   enrolment is refused (409).
2. Issues an enrolment token and calls `RegisterNode` with a fresh ECDSA
   P-256 key; checks the node ID and the 15 s heartbeat interval.
3. Reusing the token gives `Unauthenticated`; `Heartbeat` without a client
   certificate gives `Unauthenticated`.
4. Sends a heartbeat with the issued certificate: the node is `healthy` and
   `disabled`, and the admin API shows `enrolled`, the Agent version and the
   latest heartbeat. After `/enable` the next heartbeat reports `enabled`.
5. Revokes the certificate through the admin API: the next heartbeat **on
   the same connection** gives `Unauthenticated`.
6. Re-enrols with a new token and sends a heartbeat with the new
   certificate; the heartbeat history holds 3 samples.

## VPN connection end to end

`TestVPNConnectThroughAgent` (`tests/e2e/vpn_test.go`) runs a minimal test
Agent against the compose stack. The Agent keeps an in-memory peer table and
answers `EnsurePeer`, `RevokePeer` and `Reconcile` on the `Connect` stream.
The test exercises the real API, the worker's `provisioning` queue, the
command mailbox and the gateway's stream.

1. **Set up and enrol a node.** It creates a node in a region unique to
   the run, sets its IP pool (`10.77.0.0/24`), and enrols the test Agent.
2. **Report the engine.** A heartbeat with invalid AmneziaWG parameters
   (`Jmin > Jmax`) is refused with `InvalidArgument`. A valid heartbeat
   with `EngineInfo` and `peers.v1` is accepted, and the admin node view
   shows the engine and its subnet.
3. **Open the stream.** It opens `Connect` and enables the node.
4. **Prepare a customer.** A verified customer gets a plan and a device.
5. **Connect.** `POST /api/v1/vpn/connect` is retried until the node is
   eligible. The connection becomes `active` (it holds the peer and the
   configuration).
   - **Address and endpoint.** `10.77.0.2/32` and `host:51820`.
   - **Parameters.** The AmneziaWG parameters are present.
   - **No private key.** There is no `PrivateKey` line.
6. **Session.** A `PeerHandshakes` event makes the session `connected`.
7. **Disconnect and revocation.** A disconnect leaves the peer `active`
   on the test Agent (ADR-0028). An administrator's revocation makes it
   `revoked` and removes it from the test Agent. The session ends with
   `peer_revoked`, and the admin peer list shows the peer.

**What it does not cover.** The test Agent applies commands to memory.
Nothing is configured in AmneziaWG or 3x-ui. That path was verified
separately, in the ADR-0006 gate.

| Variable | `make e2e` variable and default | Meaning |
|---|---|---|
| `ROUTEVPN_E2E_NODEGW_ADDR` | `E2E_NODEGW_ADDR=127.0.0.1:9443` | gateway `host:port` (the server certificate must name that host; the development one covers `127.0.0.1`, `localhost` and `nodegw`) |
| `ROUTEVPN_E2E_NODE_CA_FILE` | `E2E_NODE_CA_FILE=$(CURDIR)/secrets/pki/root/root.crt` | root CA certificate to trust; absolute because `go test` runs in `tests/e2e` |
| `ROUTEVPN_E2E_ADMIN_EMAIL`, `ROUTEVPN_E2E_ADMIN_PASSWORD` | `E2E_ADMIN_EMAIL`, `E2E_ADMIN_PASSWORD` (empty) | superadmin for the admin API |

The test skips when the gateway variables or the admin credentials are
missing. It creates a node, so run it only against development or CI stacks.

## CI

Each check is its own workflow file in `.github/workflows/`:

| File | Check | Required check name |
|---|---|---|
| `lint.yml` | gofmt, go vet, staticcheck, `go mod verify`, tidy, `make proto-check` (buf lint and generated-code drift in `api/gen`), `make actionlint` (workflow files) | `Format, vet, staticcheck, tidy` |
| `test.yml` | unit and integration tests, `-race`, coverage (PostgreSQL + Valkey service containers) | `Tests (unit + integration, race detector)` |
| `migrations.yml` | up, full rollback, up again, file naming | `Migration validation` |
| `golangci-lint.yml` | golangci-lint (`.golangci.yml`) and its formatter check | `golangci-lint` |
| `gitleaks.yml` | secret scan over the full git history (`.gitleaks.toml`) | `gitleaks` |
| `vulncheck.yml` | govulncheck | `Dependency vulnerability scan` |
| `vulncheck.yml` | npm audit of `web/package-lock.json`: high or critical in shipped packages, critical in tooling | `Dashboard dependency audit (npm)` |
| `web.yml` | Playwright image in `e2e.yml` matches `@playwright/test`, dashboard lint, type check, unit tests, build, `check:api` | `Lint, type check, test, build` |
| `build.yml` | `make build` (every binary in `CMDS`: api, worker, nodegw, migrate, admin), smoke check of api, worker, migrate | `Build binaries` |
| `docker.yml` | compose validation, image build, non-root check, Trivy | `Image build, scan and compose validation` |
| `e2e.yml` | full compose stack (including `nodegw` with a throwaway development PKI) and black-box tests, audit chain check, log scans for leaked secrets | `End-to-end (compose stack)` |
| `agent-e2e.yml` | this Core's compose stack with the real node Agent (routevpn-agent `main`), a real 3x-ui node of the version the Agent pins (v3.12.0 from 2026-12-06) and real AmneziaWG clients (a second 3x-ui and the official awg-quick client): enrolment, provisioning, traffic through the tunnel, sessions and usage, drift, restarts, revocation (the test lives in routevpn-agent's `test/e2e`) | `End-to-end with the Agent` |

The workflows are independent. They run in parallel, and there is no ordering
between them (GitHub `needs` works only inside one file). Which of them
`main` requires, and how to enable that, is in
[branch-protection.md](../development/branch-protection.md).

All jobs run on GitHub-hosted runners by default
(`runs-on: ${{ fromJSON(vars.RUNS_ON || '["ubuntu-latest"]') }}`; ADR-0024,
second amendment). Set the repository variable `RUNS_ON` (a JSON array) to
use other runners, for example `["self-hosted","docker-runner"]`, but read
[branch-protection.md](../development/branch-protection.md#self-hosted-runners-and-forks)
first. Runners need Docker, make, bash, openssl and curl. Go is installed by
`actions/setup-go` in the workflows that need it (in `e2e.yml`,
`scripts/gen-dev-env.sh` creates the development PKI with `go run ./cmd/admin pki`).

Service containers in `test.yml` and `migrations.yml` use
`postgres:19.0-alpine3.24` and `valkey/valkey:9.2.0-alpine3.24`, the same
versions as `compose.yaml` (keep them in sync).

Parallel jobs on one Docker host do not collide: service containers in
`test.yml` and `migrations.yml` get random host ports
(`job.services.<name>.ports[...]`), and `e2e.yml` uses a unique Compose
project name, a unique image tag and non-default host ports (HTTP 18080,
PostgreSQL 15432, Valkey 16379, Mailpit 18025/11025, node gateway 19443).
`agent-e2e.yml` does the same with ports 38080, 35432, 36379, 38025/31025,
39443, 39090 (Prometheus) and 33000 (Grafana), and its own container names
and tunnel network (`rv-core-e2e`, 10.251.0.0/24); routevpn-agent's own
`e2e.yml` uses the 28xxx ports, `rv-agent-e2e` and 10.250.0.0/24, so the
two can run at once. Images built by `docker.yml`, `e2e.yml` and
`agent-e2e.yml` are removed at the end.

### Access to routevpn-agent in `agent-e2e.yml`

routevpn-agent is a private repository, and `agent-e2e.yml` uses no key or
token for it: routevpn-agent's `.github/actions/agent-source` action copies
its files into the workspace, and GitHub downloads the repository to run the
action. In the other direction, routevpn-agent's `e2e.yml` uses this
repository's `.github/actions/core-source`. That needs, once, in **each** of
the two repositories:

> Settings → Actions → General → Access → "Accessible from repositories
> owned by rtlbd"

Without it the job fails at the step that uses the other repository's
action ("Unable to resolve action" / "repository not found").

### Log scans in `e2e.yml`

After the tests, `e2e.yml` greps the logs of every container
(`docker compose logs`) and fails the job if they contain:

| Pattern | Catches |
|---|---|
| `ci-leak-probe` (sent as a query string to `/healthz`) | query strings in access logs |
| the job's superadmin password, `end to end passphrase` | passwords in logs |
| `rvn_enrol_` | node enrolment tokens (their fixed prefix) |
| `PRIVATE KEY` | PEM private keys (for example the gateway's or the issuing CA's key) |

On failure the full logs are dumped before tear-down.
