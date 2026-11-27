# Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| Process exits with code 2 and logs `configuration error` | Invalid or missing environment variables. All problems are listed in the message. | Fix them per [configuration.md](configuration.md) |
| `set POSTGRES_PASSWORD in .env` from compose | No `.env` | `./scripts/gen-dev-env.sh` |
| `dependency not available yet` repeated, then exit | PostgreSQL or Valkey unreachable within `STARTUP_DEPENDENCY_TIMEOUT` | Check the containers and credentials. Passwords inside `DATABASE_URL` must be URL-safe. |
| Worker exits: `database schema version X is behind required version Y; run migrations` | New image, migrations not applied | `docker compose run --rm migrate /app/migrate up` |
| API `/readyz` 503 with `"schema":"fail"` | Same as above | Same as above |
| API `/readyz` 503 with `"valkey":"fail"` | Valkey down or wrong password | `docker compose logs valkey`. The API log line `readiness check failed` carries the error detail. |
| Nginx `Restarting` | Config error | `docker compose logs nginx`. Test with `nginx -t` (see `make` / CI). |
| All clients share one IP in logs and rate limits | A proxy in front of Nginx is not configured as trusted | Configure the Nginx `realip` module for that proxy, or `HTTP_TRUSTED_PROXIES` if the API is reached directly |
| 429 from Nginx during load tests | Edge limit of 20 r/s per IP | Expected. Adjust `limit_req_zone` for test environments only. |
| `migrate down` refused | `APP_ENV=production` guard | Take a backup, then rerun with `--confirm` |
| Jobs stuck `running` | Worker died. The lease has not expired yet (timeout + grace). | Wait for the reaper (`WORKER_REAPER_INTERVAL`). Check `locked_until`. |
| Integration tests skipped | `ROUTEVPN_TEST_*` not set | `make test-integration` (starts dependencies via compose) |
| `docker build` fails behind a TLS-inspecting proxy | Build containers do not trust the proxy CA | Build on a runner without TLS interception, or provide the CA to the build (`--build-context` plus a CA layer in a local Dockerfile variant). Do not disable verification. |

## Node gateway and Agents

Errors as an Agent (or `grpcurl`, or the e2e test) sees them, as
`<gRPC code>: <message>`. The gateway logs one `agent call` line per call
(method, code, duration, remote address, `node_id` once authenticated) but
never the request body, which carries tokens and CSRs.

