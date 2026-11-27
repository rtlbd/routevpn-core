# Monitoring Runbook

Metric and log definitions: [modules/monitoring.md](../modules/monitoring.md).

## Endpoints

| What | Where |
|---|---|
| API liveness (public) | `https://<host>/healthz` |
| API readiness / metrics | `http://api:9091/readyz`, `/metrics` (internal network only) |
| Worker readiness / metrics | `http://worker:9091/readyz`, `/metrics` |
| Prometheus | `docker compose --profile observability up -d` → `127.0.0.1:9090` |
| Grafana | `127.0.0.1:3000`, Prometheus datasource pre-provisioned |

## Alerts and first response

| Alert | Likely causes | First steps |
|---|---|---|
| `RouteVPNTargetDown` | container down or crash-looping, ops port unreachable | `docker compose ps`, `docker compose logs --tail=200 <svc>` |
| `RouteVPNDependencyDown` | DB or Valkey down, schema behind (`dependency="schema"`) | check the dependency container. For schema: run `migrate up`. |
| `RouteVPNHighServerErrorRate` | dependency errors, bugs | filter logs `level=ERROR`, group by `route`. Use `request_id` to trace. |
| `RouteVPNDeadJobsIncreasing` | handler bug, permanent upstream failure | `SELECT kind, last_error … WHERE status='dead'` ([schema-reference.md](../database/schema-reference.md#useful-operator-queries)) |
| `RouteVPNJobBacklog` | too few workers, slow handlers, stuck dependency | `routevpn_jobs_in_flight` vs. `WORKER_CONCURRENCY`. Scale workers. The `provisioning` queue is excluded until Phase 5: its `vpn.revoke_peers` jobs wait for the provisioning handlers by design. |
| `RouteVPNJobLeaseExpiries` | worker OOM-killed or crashed, timeouts too short | `docker compose logs worker`, container restarts, memory limits |
| `RouteVPNDBPoolSaturated` | slow queries, pool too small | `pg_stat_activity` (filter `application_name`), raise `DATABASE_MAX_CONNS` carefully |
| `RouteVPNRefreshTokenReuse` | stolen refresh tokens, or a client refreshing concurrently | audit log `action=auth.refresh_token_reused` (metadata `user_id`); look for one client version or one user |
| `RouteVPNLoginRateLimited` | credential stuffing, a misbehaving client | audit `auth.login_failed` grouped by `client_ip`; edge blocks if one source |
| `RouteVPNRateLimiterErrors` | Valkey down or unreachable from the API | Valkey container and `routevpn_dependency_up{dependency="valkey"}`. Sign-ins return 503 until it recovers (fail closed by design). |
| `RouteVPNPeriodicTaskFailing` | DB errors in `auth_cleanup` | worker logs `msg="periodic task failed"` |

## Useful log queries (jq)

```bash
docker compose logs --no-log-prefix api | jq -c 'select(.level=="ERROR")'
docker compose logs --no-log-prefix api worker | jq -c 'select(.request_id=="<id>" or .correlation_id=="<id>")'
docker compose logs --no-log-prefix api | jq -r 'select(.msg=="http request") | [.status,.route,.duration_ms] | @tsv'
```

## Dashboards

No dashboards are committed yet (Phase 7). Suggested panels: request rate,
error ratio and p95 latency by route; `routevpn_dependency_up`; DB pool
utilisation; job throughput by result; queue depth; oldest ready age.
