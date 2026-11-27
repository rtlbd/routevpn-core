# Development Setup

## Prerequisites

- Go **1.27.4** (`go.mod` pins `toolchain go1.27.4`. With the default
  `GOTOOLCHAIN=auto`, any Go ≥ 1.21 downloads it automatically.)
- Docker Engine + the Compose plugin (v2.24+)
- GNU make, bash, openssl

## First run

```bash
./scripts/gen-dev-env.sh        # .env and secrets/ (JWT signing key, TOTP key)
make up                         # build image, start full stack, wait for healthy
curl -s http://127.0.0.1:8080/healthz
make e2e                        # black-box tests through Nginx and Mailpit
```

Development e-mail goes to Mailpit: http://127.0.0.1:8025. To run the admin
e2e test, create a superadmin first and pass its credentials:

```bash
PW="dev-$(openssl rand -hex 12)"
printf '%s' "$PW" | docker compose run --rm -T admin create-superadmin --email admin@example.com
make e2e E2E_ADMIN_EMAIL=admin@example.com E2E_ADMIN_PASSWORD="$PW"
```

The admin e2e test enrols 2FA for that account, so it runs once per fresh
stack (it skips itself afterwards).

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
| `make test` | unit tests. Integration tests **skip** (with a message) without dependencies. |
| `make test-race` | unit tests with `-race` |
| `make test-integration` | starts PostgreSQL + Valkey via compose, runs **all** tests with `-race` and coverage |
| `make migrate-validate` | up → down-to 0 → up on a scratch database |
| `make build` | binaries in `./bin` (api, worker, migrate, admin) |
| `make docker-build` | image `routevpn-core:dev` |
| `make compose-config` | validates base, observability and production compose files |
| `make logs` | follow api and worker logs |
| `make openapi-sync` | copy the canonical OpenAPI spec into `docs/api/` |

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
printf '%s' "$PW" | go run ./cmd/admin create-superadmin --email admin@example.com
```

## Pinned tool versions

Set in the `Makefile`: `STATICCHECK_VERSION=v0.8.2`, `GOVULNCHECK_VERSION=v1.10.0`,
`GOLANGCI_LINT_VERSION=v2.15.0`, `GITLEAKS_VERSION=v8.30.1`.
CI image scanning uses `aquasec/trivy:0.76.2`. Bump these deliberately in a
dedicated change.
