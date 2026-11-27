# Configuration Reference

All configuration is read from environment variables
([ADR-0005](../architecture/architecture-decisions/0005-configuration-via-environment-and-secret-files.md)).
Source of truth: `internal/platform/config/config.go` (node gateway:
`internal/platform/config/nodegw.go`). **Update this page in the same
change as any variable.**

- Durations use Go syntax (`500ms`, `30s`, `5m`, `720h`). Out-of-range values are rejected.
- Variables marked 🔑 are secrets. Each also accepts `<NAME>_FILE` (a path).
  Setting both is an error, and a trailing newline in the file is trimmed.
- Invalid configuration: the process logs every problem and exits with code 2.
- *Applies to:* A = api, W = worker, G = node gateway (`cmd/nodegw`), M = migrate, C = admin CLI (`cmd/admin`).

## Common

| Variable | Default | Range / values | Applies to | Description |
|---|---|---|---|---|
| `APP_ENV` | `development` | development, test, staging, production | A W G M C | Enables production validation rules |
| `LOG_LEVEL` | `info` | debug, info, warn, error | A W G M C | Minimum log level |
| `DATABASE_URL` 🔑 | — (**required**) | `postgres://` or `postgresql://` URL | A W G M C | PostgreSQL connection. `migrate` connects as the owner; the other processes connect as the least-privileged application role ([ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md)). **Since Phase 7, production requires `sslmode=verify-full` or `verify-ca`** (with `sslrootcert=/path/ca.crt`), unless `DATABASE_ALLOW_INSECURE=true`. `disable`, `allow`, `prefer`, `require` and an unset `sslmode` do not verify the server. |
| `DATABASE_ALLOW_INSECURE` | `false` | bool | A W G M C | Explicitly accept a connection that does not verify the server in production (a database on the same host or a private network only) |
| `DATABASE_ALLOW_PRIVILEGED_ROLE` | `false` | bool | A W G C | Phase 7. A service whose connection role is a superuser, owns the schema, or can create roles or databases is **refused in production** (warned elsewhere). Set to `true` only for a deliberate exception. |
| `DATABASE_APP_USER` | — | lower-case role name (`[a-z_][a-z0-9_]*`, ≤ 63), not `routevpn_app` | M | Phase 7. When set, `migrate up` creates or updates this login role as a member of `routevpn_app`, the role the services use. It needs CREATEROLE. |
| `DATABASE_APP_PASSWORD` 🔑 | — | ≥ 16 characters; required with `DATABASE_APP_USER` | M | The application role's password. It is sent to PostgreSQL as a SCRAM-SHA-256 verifier, never in plaintext. |
| `DATABASE_MAX_CONNS` | `20` | 1–1000 | A W G C | Pool maximum |
| `DATABASE_MIN_CONNS` | `2` | 0–1000, ≤ max | A W G C | Pool minimum |
| `DATABASE_MAX_CONN_LIFETIME` | `1h` | 1m–24h | A W G C | Connection recycling (±10% jitter) |
| `DATABASE_MAX_CONN_IDLE_TIME` | `15m` | 1s–24h | A W G C | Idle connection close |
| `DATABASE_HEALTH_CHECK_PERIOD` | `30s` | 1s–1h | A W G C | Pool background health check |
| `DATABASE_CONNECT_TIMEOUT` | `5s` | 100ms–1m | A W G C | Per-connection dial timeout |
| `DATABASE_STATEMENT_TIMEOUT` | `30s` | 0–1h (0 = none) | A W G C | Server-side `statement_timeout` per connection. Not applied to migrations. |
| `STARTUP_DEPENDENCY_TIMEOUT` | `60s` | 1s–30m | A W G M C | How long to wait for PostgreSQL/Valkey at startup before exiting |

## Ops listener (api, worker, node gateway)

