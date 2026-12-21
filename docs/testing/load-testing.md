# Load Testing

- **Status:** Implemented (Phase 7). The scenarios ran against the compose
  stack on one shared 4-CPU host. The results show regressions and
  correctness under load, **not production capacity**. No capacity claim is
  made.

## Tooling

| Part | Location | Role |
|---|---|---|
| Harness | `tests/load/harness` (Go) | `prepare` creates a plan, nodes with IP pools, and verified customers, each with a subscription and a device, all through the public and admin APIs and Mailpit. `agents` enrols the nodes and plays their Agents: heartbeats, the `Connect` stream (applying peer commands; reopened with backoff when it ends, as a real Agent does, since Phase 8), and `PeerUsage` every 10 s. `LOAD_NODEGW_ADDR` points the Agents at another gateway address, such as `nodegw-lb:9443` with the HA overlay. |
| Scenarios | `tests/load/scenarios.js` (k6 1.4.2) | HTTP load with thresholds |
| Runner | `tests/load/run.sh` | Runs both in containers on the stack's networks and writes `summary.json`, `k6.txt` and `agents.log` |
| Fleet load test | `tests/load/fleet` (Go, build tag `load`) | ADR-0048 Phase 3: fleet-wide installations at up to 65,000 devices × 20 nodes against a real PostgreSQL, without the compose stack ([below](#fleet-load-test-adr-0048-phase-3)) |

The harness and k6 talk to the API directly, not through Nginx, whose
per-IP limits would cap one load generator. Each simulated client sends its
own `X-Forwarded-For`, which the API trusts from the compose networks, so
the **application's** per-IP and per-account limits apply per client as in
production.

```bash
printf '%s' "$PW" | docker compose run --rm -T admin create-superadmin --email load-admin@example.com
LOAD_TEST_NOT_PRODUCTION=yes LOAD_ADMIN_EMAIL=load-admin@example.com LOAD_ADMIN_PASSWORD="$PW" tests/load/run.sh /tmp/load
```

It creates customers, nodes and the admin's 2FA, and keeps the admin's TOTP
secret in `state.json`, so run it again with the same output directory.

**Never run it against production.**
- It refuses to start without `LOAD_TEST_NOT_PRODUCTION=yes`.
- `prepare` checks for the stack's Mailpit before changing anything.
- The containers run as the invoking user, with the output directory
  private (umask 077) and the harness binary mounted read-only.
- Setup tokens last 15 minutes: keep `DURATION` at 12 minutes or less.

## Scenarios

| Scenario | Load | Measures |
|---|---|---|
| `reads` | 40 requests/s for 3 min, round-robin over profile, subscription, devices, plans, usage, notifications, servers, connections | read latency |
| `auth` | 3 login + refresh pairs/s for 3 min | Argon2id-bound latency |
| `connect` | **Connect storm**: all 200 devices connect within seconds, 30 s in; each polls (tag `kind:poll`) until `active` | connect latency; time to an active configuration (scheduler, IPAM, provisioning queue, Agent round trip) |
| usage ingest | 4 nodes report `PeerUsage` for every peer every 10 s for the whole run | ingest correctness under concurrent load |

## Thresholds (agreed for Phase 7)

| Measure | Threshold |
|---|---|
| Error rate (non-2xx) | < 0.1 % |
| p95, reads (and, separately, connect status polls) | < 300 ms |
| p95, writes and connect | < 500 ms |
| p95, login and refresh | < 1.5 s |
| Connections that never became active | 0 (activation p95 < 10 s) |
| Database pool use | < 80 % |
| Job queue | no unbounded growth |

## Results (2026-11-28, Phase 8)

The same test (200 customers, 4 nodes, 3 minutes, single-instance stack from
empty volumes), run twice on the final Phase 8 code. Every threshold passed.

| Measure | First run | Second run |
|---|---|---|
| Requests | 10 030, **0 failed** | 10 103, **0 failed** |
| Reads, p95 | 4.9 ms | 4.9 ms |
| Connect status polls, p95 | 27.8 ms | 13.4 ms |
| Writes and connect, p95 (threshold 500 ms) | 416 ms | 248 ms |
| Login and refresh, p95 | 124 ms | 126 ms |
| Checks | 8 681/8 681 | 8 683/8 683 |

The first run started right after the stack and its harness came up; the
second is close to Phase 7 (230 ms for writes and connect). Placement now
reads (node, engine) candidates; with one engine per node, as here, that is
one row per node as before. Several engines per node were not load tested.

## Results (2026-11-27, Phase 7)

The setup: 200 customers, 4 nodes (250 peers each), and a stack built from
the repository Dockerfile from empty volumes. Argon2id ran with its
defaults (64 MiB, t=3, p=2), and the API had
`AUTH_PASSWORD_HASH_CONCURRENCY=4`. This is the final run, after the
security fixes. Status polls are measured apart from reads; an earlier run
mixed them in, with reads p95 6.0 ms.

| Measure | Result | |
|---|---|---|
| Requests | 10 232, **0 failed** | pass |
| Reads, p95 / p99 | **3.0 ms** / 8.3 ms | pass |
| Connect status polls, p95 / p99 | **11.9 ms** / 39.8 ms | pass |
| Writes and connect, p95 / p99 | **230 ms** / 259 ms | pass |
| Login and refresh, p95 / p99 | **94 ms** / 107 ms | pass |
| Connect storm | 200/200 active; activation p50 1.8 s, **p95 2.3 s**, max 2.8 s | pass |
| Checks | 8 683/8 683 | pass |
| Database pool, peak (Prometheus, 15 s scrapes) | **10 %** (2 of 20 connections, api) | pass |
| Oldest ready job, peak | 0 s (at the 15 s samples); 420 jobs succeeded in the window, none failed or dead | pass |
| 5xx responses | 0 | pass |
| Usage accounting | All 200 peers' ledger sums equal their last reported counters (2 880 ledger rows); daily totals equal the ledger; no samples ignored | correct |

**Limits of this evidence:**
- **One host.** The load generator, the harness, the stack and its
  database shared 4 CPUs.
- **Short and small.** The test lasted 3 minutes with 200 customers and
  4 nodes.
- **Sampling.** Prometheus scraped every 15 s, so shorter pool peaks are
  not visible.
- **Not tested here:**
  - production-scale fleets (thousands of nodes, tens of thousands of
    peers);
  - multi-hour soaks;
  - the Nginx edge under load;
  - a remote database.

  Run them on staging before claiming capacity.

## Fleet load test (ADR-0048 Phase 3)

`tests/load/fleet` is the load test of ADR-0048 decision 41: fleet-wide
installations (every eligible device on every eligible fleet node) at up
to 65,000 devices on 20 nodes, 1.3 million installations. It is a Go test
behind the build tag `load`, so `make test` and CI never run it.

**What it drives.** The Core's own code, in one process, against a real
PostgreSQL:

| Part | How |
|---|---|
| Node gateway | `nodegw.New` with revision sync on, its own pool (20 connections), mTLS on `127.0.0.1`; sealing, deltas, snapshots, engine results, digest checks and the per-node event limits are the production code |
| Agents | One in-process sync Agent per node (`agent_test.go`): enrolled with `RegisterNode` (CSR), heartbeats with `peersync.v1`, `fleet_address.v1`, the awg backend and one `default` engine on `10.200.0.0/16`; it stores every `PeerSync` before its `SyncAck`, stages and commits snapshots, sends `sync_status` first and every minute, and reports engine results in messages of at most 1,000, paced below the gateway's per-node limit (80,000, then 2,000 a second). When the gateway closes the stream (its one-hour `MaxConnectionAge`), it reconnects and sends `sync_status` first again, as a real Agent does; any other stream error fails the test. It keeps peer IDs and generations only; there is no engine and no network |
| Worker | `provisioning.NewProvisioner` (mode `all`) on its own pool (20 connections); a job queue runner with the worker's defaults (concurrency 8, poll 1 s) runs the revocation outbox and the fleet device jobs; the test runs the periodic tasks `vpn_fleet_reconcile`, `vpn_fleet_health` and `vpn_fleet_renewal_sweep` itself, one at a time, under their production time limits (5 min, 2 min, 10 min) |
| Admin actions | Nodes are created, enabled and opted into the fleet through `nodes.Service`; accounts are suspended with `users.Suspend` and the devices hook (the revocation outbox job), as the admin API does |

**Shortcuts** (documented in the code):
- Accounts, subscriptions (tier standard, every region), devices, keys and
  fleet addresses are inserted in bulk: the state after each device's
  first fleet connect. Address allocation and `POST /vpn/connect` are not
  under test.
- Each node's `vpn_node_sync.created_at` is moved an hour back after its
  first snapshot, instead of waiting out the 10-minute sync hold.
- The periodic tasks run back to back rather than every minute: the
  backfill starts the next `vpn_fleet_reconcile` run once the Agents have
  applied the previous batch, and reports how many runs it needed (one a
  minute in production).
- After the backfill the test runs `VACUUM (ANALYZE)` on the fleet tables
  as the database owner, as autovacuum would after that much change, so
  the full-scale plans use current statistics. The vacuum matters to the
  plan bounds: the backfill moves every installation from `provisioning`
  to `active`, which leaves a dead index entry per row until it is
  vacuumed, and an index probe would then count each installation twice.
- A renewal job finds nothing to create, so the device job's candidate
  read under the creation lock may not run at all; the results then say
  so instead of showing its plan.

**Phases and checks.** The checks are sanity checks, not timing
thresholds; timings go into the results table.

| Phase | Measures | Fails when |
|---|---|---|
| Backfill | time from an empty fleet until every installation is active; reconcile runs and their durations | the backfill stalls, or `vpn_fleet_health` then reports missing installations or a coverage gap |
| Full scale | `vpn_fleet_reconcile` with nothing to do; `vpn_fleet_health`; `FleetRenewalDue`; `EXPLAIN (ANALYZE, BUFFERS)` of the coverage, pending-count, missing and unwanted statements and the generic plans of the first two | a run changes anything, health is not zero, a task passes its time limit, or a node of the coverage plan handles more rows than eligible devices + installations + 4 × nodes (decision 50, the bound of `TestFleetCoverageIsLinear`) |
| Snapshot | `BuildSnapshot` of one node and its chunk messages against the 4 MiB limit; an end-to-end transfer on an Agent's `SyncRequest` | the snapshot misses installations |
| Revocation | per suspended account (`FLEET_LOAD_REVOKE_SAMPLES` one at a time, then `FLEET_LOAD_REVOKE_BURST` at once): commit → rows revoking → change rows sealed → engine results (row revoked) | a remove is missing or not priority 1, or after the follow-up jobs and a reconcile run any installation of a suspended account is live or held by an Agent |
| Renewal | 30 more days for `FLEET_LOAD_RENEW_JOBS` accounts (default all) with one `vpn.fleet_reconcile_device` job each, as `subscriptions.Extend` does; then for every subscription, renewed by `vpn_fleet_renewal_sweep` alone | not every installation is renewed, a sweep run that finished within its limit leaves a renewal due, more than 20 sweep runs are needed, a task passes its time limit, or a job ends dead |
| Final | table and index sizes; gateway counters; streams reopened | an Agent's stored set differs from its node's live installations |

The statements are recognised in the worker pool's pgx tracer by
fragments of their SQL, so the plans are those of the statements the
Core ran, with their arguments, not copies. The test creates its own
database (`dbtest`) and drops it at the end, also when it fails.

A periodic task that passes its production time limit is cancelled, as
the worker would cancel it, and recorded under "findings"; the test goes
on (the renewal sweep is run again, as the next interval would) and fails
at its end. The coverage-plan check behaves the same way. Before the
ADR-0048 Phase 3 load-test fixes both failed at full scale; since them
the test passes at the smoke and full scales: see the results.

**Settings** (environment):

| Variable | Default | Meaning |
|---|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | (skips without it) | a PostgreSQL server where the user may create databases; never production |
| `FLEET_LOAD_DEVICES`, `FLEET_LOAD_NODES` | 2,000, 5 | the scale (at most 65,532 devices, the fleet range) |
| `FLEET_LOAD_REPEAT` | 3 | runs of each periodic task at full coverage |
| `FLEET_LOAD_REVOKE_SAMPLES`, `FLEET_LOAD_REVOKE_BURST` | 5, 100 | accounts suspended one at a time, then at once |
| `FLEET_LOAD_RENEW_JOBS` | 0 (all) | accounts renewed through device jobs |
| `FLEET_LOAD_SWEEP_RENEWAL` | on | `0` skips the renewal by the sweep |
| `FLEET_LOAD_WORKER_CONCURRENCY`, `FLEET_LOAD_POOL_CONNS` | 8, 20 | the worker's job concurrency; each pool's connections |
| `FLEET_LOAD_WATCH_PATH`, `FLEET_LOAD_MIN_FREE_GB` | off, 4 | abort (and drop the database) when the file system holding the path has less free space |
| `FLEET_LOAD_OUT` | off | also write the results (Markdown) to this file |

```bash
# Smoke run (about 3 minutes on 4 CPUs)
ROUTEVPN_TEST_DATABASE_URL=... go test -tags load -run TestFleetLoad -v -timeout 30m ./tests/load/fleet

# Full scale (decision 41), about 17 minutes on 4 CPUs; the database grows to about 2.9 GB, keep 5 GB free on the database server
ROUTEVPN_TEST_DATABASE_URL=... FLEET_LOAD_DEVICES=65000 FLEET_LOAD_NODES=20 \
  FLEET_LOAD_REVOKE_SAMPLES=10 FLEET_LOAD_REVOKE_BURST=1000 FLEET_LOAD_RENEW_JOBS=2000 \
  FLEET_LOAD_WATCH_PATH=/var/lib/docker FLEET_LOAD_OUT=/tmp/fleet-load.md \
  go test -tags load -run TestFleetLoad -v -timeout 4h ./tests/load/fleet
```

`FLEET_LOAD_RENEW_JOBS=2000` measures the device-job path on a sample
(62 jobs/s at full scale; all 65,000 accounts would take about 18
minutes); the sweep then renews everything. Lint and vet with the tag: `go vet -tags load ./tests/load/...`.

**Results** are recorded in
[ADR-0048, "Phase 3 load test"](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md#phase-3-load-test-2026-12-20)
(runs 1–5, before the fixes) and
["Full-scale rerun after the fixes"](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md#full-scale-rerun-after-the-fixes-2026-12-21-run-6)
(run 6, passed).

**Not covered:** a real Agent and engine (the Agent's `test-awg` scale test
covers 65,533 peers on one engine), the network between gateway and
nodes, several gateways or worker replicas, the HTTP API (connects,
profiles), and the periodic tasks running concurrently with each other
and with the jobs.