| Symptom | Cause | Fix |
|---|---|---|
| `Unavailable` with a TLS error on the client (`authentication handshake failed`, `x509: certificate signed by unknown authority`, `certificate is valid for …, not …`, `protocol version not supported`, `remote error: tls: …`) | The TLS handshake failed before any call: the Agent does not trust this installation's root CA (`root.crt`), dials a name or address that is not in the gateway certificate, offers only TLS 1.2 or lower (the gateway accepts **TLS 1.3 only**), or presents a client certificate that does not chain to the trust bundle or has expired. Nothing is logged or counted by the gateway for these. | Give the Agent the right `root.crt`; dial a name in the server certificate (`openssl x509 -in server.crt -noout -ext subjectAltName`) or reissue it with that name; enable TLS 1.3. Reproduce with `openssl s_client -connect <host>:9443 -tls1_3 -alpn h2 -CAfile root.crt -brief`. An expired node certificate cannot be renewed: re-enrol the node. |
| `Unavailable` without a TLS error (connection refused, timeout) | Gateway down, port not published (`NODEGW_BIND` is `127.0.0.1` outside the production override), or the firewall drops the node's address | `docker compose ps nodegw`; the `DOCKER-USER` rules ([deployment.md](deployment.md#2-configure-and-restrict-the-port)) |
| `Unauthenticated: a client certificate is required` | A call other than `RegisterNode` without a client certificate | Configure the Agent with the certificate it received at enrolment, or re-enrol it |
| `Unauthenticated: client certificate not accepted` | The certificate chains to the root but is revoked (by an admin, superseded by a renewal, or replaced at re-enrolment), unknown to this database, or names another node. Revocation applies at once, also on open connections. | Gateway log `msg="node certificate rejected"` gives `reason` and `serial`. For a legitimate node issue an enrolment token (`POST /api/v1/admin/nodes/{id}/enrolment-token`) and re-enrol. `identity_mismatch`: treat as a security incident ([monitoring.md](monitoring.md)). |
| `Unauthenticated: invalid or expired enrolment token` | The token is unknown, already used, revoked (issuing a new token revokes earlier unused ones), expired (1 h) or malformed. The reason is never told to the caller. | Gateway log `msg="node enrolment rejected"` has the `reason`. Issue a fresh token and enrol within the hour. |
| `ResourceExhausted: too many enrolment attempts; retry later` | More than 10 `RegisterNode` calls in a minute from one source address (an IPv6 /64 counts as one): an Agent retry loop, many nodes behind one NAT, or connections relayed by Docker's userland proxy so they all share the bridge address | Wait a minute; fix the retry loop; see [deployment.md](deployment.md#2-configure-and-restrict-the-port) about source addresses |
| `Unavailable: temporarily unavailable` on `RegisterNode` | The enrolment rate limiter cannot reach Valkey and fails closed (log `enrolment rate limiter unavailable`) | Check Valkey (`routevpn_dependency_up{job="routevpn-nodegw",dependency="valkey"}`); heartbeats keep working |
| `Unavailable: certificate issuance is temporarily unavailable` | The issuing CA expires in less than 1 h (or is not yet valid), so no certificate can be issued (log `the issuing CA expires too soon to issue node certificates; rotate it`) | Rotate the issuing CA ([pki.md](pki.md)) and restart `nodegw` |
| `FailedPrecondition: the certificate is too new to renew` | `RenewCertificate` before half of the current certificate's lifetime has elapsed | Renew at the `renew_after` time the gateway returns (2/3 of the lifetime) |
| `FailedPrecondition: agent version is below the supported minimum` | The Agent's version is older than `NODEGW_MIN_AGENT_VERSION` (checked at enrolment and on every heartbeat) | Upgrade the Agent, or lower `NODEGW_MIN_AGENT_VERSION` and restart `nodegw` |
| `AlreadyExists: this key was already used for a certificate; generate a new key pair` | The CSR reuses a key that already has a certificate | Generate a new key pair for every enrolment and renewal |
| `InvalidArgument: …` | Malformed CSR or unsupported key (ECDSA P-256/P-384 or Ed25519 only), malformed agent version or capabilities, or out-of-range heartbeat values | The message names the field |
| `Unimplemented: streaming calls are not supported` | An Agent built for a newer protocol uses a streaming method | Use an Agent version that matches this Core |
| `DeadlineExceeded` | The call took longer than the 10 s per-call limit, usually a slow database | `RouteVPNDBPoolSaturated`, `pg_stat_activity` |
| Connection closed with `GOAWAY` / `too_many_pings` | The Agent sends keepalive pings more often than every 10 s | Raise the Agent's keepalive interval to at least 10 s |
| `nodegw` exits at startup (`process failed`) | Invalid PKI material, outdated schema or unreachable dependencies; the message says which | [configuration.md](configuration.md#startup-checks) |
| `nodegw` configuration error `cannot read …: permission denied` | The secret file is not readable by UID 65532 (Compose bind-mounts secret files with their host owner and mode) | `chown 65532:65532` the file ([secrets-management.md](../security/secrets-management.md#using-docker-secrets-with-compose-production-pattern)) |
| A rotated gateway certificate is not picked up | The new file was renamed over the old one (`mv`, `install`, an editor). The container still sees the old inode. | Overwrite the files in place or restart `nodegw` ([deployment.md](deployment.md#rotating-the-gateway-tls-certificate)). The issuing CA and trust bundle always need a restart. |
| Development: `gateway TLS certificate: expired` | The development server certificate (397 days) expired; `gen-dev-env.sh` does not renew it | `rm -r secrets/pki/nodegw && ./scripts/gen-dev-env.sh` |
| Every node turns unhealthy at once | The gateway or its port was unreachable for more than 45 s (restart, crash, firewall change) | Fix the gateway; nodes recover after 3 good heartbeats each (about 45 s) |
| An enrolled node stays `health: unknown` | It has not sent a successful heartbeat since enrolment. The missed-heartbeat sweep only acts on nodes that have sent at least one, so no alert fires. | Check the Agent on the node and the gateway log for its `node_id` |
