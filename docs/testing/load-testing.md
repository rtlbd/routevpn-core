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
