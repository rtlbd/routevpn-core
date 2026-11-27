# Configuration Reference

All configuration is read from environment variables
([ADR-0005](../architecture/architecture-decisions/0005-configuration-via-environment-and-secret-files.md)).
Source of truth: `internal/platform/config/config.go`. **Update this page in
the same change as any variable.**

- Durations use Go syntax (`500ms`, `30s`, `5m`, `720h`). Out-of-range values are rejected.
- Variables marked 🔑 are secrets. Each also accepts `<NAME>_FILE` (a path).
  Setting both is an error, and a trailing newline in the file is trimmed.
- Invalid configuration: the process logs every problem and exits with code 2.
- *Applies to:* A = api, W = worker, M = migrate, C = admin CLI (`cmd/admin`).

## Common

| Variable | Default | Range / values | Applies to | Description |
|---|---|---|---|---|
| `APP_ENV` | `development` | development, test, staging, production | A W M C | Enables production validation rules |
| `LOG_LEVEL` | `info` | debug, info, warn, error | A W M C | Minimum log level |
| `DATABASE_URL` 🔑 | — (**required**) | `postgres://` or `postgresql://` URL | A W M C | PostgreSQL connection. Production rejects `sslmode=disable` unless `DATABASE_ALLOW_INSECURE=true`. |
| `DATABASE_ALLOW_INSECURE` | `false` | bool | A W M C | Explicitly accept a plaintext DB connection in production (co-located private network only) |
| `DATABASE_MAX_CONNS` | `20` | 1–1000 | A W C | Pool maximum |
| `DATABASE_MIN_CONNS` | `2` | 0–1000, ≤ max | A W C | Pool minimum |
| `DATABASE_MAX_CONN_LIFETIME` | `1h` | 1m–24h | A W C | Connection recycling (±10% jitter) |
| `DATABASE_MAX_CONN_IDLE_TIME` | `15m` | 1s–24h | A W C | Idle connection close |
| `DATABASE_HEALTH_CHECK_PERIOD` | `30s` | 1s–1h | A W C | Pool background health check |
| `DATABASE_CONNECT_TIMEOUT` | `5s` | 100ms–1m | A W C | Per-connection dial timeout |
| `DATABASE_STATEMENT_TIMEOUT` | `30s` | 0–1h (0 = none) | A W C | Server-side `statement_timeout` per connection. Not applied to migrations. |
| `STARTUP_DEPENDENCY_TIMEOUT` | `60s` | 1s–30m | A W M C | How long to wait for PostgreSQL/Valkey at startup before exiting |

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

## Authentication (API)

Loaded by `cmd/api` only. There are no production-only rules in this section;
the two keys are required in every environment.

