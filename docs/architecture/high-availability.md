# High Availability Design

- **Status:** Design (Phase 7). The supported deployment is still a single
  host ([deployment-architecture.md](deployment-architecture.md)). What this
  document describes beyond that is **not deployed or tested** unless it
  says so.
- **Targets:** RPO ≤ 5 min and RTO ≤ 1 h for a lost host (backup and
  restore, [backup-restore.md](../operations/backup-restore.md)), and no
  single point of failure in the HA topology below.

## What each component needs

| Component | State | Scaling and failover | Evidence |
|---|---|---|---|
| **api** | None (sessions are checked against PostgreSQL on every request; rate limits live in Valkey) | Any number of replicas behind a load balancer; drain with `HTTP_DRAIN_DELAY` | Stateless by design; one replica tested |
| **worker** | None (jobs in PostgreSQL, claimed with `SKIP LOCKED` and leases; periodic tasks behind advisory locks) | Any number of replicas; a crashed worker's jobs are reclaimed when its lease expires | 8 concurrent claimers tested (queue tests); single-run periodic tasks tested |
| **nodegw** | One Agent stream per node, recorded in `vpn_node_status.stream_gateway` | Several replicas behind a **layer-4** load balancer (TLS is end to end). A reconnecting Agent may land on any replica; the stream marker moves with it, and commands are claimed only by the gateway holding the stream. Every replica needs the issuing CA key. | Stream takeover across gateways tested (`TestSupersededStreamIsClosed`, mailbox claim tests) |
| **PostgreSQL** | All business state | A managed service, or a primary with a synchronous standby (Patroni or similar), plus WAL archiving for PITR | Logical backup and restore drilled (Phase 7 report). PITR and failover not tested. |
| **Valkey** | Rate-limit counters and coordination only; losing it is safe | Sentinel or a managed service. While it is down, rate-limited endpoints fail closed (`503`). | Fail-closed behaviour tested |
| **nginx / edge** | None | Two or more instances behind DNS or a cloud load balancer, or replaced by a managed load balancer that passes `X-Forwarded-For` (set `HTTP_TRUSTED_PROXIES`) | Single instance only |
| **Prometheus, Grafana** | Metrics and dashboards | Not on the request path. Run two Prometheus instances, or remote-write, for alerting availability. | Single instance |

## Target topology

```mermaid
flowchart LR
  C[Clients] --> LB[L7 load balancer / 2× nginx]
  A[Agents] --> L4[L4 load balancer]
  LB --> API1[api] & API2[api]
  L4 --> GW1[nodegw] & GW2[nodegw]
  API1 & API2 & GW1 & GW2 & W1[worker] & W2[worker] --> PGB[(PostgreSQL primary)]
  PGB -. sync replication .-> PGS[(standby)]
  PGB -. WAL archive .-> OBJ[(object storage)]
  API1 & API2 & GW1 & GW2 --> VK[(Valkey + Sentinel)]
```

## Failure modes

| Failure | Effect | Recovery |
|---|---|---|
| One api, worker or nodegw replica | Other replicas carry on. In-flight jobs of a dead worker are re-run after the lease expires (handlers are idempotent). Agents of a dead gateway reconnect to another one. | Automatic |
| PostgreSQL primary | Writes stop: the API returns 503 and jobs pause. | Promote the standby (managed: automatic). Services reconnect: the pool retries. |
| Valkey | Sign-in, registration and other rate-limited endpoints return 503 (fail closed); the rest works. | Sentinel failover or restart; there is no state to restore. |
| The whole host or region | Everything stops. | Restore from the off-site backup ([disaster-recovery.md](../operations/disaster-recovery.md)), then reconcile every node. |
| A node or its Agent | Its peers are not served; revocations wait until it reconnects (threat model A7). | Disable the node; customers reconnect to another node. |

## Prerequisites before running HA

- PostgreSQL with PITR (pgBackRest or WAL-G), with failover tested.
- The issuing CA key distributed to every gateway replica from a secret
  store.
- A load balancer that preserves client addresses: Agent enrolment is rate
  limited per address.
- `DATABASE_MAX_CONNS × replicas` within PostgreSQL's `max_connections`,
  or a pooler (PgBouncer in transaction mode is **not** compatible: the
  queue and periodic tasks use session-level advisory locks).
- Load tests at the target scale. The Phase 7 load test ran on one shared
  host ([load-testing.md](../testing/load-testing.md)).
