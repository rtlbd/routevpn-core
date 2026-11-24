# Deployment Architecture

## Single-host topology (V1, implemented)

```mermaid
flowchart TB
  subgraph host[Docker host]
    subgraph edge[network: edge]
      NGX[nginx :8080/:8443<br/>published 80/443]
    end
    subgraph backend[network: backend — internal in production]
      API[api :8080 public, :9091 ops]
      WRK[worker :9091 ops]
      MIG[migrate — one-shot]
      PG[(postgres :5432<br/>volume pgdata)]
      VK[(valkey :6379<br/>no persistence)]
      PROM[prometheus :9090]
      GRAF[grafana :3000]
    end
  end
  NGX --> API
  API --> PG & VK
  WRK --> PG
  MIG --> PG
  PROM --> API & WRK
  GRAF --> PROM
```

Start order, enforced with Compose `depends_on` conditions:

1. `postgres` (healthy via `pg_isready`) and `valkey` (healthy via `PING`)
2. `migrate up` runs to completion (exit 0 required)
3. `api` and `worker` start. They are healthy when `/readyz` on the ops port returns 200, probed by the binary's own `healthcheck` subcommand (the image has no shell).
4. `nginx` starts once `api` is healthy.

| File | Purpose |
|---|---|
| `compose.yaml` | Base stack: development and single-host |
| `deployments/compose.production.yaml` | Production overrides: TLS site, public 80/443, no host ports for data services, internal backend network, resource limits, `APP_ENV=production` |
| `configs/nginx/*` | Edge configuration |
| `configs/prometheus/*` | Scrape config and alert rules |

## Container hardening

| Service | User | Root FS | Capabilities |
|---|---|---|---|
| api, worker, migrate | 65532 (distroless `nonroot`) | read-only | all dropped, `no-new-privileges` |
| nginx | 101 (official image, forced with `user: "101:101"`) | read-only, tmpfs `/tmp`, `/var/cache/nginx` | all dropped |
| valkey | drops to `valkey` | read-only, tmpfs `/data` | SETUID, SETGID, CHOWN only |
| postgres | drops to `postgres` | read-only, tmpfs `/var/run/postgresql`, `/tmp` | default (entrypoint needs chown/setuid) |

## Scaling path (Phase 7)

- **API:** stateless, so scale horizontally behind Nginx/LB. Rate-limit
  state lives in Valkey.
- **Worker:** scale horizontally. Claims use `SKIP LOCKED` and leases make
  extra workers safe (tested with 8 concurrent claimers).
- **PostgreSQL:** managed or primary/replica with PITR backups. Read replicas
  only for reporting queries.
- **Valkey:** a single instance is acceptable because all state can be lost.
  Sentinel or a managed service for availability.
- Kubernetes is explicitly out of scope for V1
  ([ADR-0001](architecture-decisions/0001-modular-monolith-with-separate-worker.md)).

Procedures: [operations/deployment.md](../operations/deployment.md).
