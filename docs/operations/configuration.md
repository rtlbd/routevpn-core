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
| `DATABASE_MAX_CONNS` | `20` | 1–1000 | A W G C | Pool maximum. In the worker, at most a quarter of it (at least 1) runs periodic tasks at once, each holding about two connections (its advisory lock and its work); the rest stays free for jobs and readiness |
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

## Audit log

| Variable | Default | Range / values | Applies to | Description |
|---|---|---|---|---|
| `AUDIT_RECORD_LOCATION` | `false` | bool | A W G C | [ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md) §4. `false`: new audit records are written in hash version 1 with `client_country` and `client_city` NULL, exactly the form of the release before ADR-0049, so rolling back to such a release keeps its chain verifier working. `true`: new records are hash version 2 and carry the country and city Cloudflare reported (never for a request through a node). The verifier of this release understands both versions, and the setting can be turned off again at any time (new records go back to version 1). Sessions, devices and the connect history record the location whatever the value. Set the **same value on every API, worker and node gateway replica and for the admin CLI**; Compose passes it from `.env` to all of them. Test: `TestRecordLocationFlag` (`internal/audit`), `TestAuditRecordLocation` (`internal/platform/config`). |

Turn it on only once the release with ADR-0049 is deployed everywhere and
stable, that is, once a rollback to an earlier release is no longer
expected. After that, a release before ADR-0049 does not know hash
version 2: its `admin audit-verify` (and the `routevpn_audit_chain_intact` metric)
reports the chain **broken at the first version-2 record**. The records are
not damaged; the chain verifies again with this release or a later one.
To roll back anyway, set it to `false` first and accept that the older
release reports the existing version-2 records as broken.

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
| `HTTP_TRUSTED_PROXIES` | *(empty)* | comma-separated IPs/CIDRs | Peers whose `X-Forwarded-For` is honoured. Empty means the TCP peer is the client. The development compose stack sets the Docker private ranges. **Production** refuses ranges wider than /24 (IPv4) or /64 (IPv6), and `deployments/compose.production.yaml` sets it to `EDGE_SUBNET`. |
| `EDGE_SUBNET` | `172.31.254.0/27` | IPv4 CIDR, at most /24 | Compose variable, production override only: the fixed subnet of the `edge` network (Nginx and the API only), and the API's `HTTP_TRUSTED_PROXIES`. Change it if it overlaps a network of the host. |
| `HTTP_CORS_ALLOWED_ORIGINS` | *(empty = CORS off)* | comma-separated `scheme://host[:port]` | Exact origins. `*` is rejected. Production requires `https`. |
| `HTTP_HSTS_ENABLED` | `false` | bool | Have the API emit HSTS (normally Nginx does) |
| `VALKEY_ADDRS` | `localhost:6379` | comma-separated host:port | Valkey address(es). With `VALKEY_SENTINEL_MASTER` set, the **Sentinel** addresses instead. |
| `VALKEY_USERNAME` | *(empty)* | | ACL user |
| `VALKEY_PASSWORD` 🔑 | *(empty)* | | **Required in production** |
| `VALKEY_DB` | `0` | 0–15 | Logical DB |
| `VALKEY_TLS_ENABLED` | `false` | bool | TLS 1.2+ to Valkey |
| `VALKEY_TLS_SERVER_NAME` | *(empty)* | | SNI / verification name |
| `VALKEY_DIAL_TIMEOUT` | `5s` | 100ms–1m | Dial timeout (to Valkey and to the Sentinels) |
| `VALKEY_SENTINEL_MASTER` | *(empty = no Sentinel)* | 1–64 letters, digits, `.`, `_` or `-` | Phase 8. Name of the Sentinel master set. When set, the client asks the Sentinels in `VALKEY_ADDRS` for the current primary and follows failovers (see below). |
| `VALKEY_SENTINEL_USERNAME` | *(empty)* | requires `VALKEY_SENTINEL_MASTER` | Phase 8. ACL user for the **Sentinels**. `VALKEY_USERNAME` stays the user for Valkey itself. |
| `VALKEY_SENTINEL_PASSWORD` 🔑 | *(empty)* | requires `VALKEY_SENTINEL_MASTER` | Phase 8. Password for the Sentinels. `VALKEY_PASSWORD` stays the password for Valkey itself. |

The `VALKEY_*` variables are also loaded by the node gateway, with the same
defaults and rules (`VALKEY_PASSWORD` is required in production there too).

**Sentinel mode** (Phase 8). With `VALKEY_SENTINEL_MASTER` set, `VALKEY_ADDRS`
lists the Sentinels. The client follows the Sentinels' failover events and
also re-checks which server is the primary every 5 s, so a missed event does
not leave it on a demoted primary. `VALKEY_TLS_*` applies to both the
Sentinels and Valkey. Setting `VALKEY_SENTINEL_USERNAME` or
`VALKEY_SENTINEL_PASSWORD` without `VALKEY_SENTINEL_MASTER` is a
configuration error. The HA overlay (`compose.ha.yaml`) sets all three for
the API and the node gateway
([high-availability.md](high-availability.md)). Tests:
`TestValkeySentinelSettings` (config) and `TestClientOptionSentinel`
(`internal/platform/cache`).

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

### Fleet-wide installations (API and worker, ADR-0048 Phase 3)

Fleet installations give a device one peer on every eligible fleet node,
with a stable fleet address
([ipam.md](../modules/ipam.md#fleet-addresses),
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)).
The IPv4 fleet range is fixed at `10.200.0.0/16` (65,532 usable
addresses; the Agent hard-codes it) and is not configurable. Set the same
values on every API and worker replica; Compose passes both from `.env` to
the `api` and `worker` services.

