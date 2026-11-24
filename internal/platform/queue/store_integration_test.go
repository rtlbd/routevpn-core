package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/routetechnologies/routevpn-core/internal/platform/database/dbtest"
	"github.com/routetechnologies/routevpn-core/internal/platform/reqctx"
)

func newStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	return NewStore(pool), pool
}

func mustEnqueue(t *testing.T, s *Store, p EnqueueParams) uuid.UUID {
	t.Helper()
	res, err := s.Enqueue(context.Background(), p)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return res.ID
}

func claimOne(t *testing.T, s *Store, worker string, kinds ...string) *Job {
	t.Helper()
	jobs, err := s.Claim(context.Background(), ClaimParams{
		WorkerID: worker, Queues: []string{DefaultQueue}, Kinds: kinds, Limit: 1, LeaseGrace: time.Second,
	})
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("claimed %d jobs, want 1", len(jobs))
	}
	return jobs[0]
}

func getJob(t *testing.T, s *Store, id uuid.UUID) *JobInfo {
	t.Helper()
	j, err := s.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	return j
}

func TestEnqueueDefaultsAndCorrelation(t *testing.T) {
	s, _ := newStore(t)
	ctx := reqctx.WithCorrelationID(context.Background(), "corr-abc")
	res, err := s.Enqueue(ctx, EnqueueParams{Kind: "test.job", Payload: map[string]string{"a": "b"}})
	if err != nil {
		t.Fatal(err)
	}
	j := getJob(t, s, res.ID)
	if j.Status != StatusPending || j.Queue != DefaultQueue || j.Attempts != 0 || j.MaxAttempts != DefaultMaxAttempts ||
		j.Timeout != DefaultTimeout || j.CorrelationID != "corr-abc" || string(j.Payload) != `{"a": "b"}` {
		t.Fatalf("job = %+v payload=%s", j, j.Payload)
	}
	if _, err := s.Get(context.Background(), uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing job: %v", err)
	}
}

func TestIdempotentEnqueue(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	p := EnqueueParams{Kind: "vpn.provision_peer", IdempotencyKey: "device-1:v1", Payload: map[string]any{"device": "1", "n": 2}}
	first, err := s.Enqueue(ctx, p)
	if err != nil || first.Duplicate {
		t.Fatalf("first: %+v %v", first, err)
	}
	// Same key, equivalent payload (different key order) → same job.
	p.Payload = map[string]any{"n": 2, "device": "1"}
	second, err := s.Enqueue(ctx, p)
	if err != nil || !second.Duplicate || second.ID != first.ID {
		t.Fatalf("second: %+v %v", second, err)
	}
	// Same key, different payload → conflict.
	p.Payload = map[string]any{"device": "2"}
	if _, err := s.Enqueue(ctx, p); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("want ErrIdempotencyConflict, got %v", err)
	}
	// Same key, different kind → independent job.
	p.Kind = "vpn.revoke_peer"
	third, err := s.Enqueue(ctx, p)
	if err != nil || third.Duplicate || third.ID == first.ID {
		t.Fatalf("third: %+v %v", third, err)
	}
}

func TestConcurrentIdempotentEnqueueCreatesOneJob(t *testing.T) {
	s, pool := newStore(t)
	var wg sync.WaitGroup
	ids := make(chan uuid.UUID, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := s.Enqueue(context.Background(), EnqueueParams{Kind: "test.job", IdempotencyKey: "same"})
			if err != nil {
				t.Errorf("enqueue: %v", err)
				return
			}
			ids <- res.ID
		}()
	}
	wg.Wait()
	close(ids)
	var first uuid.UUID
	for id := range ids {
		if first == uuid.Nil {
			first = id
		} else if id != first {
			t.Fatalf("concurrent enqueue returned different IDs")
		}
	}
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs").Scan(&n); err != nil || n != 1 {
		t.Fatalf("jobs=%d err=%v", n, err)
	}
}

