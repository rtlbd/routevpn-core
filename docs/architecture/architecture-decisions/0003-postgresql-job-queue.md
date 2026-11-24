# ADR-0003: PostgreSQL-backed durable job queue

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

Provisioning, revocation, reconciliation, usage collection, expiry, payment
processing and notifications must survive process crashes. They need retries
with backoff, a dead-letter state, idempotency and observable history. Job
creation must be atomic with the domain change that triggers it. Valkey must
not hold business-critical state.

## Decision

Implement a queue in `internal/platform/queue` on two tables (`jobs`,
`job_attempts`, migration 00002):

- **Enqueue** inserts a row and accepts any `DBTX`, so it can join the
  caller's transaction (transactional outbox). An optional
  `idempotency_key`, unique per `kind`, returns the existing job. Reusing a
  key with a different payload returns `ErrIdempotencyConflict`.
- **Claim:** `SELECT … FOR UPDATE SKIP LOCKED` ordered by `priority DESC,
  run_at, id`, filtered to the queues and kinds this worker handles. The
  same statement sets `status=running`, increments `attempts`, sets the lease
  (`locked_until = now() + timeout + grace`) and inserts a `job_attempts` row.
- **Fencing:** complete and fail update only `WHERE id AND status='running'
  AND locked_by=$worker AND attempts=$attempt`. A worker whose lease expired
  gets `ErrLeaseLost` and its result is discarded.
- **Retry:** capped exponential backoff with jitter. `Permanent(err)` →
  `dead` immediately. `RetryAfter(err, d)` overrides the delay. When
  attempts are exhausted the job becomes `dead`.
- **Recovery:** a reaper returns expired leases to `pending` (or `dead` if
  no attempts remain) and marks the attempt `lease_expired`.
- **Timeouts:** each attempt runs under `context.WithTimeout(timeout_seconds)`.
- **Shutdown:** stop claiming, wait `WORKER_SHUTDOWN_TIMEOUT`, then cancel job
  contexts. Interrupted jobs are rescheduled immediately (outcome
  `interrupted`).
- **Retention:** succeeded and cancelled jobs are pruned after
  `WORKER_JOB_RETENTION`. Dead jobs are kept for operators.
- All timestamps come from the database clock (`now()`).

Semantics are **at-least-once**, so every handler must be idempotent.

## Consequences

- No extra infrastructure. Jobs are visible and queryable with SQL, and are
  covered by PostgreSQL backups.
- Polling adds up to `WORKER_POLL_INTERVAL` latency (default 1s), and the
  next poll is immediate after a full batch. `LISTEN/NOTIFY` or a Valkey
  wake-up signal can be added later without changing semantics.
- Throughput is bounded by PostgreSQL. That is ample for control-plane
  volumes (thousands of jobs per minute), and the partial indexes keep the
  claim and reap paths small.
- `provisioning_jobs` and `provisioning_events` (Phase 5) are *domain*
  records of the provisioning state machine. Execution still goes through
  this generic queue.

## Alternatives considered

- **Valkey/Redis queues (Asynq and similar):** violates "no business-critical
  state only in Valkey", and cannot be atomic with domain transactions.
- **River (Go, Postgres):** a solid library, but it adds its own schema and
  migration lifecycle. Our needs are small enough to keep in-house with full
  test coverage. Worth revisiting if requirements grow (cron schedules,
  unique-by-args windows, a UI).
- **Kafka/RabbitMQ:** explicitly out of scope for V1.
