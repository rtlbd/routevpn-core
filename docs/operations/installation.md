# Installation

## Requirements

| Component | Version |
|---|---|
| Linux host (x86_64 or arm64) | any current distribution |
| Docker Engine | 24+ (tested with 29.x) |
| Docker Compose plugin | v2.24+ (needs `!reset`/`!override` merge tags; tested with v5.x) |
| openssl | for `scripts/gen-dev-env.sh` |
| Go | 1.27.5 (for `scripts/gen-dev-env.sh`, which creates the development PKI with `go run ./cmd/admin pki`, and for building and testing outside Docker) |

Pinned images: `postgres:19.0-alpine3.24`, `valkey/valkey:9.2.1-alpine3.24`,
`imzami/nginx:latest` (nginx 1.31.10 on Alpine, run as UID 101), `axllent/mailpit:v1.35.0`
(development only), `prom/prometheus:v3.17.0`, `prom/alertmanager:v0.35.1`,
`grafana/grafana:13.4.0`, build `golang:1.27.5-alpine`, runtime
`gcr.io/distroless/static-debian13:nonroot`.

## Local / evaluation install

```bash
git clone https://github.com/rtlbd/routevpn-core.git && cd routevpn-core
./scripts/gen-dev-env.sh          # writes .env (mode 600) and secrets/ (JWT signing key, TOTP key, development PKI)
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
again to add the missing `secrets/` files, including `secrets/pki/` for the
node gateway (it never overwrites anything); new variables have defaults in
`compose.yaml`.

## Node gateway and the development PKI

The `nodegw` service is the gRPC endpoint RouteVPN Agents dial (TLS 1.3,
mutual TLS; [configuration.md](configuration.md#node-gateway-cmdnodegw)).
It needs a private PKI, which `scripts/gen-dev-env.sh` creates with the
admin CLI:

| Directory | Files | Created by | Used as |
|---|---|---|---|
| `secrets/pki/root/` | `root.crt`, `root.key` | `admin pki init-root --out secrets/pki/root --name "RouteVPN Development Root CA"` | `root.crt` is the trust bundle (`node_ca_bundle`); `root.key` is never mounted |
| `secrets/pki/issuing/` | `issuing.crt`, `issuing.key` | `admin pki issue-intermediate --root-dir secrets/pki/root --out secrets/pki/issuing --name "RouteVPN Development Issuing CA"` | the issuing CA the gateway signs node certificates with |
| `secrets/pki/nodegw/` | `server.crt` (with chain), `server.key` | `admin pki issue-server --ca-dir secrets/pki/issuing --out secrets/pki/nodegw --dns nodegw,localhost --ip 127.0.0.1` | the gateway's TLS server certificate |

The `admin pki` subcommands need no database and never overwrite existing
files (each refuses if its output exists). They write private keys with mode
0600 and certificates with mode 0644, creating the output directory with mode
0700. The script then relaxes `issuing.key` and `server.key` to 0644 so the
containers (UID 65532) can read them, like the other development secrets.

| Command | Flags (defaults) | Writes |
|---|---|---|
| `init-root` | `--out DIR` (required), `--name` (`RouteVPN Root CA`), `--days` (`3650`, at most 7300) | `root.crt`, `root.key`: self-signed ECDSA P-384 root that may sign only intermediates |
| `issue-intermediate` | `--root-dir DIR` and `--out DIR` (required), `--name` (`RouteVPN Node Issuing CA`), `--days` (`730`, at most 1825, capped at the root's expiry) | `issuing.crt`, `issuing.key`: ECDSA P-384 issuing CA that may sign only end-entity certificates |
| `issue-server` | `--ca-dir DIR` (the issuing CA) and `--out DIR` (required), `--dns NAMES` and/or `--ip ADDRS` (comma-separated, at least one), `--name` (`routevpn-nodegw`), `--days` (`90`, at most 397) | `server.crt` (server certificate followed by the issuing CA), `server.key` (ECDSA P-256) |

**This PKI is for development only.** Its root key sits next to the other
files on the developer's disk, and the server certificate names only
`nodegw`, `localhost` and `127.0.0.1`. Production PKI:
[pki.md](pki.md) and [deployment.md](deployment.md#node-gateway).

The development server certificate is valid for 397 days and the script
does not renew it. When it expires, `nodegw` stops starting
(`gateway TLS certificate: expired`): delete `secrets/pki/nodegw/` and run
`./scripts/gen-dev-env.sh` again.

In development the gRPC port is published on `127.0.0.1:9443` only
(`NODEGW_BIND`, `NODEGW_PORT`). To let an Agent on another machine connect,
set `NODEGW_BIND` and issue a server certificate for the name or address it
dials.

## First administrator

Staff accounts cannot be created through the public API. Create the first
superadmin with the admin CLI, piping the password on stdin (never as an
argument, which would end up in shell history and the process list).

In production, from the checkout `make up` runs from:

```bash
make admin ops@example.com        # or: make admin EMAIL=ops@example.com
```

It uses the same settings and files as `make up`
([deployment.md](deployment.md#make-targets)), asks for the password twice
without echo (12 characters or more), and pipes it to
`admin create-superadmin`; it needs a terminal. In development, or by hand:

```bash
read -rs PW && printf '%s' "$PW" | docker compose run --rm -T admin create-superadmin --email ops@example.com; unset PW
```

The account is created verified, with the `superadmin` role, and the creation
is audited (`admin.superadmin_created`). Then:

1. Sign in (`POST /api/v1/auth/login`).
2. Enrol two-factor authentication (`POST /api/v1/profile/2fa/setup`, then
   `/2fa/enable` with your password and a code from your authenticator app) and store the
   recovery codes offline. Administrative endpoints refuse accounts without 2FA
   (`403 mfa_enrollment_required`).
3. Grant other staff roles with `PUT /api/v1/admin/users/{id}/roles`. The
   account must have 2FA enabled first, so create new staff with
   `POST /api/v1/admin/users` (an invitation, or a password you hand over);
   they enrol 2FA and then receive their roles.

Check the audit chain at any time with
`docker compose run --rm -T admin audit-verify`.

Optional monitoring stack:

```bash
docker compose --profile observability up -d
# Prometheus http://127.0.0.1:9090; the dashboard's Admin → System shows the application's metrics
docker compose --profile observability --profile grafana up -d   # optional, Grafana as well (ADR-0047)
# Grafana http://127.0.0.1:3000 (admin / GRAFANA_ADMIN_PASSWORD from .env)
```

What happens on `up`: PostgreSQL and Valkey become healthy, `migrate up`
runs once, then the API, worker and node gateway start, and Nginx starts once
the API is ready. See [deployment-architecture.md](../architecture/deployment-architecture.md).

## Verifying an install

```bash
docker compose ps                                  # all services healthy, migrate exited (0)
docker compose run --rm migrate /app/migrate version   # current=N latest=N pending=false
docker compose exec api /app/api healthcheck && echo ready
docker compose exec nodegw /app/nodegw healthcheck && echo ready
# TLS 1.3 handshake with the gateway, verified against the development root:
openssl s_client -connect 127.0.0.1:9443 -tls1_3 -alpn h2 -CAfile secrets/pki/root/root.crt -brief </dev/null
make e2e                                           # black-box checks through Nginx (+ Mailpit flows, node gateway)
```

Production installation: [deployment.md](deployment.md).
