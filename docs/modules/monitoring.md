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
| `routevpn_node_events_total` | counter | event (`created`, `enrolled`, `enrolment_rejected`, `certificate_renewed`, `certificate_revoked`, `authentication_failed`) | api (`created`, `certificate_revoked`), nodegw (the others) |
| `routevpn_node_health_transitions_total` | counter | health (`healthy`, `unhealthy`), reason (`heartbeat_missed`, `engine_degraded`, `engine_down`, empty when healthy) | nodegw (heartbeat-driven), worker (`heartbeat_missed`) |
| `routevpn_nodes` | gauge | health (`unknown`, `healthy`, `unhealthy`), admin_state (`enabled`, `disabled`, `maintenance`, `draining`) | worker (enrolled nodes, refreshed by `node_health_sweep` every 10 s; every combination is published, zeros included) |
| `go_*`, `process_*` | standard | — | all |

Cardinality rules: `route` is the chi route pattern (`unmatched` for 404s),
and methods outside the standard set collapse to `OTHER`.

TLS handshake failures at the node gateway (wrong CA, TLS 1.2, a client
certificate that does not chain) occur before any call and are not counted
in `routevpn_nodegw_requests_total`.

Node health runs on two worker periodic tasks
(`routevpn_periodic_runs_total{task=…}`): `node_health_sweep` (every 10 s)
marks nodes without a heartbeat for 45 s (3 × the 15 s interval) as
`unhealthy` and refreshes `routevpn_nodes`; `node_heartbeat_prune` (hourly)
deletes heartbeat samples older than 7 days and enrolment tokens that
expired more than 7 days ago. A node recovers after 3 consecutive good
heartbeats.

Phase 5 metrics:
- provisioning: `routevpn_vpn_peer_transitions_total{status}` and
  `routevpn_vpn_agent_commands_total{kind,outcome}`;
- sessions: `routevpn_vpn_sessions_opened_total`,
  `routevpn_vpn_handshakes_ignored_total{reason}` and
  `routevpn_vpn_sessions_open`;
- node gateway: `routevpn_nodegw_streams` and
  `routevpn_nodegw_stream_messages_total{type}`.

Details are in [vpn-provisioning.md](vpn-provisioning.md#metrics) and
[sessions.md](sessions.md#metrics).

Phase 6 metrics:
- payments: `routevpn_payments_outcomes_total{provider,outcome}` and
  `routevpn_payments_webhooks_total{provider,result}` (api and worker);
- vouchers: `routevpn_vouchers_redeemed_total` and
  `routevpn_vouchers_rejected_total` (api);
- notifications: `routevpn_notifications_deliveries_total{template,outcome}`
  (worker);
- usage: `routevpn_usage_bytes_total{direction}`,
  `routevpn_usage_samples_ignored_total{reason}` and
  `routevpn_usage_limits_reached_total` (nodegw).

The periodic tasks `payments_expire` (every 10 minutes) and
`subscription_reminders` (every 15 minutes) report through
`routevpn_periodic_runs_total`. Labels never carry user input: an
unregistered provider name is counted as `unknown`. Details are in
[payments.md](payments.md#metrics), [vouchers.md](vouchers.md#metrics),
[notifications.md](notifications.md#metrics) and [usage.md](usage.md#metrics).

Phase 7 metrics (worker):
- retention: `routevpn_retention_deleted_total{table}`, the rows deleted by
  the hourly `data_retention` task
  ([ADR-0023](../architecture/architecture-decisions/0023-data-retention.md));
- audit chain: `routevpn_audit_chain_intact` (1 or 0),
  `routevpn_audit_chain_records` and
  `routevpn_audit_chain_verified_timestamp_seconds`, set by the daily
  `audit_chain_verify` task ([audit-logs.md](audit-logs.md)).

Dashboards are provisioned from `configs/grafana/dashboards`
([operations/monitoring.md](../operations/monitoring.md)).

## Alerting

Baseline rules are in `configs/prometheus/alerts.yml` (validated with
`promtool`): target down, dependency down, 5xx ratio above 5%, dead jobs,
queue backlog above 10 minutes, lease expiries, DB pool above 90%; and for
the nodes (Phase 4): an enabled node unhealthy for 2 minutes
(`RouteVPNNodeUnhealthy`), an enabled node with no heartbeat since enrolment
for 5 minutes (`RouteVPNNodeNeverReported`), a gateway certificate expiring within 14 days
(`RouteVPNNodeGatewayCertificateExpiring`), more than 5 rejected node
certificates in 15 minutes (`RouteVPNNodeAuthenticationFailures`) and more
than 3 rejected enrolments in 15 minutes (`RouteVPNNodeEnrolmentRejected`). Phase 7 adds a broken audit
chain (`RouteVPNAuditChainBroken`) and no successful verification for 2
days (`RouteVPNAuditChainNotVerified`).
Prometheus scrapes the gateway as job `routevpn-nodegw` (`nodegw:9091`).
First responses: [operations/monitoring.md](../operations/monitoring.md#alerts-and-first-response).

## Tests

`internal/platform/health`, `internal/platform/ops`, `internal/telemetry`,
`internal/platform/logger` and `internal/platform/httpx/middleware` have unit
tests. They cover no-leak readiness bodies, timeouts and panics, redaction
(including groups), access logs without query strings, route-pattern
labels and metric lint. `tests/e2e` verifies edge behaviour against a
running stack.
