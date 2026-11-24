# Development Setup

## Prerequisites

- Go **1.26.11** (`go.mod` pins `toolchain go1.26.11`. With the default
  `GOTOOLCHAIN=auto`, any Go ≥ 1.21 downloads it automatically.)
- Docker Engine + the Compose plugin (v2.24+)
- GNU make, bash, openssl

## First run

```bash
./scripts/gen-dev-env.sh        # .env with random local secrets
make up                         # build image, start full stack, wait for healthy
curl -s http://127.0.0.1:8080/healthz
make e2e                        # black-box tests through Nginx
```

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
| `make build` | binaries in `./bin` |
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
VALKEY_ADDRS=127.0.0.1:6379 go run ./cmd/api
go run ./cmd/worker             # in another terminal (set OPS_ADDR=:9092 to avoid a port clash)
```

## Pinned tool versions

Set in the `Makefile`: `STATICCHECK_VERSION=v0.8.2`, `GOVULNCHECK_VERSION=v1.10.0`,
`GOLANGCI_LINT_VERSION=v2.15.0`, `GITLEAKS_VERSION=v8.30.1`.
CI image scanning uses `aquasec/trivy:0.65.0`. Bump these deliberately in a
dedicated change.
