# High Availability Design

- **Status:**
  - Designed in Phase 7.
  - **Implemented as a compose overlay and drilled on one host in Phase 8**:
    [high-availability.md](../operations/high-availability.md) (runbook and
    results) and
    [ADR-0027](architecture-decisions/0027-ha-compose-topology.md).
  - Not yet run across several hosts.
  - The default deployment is still a single instance of everything
    ([deployment-architecture.md](deployment-architecture.md)).
- **Targets:**
  - RPO ≤ 5 min and RTO ≤ 1 h for a lost host. The WAL archive gives the
    RPO; for a lost host it is about 10 minutes with the off-host WAL copy
    ([backup-restore.md](../operations/backup-restore.md#off-host-copies)).
  - No single point of failure in the HA topology below.

## What each component needs

| Component | State | Scaling and failover | Evidence |
|---|---|---|---|
| **api** | None (sessions are checked against PostgreSQL on every request; rate limits live in Valkey) | Any number of replicas behind a load balancer; drain with `HTTP_DRAIN_DELAY` | Two replicas behind nginx; one killed under load with no failed request (Phase 8) |
| **worker** | None (jobs in PostgreSQL, claimed with `SKIP LOCKED` and leases; periodic tasks behind advisory locks) | Any number of replicas; a crashed worker's jobs are reclaimed when its lease expires | 8 concurrent claimers tested (queue tests); single-run periodic tasks tested; a worker holding running jobs killed, the other re-ran them after the lease (Phase 8) |
| **nodegw** | One Agent stream per node, recorded in `vpn_node_status.stream_gateway` | Several replicas behind a **layer-4** load balancer (TLS is end to end). A reconnecting Agent may land on any replica; the stream marker moves with it, and commands are claimed only by the gateway holding the stream. Every replica needs the issuing CA key. | Stream takeover across gateways tested (`TestSupersededStreamIsClosed`, mailbox claim tests); two replicas behind an nginx stream balancer with the PROXY protocol, one killed: its Agents reconnected within 0.4 s (Phase 8) |
| **PostgreSQL** | All business state | A managed service, or a primary with a standby, plus WAL archiving for PITR. The compose overlay: an asynchronous streaming standby, promoted by `scripts/ha-failover.sh`; the services use a multi-host URL with `target_session_attrs=read-write` | Logical restore drilled (Phase 7). PITR, crash failover, switchover, standby rebuild and PITR with HA drilled with no acknowledged write lost (Phase 8). Automatic failover not implemented. |
| **Valkey** | Rate-limit counters and coordination only; losing it is safe | Sentinel or a managed service. While it is down, rate-limited endpoints fail closed (`503`). | Fail-closed behaviour tested. Primary, replica and 3 Sentinels: primary killed under load, failover in 6.4–7.0 s with no failed request (Phase 8) |
| **nginx / edge** | None | Two or more instances behind DNS or a cloud load balancer, or replaced by a managed load balancer that passes `X-Forwarded-For` (set `HTTP_TRUSTED_PROXIES`) | Single instance only (also `nodegw-lb`) |
| **Prometheus, Alertmanager, Grafana** | Metrics, alert delivery (silences and the notification log) and dashboards | Not on the request path. Run two Prometheus instances, or remote-write, for alerting availability; Alertmanager would then need a cluster of its own. | Single instance each |

## Target topology

```mermaid
flowchart LR
  C[Clients] --> LB[L7 load balancer / 2× nginx]
  A[Agents] --> L4[L4 load balancer]
  LB --> API1[api] & API2[api]
  L4 --> GW1[nodegw] & GW2[nodegw]
  API1 & API2 & GW1 & GW2 & W1[worker] & W2[worker] --> PGB[(PostgreSQL primary)]
  PGB -. streaming replication .-> PGS[(standby)]
  PGB -. WAL archive .-> OBJ[(object storage)]
  API1 & API2 & GW1 & GW2 --> VK[(Valkey + Sentinel)]
```

## Failure modes

| Failure | Effect | Recovery |
|---|---|---|
| One api, worker or nodegw replica | Other replicas carry on. In-flight jobs of a dead worker are re-run after the lease expires (handlers are idempotent). Agents of a dead gateway reconnect to another one. | Automatic |
| PostgreSQL primary | Writes stop: the API returns 503 (`service_unavailable`, `Retry-After`) and jobs pause. | Promote the standby: `scripts/ha-failover.sh` (managed: automatic). The services reconnect to the new primary by themselves. |
| Valkey | Sign-in, registration and other rate-limited endpoints return 503 (fail closed); the rest works. | Sentinel failover or restart; there is no state to restore. |
| The whole host or region | Everything stops. | Restore from the off-site backup ([disaster-recovery.md](../operations/disaster-recovery.md)), then reconcile every node. |
| A node or its Agent | Its peers are not served; revocations wait until it reconnects (threat model A7). | Disable the node; customers reconnect to another node. |

## Prerequisites before running HA

- PostgreSQL with PITR and failover tested. On compose: the WAL archive
  copied off the host, and the drills of
  [high-availability.md](../operations/high-availability.md) repeated on
  the target hosts.
- The issuing CA key distributed to every gateway replica from a secret
  store.
- A load balancer that preserves client addresses: Agent enrolment is rate
  limited per address.
- `DATABASE_MAX_CONNS × replicas` within PostgreSQL's `max_connections`,
  or a pooler (PgBouncer in transaction mode is **not** compatible: the
  queue and periodic tasks use session-level advisory locks).
- Load tests at the target scale. The Phase 7 load test ran on one shared
  host ([load-testing.md](../testing/load-testing.md)).
