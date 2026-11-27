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
| api, worker | `database` | `SELECT 1` succeeds |
| api, worker | `schema` | goose version ≥ latest migration embedded in the binary |
| api | `valkey` | `PING` returns `PONG` |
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
| `routevpn_build_info` | gauge (1) | component, version, commit, go_version | both |
| `routevpn_dependency_up` | gauge | dependency | both (last readiness result) |
| `routevpn_http_requests_total` | counter | server, method, route, code | api |
| `routevpn_http_request_duration_seconds` | histogram | server, method, route | api |
| `routevpn_http_requests_in_flight` | gauge | server | api |
| `routevpn_db_pool_{acquired,idle,total,max,constructing}_connections` | gauge | — | both |
| `routevpn_db_pool_acquires_total`, `…_empty_acquires_total`, `…_canceled_acquires_total`, `…_acquire_duration_seconds_total` | counter | — | both |
| `routevpn_jobs_processed_total` | counter | kind, result (`succeeded`, `retry`, `dead`, `lease_lost`) | worker |
| `routevpn_jobs_attempt_duration_seconds` | histogram | kind, result | worker |
| `routevpn_jobs_in_flight` | gauge | — | worker |
| `routevpn_jobs_poll_errors_total` | counter | — | worker |
| `routevpn_jobs_lease_expired_total` | counter | result (`requeued`, `dead`) | worker |
| `routevpn_jobs_pruned_total` | counter | — | worker |
| `routevpn_jobs_queue_depth` | gauge | queue, status (`pending`, `running`, `dead`) | worker (refreshed every reaper interval) |
| `routevpn_jobs_oldest_ready_age_seconds` | gauge | queue | worker |
| `routevpn_auth_operations_total` | counter | operation, result ([auth.md](auth.md#metrics)) | api |
| `routevpn_ratelimit_decisions_total` | counter | rule, result (`allowed`, `limited`, `error`) | api |
| `routevpn_periodic_runs_total` | counter | task, result (`succeeded`, `skipped`, `failed`) | worker |
| `routevpn_subscription_events_total` | counter | event (`activated`, `extended`, `suspended`, `reactivated`, `cancellation_scheduled`, `cancellation_withdrawn`, `cancelled`, `expired`) | api, worker |
| `routevpn_device_events_total` | counter | event (`registered`, `key_rotated`, `revoked`) | api |
| `go_*`, `process_*` | standard | — | both |

Cardinality rules: `route` is the chi route pattern (`unmatched` for 404s),
and methods outside the standard set collapse to `OTHER`.

Planned metrics, added with their modules: gRPC server/client metrics
(Phase 4), node health and capacity gauges (Phase 4), provisioning
success/failure counters (Phase 5), usage collection lag (Phase 6).

## Alerting

Baseline rules are in `configs/prometheus/alerts.yml` (validated with
`promtool`): target down, dependency down, 5xx ratio above 5%, dead jobs,
queue backlog above 10 minutes, lease expiries, DB pool above 90%.

## Tests

`internal/platform/health`, `internal/platform/ops`, `internal/telemetry`,
`internal/platform/logger` and `internal/platform/httpx/middleware` have unit
tests. They cover no-leak readiness bodies, timeouts and panics, redaction
(including groups), access logs without query strings, route-pattern
labels and metric lint. `tests/e2e` verifies edge behaviour against a
running stack.
