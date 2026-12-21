package periodic

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

func TestNewValidates(t *testing.T) {
	ok := func(context.Context) error { return nil }
	for _, tasks := range [][]Task{
		{{Name: "Bad", Interval: time.Minute, Run: ok}},
		{{Name: "x", Interval: time.Millisecond, Run: ok}},
		{{Name: "x", Interval: time.Minute}},
		{{Name: "x", Interval: time.Minute, Timeout: -time.Second, Run: ok}},
		{{Name: "x", Interval: time.Minute, Run: ok}, {Name: "x", Interval: time.Minute, Run: ok}},
	} {
		if _, err := New(nil, tasks, logger.Discard(), nil); err == nil {
			t.Errorf("%+v should be rejected", tasks)
		}
	}
	a1, a2 := LockKey("a"), LockKey("a")
	if a1 == LockKey("b") || a1 != a2 {
		t.Fatal("lock keys must be deterministic and distinct")
	}
}

func TestRunOnceIsMutuallyExclusiveAcrossRunners(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	var concurrent, peak, runs atomic.Int32
	release := make(chan struct{})
	task := Task{Name: "exclusive", Interval: 10 * time.Second, Run: func(ctx context.Context) error {
		n := concurrent.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		runs.Add(1)
		<-release
		concurrent.Add(-1)
		return nil
	}}
	regA, regB := prometheus.NewRegistry(), prometheus.NewRegistry()
	a, err := New(pool, []Task{task}, logger.Discard(), regA)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := New(pool, []Task{task}, logger.Discard(), regB)

	done := make(chan struct{})
	go func() { a.RunOnce(context.Background(), task); close(done) }()
	for runs.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	// While A holds the lock, B must skip.
	b.RunOnce(context.Background(), task)
	if v := testutil.ToFloat64(b.runs.WithLabelValues("exclusive", "skipped")); v != 1 {
		t.Fatalf("second runner must skip while the lock is held, skipped=%v", v)
	}
	close(release)
	<-done
	if peak.Load() != 1 || runs.Load() != 1 {
		t.Fatalf("peak=%d runs=%d", peak.Load(), runs.Load())
	}
	// Lock released: B can run now.
	b.RunOnce(context.Background(), task)
	if v := testutil.ToFloat64(b.runs.WithLabelValues("exclusive", "succeeded")); v != 1 || runs.Load() != 2 {
		t.Fatalf("after release: succeeded=%v runs=%d", v, runs.Load())
	}
}

func TestFailuresAreCountedAndLoopStops(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	var calls atomic.Int32
	task := Task{Name: "flaky", Interval: time.Second, Run: func(context.Context) error {
		calls.Add(1)
		return errors.New("boom")
	}}
	reg := prometheus.NewRegistry()
	r, _ := New(pool, []Task{task}, logger.Discard(), reg)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { r.Run(ctx); close(stopped) }()
	// Wait for the recorded outcome, not just the call: a run that fails after
	// cancellation is deliberately not counted.
	deadline := time.Now().Add(5 * time.Second)
	for testutil.ToFloat64(r.runs.WithLabelValues("flaky", "failed")) < 2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not stop")
	}
	if calls.Load() < 2 {
		t.Fatalf("task must run at start and again after its interval, calls=%d", calls.Load())
	}
	if v := testutil.ToFloat64(r.runs.WithLabelValues("flaky", "failed")); v < 2 {
		t.Fatalf("failed runs = %v", v)
	}
}

func TestRunIsLimitedByItsTimeout(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	// The run needs longer than the interval.
	run := func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
			return nil
		}
	}
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		result  string
	}{
		{"interval_only", 0, "failed"},
		{"own_timeout", 5 * time.Second, "succeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := Task{Name: "slow_" + tc.name, Interval: time.Second, Timeout: tc.timeout, Run: run}
			r, err := New(pool, []Task{task}, logger.Discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			r.RunOnce(context.Background(), task)
			if v := testutil.ToFloat64(r.runs.WithLabelValues(task.Name, tc.result)); v != 1 {
				t.Fatalf("%s runs = %v", tc.result, v)
			}
		})
	}
}