| Variable | Default | Range | Applies to | Description |
|---|---|---|---|---|
| `VPN_FLEET_MODE` | `off` | `off`, `staff`, `all` (case-insensitive) | A W | Rollout switch (ADR-0048 Phase 3). `off`: no fleet installation is written, no fleet address is allocated, Connect places session peers as before and profile requests are refused; the worker's `vpn_fleet_reconcile` revokes existing installations with reason `fleet_disabled` (priority 0), at most 4,096 per node and minute: this is the rollback. `staff`: only the devices of accounts that hold at least one permission (staff); other accounts' installations are revoked the same way. `all`: every eligible device. The API (Connect, profile) and the worker (reconciler, renewal sweep, device jobs) read it: set the same value on both. Keep it `off` until every API and worker replica runs a release that reads fleet installations: an older release cannot read a peer without a per-node pool. Test: `TestFleetModesMatchConfig`, `TestFleetReconcileCreatesAndGates` (`internal/provisioning`), `TestConnectFleetBranch` (`internal/vpn`). |
| `VPN_FLEET_ADDRESSES_PER_USER` | `0` | integer 0–1000 | A | Cap of live fleet addresses per account and family (ADR-0048 decision 53, security review S3). `0`: the account's plan device limit. A fleet connect is the only place that allocates an address; over the cap it takes the session path (503 for `scope=fleet`) and `routevpn_vpn_fleet_address_limited_total` counts it. Addresses of revoked devices count until released. Only the API reads it. Test: `TestFleetSettings` (`internal/platform/config`), `TestFleetConnectAddressCap` (`internal/vpn`), `TestFleetAddressCap` (`internal/ipam`). |
| `VPN_FLEET_IPV6_CIDR` | *(empty)* | a unique local IPv6 `/64` inside `fd00::/8`, written as its network address | A W | The deployment's IPv6 fleet range (RFC 4193). Generate it **once** with `admin fleet-ula`, which prints a random `fdXX:XXXX:XXXX::/64` and needs no database. The API stores it in `vpn_fleet_pools` at its first start with it set, and afterwards **refuses to start** if the value differs (the stored range never changes; nodes hold addresses from it). Empty: no IPv6 fleet addresses are allocated. IPv6 fleet installs stay disabled until the Debian 13 verification even when it is set. Test: `TestFleetSettings` (`internal/platform/config`), `TestFleetIPv6Pool` (`internal/ipam`). |

**Start-up check (API).** The API refuses to start, naming the conflict,
when a fleet range overlaps `NODE_SETUP_POOL_SUPERNET` or a per-node pool of
a node that does not report the `awg` engine backend (a 3x-ui node; pools of
decommissioned nodes are ignored). Pools of awg nodes are ignored because
their engine subnets lie inside the fleet range by design and pools with
history cannot be deleted. Renumber a conflicting 3x-ui pool (drain the
node, then change its prefix) before upgrading. Creating or changing a
per-node pool is refused the same way, and a fleet node (one that reports
`fleet_address.v1` with the `awg` backend) gets no per-node pool at all.

### Mobile app (API, ADR-0031 amendment of 2026-12-12)

Served by `GET /api/v1/app/config?platform=android` (public), so the app
can ask the user to update. Unset values are `0` and `null`.

The links and texts the same endpoint serves (renew, support, FAQ, privacy
policy, terms, website, tagline, company) are **not** settings: they are
stored in the database and changed by administrators with
`PUT /api/v1/admin/app-info` (permission `app:write`), so no restart or
redeploy is needed ([app-info.md](../modules/app-info.md), ADR-0038). So
are the FAQ, privacy policy and terms (`PUT /api/v1/admin/app-pages/{page}`,
ADR-0053); once one is written, the matching link is its page on the first
of `WEBAUTHN_RP_ORIGINS`, if that is `https`.

| Variable | Default | Range | Description |
|---|---|---|---|
| `APP_ANDROID_MIN_VERSION_CODE` | `0` | 0–2100000000 | The oldest Android `versionCode` that may still be used; older apps must update. 0: none. |
| `APP_ANDROID_LATEST_VERSION_CODE` | `0` | 0–2100000000, and not below the minimum unless 0 | The newest released `versionCode`; older apps may offer an update. 0: not announced. |
| `APP_ANDROID_UPDATE_URL` | *(empty)* | absolute `https` URL without credentials | Where the app sends the user to update (store page or APK). Empty: `null`. |

### Auto placement (API, ADR-0040)

How the scheduler places a connect that asks for "auto" (`region_code`
absent, empty or `auto`) and when a connect moves a device off its node
([scheduler.md](../modules/scheduler.md), ADR-0040). Only the API places
peers, so only the API reads these. The scheduler validates them again at
start; an invalid value stops the process. `compose.yaml` passes them from
`.env` to the `api` service (with the defaults below; `.env.example` lists
them), and the API logs the mode it runs at start.

