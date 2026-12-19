# Deployment Architecture

## Single-host topology (V1, implemented)

```mermaid
flowchart TB
  CL[Clients] -- "HTTPS 443" --> NGX
  AGT[RouteVPN Agents<br/>on the VPN nodes] -- "gRPC, TLS 1.3 + mTLS<br/>published 9443, firewalled to node addresses" --> NGW
  subgraph host[Docker host]
    subgraph edge[network: edge]
      NGX[nginx :8080/:8443<br/>published 80/443]
    end
    subgraph agents[network: agents]
      NGW[nodegw :9443 gRPC, :9091 ops<br/>issuing CA key]
    end
    subgraph backend[network: backend — internal in production]
      API[api :8080 public, :9091 ops]
      WRK[worker :9091 ops]
      MIG[migrate — one-shot]
      PG[(postgres :5432<br/>volume pgdata)]
      VK[(valkey :6379<br/>no persistence)]
      PROM[prometheus :9090<br/>also on network: alerting]
      GRAF[grafana :3000]
    end
    subgraph alerting[network: alerting — Prometheus and Alertmanager only, internal in production]
      AM[alertmanager :9093<br/>also on network: alert-egress]
    end
  end
  NGX --> API
  API --> PG & VK
  WRK --> PG
  NGW --> PG & VK
  MIG --> PG
  PROM --> API & WRK & NGW
  PROM -- "firing alerts" --> AM
  GRAF --> PROM
```

`api` is attached to `edge` and `backend`, `nodegw` to `agents` and
`backend`, and the worker to `backend` and `egress` (SMTP, the nodes' VPN
ports). Prometheus and Alertmanager are in the `observability` profile;
Grafana, optional, is in its own `grafana` profile (ADR-0047), and the API
reads Prometheus on `backend` for the System page. Alertmanager's API has no login, and whoever reaches port 9093 can
silence every alert or send made-up ones, so it is on no network of the
application: Prometheus hands it the alerts on `alerting`, where nobody else
is, and it sends them to the operator through the SMTP relay or a webhook
over `alert-egress`, a network of its own
([monitoring.md](../operations/monitoring.md#alert-delivery)). Mailpit, the
development mail catcher, is on `egress` and on `alert-egress`, so that it
receives both the worker's mail and the alerts; it never runs in production.
`make compose-config` fails when any other service shares a network with
Alertmanager. In production `backend` and `alerting` are internal (no
outbound access), so each process reaches the outside only through its own
network. The node gateway's gRPC port is
published directly, **not through Nginx**: mutual TLS terminates in the
gateway ([ADR-0017](architecture-decisions/0017-node-gateway-and-node-pki.md)).
In development it is published on `127.0.0.1:9443` only; the production
override publishes `${NODEGW_BIND:-0.0.0.0}:${NODEGW_PORT:-9443}`, which the
host firewall must restrict to the VPN nodes
([deployment.md](../operations/deployment.md#node-gateway)). Agents dial
out to the gateway; the Core never connects to a node.

Start order, enforced with Compose `depends_on` conditions:

1. `postgres` (healthy via `pg_isready`) and `valkey` (healthy via `PING`)
2. `migrate up` runs to completion (exit 0 required)
3. `api`, `worker` and `nodegw` start (`api` and `nodegw` also wait for a healthy `valkey`). They are healthy when `/readyz` on the ops port returns 200, probed by the binary's own `healthcheck` subcommand (the image has no shell).
4. `nginx` starts once `api` is healthy.

| File | Purpose |
|---|---|
| `compose.yaml` | Base stack: development and single-host. The node PKI is mounted as Compose secrets from `${SECRETS_DIR:-./secrets}/pki` (the root CA key is never mounted) |
| `deployments/compose.production.yaml` | Production overrides: TLS site, public 80/443, the node gateway's gRPC port on `NODEGW_BIND` (default `0.0.0.0`) with `NODEGW_DRAIN_DELAY=5s`, no host ports for data services, internal backend network, resource limits (nodegw: 1 CPU, 512 MiB), `APP_ENV=production` |
| `configs/nginx/*` | Edge configuration |
| `configs/prometheus/*` | Scrape config and alert rules |
| `configs/alertmanager/*` | Alert delivery: the entrypoint that writes Alertmanager's configuration, the delivery test |

## Container hardening

| Service | User | Root FS | Capabilities |
|---|---|---|---|
| api, worker, nodegw, migrate, admin | 65532 (distroless `nonroot`) | read-only | all dropped, `no-new-privileges` |
| nginx | 101 (official image, forced with `user: "101:101"`) | read-only, tmpfs `/tmp`, `/var/cache/nginx` | all dropped |
| valkey | drops to `valkey` | read-only, tmpfs `/data` | SETUID, SETGID, CHOWN only |
| postgres | drops to `postgres` | read-only, tmpfs `/var/run/postgresql`, `/tmp` | default (entrypoint needs chown/setuid) |
| prometheus, alertmanager (profile `observability`) | the images' user (65534) | read-only; alertmanager: tmpfs `/tmp` for the configuration its entrypoint writes | all dropped, `no-new-privileges` |

Prometheus's and Alertmanager's HTTP APIs have no authentication and publish
no port in production. Alertmanager shares a network only with Prometheus
(`alerting`) and, in development, Mailpit (`alert-egress`): no application
container can silence or forge an alert. Prometheus's own API (port 9090) is
still reachable from every container on `backend`; its admin and lifecycle
APIs are off, so it can be read but not changed.

## Scaling path

The HA design, its failure modes and its prerequisites:
[high-availability.md](high-availability.md). It is not deployed.

- **API:** stateless, so scale horizontally behind Nginx/LB. Rate-limit
  state lives in Valkey.
- **Worker:** scale horizontally. Claims use `SKIP LOCKED` and leases make
  extra workers safe (tested with 8 concurrent claimers).
- **Node gateway:** holds no per-connection state beyond the TLS session
  (node authentication is a database lookup on every call, rate-limit
  counters live in Valkey), so several replicas can share the load behind a
  TCP (layer 4) load balancer that does not terminate TLS. Connections are
  closed after 1 h so Agents spread across replicas. Every replica needs the
  issuing CA key, and the load balancer must preserve client addresses
  (the enrolment rate limit is keyed on them).
- **PostgreSQL:** managed or primary/replica with PITR backups. Read replicas
  only for reporting queries.
- **Valkey:** a single instance is acceptable because all state can be lost.
  Sentinel or a managed service for availability.
- Kubernetes is explicitly out of scope for V1
  ([ADR-0001](architecture-decisions/0001-modular-monolith-with-separate-worker.md)).

Procedures: [operations/deployment.md](../operations/deployment.md).
