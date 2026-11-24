package queue

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
	"github.com/routetechnologies/routevpn-core/internal/platform/reqctx"
)

func testRunnerConfig(worker string) RunnerConfig {
	return RunnerConfig{
		WorkerID:        worker,
		Queues:          []string{DefaultQueue},
		Concurrency:     4,
		PollInterval:    50 * time.Millisecond,
		LeaseGrace:      time.Second,
		ShutdownTimeout: 5 * time.Second,
		ReaperInterval:  200 * time.Millisecond,
		JobRetention:    24 * time.Hour,
		Backoff:         Backoff{Base: 20 * time.Millisecond, Max: 100 * time.Millisecond},
	}
}

type runningRunner struct {
	runner  *Runner
	metrics *Metrics
	cancel  context.CancelFunc
	done    chan error
}

func startRunner(t *testing.T, s *Store, reg *Registry, cfg RunnerConfig) *runningRunner {
	t.Helper()
	m := NewMetrics(prometheus.NewRegistry())
	r, err := NewRunner(cfg, s, reg, m, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rr := &runningRunner{runner: r, metrics: m, cancel: cancel, done: make(chan error, 1)}
	go func() { rr.done <- r.Run(ctx) }()
	t.Cleanup(func() { _ = rr.stop(t) })
	return rr
}

func (rr *runningRunner) stop(t *testing.T) error {
	t.Helper()
	rr.cancel()
	select {
	case err, ok := <-rr.done:
		if ok {
			close(rr.done)
			return err
		}
		return nil
	case <-time.After(30 * time.Second):
		t.Fatal("runner did not stop")
		return nil
	}
}

func waitForStatus(t *testing.T, s *Store, id uuid.UUID, want Status, timeout time.Duration) *JobInfo {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		j, err := s.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == want {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s status = %s (last_error=%q), want %s", id, j.Status, j.LastError, want)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRunnerProcessesSuccessRetryDeadPanicAndTimeout(t *testing.T) {
	s, _ := newStore(t)
	reg := NewRegistry()

	var gotCorrelation atomic.Value
	must(t, reg.Register("test.ok", HandlerFunc(func(ctx context.Context, j *Job) error {
		gotCorrelation.Store(reqctx.CorrelationID(ctx))
		return nil
	})))
	var flakyCalls atomic.Int32
	must(t, reg.Register("test.flaky", HandlerFunc(func(context.Context, *Job) error {
		if flakyCalls.Add(1) < 3 {
			return errors.New("transient")
		}
		return nil
	})))
	must(t, reg.Register("test.broken", HandlerFunc(func(context.Context, *Job) error { return errors.New("always fails") })))
	must(t, reg.Register("test.permanent", HandlerFunc(func(context.Context, *Job) error { return Permanent(errors.New("bad payload")) })))
	must(t, reg.Register("test.panic", HandlerFunc(func(context.Context, *Job) error { panic("handler bug") })))
	must(t, reg.Register("test.slow", HandlerFunc(func(ctx context.Context, _ *Job) error {
		<-ctx.Done() // respects the job timeout
		return ctx.Err()
	})))

	ok := mustEnqueue(t, s, EnqueueParams{Kind: "test.ok", CorrelationID: "flow-42"})
	flaky := mustEnqueue(t, s, EnqueueParams{Kind: "test.flaky", MaxAttempts: 5})
	broken := mustEnqueue(t, s, EnqueueParams{Kind: "test.broken", MaxAttempts: 3})
	permanent := mustEnqueue(t, s, EnqueueParams{Kind: "test.permanent", MaxAttempts: 5})
	panicky := mustEnqueue(t, s, EnqueueParams{Kind: "test.panic", MaxAttempts: 1})
	slow := mustEnqueue(t, s, EnqueueParams{Kind: "test.slow", MaxAttempts: 1, Timeout: time.Second})

	rr := startRunner(t, s, reg, testRunnerConfig("w1"))

	waitForStatus(t, s, ok, StatusSucceeded, 10*time.Second)
	if gotCorrelation.Load() != "flow-42" {
		t.Errorf("correlation ID not propagated to handler: %v", gotCorrelation.Load())
	}
	if j := waitForStatus(t, s, flaky, StatusSucceeded, 10*time.Second); j.Attempts != 3 {
		t.Errorf("flaky attempts = %d, want 3", j.Attempts)
	}
	if j := waitForStatus(t, s, broken, StatusDead, 10*time.Second); j.Attempts != 3 || j.LastError != "always fails" {
		t.Errorf("broken job = attempts %d err %q", j.Attempts, j.LastError)
	}
	if j := waitForStatus(t, s, permanent, StatusDead, 10*time.Second); j.Attempts != 1 {
		t.Errorf("permanent error must not retry: attempts %d", j.Attempts)
	}
	if j := waitForStatus(t, s, panicky, StatusDead, 10*time.Second); j.LastError == "" {
		t.Error("panic must be recorded as the job error")
	}
	waitForStatus(t, s, slow, StatusDead, 10*time.Second)
	att, err := s.Attempts(context.Background(), slow)
	if err != nil || len(att) != 1 || att[0].Outcome != OutcomeTimedOut {
		t.Fatalf("slow job history = %+v %v", att, err)
	}

	if err := rr.runner.Healthy(context.Background()); err != nil {
		t.Errorf("runner should be healthy: %v", err)
	}
	if v := testutil.ToFloat64(rr.metrics.processed.WithLabelValues("test.flaky", "retry")); v != 2 {
		t.Errorf("flaky retry metric = %v", v)
	}
	if v := testutil.ToFloat64(rr.metrics.processed.WithLabelValues("test.broken", "dead")); v != 1 {
		t.Errorf("broken dead metric = %v", v)
	}
	if err := rr.stop(t); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestRunnerRecoversJobsFromCrashedWorker(t *testing.T) {
	s, _ := newStore(t)
	id := mustEnqueue(t, s, EnqueueParams{Kind: "test.recover", Timeout: time.Second})

	// A worker claims the job and then "crashes" (never reports back).
	if jobs, err := s.Claim(context.Background(), ClaimParams{WorkerID: "crashed", Queues: []string{DefaultQueue}, Kinds: []string{"test.recover"}, Limit: 1}); err != nil || len(jobs) != 1 {
		t.Fatalf("claim: %d %v", len(jobs), err)
	}

	reg := NewRegistry()
	must(t, reg.Register("test.recover", HandlerFunc(func(context.Context, *Job) error { return nil })))
	startRunner(t, s, reg, testRunnerConfig("replacement"))

	j := waitForStatus(t, s, id, StatusSucceeded, 15*time.Second)
	if j.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2 (crashed + recovered)", j.Attempts)
	}
	att, _ := s.Attempts(context.Background(), id)
	if len(att) != 2 || att[0].WorkerID != "crashed" || att[0].Outcome != OutcomeLeaseExpired ||
		att[1].WorkerID != "replacement" || att[1].Outcome != OutcomeSucceeded {
		t.Fatalf("history = %+v", att)
	}
}

func TestRunnerGracefulShutdownLetsInFlightJobsFinish(t *testing.T) {
	s, _ := newStore(t)
	started := make(chan struct{})
	reg := NewRegistry()
	must(t, reg.Register("test.long", HandlerFunc(func(ctx context.Context, _ *Job) error {
		close(started)
		select {
		case <-time.After(500 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})))
	id := mustEnqueue(t, s, EnqueueParams{Kind: "test.long"})
	rr := startRunner(t, s, reg, testRunnerConfig("w1"))
	<-started
	if err := rr.stop(t); err != nil {
		t.Fatalf("graceful stop returned %v", err)
	}
	if j := waitForStatus(t, s, id, StatusSucceeded, time.Second); j.Attempts != 1 {
		t.Fatalf("attempts = %d", j.Attempts)
	}
}

func TestRunnerForcedShutdownInterruptsAndRequeues(t *testing.T) {
	s, _ := newStore(t)
	started := make(chan struct{})
	reg := NewRegistry()
	must(t, reg.Register("test.stuck", HandlerFunc(func(ctx context.Context, _ *Job) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})))
	id := mustEnqueue(t, s, EnqueueParams{Kind: "test.stuck", Timeout: time.Hour})
	cfg := testRunnerConfig("w1")
	cfg.ShutdownTimeout = 200 * time.Millisecond
	rr := startRunner(t, s, reg, cfg)
	<-started
	if err := rr.stop(t); err != nil {
		t.Fatalf("stop: %v", err)
	}
	j := waitForStatus(t, s, id, StatusPending, time.Second)
	if j.LockedBy != "" || time.Until(j.RunAt) > time.Second {
		t.Fatalf("interrupted job must be immediately re-runnable: %+v", j)
	}
	att, _ := s.Attempts(context.Background(), id)
	if len(att) != 1 || att[0].Outcome != OutcomeInterrupted {
		t.Fatalf("history = %+v", att)
	}
}

func TestRunnerRespectsConcurrencyLimit(t *testing.T) {
	s, _ := newStore(t)
	var current, peak atomic.Int32
	reg := NewRegistry()
	must(t, reg.Register("test.concurrent", HandlerFunc(func(context.Context, *Job) error {
		n := current.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		current.Add(-1)
		return nil
	})))
	var ids []uuid.UUID
	for i := 0; i < 20; i++ {
		ids = append(ids, mustEnqueue(t, s, EnqueueParams{Kind: "test.concurrent"}))
	}
	cfg := testRunnerConfig("w1")
	cfg.Concurrency = 3
	startRunner(t, s, reg, cfg)
	for _, id := range ids {
		waitForStatus(t, s, id, StatusSucceeded, 15*time.Second)
	}
	if p := peak.Load(); p > 3 || p < 2 {
		t.Fatalf("peak concurrency = %d, want ≤3 (and >1 to prove parallelism)", p)
	}
}

func TestNewRunnerValidatesConfig(t *testing.T) {
	good := testRunnerConfig("w")
	cases := map[string]func(*RunnerConfig){
		"no worker id":  func(c *RunnerConfig) { c.WorkerID = "" },
		"concurrency 0": func(c *RunnerConfig) { c.Concurrency = 0 },
		"no poll":       func(c *RunnerConfig) { c.PollInterval = 0 },
		"no queues":     func(c *RunnerConfig) { c.Queues = nil },
		"bad queue":     func(c *RunnerConfig) { c.Queues = []string{"Bad"} },
	}
	for name, mutate := range cases {
		cfg := good
		mutate(&cfg)
		if _, err := NewRunner(cfg, nil, NewRegistry(), nil, logger.Discard()); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
