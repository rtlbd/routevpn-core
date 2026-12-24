# Monitoring & Operations (foundation)

- **Status:** **Implemented** (Phase 1).
- **Packages:** `internal/platform/health`, `internal/platform/ops`,
  `internal/platform/logger`, `internal/platform/httpx/middleware`,
  `internal/telemetry`, `internal/platform/queue` (job metrics).
- Operator runbook: [operations/monitoring.md](../operations/monitoring.md).

## Health and readiness

| Endpoint | Listener | Behaviour |
|---|---|---|
| `GET /healthz` | public (API) and ops | 200 `{"status":"ok"}` whenever the process serves HTTP. No dependency checks. |
| `GET /readyz` | public (API) and ops. Blocked at Nginx. | Runs all checks concurrently with `READINESS_CHECK_TIMEOUT`. 200 `ready` or 503 `not_ready` with per-check `ok`/`fail`. 503 `draining` after SIGTERM. |
| `GET /metrics` | ops only | Prometheus text/OpenMetrics |

Readiness checks:

| Process | Check | Meaning |
|---|---|---|
| api, worker, nodegw | `database` | `SELECT 1` succeeds |
| api, worker, nodegw | `schema` | goose version ≥ latest migration embedded in the binary |
| api, nodegw | `valkey` | `PING` returns `PONG` |
| worker | `job_runner` | the runner polled successfully within max(3×poll interval, 30s) |

Panicking or hanging checks count as failures. Failure details are logged
(`readiness check failed`, with `check` and `error`) and never returned.

## Logging

- JSON via `log/slog` to stdout. Base fields: `time`, `level`, `msg`,
  `service`, `version`. When available: `request_id`, `correlation_id`.
- **Redaction:** any attribute whose key contains `password`, `passwd`,
  `secret`, `token`, `authorization`, `cookie`, `private_key`,
  `privatekey`, `api_key`, `apikey`, `credential`, `database_url`, `dsn`,
  `connection_string`, `otp` or `totp` (case-insensitive, `-` treated as
  `_`) is replaced with `[REDACTED]`, including inside groups.
  `config.Secret` values always render as `[REDACTED]`.
- **Node gateway call log** (one line per gRPC call, message `agent call`):
  method, gRPC code, duration, remote address and, once authenticated,
  `node_id`. Request bodies (enrolment tokens, CSRs) are never logged.
  Level: DEBUG for successful heartbeats, INFO for everything else, ERROR for
  `Internal`/`Unknown`. Rejected certificates add a WARN line
  `node certificate rejected` (reason, serial, remote).
- **Access log** (one line per request, message `http request`): method,
  path (**never the query string**), route pattern, status, bytes,
  duration_ms, user_agent (truncated to 256 bytes), client_ip, IDs. Level
  is INFO for <400, WARN for 4xx, ERROR for 5xx.
- Nginx writes its own JSON access log with `$uri` (no query string) and the
  same `request_id`.

## Request and correlation IDs

- Nginx assigns `$request_id` and forwards it as `X-Request-ID`. The API
  accepts an inbound ID only if it matches `^[A-Za-z0-9._:-]{1,128}$`,
  otherwise it generates a UUIDv7.
- `X-Correlation-ID` defaults to the request ID. It is stored on enqueued
  jobs (`jobs.correlation_id`) and restored into the job handler's
  context, so one user action can be traced across API → worker → Agent.
- Both IDs are echoed in response headers. The request ID also appears in
  error bodies.

## Metrics

All metrics carry the `routevpn_` prefix unless noted.

