package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/routetechnologies/routevpn-core/internal/platform/database"
	"github.com/routetechnologies/routevpn-core/internal/platform/reqctx"
)

// EnqueueParams describes a job to create.
type EnqueueParams struct {
	Kind  string
	Queue string // default "default"
	// Payload is marshalled to a JSON object. Never put secrets in payloads:
	// they are stored in plaintext and visible to operators.
	Payload     any
	Priority    int16         // -100..100, higher runs first
	MaxAttempts int           // default 10
	Timeout     time.Duration // per-attempt execution timeout, default 5m
	RunAt       time.Time     // zero means now
	// IdempotencyKey deduplicates jobs of the same kind: enqueueing again
	// with the same key returns the existing job instead of creating one.
	IdempotencyKey string
	// CorrelationID defaults to the correlation ID in ctx.
	CorrelationID string
}

// EnqueueResult reports the job ID and whether an existing job was returned.
type EnqueueResult struct {
	ID        uuid.UUID
	Duplicate bool
}

type normalised struct {
	id          uuid.UUID
	kind        string
	queue       string
	payload     []byte
	priority    int16
	maxAttempts int
	timeoutSecs int
	runAt       *time.Time
	idemKey     *string
	corrID      *string
}

func normalise(ctx context.Context, p EnqueueParams) (normalised, error) {
	var n normalised
	if !ValidKind(p.Kind) {
		return n, fmt.Errorf("queue: invalid job kind %q", p.Kind)
	}
	n.kind = p.Kind
	n.queue = p.Queue
	if n.queue == "" {
		n.queue = DefaultQueue
	}
	if !ValidQueue(n.queue) {
		return n, fmt.Errorf("queue: invalid queue name %q", n.queue)
	}
	payload := p.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return n, fmt.Errorf("queue: marshal payload: %w", err)
	}
	if len(b) == 0 || b[0] != '{' {
		return n, errors.New("queue: payload must encode to a JSON object")
	}
	if len(b) > MaxPayloadBytes {
		return n, fmt.Errorf("queue: payload is %d bytes, limit %d", len(b), MaxPayloadBytes)
	}
	n.payload = b
	if p.Priority < -100 || p.Priority > 100 {
		return n, fmt.Errorf("queue: priority %d out of range [-100, 100]", p.Priority)
	}
	n.priority = p.Priority
	n.maxAttempts = p.MaxAttempts
	if n.maxAttempts == 0 {
		n.maxAttempts = DefaultMaxAttempts
	}
	if n.maxAttempts < 1 || n.maxAttempts > 100 {
		return n, fmt.Errorf("queue: max attempts %d out of range [1, 100]", n.maxAttempts)
	}
	timeout := p.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if timeout < time.Second || timeout > MaxTimeout {
		return n, fmt.Errorf("queue: timeout %s out of range [1s, %s]", timeout, MaxTimeout)
	}
	n.timeoutSecs = int(math.Ceil(timeout.Seconds()))
	if !p.RunAt.IsZero() {
		t := p.RunAt.UTC()
		n.runAt = &t
	}
	if p.IdempotencyKey != "" {
		if len(p.IdempotencyKey) > MaxIdempotencyKey {
			return n, fmt.Errorf("queue: idempotency key longer than %d bytes", MaxIdempotencyKey)
		}
		k := p.IdempotencyKey
		n.idemKey = &k
	}
	corr := p.CorrelationID
	if corr == "" {
		corr = reqctx.CorrelationID(ctx)
	}
	if corr != "" {
		if len(corr) > MaxCorrelationIDLen {
			corr = corr[:MaxCorrelationIDLen]
		}
		n.corrID = &corr
	}
	n.id, err = uuid.NewV7()
	if err != nil {
		return n, fmt.Errorf("queue: generate id: %w", err)
	}
	return n, nil
}