// TestLastSuccessGauges: every task starts with its overdue limit and the
// process start as its last success (so a task that never succeeds becomes
// overdue) and zeroed run counters; a successful run moves the timestamp,
// a failed one does not.
func TestLastSuccessGauges(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	fail := false
	task := Task{Name: "gauged", Interval: 90 * time.Second, Run: func(context.Context) error {
		if fail {
			return errors.New("boom")
		}
		return nil
	}}
	r, err := New(pool, []Task{task}, logger.Discard(), prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if v := testutil.ToFloat64(r.overdueAfter.WithLabelValues("gauged")); v != 360 {
		t.Fatalf("overdue after %v", v)
	}
	if d := OverdueAfter(Task{Interval: time.Minute, Timeout: 5 * time.Minute}); d != 12*time.Minute {
		t.Fatalf("overdue after with a timeout: %v", d)
	}
	for _, res := range []string{"succeeded", "failed", "skipped"} {
		if v := testutil.ToFloat64(r.runs.WithLabelValues("gauged", res)); v != 0 {
			t.Fatalf("%s starts at %v", res, v)
		}
	}
	// Back-date the start so a run's timestamp is visibly newer.
	r.lastSuccess.WithLabelValues("gauged").Set(1000)
	fail = true
	r.RunOnce(context.Background(), task)
	if v := testutil.ToFloat64(r.lastSuccess.WithLabelValues("gauged")); v != 1000 {
		t.Fatalf("a failed run moved the last success to %v", v)
	}
	fail = false
	before := float64(time.Now().Unix())
	r.RunOnce(context.Background(), task)
	if v := testutil.ToFloat64(r.lastSuccess.WithLabelValues("gauged")); v < before {
		t.Fatalf("last success %v after a successful run (before %v)", v, before)
	}
}

// TestManyTasksDoNotExhaustThePool: more tasks than the pool has
// connections, each using a second connection for its work, all start at
// once. Without the run slots every task held a connection for its lock
// and waited for another, so none could run (the worker deadlocked at
// startup with 24 tasks on a pool of 20).
func TestManyTasksDoNotExhaustThePool(t *testing.T) {
	_, dsn := dbtest.NewMigratedPool(t)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if got := Concurrency(cfg.MaxConns); got != 1 {
		t.Fatalf("Concurrency(4) = %d, want 1", got)
	}
	const n = 8
	var done atomic.Int32
	tasks := make([]Task, n)
	for i := range tasks {
		tasks[i] = Task{Name: fmt.Sprintf("work_%d", i), Interval: time.Hour, Timeout: 5 * time.Second,
			Run: func(ctx context.Context) error {
				if _, err := pool.Exec(ctx, `SELECT pg_sleep(0.05)`); err != nil {
					return err
				}
				done.Add(1)
				return nil
			}}
	}
	r, err := New(pool, tasks, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { r.Run(ctx); close(stopped) }()
	deadline := time.Now().Add(4 * time.Second)
	for done.Load() < n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// The pool must still serve other callers while the tasks run.
	pingCtx, pingCancel := context.WithTimeout(context.Background(), time.Second)
	pingErr := pool.Ping(pingCtx)
	pingCancel()
	cancel()
	<-stopped
	if got := done.Load(); got != n {
		t.Fatalf("%d of %d tasks ran within 4 s", got, n)
	}
	if pingErr != nil {
		t.Fatalf("pool ping while tasks ran: %v", pingErr)
	}
	for _, task := range tasks {
		if v := testutil.ToFloat64(r.runs.WithLabelValues(task.Name, "failed")); v != 0 {
			t.Fatalf("%s failed %v times", task.Name, v)
		}
	}
}

func TestConcurrency(t *testing.T) {
	for _, tc := range []struct {
		max  int32
		want int
	}{{1, 1}, {4, 1}, {7, 1}, {8, 2}, {20, 5}, {100, 25}} {
		if got := Concurrency(tc.max); got != tc.want {
			t.Errorf("Concurrency(%d) = %d, want %d", tc.max, got, tc.want)
		}
	}
}
