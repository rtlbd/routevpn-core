# Monitoring Runbook

Metric and log definitions: [modules/monitoring.md](../modules/monitoring.md).

## Endpoints

| What | Where |
|---|---|
| API liveness (public) | `https://<host>/healthz` |
| API readiness / metrics | `http://api:9091/readyz`, `/metrics` (internal network only) |
| Worker readiness / metrics | `http://worker:9091/readyz`, `/metrics` |
| Node gateway readiness / metrics | `http://nodegw:9091/readyz`, `/metrics` (Prometheus job `routevpn-nodegw`) |
| Node gateway gRPC (Agents only) | `NODEGW_BIND:NODEGW_PORT`, default `9443`; TLS 1.3 with mutual TLS, not behind the HTTP Nginx. With the HA overlay it is published by `nodegw-lb`, a TCP balancer ([configuration.md](configuration.md#nginx)). |
| Prometheus | `docker compose --profile observability up -d` → `127.0.0.1:9090` |
| Grafana | `127.0.0.1:3000`, Prometheus datasource pre-provisioned |

### Replicas (Phase 8)

Prometheus finds its targets through Docker's DNS (`dns_sd_configs`, A
records of `api`, `worker` and `nodegw` on port 9091, refreshed every 15 s),
so every replica is scraped; the HA overlay runs two of each
([high-availability.md](high-availability.md)). The `instance` label is the
replica's address (`<container IP>:9091`), which changes when a container is
recreated. The `component` label (`api`, `worker`, `nodegw`) is fixed per
job. To compare a service over time, aggregate by `component` or `job`, not
by `instance`. `RouteVPNTargetDown` fires per replica whose scrape fails.
Docker's DNS lists running containers only, so a stopped container leaves
the target list instead of reporting `up` 0. One stopped replica out of two
therefore raises no alert (check `docker compose ps`); a service with every
replica stopped has no target at all, which `RouteVPNTargetsMissing` reports
(verified on the HA stack: with both API replicas stopped, `up` for
`routevpn-api` disappeared and the alert expression fired).

## Alerts and first response

| Alert | Likely causes | First steps |
|---|---|---|
| `RouteVPNTargetDown` | container down or crash-looping, ops port unreachable | `docker compose ps`, `docker compose logs --tail=200 <svc>`. For `routevpn-nodegw`: a gateway that refuses to start logs `process failed` with the reason ([configuration.md](configuration.md#startup-checks)); while it is down every node will turn unhealthy. |
| `RouteVPNTargetsMissing` (critical) | No scrape target at all for `routevpn-api`, `routevpn-worker` or `routevpn-nodegw` for 2 minutes: every replica of that service is stopped or was never started (targets come from Docker's DNS, which lists running containers only) | `docker compose ps -a`; the service's logs; `docker compose up -d <service>` |
| `RouteVPNDependencyDown` | DB or Valkey down, schema behind (`dependency="schema"`) | check the dependency container. For schema: run `migrate up`. |
| `RouteVPNHighServerErrorRate` | dependency errors, bugs; also deliberate 503s (`no_server_available`, `payment_provider_unavailable`), which count as 5xx in the metrics | filter logs `level=ERROR`, group by `route`. Use `request_id` to trace. Deliberate 503s are logged as warnings (`msg="service unavailable"` with the `code`): if those dominate, the fleet has no free capacity, or clients offer online payment that is not configured. |
| `RouteVPNDeadJobsIncreasing` | handler bug, permanent upstream failure | `SELECT kind, last_error … WHERE status='dead'` ([schema-reference.md](../database/schema-reference.md#useful-operator-queries)) |
| `RouteVPNJobBacklog` | too few workers, slow handlers, stuck dependency | `routevpn_jobs_in_flight` vs. `WORKER_CONCURRENCY`. Scale workers. For `queue="provisioning"`: check that some worker has `provisioning` in `WORKER_QUEUES`. |
| `RouteVPNJobLeaseExpiries` | worker OOM-killed or crashed, timeouts too short | `docker compose logs worker`, container restarts, memory limits |
| `RouteVPNDBPoolSaturated` | slow queries, pool too small | `pg_stat_activity` (filter `application_name`), raise `DATABASE_MAX_CONNS` carefully |
| `RouteVPNRefreshTokenReuse` | stolen refresh tokens, or a client refreshing concurrently | audit log `action=auth.refresh_token_reused` (metadata `user_id`); look for one client version or one user |
| `RouteVPNLoginRateLimited` | credential stuffing, a misbehaving client | audit `auth.login_failed` grouped by `client_ip`; edge blocks if one source |
| `RouteVPNRateLimiterErrors` | Valkey down or unreachable from the API or the node gateway | Valkey container and `routevpn_dependency_up{dependency="valkey"}`; the `rule` label says which limit (`nodegw.register.ip` is node enrolment). Sign-ins return 503 and enrolments `Unavailable` until it recovers (fail closed by design). Heartbeats and renewals are not rate limited. |
| `RouteVPNPeriodicTaskFailing` | DB errors in `auth_cleanup`, `node_health_sweep`, `node_heartbeat_prune` or another worker task | worker logs `msg="periodic task failed"`. A failing `node_health_sweep` means silent nodes are **not** being marked unhealthy and `routevpn_nodes` is stale. |
| `RouteVPNNodeUnhealthy` | An enabled node is `unhealthy` for 2 minutes: no heartbeat for 45 s (`heartbeat_missed`: node or Agent down, network or firewall between node and Core, node certificate revoked or expired, gateway down), or the Agent reported its VPN engine `degraded`/`down` (`engine_degraded`, `engine_down`) | `GET /api/v1/admin/nodes?health=unhealthy` shows `health_reason`, `last_heartbeat_at` and the latest heartbeat. All nodes at once: check the `nodegw` target and the gateway port/firewall first. One node: the Agent's logs on that node, then gateway logs for its `node_id` (`msg="agent call"`, `msg="node certificate rejected"`). Recovery is automatic after 3 good heartbeats and enqueues a reconcile. Take a node out of rotation with `/disable`, `/maintenance` or `/drain` meanwhile. |
| `RouteVPNNodeNeverReported` | An enabled node has been `unknown` for 5 minutes: it enrolled (or re-enrolled) but never sent a heartbeat, so the health sweep cannot mark it unhealthy | The Agent on that node: did it store the new certificate and start heartbeating? Gateway logs for its `node_id`. Disable the node until it reports. |
| `RouteVPNNodeGatewayCertificateExpiring` | A certificate the gateway uses expires in under 14 days (for 1 h); the `certificate` label says which: `server` (gateway TLS certificate), `issuing_ca`, `trust_anchor` (root CA) | `server`: issue a new one and overwrite the files in place ([deployment.md](deployment.md#rotating-the-gateway-tls-certificate)); it is reloaded within 30 s. `issuing_ca`: rotate it per [pki.md](pki.md) and restart `nodegw`; until then node certificates are issued with ever shorter lifetimes (capped at the CA's expiry), and with less than 1 h left enrolment and renewal fail with `Unavailable`. `trust_anchor`: plan the root CA renewal ([pki.md](pki.md)); every Agent's trust bundle changes. |
| `RouteVPNNodeAuthenticationFailures` | More than 5 rejected node certificates in 15 minutes: a node still dialing with a revoked certificate (revoked by an admin, superseded by a renewal or re-enrolment), a certificate unknown to this database (decommissioned node, database restored from an older backup), or an identity mismatch | Gateway logs `msg="node certificate rejected"` grouped by `reason` (`revoked`, `unknown_certificate`, `expired`, `identity_mismatch`, `no_node_identity`), `serial` and `remote`. Legitimate node: issue an enrolment token and re-enrol it. Unknown source: block it at the firewall. **`identity_mismatch` is a security incident** (a certificate signed outside the Core; audit `nodes.identity_mismatch`): follow the issuing CA compromise response in [certificate-management.md](../security/certificate-management.md#compromise-response). |
| `RouteVPNNodeEnrolmentRejected` | More than 3 rejected enrolments in 15 minutes: an enrolment token reused (an Agent retrying after it already enrolled, or a leaked token), expired (tokens live 1 h), revoked, malformed or guessed | Gateway logs `msg="node enrolment rejected"` (`reason`: `unknown`, `used`, `revoked`, `expired`) and `msg="agent call"` with `method="RegisterNode"` and `remote`; audit `nodes.enrolment_rejected` for known tokens. Issue a fresh token for a legitimate node. Attempts beyond 10 per minute per address are refused by the rate limiter (`ResourceExhausted`) and are counted in `routevpn_ratelimit_decisions_total{rule="nodegw.register.ip",result="limited"}`, not in this alert. |
| `RouteVPNPeerProvisioningFailures` | More than 3 peers failed to provision in 15 minutes: Agents reject `EnsurePeer` (`INVALID_ARGUMENT`), or a node stayed unreachable until the attempts ran out | `GET /api/v1/admin/peers/{id}` shows `last_error` and the events; `SELECT node_id, last_error, count(*) FROM vpn_peers WHERE status = 'failed' AND updated_at > now() - interval '1 hour' GROUP BY 1, 2`. One node: its Agent's logs. |
| `RouteVPNAgentCommandsRejected` | An Agent answered `INVALID_ARGUMENT`: a Core/Agent contract mismatch (versions), or the 3x-ui adapter refusing input | Worker logs for the job, the Agent's logs for the `command_id`; compare the Agent version with the protocol docs. |
| `RouteVPNAgentCommandTimeouts` | Commands get no result within 20 s: the gateway cannot deliver (stream dropped, send queue full: `msg="agent stream send queue full"`), or the Agent or 3x-ui is stalled | Gateway logs for the node, `routevpn_nodegw_streams`, the Agent's logs. Jobs retry on their own. |
| `RouteVPNNoAgentStreams` | No gateway holds any Agent stream while nodes are enabled: gateway restart loop, firewall, or every Agent down | `nodegw` target and logs (`agent stream opened`); one Agent's logs. Nothing can be provisioned or revoked meanwhile; revocations wait and complete when the Agents reconnect. |
| `RouteVPNEngineOutOfSync` | A Core-managed VPN engine (ADR-0035) has been `key_mismatch`, `pending` or `failed` for 15 minutes: its Agent refuses `EnsureEngine` or `ExportEngineKey`, the node is offline, or (`key_mismatch`) a reinstalled node runs another key and no settings exist to push. It gets no new peers meanwhile. | Engine states and `last_error`: `SELECT n.name, m.engine_id, m.sync_attempts, m.last_error FROM vpn_managed_engines m JOIN vpn_nodes n ON n.id = m.node_id WHERE m.last_error IS NOT NULL`; `routevpn_vpn_engine_syncs_total{outcome="failed"}` by `action`; worker logs `msg="engine sync failed"`; the Agent's logs. `key_mismatch`: save the settings (the key is pushed with them). The scan retries with backoff up to 15 minutes. ([engine-settings.md](../modules/engine-settings.md)) |
| `RouteVPNPaymentsHeldForReview` | A provider reported an amount or currency that differs from the invoice, a second payment for a settled invoice, or a refused fulfilment (another current plan, inactive account) | `GET /api/v1/admin/payments?status=review`; read `review_reason`. Approve with the received amount (`…/approve`), or return the money (`…/refund` with the full received amount). |
| `RouteVPNWebhookInvalidSignatures` | Forged requests, or the provider's signing secret was rotated without updating the Core | Compare the provider dashboard's secret with the `_FILE` secret. If unchanged, treat it as probing: the edge rate limit applies, and nothing is stored. |
| `RouteVPNWebhookErrors` | Database trouble, or an adapter returning invalid events | API logs for `payments` with the request ID; `payment_events` keeps verified events only. The provider retries delivery. |
| `RouteVPNNotificationDeliveryFailing` | SMTP down, credentials rejected, recipients bouncing | Worker logs (`notifications.send`); `SELECT template, last_error FROM notifications WHERE status = 'failed' ORDER BY created_at DESC LIMIT 20`. Delivery failures never undo the business change. |
| `RouteVPNCardGuessing` | Someone is trying random card numbers, or a printed batch has a typo | Activation is limited to 10 per hour per address, redemption to 10 per account and 30 per address, and all failures together to a fleet-wide budget (next row). Look for the source IPs in the edge logs. If a whole batch fails, check the printout's numbers against the batch hints in the Card Manager, and suspend the batch if it leaked. |
| `RouteVPNCardGlobalLimitReached` (warning) | The fleet-wide budget of failed card attempts is used up (250 failures in 15 minutes refuse activation, 1000 refuse redemption, `endpoint` label): guessing from many addresses. **Every** card activation is answered `429` until the 15-minute window ends, so new customers cannot activate cards; signed-in renewal continues unless `endpoint="redeem"` fires too. | `routevpn_cards_failed_attempts_total` by endpoint and `routevpn_cards_rejected_total` show the guessing; the edge logs show the sources of `POST /api/v1/cards/activate` with `422`. Block the sources at the edge (Nginx, firewall, upstream provider); the budget then recovers within 15 minutes. A printed batch with wrong numbers looks the same: check it as for `RouteVPNCardGuessing`. Do not flush Valkey to lift the refusal while the guessing continues. |
| `RouteVPNUsageSamplesRejected` | An Agent reports peers that are not on its node, or invalid counters: an Agent bug, or a misbehaving node | Gateway logs for the node; compare the Agent's version. Samples are dropped, and accounting for valid peers continues. |
| `RouteVPNWALArchiveFailing` (critical) | For 10 minutes the last WAL archive failure is newer than the last success: the `pgarchive` volume is full, a permission problem, or `archive-wal.sh` found an archive file with the same name and different content (it never overwrites one). WAL accumulates in `pg_wal` and point-in-time recovery stops at the last archived file. | On the primary: `SELECT * FROM pg_stat_archiver`; the primary's logs (`docker compose logs postgres`, or `postgres-standby` after a failover; lines from `archive-wal:`); free space of the archive volume. Fix the cause; PostgreSQL retries the same file by itself ([backup-restore.md](backup-restore.md#point-in-time-recovery)). |
| `RouteVPNWALArchiveStale` (warning) | Archiving is on, but no WAL file was archived for over 30 minutes (for 10 minutes). With `POSTGRES_ARCHIVE_TIMEOUT` (default 300 s) and constant background writes a file is archived every few minutes, so archiving has stalled and the recovery point is getting older. Also fires when the worker stops refreshing the metrics. | `pg_stat_archiver` (`last_archived_time`, `failed_count`) and the PostgreSQL logs; `routevpn_periodic_runs_total{task="backup_status"}` and `RouteVPNPeriodicTaskFailing` for the worker side. |
| `RouteVPNBackupStale` (warning) | Archiving is on, but the newest full or incremental base backup finished more than 26 hours ago (for 1 hour). Logical dumps (`scripts/backup.sh`) do not count. A deployment that never recorded a base backup fires too. | `SELECT kind, label, finished_at FROM backup_runs ORDER BY finished_at DESC LIMIT 5`; the schedule and output of `scripts/pitr-backup.sh` (it records a run only after `pg_verifybackup` passed). Take one now: `scripts/pitr-backup.sh full`. Recovery replays WAL from the newest base backup, so recovery takes longer the older it is. |
| `RouteVPNOffsiteWALStale` (warning) | Archiving is on, but no `scripts/offsite-copy.sh wal` run succeeded for over 30 minutes (for 10 minutes). The RPO for the loss of the host is growing. | `systemctl status routevpn-offsite-wal.service` and `journalctl -u routevpn-offsite-wal`: credentials, bucket, network, `BACKUP_AGE_RECIPIENT`. `SELECT label, finished_at FROM backup_runs WHERE kind = 'offsite_wal' ORDER BY finished_at DESC LIMIT 3`. Run it by hand: `scripts/offsite-copy.sh wal` ([backup-restore.md](backup-restore.md#off-host-copies)). |
| `RouteVPNOffsiteBackupStale` (warning) | Archiving is on, but no `scripts/offsite-copy.sh all` run succeeded for over 26 hours (for 1 hour). Also fires on a deployment that never set up off-host copies. | `journalctl -u routevpn-offsite`; the same checks as above. A base backup removed by the prune while it was copied fails the run; the next one copies the rest. |

The recovery alerts (group `routevpn-recovery`) read metrics the worker's
`backup_status` task sets every minute from `pg_stat_archiver` and the
backup catalogue (`backup_runs`, migration 00022)
([modules/monitoring.md](../modules/monitoring.md#metrics)). They use
`max()` across worker replicas.

### Alert rule tests

`configs/prometheus/alerts_test.yml` holds `promtool` unit tests: they feed
synthetic series and state which alerts must fire. They cover the three
recovery alerts, `RouteVPNTargetsMissing` and `RouteVPNAuditChainBroken`. `make prom-check` runs
`promtool check rules` on `alerts.yml` and `promtool test rules` on the
tests (in the Prometheus image); CI runs it in `.github/workflows/docker.yml`.
Change a threshold together with its test.

Dead `payments.process` jobs whose error says *invalid amount or currency*
mean the provider adapter returned unusable data. Nothing was recorded, and
the event is still unprocessed (`payment_events.processed_at IS NULL`).
Fix the adapter, then re-run the job.

## Useful log queries (jq)

```bash
docker compose logs --no-log-prefix api | jq -c 'select(.level=="ERROR")'
docker compose logs --no-log-prefix api worker | jq -c 'select(.request_id=="<id>" or .correlation_id=="<id>")'
docker compose logs --no-log-prefix api | jq -r 'select(.msg=="http request") | [.status,.route,.duration_ms] | @tsv'
# node gateway: every non-OK Agent call, and rejected certificates
docker compose logs --no-log-prefix nodegw | jq -c 'select(.msg=="agent call" and .code!="OK")'
docker compose logs --no-log-prefix nodegw | jq -r 'select(.msg=="node certificate rejected") | [.reason,.serial,.remote] | @tsv'
# health transitions (heartbeat-driven ones in nodegw, missed heartbeats in the worker)
docker compose logs --no-log-prefix nodegw worker | jq -c 'select(.msg=="node health changed")'
```

Successful heartbeats are logged at `DEBUG` (one per node every 15 s); set
`LOG_LEVEL=debug` on `nodegw` to see them. TLS handshake failures (wrong CA,
TLS 1.2, a client certificate that does not chain to the root) happen before
any gRPC call: they produce no `agent call` line and are not counted in
`routevpn_nodegw_requests_total`, so diagnose them from the Agent side
([troubleshooting.md](troubleshooting.md#node-gateway-and-agents)).

## Dashboards

Four dashboards are provisioned read-only into Grafana's **RouteVPN**
folder (compose profile `observability`; JSON in
`configs/grafana/dashboards/`; edit the files, not the UI):

| Dashboard | Panels |
|---|---|
| **RouteVPN — Overview** | targets up, failing dependencies, 5xx ratio, audit chain, DB pool use, open sessions; request rate by status; p50/p95/p99 latency; p95 by route; in-flight requests; pool connections and acquire wait |
| **RouteVPN — Jobs and tasks** | ready and running jobs; oldest ready age; jobs by result; dead and failed by kind; attempt p95 by kind; in flight; periodic runs by result; rows pruned by retention |
| **RouteVPN — VPN fleet** | nodes by health and state; Agent streams; gateway requests; gateway certificate expiry; peer transitions; Agent commands by outcome; stream messages; sessions; accounted traffic; usage samples ignored and limits reached |
| **RouteVPN — Business and security** | auth operations by result; rate-limiter decisions; payment outcomes; webhooks; scratch cards; subscription and device events; notification deliveries; audit records verified and last verification |

`TestDashboardQueries` (e2e) runs every panel query (49) against the
stack's Prometheus. Each must parse, and the queries on metrics that are
always present must return data. It also checks that Grafana provisioned
every dashboard.
