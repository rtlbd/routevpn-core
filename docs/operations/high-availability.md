# High Availability (compose overlay)

**Status:** implemented and drilled on **one Docker host** in Phase 8
(results [below](#drill-results)). Design and failure modes:
[high-availability.md](../architecture/high-availability.md). Decision:
[ADR-0027](../architecture/architecture-decisions/0027-ha-compose-topology.md).
On one host this shows and tests the failover mechanics. It does **not**
survive the loss of that host: for that, see
[disaster-recovery.md](disaster-recovery.md).

## Topology

`compose.ha.yaml` is an overlay on `compose.yaml`:

| Service | Instances | Role | Failover |
|---|---|---|---|
| `postgres`, `postgres-standby` | 2 | One primary and one streaming standby. Either can be either. | Manual: `scripts/ha-failover.sh` |
| `valkey`, `valkey-replica` | 2 | Primary and replica | Automatic: 3 Sentinels, quorum 2 |
| `valkey-sentinel-1..3` | 3 | Monitor Valkey and elect a new primary | — |
| `api` | 2 (`HA_API_REPLICAS`) | Behind `nginx` (HTTP) | Automatic |
| `worker` | 2 (`HA_WORKER_REPLICAS`) | Jobs claimed with `SKIP LOCKED` and leases | Automatic |
| `nodegw` | 2 (`HA_NODEGW_REPLICAS`) | Behind `nodegw-lb` (TCP, PROXY protocol) | Automatic: Agents reconnect |
| `nodegw-lb` | 1 | nginx stream balancer, publishes `NODEGW_PORT` | — |

The services reach PostgreSQL with
`postgres://…@postgres:5432,postgres-standby:5432/…?target_session_attrs=read-write&connect_timeout=5`.
They connect only to the node that accepts writes, so they follow a
promotion with no change.

## Setting up

```sh
./scripts/gen-dev-env.sh            # adds the HA secrets to an existing .env
docker compose -f compose.yaml -f compose.ha.yaml up -d --build --wait
export COMPOSE_FILES="-f compose.yaml -f compose.ha.yaml"   # for scripts/*.sh
```

- **New secrets** ([configuration.md](configuration.md)):
  `POSTGRES_REPLICATION_PASSWORD`, `VALKEY_REPLICATION_PASSWORD`,
  `VALKEY_SENTINEL_PASSWORD` and `VALKEY_SENTINEL_ADMIN_PASSWORD`.
- **The standby clones the primary at its first start** (`pg_basebackup` as
  the `routevpn_replicator` role, which the clone creates). It then streams;
  when streaming is not enough, it reads the shared WAL archive.
- **Switching an existing stack to the overlay** changes the `agents`
  network's subnet (`HA_AGENTS_SUBNET`, default `10.247.43.0/27`, with
  `nodegw-lb` at `HA_NODEGW_LB_ADDRESS`, `10.247.43.30`). Run
  `docker compose down` first (without `-v`), then `up` with both files.
- **The replication password** is kept in
  `/var/lib/postgresql/.pgpass-replication` (mode 600) on each node's
  volume, outside the data directory, so it is never copied into base
  backups or the WAL archive. `primary_conninfo` names the file.
- **Restrict the published gateway port** to the nodes' addresses with the
  host firewall, as without the overlay ([deployment.md](deployment.md)).
  `nodegw-lb` limits connections per address (1024) but cannot tell an idle
  attacker from a slow Agent.
- **Production:** add `deployments/compose.production.yaml` and set
  `NODEGW_BIND` (the balancer publishes the gateway port; its default is
  loopback).

## Checking the state

```sh
. scripts/lib/postgres.sh; dc() { docker compose $COMPOSE_FILES "$@"; }
pg_role postgres; pg_role postgres-standby          # primary | standby | down
docker compose $COMPOSE_FILES exec -T postgres-standby sh -c \
  'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT status, now() - last_msg_receipt_time AS lag FROM pg_stat_wal_receiver"'
docker compose $COMPOSE_FILES exec -T valkey-sentinel-1 sh -c \
  'VALKEYCLI_AUTH=$VALKEY_SENTINEL_PASSWORD valkey-cli -p 26379 --user routevpn sentinel get-master-addr-by-name routevpn'
```

Prometheus scrapes every replica (DNS discovery). The usual alerts apply
per replica.

## PostgreSQL failover

Replication is **asynchronous**. Transactions the standby had not received
when the primary failed are lost: in the drills, none were, but that is not
guaranteed. They stay in the old node's data directory until it is rebuilt
(`pre_rebuild_<ts>`, see below).

### The primary failed

`RouteVPNDependencyDown` fires for the database. The API answers
`503 service_unavailable` (with `Retry-After`) to requests that need it.

1. **Check** that the primary really is down, and not only unreachable from
   one service: `pg_role` (above), `docker compose ps`, and its logs.
2. **Promote the standby:**

   ```sh
   scripts/ha-failover.sh          # asks for the node's name; --yes skips that
   ```

   The script:
   - finds the running standby and shows how far it has replayed;
   - refuses a standby that an earlier failover fenced and that was never
     rebuilt: its data stopped there (`--force` overrides, only if it
     really holds the newest data);
   - **fences** the other node: it stops it and writes `standby.signal`
     (and the mark `routevpn.fenced`) into its data directory, so even
     `docker compose up` brings it back read-only, and a later failover
     will not promote it;
   - promotes the standby and waits until it accepts writes (3.2–3.6 s in
     the drills).

   The services reconnect by themselves.
3. **Rebuild the old primary as the new standby**, as soon as its container
   can run:

   ```sh
   scripts/ha-rebuild-standby.sh postgres     # or postgres-standby: the old primary
   ```

   Do this before anything else. A fenced node whose WAL went past the
   promotion point cannot follow the new primary and stops at start. Until
   it is rebuilt, `docker compose up` and `migrate` (which wait for
   `postgres` to be healthy) can block on it.
4. Take a **full base backup** on the new primary
   (`scripts/pitr-backup.sh full`). Its WAL summaries start at the
   promotion, so an incremental backup may need a new full one first.

### Planned switchover

The same script with both nodes running: it stops the primary cleanly,
which sends the standby all of its WAL, and then promotes the standby.
Nothing is lost. In the drill, writes failed for 1.5 s. Then rebuild the old
primary (step 3).

### A node lost its data

A node whose data directory is empty **refuses to start** while its peer
runs (`HA_BOOTSTRAP=initdb` on `postgres`). It logs:
`refusing to create a new, empty primary`. This keeps a lost volume from
coming back as a second, empty primary. Rebuild it:
`scripts/ha-rebuild-standby.sh <service>`. `postgres-standby`
(`HA_BOOTSTRAP=clone`) clones itself from the primary when it starts empty.

### What the scripts refuse

- `ha-failover.sh`: no running standby, two standbys, or a standby fenced
  earlier and not rebuilt (without `--force`).
- `ha-rebuild-standby.sh`: the target is the primary, or no primary or two
  primaries are running.
- The backup scripts (`POSTGRES_SERVICE` not set): no primary, or two.

## Valkey failover

Automatic. Every Sentinel monitors the primary. After
`VALKEY_SENTINEL_DOWN_AFTER_MS` (default 5000 ms) without an answer, and
with 2 of 3 Sentinels agreeing, they promote the replica. The API and the
gateway follow through the Sentinels (`VALKEY_SENTINEL_MASTER`). A data node
that restarts asks the Sentinels for the current primary and replicates
from it.

The application's Valkey user has no Pub/Sub channels: a message forged on
Sentinel's `__sentinel__:hello` channel could otherwise make the Sentinels
follow another "primary".

Valkey keeps no data on disk. A primary that restarts **before** the
Sentinels notice comes back empty, and its replica re-syncs that empty
state. Rate-limit counters reset; nothing else is lost (Valkey holds no
business state).

## Replicas of the application

- **api.** Nginx re-resolves `api` every 5 s and retries a request on the
  other replica when the connection fails or takes more than 2 s. POST,
  PATCH and LOCK are never resent once sent. Use `HTTP_DRAIN_DELAY` for
  rolling restarts.
- **worker.** Running jobs of a dead worker go back to `pending` when their
  lease expires (the job's `timeout_seconds`), and another worker re-runs
  them. Delivery is at least once: an e-mail can be sent twice.
- **nodegw.** An Agent whose gateway dies reconnects through `nodegw-lb` to
  another replica. The stream marker (`vpn_node_status.stream_gateway`)
  moves with it (ADR-0019). The gateways require a PROXY header from
  `nodegw-lb`'s fixed address and refuse one from anywhere else, so the
  logged Agent address cannot be spoofed. Revision sync (ADR-0048) moves
  with the stream too: every gateway write for a sync node is guarded by
  the marker, and the next replica resumes from the Agent's cursor. Keep
  `NODE_SYNC_ENABLED` the same on every replica (the overlay passes one
  value to all); upgrade every `nodegw` replica and worker before you
  enable it, and only then roll out Agents with `peersync.v1`. Disabling
  it is safe at any time
  ([deployment.md](deployment.md#revision-sync-rollout)).

## Backups and point-in-time recovery

- **Backups.** `scripts/backup.sh`, `pitr-backup.sh` and `pitr-prune.sh`
  use the current primary (or `POSTGRES_SERVICE`). Both nodes write WAL and
  base backups to the same `pgarchive` volume. A base backup taken from the
  standby (`POSTGRES_SERVICE=postgres-standby`) is recorded in `backup_runs`
  on the primary.
- **Point-in-time restore.** `scripts/pitr-restore.sh` restores into the
  primary.
  - It refuses a target node while another node is the primary.
  - It fences the other node before replacing the data.
  - Once recovery ends, it rebuilds that node as the new standby. The node
    held the abandoned timeline.
  - Details: [backup-restore.md](backup-restore.md#point-in-time-recovery).

## Drill results

**Setup:**
- 2026-11-28, one Docker host, the `rv-ha` stack (`compose.yaml` +
  `compose.ha.yaml`).
- Load:
  - a probe through nginx sending reads (`GET /api/v1/profile`) and writes
    (`PATCH /api/v1/profile`, each audited);
  - for the gateway drill, the load harness's Agents through `nodegw-lb`.
- "Lost" counts acknowledged writes minus their audit rows on the final
  primary.

| Drill | Result |
|---|---|
| Kill one API replica (8 + 8 req/s) | 640/640 requests succeeded |
| Kill a worker holding 4 running jobs (SMTP paused) | The other worker re-ran them after their lease expired: all done 94 s after the kill, 6/6 e-mails delivered |
| Kill the gateway holding 3 of 6 Agent streams | All 3 reopened on the other gateway within 0.4 s; no Agent errors |
| Kill the Valkey primary (4 + 4 req/s) | Sentinel switched to the replica 6.4–7.0 s after the kill; 480/480 requests succeeded; the old primary rejoined as a replica |
| Kill the PostgreSQL primary, promote after 8 s | Promotion 3.2 s; writes failed for 10.5 s, mostly while waiting for the operator (`503`); 0 of 258 acknowledged writes lost |
| Planned switchover | Promotion 3.4–3.6 s; writes failed for 1.5 s; 0 of 174 lost |
| Rebuild a standby (57 MB cluster) | 3–4 s |
| Point-in-time restore (`--latest`) | 35 s in total; all 60 writes made after the base backup kept; the other node rebuilt and streaming; audit chain verified |
| Delete a node's data volume while the other is primary | The node refused to start; the application kept working (40/40 requests); rebuilt in 4 s |
| Before the old primary is rebuilt, `ha-failover.sh` again | Refused: the node was fenced and never rebuilt (exit 1); roles unchanged |
| e2e suite (13 tests) on the HA topology | Passed (Agents through `nodegw-lb` with the PROXY protocol) |

Every drill was repeated after the review fixes, on an HA stack created
from empty volumes, with the same results (Valkey 7.0 s, switchover 3.6 s,
worker re-run 92 s).

**Fixed during the drills:**
- **Nginx did not retry a timed-out connection** to a dead replica. Fix:
  `proxy_next_upstream error timeout`, and a 2 s connect timeout.
- **The API answered 500 while the database was unreachable.** It now
  answers 503.
- **A promotion waited up to 15 s for the idle WAL summarizer.**
  `ha-failover.sh` now wakes it.
- **The load harness's Agents never reopened their stream.** They now do,
  like a real Agent.
- **`pitr-restore.sh` started the stack before rebuilding the fenced node.**
  It now rebuilds first.

## Not covered

- **Separate hosts.** All nodes ran on one Docker host. Across hosts,
  fencing cannot rely on `docker compose stop`; it needs STONITH or a cloud
  API.
- **Automatic database failover** (Patroni or similar). Promotion is manual.
- **A network partition** between the nodes. Not tested: a partitioned
  primary keeps accepting writes from the services that still reach it.
- **Synchronous replication.** Not offered: with one standby, it would stop
  writes whenever the standby is down.
- **TLS between the nodes and the services in the HA overlay.**
  `DATABASE_SSLMODE` applies to both hosts, but each node then needs a
  certificate with its own name.
- **A second `nginx` or `nodegw-lb`.** Each is still one instance. Run two
  behind DNS or a cloud load balancer.
