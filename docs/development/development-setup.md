# Development Setup

## Prerequisites

- Go **1.27.5** (`go.mod` pins `toolchain go1.27.5`. With the default
  `GOTOOLCHAIN=auto`, any Go ≥ 1.21 downloads it automatically.)
- Docker Engine + the Compose plugin (v2.24+)
- GNU make, bash, openssl

## First run

```bash
./scripts/gen-dev-env.sh        # .env and secrets/ (JWT signing key, TOTP key, development PKI; needs Go)
make dev-up                     # build image, start full stack, wait for healthy
curl -s http://127.0.0.1:8080/healthz
make e2e                        # black-box tests through Nginx, Mailpit and the node gateway
```

Development e-mail goes to Mailpit: http://127.0.0.1:8025. To run the admin
e2e test, create a superadmin first and pass its credentials:

```bash
PW="dev-$(openssl rand -hex 12)"
printf '%s' "$PW" | docker compose run --rm -T admin create-superadmin --email admin@example.com
make e2e E2E_ADMIN_EMAIL=admin@example.com E2E_ADMIN_PASSWORD="$PW"
```

The admin e2e test enrols 2FA for that account, so it runs once per fresh
stack (it skips itself afterwards). The node gateway e2e test
(`TestNodeEnrolmentAndHeartbeat`) also needs these credentials; it dials the
gateway on `127.0.0.1:9443` trusting `secrets/pki/root/root.crt`
([integration-testing.md](../testing/integration-testing.md#node-gateway-end-to-end)).

## Everyday commands

| Command | What it does |
|---|---|
| `make help` | List targets |
| `make fmt` / `make fmt-check` | gofmt |
| `make vet` | go vet (incl. `e2e` tag) |
| `make staticcheck` | staticcheck (pinned) |
| `make golangci-lint` | golangci-lint v2 (pinned, config `.golangci.yml`) plus formatter check |
| `make gitleaks` | secret scan of the full git history (Docker, pinned, config `.gitleaks.toml`) |
| `make vuln` | govulncheck (pinned, needs access to vuln.go.dev) |
| `make npm-audit` | npm audit of `web/` as CI runs it: high or critical in shipped packages, critical in tooling |
| `make actionlint` | lint the GitHub Actions workflows (pinned actionlint) |
| `make test` | unit tests. Integration tests **skip** (with a message) without dependencies. |
| `make test-race` | unit tests with `-race` |
| `make test-integration` | starts PostgreSQL + Valkey via compose, runs **all** tests with `-race` and coverage |
| `make migrate-validate` | up → down-to 0 → up on a scratch database |
| `make build` | binaries in `./bin` (api, worker, nodegw, migrate, admin) |
| `make proto` | `buf lint`, then `buf generate`: regenerates `api/gen/go` from `api/proto` |
| `make proto-check` | as `make proto`, then fails if `api/gen` differs from the committed code (CI, `lint.yml`) |
| `make docker-build` | image `routevpn-core:dev` |
| `make compose-config` | validates base, observability and production compose files, and that every production bind mount is in the checkout |
| `make test-edge` | the production edge serves only Cloudflare: the real Nginx image with the production site config in Docker (ADR-0036; `EDGE_IMAGE`, default `routevpn-web:dev`) |
| `make test-cloudflare-ips` | `scripts/cloudflare-ips.sh` on lists shaped like Cloudflare's (no final newline, CRLF, a bad line), without Docker; `make test-edge` runs it first |
| `make test-deploy` | the CI deploy end to end in Docker: bootstrap with its backup units and `backup.env`, SSH forced command, first deploy, upgrade with an encrypted backup, the backup jobs' commands, renewal of the gateway certificate, the refusals, lock, rollback, a failed migration, pruning (ADR-0037; `DEPLOY_TEST_CORE`, `DEPLOY_TEST_WEB`, default the `:dev` images) |
| `make test-systemd-units` | `systemd-analyze verify` on every unit of `deployments/systemd`; fails on any message (needs `systemd-analyze`, not a running systemd) |
| `make prom-check` | `promtool` on the Prometheus configuration, the alert rules and their unit tests, then the tests of Alertmanager's entrypoint and delivery test (Docker, pinned images) |
| `make test-alerting` | an alert travels from Prometheus through Alertmanager into Mailpit's mailbox, with the three services as the production files run them (Docker) |
| `make certs-check` | `certs/` holds no private key: `privkey.pem` is the placeholder, `fullchain.pem` the placeholder or certificates only, and Cloudflare's origin-pull CA |
| `make dev-up` / `make dev-down` | build and start, or stop, the development stack (`compose.yaml` only: Mailpit, no resource limits) |
| `make dev-logs` | follow api and worker logs of the development stack (`docker compose logs -f nodegw` for the gateway) |
| `make up` / `make down` / `make ps` / `make logs` / `make admin you@example.com` | **production**: never use them for development. They read `/etc/routevpn/.env`, else `.env`, and refuse a development `.env` (no `APP_HOST`, development images) ([deployment.md](../operations/deployment.md#make-targets)) |
| `make openapi-sync` | copy the canonical OpenAPI spec into `docs/api/` |

## Web dashboard

The dashboard in `web/` needs Node.js 22. `docker compose up` builds it into
the edge image, so <http://127.0.0.1:8080> serves it next to the API. To
work on it with hot reload, keep the stack running and start Vite, which
proxies `/api` to the edge:

```bash
cd web && npm ci && ROUTEVPN_API=http://127.0.0.1:8080 npm run dev   # http://127.0.0.1:5173
```

Scripts, layout and the browser tests are described in
[`web/README.md`](../../web/README.md).

## Running binaries outside Docker

```bash
make deps-up
set -a; source .env; set +a
export DATABASE_URL="postgres://$POSTGRES_USER:$POSTGRES_PASSWORD@127.0.0.1:5432/$POSTGRES_DB?sslmode=disable"
go run ./cmd/migrate up
export AUTH_JWT_PRIVATE_KEY_FILE=secrets/jwt_private_key.pem AUTH_TOTP_ENCRYPTION_KEY_FILE=secrets/totp_encryption_key
VALKEY_ADDRS=127.0.0.1:6379 VALKEY_PASSWORD="$VALKEY_PASSWORD" go run ./cmd/api
# in another terminal (OPS_ADDR=:9092 avoids a port clash; `docker compose up -d mailpit`
# provides SMTP on 127.0.0.1:1025):
SMTP_HOST=127.0.0.1 SMTP_PORT=1025 OPS_ADDR=:9092 go run ./cmd/worker
# node gateway on :9443 with the development PKI (OPS_ADDR=:9093 avoids the other ops ports):
VALKEY_ADDRS=127.0.0.1:6379 VALKEY_PASSWORD="$VALKEY_PASSWORD" OPS_ADDR=:9093 \
  NODEGW_TLS_CERT_FILE=secrets/pki/nodegw/server.crt NODEGW_TLS_KEY_FILE=secrets/pki/nodegw/server.key \
  NODEGW_CLIENT_CA_FILE=secrets/pki/root/root.crt \
  NODEGW_ISSUING_CA_CERT_FILE=secrets/pki/issuing/issuing.crt NODEGW_ISSUING_CA_KEY_FILE=secrets/pki/issuing/issuing.key \
  go run ./cmd/nodegw
printf '%s' "$PW" | go run ./cmd/admin create-superadmin --email admin@example.com
```

## gRPC contracts and generated code

The Agent protocol is defined in `api/proto/routevpn/agent/v1/agent.proto`
([agent-protocol.md](../grpc/agent-protocol.md),
[ADR-0018](../architecture/architecture-decisions/0018-agent-protocol-tooling.md)).
The generated Go code in `api/gen/go` is **committed** and must never be
edited by hand. After changing a `.proto` file:

```bash
make proto          # buf lint (STANDARD rules, buf.yaml), then buf generate (buf.gen.yaml)
git add api/proto api/gen
```

- No `protoc` installation is needed: `buf` (pinned `BUF_VERSION=v1.75.0`)
  runs with `go run` and compiles the schema itself.
- `buf.gen.yaml` uses local plugins only: `protoc-gen-go` at the version in
  `go.mod` and `protoc-gen-go-grpc` v1.6.2, both run with `go run`. No remote
  (BSR) plugins. The first run downloads these modules through the Go module
  proxy.
- `clean: true` in `buf.gen.yaml` deletes `api/gen/go` before generating, so
  code for removed files does not linger.
- CI (`lint.yml`) runs `make proto-check`, which fails when the schema is not
  lint-clean or `api/gen` differs from what `buf generate` produces
  (including new untracked files).
- Changes within `v1` must be additive; field numbers are never reused
  ([agent-protocol.md](../grpc/agent-protocol.md#versioning)).

## Pinned tool versions

Set in the `Makefile`: `STATICCHECK_VERSION=v0.8.2`, `GOVULNCHECK_VERSION=v1.10.0`,
`GOLANGCI_LINT_VERSION=v2.15.0`, `GITLEAKS_VERSION=v8.30.1`, `ACTIONLINT_VERSION=v1.7.12`, `BUF_VERSION=v1.75.0`
(the `protoc-gen-go-grpc` version is pinned in `buf.gen.yaml`).
CI image scanning uses `aquasec/trivy:0.76.2`. Bump these deliberately in a
dedicated change.
