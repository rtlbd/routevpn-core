# System Architecture

## Components

```mermaid
flowchart TB
  subgraph Clients
    AND[Android client]
    ADM[Admin / reseller panels]
  end
  subgraph Edge
    NGX[Nginx<br/>TLS, rate limit, request IDs]
  end
  subgraph Core["RouteVPN Core (modular monolith)"]
    API[api process<br/>REST /api/v1]
    WRK[worker process<br/>durable jobs]
    MIG[migrate<br/>one-shot]
  end
  subgraph Data
    PG[(PostgreSQL 19<br/>source of truth)]
    VK[(Valkey 9.2<br/>cache, coordination)]
  end
  subgraph Node["Each VPN node"]
    AGT[RouteVPN Agent]
    XUI[3x-ui<br/>localhost only]
    AWG[AmneziaWG]
  end
  AND & ADM -- HTTPS --> NGX --> API
  API --> PG & VK
  WRK --> PG
  MIG --> PG
  WRK -- "gRPC + mTLS (Phase 4)" --> AGT
  AGT -- "gRPC + mTLS: heartbeat, events" --> API
  AGT --> XUI --> AWG
```

| Component | Binary | Responsibility | Status |
|---|---|---|---|
| API | `cmd/api` | Public REST API, request validation, authN/authZ, synchronous domain operations, enqueueing jobs | Foundation implemented |
| Worker | `cmd/worker` | Runs durable jobs (provisioning, reconciliation, usage collection, expiry, notifications), lease recovery, retention | Queue engine implemented. No domain handlers yet. |
| Migrate | `cmd/migrate` | Applies versioned SQL migrations before API/worker start | Implemented |
| Agent | separate repository | Node-side executor that adapts Core commands to 3x-ui | Phase 4/5 |
| Nginx | config in `configs/nginx` | TLS termination, edge rate limiting, request IDs, hides internal endpoints | Implemented |
| PostgreSQL | — | All business-critical state, plus the job queue | Implemented |
| Valkey | — | Rate-limit counters, short-lived caches and locks. Every value must be safe to lose. | Client and readiness implemented |
| Prometheus / Grafana | config in `configs/` | Metrics scraping, alerting, dashboards | Scrape config and alert rules implemented |

Why a modular monolith plus a separate worker:
[ADR-0001](architecture-decisions/0001-modular-monolith-with-separate-worker.md).

## Layering

```mermaid
flowchart LR
  H[HTTP handlers / gRPC servers] --> S[Domain services]
  J[Job handlers] --> S
  S --> R[Repository interfaces]
  S --> E[Engine / provider interfaces]
  R -.implemented by.-> PGI[PostgreSQL repositories]
  E -.implemented by.-> ADP[Adapters: Agent client, payment providers, email]
```

Rules, enforced by code review (see [coding-standards.md](../development/coding-standards.md)):

1. Domain services depend on interfaces they define themselves. Never on
   HTTP, pgx, valkey-go or 3x-ui types.
2. Handlers do decoding, validation, authorization and response mapping
   only. They never write SQL.
3. API response DTOs are separate types from database rows.
4. Every dependency is constructed in a composition root
   (`internal/app/api`, `internal/app/worker`) and injected. No package-level
   mutable globals.
5. Every I/O call takes a `context.Context` and honours cancellation.

## Code layout

```
cmd/
  api/        main for the REST API (thin: bootstrap.Main)
  worker/     main for the job worker
  migrate/    migration CLI
internal/
  app/
    api/      composition root and router for the API process
    worker/   composition root for the worker; job handler registration
  platform/   cross-cutting infrastructure (no business logic)
    bootstrap/  subcommands (run|healthcheck|version), config, logger, signals
    buildinfo/  version stamping
    cache/      Valkey client
    config/     env + _FILE secret loading and validation
    database/   pgx pool, migrator, schema checker; dbtest/ test helper
    health/     liveness/readiness
    httpx/      response envelope, error codes, strict JSON decoding
      middleware/ request ID, client IP, access log/metrics, recover, security headers, CORS, body limit, timeout
    logger/     slog JSON logger with redaction
    ops/        internal ops listener (/healthz, /readyz, /metrics)
    probe/      container healthcheck client
    queue/      durable PostgreSQL job queue
    reqctx/     request/correlation/client-IP context values
    server/     HTTP server lifecycle
    startup/    dependency waiting at boot
  telemetry/  Prometheus registry, HTTP and DB pool metrics
  auth/ users/ admin/ … audit/   domain modules (documented package boundary only, until their phase)
migrations/   versioned SQL + embed.go
api/openapi/  canonical OpenAPI 3.1 spec
api/proto/    gRPC contracts (Phase 4)
configs/      nginx, prometheus, grafana configuration
deployments/  production compose override
scripts/      developer scripts
tests/e2e/    black-box tests against a running stack
docs/         all documentation
```

Deviations from the initial proposed structure (`internal/app`, `cmd/migrate`,
extra platform packages, `internal/platform/queue` naming) are recorded in
[ADR-0009](architecture-decisions/0009-repository-structure.md).

## Process lifecycle

Both long-running processes share one lifecycle (`internal/platform/bootstrap`):

1. Load and validate configuration. All errors are reported together, and
   the process exits with code 2 on invalid configuration.
2. Build the JSON logger.
3. Connect to PostgreSQL (and Valkey for the API), retrying with backoff
   for up to `STARTUP_DEPENDENCY_TIMEOUT`.
4. Verify the schema version is at least what the binary was built against.
   The worker refuses to start otherwise. The API reports not-ready.
5. Bind listeners (public `HTTP_ADDR` for the API, `OPS_ADDR` for both).
6. On SIGTERM or SIGINT: mark readiness `draining`, wait `HTTP_DRAIN_DELAY`,
   stop accepting requests or jobs, let in-flight work finish (bounded by
   `HTTP_SHUTDOWN_TIMEOUT` / `WORKER_SHUTDOWN_TIMEOUT`), then stop the ops
   listener and close pools.