func TestTransactionalEnqueue(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Enqueue(ctx, tx, EnqueueParams{Kind: "test.job"})
	if err != nil {
		t.Fatal(err)
	}
	// Not visible to workers before commit.
	if jobs, err := s.Claim(ctx, ClaimParams{WorkerID: "w", Queues: []string{DefaultQueue}, Kinds: []string{"test.job"}, Limit: 10}); err != nil || len(jobs) != 0 {
		t.Fatalf("uncommitted job was claimable: %d %v", len(jobs), err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, res.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled-back job exists: %v", err)
	}

	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		res, err = Enqueue(ctx, tx, EnqueueParams{Kind: "test.job"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if getJob(t, s, res.ID).Status != StatusPending {
		t.Fatal("committed job must be pending")
	}
}

func TestClaimSelectionAndOrdering(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	low := mustEnqueue(t, s, EnqueueParams{Kind: "test.job", Priority: -5})
	high := mustEnqueue(t, s, EnqueueParams{Kind: "test.job", Priority: 50})
	mid := mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	mustEnqueue(t, s, EnqueueParams{Kind: "test.job", RunAt: time.Now().Add(time.Hour)}) // not ready
	mustEnqueue(t, s, EnqueueParams{Kind: "other.job"})                                  // kind not handled
	mustEnqueue(t, s, EnqueueParams{Kind: "test.job", Queue: "provisioning"})            // other queue

	jobs, err := s.Claim(ctx, ClaimParams{WorkerID: "w1", Queues: []string{DefaultQueue}, Kinds: []string{"test.job"}, Limit: 10, LeaseGrace: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("claimed %d, want 3", len(jobs))
	}
	if jobs[0].ID != high || jobs[1].ID != mid || jobs[2].ID != low {
		t.Fatalf("wrong priority order")
	}
	for _, j := range jobs {
		info := getJob(t, s, j.ID)
		if info.Status != StatusRunning || info.LockedBy != "w1" || info.Attempts != 1 || j.Attempt != 1 || info.LockedUntil == nil {
			t.Fatalf("claimed job state = %+v", info)
		}
		if lease := time.Until(*info.LockedUntil); lease < 4*time.Minute || lease > 6*time.Minute+5*time.Second {
			t.Fatalf("lease = %s, want ≈ timeout(5m)+grace(1s)", lease)
		}
		att, err := s.Attempts(ctx, j.ID)
		if err != nil || len(att) != 1 || att[0].Outcome != "running" || att[0].WorkerID != "w1" {
			t.Fatalf("attempt history = %+v %v", att, err)
		}
	}
	// Empty inputs claim nothing.
	if jobs, _ := s.Claim(ctx, ClaimParams{WorkerID: "w", Queues: []string{DefaultQueue}, Limit: 5}); len(jobs) != 0 {
		t.Fatal("no kinds must claim nothing")
	}
}

func TestConcurrentClaimsNeverDoubleAssign(t *testing.T) {
	s, _ := newStore(t)
	const total = 200
	for i := 0; i < total; i++ {
		mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	}
	var mu sync.Mutex
	seen := map[uuid.UUID]string{}
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(worker string) {
			defer wg.Done()
			for {
				jobs, err := s.Claim(context.Background(), ClaimParams{WorkerID: worker, Queues: []string{DefaultQueue}, Kinds: []string{"test.job"}, Limit: 7, LeaseGrace: time.Second})
				if err != nil {
					t.Errorf("claim: %v", err)
					return
				}
				if len(jobs) == 0 {
					return
				}
				mu.Lock()
				for _, j := range jobs {
					if prev, dup := seen[j.ID]; dup {
						t.Errorf("job %s claimed by %s and %s", j.ID, prev, worker)
					}
					seen[j.ID] = worker
				}
				mu.Unlock()
			}
		}(fmt.Sprintf("w%d", w))
	}
	wg.Wait()
	if len(seen) != total {
		t.Fatalf("claimed %d distinct jobs, want %d", len(seen), total)
	}
}

func TestCompleteAndFailTransitions(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	// Success.
	id := mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	j := claimOne(t, s, "w1", "test.job")
	if err := s.Complete(ctx, j, "w1"); err != nil {
		t.Fatal(err)
	}
	info := getJob(t, s, id)
	if info.Status != StatusSucceeded || info.FinishedAt == nil || info.LockedBy != "" {
		t.Fatalf("succeeded job = %+v", info)
	}
	if err := s.Complete(ctx, j, "w1"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("double complete must fail with ErrLeaseLost, got %v", err)
	}

	// Retryable failure then dead after max attempts.
	id = mustEnqueue(t, s, EnqueueParams{Kind: "test.job", MaxAttempts: 2})
	j = claimOne(t, s, "w1", "test.job")
	if err := s.fail(ctx, j, "w1", OutcomeFailed, "node down", decision{delay: 0}); err != nil {
		t.Fatal(err)
	}
	info = getJob(t, s, id)
	if info.Status != StatusPending || info.LastError != "node down" || info.FinishedAt != nil || info.Attempts != 1 {
		t.Fatalf("retrying job = %+v", info)
	}
	j = claimOne(t, s, "w2", "test.job")
	if j.Attempt != 2 {
		t.Fatalf("attempt = %d", j.Attempt)
	}
	d := decide(j.Attempt, j.MaxAttempts, errors.New("still down"), Backoff{Base: time.Second})
	if err := s.fail(ctx, j, "w2", OutcomeFailed, "still down", d); err != nil {
		t.Fatal(err)
	}
	info = getJob(t, s, id)
	if info.Status != StatusDead || info.FinishedAt == nil {
		t.Fatalf("exhausted job = %+v", info)
	}
	att, _ := s.Attempts(ctx, id)
	if len(att) != 2 || att[0].Outcome != OutcomeFailed || att[1].Outcome != OutcomeFailed || att[1].WorkerID != "w2" || att[0].FinishedAt == nil {
		t.Fatalf("history = %+v", att)
	}

	// Backoff delay is applied to run_at.
	id = mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	j = claimOne(t, s, "w1", "test.job")
	if err := s.fail(ctx, j, "w1", OutcomeFailed, "x", decision{delay: 10 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if until := time.Until(getJob(t, s, id).RunAt); until < 9*time.Minute {
		t.Fatalf("retry scheduled in %s, want ≈10m", until)
	}
}

func TestLeaseExpiryRecoveryAndFencing(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := mustEnqueue(t, s, EnqueueParams{Kind: "test.job", Timeout: time.Second, MaxAttempts: 3})

	// Worker A claims with no grace: lease = 1s. A then "hangs".
	jobs, err := s.Claim(ctx, ClaimParams{WorkerID: "A", Queues: []string{DefaultQueue}, Kinds: []string{"test.job"}, Limit: 1})
	if err != nil || len(jobs) != 1 {
		t.Fatal(err)
	}
	stale := jobs[0]

	// Before expiry the reaper does nothing.
	if rq, dead, err := s.ReapExpired(ctx); err != nil || rq != 0 || dead != 0 {
		t.Fatalf("premature reap: %d %d %v", rq, dead, err)
	}
	time.Sleep(1200 * time.Millisecond)
	rq, dead, err := s.ReapExpired(ctx)
	if err != nil || rq != 1 || dead != 0 {
		t.Fatalf("reap: requeued=%d dead=%d err=%v", rq, dead, err)
	}
	if info := getJob(t, s, id); info.Status != StatusPending || info.LockedBy != "" {
		t.Fatalf("reaped job = %+v", info)
	}

	// Worker B picks it up as attempt 2.
	fresh := claimOne(t, s, "B", "test.job")
	if fresh.Attempt != 2 {
		t.Fatalf("attempt = %d", fresh.Attempt)
	}
	// Worker A wakes up and tries to report: fenced out.
	if err := s.Complete(ctx, stale, "A"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale complete: %v", err)
	}
	if err := s.fail(ctx, stale, "A", OutcomeFailed, "x", decision{}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale fail: %v", err)
	}
	if err := s.Complete(ctx, fresh, "B"); err != nil {
		t.Fatalf("fresh complete: %v", err)
	}
	att, _ := s.Attempts(ctx, id)
	if len(att) != 2 || att[0].Outcome != OutcomeLeaseExpired || att[1].Outcome != OutcomeSucceeded {
		t.Fatalf("history = %+v", att)
	}

	// A lease expiring on the final attempt dead-letters the job.
	id = mustEnqueue(t, s, EnqueueParams{Kind: "test.job", Timeout: time.Second, MaxAttempts: 1})
	if _, err := s.Claim(ctx, ClaimParams{WorkerID: "A", Queues: []string{DefaultQueue}, Kinds: []string{"test.job"}, Limit: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE jobs SET locked_until = now() - interval '1 second' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	if _, dead, err := s.ReapExpired(ctx); err != nil || dead != 1 {
		t.Fatalf("dead=%d err=%v", dead, err)
	}
	if info := getJob(t, s, id); info.Status != StatusDead || info.FinishedAt == nil {
		t.Fatalf("job = %+v", info)
	}
}

func TestCancelAndPrune(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()

	pending := mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	if err := s.Cancel(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if info := getJob(t, s, pending); info.Status != StatusCancelled || info.FinishedAt == nil {
		t.Fatalf("cancelled job = %+v", info)
	}
	running := mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	claimOne(t, s, "w", "test.job")
	if err := s.Cancel(ctx, running); !errors.Is(err, ErrNotCancellable) {
		t.Fatalf("cancel running: %v", err)
	}
	if err := s.Cancel(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel missing: %v", err)
	}

	// Prune removes old succeeded/cancelled jobs (with history) but keeps
	// recent ones, dead ones and running ones.
	done := mustEnqueue(t, s, EnqueueParams{Kind: "test.done"})
	j := claimOne(t, s, "w", "test.done")
	if err := s.Complete(ctx, j, "w"); err != nil {
		t.Fatal(err)
	}
	dead := mustEnqueue(t, s, EnqueueParams{Kind: "test.dead", MaxAttempts: 1})
	j = claimOne(t, s, "w", "test.dead")
	if err := s.fail(ctx, j, "w", OutcomeFailed, "x", decision{dead: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE jobs SET finished_at = now() - interval '40 days' WHERE id = ANY($1)", []uuid.UUID{pending, done, dead}); err != nil {
		t.Fatal(err)
	}
	n, err := s.Prune(ctx, 30*24*time.Hour, 100)
	if err != nil || n != 2 {
		t.Fatalf("pruned=%d err=%v", n, err)
	}
	for _, id := range []uuid.UUID{pending, done} {
		if _, err := s.Get(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("job %s should be pruned", id)
		}
	}
	if getJob(t, s, dead).Status != StatusDead || getJob(t, s, running).Status != StatusRunning {
		t.Fatal("dead and running jobs must survive pruning")
	}
	var orphans int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM job_attempts WHERE job_id = $1", done).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("history of pruned job not removed: %d %v", orphans, err)
	}
}

func TestStats(t *testing.T) {
	s, _ := newStore(t)
	mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	mustEnqueue(t, s, EnqueueParams{Kind: "test.job"})
	mustEnqueue(t, s, EnqueueParams{Kind: "test.job", Queue: "provisioning"})
	claimOne(t, s, "w", "test.job")
	stats, err := s.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, st := range stats {
		got[st.Queue+"/"+string(st.Status)] = st.Count
	}
	if got["default/pending"] != 1 || got["default/running"] != 1 || got["provisioning/pending"] != 1 {
		t.Fatalf("stats = %v", got)
	}
}

func TestDatabaseConstraintsRejectInvalidState(t *testing.T) {
	_, pool := newStore(t)
	ctx := context.Background()
	bad := []string{
		`INSERT INTO jobs (kind) VALUES ('Bad Kind')`,
		`INSERT INTO jobs (kind, status) VALUES ('x.y', 'exploded')`,
		`INSERT INTO jobs (kind, status) VALUES ('x.y', 'running')`,            // running without lease
		`INSERT INTO jobs (kind, status) VALUES ('x.y', 'succeeded')`,          // terminal without finished_at
		`INSERT INTO jobs (kind, payload) VALUES ('x.y', '[1,2]')`,             // non-object payload
		`INSERT INTO jobs (kind, attempts, max_attempts) VALUES ('x.y', 5, 3)`, // attempts > max
		`INSERT INTO jobs (kind, locked_by) VALUES ('x.y', 'w')`,               // lease on pending job
		`INSERT INTO jobs (kind, timeout_seconds) VALUES ('x.y', 0)`,
	}
	for _, q := range bad {
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Errorf("constraint did not reject: %s", q)
		}
	}
}
