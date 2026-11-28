# ADR-0027: An HA topology for compose: a manually promoted standby, Sentinel and replicated services

- **Status:** Accepted
- **Date:** 2026-11-28

## Context

Phase 7 designed high availability ([high-availability.md](../high-availability.md))
but ran everything as one instance. Phase 8 had to deploy and test it:

- a standby database the services follow after a promotion;
- Valkey failover;
- two replicas of the API, the worker and the node gateway behind the edge;
- failover tests.

Automatic database failover (Patroni or similar) needs a consensus store
(etcd or Consul) and fencing. Getting fencing wrong produces two primaries.
The agreed scope was a standby plus a manual, scripted promotion.

## Decision

A compose overlay, `compose.ha.yaml`, on top of `compose.yaml`:

1. **PostgreSQL: a streaming standby, promoted by an operator.**
   - `postgres-standby` clones the primary with `pg_basebackup -R` as a
     dedicated replication role (`POSTGRES_REPLICATION_USER`, REPLICATION,
     not a superuser). When streaming is not enough it falls back to the
     shared WAL archive.
   - The services use a **multi-host `DATABASE_URL` with
     `target_session_attrs=read-write`**, so they connect only to the node
     that accepts writes and follow a promotion by themselves.
   - Both nodes run the same command; `standby.signal` decides the role, so
     they can swap roles.
   - `scripts/ha-failover.sh` **fences** the old primary: it stops it and
     writes `standby.signal`, so even `docker compose up` brings it back
     read-only, and a fence mark, so that a later failover refuses to
     promote it before it is rebuilt. Then it promotes the standby.
   - `scripts/ha-rebuild-standby.sh` turns any non-primary node into the
     standby of the current primary.
   - An **empty data directory next to a running peer is refused** at start,
     so a lost volume never comes back as a fresh, empty primary.
2. **Valkey: a replica and three Sentinels**, quorum 2, with automatic
   failover. Each data node asks the Sentinels for the current primary at
   every start. Credentials are separate:
   - the application uses its own Valkey user (dangerous commands denied,
     plus `ROLE`);
   - replication uses `replicator`;
   - the Sentinels use `routevpn-sentinel`;
   - the application's Sentinel user may only look up the primary and
     watch failover events. It cannot run `SENTINEL FAILOVER`, `SET` or
     `RESET`.

   The API and the gateway connect through the Sentinels
   (`VALKEY_SENTINEL_MASTER`).
3. **Two replicas of api, worker and nodegw** (`deploy.replicas`).
   - Nginx re-resolves the API through Docker's DNS (`resolve`). It retries
     a failed or timed-out connection on another replica, but never resends
     a POST, PATCH or LOCK.
   - `nodegw-lb` is an nginx stream (layer 4) balancer. TLS stays end to end
     between the Agent and the gateway. It sends a **PROXY protocol**
     header, which the gateways require from the balancer's fixed address
     (`NODEGW_PROXY_PROTOCOL_FROM`) and refuse from everyone else, so the
     Agent's address cannot be spoofed.
   - Prometheus discovers every replica through DNS.

## Consequences

- **Measured on one Docker host** (Phase 8 report):
  - **PostgreSQL:**
    - promotion in 3.2–3.6 s, with no acknowledged write lost in a crash
      or a switchover;
    - writes fail for about 1.5 s in a switchover, and in a crash until the
      operator runs the script;
    - the API answers `503 service_unavailable` with `Retry-After` meanwhile.
  - **Valkey:** failover in 6.4–7.0 s, with no failed request.
  - **API replica loss:** no failed request.
  - **Gateway replica loss:** its Agent streams reopened on the other one
    within 0.4 s.
  - **Worker loss:** a dead worker's running jobs are re-run after their
    lease.
- **Replication is asynchronous.** Transactions the standby had not
  received when the primary crashed are lost. They stay in the old node's
  data directory (`pre_rebuild_<ts>`) until its next rebuild. Synchronous
  replication would stop writes whenever the only standby is down.
- **Promotion is manual.** A crashed primary means no writes until someone
  runs `scripts/ha-failover.sh`. `RouteVPNDependencyDown` (the services'
  readiness reports the database as failing for 2 minutes) is the page.
- **One host is still a single point of failure.** The overlay shows and
  tests the mechanics. Running the nodes on separate hosts needs a network
  between them and fencing that does not rely on a shared Docker daemon,
  for example STONITH or a cloud API.
- **Valkey has no persistence**, as before. A data node that restarts before
  the Sentinels fail over comes back empty, and its replica re-syncs that
  empty state. This is acceptable only because Valkey holds rate-limit
  counters and coordination, nothing that must survive
  ([high-availability.md](../high-availability.md)).
- **The fenced or rebuilt node can stop the whole stack from starting.**
  - A fenced old primary whose WAL went past the promotion point cannot
    follow the new timeline and stops at start.
  - Compose's `depends_on: postgres` then blocks `docker compose up` and
    `migrate`.
  - The runbook therefore rebuilds the node right after a failover, and
    `pitr-restore.sh` does so before starting the stack.

## Alternatives considered

- **Patroni with etcd** (automatic failover). Rejected for this phase: three
  more stateful services, and the fencing is only meaningful across hosts.
  It is the next step for a multi-host deployment.
- **A managed PostgreSQL** (automatic failover by the provider). It remains
  the recommended production option. It needs no change: the services
  already accept a multi-host URL or a single endpoint.
- **pgpool or PgBouncer in front of the nodes.** Rejected: the queue and the
  periodic tasks use session-level advisory locks, which transaction pooling
  breaks (high-availability.md). pgpool adds another component to make
  highly available.
- **Valkey Cluster.** Rejected: sharding is not needed, and Sentinel keeps a
  single keyspace.
- **A layer-7 (gRPC) balancer for the gateways.** Rejected: it would end
  the Agents' mTLS at the balancer, which would then have to hold the
  issuing CA's trust and pass the client identity on.
