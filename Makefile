# RouteVPN Core — developer and CI entry points. Run `make help`.
# All targets are non-interactive and safe to run on self-hosted CI runners.

SHELL := /usr/bin/env bash
.SHELLFLAGS := -euo pipefail -c
.DEFAULT_GOAL := help

GO          ?= go
PKGS        := ./...
CMDS        := api worker nodegw migrate admin
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME  ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
IMAGE       ?= routevpn-core:dev
BUILDINFO   := github.com/rtlbd/routevpn-core/internal/platform/buildinfo
LDFLAGS     := -s -w -X $(BUILDINFO).version=$(VERSION) -X $(BUILDINFO).commit=$(COMMIT) -X $(BUILDINFO).buildTime=$(BUILD_TIME)

# Pinned tool versions (update deliberately; see docs/development/development-setup.md).
GOVULNCHECK_VERSION ?= v1.10.0
STATICCHECK_VERSION ?= v0.8.2
GOLANGCI_LINT_VERSION ?= v2.15.0
GITLEAKS_VERSION ?= v8.30.1
ACTIONLINT_VERSION ?= v1.7.12
# promtool for the alert rules and their unit tests (same image as compose).
PROMETHEUS_IMAGE ?= prom/prometheus:v3.16.0@sha256:e04987641b57704f408e31f6373ba4138ecf27cb4a165d24aabb6c38fddd0f06
BUF_VERSION ?= v1.75.0
# Released contract that api/proto must stay compatible with (buf breaking).
BUF_AGAINST ?= refs/remotes/origin/main

# Integration test dependencies (started by `make deps-up`, matching compose.yaml).
TEST_DB_URL     ?= postgres://$${POSTGRES_USER:-routevpn}:$${POSTGRES_PASSWORD}@127.0.0.1:$${POSTGRES_HOST_PORT:-5432}/$${POSTGRES_DB:-routevpn}?sslmode=disable
TEST_VALKEY     ?= 127.0.0.1:$${VALKEY_HOST_PORT:-6379}
E2E_BASE_URL    ?= http://127.0.0.1:8080
E2E_MAILPIT_URL ?= http://127.0.0.1:8025
E2E_ADMIN_EMAIL ?=
E2E_ADMIN_PASSWORD ?=
E2E_NODEGW_ADDR ?= 127.0.0.1:9443
# Absolute: go test runs the e2e package in tests/e2e.
E2E_NODE_CA_FILE ?= $(CURDIR)/secrets/pki/root/root.crt

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-20s %s\n", $$1, $$2}'

## --- Quality ---------------------------------------------------------------

