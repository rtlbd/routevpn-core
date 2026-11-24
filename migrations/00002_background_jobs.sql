-- Migration 00002: durable background jobs
--
-- PostgreSQL-backed job queue used by the worker process. See
-- docs/architecture/architecture-decisions/0003-postgresql-job-queue.md and
-- docs/database/schema-reference.md#00002_background_jobs.

-- +goose Up

CREATE TABLE jobs (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    kind            text        NOT NULL,
    queue           text        NOT NULL DEFAULT 'default',
    payload         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    status          text        NOT NULL DEFAULT 'pending',
    priority        smallint    NOT NULL DEFAULT 0,
    attempts        integer     NOT NULL DEFAULT 0,
    max_attempts    integer     NOT NULL DEFAULT 10,
    timeout_seconds integer     NOT NULL DEFAULT 300,
    run_at          timestamptz NOT NULL DEFAULT now(),
    idempotency_key text,
    correlation_id  text,
    locked_by       text,
    locked_until    timestamptz,
    last_error      text,
    started_at      timestamptz,
    finished_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT jobs_kind_format CHECK (kind ~ '^[a-z][a-z0-9_.]{0,99}$'),
    CONSTRAINT jobs_queue_format CHECK (queue ~ '^[a-z][a-z0-9_-]{0,62}$'),
    CONSTRAINT jobs_payload_object CHECK (jsonb_typeof(payload) = 'object'),
    CONSTRAINT jobs_payload_size CHECK (octet_length(payload::text) <= 65536),
    CONSTRAINT jobs_status_valid CHECK (status IN ('pending', 'running', 'succeeded', 'dead', 'cancelled')),
    CONSTRAINT jobs_priority_range CHECK (priority BETWEEN -100 AND 100),
    CONSTRAINT jobs_attempts_nonnegative CHECK (attempts >= 0),
    CONSTRAINT jobs_max_attempts_range CHECK (max_attempts BETWEEN 1 AND 100),
    CONSTRAINT jobs_attempts_within_max CHECK (attempts <= max_attempts),
    CONSTRAINT jobs_timeout_range CHECK (timeout_seconds BETWEEN 1 AND 86400),
    CONSTRAINT jobs_idempotency_key_length CHECK (idempotency_key IS NULL OR length(idempotency_key) BETWEEN 1 AND 200),
    CONSTRAINT jobs_correlation_id_length CHECK (correlation_id IS NULL OR length(correlation_id) BETWEEN 1 AND 128),
    CONSTRAINT jobs_last_error_length CHECK (last_error IS NULL OR length(last_error) <= 4000),
    -- A running job always has an owner and a lease; any other state has neither.
    CONSTRAINT jobs_lease_consistency CHECK (
        (status = 'running') = (locked_by IS NOT NULL AND locked_until IS NOT NULL)
        AND (locked_by IS NULL) = (locked_until IS NULL)
    ),
    -- Terminal states record when they were reached.
    CONSTRAINT jobs_terminal_finished CHECK (
        (status IN ('succeeded', 'dead', 'cancelled')) = (finished_at IS NOT NULL)
    )
);

COMMENT ON TABLE jobs IS 'Durable background jobs. Source of truth for job state; workers claim rows with FOR UPDATE SKIP LOCKED.';
COMMENT ON COLUMN jobs.attempts IS 'Number of attempts started so far (incremented on claim).';
COMMENT ON COLUMN jobs.locked_until IS 'Lease deadline. A running job past this time is reclaimed by the reaper.';
COMMENT ON COLUMN jobs.idempotency_key IS 'Optional deduplication key, unique per kind. Re-enqueueing returns the existing job.';

-- Idempotent enqueue: at most one job per (kind, idempotency_key), forever
-- (until the job row is pruned by retention).
CREATE UNIQUE INDEX jobs_kind_idempotency_key_uq
    ON jobs (kind, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

-- Claim path: ready pending jobs ordered by priority then age.
CREATE INDEX jobs_claim_idx
    ON jobs (queue, priority DESC, run_at, id)
    WHERE status = 'pending';

-- Reaper path: running jobs by lease deadline.
CREATE INDEX jobs_lease_idx
    ON jobs (locked_until)
    WHERE status = 'running';

-- Retention path: terminal jobs eligible for pruning.
CREATE INDEX jobs_prune_idx
    ON jobs (finished_at)
    WHERE status IN ('succeeded', 'cancelled');

-- Operator lookups of dead jobs by kind.
CREATE INDEX jobs_dead_idx
    ON jobs (kind, finished_at DESC)
    WHERE status = 'dead';

CREATE TRIGGER jobs_set_updated_at
    BEFORE UPDATE ON jobs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- One row per execution attempt: the job history.
CREATE TABLE job_attempts (
    id          bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    job_id      uuid        NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    attempt     integer     NOT NULL,
    worker_id   text        NOT NULL,
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    outcome     text        NOT NULL DEFAULT 'running',
    error       text,

    CONSTRAINT job_attempts_attempt_positive CHECK (attempt >= 1),
    CONSTRAINT job_attempts_worker_id_length CHECK (length(worker_id) BETWEEN 1 AND 200),
    CONSTRAINT job_attempts_outcome_valid CHECK (
        outcome IN ('running', 'succeeded', 'failed', 'timed_out', 'lease_expired', 'interrupted')
    ),
    CONSTRAINT job_attempts_finished_consistency CHECK ((outcome = 'running') = (finished_at IS NULL)),
    CONSTRAINT job_attempts_error_length CHECK (error IS NULL OR length(error) <= 4000),
    CONSTRAINT job_attempts_job_attempt_uq UNIQUE (job_id, attempt)
);

COMMENT ON TABLE job_attempts IS 'Execution history of jobs: one row per attempt, with outcome and error.';

-- +goose Down
DROP TABLE IF EXISTS job_attempts;
DROP TABLE IF EXISTS jobs;