// Enqueue inserts a job using db, which may be a pool or a transaction. When
// called inside the caller's transaction the job becomes visible to workers
// only if that transaction commits.
func Enqueue(ctx context.Context, db database.DBTX, p EnqueueParams) (EnqueueResult, error) {
	n, err := normalise(ctx, p)
	if err != nil {
		return EnqueueResult{}, err
	}
	var id uuid.UUID
	err = db.QueryRow(ctx, `
		INSERT INTO jobs (id, kind, queue, payload, priority, max_attempts, timeout_seconds,
		                  run_at, idempotency_key, correlation_id)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, COALESCE($8::timestamptz, now()), $9, $10)
		ON CONFLICT (kind, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		RETURNING id`,
		n.id, n.kind, n.queue, string(n.payload), n.priority, n.maxAttempts, n.timeoutSecs,
		n.runAt, n.idemKey, n.corrID,
	).Scan(&id)
	if err == nil {
		return EnqueueResult{ID: id}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return EnqueueResult{}, fmt.Errorf("queue: enqueue %s: %w", n.kind, err)
	}

	// Conflict on the idempotency key: return the existing job, but only if
	// it was enqueued with an equivalent payload.
	var samePayload bool
	err = db.QueryRow(ctx, `
		SELECT id, payload = $3::jsonb FROM jobs WHERE kind = $1 AND idempotency_key = $2`,
		n.kind, *n.idemKey, string(n.payload),
	).Scan(&id, &samePayload)
	if err != nil {
		return EnqueueResult{}, fmt.Errorf("queue: load existing job for idempotency key: %w", err)
	}
	if !samePayload {
		return EnqueueResult{ID: id, Duplicate: true}, ErrIdempotencyConflict
	}
	return EnqueueResult{ID: id, Duplicate: true}, nil
}

// Store performs worker-side job state transitions.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore returns a Store using pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Enqueue inserts a job outside any caller transaction.
func (s *Store) Enqueue(ctx context.Context, p EnqueueParams) (EnqueueResult, error) {
	return Enqueue(ctx, s.pool, p)
}

// ClaimParams selects jobs to claim.
type ClaimParams struct {
	WorkerID string
	Queues   []string
	Kinds    []string // only kinds this worker can handle
	Limit    int
	// LeaseGrace is added to each job's timeout to form the lease, covering
	// clock skew and result-reporting latency.
	LeaseGrace time.Duration
}

// Claim atomically moves up to Limit ready jobs to running, assigns them to
// the worker with a lease, increments their attempt counter and records the
// attempt in job_attempts.
func (s *Store) Claim(ctx context.Context, p ClaimParams) ([]*Job, error) {
	if p.Limit <= 0 || len(p.Kinds) == 0 || len(p.Queues) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		WITH candidate AS (
			SELECT id FROM jobs
			WHERE status = 'pending'
			  AND run_at <= now()
			  AND queue = ANY($1::text[])
			  AND kind = ANY($2::text[])
			ORDER BY priority DESC, run_at, id
			LIMIT $3
			FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE jobs j
			SET status = 'running',
			    attempts = j.attempts + 1,
			    locked_by = $4,
			    locked_until = now() + make_interval(secs => j.timeout_seconds + $5::float8),
			    started_at = now(),
			    last_error = NULL
			FROM candidate c
			WHERE j.id = c.id
			RETURNING j.id, j.kind, j.queue, j.payload, j.priority, j.attempts, j.max_attempts,
			          j.timeout_seconds, j.correlation_id, j.created_at, j.run_at
		), history AS (
			INSERT INTO job_attempts (job_id, attempt, worker_id)
			SELECT id, attempts, $4 FROM claimed
		)
		SELECT id, kind, queue, payload, priority, attempts, max_attempts,
		       timeout_seconds, COALESCE(correlation_id, ''), created_at, run_at
		FROM claimed
		ORDER BY priority DESC, run_at, id`,
		p.Queues, p.Kinds, p.Limit, p.WorkerID, p.LeaseGrace.Seconds(),
	)
	if err != nil {
		return nil, fmt.Errorf("queue: claim: %w", err)
	}
	jobs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Job, error) {
		var j Job
		var timeoutSecs int
		var payload []byte
		if err := row.Scan(&j.ID, &j.Kind, &j.Queue, &payload, &j.Priority, &j.Attempt, &j.MaxAttempts,
			&timeoutSecs, &j.CorrelationID, &j.CreatedAt, &j.RunAt); err != nil {
			return nil, err
		}
		j.Payload = json.RawMessage(payload)
		j.Timeout = time.Duration(timeoutSecs) * time.Second
		return &j, nil
	})
	if err != nil {
		return nil, fmt.Errorf("queue: claim scan: %w", err)
	}
	return jobs, nil
}

// Complete marks a running job succeeded. It returns ErrLeaseLost if the job
// is no longer owned by this worker attempt.
func (s *Store) Complete(ctx context.Context, j *Job, workerID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE jobs
			SET status = 'succeeded', locked_by = NULL, locked_until = NULL,
			    last_error = NULL, finished_at = now()
			WHERE id = $1 AND status = 'running' AND locked_by = $2 AND attempts = $3`,
			j.ID, workerID, j.Attempt)
		if err != nil {
			return fmt.Errorf("queue: complete: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrLeaseLost
		}
		return finishAttempt(ctx, tx, j, OutcomeSucceeded, "")
	})
}

