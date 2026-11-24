// Package queue implements the durable, PostgreSQL-backed background job
// queue described in docs/architecture/architecture-decisions/0003-postgresql-job-queue.md.
//
// Guarantees:
//   - Jobs are durable: state lives only in PostgreSQL.
//   - Enqueue can join the caller's transaction (transactional outbox), so a
//     domain change and the job that acts on it commit or roll back together.
//   - At-least-once execution. Handlers MUST be idempotent: a job may run
//     again after a worker crash or lease expiry.
//   - Claims use FOR UPDATE SKIP LOCKED, so many workers can poll safely.
//   - Every claim carries a lease; results are fenced by (worker, attempt) so a
//     worker whose lease expired cannot overwrite a newer attempt's result.
//   - Failed attempts retry with capped exponential backoff and jitter until
//     max_attempts, then the job becomes "dead" (dead-letter) for operators.
package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
)

// Status is the lifecycle state of a job.
type Status string

// Job states. Transitions:
//
//	pending → running → succeeded
//	running → pending   (retryable failure, lease expiry)
//	running → dead      (attempts exhausted or permanent failure)
//	pending → cancelled (operator cancellation)
const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusDead      Status = "dead"
	StatusCancelled Status = "cancelled"
)

// Attempt outcomes recorded in job_attempts.
const (
	OutcomeSucceeded    = "succeeded"
	OutcomeFailed       = "failed"
	OutcomeTimedOut     = "timed_out"
	OutcomeLeaseExpired = "lease_expired"
	OutcomeInterrupted  = "interrupted"
)

// Limits mirrored by database CHECK constraints (migration 00002).
const (
	MaxPayloadBytes     = 64 << 10
	MaxErrorLength      = 4000
	DefaultQueue        = "default"
	DefaultMaxAttempts  = 10
	DefaultTimeout      = 5 * time.Minute
	MaxTimeout          = 24 * time.Hour
	MaxIdempotencyKey   = 200
	MaxCorrelationIDLen = 128
)

var (
	kindPattern  = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,99}$`)
	queuePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
)

// Sentinel errors.
var (
	// ErrLeaseLost means the job is no longer owned by this attempt (its lease
	// expired and it was reclaimed). The result of the attempt is discarded.
	ErrLeaseLost = errors.New("queue: job lease lost")
	// ErrIdempotencyConflict means a job with the same kind and idempotency
	// key exists with a different payload.
	ErrIdempotencyConflict = errors.New("queue: idempotency key reused with a different payload")
	// ErrNotFound means no job matched.
	ErrNotFound = errors.New("queue: job not found")
	// ErrNotCancellable means the job is not pending.
	ErrNotCancellable = errors.New("queue: only pending jobs can be cancelled")
)

// Job is a claimed unit of work handed to a Handler.
type Job struct {
	ID            uuid.UUID
	Kind          string
	Queue         string
	Payload       json.RawMessage
	Priority      int16
	Attempt       int
	MaxAttempts   int
	Timeout       time.Duration
	CorrelationID string
	CreatedAt     time.Time
	RunAt         time.Time
}

// DecodePayload unmarshals the payload into v, rejecting unknown fields so
// that producer/consumer schema drift is detected rather than ignored.
func (j *Job) DecodePayload(v any) error {
	if err := strictUnmarshal(j.Payload, v); err != nil {
		return Permanent(fmt.Errorf("decode %s payload: %w", j.Kind, err))
	}
	return nil
}

// JobInfo is the full persisted state of a job (for inspection and tests).
type JobInfo struct {
	ID             uuid.UUID
	Kind           string
	Queue          string
	Payload        json.RawMessage
	Status         Status
	Priority       int16
	Attempts       int
	MaxAttempts    int
	Timeout        time.Duration
	RunAt          time.Time
	IdempotencyKey string
	CorrelationID  string
	LockedBy       string
	LockedUntil    *time.Time
	LastError      string
	StartedAt      *time.Time
	FinishedAt     *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// AttemptInfo is one row of job history.
type AttemptInfo struct {
	Attempt    int
	WorkerID   string
	StartedAt  time.Time
	FinishedAt *time.Time
	Outcome    string
	Error      string
}

// ValidKind reports whether kind is a valid job kind (e.g. "vpn.provision_peer").
func ValidKind(kind string) bool { return kindPattern.MatchString(kind) }

// ValidQueue reports whether name is a valid queue name.
func ValidQueue(name string) bool { return queuePattern.MatchString(name) }

// permanentError marks an error that must not be retried.
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent wraps err so the job is moved to dead immediately instead of
// being retried (e.g. invalid payload, referenced entity deleted).
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// IsPermanent reports whether err was marked with Permanent.
func IsPermanent(err error) bool {
	var p *permanentError
	return errors.As(err, &p)
}

// retryAfterError requests a specific retry delay.
type retryAfterError struct {
	err   error
	delay time.Duration
}

func (e *retryAfterError) Error() string { return e.err.Error() }
func (e *retryAfterError) Unwrap() error { return e.err }

// RetryAfter wraps err so the next attempt is scheduled after delay instead of
// the computed backoff (e.g. a node reported it is in maintenance for 5m).
// The attempt still counts toward max_attempts.
func RetryAfter(err error, delay time.Duration) error {
	if err == nil {
		return nil
	}
	return &retryAfterError{err: err, delay: delay}
}

func retryAfterDelay(err error) (time.Duration, bool) {
	var r *retryAfterError
	if errors.As(err, &r) {
		return max(r.delay, 0), true
	}
	return 0, false
}

func truncateError(msg string) string {
	if len(msg) <= MaxErrorLength {
		return msg
	}
	// Cut on a rune boundary.
	cut := MaxErrorLength - len("…[truncated]")
	for cut > 0 && (msg[cut]&0xC0) == 0x80 {
		cut--
	}
	return msg[:cut] + "…[truncated]"
}
