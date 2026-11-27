# Monitoring Runbook

Metric and log definitions: [modules/monitoring.md](../modules/monitoring.md).

## Endpoints

| What | Where |
|---|---|
| API liveness (public) | `https://<host>/healthz` |
| API readiness / metrics | `http://api:9091/readyz`, `/metrics` (internal network only) |
| Worker readiness / metrics | `http://worker:9091/readyz`, `/metrics` |
| Node gateway readiness / metrics | `http://nodegw:9091/readyz`, `/metrics` (Prometheus job `routevpn-nodegw`) |
| Node gateway gRPC (Agents only) | `NODEGW_BIND:NODEGW_PORT`, default `9443`; TLS 1.3 with mutual TLS, not behind Nginx |
| Prometheus | `docker compose --profile observability up -d` → `127.0.0.1:9090` |
| Grafana | `127.0.0.1:3000`, Prometheus datasource pre-provisioned |

## Alerts and first response

| Alert | Likely causes | First steps |
|---|---|---|
| `RouteVPNTargetDown` | container down or crash-looping, ops port unreachable | `docker compose ps`, `docker compose logs --tail=200 <svc>`. For `routevpn-nodegw`: a gateway that refuses to start logs `process failed` with the reason ([configuration.md](configuration.md#startup-checks)); while it is down every node will turn unhealthy. |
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

| `RouteVPNPaymentsHeldForReview` | A provider reported an amount or currency that differs from the invoice, a second payment for a settled invoice, or a refused fulfilment (another current plan, inactive account) | `GET /api/v1/admin/payments?status=review`; read `review_reason`. Approve with the received amount (`…/approve`), or return the money (`…/refund` with the full received amount). |
| `RouteVPNWebhookInvalidSignatures` | Forged requests, or the provider's signing secret was rotated without updating the Core | Compare the provider dashboard's secret with the `_FILE` secret. If unchanged, treat it as probing: the edge rate limit applies, and nothing is stored. |
| `RouteVPNWebhookErrors` | Database trouble, or an adapter returning invalid events | API logs for `payments` with the request ID; `payment_events` keeps verified events only. The provider retries delivery. |
| `RouteVPNNotificationDeliveryFailing` | SMTP down, credentials rejected, recipients bouncing | Worker logs (`notifications.send`); `SELECT template, last_error FROM notifications WHERE status = 'failed' ORDER BY created_at DESC LIMIT 20`. Delivery failures never undo the business change. |
| `RouteVPNVoucherGuessing` | Someone is trying random codes, or a printed batch has a typo | Per-user and per-IP limits are in force (10 and 30 per hour). Look for the source IPs in the edge logs. If a whole batch fails, check the printout's codes against the batch hints. |
| `RouteVPNUsageSamplesRejected` | An Agent reports peers that are not on its node, or invalid counters: an Agent bug, or a misbehaving node | Gateway logs for the node; compare the Agent's version. Samples are dropped, and accounting for valid peers continues. |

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
| **RouteVPN — Business and security** | auth operations by result; rate-limiter decisions; payment outcomes; webhooks; vouchers; subscription and device events; notification deliveries; audit records verified and last verification |

`TestDashboardQueries` (e2e) runs every panel query (49) against the
stack's Prometheus. Each must parse, and the queries on metrics that are
always present must return data. It also checks that Grafana provisioned
every dashboard.
