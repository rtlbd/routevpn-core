# Configuration Reference

All configuration is read from environment variables
([ADR-0005](../architecture/architecture-decisions/0005-configuration-via-environment-and-secret-files.md)).
Source of truth: `internal/platform/config/config.go`. **Update this page in
the same change as any variable.**

- Durations use Go syntax (`500ms`, `30s`, `5m`, `720h`). Out-of-range values are rejected.
- Variables marked 🔑 are secrets. Each also accepts `<NAME>_FILE` (a path).
  Setting both is an error, and a trailing newline in the file is trimmed.
- Invalid configuration: the process logs every problem and exits with code 2.
- *Applies to:* A = api, W = worker, M = migrate.

## Common

| Variable | Default | Range / values | Applies to | Description |
|---|---|---|---|---|
| `APP_ENV` | `development` | development, test, staging, production | A W M | Enables production validation rules |
| `LOG_LEVEL` | `info` | debug, info, warn, error | A W M | Minimum log level |
| `DATABASE_URL` 🔑 | — (**required**) | `postgres://` or `postgresql://` URL | A W M | PostgreSQL connection. Production rejects `sslmode=disable` unless `DATABASE_ALLOW_INSECURE=true`. |
| `DATABASE_ALLOW_INSECURE` | `false` | bool | A W M | Explicitly accept a plaintext DB connection in production (co-located private network only) |
| `DATABASE_MAX_CONNS` | `20` | 1–1000 | A W | Pool maximum |
| `DATABASE_MIN_CONNS` | `2` | 0–1000, ≤ max | A W | Pool minimum |
| `DATABASE_MAX_CONN_LIFETIME` | `1h` | 1m–24h | A W | Connection recycling (±10% jitter) |
| `DATABASE_MAX_CONN_IDLE_TIME` | `15m` | 1s–24h | A W | Idle connection close |
| `DATABASE_HEALTH_CHECK_PERIOD` | `30s` | 1s–1h | A W | Pool background health check |
| `DATABASE_CONNECT_TIMEOUT` | `5s` | 100ms–1m | A W | Per-connection dial timeout |
| `DATABASE_STATEMENT_TIMEOUT` | `30s` | 0–1h (0 = none) | A W | Server-side `statement_timeout` per connection. Not applied to migrations. |
| `STARTUP_DEPENDENCY_TIMEOUT` | `60s` | 1s–30m | A W M | How long to wait for PostgreSQL/Valkey at startup before exiting |

## Ops listener (api, worker)

| Variable | Default | Range | Description |
|---|---|---|---|
| `OPS_ADDR` | `:9091` | `[host]:port` | Internal listener: `/healthz`, `/readyz`, `/metrics`. Never expose publicly. Also used by the `healthcheck` subcommand. |
| `READINESS_CHECK_TIMEOUT` | `2s` | 100ms–1m | Overall deadline for readiness checks |

## API (`cmd/api`)

| Variable | Default | Range | Description |
|---|---|---|---|
| `HTTP_ADDR` | `:8080` | `[host]:port`, ≠ `OPS_ADDR` | Public REST listener (behind Nginx) |
| `HTTP_READ_TIMEOUT` | `15s` | 1s–10m | Full request read deadline |
| `HTTP_READ_HEADER_TIMEOUT` | `5s` | 1s–1m, ≤ read timeout | Slowloris protection |
| `HTTP_WRITE_TIMEOUT` | `30s` | 1s–10m | Response write deadline |
| `HTTP_IDLE_TIMEOUT` | `120s` | 1s–1h | Keep-alive idle |
| `HTTP_REQUEST_TIMEOUT` | `20s` | 1s–10m, < write timeout | Handler context deadline |
| `HTTP_SHUTDOWN_TIMEOUT` | `20s` | 1s–10m | Max wait for in-flight requests on shutdown |
| `HTTP_DRAIN_DELAY` | `0s` | 0–5m | After SIGTERM, report `draining` for this long before closing listeners (set to around 2× the LB health-check interval) |
| `HTTP_MAX_BODY_BYTES` | `1048576` | 1024–67108864 | Request body limit |
| `HTTP_MAX_HEADER_BYTES` | `32768` | 4096–1048576 | Header size limit |
| `HTTP_TRUSTED_PROXIES` | *(empty)* | comma-separated IPs/CIDRs | Peers whose `X-Forwarded-For` is honoured. Empty means the TCP peer is the client. Compose sets the Docker private ranges. |
| `HTTP_CORS_ALLOWED_ORIGINS` | *(empty = CORS off)* | comma-separated `scheme://host[:port]` | Exact origins. `*` is rejected. Production requires `https`. |
| `HTTP_HSTS_ENABLED` | `false` | bool | Have the API emit HSTS (normally Nginx does) |
| `VALKEY_ADDRS` | `localhost:6379` | comma-separated host:port | Valkey address(es) |
| `VALKEY_USERNAME` | *(empty)* | | ACL user |
| `VALKEY_PASSWORD` 🔑 | *(empty)* | | **Required in production** |
| `VALKEY_DB` | `0` | 0–15 | Logical DB |
| `VALKEY_TLS_ENABLED` | `false` | bool | TLS 1.2+ to Valkey |
| `VALKEY_TLS_SERVER_NAME` | *(empty)* | | SNI / verification name |
| `VALKEY_DIAL_TIMEOUT` | `5s` | 100ms–1m | Dial timeout |

