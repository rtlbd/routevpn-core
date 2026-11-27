# Load Testing

- **Status:** Implemented (Phase 7). The scenarios ran against the compose
  stack on one shared 4-CPU host. The results show regressions and
  correctness under load, **not production capacity**. No capacity claim is
  made.

## Tooling

| Part | Location | Role |
|---|---|---|
| Harness | `tests/load/harness` (Go) | `prepare` creates a plan, nodes with IP pools, and verified customers, each with a subscription and a device, all through the public and admin APIs and Mailpit. `agents` enrols the nodes and plays their Agents: heartbeats, the `Connect` stream (applying peer commands), and `PeerUsage` every 10 s. |
| Scenarios | `tests/load/scenarios.js` (k6 1.4.2) | HTTP load with thresholds |
| Runner | `tests/load/run.sh` | Runs both in containers on the stack's networks and writes `summary.json`, `k6.txt` and `agents.log` |

The harness and k6 talk to the API directly, not through Nginx, whose
per-IP limits would cap one load generator. Each simulated client sends its
own `X-Forwarded-For`, which the API trusts from the compose networks, so
the **application's** per-IP and per-account limits apply per client as in
production.

```bash
printf '%s' "$PW" | docker compose run --rm -T admin create-superadmin --email load-admin@example.com
LOAD_ADMIN_EMAIL=load-admin@example.com LOAD_ADMIN_PASSWORD="$PW" tests/load/run.sh /tmp/load
```

It creates customers, nodes and the admin's 2FA, and keeps the admin's TOTP
secret in `state.json`, so run it again with the same output directory.
**Never run it against production.**

## Scenarios

| Scenario | Load | Measures |
|---|---|---|
| `reads` | 40 requests/s for 3 min, round-robin over profile, subscription, devices, plans, usage, notifications, servers, connections | read latency |
| `auth` | 3 login + refresh pairs/s for 3 min | Argon2id-bound latency |
| `connect` | **Connect storm**: all 200 devices connect within seconds, 30 s in; each polls until `active` | connect latency; time to an active configuration (scheduler, IPAM, provisioning queue, Agent round trip) |
| usage ingest | 4 nodes report `PeerUsage` for every peer every 10 s for the whole run | ingest correctness under concurrent load |

## Thresholds (agreed for Phase 7)

| Measure | Threshold |
|---|---|
| Error rate (non-2xx) | < 0.1 % |
| p95, reads | < 300 ms |
| p95, writes and connect | < 500 ms |
| p95, login and refresh | < 1.5 s |
| Connections that never became active | 0 (activation p95 < 10 s) |
| Database pool use | < 80 % |
| Job queue | no unbounded growth |

## Results (2026-11-27, Phase 7)

The setup: 200 customers, 4 nodes (250 peers each), and the stack built from
the repository Dockerfile. Argon2id ran with its defaults (64 MiB, t=3,
p=2), and the API had `AUTH_PASSWORD_HASH_CONCURRENCY=4`.

| Measure | Result | |
|---|---|---|
| Requests | 10 186, **0 failed** | pass |
| Reads, p95 / p99 | **6.0 ms** / 15.4 ms | pass |
| Writes and connect, p95 / p99 | **263 ms** / 306 ms | pass |
| Login and refresh, p95 / p99 | **99 ms** / 115 ms | pass |
| Connect storm | 200/200 active; activation p50 1.6 s, **p95 2.6 s**, max 2.9 s | pass |
| Checks | 8 683/8 683 | pass |
| Database pool, peak (Prometheus, 15 s scrapes) | **5 %** (1 of 20 connections) | pass |
| Oldest ready job, peak | 0.64 s; no failed or dead jobs | pass |
| 5xx responses | 0 | pass |
| Usage accounting | All 200 peers' ledger sums equal their last reported counters; daily totals equal the ledger; no samples ignored | correct |
| Agents | About 52 commands per node; every peer ended active | — |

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
