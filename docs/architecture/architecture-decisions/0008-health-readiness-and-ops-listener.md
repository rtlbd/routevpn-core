# ADR-0008: Health, readiness and a separate ops listener

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

Orchestrators and load balancers need probes. Prometheus needs metrics.
None of this should be exposed publicly or reveal internal details.

## Decision

- `/healthz` (**liveness**) always returns 200 while the process serves
  HTTP. It runs no dependency checks, so a database outage does not trigger
  mass restarts.
- `/readyz` (**readiness**) runs named checks concurrently under
  `READINESS_CHECK_TIMEOUT`. API checks: `database`, `schema`, `valkey`.
  Worker checks: `database`, `schema`, `job_runner`. The response contains
  only check names and `ok`/`fail`, and errors are logged. It returns 503
  `draining` after SIGTERM.
- Each process has an **ops listener** (`OPS_ADDR`, default `:9091`) that
  serves `/healthz`, `/readyz` and `/metrics`. The API's public listener
  also serves `/healthz` and `/readyz`, but Nginx blocks `/readyz` and
  `/metrics` at the edge.
- The distroless image has no shell, so container health checks use the
  binary itself (`/app/api healthcheck`), which probes its own `/readyz` on
  loopback.
- A `routevpn_dependency_up{dependency}` gauge mirrors readiness results.

## Consequences

- Metrics are never reachable from the internet, even if a route is
  misconfigured on the public listener.
- Shutdown can advertise draining before connections close
  (`HTTP_DRAIN_DELAY`).