| Variable | Default | Range | Description |
|---|---|---|---|
| `OPS_ADDR` | `:9091` | `[host]:port` | Internal listener: `/healthz`, `/readyz`, `/metrics`. Never expose publicly. Also used by the `healthcheck` subcommand. Must differ from `HTTP_ADDR` (api) and `NODEGW_GRPC_ADDR` (node gateway). |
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

The `VALKEY_*` variables are also loaded by the node gateway, with the same
defaults and rules (`VALKEY_PASSWORD` is required in production there too).

### VPN client configuration (API, Phase 5)

Deployment-wide values of the configuration handed to clients
([vpn-provisioning.md](../modules/vpn-provisioning.md#client-configuration)).
The engine parameters (server key, obfuscation) come from each node's
Agent, not from here.

| Variable | Default | Range | Description |
|---|---|---|---|
| `VPN_CLIENT_DNS` | `1.1.1.1,1.0.0.1` | 1–4 comma-separated IPv4 addresses | DNS servers inside the tunnel. IPv6 addresses are rejected: tunnels are IPv4-only. |
| `VPN_CLIENT_MTU` | `1280` | 1280–1420 | Client interface MTU. 1280 is safe on every path; raise it only with measurements. |
| `VPN_CLIENT_KEEPALIVE` | `25` | 0–120 seconds | `PersistentKeepalive`; 0 disables it. Keeps NAT mappings open on mobile networks. |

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
| `WORKER_QUEUES` | `default,provisioning` | comma-separated queue names | Queues this worker claims from. `provisioning` carries the `vpn.*` jobs (Phase 5); a deployment can run dedicated provisioning workers by giving the others `default` only. |
| `WORKER_CONCURRENCY` | `8` | 1–512 | Max concurrent job attempts |
| `WORKER_POLL_INTERVAL` | `1s` | 50ms–1m | Idle poll interval. A full batch re-polls immediately. |
| `WORKER_LEASE_GRACE` | `30s` | 1s–1h | Added to each job's timeout to form its lease |
| `WORKER_SHUTDOWN_TIMEOUT` | `30s` | 1s–1h | Wait for in-flight jobs before cancelling them. Keep Compose `stop_grace_period` above this + 10s. |
| `WORKER_REAPER_INTERVAL` | `15s` | 1s–1h | Lease recovery, retention and queue stats cadence |
| `WORKER_JOB_RETENTION` | `720h` (30 days) | 1h–87600h | Prune succeeded/cancelled jobs older than this. Dead jobs are kept. |
| `WORKER_BACKOFF_BASE` | `2s` | 10ms–1h, ≤ max | Retry delay base (doubles per attempt, 20% jitter) |
| `WORKER_BACKOFF_MAX` | `30m` | 1s–168h | Retry delay cap |

### Data retention (worker, Phase 7)

The hourly `data_retention` task deletes rows older than these windows, in
batches ([ADR-0023](../architecture/architecture-decisions/0023-data-retention.md)).
`0` keeps a table forever. The audit log, money ledgers, invoices, payments
and usage totals are never pruned.

| Variable | Default | Range | Deletes |
|---|---|---|---|
| `RETENTION_USAGE_LEDGER_DAYS` | `400` | 0 or 90–3650 | usage-ledger samples (daily and per-term totals stay) |
| `RETENTION_NOTIFICATIONS_DAYS` | `90` | 0 or 7–3650 | sent, failed and skipped notifications (never pending ones) |
| `RETENTION_PAYMENT_EVENTS_DAYS` | `30` | 0 or 7–3650 | processed webhook events |
| `RETENTION_VPN_SESSIONS_DAYS` | `180` | 0 or 7–3650 | ended VPN sessions |
| `RETENTION_PEER_EVENTS_DAYS` | `180` | 0 or 7–3650 | peer state history |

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

## Node gateway (`cmd/nodegw`)

The node gateway is the gRPC endpoint RouteVPN Agents dial for enrolment,
certificate renewal and heartbeats
([ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md),
[agent-protocol.md](../grpc/agent-protocol.md)). It is the only process that
holds the issuing CA key. Besides the variables below it loads the common
variables, `OPS_ADDR`, `READINESS_CHECK_TIMEOUT` and the `VALKEY_*`
variables. The PKI files are created with `admin pki`
([installation](installation.md#node-gateway-and-the-development-pki),
production: [pki.md](pki.md)).

| Variable | Default | Range / format | Description |
|---|---|---|---|
| `NODEGW_GRPC_ADDR` | `:9443` | `[host]:port`, ≠ `OPS_ADDR` | gRPC listener for Agents (TLS 1.3 only, mutual TLS). In Compose this is the container port; the host side is `NODEGW_BIND`:`NODEGW_PORT`. |
| `NODEGW_TLS_CERT_FILE` | — (**required**) | path to PEM: the server certificate first, then its intermediates | The gateway's server certificate chain. It must be readable at startup, valid for server authentication (EKU `serverAuth`) and unexpired. **Reloaded without a restart** (see below). Compose: `/run/secrets/nodegw_tls_cert`. |
| `NODEGW_TLS_KEY_FILE` | — (**required**) | path to the PEM private key | Key of the server certificate. Reloaded together with the certificate. Compose: `/run/secrets/nodegw_tls_key`. |
| `NODEGW_CLIENT_CA_FILE` | — (**required**) | path to a non-empty PEM bundle of CA certificates only | Trust bundle that node client certificates must chain to: the RouteVPN **root** CA certificate. Read at startup only. Compose: `/run/secrets/node_ca_bundle`. |
| `NODEGW_ISSUING_CA_CERT_FILE` | — (**required**) | path to PEM: the issuing CA certificate, then any further intermediates, **never the root** | The CA that signs node certificates. Read at startup only. Compose: `/run/secrets/node_issuing_ca_cert`. |
| `NODEGW_ISSUING_CA_KEY` 🔑 | — (**required**) | one PEM `PRIVATE KEY` block (PKCS#8), nothing after it | Private key of the issuing CA. Read at startup only. Compose sets `NODEGW_ISSUING_CA_KEY_FILE=/run/secrets/node_issuing_ca_key`. |
| `NODEGW_NODE_CERT_TTL` | `720h` (30 days) | 2h–2160h (90 days) | Lifetime of issued node client certificates, capped at the issuing CA's own expiry. Agents are told to renew at 2/3 of the lifetime; a renewal is accepted once half of it has elapsed. |
| `NODEGW_MIN_AGENT_VERSION` | `0.1.0` | semantic version `X.Y.Z` with an optional `-prerelease` | Oldest Agent version accepted by `RegisterNode` and `Heartbeat`; older Agents get `FailedPrecondition`. |
| `NODEGW_SHUTDOWN_TIMEOUT` | `20s` | 1s–10m | Wait for in-flight calls on shutdown, then close the remaining connections. Keep Compose `stop_grace_period` (30 s) above this plus `NODEGW_DRAIN_DELAY`. |
| `NODEGW_DRAIN_DELAY` | `0s` | 0–5m | After SIGTERM, report `draining` on `/readyz` for this long before stopping the gRPC server. The production override sets `5s`. |

`NODEGW_CLIENT_CA_FILE` and `NODEGW_ISSUING_CA_CERT_FILE` are plain paths
(there is no inline variant). The issuing CA key is a secret like the others:
set `NODEGW_ISSUING_CA_KEY` *or* `NODEGW_ISSUING_CA_KEY_FILE`, not both.

### Startup checks

Configuration errors exit with code 2, like every process. After the
configuration loads, the gateway refuses to start (logs `process failed`,
exit code 1) when:

- the issuing CA certificate is not a CA allowed to sign certificates
  (`pki: invalid issuing CA: the first certificate is not a signing CA`);
- the issuing CA certificate is self-signed, i.e. a root
  (`pki: invalid issuing CA: a root CA must not be online; use an intermediate`);
- the issuing CA key does not match its certificate
  (`pki: invalid issuing CA: the private key does not match the certificate`);
- the issuing CA's subject is longer than 500 characters (it is stored with
  every issued certificate);
- the trust bundle contains a certificate that is not a CA;
- the issuing CA does not chain to the trust bundle, or is expired
  (`issuing CA does not chain to the node client CA bundle: …`), since every
  certificate it issued would then be refused at the TLS handshake;
- the server certificate is expired, not valid for server authentication, or
  does not match its key (`gateway TLS certificate: …`);
- the database schema is older than the binary (as for the worker), or
  PostgreSQL/Valkey are unreachable within `STARTUP_DEPENDENCY_TIMEOUT`.

### What is reloaded, and when

| Material | Reloaded | How to change it |
|---|---|---|
| Server certificate and key (`NODEGW_TLS_CERT_FILE`, `NODEGW_TLS_KEY_FILE`) | Yes. On a new TLS handshake, at most every 30 s, the gateway compares both files' modification times and re-reads them when either changed. A pair that does not load (mismatched, expired, wrong EKU, half written) is logged (`gateway TLS certificate reload failed; keeping the previous one`) and the previous certificate stays in use; it is retried at the next check. | Overwrite the files **in place**, or restart `nodegw` ([deployment.md](deployment.md#rotating-the-gateway-tls-certificate)) |
| Trust bundle, issuing CA certificate and key | No, read at startup only | Replace the files, then restart `nodegw` ([pki.md](pki.md)) |

Docker Compose file secrets are bind mounts of a single file. Replacing the
file by renaming a new one over it (`mv`, `install`, most editors' "safe
save") creates a new inode that the running container **does not see**: it
keeps the old file. Write the new content into the existing file
(`cat new.crt > server.crt`, `cp new.crt server.crt`) or restart the
container, which mounts the path again.

The root CA key is never mounted into any container; only its certificate
(the trust bundle) is.

### Fixed limits (not configurable)

| Limit | Value |
|---|---|
| TLS | 1.3 only, ALPN `h2`. A client certificate is optional at the handshake but, when presented, must chain to the trust bundle. Every method except `RegisterNode` requires one. |
| Message size | 4 MiB, both directions |
| Concurrent streams per connection | 64 |
| Connection (handshake) timeout | 10 s |
| Keepalive | the server pings after 30 s without activity and closes the connection if there is no answer within 10 s; clients may ping at most every 10 s (also without active calls) |
| Connection age | connections are closed gracefully after 1 h (30 s grace), so Agents reconnect and spread across gateway replicas |
| Per-call timeout | 10 s |
| Enrolment rate limit | `RegisterNode`: 10 attempts per minute per source address (IPv6: per /64), counted in Valkey (rule `nodegw.register.ip`). **Fails closed**: if Valkey is unavailable, enrolment returns `Unavailable`. |
| Heartbeat interval | 15 s (sent to Agents); 3 missed heartbeats (45 s) make a node unhealthy, 3 consecutive good heartbeats make it healthy again ([nodes.md](../modules/nodes.md)) |
| Streaming calls | refused with `Unimplemented` (none exist in protocol v1 yet) |

## Compose-only variables (`.env`)

Read by `compose.yaml`, not by the binaries: `POSTGRES_USER` and
`POSTGRES_PASSWORD` 🔑 (the owner, used by `migrate` only; URL-safe),
`POSTGRES_APP_USER` (default `routevpn_app_user`) and `POSTGRES_APP_PASSWORD` 🔑
(the application role the services connect as, provisioned by `migrate`;
URL-safe, ≥ 16 characters; `scripts/gen-dev-env.sh` adds both to an existing
`.env`), `POSTGRES_DB`,
`POSTGRES_HOST_PORT`, `DATABASE_SSLMODE`, `VALKEY_HOST_PORT`,
`VALKEY_MAXMEMORY`, `HTTP_BIND`, `HTTP_PORT`, `PUBLIC_BIND` (production
override), `TLS_CERT_DIR` (production), `ROUTEVPN_IMAGE`, `VERSION`,
`COMMIT`, `BUILD_TIME`, `PROMETHEUS_PORT`, `PROMETHEUS_RETENTION`,
`GRAFANA_PORT`, `GRAFANA_ADMIN_USER`, `GRAFANA_ADMIN_PASSWORD` 🔑,
`SECRETS_DIR` (directory holding `jwt_private_key.pem` and
`totp_encryption_key`, default `./secrets`), `MAILPIT_UI_PORT` (loopback port
of the Mailpit web UI, default `8025`), `MAILPIT_SMTP_PORT` (loopback SMTP
port of Mailpit, default `1025`; Mailpit is disabled in production),
`NODEGW_BIND` (host interface the node gateway's gRPC port is published on:
`127.0.0.1` in `compose.yaml`, `0.0.0.0` in the production override),
`NODEGW_PORT` (host port, default `9443`). See `.env.example`.

`NODEGW_NODE_CERT_TTL` and `NODEGW_MIN_AGENT_VERSION` in `.env` are passed
through to the gateway. Its PKI files are Compose secrets under
`${SECRETS_DIR:-./secrets}/pki`:

| Compose secret | Host file | Variable in the container |
|---|---|---|
| `node_ca_bundle` | `pki/root/root.crt` | `NODEGW_CLIENT_CA_FILE` |
| `node_issuing_ca_cert` | `pki/issuing/issuing.crt` | `NODEGW_ISSUING_CA_CERT_FILE` |
| `node_issuing_ca_key` | `pki/issuing/issuing.key` | `NODEGW_ISSUING_CA_KEY_FILE` |
| `nodegw_tls_cert` | `pki/nodegw/server.crt` | `NODEGW_TLS_CERT_FILE` |
| `nodegw_tls_key` | `pki/nodegw/server.key` | `NODEGW_TLS_KEY_FILE` |

`pki/root/root.key` is not referenced by any Compose file. In production it
must not be on the host at all ([pki.md](pki.md)).

## Test-only variables

| Variable | Used by |
|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | Integration tests (needs `CREATE DATABASE` permission) |
| `ROUTEVPN_TEST_VALKEY_ADDR`, `ROUTEVPN_TEST_VALKEY_PASSWORD` | Valkey integration tests |
| `ROUTEVPN_E2E_BASE_URL` | `tests/e2e` (build tag `e2e`) |
| `ROUTEVPN_E2E_MAILPIT_URL` | `tests/e2e` identity flows (Mailpit API, e.g. `http://127.0.0.1:8025`); they skip without it |
| `ROUTEVPN_E2E_ADMIN_EMAIL`, `ROUTEVPN_E2E_ADMIN_PASSWORD` | `tests/e2e` superadmin flow (account created with `admin create-superadmin`) |
| `ROUTEVPN_E2E_PROMETHEUS_URL`, `ROUTEVPN_E2E_GRAFANA_URL`, `ROUTEVPN_E2E_GRAFANA_PASSWORD` | `tests/e2e` `TestDashboardQueries` (stack with `--profile observability`); it skips without the Prometheus URL |
| `LOAD_ADMIN_EMAIL`, `LOAD_ADMIN_PASSWORD`, `LOAD_USERS`, `LOAD_NODES`, `DURATION`, `READ_RATE`, `AUTH_RATE` | `tests/load/run.sh` ([load-testing.md](../testing/load-testing.md)) |
| `ROUTEVPN_E2E_NODEGW_ADDR`, `ROUTEVPN_E2E_NODE_CA_FILE` | `tests/e2e` node enrolment and heartbeat flow: the gateway's `host:port` and the root CA certificate the test client trusts (`make e2e` defaults: `127.0.0.1:9443` and the absolute path of `secrets/pki/root/root.crt`, since `go test` runs in `tests/e2e`); it skips without them |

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
