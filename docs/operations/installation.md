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
`nginx:1.31.10-alpine3.24` (run as UID 101), `axllent/mailpit:v1.34.0`
(development only), `prom/prometheus:v3.16.0`,
`grafana/grafana:13.3.1`, build `golang:1.27.4-alpine`, runtime
`gcr.io/distroless/static-debian13:nonroot`.

## Local / evaluation install

```bash
git clone https://github.com/rtlbd/routevpn-core.git && cd routevpn-core
./scripts/gen-dev-env.sh          # writes .env (mode 600) and secrets/ (JWT signing key, TOTP key)
docker compose up -d --build --wait
curl -s http://127.0.0.1:8080/healthz      # {"status":"ok"}
```

E-mails (verification, password reset, invitations) go to Mailpit in
development: open http://127.0.0.1:8025. Links point to
`AUTH_EMAIL_LINK_BASE_URL` (default `http://localhost:3000`, the client app);
to try the flow without a client app, copy the `token` from the link and post
it, for example
`curl -X POST http://127.0.0.1:8080/api/v1/auth/verify-email -H 'Content-Type: application/json' -d '{"token":"…"}'`.

An existing `.env` from Phase 1 keeps working: run `./scripts/gen-dev-env.sh`
again to add the missing `secrets/` files (it never overwrites anything); new
variables have defaults in `compose.yaml`.

## First administrator

Staff accounts cannot be created through the public API. Create the first
superadmin with the admin CLI, piping the password on stdin (never as an
argument, which would end up in shell history and the process list):

```bash
read -rs PW && printf '%s' "$PW" | docker compose run --rm -T admin create-superadmin --email ops@example.com; unset PW
```

The account is created verified, with the `superadmin` role, and the creation
is audited (`admin.superadmin_created`). Then:

1. Sign in (`POST /api/v1/auth/login`).
2. Enrol two-factor authentication (`POST /api/v1/profile/2fa/setup`, then
   `/2fa/enable` with a code from your authenticator app) and store the
   recovery codes offline. Administrative endpoints refuse accounts without 2FA
   (`403 mfa_enrollment_required`).
3. Grant other staff roles with `PUT /api/v1/admin/users/{id}/roles`, or
   invite them with `POST /api/v1/admin/users`.

Check the audit chain at any time with
`docker compose run --rm -T admin audit-verify`.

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
make e2e                                           # black-box checks through Nginx (+ Mailpit flows)
```

Production installation: [deployment.md](deployment.md).
