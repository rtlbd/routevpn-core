# Monitoring Runbook

Metric and log definitions: [modules/monitoring.md](../modules/monitoring.md).

## Endpoints

| What | Where |
|---|---|
| API liveness (public) | `https://<host>/healthz` |
| API readiness / metrics | `http://api:9091/readyz`, `/metrics` (internal network only) |
| Worker readiness / metrics | `http://worker:9091/readyz`, `/metrics` |
| Node gateway readiness / metrics | `http://nodegw:9091/readyz`, `/metrics` (Prometheus job `routevpn-nodegw`) |
| Node gateway gRPC (Agents only) | `NODEGW_BIND:NODEGW_PORT`, default `9443`; TLS 1.3 with mutual TLS, not behind the HTTP Nginx. With the HA overlay it is published by `nodegw-lb`, a TCP balancer ([configuration.md](configuration.md#nginx)). |
| Prometheus | `docker compose --profile observability up -d` → `127.0.0.1:9090` in development; production publishes no port |
| Alertmanager | the same profile → `127.0.0.1:9093` in development; production publishes no port: use `amtool` in the container ([Alert delivery](#alert-delivery)) |
| Grafana (optional) | profile `grafana` (with `observability`: `COMPOSE_PROFILES=observability,grafana`) → `127.0.0.1:3000`, Prometheus datasource pre-provisioned. Not needed for the dashboard: Admin → System shows the application's metrics ([below](#the-system-page)). |

### Replicas (Phase 8)

Prometheus finds its targets through Docker's DNS (`dns_sd_configs`, A
records of `api`, `worker` and `nodegw` on port 9091, refreshed every 15 s),
so every replica is scraped; the HA overlay runs two of each
([high-availability.md](high-availability.md)). The `instance` label is the
replica's address (`<container IP>:9091`), which changes when a container is
recreated. The `component` label (`api`, `worker`, `nodegw`) is fixed per
job. To compare a service over time, aggregate by `component` or `job`, not
by `instance`. `RouteVPNTargetDown` fires per replica whose scrape fails.
Docker's DNS lists running containers only, so a stopped container leaves
the target list instead of reporting `up` 0. One stopped replica out of two
therefore raises no alert (check `docker compose ps`); a service with every
replica stopped has no target at all, which `RouteVPNTargetsMissing` reports
(verified on the HA stack: with both API replicas stopped, `up` for
`routevpn-api` disappeared and the alert expression fired).

## Alert delivery

Prometheus evaluates the rules in `configs/prometheus/alerts.yml` every 15 s
and hands each firing alert to **Alertmanager** (service `alertmanager`, in
the `observability` profile like Prometheus). Alertmanager groups the alerts
and sends them to the operator:

```text
api, worker, nodegw ──metrics──▶ Prometheus ──firing alerts──▶ Alertmanager ──▶ e-mail to ALERT_EMAIL_TO, through the SMTP relay
                                 (rules, every 15 s)           (grouping,    ──▶ webhook_url, when that file exists
                                                                repeats)     ──▶ heartbeat_url, when that file exists
```

Without the `observability` profile nothing evaluates the rules, so there
are no alerts at all. A host made by `scripts/bootstrap-server.sh` starts
the profile (`COMPOSE_PROFILES` in `deploy.conf`,
[ci-deploy.md](ci-deploy.md#deployconf)).

This is notification, not paging. Nothing calls a phone, waits for an
acknowledgement or passes an unanswered alert on to a second person: a mail
that arrives at night is read when the operator next looks. To be woken,
put the address of a paging service in `webhook_url`, or let the phone's
mail program ring for subjects that contain `critical`.

### What is sent, and when

Every alert goes to one receiver, the operator. The rules use two
severities: `critical` (8 rules: the service is down, data is at risk, or
alerts cannot be delivered; act now) and `warning` (29 rules: look at it
the same day).

| | |
|---|---|
| Grouping | By alert name. One message names the alert and lists every instance of it (job, node, replica): ten unhealthy nodes are one message, not ten. |
| First message | 30 s after the alert starts firing, so that instances that start together arrive together. |
| Changes | A new instance, or the end of one, in a group that was already reported: at most one message every 5 minutes. |
| Repeats | While the alert fires: every hour for `critical`, every 12 hours for the rest. |
| End | One "resolved" message when the last instance has ended. |

The subject of a mail reads like `[FIRING:2] RouteVPNTargetDown (critical)`:
the state, the number of firing instances, the alert and, in brackets, the
labels all its instances share (the severity, often more). The body lists
each instance with its labels and summary. Its links lead into the Docker
network and do not open from outside; use the commands below. The webhook
gets Alertmanager's JSON by `POST`
([format](https://prometheus.io/docs/alerting/latest/configuration/#webhook_config))
and has to answer with a 2xx status.

The routing is the same on every host and changes only with a release.
Alertmanager does not expand environment variables in its configuration, so
`configs/alertmanager/entrypoint.sh` writes the file at every start from the
settings below. A secret never gets into that file or into the environment:
the file names the secret file, and Alertmanager reads it when it sends.

### Configuring the receiver

On a production host everything is in `/etc/routevpn`, which a deploy does
not touch: settings in `.env`, secrets as files in `secrets/alertmanager/`.
Nothing is edited in the release directory. In development it is `.env` and
`./secrets/alertmanager/` in the checkout; as `scripts/gen-dev-env.sh`
leaves them, the alerts go to Mailpit (`http://127.0.0.1:8025`).

`scripts/bootstrap-server.sh` writes `ALERT_EMAIL_TO` (`--alert-email`) into
a new `.env` and, when the relay has a user and a password is given,
`secrets/alertmanager/smtp_password`. When `.env` exists it writes neither;
its closing list names what is missing, with the command for each.

| What | Where | Meaning |
|---|---|---|
| `ALERT_EMAIL_TO` | `.env` | The address that gets every alert; several are separated by commas. Production refuses a `.env` without this line: `docker compose config` fails, and a deploy stops there, before it changes anything. An empty value (`ALERT_EMAIL_TO=`) means no e-mail. |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_FROM`, `SMTP_TLS_MODE` | `.env` | The relay the worker uses ([configuration.md](configuration.md#e-mail-worker)). The alerts go through the same one. |
| `smtp_password` | `secrets/alertmanager/` | The relay's password; required when `SMTP_USERNAME` is set. The worker has its own copy, `SMTP_PASSWORD` in `.env`: when the password changes, change both. |
| `webhook_url` | `secrets/alertmanager/` | One `http://` or `https://` URL that also gets every alert. Such a URL usually carries a token, which is why it is a file. |
| `heartbeat_url` | `secrets/alertmanager/` | One URL for the [heartbeat](#heartbeat). |

Each of the three files is optional. They belong to UID 65534, the user
Alertmanager runs as, with mode 0400 (the application's secrets belong to
UID 65532). The directory only has to let that user in; `secrets/` above it
keeps everyone else out. To add a file:

```bash
sudo install -d -m 0755 /etc/routevpn/secrets/alertmanager
# paste the URL, Enter, then Ctrl-D
sudo install -m 0400 -o 65534 -g 65534 /dev/stdin /etc/routevpn/secrets/alertmanager/webhook_url
```

Then create the service again, which reads `.env` and looks for the files,
and read what it found:

```bash
$COMPOSE up -d --force-recreate alertmanager
$COMPOSE logs --tail 20 alertmanager
```

`$COMPOSE` is the Compose command of the deployed stack
([ci-deploy.md](ci-deploy.md#operating-the-deployed-stack)); run
`export COMPOSE_PROFILES=observability` in the same shell, as the deploy
does, so that Compose knows the service. In development `$COMPOSE` is
`docker compose --profile observability`. New content in a file that was
already there needs no restart: Alertmanager reads the files whenever it
sends.

The first lines of the log (`alertmanager-entrypoint:`) say where alerts
go. With no receiver at all the service runs and logs `WARNING: no receiver
is configured, so every alert is dropped`. With settings that cannot work
it does not start and logs the reason as `ERROR:`: `SMTP_USERNAME` without
`smtp_password`, a secret file its user cannot read, a URL file that does
not hold exactly one URL, an unknown `SMTP_TLS_MODE`. `$COMPOSE ps` then
shows it restarting, and a deploy waits for its health check in vain and
puts the previous release back
([ci-deploy.md](ci-deploy.md#when-a-deploy-fails)). The deploy command
checks the commonest case first: with the `observability` profile, an
address in `ALERT_EMAIL_TO`, `SMTP_USERNAME` set and no `smtp_password` (or
an empty one), it refuses to deploy before it changes anything, and prints
the `install` command for the file. A password that is readable but wrong
is found only by the test below. Alertmanager's own line
`Experimental receiver name in metrics enabled` is expected at every start:
the test and `RouteVPNAlertNotificationsFailing` need that option to tell
the operator's webhook from the heartbeat's.

### Testing the delivery

Run this after the first deploy, after every change to the SMTP settings,
the password or the secret files, and from time to time (a relay account
can lapse):

```bash
$COMPOSE exec alertmanager sh /etc/alertmanager/test-delivery.sh
```

It sends an alert named `RouteVPNDeliveryTest` through Alertmanager the way
Prometheus does, to the receiver every real alert goes to, and reports each
channel within seconds. (Unlike a real alert it is not held back for 30 s,
and every run is a new alert, so the test can be repeated at once.)

```text
test-delivery: sent the test alert RouteVPNDeliveryTest 2026-12-13T14:47:10Z to: email webhook
test-delivery: email: the SMTP relay accepted the message
test-delivery: webhook: answered with success
test-delivery: Prometheus hands its alerts to this Alertmanager (RouteVPNHeartbeat is here)
test-delivery: heartbeat: the URL answered 1 of 1 request(s) since Alertmanager started with success
test-delivery: OK. Check that the message arrived; a second one ("resolved") follows in five to ten minutes.
```

`OK` means that the relay accepted the mail, the webhook answered 2xx,
Prometheus reaches Alertmanager and, when there is a heartbeat URL, it
answers with success. The mail's subject is
`[FIRING:1] RouteVPNDeliveryTest <time> (warning)`. Whether it is in the
mailbox, and not in its spam folder, only its reader can say: look.

Anything else ends with `FAILED:` and a non-zero exit status, for example
`no receiver is configured`, `not delivered by: webhook` after
`webhook: 4 request(s) failed`, or `the heartbeat URL does not answer with
success`. The reason (refused connection, rejected password, TLS, status
code) is then in `$COMPOSE logs --since 10m alertmanager`, in the `err=` of
the lines `Notify attempt failed`. After a restart of Prometheus or
Alertmanager the heartbeat can take a minute to be there; the test waits
for it, 90 s at most.

`make test-alerting` runs the same script, twice, against Prometheus,
Alertmanager and Mailpit in Docker, started from the production files. It
looks for the mail of each run in Mailpit and checks that `amtool` finds
Alertmanager as in the commands below; CI runs it in
`.github/workflows/docker.yml`.

### Silencing an alert

During planned work, or while a known problem is being repaired:

```bash
$COMPOSE exec alertmanager amtool alert query                 # what fires now
$COMPOSE exec alertmanager amtool silence add alertname=RouteVPNBackupStale --duration=4h --author="$USER" --comment="backup disk is being replaced"
$COMPOSE exec alertmanager amtool silence query               # the silences and their IDs
$COMPOSE exec alertmanager amtool silence expire <ID>         # end one early
```

A silence ends by itself and survives restarts and deploys (volume
`alertmanagerdata`). In development Alertmanager's own page does the same:
`http://127.0.0.1:9093`.

Alertmanager's API has no login, like Prometheus's. In production neither
publishes a port. Alertmanager is reached only by the host's administrators
(through `docker compose exec`) and by Prometheus, the one service on its
network `alerting`; its other network, `alert-egress`, leads to the SMTP
relay and the webhooks, and in development Mailpit is on it too. No
application container (api, worker, nodegw, postgres, valkey, grafana) can
reach it, and `make compose-config` fails when one is put on either network
([deployment architecture](../architecture/deployment-architecture.md#single-host-topology-v1-implemented)).
Prometheus's API is still reachable from every container on `backend`: it
shows the metrics and which alerts fire, but cannot silence or change
anything (its admin and lifecycle APIs are off). Do not publish port 9093
or 9090 beyond `127.0.0.1`: whoever reaches Alertmanager can silence every
alert or send made-up ones.

### Heartbeat

Every alert above needs the host, Docker, Prometheus and Alertmanager to
work, so none of them can report that one of these is down. The rule
`RouteVPNHeartbeat` therefore always fires, and Alertmanager sends it to one
place only: the URL in `secrets/alertmanager/heartbeat_url`, one `POST`
every 5 minutes for as long as all four work. Put there the address of a
check at a service outside the host that tells you when the requests stop
(a "heartbeat" or "dead man's switch" check; let it expect a request every
5 minutes and wait 10 more before it alarms).

Without that file the heartbeat goes nowhere, and nothing tells the
operator that the host or the monitoring itself is down.
`test-delivery.sh` uses the same alert to see that Prometheus reaches
Alertmanager.

## Alerts and first response

| Alert | Likely causes | First steps |
|---|---|---|
| `RouteVPNTargetDown` | container down or crash-looping, ops port unreachable | `docker compose ps`, `docker compose logs --tail=200 <svc>`. For `routevpn-nodegw`: a gateway that refuses to start logs `process failed` with the reason ([configuration.md](configuration.md#startup-checks)); while it is down every node will turn unhealthy. |
| `RouteVPNTargetsMissing` (critical) | No scrape target at all for `routevpn-api`, `routevpn-worker` or `routevpn-nodegw` for 2 minutes: every replica of that service is stopped or was never started (targets come from Docker's DNS, which lists running containers only) | `docker compose ps -a`; the service's logs; `docker compose up -d <service>` |
| `RouteVPNDependencyDown` | DB or Valkey down, schema behind (`dependency="schema"`) | check the dependency container. For schema: run `migrate up`. |
| `RouteVPNHighServerErrorRate` | dependency errors, bugs; also deliberate 503s (`no_server_available`, `payment_provider_unavailable`), which count as 5xx in the metrics | filter logs `level=ERROR`, group by `route`. Use `request_id` to trace. Deliberate 503s are logged as warnings (`msg="service unavailable"` with the `code`): if those dominate, the fleet has no free capacity, or clients offer online payment that is not configured. |
| `RouteVPNDeadJobsIncreasing` | handler bug, permanent upstream failure | `SELECT kind, last_error … WHERE status='dead'` ([schema-reference.md](../database/schema-reference.md#useful-operator-queries)) |
| `RouteVPNJobBacklog` | too few workers, slow handlers, stuck dependency | `routevpn_jobs_in_flight` vs. `WORKER_CONCURRENCY`. Scale workers. For `queue="provisioning"`: check that some worker has `provisioning` in `WORKER_QUEUES`. |
| `RouteVPNJobLeaseExpiries` | worker OOM-killed or crashed, timeouts too short | `docker compose logs worker`, container restarts, memory limits |
| `RouteVPNDBPoolSaturated` | slow queries, pool too small | `pg_stat_activity` (filter `application_name`), raise `DATABASE_MAX_CONNS` carefully |
| `RouteVPNRefreshTokenReuse` | stolen refresh tokens, or a client refreshing concurrently | audit log `action=auth.refresh_token_reused` (metadata `user_id`); look for one client version or one user |
| `RouteVPNLoginRateLimited` | credential stuffing, a misbehaving client | audit `auth.login_failed` grouped by `client_ip`; edge blocks if one source |
| `RouteVPNRateLimiterErrors` | Valkey down or unreachable from the API or the node gateway | Valkey container and `routevpn_dependency_up{dependency="valkey"}`; the `rule` label says which limit (`nodegw.register.ip` is node enrolment). Sign-ins return 503 and enrolments `Unavailable` until it recovers (fail closed by design). Heartbeats and renewals are not rate limited. |
| `RouteVPNPeriodicTaskFailing` | DB errors in `auth_cleanup`, `node_health_sweep`, `node_heartbeat_prune` or another worker task | worker logs `msg="periodic task failed"`. A failing `node_health_sweep` means silent nodes are **not** being marked unhealthy and `routevpn_nodes` is stale. A failing `wallet_auto_renew` logs `msg="automatic renewal failed"` for each customer (`user_id`, `subscription_id`): nothing was charged, it tries again every 5 minutes, and the plan ends if the cause is not fixed before the end of the term. |
| `RouteVPNPeriodicTaskOverdue` (warning) | For 5 minutes a periodic task has not succeeded for longer than twice its interval plus its timeout (`routevpn_periodic_overdue_after_seconds{task}`): it fails, times out (a slow statement), or no worker replica runs it. Unlike `RouteVPNPeriodicTaskFailing` it also fires for a task that hangs or never starts. Uses `max` over replicas, so one healthy replica clears it | `time() - routevpn_periodic_last_success_timestamp_seconds` by `task`; worker logs `msg="periodic task failed"` with that `task`; for `vpn_fleet_health` the overview's `coverage_measured_at` stops moving and its coverage turns `null` after 10 minutes. A slow fleet health run: `EXPLAIN (ANALYZE)` of its coverage statement (`provisioning.fleetCoverageSQL`). |
| `RouteVPNNodeUnhealthy` | An enabled node is `unhealthy` for 2 minutes: no heartbeat for 45 s (`heartbeat_missed`: node or Agent down, network or firewall between node and Core, node certificate revoked or expired, gateway down), or the Agent reported its VPN engine `degraded`/`down` (`engine_degraded`, `engine_down`) | `GET /api/v1/admin/nodes?health=unhealthy` shows `health_reason`, `last_heartbeat_at` and the latest heartbeat. All nodes at once: check the `nodegw` target and the gateway port/firewall first. One node: the Agent's logs on that node, then gateway logs for its `node_id` (`msg="agent call"`, `msg="node certificate rejected"`). Recovery is automatic after 3 good heartbeats and enqueues a reconcile. Take a node out of rotation with `/disable`, `/maintenance` or `/drain` meanwhile. |
| `RouteVPNNodeTunnelFailing` | The worker's routine connection probe (`NODE_PROBE_EVERY`, ADR-0039) failed twice in a row on an enabled node whose Agent still reports healthy: customers probably cannot connect (UDP port blocked by the provider or a firewall, AmneziaWG inbound broken, forwarding or NAT off). The node stays enabled. | The node page (`GET /api/v1/admin/nodes/{id}`): `probe.last_error`, `probe.failing`, the stage (`handshake`, `traffic`). Probe the node again from the node page after a fix; the next success clears it. Take the node out of rotation with `/disable` or `/drain` if it stays failing ([node-setup.md](node-setup.md)). |
| `RouteVPNNodeLatencyHigh` (info) | An enabled node's heartbeat round trip to the Core averaged above 500 ms over 5 minutes, for 15 minutes (Agent 0.1.3 or later reports it) | The node page's latency chart; the path between the node and the Core (provider, routing). Nothing breaks on its own; commands just take longer. |
| `RouteVPNNodeDiskFilling` (warning) | An enabled, healthy node's root filesystem has been at least 90% full for 15 minutes (Agent 0.1.3 or later reports it) | The node page's System panel and disk chart. Free space on the node (old logs, journal: `journalctl --vacuum-size=200M`, unused images) or grow the disk; a full disk stops 3x-ui and the Agent from saving their state. |
| `RouteVPNNodeOverloaded` (info) | An enabled, healthy node's 15-minute load average has exceeded its CPU cores for 30 minutes (Agent 0.1.3 or later) | The node page's CPU, load and peers charts. Drain the node or lower its capacity so new customers go elsewhere, or give it more CPU. |
| `RouteVPNNodeNeverReported` | An enabled node has been `unknown` for 5 minutes: it enrolled (or re-enrolled) but never sent a heartbeat, so the health sweep cannot mark it unhealthy | The Agent on that node: did it store the new certificate and start heartbeating? Gateway logs for its `node_id`. Disable the node until it reports. |
| `RouteVPNNodeGatewayCertificateExpiring` | A certificate the gateway uses expires in under 14 days (for 1 h); the `certificate` label says which: `server` (gateway TLS certificate), `issuing_ca`, `trust_anchor` (root CA) | `server`: on a host that CI deploys to, `sudo /opt/routevpn/current/scripts/bootstrap-server.sh --renew-gateway-cert` ([pki.md](pki.md#renewing-the-gateway-certificate)); elsewhere issue a new one and overwrite the files in place ([deployment.md](deployment.md#rotating-the-gateway-tls-certificate)). It is reloaded within 30 s. After its last day nodegw does not start again and deploys are refused. `issuing_ca`: rotate it per [pki.md](pki.md) and restart `nodegw`; until then node certificates are issued with ever shorter lifetimes (capped at the CA's expiry), and with less than 1 h left enrolment and renewal fail with `Unavailable`. `trust_anchor`: plan the root CA renewal ([pki.md](pki.md)); every Agent's trust bundle changes. |
| `RouteVPNNodeAuthenticationFailures` | More than 5 rejected node certificates in 15 minutes: a node still dialing with a revoked certificate (revoked by an admin, superseded by a renewal or re-enrolment), a certificate unknown to this database (decommissioned node, database restored from an older backup), or an identity mismatch | Gateway logs `msg="node certificate rejected"` grouped by `reason` (`revoked`, `unknown_certificate`, `expired`, `identity_mismatch`, `no_node_identity`), `serial` and `remote`. Legitimate node: issue an enrolment token and re-enrol it. Unknown source: block it at the firewall. **`identity_mismatch` is a security incident** (a certificate signed outside the Core; audit `nodes.identity_mismatch`): follow the issuing CA compromise response in [certificate-management.md](../security/certificate-management.md#compromise-response). |
| `RouteVPNNodeEnrolmentRejected` | More than 3 rejected enrolments in 15 minutes: an enrolment token reused (an Agent retrying after it already enrolled, or a leaked token), expired (tokens live 1 h), revoked, malformed or guessed | Gateway logs `msg="node enrolment rejected"` (`reason`: `unknown`, `used`, `revoked`, `expired`) and `msg="agent call"` with `method="RegisterNode"` and `remote`; audit `nodes.enrolment_rejected` for known tokens. Issue a fresh token for a legitimate node. Attempts beyond 10 per minute per address are refused by the rate limiter (`ResourceExhausted`) and are counted in `routevpn_ratelimit_decisions_total{rule="nodegw.register.ip",result="limited"}`, not in this alert. |
| `RouteVPNPeerProvisioningFailures` | More than 3 peers failed to provision in 15 minutes: Agents reject `EnsurePeer` (`INVALID_ARGUMENT`), or a node stayed unreachable until the attempts ran out | `GET /api/v1/admin/peers/{id}` shows `last_error` and the events; `SELECT node_id, last_error, count(*) FROM vpn_peers WHERE status = 'failed' AND updated_at > now() - interval '1 hour' GROUP BY 1, 2`. One node: its Agent's logs. |
| `RouteVPNAgentCommandsRejected` | An Agent answered `INVALID_ARGUMENT`: a Core/Agent contract mismatch (versions), or the 3x-ui adapter refusing input | Worker logs for the job, the Agent's logs for the `command_id`; compare the Agent version with the protocol docs. |
| `RouteVPNAgentCommandTimeouts` | Commands get no result within 20 s: the gateway cannot deliver (stream dropped, send queue full: `msg="agent stream send queue full"`), or the Agent or 3x-ui is stalled | Gateway logs for the node, `routevpn_nodegw_streams`, the Agent's logs. Jobs retry on their own. |
| `RouteVPNNoAgentStreams` | No gateway holds any Agent stream while nodes are enabled: gateway restart loop, firewall, or every Agent down | `nodegw` target and logs (`agent stream opened`); one Agent's logs. Nothing can be provisioned or revoked meanwhile; revocations wait and complete when the Agents reconnect. |
| `RouteVPNEngineOutOfSync` | A Core-managed VPN engine (ADR-0035) has been `key_mismatch`, `pending` or `failed` for 15 minutes: its Agent refuses `EnsureEngine` or `ExportEngineKey`, the node is offline, or (`key_mismatch`) a reinstalled node runs another key and no settings exist to push. It gets no new peers meanwhile. | Engine states and `last_error`: `SELECT n.name, m.engine_id, m.sync_attempts, m.last_error FROM vpn_managed_engines m JOIN vpn_nodes n ON n.id = m.node_id WHERE m.last_error IS NOT NULL`; `routevpn_vpn_engine_syncs_total{outcome="failed"}` by `action`; worker logs `msg="engine sync failed"`; the Agent's logs. `key_mismatch`: save the settings (the key is pushed with them). The scan retries with backoff up to 15 minutes. ([engine-settings.md](../modules/engine-settings.md)) |
| `RouteVPNNodeSyncSealStalled` (critical) | For 5 minutes a sync node (ADR-0048 revision sync) has had a change older than 5 minutes that is not sealed into a revision: the worker's `node_sync_seal` task fails or no worker runs, and the gateways fail to seal too. Sync nodes get no new peers and no revocations | Worker logs `msg="periodic task failed"` with `task=node_sync_seal`, `RouteVPNPeriodicTaskFailing`, database errors. `SELECT node_id, count(*), min(created_at) FROM vpn_node_changes WHERE revision IS NULL GROUP BY node_id`. |
| `RouteVPNNodeSyncRevokePending` (critical) | For 2 minutes a peer of a sync node has been `revoking` for more than 5 minutes (from its revocation request) without the node's confirmed removal. The gauge reads `vpn_peers` only, so it fires whatever the cause and is not cleared by retention pruning the change row: the node is offline or cannot reach the gateway; delivery is stuck (`routevpn_vpn_node_sync_lag_seconds`, `routevpn_nodegw_sync_acks_total{outcome=~"invalid.*\|timeout"}`); the node stored the removal but its engine keeps failing to remove the key (`routevpn_vpn_node_sync_revoke_unconfirmed_seconds` above zero, `vpn_peers.last_apply_error`); or results were lost (`routevpn_nodegw_sync_apply_failures_total`, `routevpn_nodegw_sync_events_dropped_total{event="peer_apply"}`). The key may still work on that node. A node that is gone for good keeps it firing until it is decommissioned | `SELECT p.id, p.node_id, p.last_apply_error, p.apply_failed_at, p.revoke_requested_at FROM vpn_peers p JOIN vpn_node_sync s ON s.node_id = p.node_id WHERE p.status = 'revoking' ORDER BY p.revoke_requested_at`; the Agent's logs (engine remove and read-back). An operator reconciliation (`admin` snapshot) resends the removal; disabling `NODE_SYNC_ENABLED` moves every node back to the mailbox. |
| `RouteVPNNodeSyncRemoveFailed` (warning) | In the last 15 minutes a sync node reported a failed `REMOVE` for a peer the Core already counts as `revoked` or `failed` (`routevpn_nodegw_sync_results_dropped_total{reason="remove_failed"}`, started at 0 by the gateway; a series that first appears above 0 fires too): revoked by a mailbox reconciliation after a leave, by decommissioning, or confirmed earlier. The key may still be in the node's engine; no pending gauge shows it, because the peer is final | Gateway logs for the node, the Agent's engine logs (remove and read-back). An operator reconciliation (`admin` snapshot) sends the removal again; the Agent's local reconcile retries it. |
| `RouteVPNMailboxRevokePending` (critical) | For 5 minutes a peer of a node without a sync row (the mailbox path, including a node that just left revision sync) has been `revoking` for more than 15 minutes. A connected node removes it within seconds; 15 minutes is past the revocation job's normal retries (offline: every 30 s; failed commands: from 2 s, doubling, which passes 15 minutes only after about eight failures) and one periodic reconciliation. The node is offline or keeps failing the removal; the key may still work there | `SELECT p.id, p.node_id, p.last_error, p.revoke_requested_at FROM vpn_peers p WHERE p.status = 'revoking' AND NOT EXISTS (SELECT 1 FROM vpn_node_sync s WHERE s.node_id = p.node_id) ORDER BY p.revoke_requested_at`; the `vpn.revoke_peer` jobs and `routevpn_vpn_agent_commands_total{kind="revoke_peer"}`; the node's status. Decommission a node that is gone for good. |
| `RouteVPNFleetAddressesLow` (warning) | For 15 minutes over 90% of a family's fleet addresses are live or in quarantine. Near the end new devices get no fleet address and use session peers | `routevpn_vpn_fleet_addresses`; `SELECT count(*) FILTER (WHERE released_at IS NULL), count(*) FILTER (WHERE quarantine_until > now()) FROM device_addresses`. The 30-day reclaim frees unused addresses (`routevpn_vpn_fleet_address_reclaims_total`). A /16 holds 65,532 devices: plan an IPv6-only fleet or a second deployment before it fills. |
| `RouteVPNFleetAddressesExhausted` (critical) | The API refused a fleet address on a fleet connect in the last 15 minutes: the pool is full | As above. Connects still work on session nodes; `scope=fleet` connects of new devices answer 503. |
| `RouteVPNFleetRenewalLate` (critical) | For 10 minutes a live fleet installation's `not_after` is within the hour (or past) while its subscription runs longer: the node will remove a paying device on its own | `SELECT p.id, p.node_id, p.not_after, s.ends_at FROM vpn_peers p JOIN subscriptions s ON s.user_id = p.user_id AND s.status = 'active' WHERE p.scope = 'fleet' AND p.status IN ('provisioning', 'active') AND p.not_after < now() + interval '1 hour' AND s.ends_at > p.not_after`; the worker log of `vpn_fleet_renewal_sweep` and `vpn.fleet_reconcile_device`; whether the node stores revisions (`RouteVPNNodeSyncLagging`). |
| `RouteVPNFleetCoverageGap` (warning) | For an hour eligible devices lack an active installation on healthy fleet nodes that serve them | `routevpn_vpn_fleet_nodes` (`sync_hold`: the node joined revision sync less than 10 minutes ago, which repeats if it keeps leaving, see `RouteVPNNodeSyncCycling`; `waiting_snapshot`: the Agent has stored no first snapshot; `throttled`: 4,096 pending installations the Agent has not applied), `routevpn_vpn_fleet_installations{status="provisioning"}`, failed apply results (`vpn_peers.last_apply_error`), the worker log of `vpn_fleet_reconcile`. A first backfill of many devices can approach the hour. |
| `RouteVPNFleetReconcileBacklog` (warning) | For 45 minutes the reconciler has unwanted installations beyond its batch, or renewals the sweep did not write | The worker log of `vpn_fleet_reconcile` and `vpn_fleet_renewal_sweep`; database errors. |
| `RouteVPNFleetKeyShared` (warning) | A device key had handshakes on two or more nodes in two 3-minute windows in a row: most likely copied to another device. Nothing is blocked | `SELECT * FROM vpn_key_share_suspects WHERE streak >= 2 ORDER BY last_seen_at DESC`; the device's sessions. A device switching nodes back and forth within minutes can count too. Revoke the device (its owner re-creates it) if the key leaked. |
| `RouteVPNNodeSyncLagging` (warning) | For 10 minutes a sync node with an open Agent stream has not durably stored a sealed revision older than 10 minutes: its Agent fails to store (`routevpn_nodegw_sync_acks_total{outcome="unavailable"}`), refuses `PeerSync` as invalid (`outcome=~"invalid_argument|invalid"`, a Core/Agent version mismatch), answers nothing (`timeout`), or a snapshot never finishes. Its revocations wait too. Offline nodes are not counted | Gateway logs for the node (`msg="the Agent refused a PeerSync as invalid; backing off"`, `"no answer to a PeerSync; sending again"`, `"snapshot transfer started"`), `SELECT * FROM vpn_node_sync WHERE durable_revision < desired_revision`, the Agent's logs and version. A request for a fresh snapshot: the admin reconcile endpoint. |
| `RouteVPNNodeSyncCycling` (warning) | More than 3 nodes of a class (`fleet`: opted into the fleet; `standard`) left revision sync in the last hour (`routevpn_nodegw_sync_cycles_total{class}`, counted by the gateway on every leave). A node that keeps leaving and joining is refused fleet installations by the 10-minute sync hold, and each leave revokes its installations; on purpose, it would let a node's operator pull every device's installation off and on | Gateway logs `msg="node left revision sync; reconciling by the mailbox"` (with `class` and the node); `SELECT node_id, created_at FROM vpn_node_sync ORDER BY created_at DESC`; the Agent's logs and version on those nodes. Opt a misbehaving fleet node out (`PUT /api/v1/admin/nodes/{id}/fleet` `{"enabled": false}`) or drain it. |
| `RouteVPNPaymentsHeldForReview` | A provider reported an amount or currency that differs from the invoice, a second payment for a settled invoice, or a refused fulfilment (another current plan, inactive account) | `GET /api/v1/admin/payments?status=review`; read `review_reason`. Approve with the received amount (`…/approve`), or return the money (`…/refund` with the full received amount). |
| `RouteVPNWebhookInvalidSignatures` | Forged requests, or the provider's signing secret was rotated without updating the Core | Compare the provider dashboard's secret with the `_FILE` secret. If unchanged, treat it as probing: the edge rate limit applies, and nothing is stored. |
| `RouteVPNWebhookErrors` | Database trouble, or an adapter returning invalid events | API logs for `payments` with the request ID; `payment_events` keeps verified events only. The provider retries delivery. |
| `RouteVPNWalletUnreconciled` (critical) | The daily check found customers whose balance is not the sum of their ledger rows, or whose approved top-ups or payments with the wallet do not match the rows: a bug, or somebody changed the database directly | Worker logs `msg="wallet does not match its ledger"` (`user_id`, the first 20). Compare `customer_wallets`, `customer_wallet_transactions ORDER BY id`, `wallet_topups` and `payments` (`provider = 'wallet'`: `amount_minor`, `refunded_minor`) of the account with each other and with the audit log. Treat it as a security incident until the cause is known ([incident-response.md](incident-response.md)). A correction is a new ledger row, never an update. The gauge is measured again after a day, or when the worker restarts. |
| `RouteVPNWalletTopupsWaiting` (warning) | A customer sent money over two hours ago and nobody decided on the top-up | `GET /api/v1/admin/wallet/topups?status=pending` (the payments page of the dashboard): find the TrxID in the bKash or Nagad account, then approve or reject. If the payment came from somebody else, reject it: that frees the TrxID for its owner. |
| `RouteVPNNotificationDeliveryFailing` | SMTP down, credentials rejected, recipients bouncing | Worker logs (`notifications.send`); `SELECT template, last_error FROM notifications WHERE status = 'failed' ORDER BY created_at DESC LIMIT 20`. Delivery failures never undo the business change. |
| `RouteVPNCardGuessing` | Someone is trying random card numbers, or a printed batch has a typo | Activation is limited to 10 per hour per address, redemption to 10 per account and 30 per address, and all failures together to a fleet-wide budget (next row). Look for the source IPs in the edge logs. If a whole batch fails, check the printout's numbers against the batch hints in the Card Manager, and suspend the batch if it leaked. |
| `RouteVPNCardGlobalLimitReached` (warning) | The fleet-wide budget of failed card attempts is used up (250 failures in 15 minutes refuse activation, 1000 refuse redemption, `endpoint` label): guessing from many addresses. **Every** card activation is answered `429` until the 15-minute window ends, so new customers cannot activate cards; signed-in renewal continues unless `endpoint="redeem"` fires too. | `routevpn_cards_failed_attempts_total` by endpoint and `routevpn_cards_rejected_total` show the guessing; the edge logs show the sources of `POST /api/v1/cards/activate` with `422`. Block the sources at the edge (Nginx, firewall, upstream provider); the budget then recovers within 15 minutes. A printed batch with wrong numbers looks the same: check it as for `RouteVPNCardGuessing`. Do not flush Valkey to lift the refusal while the guessing continues. |
| `RouteVPNUsageSamplesRejected` | An Agent reports peers that are not on its node, or invalid counters: an Agent bug, or a misbehaving node | Gateway logs for the node; compare the Agent's version. Samples are dropped, and accounting for valid peers continues. |
| `RouteVPNWALArchiveFailing` (critical) | For 10 minutes the last WAL archive failure is newer than the last success: the `pgarchive` volume is full, a permission problem, or `archive-wal.sh` found an archive file with the same name and different content (it never overwrites one). WAL accumulates in `pg_wal` and point-in-time recovery stops at the last archived file. | On the primary: `SELECT * FROM pg_stat_archiver`; the primary's logs (`docker compose logs postgres`, or `postgres-standby` after a failover; lines from `archive-wal:`); free space of the archive volume. Fix the cause; PostgreSQL retries the same file by itself ([backup-restore.md](backup-restore.md#point-in-time-recovery)). Expected during a host rebuild, between the first deploy and the restore ([disaster-recovery.md](disaster-recovery.md#host-rebuild-on-a-host-that-ci-deploys-to)). |
| `RouteVPNWALArchiveStale` (warning) | Archiving is on, but no WAL file was archived for over 30 minutes (for 10 minutes). With `POSTGRES_ARCHIVE_TIMEOUT` (default 300 s) and constant background writes a file is archived every few minutes, so archiving has stalled and the recovery point is getting older. Also fires when the worker stops refreshing the metrics. | `pg_stat_archiver` (`last_archived_time`, `failed_count`) and the PostgreSQL logs; `routevpn_periodic_runs_total{task="backup_status"}` and `RouteVPNPeriodicTaskFailing` for the worker side. |
| `RouteVPNBackupStale` (warning) | Archiving is on, but the newest full or incremental base backup finished more than 26 hours ago (for 1 hour). Logical dumps (`scripts/backup.sh`) do not count. A deployment that never recorded a base backup fires too. | `SELECT kind, label, finished_at FROM backup_runs ORDER BY finished_at DESC LIMIT 5`; the schedule and output of `scripts/pitr-backup.sh` (it records a run only after `pg_verifybackup` passed). Take one now: `scripts/pitr-backup.sh full` (on a host that CI deploys to: `sudo systemctl start routevpn-pitr-full.service`). A new host fires until its first base backup. Recovery replays WAL from the newest base backup, so recovery takes longer the older it is. |
| `RouteVPNOffsiteWALStale` (warning) | Archiving is on, but no WAL copy by `scripts/offsite-copy.sh` succeeded for over 30 minutes (for 10 minutes). The RPO for the loss of the host is growing. | `journalctl -u routevpn-offsite-wal -n 50` (and `systemctl status routevpn-offsite-wal.service`). The last line of a failed run starts with `offsite-copy: FAILED (wal): WAL`; the cause is in the lines above it: credentials, bucket, network, `BACKUP_AGE_RECIPIENT`, no running PostgreSQL primary, or a full disk (`/var/tmp` for staging, `/var/lib/routevpn/offsite` for the state). Fix the cause and start it: `systemctl start routevpn-offsite-wal.service` (or wait for the timer). Nothing has to be cleaned up after a run that stopped half-way: the next run asks the bucket which of the waiting files it already holds, records those (`WAL: N files were already in the bucket`) and uploads the rest. Never delete objects in the bucket for this, and there is no need to delete `/var/lib/routevpn/offsite/wal-copied` (doing so is harmless: it is rebuilt from one listing). `immutable file modified` in the journal means two copies ran at the same time (a second host writing to the same bucket and prefix, or a run started by hand on a host without `flock`): stop the other one; the next run repairs it. `SELECT label, finished_at FROM backup_runs WHERE kind = 'offsite_wal' ORDER BY finished_at DESC LIMIT 3` shows the last success ([backup-restore.md](backup-restore.md#off-host-copies)). A host fresh from `bootstrap-server.sh` fires this alert and the next one until `offsite.env` is written and the two timers are enabled ([ci-deploy.md](ci-deploy.md#backups)). |
| `RouteVPNOffsiteBackupStale` (warning) | Archiving is on, but no daily run of `scripts/offsite-copy.sh all` copied the base backups and the dumps for over 26 hours (for 1 hour). A failing WAL copy alone does not fire it (that is the alert above). Also fires on a deployment that never set up off-host copies. | `journalctl -u routevpn-offsite -n 100`. Each copy reports for itself (`base: FAILED`, `logical: FAILED`), and the last line names all that failed (`offsite-copy: FAILED (all): base logical`). Besides the causes above: `logical: <user> cannot read <directory>` (the units run as root; do not change the owner or mode of `/var/backups/routevpn`); `ERROR: <dump> does not match its checksum`, `is missing` or `cannot read` (that dump is skipped and the others are copied: remove or replace it together with its `.json`); a base backup removed by the prune while it was copied. Then `systemctl start routevpn-offsite.service`: it uploads only what the bucket lacks. A base backup whose copy was interrupted goes up again as `<id>.2.tar.age`; the archive that was left is not used and stays until the bucket's lifecycle removes it. |
| `RouteVPNBackupRunnerDown` (warning) | The dashboard's backup runner on the database host has not reported for over 10 minutes (for 5 minutes); quiet on a host that never ran it. Backups, copies and restores asked for in the dashboard wait, and the dashboard's destinations receive no WAL. The systemd timers keep making the local backups. | `systemctl status routevpn-backup-runner.service` and `journalctl -u routevpn-backup-runner.service -n 50`. Its timer starts it again within 5 minutes; if it keeps stopping, the journal says why (no running PostgreSQL, the key file of `totp_encryption_key` not found, the lock held). `systemctl list-timers routevpn-backup-runner.timer` must show the timer ([backup-restore.md](backup-restore.md#the-backup-runner)). |
| `RouteVPNBackupVerifyStale` (warning) | No test restore of a dump has succeeded for over 35 days (for 1 hour), counted from the first logical dump until the first test restore; quiet while there is no dump. Nothing is broken yet: nobody has proven lately that a backup can be restored. | Admin → Backups → **Test restore…** on the newest dump, preferably in a destination's listing (the copy a lost host leaves), with the age identity, your password and an authenticator code ([backup-restore.md](backup-restore.md#test-restores)). If it fails, the operation's log says at which step (checksum, free space, row counts, migrations, audit chain); a failing dump is a backup that would not restore, so fix that first. By hand: `scripts/restore.sh <dump> --verify`. |
| `RouteVPNBackupDestinationStale`, `RouteVPNBackupDestinationWALStale` (warning) | Archiving is on and one dashboard destination (label `destination`) received no daily copy for over 26 hours (for 1 hour), or no WAL for over 30 minutes (for 10 minutes). A new or changed destination counts from that moment; a disabled one is not watched. | In the dashboard: **Admin → Backups**, **Test** the destination (credentials, bucket, network) and read the log of the last copy operation. A WAL copy's failures are in the runner's journal (`journalctl -u routevpn-backup-runner.service | grep 'destination'`). Fix the destination or disable it. |
| `RouteVPNAlertNotificationsFailing` (critical) | Alertmanager gave up on a notification in the last 15 minutes. The labels say which: `receiver_name` is `operator` (the alerts) or `heartbeat`, `integration` is `email` or `webhook`. The relay refuses the connection, the password or the recipient; the webhook or the heartbeat service is down or answers with an error. A failing notification is retried for up to 5 minutes (the heartbeat: 1 minute) before Alertmanager gives up and counts it, so this fires up to that long after the trouble starts. **A channel cannot report its own failure:** the alert reaches the operator only through a channel that still works. With e-mail alone, a broken relay stays silent. | `$COMPOSE logs --since 30m alertmanager` (lines `Notify attempt failed` and `Notify for alerts failed`, with the reason in `err=`); then [test the delivery](#testing-the-delivery). After a change of the relay's password: `secrets/alertmanager/smtp_password` has to change with `SMTP_PASSWORD`. |
| `RouteVPNHeartbeat` (severity `none`) | Nothing is wrong: it always fires and is sent to the [heartbeat](#heartbeat) URL only, never to the operator. | When the external check alarms because the requests stopped: is the host up, does Docker run, `$COMPOSE ps prometheus alertmanager`. |

The recovery alerts (group `routevpn-recovery`) read metrics the worker's
`backup_status` task sets every minute from `pg_stat_archiver` and the
backup catalogue (`backup_runs`, migration 00022)
([modules/monitoring.md](../modules/monitoring.md#metrics)). They use
`max()` across worker replicas.

### Alert rule tests

`configs/prometheus/alerts_test.yml` holds `promtool` unit tests: they feed
synthetic series and state which alerts must fire. They cover the three
recovery alerts, `RouteVPNTargetsMissing`, `RouteVPNAuditChainBroken`, the
three revision sync alerts (`RouteVPNNodeSyncSealStalled`,
`RouteVPNNodeSyncLagging`, `RouteVPNNodeSyncRevokePending`, including
two worker replicas and short spikes that must not fire),
`RouteVPNNodeSyncRemoveFailed` (only its own drop reason),
`RouteVPNMailboxRevokePending` (a 10-minute retry does not fire),
`RouteVPNPeriodicTaskOverdue` (an overdue and a healthy task, two
replicas), `RouteVPNNodeSyncCycling` (two leaves an hour over two gateways
do not fire), the six
fleet alerts (each with a case that must not fire: 85% of the addresses, a
short late renewal, a backfill closing within the hour, a create backlog),
the two wallet alerts (two replicas, a worker restart, a top-up decided in
time) and the two alerts about the delivery itself; `alerts_days_test.yml` covers
`RouteVPNBackupVerifyStale`, evaluated hourly over 40 days. `make prom-check` runs
`promtool check config` on `prometheus.yml`, `promtool check rules` on
`alerts.yml` and `promtool test rules` on the tests (in the Prometheus
image), and then `configs/alertmanager/entrypoint_test.sh` in the
Alertmanager image, run like the service (its user, a read-only root): the
configuration `entrypoint.sh` writes for each way to set the receiver must
pass `amtool check-config` and route alerts as described above, mistakes
must be refused, Alertmanager must start with it, and `test-delivery.sh`
must report a missing receiver, a failing webhook, a failing heartbeat URL
and a delivery that works (to a second Alertmanager that stands in for the
webhook), also when it is repeated and after a secret file changed without
a restart. CI runs it in `.github/workflows/docker.yml`. Change a threshold
together with its test.

Dead `payments.process` jobs whose error says *invalid amount or currency*
mean the provider adapter returned unusable data. Nothing was recorded, and
the event is still unprocessed (`payment_events.processed_at IS NULL`).
Fix the adapter, then re-run the job.

## Revision sync

Nodes whose Agent reports `peersync.v1` with the `awg` backend get their
peers as revisions on the Connect stream (ADR-0048 Phase 2B,
[vpn-provisioning.md](../modules/vpn-provisioning.md#revision-sync-adr-0048-phase-2b)).
All label values are fixed sets.

| Metric | Process | Labels | Meaning |
|---|---|---|---|
| `routevpn_vpn_node_sync_nodes` (gauge) | worker | none | Nodes with a `vpn_node_sync` row, as of the last `node_sync_seal` run (every 30 s) |
| `routevpn_vpn_node_sync_oldest_pending_seconds` (gauge) | worker | none | Age of the oldest change of any sync node not yet sealed into a revision; normally under 40 s; alert `RouteVPNNodeSyncSealStalled` |
| `routevpn_vpn_node_sync_lag_seconds` (gauge) | worker | none | Largest age, over sync nodes with an open stream, of the oldest sealed change the node has not durably stored; alert `RouteVPNNodeSyncLagging` |
| `routevpn_vpn_node_sync_revoke_unconfirmed_seconds` (gauge) | worker | none | Over sync nodes with an open stream, the age of the oldest `revoking` peer whose remove the node has durably stored (change row at or below `durable_revision`) without an engine result, from the later of the revocation request and the sealing; normally seconds. Diagnostic (stored but not confirmed); the alert uses the next gauge |
| `routevpn_vpn_node_sync_revoke_pending_seconds` (gauge) | worker | none | The age of the oldest `revoking` peer of any sync node, connected or not, from its revocation request, read from `vpn_peers` only (the cursor and the change log do not matter); normally seconds; alert `RouteVPNNodeSyncRevokePending` |
| `routevpn_vpn_mailbox_revoke_pending_seconds` (gauge) | worker | none | The same age over the peers of nodes without a sync row (the mailbox path, and a node in the window after it left revision sync), connected or not, from `vpn_peers` only; updated by the worker's `node_sync_seal` task every 30 s whether or not revision sync is on; normally seconds; alert `RouteVPNMailboxRevokePending` |
| `routevpn_vpn_node_sync_jobs_total` | worker | `kind` (`vpn.provision_peer`, `vpn.revoke_peer`), `outcome` (`present`, `written`, `fleet_refused`) | Provisioning jobs of sync nodes that used the change log instead of the mailbox; `written`: the job wrote a change that committed while the node joined (also logged at info); `fleet_refused`: a job for a fleet installation on a node without a sync row, ended without a mailbox command (fleet rows travel only by revision sync; logged as a warning) |
| `routevpn_nodegw_sync_messages_total` | gateway | `mode` (`delta`, `snapshot_begin`, `snapshot_chunk`, `snapshot_end`, `remove_only`) | `PeerSync` messages sent |
| `routevpn_nodegw_sync_acks_total` | gateway | `outcome` (`ok`, `failed_precondition`, `unavailable`, `invalid_argument`, `invalid`, `timeout`, `late`) | Answers to `PeerSync`; `invalid_argument` and `invalid` back off a minute and mean a contract mismatch (`invalid` includes answers that claim no disagreement or no progress: `FAILED_PRECONDITION` for a delta at the reported cursor or for `REMOVE_ONLY`, `OK` for a delta with a cursor below its `to_revision`, `OK` for `SNAPSHOT_CHUNK` *i* that does not count chunk *i* stored, `OK` for `SNAPSHOT_END` at another cursor than its target); resumes after `failed_precondition` back off 1 s doubling to 30 s, reset only by a recorded delta ack or a committed snapshot; `failed_precondition` to snapshot messages doubles the transfer's retry backoff. Every fixed label value of the gateway's sync counters starts at 0 |
| `routevpn_nodegw_sync_membership_total` | gateway | `event` (`joined`, `resumed`, `left`, `refused`) | Nodes joining revision sync (new row), resuming on a new stream, leaving it (no `sync_status`: back to the mailbox) or refused (no `peersync.v1` with `awg` within 30 s) |
| `routevpn_nodegw_sync_resume_total` | gateway | `decision` (`delta` or a snapshot reason: `cursor_unknown`, `cursor_pruned`, `cursor_regressed`, `node_mismatch`, `digest_mismatch`, `agent_request`, `admin`) | Resume decisions from the Agent's cursor. `cursor_regressed` and `node_mismatch` after a restore are expected; otherwise they mean a node's store was replaced or a misbehaving Agent |
| `routevpn_nodegw_sync_snapshots_total` | gateway | `reason` (the snapshot reasons) | Snapshot transfers started (a retry counts again) |
| `routevpn_nodegw_sync_requests_total` | gateway | `outcome` (`accepted`, `rate_limited`, `ignored`) | Agent `SyncRequest`s; `ignored`: before the node joined |
| `routevpn_nodegw_sync_results_total` | gateway | `outcome` (`activated`, `revoked`, `applied`, `failed`, `probe_installed`) | Engine apply results that changed something |
| `routevpn_nodegw_sync_results_dropped_total` | gateway | `reason` (`invalid`, `foreign_node`, `foreign_peer`, `stale`, `future_generation`, `not_owner`, `not_sync_node`, `repeated`, `remove_failed`, `too_many`) | Results that changed nothing; `stale` and `repeated` are normal (results are resent on every stream, unconfirmed ones every 60 s for about 10 minutes; `repeated`: a failure with the reason the peer row already records, within a minute, which writes nothing); `remove_failed`: a failed `REMOVE` for a peer that is already `revoked` or `failed`, alert `RouteVPNNodeSyncRemoveFailed`; `not_sync_node`: the node has no sync row (revision sync off, or it left); `foreign_*` and `future_generation` point to an Agent bug |
| `routevpn_nodegw_sync_snapshot_builds_total` | gateway | `result` (`built`, `reused`, `rate_limited`) | Snapshot reads of a node's state, transfers that resent the last read at an unchanged desired revision, and reads held back by the one-per-node-and-minute limit (database). Many `rate_limited`: an Agent keeps forcing snapshots (a changing `store_id`, a regressing cursor) |
| `routevpn_nodegw_sync_violations_total` | gateway | `message` (`sync_status`) | Agent messages that break the contract and are ignored with a one-minute backoff (a cursor report for another node) |
| `routevpn_nodegw_sync_events_dropped_total` | gateway | `event` (`peer_apply`, `sync_status`, `sync_request`) | Revision sync events over the per-node limit of this gateway (token buckets kept across the node's streams: `peer_apply` in results, 80,000 then 2000/s; `sync_status` 10 then 1 per 5 s; `sync_request` 5 then 1 per 10 s). Any value: a misbehaving Agent; a dropped `peer_apply` is recovered only when the Agent sends its results again |
| `routevpn_nodegw_sync_apply_failures_total` | gateway | none | Engine results that could not be recorded; each ends the Agent's stream (`UNAVAILABLE`) so it sends them again |
| `routevpn_nodegw_sync_state_failures_total` | gateway | none | Agent streams ended `UNAVAILABLE` because the node's revision sync membership could not be read at stream open, or a leave failed (the database); the next stream tries again. A lasting rate: the database |
| `routevpn_nodegw_sync_digest_checks_total` | gateway | `outcome` (`match`, `mismatch`) | Desired-set digest checks; a mismatch requests a snapshot (at most one per 15 minutes per node) |
| `routevpn_nodegw_sync_legacy_commands_dropped_total` | gateway | none | Mailbox `EnsurePeer`, `RevokePeer` and `Reconcile` commands expired instead of sent to a sync node (their jobs take the change log) |
| `routevpn_vpn_peer_ready_seconds{path="sync"}`, `routevpn_vpn_peer_revoke_seconds{path="sync"}` (histograms) | gateway | `path` = `sync` (ready also `fleet`) | Seconds from a peer's creation to its activation, and from its revocation request to the confirmed removal, by engine results (database time; the buckets below). Fleet installations' activations are observed under `path="fleet"`: a backfill of thousands of rows would otherwise swamp the session peers' connect latency |

```promql
# resume decisions in the last hour (delta, or the snapshot reason)
sum by (decision) (increase(routevpn_nodegw_sync_resume_total[1h]))
# p95 time to an active peer on sync nodes
histogram_quantile(0.95, sum by (le) (rate(routevpn_vpn_peer_ready_seconds_bucket{path="sync"}[1h])))
```

Node-reported text (failure reasons, Agent messages) is never logged at
info level: failure reasons are stored on the peer (`last_apply_error`,
at most 64 bytes) and Agent messages appear only in debug logs, cleaned
and cut to 120 bytes.

## Fleet installations

The fleet reconciler (ADR-0048 Phase 3D,
[vpn-provisioning.md](../modules/vpn-provisioning.md#fleet-reconciler-adr-0048-phase-3d))
exports these. Every label value is pre-initialised to 0. The worker's
gauges `routevpn_vpn_fleet_nodes` and the `revoke` backlog are set by
`vpn_fleet_reconcile` (every minute); addresses, installations, the
coverage gap, the `create` backlog and late renewals by `vpn_fleet_health`
(every minute, timeout 2 minutes; it also stores the snapshot that
`GET /admin/vpn/fleet` shows); others as noted. Every worker replica
reports the same values, so alerts use `max`.

| Metric | Process | Labels | Meaning |
|---|---|---|---|
| `routevpn_vpn_fleet_addresses` (gauge) | worker | `family`, `state` (`live`, `quarantined`) | Fleet addresses held by devices, and released ones in their 24 h quarantine |
| `routevpn_vpn_fleet_address_capacity` (gauge) | worker | `family` | Usable fleet addresses (65,532 for IPv4; 0 without an IPv6 pool) |
| `routevpn_vpn_fleet_installations` (gauge) | worker | `status` (`provisioning`, `active`, `revoking`) | Fleet installations |
| `routevpn_vpn_fleet_nodes` (gauge) | worker | `state` (`eligible`, `sync_hold`, `waiting_snapshot`, `throttled`) | Fleet-eligible nodes, and those that took no installation in the last run because they joined revision sync less than 10 minutes ago, their Agent has stored no first snapshot, or they hold 4,096 pending ones |
| `routevpn_vpn_fleet_coverage_gap` (gauge) | worker | none | Pairs of an eligible device and a healthy fleet node serving it without an active installation; alert `RouteVPNFleetCoverageGap` |
| `routevpn_vpn_fleet_reconcile_backlog` (gauge) | worker | `kind` (`create`, `revoke`, `renew`) | `create`: missing installations; `revoke`: unwanted ones beyond a run's batch; `renew` (set by the renewal sweep): installations whose `not_after` differs from `ends_at`; alert `RouteVPNFleetReconcileBacklog` |
| `routevpn_vpn_fleet_reconcile_duration_seconds` (histogram) | worker | none | Duration of `vpn_fleet_reconcile` runs |
| `routevpn_vpn_fleet_reconcile_changes_total` | worker | `action` (`created`, `renewed`, `revoked`) | Installations written by the periodic run, the device jobs, the renewal sweep and the reclaim |
| `routevpn_vpn_fleet_renewal_due` (gauge) | worker | none | As `backlog{kind="renew"}`, as of the last renewal sweep |
| `routevpn_vpn_fleet_renewal_late` (gauge) | worker | none | Live installations whose `not_after` is within the hour (or past) while their subscription is active and ends later; alert `RouteVPNFleetRenewalLate` |
| `routevpn_vpn_fleet_key_shared_devices` (gauge) | worker | none | Devices counting as sharing their key across nodes (`vpn_fleet_key_share`, every minute); alert `RouteVPNFleetKeyShared` |
| `routevpn_vpn_fleet_key_shared_detections_total` | worker | none | Devices that started to count as sharing their key |
| `routevpn_vpn_fleet_address_reclaims_total` | worker | `step` (`marked`, `released`, `cancelled`, `revoked_device`) | Address reclaim steps (`vpn_fleet_address_reclaim`, hourly) |
| `routevpn_vpn_fleet_mailbox_live_total` | worker | none | Live installations a mailbox reconciliation found on a node without a sync row (left out of its desired set and logged; the reconciler revokes them as `node_drained`). Any value: look at the node's sync membership |
| `routevpn_vpn_fleet_address_exhausted_total` | API | `family` | Fleet address allocations refused because the pool is full (the connect took the session path, or answered 503 for `scope=fleet`); alert `RouteVPNFleetAddressesExhausted` |
| `routevpn_vpn_fleet_address_limited_total` | API | none | Fleet address allocations refused because the account holds its cap (`VPN_FLEET_ADDRESSES_PER_USER`, default the plan's device limit); the connect took the session path. A steady rise from few accounts suggests device churn to collect addresses; no alert yet |
| `routevpn_nodegw_sync_cycles_total` | gateway | `class` (`fleet`, `standard`) | Nodes that left revision sync, by whether they were opted into the fleet (no node-ID label); alert `RouteVPNNodeSyncCycling` |
| `routevpn_periodic_last_success_timestamp_seconds`, `routevpn_periodic_overdue_after_seconds` (gauges) | worker | `task` | Every periodic task's last success (the process start until the first) and the age after which it is overdue; alert `RouteVPNPeriodicTaskOverdue` |
| `routevpn_vpn_fleet_profile_requests_total` | API | `outcome` | Network profile requests (`GET /api/v1/devices/{deviceID}/network`) by outcome: `ok`, `not_modified`, `not_found` (no such device of the caller), `unavailable` (the device has no fleet profile now, including no fleet address before its first fleet connect), `rate_limited`, `error`. A rise of `not_found` or `rate_limited` from few accounts suggests probing for fleet endpoints (threat T68); no alert yet |

```promql
# fleet address use, by family
max by (family) (routevpn_vpn_fleet_addresses{state="live"}) / max by (family) (routevpn_vpn_fleet_address_capacity)
# installations written per minute, by action
sum by (action) (rate(routevpn_vpn_fleet_reconcile_changes_total[5m])) * 60
# p95 time to an active fleet installation
histogram_quantile(0.95, sum by (le) (rate(routevpn_vpn_peer_ready_seconds_bucket{path="fleet"}[1h])))
```

## Connect latency baseline

Two histograms measure how long a new peer takes to carry traffic. They
are the baseline for the Instant Connect work, so a region switch can be
compared before and after it. No alert and no dashboard panel uses them
yet.

| Metric | Labels | Measures | Observed |
|---|---|---|---|
| `routevpn_vpn_peer_ready_seconds` (worker; the node gateway exports `path="sync"`, [Revision sync](#revision-sync)) | `path` = `provision` or `reconcile` | From the peer's `created_at` to its `activated_at`, both database time: queueing, the EnsurePeer round trip to the Agent and its retries | Once per peer, when the provisioning job (`provision`) or a node reconciliation (`reconcile`) makes it active, after that transaction commits |
| `routevpn_vpn_first_handshake_seconds` (node gateway; the worker exports it too, always empty) | none | From the peer's `activated_at` to the `started_at` of its first session, which is the first handshake the node reported | Once per peer, when its first `vpn_sessions` row is opened, and only if the peer was active by then |

Both use the buckets 0.25, 0.5, 1, 2, 3, 5, 10, 15, 20, 30, 60 and 120
seconds. A slower sample counts only in `+Inf`.

- `started_at` is the node's clock and `activated_at` is the database's.
  A node clock that runs behind can put the first handshake before the
  activation. Such a sample is observed as 0, not dropped, so a skewed
  node lowers the figures. Check `routevpn_vpn_handshakes_ignored_total{reason="future"}`
  and the node's NTP when the 0.25 s bucket looks too full.
- A peer that handshakes while it is still `provisioning` has its first
  session before its activation and is not observed at all.
- A first handshake comes only when the customer's app connects. The
  second histogram therefore includes the time before the user tries to
  connect, not only the time the node takes to apply the peer.

```promql
# p95 time to an active peer, by path (last hour; 0.5 for the median)
histogram_quantile(0.95, sum by (le, path) (rate(routevpn_vpn_peer_ready_seconds_bucket[1h])))
# p95 time from activation to the first handshake (last hour)
histogram_quantile(0.95, sum by (le) (rate(routevpn_vpn_first_handshake_seconds_bucket[1h])))
# share of new peers active within 3 s
sum(rate(routevpn_vpn_peer_ready_seconds_bucket{le="3"}[1h])) / sum(rate(routevpn_vpn_peer_ready_seconds_count[1h]))
```

## What is not measured

Prometheus scrapes the three application processes and Alertmanager, from
inside the Docker networks. No exporter for the host, the databases or the
edge is part of the stack, so these have no metric and no alert:

| Not measured | What that means |
|---|---|
| The host's disk (the Docker volumes `pgdata`, `pgarchive`, `promdata`, the backups in `/var/backups/routevpn`, the container logs) | A full disk stops PostgreSQL and the WAL archive. The first alert is then `RouteVPNWALArchiveFailing` or `RouteVPNDependencyDown`: after the fact. Look at `df -h` and `docker system df`, or use the hosting provider's disk alarm. |
| The host's memory, CPU and load; containers killed for lack of memory | Only the effects show: `RouteVPNTargetDown`, `RouteVPNJobLeaseExpiries`. |
| PostgreSQL itself: connections, locks, slow queries, table growth, replication lag of the standby | Only what the application sees is measured: `routevpn_dependency_up`, the connection pool (`RouteVPNDBPoolSaturated`), the WAL archive and the backups. |
| Valkey itself: memory, evictions, replication | Only `routevpn_dependency_up{dependency="valkey"}` and `RouteVPNRateLimiterErrors`. |
| Nginx: its own errors, rejected requests, the Origin Certificate's expiry | It writes a JSON access log and has no metrics. |
| Reachability from outside: DNS, Cloudflare, the public names, the gateway port as the nodes see it | Everything is measured from inside. When the site cannot be reached from the internet while the containers run, no alert fires (nodes that cannot reach the gateway do show: `RouteVPNNodeUnhealthy`). Use an external check on `https://<API_HOST>/healthz`. |
| The host, Docker, Prometheus or Alertmanager being down | No alert can be sent. Only the [heartbeat](#heartbeat) covers this, and only when `heartbeat_url` is set. |
| One of two replicas stopped | See [Replicas](#replicas-phase-8). |

The container logs are not collected anywhere either: see the next section.

## Container logs

Every service logs to its container's standard output, which Docker stores
with the `json-file` driver. Each service has the same limit, `x-logging`
in `compose.yaml` (repeated in `compose.ha.yaml` for the services that file
adds): at most 5 files of 20 MB, so **at most 100 MB per container**; the
oldest file is deleted when a sixth would start. `make compose-config`
fails when a service of any combination of the files has no such limit or
another one.

Worst case on the host's disk (under `/var/lib/docker/containers`):

| Stack | Containers | Logs at most |
|---|---|---|
| Production, one host, `observability` profile | 9 (postgres, valkey, migrate, api, worker, nodegw, nginx, prometheus, alertmanager) | 900 MB |
| The same with the `grafana` profile | 10 | 1 GB |
| The same without the profile | 7 | 700 MB |
| HA overlay on one host, `observability` profile | 19 (two each of api, worker and nodegw, the standby, the replica, three Sentinels, `nodegw-lb`); 20 with Mailpit in development | 1.9 GB (2 GB) |

A log lives and dies with its container: Docker deletes it when the
container is removed or created again, which a deploy does for every
service whose image or configuration changed. Nothing ships the logs off
the host, so what was logged before the last deploy is gone, and so is
everything older than the 100 MB (Nginx writes one JSON line per request
into its log). Copy `docker compose logs` out first when an incident needs
the evidence ([incident-response.md](incident-response.md#every-incident)).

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

## The System page

Admin → System (permission `system:read`, ADR-0044) shows the server and
the Core's processes from the Core's own samples, with or without
Prometheus. Its **Application** section (ADR-0047; a tab of its own on
phones) reads Prometheus through the API
(`GET /api/v1/admin/system/app-metrics`, `PROMETHEUS_URL`), with a fixed
set of queries over the last hour, 24 hours or 7 days:

| Panel | Figures |
|---|---|
| (top) | requests per minute, 5xx share, p95 latency, jobs waiting and the oldest one's age, Agents connected of the enrolled nodes, open VPN sessions, failed sign-ins and failed payments in the last 24 hours |
| API | requests per minute and 5xx per minute; latency p95 and p50 (public API) |
| Jobs | waiting and running; failed or dead attempts per hour; age of the oldest ready job |
| Nodes and Agents | Agent streams; Agent commands that did not end OK, per hour; open sessions; accounted traffic down and up |
| Sign-ins and payments | sign-ins succeeded and failed (password, second factor, passkey, e-mail code); requests refused by rate limits; payments succeeded and failed; failed notifications |

Without the `observability` profile the section says Prometheus is not
running; with `PROMETHEUS_URL=` (empty) it says it is not configured. The
rest of the page does not change. For anything else (per route, per
node, per job kind) use Grafana or Prometheus's own UI.

## Dashboards

Four dashboards are provisioned read-only into Grafana's **RouteVPN**
folder (compose profile `grafana`, with `observability`; JSON in
`configs/grafana/dashboards/`; edit the files, not the UI):

| Dashboard | Panels |
|---|---|
| **RouteVPN — Overview** | targets up, failing dependencies, 5xx ratio, audit chain, DB pool use, open sessions; request rate by status; p50/p95/p99 latency; p95 by route; in-flight requests; pool connections and acquire wait |
| **RouteVPN — Jobs and tasks** | ready and running jobs; oldest ready age; jobs by result; dead and failed by kind; attempt p95 by kind; in flight; periodic runs by result; rows pruned by retention |
| **RouteVPN — VPN fleet** | nodes by health and state; Agent streams; gateway requests; gateway certificate expiry; peer transitions; Agent commands by outcome; stream messages; sessions; accounted traffic; usage samples ignored and limits reached |
| **RouteVPN — Business and security** | auth operations by result; rate-limiter decisions; payment outcomes; webhooks; scratch cards; subscription and device events; notification deliveries; audit records verified and last verification |

`TestDashboardQueries` (e2e) runs every panel query (49) against the
stack's Prometheus. Each must parse, and the queries on metrics that are
always present must return data. It also checks that Grafana provisioned
every dashboard.
