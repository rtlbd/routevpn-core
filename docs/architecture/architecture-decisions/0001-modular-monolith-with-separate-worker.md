# ADR-0001: Modular monolith with a separate worker process

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

The domain has many modules (identity, subscriptions, devices, nodes,
provisioning, billing, and more) and most of them share transactions. For
example, activating a device allocates an IP, creates a peer row and
enqueues a provisioning job, all atomically. The team is small, and V1
must stay simple to operate.

## Decision

- Build **one Go module** with domain packages under `internal/<module>`,
  separated by explicit interfaces.
- Ship **two long-running binaries** from it: `api` (synchronous REST) and
  `worker` (asynchronous jobs), plus a one-shot `migrate` binary. They share
  one PostgreSQL database.
- No microservices, Kafka or Kubernetes in V1.

## Consequences

- Cross-module operations can be single ACID transactions, including the
  enqueueing of jobs (transactional outbox).
- The API and worker scale and fail independently. A slow node or a
  provisioning backlog cannot exhaust API request capacity.
- Module boundaries are a matter of discipline (code review, package
  structure), not a network boundary. Packages must not reach into each
  other's tables.
- Splitting a module out later stays possible because it already sits behind
  interfaces.

## Alternatives considered

- **Microservices:** distributed transactions, much higher operational cost.
  Rejected for V1.
- **Single binary running jobs in-process:** simpler, but couples job load to
  API latency and complicates scaling and graceful shutdown. Rejected.