.PHONY: fmt
fmt: ## Format all Go code
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*' -not -path './web/node_modules/*')

.PHONY: fmt-check
fmt-check: ## Fail if any Go file is not gofmt-formatted
	@out=$$(gofmt -l $$(find . -name '*.go' -not -path './vendor/*' -not -path './web/node_modules/*')); \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

.PHONY: vet
vet: ## Run go vet (including the e2e build tag)
	$(GO) vet $(PKGS)
	$(GO) vet -tags e2e ./tests/...

.PHONY: staticcheck
staticcheck: ## Run staticcheck (pinned version)
	$(GO) run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) $(PKGS)

.PHONY: proto
proto: ## Lint api/proto and regenerate the committed Go code (buf, pinned)
	$(GO) run github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION) lint
	$(GO) run github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION) generate

.PHONY: proto-check
proto-check: ## Fail if api/proto is not lint-clean, breaks the released contract, or the generated code is stale
	$(GO) run github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION) lint
	$(GO) run github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION) breaking --against '.git#ref=$(BUF_AGAINST),subdir=api/proto'
	$(GO) run github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION) generate
	@if [ -n "$$(git status --porcelain -- api/gen)" ]; then \
	  echo "generated code is out of date; run make proto and commit api/gen"; git status --porcelain -- api/gen; exit 1; fi

.PHONY: golangci-lint
golangci-lint: ## Run golangci-lint (pinned; config in .golangci.yml) and its formatter check
	$(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...
	$(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) fmt --diff ./...

.PHONY: gitleaks
gitleaks: ## Scan the full git history for secrets (gitleaks in Docker, pinned)
	docker run --rm --user "$$(id -u):$$(id -g)" -v "$$PWD":/repo ghcr.io/gitleaks/gitleaks:$(GITLEAKS_VERSION) git /repo --no-banner --redact --verbose

.PHONY: tidy-check
tidy-check: ## Fail if go.mod/go.sum are not tidy
	$(GO) mod tidy
	git diff --exit-code -- go.mod go.sum

.PHONY: vuln
vuln: ## Scan dependencies and stdlib for known vulnerabilities (govulncheck)
	$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) $(PKGS)

.PHONY: lint
lint: fmt-check vet ## Formatting and vet checks

.PHONY: npm-audit
npm-audit: ## Audit the dashboard's npm dependencies (as CI does: high for shipped packages, critical for tooling)
	cd web && npm audit --omit=dev --audit-level=high && npm audit --audit-level=critical

.PHONY: actionlint
# shellcheck and pyflakes are turned off so the result does not depend on
# what a runner happens to have installed.
actionlint: ## Lint the GitHub Actions workflows (pinned actionlint)
	$(GO) run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION) -shellcheck= -pyflakes=

## --- Tests -----------------------------------------------------------------

.PHONY: test
test: ## Unit tests (integration tests skip without ROUTEVPN_TEST_* variables)
	$(GO) test -count=1 $(PKGS)

.PHONY: test-race
test-race: ## Unit tests with the race detector
	$(GO) test -race -count=1 $(PKGS)

.PHONY: test-integration
test-integration: deps-up ## Unit + integration tests against compose PostgreSQL and Valkey (race detector on)
	set -a; source .env; set +a; \
	ROUTEVPN_TEST_DATABASE_URL="$(TEST_DB_URL)" \
	ROUTEVPN_TEST_VALKEY_ADDR="$(TEST_VALKEY)" \
	ROUTEVPN_TEST_VALKEY_PASSWORD="$${VALKEY_PASSWORD}" \
	$(GO) test -race -count=1 -coverprofile=coverage.out $(PKGS)

.PHONY: e2e
e2e: ## Black-box tests against a running stack (E2E_BASE_URL, E2E_MAILPIT_URL, E2E_ADMIN_EMAIL/PASSWORD, E2E_NODEGW_ADDR, E2E_NODE_CA_FILE, optional E2E_PROMETHEUS_URL, E2E_GRAFANA_URL/PASSWORD)
	ROUTEVPN_E2E_BASE_URL="$(E2E_BASE_URL)" ROUTEVPN_E2E_MAILPIT_URL="$(E2E_MAILPIT_URL)" \
	ROUTEVPN_E2E_ADMIN_EMAIL="$(E2E_ADMIN_EMAIL)" ROUTEVPN_E2E_ADMIN_PASSWORD="$(E2E_ADMIN_PASSWORD)" \
	ROUTEVPN_E2E_NODEGW_ADDR="$(E2E_NODEGW_ADDR)" ROUTEVPN_E2E_NODE_CA_FILE="$(E2E_NODE_CA_FILE)" \
	ROUTEVPN_E2E_PROMETHEUS_URL="$(E2E_PROMETHEUS_URL)" ROUTEVPN_E2E_GRAFANA_URL="$(E2E_GRAFANA_URL)" \
	ROUTEVPN_E2E_GRAFANA_PASSWORD="$(E2E_GRAFANA_PASSWORD)" \
	$(GO) test -tags e2e -count=1 -v ./tests/e2e/...

.PHONY: cover
cover: ## Show the coverage summary from the last test-integration run
	$(GO) tool cover -func=coverage.out | tail -n 1

## --- Build -----------------------------------------------------------------

.PHONY: build
build: ## Build the api, worker, nodegw, migrate and admin binaries into ./bin
	@mkdir -p bin
	for c in $(CMDS); do CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/$$c ./cmd/$$c; done

.PHONY: docker-build
docker-build: ## Build the container image ($(IMAGE))
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD_TIME) -t $(IMAGE) .

## --- Local stack -----------------------------------------------------------

DEV_SECRETS := .env secrets/jwt_private_key.pem secrets/totp_encryption_key

$(DEV_SECRETS):
	./scripts/gen-dev-env.sh

.PHONY: prom-check
prom-check: ## Validate the Prometheus alert rules and run their unit tests (promtool)
	docker run --rm -v "$$PWD/configs/prometheus:/p:ro" -w /p --entrypoint promtool $(PROMETHEUS_IMAGE) check rules alerts.yml
	docker run --rm -v "$$PWD/configs/prometheus:/p:ro" -w /p --entrypoint promtool $(PROMETHEUS_IMAGE) test rules alerts_test.yml

EDGE_IMAGE ?= routevpn-web:dev

.PHONY: test-edge
test-edge: ## The production edge serves only Cloudflare: real Nginx with the production site configuration in Docker (EDGE_IMAGE, default routevpn-web:dev)
	EDGE_IMAGE="$(EDGE_IMAGE)" tests/edge/cloudflare-edge-test.sh

DEPLOY_TEST_CORE ?= routevpn-core:dev
DEPLOY_TEST_WEB ?= routevpn-web:dev

.PHONY: test-deploy
test-deploy: ## The CI deploy end to end: bootstrap, SSH forced command, deploy, upgrade, rollback, in Docker (DEPLOY_TEST_CORE, DEPLOY_TEST_WEB)
	DEPLOY_TEST_CORE="$(DEPLOY_TEST_CORE)" DEPLOY_TEST_WEB="$(DEPLOY_TEST_WEB)" tests/deploy/deploy-test.sh

.PHONY: certs-check
certs-check: ## Fail if certs/ holds a private key or anything but the key placeholder, certificates and Cloudflare's origin-pull CA
	scripts/check-certs.sh

.PHONY: compose-config
compose-config: ## Validate compose files (base, observability, production, HA)
	docker compose --env-file .env.example config --quiet
	docker compose --env-file .env.example --profile observability config --quiet
	TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com docker compose --env-file .env.example -f compose.yaml -f deployments/compose.production.yaml --profile observability config --quiet
	docker compose --env-file .env.example -f compose.yaml -f compose.ha.yaml --profile observability config --quiet
	TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com docker compose --env-file .env.example -f compose.yaml -f deployments/compose.production.yaml -f compose.ha.yaml config --quiet
	@# Every file the production files bind-mount from this checkout must
	@# exist (relative paths resolve from the project directory, the root).
	scripts/check-compose-mounts.sh
	@echo "compose configuration valid"

.PHONY: deps-up
deps-up: $(DEV_SECRETS) ## Start PostgreSQL and Valkey only
	docker compose up -d --wait postgres valkey

.PHONY: up
up: $(DEV_SECRETS) ## Build and start the full stack
	docker compose up -d --build --wait

.PHONY: down
down: ## Stop the stack (keeps volumes)
	docker compose down

.PHONY: logs
logs: ## Follow api and worker logs
	docker compose logs -f api worker

## --- Database --------------------------------------------------------------

.PHONY: migrate-up
migrate-up: ## Apply migrations via the compose migrate service
	docker compose run --rm migrate /app/migrate up

.PHONY: migrate-status
migrate-status: ## Show migration status
	docker compose run --rm migrate /app/migrate status

.PHONY: migrate-validate
migrate-validate: deps-up ## Apply, fully roll back and re-apply all migrations on a scratch database
	set -a; source .env; set +a; \
	ROUTEVPN_TEST_DATABASE_URL="$(TEST_DB_URL)" $(GO) test -count=1 -v -run 'TestMigrations|TestCommandsAgainstDatabase' ./internal/platform/database/ ./cmd/migrate/

## --- Docs ------------------------------------------------------------------

.PHONY: openapi-sync
openapi-sync: ## Copy the canonical OpenAPI spec into docs/api/
	cp api/openapi/openapi.yaml docs/api/openapi.yaml

.PHONY: api-docs
api-docs: ## Regenerate the endpoint reference in docs/api/reference/ from the spec
	ROUTEVPN_UPDATE_API_DOCS=1 $(GO) test -count=1 -run TestAPIReferenceIsInSync ./internal/app/api/

.PHONY: clean
clean: ## Remove build output
	rm -f $(addprefix bin/,$(CMDS)) coverage.out
