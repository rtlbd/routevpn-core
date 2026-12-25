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
PROMETHEUS_IMAGE ?= prom/prometheus:v3.17.0@sha256:a6f2ddb4d32d78318cb4b13444db5bc15121785be19b74599ae1067a9a20761c
# amtool and alertmanager for the alert delivery tests (same image as compose).
ALERTMANAGER_IMAGE ?= prom/alertmanager:v0.35.1@sha256:4e3d029e69c7f61dd53a2b31a3dc427a2b81736cffca185c0854075e07969e36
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
prom-check: ## Validate the Prometheus configuration and alert rules, run the rule unit tests (promtool) and the alert delivery tests (amtool, alertmanager)
	docker run --rm -v "$$PWD/configs/prometheus:/p:ro" -w /p --entrypoint promtool $(PROMETHEUS_IMAGE) check config prometheus.yml
	docker run --rm -v "$$PWD/configs/prometheus:/p:ro" -w /p --entrypoint promtool $(PROMETHEUS_IMAGE) check rules alerts.yml
	docker run --rm -v "$$PWD/configs/prometheus:/p:ro" -w /p --entrypoint promtool $(PROMETHEUS_IMAGE) test rules alerts_test.yml alerts_days_test.yml
	@# The alertmanager service's entrypoint and delivery test, run the way
	@# compose runs the service: the image's user, a read-only root, no
	@# capabilities, /tmp the only writable place. No network: loopback only.
	docker run --rm --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges:true --network none \
		-v "$$PWD/configs/alertmanager:/etc/alertmanager:ro" --entrypoint /bin/sh $(ALERTMANAGER_IMAGE) /etc/alertmanager/entrypoint_test.sh

