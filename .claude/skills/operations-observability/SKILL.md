---
name: operations-observability
description: RouteVPN Core operations work — Prometheus metrics and alert rules with promtool unit tests, Grafana dashboards, structured logging, health/readiness, Docker images and Compose overlays (base, production, HA), Nginx edge config, backups/PITR/off-site copies, systemd units, release workflow and deployment hardening. Use when adding metrics or alerts, changing configs/, deployments/, compose files, Dockerfiles, scripts/ or CI workflows.
---

# Operations and observability

## Purpose
Make every new failure mode visible to an operator and keep deployments
reproducible, least-privilege and recoverable.

## When to use
Changes in `internal/telemetry`, metrics in any module, `configs/**`,
`deployments/**`, `compose*.yaml`, `Dockerfile`, `web/Dockerfile`,
`scripts/**`, `.github/workflows/**`.

## Project context
- Docs: `docs/operations/{monitoring,deployment,configuration,backup-restore,disaster-recovery,high-availability,incident-response,troubleshooting}.md`,
  `docs/architecture/deployment-architecture.md`.
- Metrics: Prometheus client, names prefixed `routevpn_`; process ops
  listener (`OPS_ADDR`) serves `/healthz`, `/readyz`, `/metrics` — not public.
- Alerts: `configs/prometheus/alerts.yml` with unit tests in
  `alerts_test.yml` (`make prom-check`). Delivery: Alertmanager,
  `configs/alertmanager/` (`entrypoint.sh` writes its configuration from
  `ALERT_EMAIL_TO`, `SMTP_*` and the secret files; `make prom-check` runs
  `entrypoint_test.sh`, `make test-alerting` sends an alert through to
  Mailpit). Dashboards: `configs/grafana/dashboards/*.json` (provisioned).
- Images: distroless, non-root (`nonroot:nonroot`), read-only, caps dropped;
  Trivy in CI; releases deploy by digest (ADR-0024).
- Backups: `scripts/backup.sh` (age-encrypted), PITR (ADR-0026), off-site
  copies; HA overlay `compose.ha.yaml` (ADR-0027).

## Required workflow
1. For a new failure mode, decide the signal: counter/gauge/histogram, log
   event, readiness check, or audit event.
2. Add the metric in the module (registered via the injected registry —
   no global registry), with bounded label cardinality.
3. Add/adjust alert rules **and** their promtool unit tests; update a Grafana
   panel if operators need it; document in `docs/operations/monitoring.md`
   and the module doc's Metrics section.
4. For compose/config changes run `make compose-config`; for images
   `make docker-build` (Docker needed).
5. For CI changes keep `permissions: contents: read`, SHA-pinned actions,
   `persist-credentials: false`, no secrets, unique ports/project names per job.

## Technical rules
- Labels never contain user IDs, e-mails, IPs, tokens or other unbounded values.
- Readiness reflects dependencies (DB, schema version, Valkey); liveness does not.
- New env vars: `internal/platform/config` + `.env.example` +
  `docs/operations/configuration.md`; secrets via `_FILE`.
- Production compose: no published DB/Valkey ports, TLS to PostgreSQL
  (`verify-full`/`verify-ca`), Valkey ACL file.
- Pinned tool versions live in the `Makefile`; bump deliberately in a
  dedicated change.
- Never run `restore.sh`, `pitr-restore.sh`, `ha-failover.sh`,
  `ha-rebuild-standby.sh` or `docker compose down -v` on a real environment
  unless the user explicitly asks.

## Security requirements
- Containers stay non-root/read-only; do not add capabilities or mount the
  Docker socket into app containers.
- Nginx keeps CSP, HSTS, `server_tokens off`, no query strings in access logs,
  internal endpoints hidden.
- Backups leave the host only encrypted.

## Quality checklist
- [ ] Metric + alert + promtool test + doc for each new failure mode
- [ ] `make compose-config`, `make prom-check` and, for a change to alert delivery, `make test-alerting` pass (or reported not run: need Docker)
- [ ] Config documented; secrets via `_FILE`
- [ ] CI least privilege preserved

## Validation
`make prom-check`, `make test-alerting`, `make compose-config`, `make docker-build`,
`make build` (no Docker). Report Docker-dependent checks as not run when
Docker is unavailable.

## Common mistakes
- High-cardinality labels (per user/peer) on Prometheus metrics.
- Alert without a unit test, or a test that never fires the alert.
- Exposing `/metrics` or `/readyz` through Nginx.