| Variable | Default | Range / format | Description |
|---|---|---|---|
| `AUTH_JWT_PRIVATE_KEY` 🔑 | — (**required**) | One PEM `PRIVATE KEY` block (PKCS#8), Ed25519, nothing after it | Signs access tokens (JWT, EdDSA). Its `kid` is derived from the public key. Compose sets `AUTH_JWT_PRIVATE_KEY_FILE=/run/secrets/jwt_private_key`. |
| `AUTH_JWT_PREVIOUS_PUBLIC_KEYS` | *(empty)* | One or more concatenated PEM `PUBLIC KEY` blocks (PKIX / SubjectPublicKeyInfo), each Ed25519. Any other block type or trailing data is rejected. | Public keys that still **verify** (never sign) access tokens after a key rotation. Also accepts `AUTH_JWT_PREVIOUS_PUBLIC_KEYS_FILE` (not secret, but read like one). Not set by `compose.yaml`. |
| `AUTH_TOTP_ENCRYPTION_KEY` 🔑 | — (**required**) | Standard base64 (with padding) of exactly 32 bytes | AES-256-GCM key for TOTP secrets at rest. Compose sets `AUTH_TOTP_ENCRYPTION_KEY_FILE=/run/secrets/totp_encryption_key`. |
| `AUTH_JWT_ISSUER` | `routevpn-core` | ≤ 100 bytes | `iss` of access tokens |
| `AUTH_ACCESS_TOKEN_TTL` | `15m` | 1m–1h | Access-token lifetime |
| `AUTH_REFRESH_TOKEN_TTL` | `720h` (30 days) | 1h–2160h (90 days) | Refresh-token lifetime (each rotation issues a new one) |
| `AUTH_SESSION_MAX_AGE` | `2160h` (90 days) | 1h–8760h (365 days), ≥ `AUTH_REFRESH_TOKEN_TTL` | Absolute session lifetime; refresh tokens never outlive their session |
| `AUTH_TOTP_ISSUER` | `RouteVPN` | must not contain `:` | Issuer shown by authenticator apps (in the `otpauth://` URI) |

### Key generation

```sh
openssl genpkey -algorithm ed25519 -out jwt_private_key.pem   # AUTH_JWT_PRIVATE_KEY
openssl rand -base64 32 > totp_encryption_key                 # AUTH_TOTP_ENCRYPTION_KEY
```

The Docker Compose stack mounts both as compose secrets from
`${SECRETS_DIR:-./secrets}/jwt_private_key.pem` and
`${SECRETS_DIR:-./secrets}/totp_encryption_key` (see `compose.yaml`) and the
API reads them through the `_FILE` variables. `scripts/gen-dev-env.sh` creates
both files with the commands above (it never overwrites existing files).

### Rotating the JWT signing key

The previous-keys parser accepts PKIX PEM public keys, which is what
`openssl pkey -pubout` produces.

1. Derive the old public key: `openssl pkey -in old.pem -pubout -out old_pub.pem`.
2. Generate a new private key (`openssl genpkey -algorithm ed25519 -out new.pem`).
3. Configure every API instance with the new key as `AUTH_JWT_PRIVATE_KEY(_FILE)`
   and `old_pub.pem` in `AUTH_JWT_PREVIOUS_PUBLIC_KEYS(_FILE)` (concatenate
   several PEM blocks if more than one key is still in use), then restart
   them. Configuration is read only at startup.
4. Keep the old public key for **at least `AUTH_ACCESS_TOKEN_TTL`** after the
   last instance stopped signing with the old key, then remove it.

Refresh tokens are opaque values stored as hashes, so sessions are not
affected by a signing-key rotation. `AUTH_TOTP_ENCRYPTION_KEY` has no
equivalent: only one key is configured, so replacing it makes the stored TOTP
secrets undecryptable.

## Password hashing (API, admin CLI)

Argon2id parameters, loaded by `cmd/api` and `cmd/admin`. They apply to new
hashes; a stored hash with different parameters still verifies and is
re-hashed with the current ones at the user's next successful login.

| Variable | Default | Range | Applies to | Description |
|---|---|---|---|---|
| `AUTH_ARGON2_MEMORY_KIB` | `65536` (64 MiB) | 19456–1048576 | A C | Memory per hash computation |
| `AUTH_ARGON2_ITERATIONS` | `3` | 1–10 | A C | Time cost |
| `AUTH_ARGON2_PARALLELISM` | `2` | 1–16 | A C | Lanes |
| `AUTH_PASSWORD_HASH_CONCURRENCY` | `4` | 1–64 | A C | Maximum simultaneous hash computations; caps memory at about concurrency × `AUTH_ARGON2_MEMORY_KIB`. Compose sets it for the API only (the admin service uses the default). |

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

## E-mail (worker)

Loaded by `cmd/worker` only; the worker does not start without `SMTP_HOST`,
`SMTP_FROM` and `AUTH_EMAIL_LINK_BASE_URL`. Compose defaults deliver to the
Mailpit development sink (`SMTP_HOST=mailpit`, `SMTP_PORT=1025`,
`SMTP_TLS_MODE=none`).

| Variable | Default | Range / format | Description |
|---|---|---|---|
| `SMTP_HOST` | — (**required**) | host name or IP | SMTP relay |
| `SMTP_PORT` | `587` | 1–65535 | SMTP port |
| `SMTP_USERNAME` | *(empty)* | | Auth user. Empty = no authentication. |
| `SMTP_PASSWORD` 🔑 | *(empty)* | | Requires `SMTP_USERNAME`. Credentials are only sent over TLS (except to localhost). |
| `SMTP_FROM` | — (**required**) | RFC 5322 address, e.g. `RouteVPN <no-reply@example.com>` | Sender |
| `SMTP_TLS_MODE` | `starttls` | `starttls`, `tls`, `none` (case-insensitive) | `starttls`: upgrade before authentication or data; a server without STARTTLS is an error, never a downgrade. `tls`: implicit TLS from connect. `none`: plaintext, **refused in production**. |
| `SMTP_TIMEOUT` | `30s` | 1s–5m | Deadline for delivering one message (or the job's deadline, if earlier) |
| `AUTH_EMAIL_LINK_BASE_URL` | — (**required**) | Absolute URL without query, fragment or user info; trailing `/` trimmed | Client application that serves the `/verify-email` and `/reset-password` pages; links are `<base>/verify-email?token=…` and `<base>/reset-password?token=…`. Must be `https` in production (`http` allowed only outside production). |

## Compose-only variables (`.env`)

Read by `compose.yaml`, not by the binaries: `POSTGRES_USER`,
`POSTGRES_PASSWORD` 🔑 (must be URL-safe), `POSTGRES_DB`,
`POSTGRES_HOST_PORT`, `DATABASE_SSLMODE`, `VALKEY_HOST_PORT`,
`VALKEY_MAXMEMORY`, `HTTP_BIND`, `HTTP_PORT`, `PUBLIC_BIND` (production
override), `TLS_CERT_DIR` (production), `ROUTEVPN_IMAGE`, `VERSION`,
`COMMIT`, `BUILD_TIME`, `PROMETHEUS_PORT`, `PROMETHEUS_RETENTION`,
`GRAFANA_PORT`, `GRAFANA_ADMIN_USER`, `GRAFANA_ADMIN_PASSWORD` 🔑,
`SECRETS_DIR` (directory holding `jwt_private_key.pem` and
`totp_encryption_key`, default `./secrets`), `MAILPIT_UI_PORT` (loopback port
of the Mailpit web UI, default `8025`), `MAILPIT_SMTP_PORT` (loopback SMTP
port of Mailpit, default `1025`; Mailpit is disabled in production). See
`.env.example`.

## Test-only variables

| Variable | Used by |
|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | Integration tests (needs `CREATE DATABASE` permission) |
| `ROUTEVPN_TEST_VALKEY_ADDR`, `ROUTEVPN_TEST_VALKEY_PASSWORD` | Valkey integration tests |
| `ROUTEVPN_E2E_BASE_URL` | `tests/e2e` (build tag `e2e`) |
| `ROUTEVPN_E2E_MAILPIT_URL` | `tests/e2e` identity flows (Mailpit API, e.g. `http://127.0.0.1:8025`); they skip without it |
| `ROUTEVPN_E2E_ADMIN_EMAIL`, `ROUTEVPN_E2E_ADMIN_PASSWORD` | `tests/e2e` superadmin flow (account created with `admin create-superadmin`) |

## Nginx

Files in `configs/nginx/`:

| File | Mounted at | Contents |
|---|---|---|
| `nginx.conf` | `/etc/nginx/nginx.conf` | Main config: JSON access log (no query strings), rate-limit zones (20 r/s per IP, 5 r/s per IP for `/api/v1/auth/`, 50 conns per IP), body limit 1 MiB, timeouts, upstream `api:8080` |
| `site-http.conf` | `/etc/nginx/conf.d/default.conf` (dev) | HTTP server on 8080 |
| `site-https.conf` | `/etc/nginx/conf.d/default.conf` (prod) | 8080 → HTTPS redirect, TLS server on 8443, HSTS |
| `locations.conf` | `/etc/nginx/snippets/routevpn-locations.conf` | Hides `/readyz` and `/metrics`. Rate limits. JSON 429/413/503 errors. |
| `proxy.conf` | `/etc/nginx/snippets/routevpn-proxy.conf` | Proxy headers (overwrites `X-Forwarded-For`, sets `X-Request-ID`), timeouts |

If a CDN or load balancer sits in front of Nginx, switch to the `realip`
module with that LB's address ranges. Otherwise every client appears as the LB.
