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
    NGW[nodegw process<br/>gRPC for Agents, issuing CA]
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
  NGW --> PG & VK
  MIG --> PG
  AGT -- "gRPC + mTLS (TLS 1.3, :9443): enrol, renew, heartbeat" --> NGW
  AGT --> XUI --> AWG
```

| Component | Binary | Responsibility | Status |
|---|---|---|---|
| API | `cmd/api` | Public REST API, request validation, authN/authZ, synchronous domain operations, enqueueing jobs | Foundation implemented |
| Worker | `cmd/worker` | Runs durable jobs (provisioning, reconciliation, usage collection, expiry, notifications), lease recovery, retention | Implemented: handlers for authentication e-mail, subscription expiry, provisioning, payments and notifications, plus the periodic tasks listed in [known-limitations.md](../roadmap/known-limitations.md) |
| Node gateway | `cmd/nodegw` | gRPC endpoint RouteVPN Agents dial out to: enrolment with a one-time token, node certificate renewal, heartbeats, and the `Connect` stream that carries peer commands and telemetry. Terminates mutual TLS itself (not behind Nginx) and is the only process holding the issuing CA key ([ADR-0017](architecture-decisions/0017-node-gateway-and-node-pki.md)). | Implemented (Phase 4); the `Connect` command stream since Phase 5 |
| Migrate | `cmd/migrate` | Applies versioned SQL migrations before API/worker start | Implemented |
| Admin CLI | `cmd/admin` | Operator commands: first superadmin, audit chain verification, `admin pki` (root CA, issuing CA, gateway certificate; no database) | Implemented |
| Agent | separate repository | Node-side executor that adapts Core commands to 3x-ui. Dials the node gateway; the Core never connects to a node. | Implemented in `routevpn-agent` (not in this repository) |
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
   (`internal/app/api`, `internal/app/worker`, `internal/app/nodegw`) and injected. No package-level
   mutable globals.
5. Every I/O call takes a `context.Context` and honours cancellation.

## Code layout

```
cmd/
  api/        main for the REST API (thin: bootstrap.Main)
  worker/     main for the job worker
  nodegw/     main for the node gateway (gRPC for RouteVPN Agents)
  migrate/    migration CLI
  admin/      operator CLI (create-superadmin, audit-verify, pki)
internal/
  app/
    api/      composition root and router for the API process
    worker/   composition root for the worker; job handler and periodic task registration
    nodegw/   composition root and gRPC server for the node gateway: TLS 1.3 config,
              certificate hot reload, auth/rate-limit interceptor, status mapping, metrics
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
    pki/        node PKI: root/issuing CA creation, node and server certificate issuance, CSR and PEM handling
    probe/      container healthcheck client
    queue/      durable PostgreSQL job queue
    reqctx/     request/correlation/client-IP context values
    server/     HTTP server lifecycle
    startup/    dependency waiting at boot
  telemetry/  Prometheus registry, HTTP and DB pool metrics
  nodes/      VPN node inventory, enrolment tokens, node authentication, renewal, heartbeats,
              health state machine and the worker's sweep/prune tasks (Phase 4)
  engines/    Core-managed engine settings and server keys: sealing, HPKE key transport,
              the vpn.sync_engine job and its scan (ADR-0035)
  appinfo/    the links and texts the mobile apps show, the notice and banner of their login
              screen, the banner of their main screen, and the FAQ, privacy policy and terms:
              validation, the seeded records, saving with a generation check and audit
              (ADR-0038, ADR-0050, ADR-0051, ADR-0053)
  wallet/     customers' prepaid balances: top-ups and their approval, the append-only ledger,
              corrections, the daily reconciliation (ADR-0054); payments/ buys with it, also by
              itself for customers who let their plan renew (ADR-0055)
  auth/ users/ admin/ … audit/   other domain modules (implemented, or a documented package boundary until their phase)
migrations/   versioned SQL + embed.go
api/openapi/  canonical OpenAPI 3.2.1 spec
api/proto/    gRPC contracts: routevpn/agent/v1/agent.proto (buf.yaml, buf.gen.yaml at the root)
api/gen/go/   generated Go code for api/proto (committed; `make proto`, never edited by hand)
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

The long-running processes (api, worker, nodegw) share one lifecycle
(`internal/platform/bootstrap`):

1. Load and validate configuration. All errors are reported together, and
   the process exits with code 2 on invalid configuration.
2. Build the JSON logger.
3. Node gateway only: check the CA material before anything else (the
   issuing CA key matches its certificate, the issuing CA is not a root and
   chains to the trust bundle). Its server certificate is loaded and checked
   when the gRPC listener is bound (step 6).
4. Connect to PostgreSQL (and Valkey for the API and the gateway), retrying
   with backoff for up to `STARTUP_DEPENDENCY_TIMEOUT`.
5. Verify the schema version is at least what the binary was built against.
   The worker and the gateway refuse to start otherwise. The API reports
   not-ready.
6. Bind listeners (public `HTTP_ADDR` for the API, `NODEGW_GRPC_ADDR` for
   the gateway, `OPS_ADDR` for all three).
7. On SIGTERM or SIGINT: mark readiness `draining`, wait `HTTP_DRAIN_DELAY`
   / `NODEGW_DRAIN_DELAY`, stop accepting requests, calls or jobs, let
   in-flight work finish (bounded by `HTTP_SHUTDOWN_TIMEOUT` /
   `NODEGW_SHUTDOWN_TIMEOUT` / `WORKER_SHUTDOWN_TIMEOUT`), then stop the ops
   listener and close pools.
