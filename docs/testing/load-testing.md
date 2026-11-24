# Load Testing

- **Status:** Planned (Phase 7). No load tests exist yet, and no performance
  claims are made.

## Plan

- Tool: **k6** (scripted scenarios, thresholds, Prometheus remote-write
  output). Scripts will live in `tests/load/`.
- Environment: a staging stack sized like production, with the edge rate
  limit raised for the load generator's IPs only.

| Scenario | Goal |
|---|---|
| Auth burst (login + refresh) | Argon2id CPU cost vs. latency. Lockout correctness under load. |
| Connect storm (N devices reconnect after a node failure) | Scheduler and IPAM contention, provisioning queue throughput, backoff behaviour |
| Steady state (heartbeats + usage reports from M nodes) | Ingest capacity, DB write amplification |
| Job queue soak | Claim latency, `oldest_ready_age` under sustained enqueue, pruning impact |

Exit criteria (to be agreed before Phase 7): p95/p99 latency per endpoint,
error rate < 0.1%, no unbounded queue growth, DB pool below 80%.
