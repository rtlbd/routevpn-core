// Package periodic runs maintenance tasks on a fixed interval in the worker.
//
// Every run takes a PostgreSQL session-level advisory lock derived from the
// task name, so with several workers each task still runs at most once at a
// time. Tasks must be idempotent; a run skipped because another worker holds
// the lock is normal.
//
// A run holds one pooled connection for its lock and needs at least one
// more for its work, and every task starts at once. So that the tasks can
// never take every connection of the pool for their locks and wait for
// each other (a pool of 20 deadlocked at 24 tasks), at most a quarter of
// the pool's connections run tasks at the same time (Concurrency); a task
// waits for a slot before its run, and the wait does not count against
// its Timeout. The other half of the pool stays free for the job runner
// and the readiness checks.
package periodic

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// Task is a named periodic job.
type Task struct {
	Name     string
	Interval time.Duration
	// Timeout limits one run. Zero means Interval: a run that needs longer
	// than the pause between runs (a node probe waits for a handshake and
	// then for traffic) sets it.
	Timeout time.Duration
	Run     func(ctx context.Context) error
}

var taskName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// Runner runs tasks until its context is cancelled.
type Runner struct {
	pool  *pgxpool.Pool
	tasks []Task
	log   *slog.Logger
	runs  *prometheus.CounterVec
	// lastSuccess and overdueAfter let an alert find a task whose last
	// successful run is overdue (RouteVPNPeriodicTaskOverdue).
	lastSuccess  *prometheus.GaugeVec
	overdueAfter *prometheus.GaugeVec
	// slots holds one token per run in progress (Concurrency).
	slots chan struct{}
}

// Concurrency is how many tasks may run at once on a pool of maxConns
// connections: a quarter of them, at least one. Each run holds about two
// (its lock and its work).
func Concurrency(maxConns int32) int {
	return max(1, int(maxConns)/4)
}

// New validates tasks and returns a Runner. reg may be nil.
func New(pool *pgxpool.Pool, tasks []Task, log *slog.Logger, reg prometheus.Registerer) (*Runner, error) {
	seen := map[string]bool{}
	for _, t := range tasks {
		if !taskName.MatchString(t.Name) || t.Interval < time.Second || t.Timeout < 0 || t.Run == nil {
			return nil, fmt.Errorf("periodic: invalid task %q", t.Name)
		}
		if seen[t.Name] {
			return nil, fmt.Errorf("periodic: duplicate task %q", t.Name)
		}
		seen[t.Name] = true
	}
	r := &Runner{pool: pool, tasks: tasks, log: log, slots: make(chan struct{}, Concurrency(pool.Config().MaxConns))}
	r.runs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "periodic", Name: "runs_total",
		Help: "Periodic task runs by task and result (succeeded, failed, skipped).",
	}, []string{"task", "result"})
	r.lastSuccess = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "routevpn", Subsystem: "periodic", Name: "last_success_timestamp_seconds",
		Help: "Unix time of the task's last successful run in this process; the process start until the first one. " +
			"With several workers the newest (max) counts: a run another worker made is skipped here.",
	}, []string{"task"})
	r.overdueAfter = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "routevpn", Subsystem: "periodic", Name: "overdue_after_seconds",
		Help: "Seconds after its last successful run at which the task counts as overdue: two runs at their longest " +
			"(interval plus timeout each, OverdueAfter).",
	}, []string{"task"})
	now := float64(time.Now().Unix())
	for _, t := range tasks {
		r.lastSuccess.WithLabelValues(t.Name).Set(now)
		r.overdueAfter.WithLabelValues(t.Name).Set(OverdueAfter(t).Seconds())
		for _, res := range []string{"succeeded", "failed", "skipped"} {
			r.runs.WithLabelValues(t.Name, res)
		}
	}
	if reg != nil {
		reg.MustRegister(r.runs, r.lastSuccess, r.overdueAfter)
	}
	return r, nil
}

// OverdueAfter is how long after its last successful run a task counts as
// overdue: two runs at their longest, each the pause (Interval) plus the
// run's limit (Timeout, or Interval when zero). One failed or skipped run
// is normal; missing two in a row is not.
func OverdueAfter(t Task) time.Duration {
	limit := t.Interval
	if t.Timeout > 0 {
		limit = t.Timeout
	}
	return 2 * (t.Interval + limit)
}

// LockKey derives the advisory lock key for a task name.
func LockKey(name string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("routevpn.periodic." + name))
	return int64(h.Sum64()) //nolint:gosec // reinterpreting the hash bits as a signed key is intended
}

// Run blocks until ctx is cancelled and all in-progress runs have returned.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, t := range r.tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.loop(ctx, t)
		}()
	}
	wg.Wait()
}

func (r *Runner) loop(ctx context.Context, t Task) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		// Wait for a slot (see the package comment); the run's own
		// timeout starts after it.
		select {
		case <-ctx.Done():
			return
		case r.slots <- struct{}{}:
		}
		r.RunOnce(ctx, t)
		<-r.slots
		timer.Reset(t.Interval)
	}
}

// RunOnce executes one run of t if its lock is free. Exported for tests and
// for operators triggering a task manually.
func (r *Runner) RunOnce(ctx context.Context, t Task) {
	limit := t.Interval
	if t.Timeout > 0 {
		limit = t.Timeout
	}
	runCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ran, err := r.tryRun(runCtx, t)
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return
		}
		r.runs.WithLabelValues(t.Name, "failed").Inc()
		r.log.Error("periodic task failed", slog.String("task", t.Name), slog.String("error", err.Error()))
	case !ran:
		r.runs.WithLabelValues(t.Name, "skipped").Inc()
	default:
		r.runs.WithLabelValues(t.Name, "succeeded").Inc()
		r.lastSuccess.WithLabelValues(t.Name).SetToCurrentTime()
	}
}

func (r *Runner) tryRun(ctx context.Context, t Task) (bool, error) {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return false, fmt.Errorf("acquire connection: %w", err)
	}
	defer conn.Release()
	key := LockKey(t.Name)
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&locked); err != nil {
		return false, fmt.Errorf("try advisory lock: %w", err)
	}
	if !locked {
		return false, nil
	}
	defer func() {
		// Unlock with a fresh context: the run context may have expired.
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var ok bool
		if err := conn.QueryRow(uctx, "SELECT pg_advisory_unlock($1)", key).Scan(&ok); err != nil || !ok {
			// Destroy the connection so the session lock cannot leak.
			_ = conn.Conn().Close(uctx)
			r.log.Warn("periodic task lock release failed; connection closed", slog.String("task", t.Name))
		}
	}()
	if err := t.Run(ctx); err != nil {
		return true, err
	}
	return true, nil
}