// fail records a failed attempt and either reschedules or dead-letters the
// job according to d. It returns ErrLeaseLost if the lease was lost.
func (s *Store) fail(ctx context.Context, j *Job, workerID, outcome, errMsg string, d decision) error {
	errMsg = truncateError(errMsg)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE jobs
			SET status = CASE WHEN $4 THEN 'dead' ELSE 'pending' END,
			    run_at = CASE WHEN $4 THEN run_at ELSE now() + make_interval(secs => $5::float8) END,
			    finished_at = CASE WHEN $4 THEN now() ELSE NULL END,
			    locked_by = NULL, locked_until = NULL,
			    last_error = $6
			WHERE id = $1 AND status = 'running' AND locked_by = $2 AND attempts = $3`,
			j.ID, workerID, j.Attempt, d.dead, d.delay.Seconds(), errMsg)
		if err != nil {
			return fmt.Errorf("queue: fail: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrLeaseLost
		}
		return finishAttempt(ctx, tx, j, outcome, errMsg)
	})
}

func finishAttempt(ctx context.Context, tx pgx.Tx, j *Job, outcome, errMsg string) error {
	var e *string
	if errMsg != "" {
		e = &errMsg
	}
	_, err := tx.Exec(ctx, `
		UPDATE job_attempts SET finished_at = now(), outcome = $3, error = $4
		WHERE job_id = $1 AND attempt = $2 AND outcome = 'running'`,
		j.ID, j.Attempt, outcome, e)
	if err != nil {
		return fmt.Errorf("queue: record attempt: %w", err)
	}
	return nil
}

// ReapExpired recovers jobs whose lease expired (worker crashed, was killed
// or partitioned). They return to pending immediately, or to dead if their
// attempts are exhausted. Returns counts of requeued and dead-lettered jobs.
func (s *Store) ReapExpired(ctx context.Context) (requeued, dead int64, err error) {
	err = s.pool.QueryRow(ctx, `
		WITH expired AS (
			SELECT id FROM jobs
			WHERE status = 'running' AND locked_until < now()
			FOR UPDATE SKIP LOCKED
		), reaped AS (
			UPDATE jobs j
			SET status = CASE WHEN j.attempts >= j.max_attempts THEN 'dead' ELSE 'pending' END,
			    finished_at = CASE WHEN j.attempts >= j.max_attempts THEN now() ELSE NULL END,
			    run_at = now(),
			    locked_by = NULL, locked_until = NULL,
			    last_error = 'lease expired before the worker reported a result'
			FROM expired e
			WHERE j.id = e.id
			RETURNING j.id, j.attempts, j.status
		), history AS (
			UPDATE job_attempts a
			SET finished_at = now(), outcome = 'lease_expired',
			    error = 'lease expired before the worker reported a result'
			FROM reaped r
			WHERE a.job_id = r.id AND a.attempt = r.attempts AND a.outcome = 'running'
		)
		SELECT count(*) FILTER (WHERE status = 'pending'), count(*) FILTER (WHERE status = 'dead')
		FROM reaped`).Scan(&requeued, &dead)
	if err != nil {
		return 0, 0, fmt.Errorf("queue: reap expired leases: %w", err)
	}
	return requeued, dead, nil
}

// Prune deletes succeeded and cancelled jobs (and their history) that
// finished more than olderThan ago, in batches of at most batch rows. Dead
// jobs are never pruned automatically: they require operator attention.
func (s *Store) Prune(ctx context.Context, olderThan time.Duration, batch int) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM jobs WHERE id IN (
			SELECT id FROM jobs
			WHERE status IN ('succeeded', 'cancelled')
			  AND finished_at < now() - make_interval(secs => $1::float8)
			LIMIT $2
		)`, olderThan.Seconds(), batch)
	if err != nil {
		return 0, fmt.Errorf("queue: prune: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Cancel cancels a pending job. Running jobs cannot be cancelled in V1.
func (s *Store) Cancel(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE jobs SET status = 'cancelled', finished_at = now()
		WHERE id = $1 AND status = 'pending'`, id)
	if err != nil {
		return fmt.Errorf("queue: cancel: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	return ErrNotCancellable
}

// Get loads a job's full state.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (*JobInfo, error) {
	var j JobInfo
	var payload []byte
	var timeoutSecs int
	var idem, corr, lockedBy, lastErr *string
	err := s.pool.QueryRow(ctx, `
		SELECT id, kind, queue, payload, status, priority, attempts, max_attempts, timeout_seconds,
		       run_at, idempotency_key, correlation_id, locked_by, locked_until, last_error,
		       started_at, finished_at, created_at, updated_at
		FROM jobs WHERE id = $1`, id).Scan(
		&j.ID, &j.Kind, &j.Queue, &payload, &j.Status, &j.Priority, &j.Attempts, &j.MaxAttempts, &timeoutSecs,
		&j.RunAt, &idem, &corr, &lockedBy, &j.LockedUntil, &lastErr,
		&j.StartedAt, &j.FinishedAt, &j.CreatedAt, &j.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("queue: get: %w", err)
	}
	j.Payload = json.RawMessage(payload)
	j.Timeout = time.Duration(timeoutSecs) * time.Second
	j.IdempotencyKey = deref(idem)
	j.CorrelationID = deref(corr)
	j.LockedBy = deref(lockedBy)
	j.LastError = deref(lastErr)
	return &j, nil
}

// Attempts returns a job's execution history, oldest first.
func (s *Store) Attempts(ctx context.Context, id uuid.UUID) ([]AttemptInfo, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT attempt, worker_id, started_at, finished_at, outcome, COALESCE(error, '')
		FROM job_attempts WHERE job_id = $1 ORDER BY attempt`, id)
	if err != nil {
		return nil, fmt.Errorf("queue: attempts: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (AttemptInfo, error) {
		var a AttemptInfo
		err := row.Scan(&a.Attempt, &a.WorkerID, &a.StartedAt, &a.FinishedAt, &a.Outcome, &a.Error)
		return a, err
	})
}

// QueueStat is a count of jobs per queue and status.
type QueueStat struct {
	Queue  string
	Status Status
	Count  int64
	// OldestReadyAge is the age of the oldest ready pending job (pending rows only).
	OldestReadyAge time.Duration
}

// Stats returns job counts for non-terminal states and dead jobs.
func (s *Store) Stats(ctx context.Context) ([]QueueStat, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT queue, status, count(*),
		       COALESCE(EXTRACT(EPOCH FROM now() - min(run_at) FILTER (WHERE status = 'pending' AND run_at <= now())), 0)
		FROM jobs
		WHERE status IN ('pending', 'running', 'dead')
		GROUP BY queue, status`)
	if err != nil {
		return nil, fmt.Errorf("queue: stats: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (QueueStat, error) {
		var q QueueStat
		var age float64
		err := row.Scan(&q.Queue, &q.Status, &q.Count, &age)
		q.OldestReadyAge = time.Duration(age * float64(time.Second))
		return q, err
	})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