| Variable | Default | Range | Description |
|---|---|---|---|
| `SCHEDULER_AUTO_MODE` | `legacy` | `legacy`, `shadow`, `geo` (any case) | `legacy`: the placement from before ADR-0040 (eligibility, then free share). `shadow`: the same placement, and the API also computes the `geo` choice and records only aggregates (`routevpn_scheduler_shadow_total`, `routevpn_scheduler_shadow_rtt_saved_ms`; [monitoring.md](../modules/monitoring.md#scheduler-auto-placement)). `geo`: nearest regions first (from the client's Cloudflare location headers), then node load and probe results; a connect may move a device whose node is clearly worse. Since ADR-0048 decision 56 it also applies to Auto connects answered from the fleet (`VPN_FLEET_MODE`): `shadow` records `routevpn_scheduler_fleet_shadow_total` and `…_fleet_shadow_rtt_saved_ms`, and `geo` chooses the fleet node by the same rules. Roll out as `legacy` → `shadow` → `geo`. Test: `TestPlaceFleet*` (`internal/scheduler`), `TestConnectFleetAutoGeo` (`internal/vpn`). |
| `SCHEDULER_NEAR_BAND_MS` | `30` | 1–1000 (milliseconds) | Regions whose estimated round trip is within this of the nearest region's are treated as equally near. A region counts by its nearest node that can take the peer (eligible, within the limits below and, while another node passes its probe, not failing it), so the band starts at the nearest region with such a node. |
| `SCHEDULER_MOVE_RTT_MS` | `80` | 1–1000 (milliseconds), at least `SCHEDULER_NEAR_BAND_MS` | A connect (auto, location known) moves a device whose node's region is estimated more than this farther than the best region. Each move resets the sessions on two inbounds for about 15 s (ADR-0028), so keep it well above the near band. |
| `SCHEDULER_CPU_MAX` | `95` | above 0, at most 100 (percent) | In `geo` mode, nodes whose smoothed CPU use is above this are excluded, and a device on one moves at its next connect if another node can take it. Above 70 % a node is already weighted down. |
| `SCHEDULER_MEMORY_MAX` | `0.95` | above 0, at most 1 (share) | The same for the share of memory in use (weighted down above 0.85). |
| `SCHEDULER_UPLINK_MAX` | `0.90` | above 0, at most 1 (share of `bandwidth_mbps`) | The same for the smoothed uplink use (weighted down above 0.6). |

The limits never cause `no_server_available`: when they exclude every
eligible node, the scheduler places as `legacy` would and counts
`routevpn_scheduler_limits_relaxed_total`. Load figures older than 90
seconds (a node whose heartbeats go through a gateway from before
ADR-0040) count as no data: the node is neither excluded nor weighted
down. The location headers come from Cloudflare
([certificate-management.md](../security/certificate-management.md#visitor-location-headers-adr-0040));
without them the location is unknown, so `geo` cannot prefer nearby
regions and chooses among all regions by load and health only (and
`shadow` records nothing).

### One-command node setup (API, ADR-0030)

The setup endpoints ([node-setup.md](node-setup.md),
[nodes.md](../modules/nodes.md#one-command-setup)) answer 503 until
`PUBLIC_URL`, the gateway address, the CA file and an Agent release are in
place.

| Variable | Default | Range | Description |
|---|---|---|---|
| `PUBLIC_URL` | *(empty)* | absolute `http(s)` URL without credentials, query or fragment; `https` in production | The Core's public base URL. The setup command downloads its script from it, and the worker's probe fetches `PUBLIC_URL/healthz` by default. Resellers with API access see it, with `/api/v1`, as the address for their programs (ADR-0052). Empty disables the setup. In production, the external API: `https://API_HOST` (ADR-0036). |
| `NODE_SETUP_GATEWAY` | `PUBLIC_URL`'s host and `NODEGW_PORT` | `host:port` | Where Agents dial the node gateway. **Behind Cloudflare (ADR-0036) set it**: `PUBLIC_URL`'s host is proxied, and the gateway's mTLS on 9443 cannot pass Cloudflare; use a DNS-only (grey cloud) name. |
| `NODEGW_PORT` | `9443` | 1–65535 | Read by the API only to build the default gateway address. |
| `NODE_SETUP_GATEWAY_SERVER_NAME` | *(empty)* | DNS name | The name in the gateway's certificate, when it is not the gateway address's host. |
| `NODE_SETUP_GATEWAY_CERT_FILE` | *(empty)* | file | The gateway's server certificate (public, never its key). If set, the setup answers 503 while the certificate does not hold `NODE_SETUP_GATEWAY_SERVER_NAME` (or else `NODE_SETUP_GATEWAY`'s host) or is outside its validity, and the API logs the reason at start. Compose: the `nodegw_tls_cert` secret. |
| `NODE_SETUP_CA_FILE` | *(empty)* | file | The RouteVPN root CA certificate (public). Only its `CERTIFICATE` blocks reach the script. Compose: the `node_ca_bundle` secret. |
| `NODE_SETUP_AGENT_DIR` | *(empty)* | directory | One Agent release: `SHA256SUMS`, `install.sh`, `routevpn-agent.service`, `routevpn-agent-linux-amd64`, `routevpn-agent-linux-arm64`; for fleet setups (`kind: fleet`, Agent v0.3.1 or later, checked through `VERSION` when present) also `amneziawg-go-linux-amd64`, `amneziawg-go-linux-arm64`, `routevpn-awg@.service`, `routevpn-netbase.service`, `routevpn-awg-helper.sh`, `routevpn-awg.tmpfiles.conf` (without them fleet setups answer 503 and the API logs `fleet node setup is unavailable` at start). Compose mounts `AGENT_RELEASE_DIR` there read-only; `make up` fills it from `AGENT_RELEASE_IMAGE` ([deployment.md](deployment.md#agent-release)), or use `scripts/fetch-agent-release.sh`. |
| `NODE_SETUP_POOL_SUPERNET` | `10.64.0.0/10` | IPv4, `/16` or larger, inside RFC 1918 or `100.64.0.0/10` | Where each new node's `/16` is chosen ([ipam.md](../modules/ipam.md#automatic-pools)). |

## Authentication (API)

Loaded by `cmd/api`; `cmd/worker` also loads `AUTH_TOTP_ENCRYPTION_KEY`
(ADR-0035). There are no production-only rules in this section; the two keys
are required in every environment.

| Variable | Default | Range / format | Description |
|---|---|---|---|
| `AUTH_JWT_PRIVATE_KEY` 🔑 | — (**required**) | One PEM `PRIVATE KEY` block (PKCS#8), Ed25519, nothing after it | Signs access tokens (JWT, EdDSA). Its `kid` is derived from the public key. Compose sets `AUTH_JWT_PRIVATE_KEY_FILE=/run/secrets/jwt_private_key`. |
| `AUTH_JWT_PREVIOUS_PUBLIC_KEYS` | *(empty)* | One or more concatenated PEM `PUBLIC KEY` blocks (PKIX / SubjectPublicKeyInfo), each Ed25519. Any other block type or trailing data is rejected. | Public keys that still **verify** (never sign) access tokens after a key rotation. Also accepts `AUTH_JWT_PREVIOUS_PUBLIC_KEYS_FILE` (not secret, but read like one). Not set by `compose.yaml`. |
| `AUTH_TOTP_ENCRYPTION_KEY` 🔑 | — (**required**) | Standard base64 (with padding) of exactly 32 bytes | AES-256-GCM key for TOTP secrets at rest. Since ADR-0031 it also keys the stored hashes of scratch card numbers (through HKDF): losing it makes every unused card unusable. Since ADR-0034 it also seals the private keys the Core generates for devices: losing it means those devices need a new configuration. Since ADR-0035 it also seals the server private keys of Core-managed VPN engines, so the **worker** needs it too (same value): losing it means a reinstalled node can no longer get its old key back. Since ADR-0042 it also seals the secret keys of the dashboard's backup destinations and a restore's age identity; the backup runner on the database host reads the same key file ([backup-restore.md](backup-restore.md#the-backup-runner)): losing it means entering the destinations' keys again. Since ADR-0045 it also keys the idempotency store's request hashes (through HKDF): after a change, a retry with an `Idempotency-Key` used before is refused as a different request for up to 24 hours. Compose sets `AUTH_TOTP_ENCRYPTION_KEY_FILE=/run/secrets/totp_encryption_key` for the API and the worker. Rotate it with `admin rotate-totp-key` ([key-rotation.md](key-rotation.md)). |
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

### Passkeys (API, ADR-0043)

The relying party of passkeys (WebAuthn). Loaded by `cmd/api` only. Outside
production the defaults below apply; in **production** `WEBAUTHN_RP_ID` and
`WEBAUTHN_RP_ORIGINS` are required, and `deployments/compose.production.yaml`
sets them from `APP_HOST` (`WEBAUTHN_RP_ID=${APP_HOST}`,
`WEBAUTHN_RP_ORIGINS=https://${APP_HOST}`).

| Variable | Default | Range / format | Description |
|---|---|---|---|
| `WEBAUTHN_RP_ID` | `localhost` (outside production); **required** in production | A DNS host name, lower-cased on load: letters, digits, `-` and `.`; no scheme, port, path or IP address | The host name passkeys belong to. A passkey works on this host and its subdomains only, so **changing it later makes every registered passkey unusable** (users sign in with their password or card and add a new one). |
| `WEBAUTHN_RP_ORIGINS` | `http://localhost:8080,http://localhost:5173` (outside production); **required** in production | Comma-separated bare origins (`scheme://host[:port]`, a trailing `/` is dropped); `https` in production; each origin's host is `WEBAUTHN_RP_ID` or a subdomain of it (checked in every environment) | The origins the dashboard is served from; the browser reports the origin in every ceremony and anything else is refused. The defaults are the development edge (`make dev-up`) and the Vite dev server. |
| `WEBAUTHN_RP_NAME` | `RouteVPN` | 1–64 bytes, one line | The name authenticators show next to the account. |

Ceremonies wait in Valkey for 5 minutes (`pk:ceremony:*`, safe to lose). The
limits are fixed: 10 passkeys per account; sign-in options 20 per minute and
sign-in attempts 10 per minute per client IP; adding (options) and removing a
passkey share 10 per 15 minutes per account; an authenticator response of at
most 16 KiB.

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
equivalent: only one key is configured, so replacing it alone makes the
stored TOTP secrets undecryptable and every scratch card unusable. Rotate it
with `admin rotate-totp-key`, which re-encrypts that data with the API
stopped: [key-rotation.md](key-rotation.md).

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
| `AUTH_TOTP_ENCRYPTION_KEY` 🔑 | — (**required**) | as for the API | The same key as the API's: seals the server keys of Core-managed engines and derives the engine-key export key (ADR-0035, [engine-settings.md](../modules/engine-settings.md)); also seals the private keys of the connection probe's peers (ADR-0039). |
| `VPN_PEER_IDLE_TTL` | `24h` | 1h–2160h | How long a peer may stay unused. A peer with neither a connect through the API nor a handshake reported by its node for this long is removed from the node (revoked with reason `idle` by `vpn_idle_peer_sweep`; a disconnect does not remove peers, ADR-0028). **A configuration the customer saved as a QR code or a file (ADR-0034) stops working then, for good:** the customer has to sign in, make a new configuration and import it again. Until then the peer keeps its address and counts against the node's `max_peers`, so size the address pools for the value. Which peers the sweep looks at, and what does not count as idle time: [vpn-provisioning.md](../modules/vpn-provisioning.md#idle-sweep-vpn_idle_peer_sweep). `compose.yaml` passes the value of `.env` to the worker, the only process that reads it; `24h` is the default of the code, and a production host made by `scripts/bootstrap-server.sh` gets `VPN_PEER_IDLE_TTL=720h` (30 days) in its `.env`. The sweep finds handshakes in ended sessions, so the worker refuses to start when `RETENTION_VPN_SESSIONS_DAYS` is on (greater than 0) and shorter than this value; the default retention (180 days) covers every allowed value. |

### Connection probe (worker, ADR-0030, ADR-0039)

| Variable | Default | Range | Description |
|---|---|---|---|
| `NODE_PROBE_URL` | `PUBLIC_URL` + `/healthz` | absolute `http(s)` URL without credentials | Fetched through the probe's tunnel. Any HTTP answer passes. Empty (and no `PUBLIC_URL`) disables the probe: nodes set up with auto-enable then stay disabled. |
| `NODE_PROBE_HANDSHAKE_TIMEOUT` | `30s` | 2s–5m | Wait for the tunnel's handshake |
| `NODE_PROBE_TRAFFIC_TIMEOUT` | `45s` | 1s–5m | Wait for the HTTP answer through the tunnel; a refused or failed request is repeated every second until then. 3x-ui starts an AmneziaWG inbound's data path up to 30 s after its first client, so keep it above that. |
| `NODE_PROBE_INTERVAL` | `15s` | 1s–1h | Pause between the worker's runs that look for nodes to probe. It does not limit a run: each probe has its own limit (the two timeouts above + 50 s) |
| `NODE_PROBE_EVERY` | `30m` | `0` or 5m–24h | How often each enabled node with an installed probe peer is probed again (the routine probe, ADR-0039). Two failures in a row mark its tunnel as failing (`RouteVPNNodeTunnelFailing`). `0` turns the routine probe off; new and requested probes still run. |

### Data retention (worker, Phase 7)

The hourly `data_retention` task deletes rows older than these windows, in
batches ([ADR-0023](../architecture/architecture-decisions/0023-data-retention.md)).
`0` keeps a table forever, except where the range says otherwise. The audit log, money ledgers, invoices, payments
and usage totals are never pruned. `compose.yaml` passes each of these
from `.env` to the worker, the only process that prunes, with the code's
default when it is unset.

| Variable | Default | Range | Deletes |
|---|---|---|---|
| `RETENTION_USAGE_LEDGER_DAYS` | `400` | 0 or 90–3650 | usage-ledger samples (daily and per-term totals stay) |
| `RETENTION_NOTIFICATIONS_DAYS` | `90` | 0 or 7–3650 | sent, failed and skipped notifications (never pending ones) |
| `RETENTION_PAYMENT_EVENTS_DAYS` | `30` | 0 or 7–3650 | processed webhook events |
| `RETENTION_VPN_SESSIONS_DAYS` | `180` | 0 or 7–3650 | ended VPN sessions. When on, it must cover `VPN_PEER_IDLE_TTL` (days × 24 h ≥ the TTL), or the worker refuses to start: the idle sweep reads handshakes from these sessions, and deleting them earlier would revoke peers in use as idle. |
| `RETENTION_PEER_EVENTS_DAYS` | `180` | 0 or 7–3650 | peer state history |
| `RETENTION_NODE_CHANGES_DAYS` | `7` | 1–3650 (never forever) | the node change log (`vpn_node_changes`, ADR-0048). It is also the active-node window: a sealed change a node has not durably stored is kept while the node sent a heartbeat within it, and a pending change of a sync node is never pruned. A node away longer gets a full snapshot when it returns. Hard cap: a sealed change older than four windows (28 days by default) is deleted whatever the node; that node gets a full snapshot (`cursor_pruned`). `0` is refused: the window must be finite. |
| `SYSTEM_SAMPLES_DAYS` | `30` | 1–365 (never forever) | the worker's per-minute samples of the Core server for the System page (`core_host_samples`, ADR-0044). The page's longest chart covers 30 days; with fewer days it starts later. |
| `RETENTION_DEVICE_CONNECTIONS_DAYS` | `180` | 7–3650 (never forever) | where devices connect from (ADR-0049): the connect history (`device_connections`) and each device's last address and last known location (country, city and rounded point; the location is cleared once it is older than the window, the address once the device's last connect is); and the addresses and countries of ended VPN sessions (ADR-0058; the sessions stay for `RETENTION_VPN_SESSIONS_DAYS`). Personal data, so it cannot be kept forever. Audit records keep their country and city, as every audit record is kept; sessions follow the session cleanup. |

### System page (worker, ADR-0044)

The worker's `system_sample` task reads the server once a minute for the
admin System page: CPU, load, memory and swap from `/proc` (which in a
container shows the host's), the kernel and architecture from `uname`, and
these two paths. A path that does not exist leaves its figure empty
(`null`); it is not an error. Prometheus is not needed.

| Variable | Default | Range | Description |
|---|---|---|---|
| `SYSTEM_OS_RELEASE_PATH` | `/host/os-release` | absolute path | The host's `os-release`, for the OS name (`PRETTY_NAME`). `compose.yaml` mounts the host's `/etc/os-release` there read-only; nothing else of the host is mounted. |
| `SYSTEM_DISK_PATH` | `/var/lib/routevpn/disk` | absolute path | A directory whose filesystem is measured (used and total, as `df` counts them). `compose.yaml` mounts the empty named volume `system-disk` there read-only, so the figure is the filesystem of Docker's volumes, which holds the database. |

### Application metrics (API, ADR-0047)

The System page's Application section is read from Prometheus by the API,
with a fixed set of queries.

| Variable | Default | Range | Description |
|---|---|---|---|
| `PROMETHEUS_URL` | empty (Compose: `http://prometheus:9090`) | `http` or `https` URL, no user, query or fragment | Prometheus's base URL. Empty: the section says it is not configured. Compose sets it unless the env file sets `PROMETHEUS_URL=` (empty); Prometheus runs with the `observability` profile and the API reaches it on `backend`. Each request waits a few seconds at most; then the section says Prometheus is not running. |

## E-mail (worker)

Loaded by `cmd/worker` only; the worker does not start without `SMTP_HOST`,
`SMTP_FROM` and `AUTH_EMAIL_LINK_BASE_URL`. Compose defaults deliver to the
Mailpit development sink (`SMTP_HOST=mailpit`, `SMTP_PORT=1025`,
`SMTP_TLS_MODE=none`).

Compose passes `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_FROM` and
`SMTP_TLS_MODE` to Alertmanager as well, which mails the alerts through the
same relay. It does not get `SMTP_PASSWORD`: its copy of the password is a
file ([Alert delivery](#alert-delivery-alertmanager-observability-profile)).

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
| `NODEGW_GRPC_ADDR` | `:9443` | `[host]:port`, ≠ `OPS_ADDR` | gRPC listener for Agents (TLS 1.3 only, mutual TLS). In Compose this is the container port; the host side is `NODEGW_BIND`:`NODEGW_PORT` (with the HA overlay, on `nodegw-lb`). |
| `NODEGW_TLS_CERT_FILE` | — (**required**) | path to PEM: the server certificate first, then its intermediates | The gateway's server certificate chain. It must be readable at startup, valid for server authentication (EKU `serverAuth`) and unexpired. **Reloaded without a restart** (see below). Compose: `/run/secrets/nodegw_tls_cert`. |
| `NODEGW_TLS_KEY_FILE` | — (**required**) | path to the PEM private key | Key of the server certificate. Reloaded together with the certificate. Compose: `/run/secrets/nodegw_tls_key`. |
| `NODEGW_CLIENT_CA_FILE` | — (**required**) | path to a non-empty PEM bundle of CA certificates only | Trust bundle that node client certificates must chain to: the RouteVPN **root** CA certificate. Read at startup only. Compose: `/run/secrets/node_ca_bundle`. |
| `NODEGW_ISSUING_CA_CERT_FILE` | — (**required**) | path to PEM: the issuing CA certificate, then any further intermediates, **never the root** | The CA that signs node certificates. Read at startup only. Compose: `/run/secrets/node_issuing_ca_cert`. |
| `NODEGW_ISSUING_CA_KEY` 🔑 | — (**required**) | one PEM `PRIVATE KEY` block (PKCS#8), nothing after it | Private key of the issuing CA. Read at startup only. Compose sets `NODEGW_ISSUING_CA_KEY_FILE=/run/secrets/node_issuing_ca_key`. |
| `NODEGW_NODE_CERT_TTL` | `720h` (30 days) | 2h–2160h (90 days) | Lifetime of issued node client certificates, capped at the issuing CA's own expiry. Agents are told to renew at 2/3 of the lifetime; a renewal is accepted once half of it has elapsed. |
| `NODEGW_MIN_AGENT_VERSION` | `0.1.0` | semantic version `X.Y.Z` with an optional `-prerelease` | Oldest Agent version accepted by `RegisterNode` and `Heartbeat`; older Agents get `FailedPrecondition`. |
| `NODEGW_SHUTDOWN_TIMEOUT` | `20s` | 1s–10m | Wait for in-flight calls on shutdown, then close the remaining connections. Keep Compose `stop_grace_period` (30 s) above this plus `NODEGW_DRAIN_DELAY`. |
| `NODEGW_DRAIN_DELAY` | `0s` | 0–5m | After SIGTERM, report `draining` on `/readyz` for this long before stopping the gRPC server. The production override sets `5s`. |
| `NODEGW_PROXY_PROTOCOL_FROM` | *(empty = off)* | comma-separated IPs/CIDRs (a bare IP is one host) | Phase 8. Layer-4 load balancers that send a PROXY protocol header (v1 or v2) with the Agent's address. A connection **from these sources must start with the header** (within 5 s), and its source address becomes the peer address (enrolment rate limit, logs). A header **from any other source is refused**, so it cannot be spoofed; direct connections without a header keep working. The HA overlay sets it to `HA_AGENTS_SUBNET`. Test: `TestProxyListener` (`internal/app/nodegw`). |
| `NODE_SYNC_ENABLED` | `false` | `true` or `false` | ADR-0048 Phase 2B rollout switch, read by the node gateway only. `true`: a node whose Agent sends `sync_status` and reports `peersync.v1` with the `awg` backend joins revision sync (its peers are delivered as revisions on the Connect stream instead of mailbox commands). `false`: no node joins, and a node that synced is moved back to the mailbox path as soon as its next stream opens (its sync row and change log are deleted and it is reconciled in full), so setting it back to `false` and restarting the gateways is the rollback; it is safe at any time. Set the same value on every gateway replica: with mixed values a node flips between the two paths each time it reconnects to another replica (safe, but each flip costs a snapshot or a full reconciliation). Enable it only after every `nodegw` replica and worker runs a release that supports it ([deployment.md](deployment.md#revision-sync-rollout)). Compose passes it from `.env`. Test: `TestSyncDisabled` (`internal/app/nodegw`). |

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
override), `APP_HOST` and `API_HOST` (production, required: the dashboard's
hostname, which serves its whole API including admin, and the external
API's hostname, which serves no dashboard, no admin API and no cookie
sign-in; both behind Cloudflare, ADR-0036), `TLS_CERT_DIR` (production: the directory holding the edge's
`fullchain.pem`, `privkey.pem` and `origin-pull-ca.pem`, default the
repository's `certs/`, ADR-0036), `ROUTEVPN_IMAGE`, `VERSION`,
`COMMIT`, `BUILD_TIME`, `PROMETHEUS_PORT`, `PROMETHEUS_RETENTION` (also the
longest the System page's Application section can show; it offers 7 days),
`ALERTMANAGER_PORT` (loopback port of Alertmanager in development, default
`9093`; the production override publishes none),
`GRAFANA_PORT`, `GRAFANA_ADMIN_USER`, `GRAFANA_ADMIN_PASSWORD` 🔑 (Grafana runs only
with the `grafana` profile, ADR-0047, but Compose requires the password
whatever the profiles),
`SECRETS_DIR` (directory holding `jwt_private_key.pem` and
`totp_encryption_key`, default `./secrets`), `MAILPIT_UI_PORT` (loopback port
of the Mailpit web UI, default `8025`), `MAILPIT_SMTP_PORT` (loopback SMTP
port of Mailpit, default `1025`; Mailpit is disabled in production),
`NODEGW_BIND` (host interface the node gateway's gRPC port is published on:
`127.0.0.1` in `compose.yaml`, `0.0.0.0` in the production override; with the
HA overlay `nodegw-lb` publishes it and `nodegw` publishes no port),
`NODEGW_PORT` (host port, default `9443`), `AGENT_RELEASE_DIR` (the Agent
release mounted read-only into the API for the one-command node setup,
default `./agent-release`). Read only by make on the host, never by a
container: `AGENT_RELEASE_IMAGE` (the Agent's release-files image `make up`
copies into `AGENT_RELEASE_DIR`), `GHCR_USER` and `GHCR_TOKEN` 🔑 (or
`GHCR_TOKEN_FILE`; the ghcr.io login `make up` uses,
[deployment.md](deployment.md#registry-login)). See `.env.example`.

`NODEGW_NODE_CERT_TTL`, `NODEGW_MIN_AGENT_VERSION` and `NODE_SYNC_ENABLED`
in `.env` are passed through to the gateway. Its PKI files are Compose secrets under
`${SECRETS_DIR:-./secrets}/pki`:

| Compose secret | Host file | Variable in the container |
|---|---|---|
| `node_ca_bundle` | `pki/root/root.crt` | `NODEGW_CLIENT_CA_FILE`; in the API, `NODE_SETUP_CA_FILE` |
| `node_issuing_ca_cert` | `pki/issuing/issuing.crt` | `NODEGW_ISSUING_CA_CERT_FILE` |
| `node_issuing_ca_key` | `pki/issuing/issuing.key` | `NODEGW_ISSUING_CA_KEY_FILE` |
| `nodegw_tls_cert` | `pki/nodegw/server.crt` | `NODEGW_TLS_CERT_FILE`; in the API, `NODE_SETUP_GATEWAY_CERT_FILE` |
| `nodegw_tls_key` | `pki/nodegw/server.key` | `NODEGW_TLS_KEY_FILE` |

`pki/root/root.key` is not referenced by any Compose file. In production it
must not be on the host at all ([pki.md](pki.md)).

### Alert delivery (`alertmanager`, observability profile)

Who gets the alerts of `configs/prometheus/alerts.yml`. Read by
`configs/alertmanager/entrypoint.sh`, which writes Alertmanager's
configuration at every start; how the alerts travel, the commands to set
this up on a host and the delivery test are in
[monitoring.md](monitoring.md#alert-delivery).

| Variable or file | Default | Rules | Description |
|---|---|---|---|
| `ALERT_EMAIL_TO` | `alerts@routevpn.localhost` in `compose.yaml` (Mailpit receives it); **the line is required in production** | one e-mail address, or several separated by commas; empty: no e-mail | Receives every alert by e-mail through the relay of [E-mail](#e-mail-worker). The production override refuses a `.env` without the line (`docker compose config` fails), so that a host cannot run without anyone having decided where its alerts go. With e-mail on, `SMTP_HOST` and `SMTP_FROM` must be set. |
| `${SECRETS_DIR}/alertmanager/smtp_password` 🔑 | no file | one line | The relay's password for Alertmanager. Required when `SMTP_USERNAME` is set and `ALERT_EMAIL_TO` is not empty; keep it equal to the worker's `SMTP_PASSWORD`. |
| `${SECRETS_DIR}/alertmanager/webhook_url` 🔑 | no file | one `http://` or `https://` URL | Also receives every alert, as JSON by `POST`. A file, because such a URL usually carries a token. |
| `${SECRETS_DIR}/alertmanager/heartbeat_url` 🔑 | no file | one `http://` or `https://` URL | Receives a `POST` every 5 minutes while Prometheus and Alertmanager work ([monitoring.md](monitoring.md#heartbeat)). |

The directory `${SECRETS_DIR}/alertmanager` is mounted read-only at
`/run/secrets` of the `alertmanager` service only. Its files have to be
readable by UID 65534, the user of the Alertmanager image (owner 65534,
mode 0400); the application's secrets belong to UID 65532. An empty file
counts as no file. The files are read whenever a notification is sent, so
new content needs no restart; a file that is new, and every change of the
variables, needs the service to be created again
(`docker compose up -d --force-recreate alertmanager`). With neither an
address nor a webhook the service runs and drops every alert, and says so
in its log. Settings that cannot work (a user name without the password
file, a file its user cannot read, a file that is not exactly one URL) stop
it at start with the reason in its log.

### WAL archiving (`compose.yaml`, Phase 8)

PostgreSQL archives every WAL segment, compressed, into the `pgarchive`
volume (`/archive/wal`); base backups go to `/archive/base`
([backup-restore.md](backup-restore.md#point-in-time-recovery),
[ADR-0026](../architecture/architecture-decisions/0026-native-postgresql-pitr.md)).
The server also runs with `summarize_wal=on` (needed for incremental base
backups), `wal_compression=zstd`, `max_wal_senders=10`, `wal_keep_size=512MB`
and the `hba_file` from `configs/postgres/pg_hba.conf`; `configs/postgres`
is mounted read-only at `/etc/routevpn/postgres`.

| Variable | Default | Values | Description |
|---|---|---|---|
| `POSTGRES_ARCHIVE_MODE` | `on` | PostgreSQL `archive_mode`: `off`, `on`, `always` | Whether WAL is archived. With `off`, point-in-time recovery is not possible and `RouteVPNWALArchiveStale` and `RouteVPNBackupStale` stay silent ([monitoring.md](monitoring.md#alerts-and-first-response)). |
| `POSTGRES_ARCHIVE_TIMEOUT` | `300` | seconds (PostgreSQL `archive_timeout`) | Switches to a new WAL segment after this long when there was write activity, so the archive lags the database by about this much at most |

In production the `pgarchive` volume must be storage that survives the host,
or be copied off it continuously.

### High-availability overlay (`compose.ha.yaml`, Phase 8)

Read only when `compose.ha.yaml` is added
([high-availability.md](high-availability.md),
[ADR-0027](../architecture/architecture-decisions/0027-ha-compose-topology.md)).
`scripts/gen-dev-env.sh` adds the four secrets (and the two user names) to an
existing `.env` that has no `POSTGRES_REPLICATION_PASSWORD` line. Compose
refuses to start the overlay while a required secret is missing.

| Variable | Default | Rules | Description |
|---|---|---|---|
| `POSTGRES_REPLICATION_USER` | `routevpn_replicator` | URL-safe | Replication role a standby clones and streams from the primary with. Each clone creates it on the primary, or resets its password, with `LOGIN REPLICATION` and no other privilege. |
| `POSTGRES_REPLICATION_PASSWORD` 🔑 | — (**required**) | URL-safe (hex recommended) | Its password |
| `VALKEY_REPLICATION_PASSWORD` 🔑 | — (**required**) | only `A-Z a-z 0-9 . _ ~ + / = -`; otherwise the Valkey node refuses to start | Valkey replica → primary (ACL user `replicator`) |
| `VALKEY_SENTINEL_USERNAME` | `routevpn` | `[A-Za-z0-9._-]{1,64}` | Sentinel user of the API and the gateway: it can look up the primary and watch failover events, nothing else. Passed to them as `VALKEY_SENTINEL_USERNAME`. |
| `VALKEY_SENTINEL_PASSWORD` 🔑 | — (**required**) | | Its password, passed to the API and the gateway |
| `VALKEY_SENTINEL_ADMIN_PASSWORD` 🔑 | — (**required**) | same characters as `VALKEY_REPLICATION_PASSWORD` | The Sentinels → each other and the Valkey nodes (user `routevpn-sentinel`) |
| `VALKEY_SENTINEL_MASTER` | `routevpn` | see `VALKEY_SENTINEL_MASTER` above | Master set the Sentinels monitor; passed to the API and the gateway |
| `VALKEY_SENTINEL_DOWN_AFTER_MS` | `5000` | milliseconds | How long the Valkey primary must be unreachable before a Sentinel considers it down. A failover needs 2 of the 3 Sentinels (fixed). |
| `HA_API_REPLICAS` | `2` | | Replicas of `api` |
| `HA_WORKER_REPLICAS` | `2` | | Replicas of `worker` |
| `HA_NODEGW_REPLICAS` | `2` | | Replicas of `nodegw` |
| `HA_AGENTS_SUBNET` | `10.247.43.0/27` | IPv4 CIDR | Fixed subnet of the `agents` network that `nodegw-lb` and the gateways share. Change it (with the next two) if it overlaps a network of the host. |
| `HA_AGENTS_DYNAMIC_RANGE` | `10.247.43.0/28` | IPv4 CIDR inside the subnet | The range Docker assigns container addresses from; `HA_NODEGW_LB_ADDRESS` must be outside it. |
| `HA_NODEGW_LB_ADDRESS` | `10.247.43.30` | IPv4 address in the subnet | `nodegw-lb`'s fixed address. The gateways get `<address>/32` as `NODEGW_PROXY_PROTOCOL_FROM`: a PROXY header is accepted (and required) from it only, not from the host's bridge address or other containers. |

The overlay also gives every service a two-host `DATABASE_URL`
(`postgres` and `postgres-standby`, `target_session_attrs=read-write`,
`connect_timeout=5`), so they connect only to the read-write node and follow
a promotion. `NODEGW_BIND` and `NODEGW_PORT` then apply to `nodegw-lb`.
`POSTGRES_ARCHIVE_MODE` and `POSTGRES_ARCHIVE_TIMEOUT` apply to both
PostgreSQL nodes.

### Operations scripts

Read by `scripts/backup.sh`, `restore.sh`, `pitr-backup.sh`, `pitr-prune.sh`
and `pitr-restore.sh`, not by Compose. `scripts/ha-failover.sh` and
`ha-rebuild-standby.sh` read `COMPOSE_FILES` only.

| Variable | Default | Description |
|---|---|---|
| `COMPOSE_PROJECT_NAME` | `routevpn` | The stack's Compose project |
| `COMPOSE_FILES` | *(empty)* | Extra arguments for `docker compose`, before its command (`-f file`, `--env-file file`). With the HA overlay: `-f compose.yaml -f compose.ha.yaml`. In production: `--env-file /etc/routevpn/.env -f compose.yaml -f deployments/compose.production.yaml`. On a host that CI deploys to, `bootstrap-server.sh` writes it to `/etc/routevpn/backup.env`, with `--env-file /opt/routevpn/state/images.env` as well. |
| `POSTGRES_SERVICE` | the current primary | The PostgreSQL service to work on (`postgres` or, with the overlay, `postgres-standby`). Unset, the scripts find the one read-write node and stop if there is none or more than one (`scripts/lib/postgres.sh`). |

`BACKUP_AGE_RECIPIENT`, `BACKUP_KEEP_DAYS` and `AGE_IDENTITY_FILE` are
described in [backup-restore.md](backup-restore.md).

## Test-only variables

| Variable | Used by |
|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | Integration tests (needs `CREATE DATABASE` permission) |
| `ROUTEVPN_TEST_VALKEY_ADDR`, `ROUTEVPN_TEST_VALKEY_PASSWORD` | Valkey integration tests |
| `ROUTEVPN_E2E_BASE_URL` | `tests/e2e` (build tag `e2e`) |
| `ROUTEVPN_E2E_MAILPIT_URL` | `tests/e2e` identity flows (Mailpit API, e.g. `http://127.0.0.1:8025`); they skip without it |
| `ROUTEVPN_E2E_ADMIN_EMAIL`, `ROUTEVPN_E2E_ADMIN_PASSWORD` | `tests/e2e` superadmin flow (account created with `admin create-superadmin`) |
| `ROUTEVPN_E2E_PROMETHEUS_URL`, `ROUTEVPN_E2E_GRAFANA_URL`, `ROUTEVPN_E2E_GRAFANA_PASSWORD` | `tests/e2e` `TestDashboardQueries` (stack with `--profile observability`; it skips without the Prometheus URL) and `TestSystemAppMetrics` (with the URL it expects figures from Prometheus, without it the answer for no Prometheus; Grafana needs `--profile grafana`) |
| `LOAD_ADMIN_EMAIL`, `LOAD_ADMIN_PASSWORD`, `LOAD_USERS`, `LOAD_NODES`, `DURATION`, `READ_RATE`, `AUTH_RATE` | `tests/load/run.sh` ([load-testing.md](../testing/load-testing.md)) |
| `ROUTEVPN_E2E_NODEGW_ADDR`, `ROUTEVPN_E2E_NODE_CA_FILE` | `tests/e2e` node enrolment and heartbeat flow: the gateway's `host:port` and the root CA certificate the test client trusts (`make e2e` defaults: `127.0.0.1:9443` and the absolute path of `secrets/pki/root/root.crt`, since `go test` runs in `tests/e2e`); it skips without them |

## Nginx

The `nginx` service runs the edge image built from `web/Dockerfile`: `imzami/nginx:latest` (Alpine nginx, UID 101; its start-up scripts render no templates, add no IPv6 listener to the mounted site and create no certificate when one is mounted) plus the dashboard's static build at `/usr/share/routevpn-web` (`ROUTEVPN_WEB_IMAGE`, default `routevpn-web:dev`). Its configuration is not baked in.

Files in `configs/nginx/`:

| File | Mounted at | Contents |
|---|---|---|
| `nginx.conf` | `/etc/nginx/nginx.conf` | Main config: JSON access log (no query strings), rate-limit zones (20 r/s per IP, 5 r/s per IP for `/api/v1/auth/`, 50 conns per IP), body limit 1 MiB, timeouts, upstream `api:8080`. Since Phase 8 the upstream has a shared `zone` and `server api:8080 resolve`: Nginx re-resolves `api` through Docker's DNS (`resolver 127.0.0.11`, answers cached 5 s), so every replica is used and replicas that restart with a new address or are added are found without a reload. A replica that fails is skipped for 10 s (`max_fails=1 fail_timeout=10s`). |
| `site-http.conf` | `/etc/nginx/conf.d/default.conf` (dev) | HTTP server on 8080 |
| `site-https.conf` | `/etc/nginx/conf.d/default.conf` (prod) | Includes `/tmp/routevpn-site.conf`, rendered from the template below at start |
| `site-https.conf.template` | `/etc/nginx/templates/routevpn-site.conf.template` (prod) | Rendered by the image's entrypoint with `ROUTEVPN_APP_HOST` and `ROUTEVPN_API_HOST` (from `APP_HOST`, `API_HOST`). Cloudflare only (ADR-0036): a TCP peer outside Cloudflare's ranges is closed (444); 8080 → HTTPS redirect for the two names (and the container's own `/healthz`, from 127.0.0.1 only; any other name closed); TLS on 8443 with the Origin Certificate from `/etc/nginx/certs`, Authenticated Origin Pulls (`ssl_verify_client on`, `origin-pull-ca.pem`), HSTS; `APP_HOST` with `locations.conf`, `API_HOST` with `api-locations.conf`, any other name's handshake rejected; the client's address from `CF-Connecting-IP` |
| `api-locations.conf` | `/etc/nginx/snippets/routevpn-api-locations.conf` (prod) | `API_HOST`: the API with the same limits as `locations.conf`, but the admin API (`/api/v1/admin`) and every path outside `/api/` and `/healthz` are a JSON 404, and a request with `X-Token-Transport` (cookie sign-in) is `400 invalid_request` |
| `cloudflare-realip.conf` | `/etc/nginx/snippets/cloudflare-realip.conf` (prod) | `set_real_ip_from` Cloudflare's ranges. Written by `scripts/cloudflare-ips.sh`; as committed, none |
| `cloudflare-geo.conf` | `/etc/nginx/snippets/cloudflare-geo.conf` (prod) | The same ranges as `geo` entries: the peers allowed to connect. Written by `scripts/cloudflare-ips.sh`; as committed none, so the production edge refuses everything (fails closed) |
| `locations.conf` | `/etc/nginx/snippets/routevpn-locations.conf` | Hides `/readyz` and `/metrics`. Rate limits. JSON 429/413/503 errors. `/api/` is proxied to the API; every other path serves the dashboard (a file, or `index.html` for client routes; ADR-0029). |
| `web-headers.conf` | `/etc/nginx/snippets/routevpn-web-headers.conf` | Dashboard response headers: Content-Security-Policy, `Referrer-Policy: no-referrer`, `X-Frame-Options`, `Permissions-Policy`, and HSTS from `$routevpn_hsts`, which only `site-https.conf` sets. |
| `proxy.conf` | `/etc/nginx/snippets/routevpn-proxy.conf` | Proxy headers (overwrites `X-Forwarded-For`, sets `X-Request-ID`), timeouts (connect 2 s, send and read 35 s), retries on another replica (below) |
| `nodegw-lb.conf` | `/etc/nginx/nginx.conf` of `nodegw-lb` (HA overlay only) | Phase 8. Layer-4 (`stream`) balancer in front of the gateway replicas on port 9443. TLS is not terminated: mutual TLS stays end to end between Agent and gateway. Each connection starts with a PROXY protocol v1 header (`NODEGW_PROXY_PROTOCOL_FROM`). Resolves `nodegw:9443` like the API upstream; connect timeout 2 s, idle timeout 10 m, a failed connect goes to the next replica (2 tries within 10 s). Health check on `127.0.0.1:9444`, never forwarded. JSON access log per connection. |

In production Cloudflare sits in front of Nginx (ADR-0036): the `realip`
module takes the client's address from `CF-Connecting-IP`, from Cloudflare's
ranges only, so the per-IP limits, the access log and the API see the
client. Refresh the ranges with `scripts/cloudflare-ips.sh` when Cloudflare
changes them, then `docker compose exec nginx nginx -s reload`.

### Retries across API replicas (Phase 8)

`proxy.conf` sets `proxy_next_upstream error timeout`,
`proxy_next_upstream_tries 2` and `proxy_next_upstream_timeout 10s`. Before
Phase 8 retries were off. A request goes to another replica when the
connection to the first fails or times out (2 s connect timeout: the
replicas are on the same network, so a slow connect means a replica that is
gone). Nginx never passes a `POST`, `PATCH` or `LOCK` on once it has been
sent, so those are never executed twice. Only methods HTTP defines as
idempotent (`GET`, `HEAD`, `PUT`, `DELETE`, ...) are retried after a replica
fails in the middle of a request, and only within 10 s of the first attempt,
so never after the 35 s read timeout. A 5xx answered by a replica is
returned as is.