| Metric | Type | Labels | Source |
|---|---|---|---|
| `routevpn_build_info` | gauge (1) | component, version, commit, go_version | all (component `nodegw` for the gateway) |
| `routevpn_dependency_up` | gauge | dependency | api, worker, nodegw (last readiness result) |
| `routevpn_http_requests_total` | counter | server, method, route, code | api |
| `routevpn_http_request_duration_seconds` | histogram | server, method, route | api |
| `routevpn_http_requests_in_flight` | gauge | server | api |
| `routevpn_db_pool_{acquired,idle,total,max,constructing}_connections` | gauge | — | api, worker, nodegw |
| `routevpn_db_pool_acquires_total`, `…_empty_acquires_total`, `…_canceled_acquires_total`, `…_acquire_duration_seconds_total` | counter | — | api, worker, nodegw |
| `routevpn_jobs_processed_total` | counter | kind, result (`succeeded`, `retry`, `dead`, `lease_lost`) | worker |
| `routevpn_jobs_attempt_duration_seconds` | histogram | kind, result | worker |
| `routevpn_jobs_in_flight` | gauge | — | worker |
| `routevpn_jobs_poll_errors_total` | counter | — | worker |
| `routevpn_jobs_lease_expired_total` | counter | result (`requeued`, `dead`) | worker |
| `routevpn_jobs_pruned_total` | counter | — | worker |
| `routevpn_jobs_queue_depth` | gauge | queue, status (`pending`, `running`, `dead`) | worker (refreshed every reaper interval) |
| `routevpn_jobs_oldest_ready_age_seconds` | gauge | queue | worker |
| `routevpn_auth_operations_total` | counter | operation, result ([auth.md](auth.md#metrics)) | api |
| `routevpn_ratelimit_decisions_total` | counter | rule, result (`allowed`, `limited`, `error`) | api, nodegw (rule `nodegw.register.ip`) |
| `routevpn_periodic_runs_total` | counter | task, result (`succeeded`, `skipped`, `failed`) | worker |
| `routevpn_subscription_events_total` | counter | event (`activated`, `extended`, `suspended`, `reactivated`, `cancellation_scheduled`, `cancellation_withdrawn`, `cancelled`, `expired`) | api, worker |
| `routevpn_device_events_total` | counter | event (`registered`, `key_rotated`, `revoked`) | api |
| `routevpn_nodegw_requests_total` | counter | method (`RegisterNode`, `RenewCertificate`, `Heartbeat`), code (gRPC code name, e.g. `OK`, `Unauthenticated`) | nodegw |
| `routevpn_nodegw_request_duration_seconds` | histogram (5 ms – 10 s) | method | nodegw |
| `routevpn_nodegw_certificate_expiry_timestamp_seconds` | gauge (Unix time) | certificate (`server`, `issuing_ca`, `trust_anchor`) | nodegw (`server` updated on every reload) |
| `routevpn_node_events_total` | counter | event (`created`, `enrolled`, `enrolment_rejected`, `certificate_renewed`, `certificate_revoked`, `authentication_failed`, `probe_succeeded`, `probe_failed`, `tunnel_failing`, `auto_enabled`, `fleet_auto_enabled`, `decommissioned`, `idle_clocks_restarted`) | api (`created`, `certificate_revoked`, `decommissioned`), worker (`probe_succeeded`, `probe_failed`, `tunnel_failing`, `auto_enabled`, `fleet_auto_enabled`: a fleet setup's probe also opted the node into the fleet), nodegw (the others; `idle_clocks_restarted` counts heartbeats that restarted the idle clocks of a node's peers, [vpn-provisioning.md](vpn-provisioning.md#idle-sweep-vpn_idle_peer_sweep)) |
| `routevpn_node_health_transitions_total` | counter | health (`healthy`, `unhealthy`), reason (`heartbeat_missed`, `engine_degraded`, `engine_down`, empty when healthy) | nodegw (heartbeat-driven), worker (`heartbeat_missed`) |
| `routevpn_nodes` | gauge | health (`unknown`, `healthy`, `unhealthy`), admin_state (`enabled`, `disabled`, `maintenance`, `draining`) | worker (enrolled nodes that are not decommissioned, refreshed by `node_health_sweep` every 10 s; every combination is published, zeros included) |
| `routevpn_nodes_tunnel_failing` | gauge | — | worker (enabled nodes whose routine connection probe failed twice in a row, ADR-0039; refreshed by `node_health_sweep`) |
| `routevpn_nodes_latency_high` | gauge | — | worker (enabled nodes whose heartbeat round trip averaged above 500 ms over 5 minutes; refreshed by `node_health_sweep`) |
| `routevpn_nodes_disk_high` | gauge | — | worker (enabled, healthy nodes whose latest heartbeat reports a root filesystem at least 90% full; refreshed by `node_health_sweep`) |
| `routevpn_nodes_load_high` | gauge | — | worker (enabled, healthy nodes whose latest heartbeat reports a 15-minute load above their CPU cores; refreshed by `node_health_sweep`) |
| `go_*`, `process_*` | standard | — | all |

Cardinality rules: `route` is the chi route pattern (`unmatched` for 404s),
and methods outside the standard set collapse to `OTHER`.

TLS handshake failures at the node gateway (wrong CA, TLS 1.2, a client
certificate that does not chain) occur before any call and are not counted
in `routevpn_nodegw_requests_total`.

Node health runs on two worker periodic tasks
(`routevpn_periodic_runs_total{task=…}`): `node_health_sweep` (every 10 s)
marks nodes without a heartbeat for 45 s (3 × the 15 s interval) as
`unhealthy` and refreshes `routevpn_nodes`, `routevpn_nodes_tunnel_failing`,
`routevpn_nodes_latency_high`, `routevpn_nodes_disk_high` and
`routevpn_nodes_load_high`; `node_heartbeat_prune` (hourly)
deletes heartbeat samples older than 7 days and enrolment tokens that
expired more than 7 days ago. A node recovers after 3 consecutive good
heartbeats.

Phase 5 metrics:
- provisioning: `routevpn_vpn_peer_transitions_total{status}`,
  `routevpn_vpn_agent_commands_total{kind,outcome}` and the histogram
  `routevpn_vpn_peer_ready_seconds{path}`;
- sessions: `routevpn_vpn_sessions_opened_total`,
  `routevpn_vpn_handshakes_ignored_total{reason}`,
  `routevpn_vpn_sessions_open` and the histogram
  `routevpn_vpn_first_handshake_seconds`;
- node gateway: `routevpn_nodegw_streams` and
  `routevpn_nodegw_stream_messages_total{type}`.

Engine settings (ADR-0035, worker): `routevpn_vpn_engines{state}` and
`routevpn_vpn_engine_syncs_total{action,outcome}`
([engine-settings.md](engine-settings.md#states)).

Details are in [vpn-provisioning.md](vpn-provisioning.md#metrics) and
[sessions.md](sessions.md#metrics); the two histograms are the connect
latency baseline
([operations/monitoring.md](../operations/monitoring.md#connect-latency-baseline)).

Phase 6 metrics:
- payments: `routevpn_payments_outcomes_total{provider,outcome}` and
  `routevpn_payments_webhooks_total{provider,result}` (api and worker);
- scratch cards: `routevpn_cards_redeemed_total`,
  `routevpn_cards_rejected_total` and `routevpn_cards_events_total` (api);
- notifications: `routevpn_notifications_deliveries_total{template,outcome}`
  (worker);
- usage: `routevpn_usage_bytes_total{direction}`,
  `routevpn_usage_samples_ignored_total{reason}` and
  `routevpn_usage_limits_reached_total` (nodegw).

Customer wallets (ADR-0054, [wallet.md](wallet.md#metrics)):
- `routevpn_wallet_topups_total{method,outcome}` and
  `routevpn_wallet_purchases_total{outcome}` (api);
- `routevpn_wallet_auto_renewals_total{outcome}` (`renewed`, `error`), from
  the task `wallet_auto_renew` every 5 minutes (worker). A run with a failed
  renewal is a failed run (`RouteVPNPeriodicTaskFailing`);
- `routevpn_wallet_unreconciled`, set by the daily `wallet_reconcile` task,
  and `routevpn_wallet_oldest_pending_topup_seconds`, set every minute by
  `wallet_status` (worker; the alerts use `max()` across replicas).

The periodic tasks `payments_expire` (every 10 minutes) and
`subscription_reminders` (every 15 minutes) report through
`routevpn_periodic_runs_total`. Labels never carry user input: an
unregistered provider name is counted as `unknown`. Details are in
[payments.md](payments.md#metrics), [cards.md](cards.md#audit-and-metrics),
[notifications.md](notifications.md#metrics) and [usage.md](usage.md#metrics).

Phase 7 metrics (worker):
- retention: `routevpn_retention_deleted_total{table}`, the rows deleted by
  the hourly `data_retention` task
  ([ADR-0023](../architecture/architecture-decisions/0023-data-retention.md));
- audit chain: `routevpn_audit_chain_intact` (1 or 0),
  `routevpn_audit_chain_records` and
  `routevpn_audit_chain_verified_timestamp_seconds`, set by the daily
  `audit_chain_verify` task ([audit-logs.md](audit-logs.md)).

Phase 8 metrics (worker), set every minute by the `backup_status` periodic
task (`internal/backups`) from `pg_stat_archiver` of the server the worker
is connected to (the primary) and from the backup catalogue `backup_runs`
(migration 00022, written by `scripts/pitr-backup.sh` and
`scripts/backup.sh`):

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `routevpn_wal_archive_enabled` | gauge | — | 1 when PostgreSQL archives WAL (`archive_mode` `on` or `always`), else 0 |
| `routevpn_wal_archive_last_success_timestamp_seconds` | gauge (Unix time) | — | When a WAL file was last archived; 0 if never since the statistics were reset |
| `routevpn_wal_archive_last_failure_timestamp_seconds` | gauge (Unix time) | — | When archiving a WAL file last failed; 0 if never since the statistics were reset |
| `routevpn_wal_archive_failures` | gauge | — | Failed archive attempts since the statistics were reset (PostgreSQL's `failed_count`, so a gauge, not a counter) |
| `routevpn_backup_last_success_timestamp_seconds` | gauge (Unix time) | kind (`full`, `incremental`, `logical`, `offsite`, `offsite_wal`) | When the newest recorded backup of each kind finished; 0 if none. Every kind is published, so a missing one is visible. |
| `routevpn_backup_runner_heartbeat_timestamp_seconds` | gauge (Unix time) | — | When the dashboard's backup runner last reported (ADR-0042); 0 if it never has |
| `routevpn_backup_verify_last_success_timestamp_seconds` | gauge (Unix time) | — | When the newest test restore of a dump succeeded (migration 00046); before the first one, when the first logical dump was recorded; 0 if neither |
| `routevpn_backup_destination_last_success_timestamp_seconds` | gauge (Unix time) | destination (name), kind (`offsite`, `offsite_wal`) | Per enabled dashboard destination: when its newest copy of the kind finished, or when it was added or last changed if that is newer. Disabled and deleted destinations are not published |

The task only observes: the backups are taken by the scripts
([operations/backup-restore.md](../operations/backup-restore.md#point-in-time-recovery)).
Like every periodic task it runs under an advisory lock. With several
workers each one exports its own values: a run skipped because another
worker held the lock leaves them unchanged, and a worker that has not run
the task yet exports 0. The alerts therefore take `max()` across workers.

Prometheus finds every replica through Docker's DNS (`dns_sd_configs` in
`configs/prometheus/prometheus.yml`, refreshed every 15 s). The `instance`
label is the replica's address, the `component` label names the service
([operations/monitoring.md](../operations/monitoring.md#replicas-phase-8)).
A stopped container drops out of the targets instead of reporting `up` 0,
so `RouteVPNTargetsMissing` (`absent(up{job=...})` for the three jobs, for
2 minutes) catches a service with no running replica; it has promtool
tests.

### Scheduler auto placement

ADR-0040 metrics (api; [scheduler.md](scheduler.md),
`SCHEDULER_AUTO_MODE` in
[configuration.md](../operations/configuration.md#auto-placement-api-adr-0040)).
Every series is created at start, so a dashboard reads 0 rather than no
data. Labels are fixed sets: never a client's address, location, region
or node.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `routevpn_scheduler_decisions_total` | counter | mode (`legacy`, `shadow`, `geo`) | Placement decisions (`Scheduler.Pick` calls): one per new connection, plus one per retry when the chosen node filled up between the choice and its lock, and in `geo` one for a move that was then rolled back (both rare). |
| `routevpn_scheduler_shadow_total` | counter | agree (`true`, `false`) | `shadow` mode: placement decisions for auto connects with a known location (counted like `decisions_total`), by whether the `geo` choice is in the region `legacy` chose. |
| `routevpn_scheduler_shadow_rtt_saved_ms` | histogram (1–320 ms) | — | `shadow` mode: estimated round trip the `geo` choice would save over the `legacy` one (0 when it saves none). |
| `routevpn_scheduler_limits_relaxed_total` | counter | — | `geo` mode: placements where the CPU, memory and uplink limits excluded every eligible node, so the legacy placement was used. |
| `routevpn_scheduler_fleet_placements_total` | counter | outcome (`kept`, `nearest`, `moved_limits`, `moved_probe`, `moved_distance`, `no_location`, `relaxed`) | `geo` mode: Auto fleet connects (ADR-0048 decision 56), by how the node was chosen. `no_location` and `relaxed`: the installation used last (else the rendezvous node) answered, as in `legacy`. Counted when the choice is made. |
| `routevpn_scheduler_fleet_shadow_total` | counter | agree (`true`, `false`) | `shadow` mode: Auto fleet connects with a known location, by whether the `geo` choice is in the region of the `legacy` one (the installation used last, else the rendezvous node). |
| `routevpn_scheduler_fleet_shadow_rtt_saved_ms` | histogram (1–320 ms) | — | `shadow` mode: estimated round trip the `geo` fleet choice would save over the `legacy` one (0 when it saves none). |
| `routevpn_scheduler_moves_total` | counter | reason (`ineligible`, `limits`, `probe`, `distance`) | `geo` mode: connects that moved a device off its live node (counted once the connect has committed). `ineligible` also counts a device that asked for another region. A move that was rolled back because no other node could take the peer (the device keeps its peer) is not counted. |

Reading them: in `shadow`, a high share of `agree="false"` with a large
`shadow_rtt_saved_ms` is the case for switching to `geo`. In `geo`, a rising
`limits_relaxed_total` means every eligible node is over a load limit (add
capacity, or check the limits); `moves_total` should stay a small share of
connects, since each move resets two inbounds for about 15 s (ADR-0028).
For the fleet, `fleet_shadow_total{agree="false"}` with a large
`fleet_shadow_rtt_saved_ms` is the same case; a fleet move costs no reset
(the device's installation on the other node is already there). A high
share of `fleet_placements_total{outcome="no_location"}` in `geo` means
connects arrive without a Cloudflare location or through a node.
No alert is defined yet.

Dashboards are provisioned from `configs/grafana/dashboards` into Grafana,
which runs only with the `grafana` profile (ADR-0047). The admin System
page shows the main figures without it
([operations/monitoring.md](../operations/monitoring.md#the-system-page)).

## System page (ADR-0044)

Prometheus is optional (the `observability` profile), so the Core also
watches itself. Admins and superadmins (`system:read`) see it in the
dashboard at **Admin → System**.
- **Source:** `internal/sysinfo`.
- **API:** `GET /api/v1/admin/system` and
  `GET /api/v1/admin/system/metrics?range=1h|24h|7d|30d`.

How the data is collected:
- **Process heartbeat.** `api`, `worker` and `nodegw` each upsert their row in
  `core_processes` every 30 s. The row holds the version, the commit, the
  build time, the Go version, the start time, the RSS and the goroutine
  count. A row not updated for 3 min is shown as stale, and the worker
  deletes rows not seen for 7 days.
- **Host sample.** The worker's periodic task `system_sample` runs every
  60 s under an advisory lock, so one worker samples even in HA. It reads
  `/proc` (CPU over a 1 s window, memory, swap, load, boot time, CPU model)
  and `uname`, and takes the OS name from `SYSTEM_OS_RELEASE_PATH`. Disk
  use comes from statfs of `SYSTEM_DISK_PATH`; that is the filesystem of
  the Docker volumes, so it is the host disk only when both share a
  filesystem. The sample is written to `core_host` (the latest) and to
  `core_host_samples` (one row a minute). The retention job keeps the
  samples for `SYSTEM_SAMPLES_DAYS` (default 30).
- **Read on request.** The overview also reads these when asked: the build
  of the answering `api`, PostgreSQL (version, size, connections, schema
  version against the embedded migrations, the five largest tables), Valkey
  (`INFO`, `DBSIZE`; null when it does not answer) and the Agent versions of
  the nodes.

**Application section (ADR-0047).** The one part of the page that needs
Prometheus: `GET /api/v1/admin/system/app-metrics?range=1h|24h|7d` runs a
fixed set of PromQL queries (no query comes from the caller) against
`PROMETHEUS_URL` and returns the current figures and one point per step
(60 s, 5 min, 30 min). Rates use a window of the step, at least 5 min.
Gauges that every replica reports from the same database value
(`routevpn_jobs_queue_depth`, `routevpn_nodes`,
`routevpn_vpn_sessions_open`) are taken with `max` before `sum`, so the
HA overlay does not double them. A counter that has never counted has
no series; where it matters the query falls back to 0 while the process
that would count is scraped and up (`up == 1`), so "nothing happened"
reads 0 and "nobody reports" reads `null`. Failed jobs are the attempts
with result `retry` or `dead` (the counter has no `failed` result).
Without Prometheus (or with an empty
`PROMETHEUS_URL`) the answer says so (`prometheus: unreachable` or
`not_configured`) and the dashboard shows the rest of the page as before.

On a phone the page shows one section at a time under tabs (summary,
charts, application, server, processes, services); a dot marks the tab that holds an
issue. Charts use buckets of 60 s, 5 min, 30 min and 2 h for the four ranges. The
page shows only figures the Core measured. Container limits and
per-container CPU or network are not measured
([known limitations](../roadmap/known-limitations.md)).

The dashboard also shows its own build version in the account menu. It is
taken from the image's `VERSION` build argument and written to
`/version.json`. When a newer release is deployed, a banner asks an open tab
to reload.

## Alerting

Baseline rules are in `configs/prometheus/alerts.yml` (validated with
`promtool`; unit tests in `alerts_test.yml`, see below): target down, dependency down, 5xx ratio above 5%, dead jobs,
queue backlog above 10 minutes, lease expiries, DB pool above 90%; and for
the nodes (Phase 4): an enabled node unhealthy for 2 minutes
(`RouteVPNNodeUnhealthy`), an enabled node with no heartbeat since enrolment
for 5 minutes (`RouteVPNNodeNeverReported`), an enabled node failing the routine
connection probe twice in a row (`RouteVPNNodeTunnelFailing`, ADR-0039), an
enabled node with a round trip above 500 ms for 15 minutes
(`RouteVPNNodeLatencyHigh`, info), an enabled node with a root filesystem at
least 90% full for 15 minutes (`RouteVPNNodeDiskFilling`), an enabled node
with a 15-minute load above its CPU cores for 30 minutes
(`RouteVPNNodeOverloaded`, info), a gateway certificate expiring within 14 days
(`RouteVPNNodeGatewayCertificateExpiring`), more than 5 rejected node
certificates in 15 minutes (`RouteVPNNodeAuthenticationFailures`) and more
than 3 rejected enrolments in 15 minutes (`RouteVPNNodeEnrolmentRejected`). Phase 7 adds a broken audit
chain (`RouteVPNAuditChainBroken`) and no successful verification for 2
days (`RouteVPNAuditChainNotVerified`). Phase 8 adds the group
`routevpn-recovery`:

| Alert | Severity | Condition |
|---|---|---|
| `RouteVPNWALArchiveFailing` | critical | `max(…_last_failure_timestamp_seconds) > max(…_last_success_timestamp_seconds)` for 10 minutes |
| `RouteVPNWALArchiveStale` | warning | archiving enabled and no WAL archived for over 1800 s (30 minutes), for 10 minutes |
| `RouteVPNBackupStale` | warning | archiving enabled and the newest `full` or `incremental` backup older than 26 hours, for 1 hour (logical dumps do not count) |
| `RouteVPNOffsiteWALStale` | warning | archiving enabled and the newest `offsite_wal` run older than 1800 s (30 minutes), for 10 minutes |
| `RouteVPNOffsiteBackupStale` | warning | archiving enabled and the newest `offsite` run older than 26 hours, for 1 hour |
| `RouteVPNBackupRunnerDown` | warning | the runner reported at least once and not for over 600 s (10 minutes), for 5 minutes |
| `RouteVPNBackupVerifyStale` | warning | a logical dump exists and no test restore succeeded for over 35 days (counted from the first dump until the first test restore), for 1 hour; not tied to archiving |
| `RouteVPNBackupDestinationStale` | warning | archiving enabled and a destination's newest `offsite` copy older than 26 hours, for 1 hour |
| `RouteVPNBackupDestinationWALStale` | warning | archiving enabled and a destination's newest `offsite_wal` copy older than 1800 s, for 10 minutes |

The staleness alerts are silent while `routevpn_wal_archive_enabled` is 0.
Prometheus scrapes the gateway as job `routevpn-nodegw` (every replica,
port 9091).

The group `routevpn-alerting` is about the delivery itself. Prometheus
hands every firing alert to Alertmanager (service `alertmanager`, profile
`observability`), which sends it to the operator by e-mail and, when one is
set, to a webhook
([operations/monitoring.md](../operations/monitoring.md#alert-delivery)):

| Alert | Severity | Condition |
|---|---|---|
| `RouteVPNAlertNotificationsFailing` | critical | `alertmanager_notifications_failed_total` rose in the last 15 minutes, by receiver and integration (Prometheus scrapes Alertmanager as job `alertmanager`) |
| `RouteVPNHeartbeat` | none | always fires (`vector(1)`); Alertmanager sends it only to the heartbeat URL, so an outside service notices when the host or the monitoring stops |

First responses: [operations/monitoring.md](../operations/monitoring.md#alerts-and-first-response).

## Tests

`internal/platform/health`, `internal/platform/ops`, `internal/telemetry`,
`internal/platform/logger` and `internal/platform/httpx/middleware` have unit
tests. They cover no-leak readiness bodies, timeouts and panics, redaction
(including groups), access logs without query strings, route-pattern
labels and metric lint. `tests/e2e` verifies edge behaviour against a
running stack.

`TestObserveAndExport` (`internal/backups`, integration) reads the archiver
statistics and the catalogue as the application role and checks the
exported values, including 0 for a kind with no backup.
`make prom-check` runs `promtool check config`, `promtool check rules` and
the `promtool` unit tests in `configs/prometheus/alerts_test.yml` (the
three recovery alerts, also with archiving off and with only a logical
dump, `RouteVPNAuditChainBroken` and the two alerts about the delivery)
and in `alerts_days_test.yml` (`RouteVPNBackupVerifyStale`, whose 35 days
are evaluated hourly), and then `configs/alertmanager/entrypoint_test.sh` in the Alertmanager
image. `make test-alerting` starts Prometheus, Alertmanager and Mailpit
from the production files and follows a test alert into the mailbox. CI
runs both in `.github/workflows/docker.yml`
([operations/monitoring.md](../operations/monitoring.md#alert-rule-tests)).
