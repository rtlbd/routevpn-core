# Installation

## Requirements

| Component | Version |
|---|---|
| Linux host (x86_64 or arm64) | any current distribution |
| Docker Engine | 24+ (tested with 29.x) |
| Docker Compose plugin | v2.24+ (needs `!reset`/`!override` merge tags; tested with v5.x) |
| openssl | for `scripts/gen-dev-env.sh` |
| Go | 1.27.4 (only for building and testing outside Docker) |

Pinned images: `postgres:19.0-alpine3.24`, `valkey/valkey:9.2.0-alpine3.24`,
`nginx:1.31.10-alpine3.24` (run as UID 101), `prom/prometheus:v3.16.0`,
`grafana/grafana:13.3.1`, build `golang:1.27.4-alpine`, runtime
`gcr.io/distroless/static-debian13:nonroot`.

## Local / evaluation install

```bash
git clone <repo> routevpn-core && cd routevpn-core
./scripts/gen-dev-env.sh          # writes .env with random secrets (mode 600)
docker compose up -d --build --wait
curl -s http://127.0.0.1:8080/healthz      # {"status":"ok"}
```

Optional monitoring stack:

```bash
docker compose --profile observability up -d
# Prometheus http://127.0.0.1:9090, Grafana http://127.0.0.1:3000 (admin / GRAFANA_ADMIN_PASSWORD from .env)
```

What happens on `up`: PostgreSQL and Valkey become healthy, `migrate up`
runs once, then the API and worker start, and Nginx starts once the API is
ready. See [deployment-architecture.md](../architecture/deployment-architecture.md).

## Verifying an install

```bash
docker compose ps                                  # all services healthy, migrate exited (0)
docker compose run --rm migrate /app/migrate version   # current=N latest=N pending=false
docker compose exec api /app/api healthcheck && echo ready
make e2e                                           # black-box checks through Nginx
```

Production installation: [deployment.md](deployment.md).