## Worker (`cmd/worker`)

| Variable | Default | Range | Description |
|---|---|---|---|
| `WORKER_ID` | `<hostname>-<pid>` | 1–200 chars | Lease owner identity. Must be unique per running worker. |
| `WORKER_QUEUES` | `default` | comma-separated queue names | Queues this worker claims from |
| `WORKER_CONCURRENCY` | `8` | 1–512 | Max concurrent job attempts |
| `WORKER_POLL_INTERVAL` | `1s` | 50ms–1m | Idle poll interval. A full batch re-polls immediately. |
| `WORKER_LEASE_GRACE` | `30s` | 1s–1h | Added to each job's timeout to form its lease |
| `WORKER_SHUTDOWN_TIMEOUT` | `30s` | 1s–1h | Wait for in-flight jobs before cancelling them. Keep Compose `stop_grace_period` above this + 10s. |
| `WORKER_REAPER_INTERVAL` | `15s` | 1s–1h | Lease recovery, retention and queue stats cadence |
| `WORKER_JOB_RETENTION` | `720h` (30 days) | 1h–87600h | Prune succeeded/cancelled jobs older than this. Dead jobs are kept. |
| `WORKER_BACKOFF_BASE` | `2s` | 10ms–1h, ≤ max | Retry delay base (doubles per attempt, 20% jitter) |
| `WORKER_BACKOFF_MAX` | `30m` | 1s–168h | Retry delay cap |

## Compose-only variables (`.env`)

Read by `compose.yaml`, not by the binaries: `POSTGRES_USER`,
`POSTGRES_PASSWORD` 🔑 (must be URL-safe), `POSTGRES_DB`,
`POSTGRES_HOST_PORT`, `DATABASE_SSLMODE`, `VALKEY_HOST_PORT`,
`VALKEY_MAXMEMORY`, `HTTP_BIND`, `HTTP_PORT`, `PUBLIC_BIND` (production
override), `TLS_CERT_DIR` (production), `ROUTEVPN_IMAGE`, `VERSION`,
`COMMIT`, `BUILD_TIME`, `PROMETHEUS_PORT`, `PROMETHEUS_RETENTION`,
`GRAFANA_PORT`, `GRAFANA_ADMIN_USER`, `GRAFANA_ADMIN_PASSWORD` 🔑. See
`.env.example`.

## Test-only variables

| Variable | Used by |
|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | Integration tests (needs `CREATE DATABASE` permission) |
| `ROUTEVPN_TEST_VALKEY_ADDR`, `ROUTEVPN_TEST_VALKEY_PASSWORD` | Valkey integration tests |
| `ROUTEVPN_E2E_BASE_URL` | `tests/e2e` (build tag `e2e`) |

## Nginx

Files in `configs/nginx/`:

| File | Mounted at | Contents |
|---|---|---|
| `nginx.conf` | `/etc/nginx/nginx.conf` | Main config: JSON access log (no query strings), rate-limit zones (20 r/s per IP, 50 conns per IP), body limit 1 MiB, timeouts, upstream `api:8080` |
| `site-http.conf` | `/etc/nginx/conf.d/default.conf` (dev) | HTTP server on 8080 |
| `site-https.conf` | `/etc/nginx/conf.d/default.conf` (prod) | 8080 → HTTPS redirect, TLS server on 8443, HSTS |
| `locations.conf` | `/etc/nginx/snippets/routevpn-locations.conf` | Hides `/readyz` and `/metrics`. Rate limits. JSON 429/413/503 errors. |
| `proxy.conf` | `/etc/nginx/snippets/routevpn-proxy.conf` | Proxy headers (overwrites `X-Forwarded-For`, sets `X-Request-ID`), timeouts |

If a CDN or load balancer sits in front of Nginx, switch to the `realip`
module with that LB's address ranges. Otherwise every client appears as the LB.