.PHONY: test-alerting
test-alerting: ## An alert travels from Prometheus through Alertmanager into Mailpit's mailbox: the three services in Docker, as the production files run them
	@# A Compose project of its own with no published port, so that a stack
	@# running beside it is left alone. test-delivery.sh is what an operator
	@# runs on a host (docs/operations/monitoring.md#testing-the-delivery);
	@# the second run shows that it can be repeated at once. The last step
	@# is the runbook's way to list and silence alerts. A failure prints
	@# the three services' last log lines before the project is removed.
	export TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com; \
	c="docker compose -p routevpn-alerting-$$$$ --env-file .env.example -f compose.yaml -f deployments/compose.production.yaml --profile observability --profile development-mail"; \
	trap 'rc=$$?; [ "$$rc" -eq 0 ] || $$c logs --tail 40 mailpit prometheus alertmanager >&2 || true; $$c down -v >/dev/null 2>&1' EXIT; \
	mkdir -p secrets/alertmanager; \
	$$c up -d --wait --wait-timeout 180 mailpit prometheus alertmanager; \
	for run in first second; do \
		out=$$($$c exec -T -e TEST_DELIVERY_WAIT=150 alertmanager sh /etc/alertmanager/test-delivery.sh) || { echo "$$out"; exit 1; }; \
		echo "$$out"; \
		alert=$$(sed -n 's/.*sent the test alert \(RouteVPNDeliveryTest [^ ]*\) to: .*/\1/p' <<<"$$out"); \
		[ -n "$$alert" ] || { echo "test-alerting: the $$run run did not name its alert" >&2; exit 1; }; \
		mail=$$($$c exec -T alertmanager wget -q -O - http://mailpit:8025/api/v1/messages) || { echo "test-alerting: Mailpit's API does not answer the alertmanager container" >&2; exit 1; }; \
		grep -qF "$$alert" <<<"$$mail" || { echo "test-alerting: no mail about $$alert in Mailpit's mailbox" >&2; exit 1; }; \
		echo "test-alerting: the mail about $$alert is in Mailpit's mailbox"; \
	done; \
	firing=$$($$c exec -T alertmanager amtool alert query) || { echo "test-alerting: amtool without a URL does not reach Alertmanager (configs/alertmanager/amtool.yml)" >&2; exit 1; }; \
	grep -q RouteVPNHeartbeat <<<"$$firing" || { echo "test-alerting: amtool does not list RouteVPNHeartbeat" >&2; exit 1; }; \
	echo "test-alerting: amtool reaches Alertmanager the way the runbook uses it"

EDGE_IMAGE ?= routevpn-web:dev

.PHONY: test-cloudflare-ips
test-cloudflare-ips: ## scripts/cloudflare-ips.sh on lists shaped like Cloudflare's (no Docker)
	tests/edge/cloudflare-ips-test.sh

.PHONY: test-edge
test-edge: test-cloudflare-ips ## The production edge serves only Cloudflare: real Nginx with the production site configuration in Docker (EDGE_IMAGE, default routevpn-web:dev)
	EDGE_IMAGE="$(EDGE_IMAGE)" tests/edge/cloudflare-edge-test.sh

.PHONY: test-release
test-release: ## scripts/release.sh (next version, release notes, release files) on a made-up repository (no Docker)
	tests/release/release-test.sh

.PHONY: test-make-up
test-make-up: ## make up's ghcr.io login and Agent release from AGENT_RELEASE_IMAGE, with a stand-in docker (no Docker)
	tests/deploy/make-up-test.sh

.PHONY: test-systemd-units
test-systemd-units: ## systemd-analyze verify on the units of deployments/systemd (needs systemd-analyze, not a running systemd)
	tests/deploy/systemd-units-test.sh

.PHONY: test-backup-setup
test-backup-setup: ## make backup-setup and make up's note about the backup runner, with a stand-in docker and systemctl (no Docker, no systemd)
	tests/deploy/backup-setup-test.sh

DEPLOY_TEST_CORE ?= routevpn-core:dev
DEPLOY_TEST_WEB ?= routevpn-web:dev

.PHONY: test-deploy
test-deploy: ## The CI deploy end to end: bootstrap, SSH forced command, deploy, upgrade, rollback, in Docker (DEPLOY_TEST_CORE, DEPLOY_TEST_WEB)
	DEPLOY_TEST_CORE="$(DEPLOY_TEST_CORE)" DEPLOY_TEST_WEB="$(DEPLOY_TEST_WEB)" tests/deploy/deploy-test.sh

.PHONY: certs-check
certs-check: ## Fail if certs/ holds a private key or anything but the key placeholder, certificates and Cloudflare's origin-pull CA
	scripts/check-certs.sh

# For the output of `docker compose config`: fails when a service has no
# json-file log limit, or when the services do not all have the same one
# (x-logging in compose.yaml and compose.ha.yaml).
define LOG_LIMIT_AWK
/^[^ ]/ { in_services = ($$0 == "services:") }
in_services && /^  [^ ]+:$$/ { service = substr($$1, 1, length($$1) - 1); seen[service] = 1 }
/^    [^ ]/ { in_logging = ($$0 == "    logging:") }
in_logging && $$1 == "driver:" && $$2 == "json-file" { driver[service] = 1 }
in_logging && $$1 == "max-size:" { size[service] = $$2 }
in_logging && $$1 == "max-file:" { files[service] = $$2 }
END {
  for (s in seen) {
    services++
    if (driver[s] && size[s] != "" && files[s] != "") limits[size[s] " x " files[s]] = 1
    else { print "compose-config: service " s " has no json-file log limit (x-logging)"; bad = 1 }
  }
  for (l in limits) n++
  if (n > 1) { print "compose-config: the services do not share one log limit"; bad = 1 }
  if (!services) { print "compose-config: found no service in the rendered configuration"; bad = 1 }
  exit bad
}
endef
export LOG_LIMIT_AWK

# For the output of `docker compose config`: Alertmanager's API has no login,
# so no service but Prometheus may share a network with it (on "alerting"),
# and Mailpit on "alert-egress" when allow_mailpit=1 (development and
# `make test-alerting`). Fails also when there is no alertmanager service or
# Prometheus is not on "alerting" (docs/operations/monitoring.md#alert-delivery).
define ALERT_NETWORK_AWK
/^[^ ]/ { in_services = ($$0 == "services:"); in_networks = 0 }
in_services && /^  [^ ]+:$$/ { service = substr($$1, 1, length($$1) - 1); seen[service] = 1; in_networks = 0; next }
in_services && /^    [^ ]/ { in_networks = ($$0 == "    networks:"); next }
in_services && in_networks && /^      [^ ]+:/ { net = substr($$1, 1, length($$1) - 1); member[service, net] = 1 }
END {
  if (!("alertmanager" in seen)) { print "compose-config: found no alertmanager service in the rendered configuration"; exit 1 }
  if (!(("alertmanager", "alerting") in member)) { print "compose-config: alertmanager is not on the alerting network"; bad = 1 }
  if (!(("prometheus", "alerting") in member)) { print "compose-config: prometheus is not on the alerting network"; bad = 1 }
  for (key in member) {
    split(key, part, SUBSEP)
    if (part[1] == "alertmanager" || !(("alertmanager", part[2]) in member)) continue
    if (part[1] == "prometheus" && part[2] == "alerting") continue
    if (part[1] == "mailpit" && part[2] == "alert-egress" && allow_mailpit) continue
    print "compose-config: service " part[1] " shares the network " part[2] " with alertmanager, whose API has no login"; bad = 1
  }
  exit bad
}
endef
export ALERT_NETWORK_AWK

.PHONY: compose-config
compose-config: ## Validate compose files (base, observability, production, HA), that every service's log is bounded and that only Prometheus (and Mailpit in development) shares a network with Alertmanager
	docker compose --env-file .env.example config --quiet
	docker compose --env-file .env.example --profile observability config --quiet
	TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com docker compose --env-file .env.example -f compose.yaml -f deployments/compose.production.yaml --profile observability config --quiet
	docker compose --env-file .env.example -f compose.yaml -f compose.ha.yaml --profile observability config --quiet
	TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com docker compose --env-file .env.example -f compose.yaml -f deployments/compose.production.yaml -f compose.ha.yaml --profile observability config --quiet
	@# Grafana is optional (ADR-0047): its own profile, alone or with
	@# observability, and never started by observability alone.
	docker compose --env-file .env.example --profile grafana config --quiet
	TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com docker compose --env-file .env.example -f compose.yaml -f deployments/compose.production.yaml --profile observability --profile grafana config --quiet
	@! docker compose --env-file .env.example --profile observability config --services | grep -qx grafana || \
		{ echo "compose-config: the observability profile starts grafana; it has a profile of its own (ADR-0047)" >&2; exit 1; }
	@# Every service of every combination, whatever its profile, has the
	@# shared log limit (docs/operations/monitoring.md#container-logs), and
	@# only Prometheus, and Mailpit on alert-egress, share a network with
	@# Alertmanager. The production renders without the development-mail
	@# profile (what a host runs) allow no Mailpit either.
	@for files in "-f compose.yaml" "-f compose.yaml -f deployments/compose.production.yaml" "-f compose.yaml -f compose.ha.yaml" \
		"-f compose.yaml -f deployments/compose.production.yaml -f compose.ha.yaml"; do \
		render=$$(TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com \
			docker compose --env-file .env.example $$files --profile '*' config); \
		awk "$$LOG_LIMIT_AWK" <<<"$$render" || { echo "compose-config: failed for $$files --profile '*'" >&2; exit 1; }; \
		awk -v allow_mailpit=1 "$$ALERT_NETWORK_AWK" <<<"$$render" || { echo "compose-config: failed for $$files --profile '*'" >&2; exit 1; }; \
	done
	@for files in "-f compose.yaml -f deployments/compose.production.yaml" "-f compose.yaml -f deployments/compose.production.yaml -f compose.ha.yaml"; do \
		render=$$(TLS_CERT_DIR=/tmp APP_HOST=app.example.com API_HOST=api.example.com \
			docker compose --env-file .env.example $$files --profile observability config); \
		awk -v allow_mailpit=0 "$$ALERT_NETWORK_AWK" <<<"$$render" || { echo "compose-config: failed for $$files --profile observability" >&2; exit 1; }; \
	done
	@# Every file the production files bind-mount from this checkout must
	@# exist (relative paths resolve from the project directory, the root).
	scripts/check-compose-mounts.sh
	@echo "compose configuration valid"

.PHONY: deps-up
deps-up: $(DEV_SECRETS) ## Development: start PostgreSQL and Valkey only
	docker compose up -d --wait postgres valkey

.PHONY: dev-up
dev-up: $(DEV_SECRETS) ## Development: build and start the full stack (Mailpit, no limits)
	docker compose up -d --build --wait

.PHONY: dev-down
dev-down: ## Development: stop the stack (keeps volumes)
	docker compose down

.PHONY: dev-logs
dev-logs: ## Development: follow api and worker logs
	docker compose logs -f api worker

## --- Production ------------------------------------------------------------
# The production stack: compose.yaml plus deployments/compose.production.yaml,
# with the host's settings (PROD_ENV_FILE: /etc/routevpn/.env, else this
# checkout's .env) and, by default, the observability
# profile (Prometheus, Alertmanager; Grafana only with its own profile
# grafana, ADR-0047). Never creates development
# secrets. On a host that CI deploys to (ADR-0037) the files are those of the
# running release (PROD_RELEASE_LINK), wherever make runs; elsewhere those of
# this checkout. docs/operations/deployment.md#make-targets describes it.
PROD_ENV_FILE ?= $(firstword $(wildcard /etc/routevpn/.env) $(wildcard $(CURDIR)/.env) /etc/routevpn/.env)
# The host's COMPOSE_PROFILES when its env file sets one, else observability.
PROD_PROFILES ?= $(or $(shell sed -n 's/^COMPOSE_PROFILES=//p' "$(PROD_ENV_FILE)" 2>/dev/null | tail -1),observability)
PROD_RELEASE_LINK ?= /opt/routevpn/current
# The images the last CI deploy started, by digest; read when present.
PROD_IMAGES_FILE ?= /opt/routevpn/state/images.env
PROD_DIR = $(if $(wildcard $(PROD_RELEASE_LINK)),$(PROD_RELEASE_LINK),$(CURDIR))
# "missing" on a CI-deployed host: its images are pinned by digest and already
# there, and the pull token was the deploy's alone.
PROD_PULL ?= $(if $(wildcard $(PROD_RELEASE_LINK)),missing,always)
PROD_COMPOSE = COMPOSE_PROFILES=$(PROD_PROFILES) docker compose --project-directory "$(PROD_DIR)" \
	--env-file "$(PROD_ENV_FILE)" $(if $(wildcard $(PROD_IMAGES_FILE)),--env-file "$(PROD_IMAGES_FILE)") \
	-f "$(PROD_DIR)/compose.yaml" -f "$(PROD_DIR)/deployments/compose.production.yaml"
# Shell: the last value of a setting in the env file, without surrounding
# quotes. Used inside recipes, so a value (a token) never appears in make's
# own output or in `make -n`.
prod_env = sed -n 's/^$(1)=//p' "$(PROD_ENV_FILE)" 2>/dev/null | tail -1 | sed -e 's/^"\(.*\)"$$/\1/' -e "s/^'\(.*\)'$$/\1/"

# Log in to ghcr.io when the env file sets GHCR_TOKEN (or GHCR_TOKEN_FILE, a
# file holding it) and GHCR_USER: a classic token with read:packages for the
# private images. The token goes to `docker login` on stdin only. Without a
# token the host's existing `docker login` is used.
PROD_LOGIN = token=$$($(call prod_env,GHCR_TOKEN)); user=$$($(call prod_env,GHCR_USER)); \
	file=$$($(call prod_env,GHCR_TOKEN_FILE)); \
	if [ -z "$$token" ] && [ -n "$$file" ]; then \
	  [ -r "$$file" ] || { echo "make: GHCR_TOKEN_FILE $$file cannot be read" >&2; exit 1; }; \
	  token=$$(tr -d '\r\n' < "$$file"); \
	fi; \
	if [ -n "$$token" ]; then \
	  [ -n "$$user" ] || { echo "make: GHCR_TOKEN is set; set GHCR_USER too (the GitHub account the token belongs to) in $(PROD_ENV_FILE)" >&2; exit 1; }; \
	  printf '%s' "$$token" | docker login ghcr.io -u "$$user" --password-stdin >/dev/null || \
	    { echo "make: docker login ghcr.io failed for $$user: check GHCR_TOKEN in $(PROD_ENV_FILE) (a classic token with read:packages, not expired)" >&2; exit 1; }; \
	  echo "logged in to ghcr.io as $$user"; \
	fi

# The Agent release node setup serves (AGENT_RELEASE_DIR, as compose.yaml
# mounts it), from AGENT_RELEASE_IMAGE when the env file sets one.
PROD_AGENT_RELEASE = img=$$($(call prod_env,AGENT_RELEASE_IMAGE)); \
	if [ -n "$$img" ]; then \
	  d=$${AGENT_RELEASE_DIR:-$$($(call prod_env,AGENT_RELEASE_DIR))}; d=$${d:-./agent-release}; \
	  case $$d in /*) ;; *) d="$(PROD_DIR)/$${d\#./}" ;; esac; \
	  AGENT_RELEASE_PULL=$(PROD_PULL) "$(PROD_DIR)/scripts/agent-release-from-image.sh" "$$img" "$$d"; \
	else \
	  echo "AGENT_RELEASE_IMAGE is not set: node setup serves what is in AGENT_RELEASE_DIR (docs/operations/node-setup.md)"; \
	fi

.PHONY: prod-check
prod-check:
	@[ -f "$(PROD_ENV_FILE)" ] || { echo "make up starts PRODUCTION and needs /etc/routevpn/.env or .env in this checkout (or PROD_ENV_FILE). For development run: make dev-up" >&2; exit 1; }
	@echo "production stack from $(PROD_DIR), settings $(PROD_ENV_FILE) (profiles: $(if $(PROD_PROFILES),$(PROD_PROFILES),none))"
	@$(PROD_COMPOSE) config --quiet
	@# Production starts released images only: the development tags are built
	@# by make dev-up and would run code that no release contains.
	@dev=$$($(PROD_COMPOSE) config --images | grep -E '^routevpn-(core|web):dev$$' | sort -u || true); \
	[ -z "$$dev" ] || { echo "make up needs released images: set ROUTEVPN_IMAGE and ROUTEVPN_WEB_IMAGE in $(PROD_ENV_FILE) (e.g. ghcr.io/rtlbd/routevpn-core:<tag> and ghcr.io/rtlbd/routevpn-core-web:<tag>). Still development images:" $$dev >&2; exit 1; }

.PHONY: up
up: prod-check ## Production: log in, pull the images and the Agent release, migrate, start and wait until healthy (PROD_ENV_FILE, PROD_PROFILES)
	@$(PROD_LOGIN)
	$(PROD_COMPOSE) pull --policy $(PROD_PULL)
	@# Compose only warns when it cannot pull an image that has a build
	@# section (the Core and the edge), and run would then build it here.
	@# Production runs released images only: stop unless every image is here.
	@missing=$$(for i in $$($(PROD_COMPOSE) config --images | sort -u); do docker image inspect "$$i" >/dev/null 2>&1 || echo "$$i"; done); \
	[ -z "$$missing" ] || { echo "make up could not pull (GHCR_USER and GHCR_TOKEN in the env file, or docker login ghcr.io, for the private images?):" $$missing >&2; exit 1; }
	@$(PROD_AGENT_RELEASE)
	$(PROD_COMPOSE) run --rm --pull never migrate /app/migrate up
	$(PROD_COMPOSE) up -d --no-build --pull never --wait
	@$(PROD_GRAFANA_OFF)
	$(PROD_COMPOSE) ps
	@$(PROD_BACKUP_HINT)

# Grafana has had a profile of its own since ADR-0047. Up leaves a container
# of a profile that is no longer selected running, so without the grafana
# profile remove Grafana's container (its volume, and so its data, stays).
PROD_GRAFANA_OFF = case ",$(PROD_PROFILES)," in \
	  *,grafana,*) ;; \
	  *) $(PROD_COMPOSE) rm -sf grafana 2>&1 | grep -v '^No stopped containers' || true ;; \
	esac

# The backup runner (ADR-0042) is a systemd unit that make up does not
# start: after up, say so while it is not running. Silent where systemctl
# cannot answer (no systemd).
PROD_SYSTEMCTL ?= systemctl
PROD_BACKUP_HINT = st=$$($(PROD_SYSTEMCTL) is-active routevpn-backup-runner.service 2>/dev/null | head -n 1) || true; \
	case $$st in \
	  ''|active|activating|reloading|deactivating) ;; \
	  *) echo "note: the backup runner is not running ($$st), so the dashboard cannot back up or restore: sudo make backup-setup (docs/operations/backup-restore.md, One-command setup)" ;; \
	esac

.PHONY: backup-setup
backup-setup: prod-check ## Production: install age, the scheduled backups and the dashboard's backup runner, and start it (as root; asks for the age public key, or BACKUP_AGE_RECIPIENT=age1...)
	@ROUTEVPN_CHECKOUT="$(PROD_DIR)" PROD_ENV_FILE="$(PROD_ENV_FILE)" PROD_IMAGES_FILE="$(PROD_IMAGES_FILE)" \
	  PROD_PROFILES="$(PROD_PROFILES)" PROD_RELEASE_LINK="$(PROD_RELEASE_LINK)" \
	  BACKUP_AGE_RECIPIENT="$(BACKUP_AGE_RECIPIENT)" "$(PROD_DIR)/scripts/backup-setup.sh"

.PHONY: agent-release
agent-release: prod-check ## Production: only fetch the Agent release node setup serves, from AGENT_RELEASE_IMAGE
	@$(PROD_LOGIN)
	@$(PROD_AGENT_RELEASE)

.PHONY: down
down: prod-check ## Production: stop the stack (keeps volumes)
	$(PROD_COMPOSE) down

.PHONY: ps
ps: prod-check ## Production: list the services and their health
	$(PROD_COMPOSE) ps

.PHONY: logs
logs: prod-check ## Production: follow api and worker logs
	$(PROD_COMPOSE) logs -f api worker

# make admin you@example.com: the word after "admin" is the address (make
# would otherwise take it for a target); EMAIL=you@example.com works too.
ifeq ($(firstword $(MAKECMDGOALS)),admin)
ADMIN_ARG := $(word 2,$(MAKECMDGOALS))
ifneq ($(ADMIN_ARG),)
EMAIL ?= $(ADMIN_ARG)
$(eval $(ADMIN_ARG):;@:)
endif
endif

.PHONY: admin
# The address reaches the shell as an environment variable, never as text in
# the recipe. The password is read without echo, asked twice, and handed to
# the admin CLI on stdin only (printf is a bash builtin: no process list, no
# shell history, no argument).
admin: export ROUTEVPN_ADMIN_EMAIL := $(EMAIL)
admin: prod-check ## Production: create a superadmin (make admin you@example.com); asks for the password
	@[ -n "$$ROUTEVPN_ADMIN_EMAIL" ] || { echo "usage: make admin you@example.com (or make admin EMAIL=you@example.com)" >&2; exit 2; }
	@[[ "$$ROUTEVPN_ADMIN_EMAIL" =~ ^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$$ ]] || \
		{ echo "make admin: '$$ROUTEVPN_ADMIN_EMAIL' is not an e-mail address" >&2; exit 2; }
	@[ -t 0 ] || { echo "make admin asks for the password: run it on a terminal" >&2; exit 2; }
	@read -rs -p "Password for $$ROUTEVPN_ADMIN_EMAIL (12 characters or more): " pw; echo; \
	read -rs -p "The same password again: " pw2; echo; \
	[ "$$pw" = "$$pw2" ] || { echo "make admin: the two passwords differ; nothing was created" >&2; exit 1; }; \
	[ "$${#pw}" -ge 12 ] || { echo "make admin: the password needs 12 characters or more; nothing was created" >&2; exit 1; }; \
	printf '%s' "$$pw" | $(PROD_COMPOSE) run --rm -T --pull never admin create-superadmin --email "$$ROUTEVPN_ADMIN_EMAIL"
	@app=$$(sed -n 's/^APP_HOST=//p' "$(PROD_ENV_FILE)" 2>/dev/null | tail -1); \
	echo "Next: sign in at https://$${app:-<APP_HOST>} with this address and enable two-factor authentication (Profile); the admin area refuses accounts without it."

## --- Database --------------------------------------------------------------

.PHONY: migrate-up
migrate-up: ## Development: apply migrations via the compose migrate service
	docker compose run --rm migrate /app/migrate up

.PHONY: migrate-status
migrate-status: ## Development: show migration status
	docker compose run --rm migrate /app/migrate status

.PHONY: migrate-validate
migrate-validate: deps-up ## Apply, fully roll back and re-apply all migrations on a scratch database
	set -a; source .env; set +a; \
	ROUTEVPN_TEST_DATABASE_URL="$(TEST_DB_URL)" $(GO) test -count=1 -v -run 'TestMigrations|TestCommandsAgainstDatabase' ./internal/platform/database/ ./cmd/migrate/

## --- Docs ------------------------------------------------------------------

.PHONY: openapi-sync
openapi-sync: ## Copy the canonical OpenAPI spec into docs/api/
	cp api/openapi/openapi.yaml docs/api/openapi.yaml

.PHONY: ip-countries
ip-countries: ## Rebuild the built-in country list from the package pinned in scripts/ip-countries.sh
	GO="$(GO)" scripts/ip-countries.sh

.PHONY: api-docs
api-docs: ## Regenerate the endpoint reference in docs/api/reference/ from the spec
	ROUTEVPN_UPDATE_API_DOCS=1 $(GO) test -count=1 -run TestAPIReferenceIsInSync ./internal/app/api/

.PHONY: clean
clean: ## Remove build output
	rm -f $(addprefix bin/,$(CMDS)) coverage.out
