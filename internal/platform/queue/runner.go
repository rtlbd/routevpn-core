package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/routetechnologies/routevpn-core/internal/platform/reqctx"
)

// Handler executes one job attempt. It must be idempotent and must honour
// ctx cancellation (the context carries the job timeout and is cancelled on
// forced shutdown). Return nil on success, Permanent(err) for failures that
// must not be retried, RetryAfter(err, d) to choose the retry delay, or any
// other error to retry with backoff.
type Handler interface {
	Handle(ctx context.Context, job *Job) error
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, job *Job) error

// Handle implements Handler.
func (f HandlerFunc) Handle(ctx context.Context, job *Job) error { return f(ctx, job) }

// Registry maps job kinds to handlers.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]Handler
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{handlers: map[string]Handler{}} }

// Register adds a handler for kind. Registering a kind twice is an error.
func (r *Registry) Register(kind string, h Handler) error {
	if !ValidKind(kind) {
		return fmt.Errorf("queue: invalid job kind %q", kind)
	}
	if h == nil {
		return fmt.Errorf("queue: nil handler for %q", kind)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.handlers[kind]; ok {
		return fmt.Errorf("queue: handler for %q already registered", kind)
	}
	r.handlers[kind] = h
	return nil
}

// Kinds returns the registered kinds, sorted.
func (r *Registry) Kinds() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.handlers))
	for k := range r.handlers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) get(kind string) (Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[kind]
	return h, ok
}

// RunnerConfig configures a Runner.
type RunnerConfig struct {
	WorkerID        string
	Queues          []string
	Concurrency     int
	PollInterval    time.Duration
	LeaseGrace      time.Duration
	ShutdownTimeout time.Duration
	ReaperInterval  time.Duration
	JobRetention    time.Duration
	Backoff         Backoff
}

// Runner polls for jobs and executes them with bounded concurrency.
type Runner struct {
	cfg      RunnerConfig
	store    *Store
	registry *Registry
	log      *slog.Logger
	metrics  *Metrics

	lastPoll atomic.Int64 // unix nanos of the last successful claim query
}

// NewRunner validates cfg and returns a Runner.
func NewRunner(cfg RunnerConfig, store *Store, registry *Registry, metrics *Metrics, log *slog.Logger) (*Runner, error) {
	switch {
	case cfg.WorkerID == "":
		return nil, errors.New("queue: WorkerID is required")
	case cfg.Concurrency < 1:
		return nil, errors.New("queue: Concurrency must be at least 1")
	case cfg.PollInterval <= 0, cfg.ReaperInterval <= 0, cfg.ShutdownTimeout <= 0:
		return nil, errors.New("queue: PollInterval, ReaperInterval and ShutdownTimeout must be positive")
	case len(cfg.Queues) == 0:
		return nil, errors.New("queue: at least one queue is required")
	}
	for _, q := range cfg.Queues {
		if !ValidQueue(q) {
			return nil, fmt.Errorf("queue: invalid queue name %q", q)
		}
	}
	return &Runner{cfg: cfg, store: store, registry: registry, metrics: metrics,
		log: log.With(slog.String("worker_id", cfg.WorkerID))}, nil
}

// Healthy reports an error if the runner has not polled successfully within
// a reasonable window (used for worker readiness).
func (r *Runner) Healthy(context.Context) error {
	last := r.lastPoll.Load()
	if last == 0 {
		return errors.New("runner has not polled yet")
	}
	window := max(3*r.cfg.PollInterval, 30*time.Second)
	if age := time.Since(time.Unix(0, last)); age > window {
		return fmt.Errorf("last successful poll was %s ago", age.Round(time.Second))
	}
	return nil
}

// Run processes jobs until ctx is cancelled, then stops claiming and waits up
// to ShutdownTimeout for in-flight jobs before cancelling their contexts.
func (r *Runner) Run(ctx context.Context) error {
	kinds := r.registry.Kinds()
	if len(kinds) == 0 {
		r.log.Warn("no job handlers registered; worker runs lease recovery and retention only")
	}
	r.log.Info("job runner started",
		slog.Any("queues", r.cfg.Queues), slog.Any("kinds", kinds), slog.Int("concurrency", r.cfg.Concurrency))

	// Job contexts survive ctx cancellation so that in-flight jobs can finish
	// during graceful shutdown; they are cancelled only on forced shutdown.
	jobCtx, cancelJobs := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelJobs()

	var maintenance sync.WaitGroup
	maintenance.Add(1)
	go func() {
		defer maintenance.Done()
		r.maintain(ctx)
	}()

	slots := make(chan struct{}, r.cfg.Concurrency)
	var inflight sync.WaitGroup
	r.pollLoop(ctx, jobCtx, kinds, slots, &inflight)

	r.log.Info("job runner stopping; waiting for in-flight jobs", slog.Duration("timeout", r.cfg.ShutdownTimeout))
	done := make(chan struct{})
	go func() { inflight.Wait(); close(done) }()

	var err error
	select {
	case <-done:
	case <-time.After(r.cfg.ShutdownTimeout):
		r.log.Warn("shutdown timeout reached; cancelling in-flight jobs")
		cancelJobs()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			err = errors.New("queue: in-flight jobs did not stop after cancellation; their leases will expire and be recovered")
		}
	}
	maintenance.Wait()
	r.log.Info("job runner stopped")
	return err
}

func (r *Runner) pollLoop(ctx, jobCtx context.Context, kinds []string, slots chan struct{}, inflight *sync.WaitGroup) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		free := cap(slots) - len(slots)
		claimed := 0
		if free > 0 {
			jobs, err := r.store.Claim(ctx, ClaimParams{
				WorkerID: r.cfg.WorkerID, Queues: r.cfg.Queues, Kinds: kinds,
				Limit: free, LeaseGrace: r.cfg.LeaseGrace,
			})
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				r.metrics.pollErrors.Inc()
				r.log.Error("claiming jobs failed", slog.String("error", err.Error()))
			} else {
				r.lastPoll.Store(time.Now().UnixNano())
				claimed = len(jobs)
				for _, j := range jobs {
					slots <- struct{}{}
					inflight.Add(1)
					go func() {
						defer func() { <-slots; inflight.Done() }()
						r.execute(jobCtx, j)
					}()
				}
			}
		} else {
			// All slots busy: this still counts as a healthy loop iteration.
			r.lastPoll.Store(time.Now().UnixNano())
		}

		// A full batch suggests more work is ready: poll again immediately.
		next := r.cfg.PollInterval
		if free > 0 && claimed == free {
			next = 0
		} else if free == 0 {
			next = min(r.cfg.PollInterval, 100*time.Millisecond)
		}
		timer.Reset(next)
	}
}

func (r *Runner) execute(parent context.Context, j *Job) {
	log := r.log.With(slog.String("job_id", j.ID.String()), slog.String("kind", j.Kind), slog.Int("attempt", j.Attempt))
	ctx := parent
	if j.CorrelationID != "" {
		ctx = reqctx.WithCorrelationID(ctx, j.CorrelationID)
	}
	ctx, cancel := context.WithTimeout(ctx, j.Timeout)
	defer cancel()

	r.metrics.inFlight.Inc()
	defer r.metrics.inFlight.Dec()
	start := time.Now()

	var err error
	if h, ok := r.registry.get(j.Kind); ok {
		err = safeHandle(ctx, h, j)
	} else {
		// Claim filters by registered kinds, so this indicates a bug.
		err = Permanent(fmt.Errorf("no handler registered for kind %q", j.Kind))
	}
	elapsed := time.Since(start)

	// Report the result with a fresh context: the job context may be expired
	// or cancelled, but the outcome must still be persisted.
	reportCtx, cancelReport := context.WithTimeout(context.WithoutCancel(parent), 15*time.Second)
	defer cancelReport()

	if err == nil {
		if rerr := r.store.Complete(reportCtx, j, r.cfg.WorkerID); rerr != nil {
			r.reportFailure(ctx, log, rerr)
			r.metrics.observe(j.Kind, "lease_lost", elapsed)
			return
		}
		r.metrics.observe(j.Kind, OutcomeSucceeded, elapsed)
		log.InfoContext(ctx, "job succeeded", slog.Duration("duration", elapsed))
		return
	}

	outcome := OutcomeFailed
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil:
		outcome = OutcomeTimedOut
	case parent.Err() != nil:
		outcome = OutcomeInterrupted
	}
	d := decide(j.Attempt, j.MaxAttempts, err, r.cfg.Backoff)
	if outcome == OutcomeInterrupted && !d.dead {
		d.delay = 0 // interrupted by shutdown: retry as soon as another worker is available
	}
	if rerr := r.store.fail(reportCtx, j, r.cfg.WorkerID, outcome, err.Error(), d); rerr != nil {
		r.reportFailure(ctx, log, rerr)
		r.metrics.observe(j.Kind, "lease_lost", elapsed)
		return
	}
	result := "retry"
	if d.dead {
		result = "dead"
	}
	r.metrics.observe(j.Kind, result, elapsed)
	attrs := []any{
		slog.String("outcome", outcome), slog.String("error", err.Error()),
		slog.Duration("duration", elapsed), slog.Bool("dead", d.dead),
	}
	if d.dead {
		log.ErrorContext(ctx, "job failed permanently", attrs...)
	} else {
		attrs = append(attrs, slog.Duration("retry_in", d.delay))
		log.WarnContext(ctx, "job attempt failed; will retry", attrs...)
	}
}

func (r *Runner) reportFailure(ctx context.Context, log *slog.Logger, err error) {
	if errors.Is(err, ErrLeaseLost) {
		log.WarnContext(ctx, "job lease lost before result was recorded; result discarded")
		return
	}
	log.ErrorContext(ctx, "recording job result failed; lease will expire and the job will be retried",
		slog.String("error", err.Error()))
}

// safeHandle converts handler panics into errors.
func safeHandle(ctx context.Context, h Handler, j *Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("handler panic: %v\n%s", p, debug.Stack())
		}
	}()
	return h.Handle(ctx, j)
}

// maintain runs lease recovery, retention and queue statistics.
func (r *Runner) maintain(ctx context.Context) {
	ticker := time.NewTicker(r.cfg.ReaperInterval)
	defer ticker.Stop()
	r.maintenanceTick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.maintenanceTick(ctx)
		}
	}
}

func (r *Runner) maintenanceTick(ctx context.Context) {
	requeued, dead, err := r.store.ReapExpired(ctx)
	switch {
	case err != nil && ctx.Err() == nil:
		r.log.Error("lease recovery failed", slog.String("error", err.Error()))
	case requeued+dead > 0:
		r.metrics.reaped.WithLabelValues("requeued").Add(float64(requeued))
		r.metrics.reaped.WithLabelValues("dead").Add(float64(dead))
		r.log.Warn("recovered jobs with expired leases", slog.Int64("requeued", requeued), slog.Int64("dead", dead))
	}

	if r.cfg.JobRetention > 0 {
		n, err := r.store.Prune(ctx, r.cfg.JobRetention, 1000)
		if err != nil && ctx.Err() == nil {
			r.log.Error("job retention pruning failed", slog.String("error", err.Error()))
		} else if n > 0 {
			r.metrics.pruned.Add(float64(n))
			r.log.Info("pruned finished jobs", slog.Int64("count", n))
		}
	}

	stats, err := r.store.Stats(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("collecting queue statistics failed", slog.String("error", err.Error()))
		}
		return
	}
	r.metrics.setStats(stats)
}

// Metrics are the job queue Prometheus metrics.
type Metrics struct {
	processed  *prometheus.CounterVec
	duration   *prometheus.HistogramVec
	inFlight   prometheus.Gauge
	pollErrors prometheus.Counter
	reaped     *prometheus.CounterVec
	pruned     prometheus.Counter
	depth      *prometheus.GaugeVec
	oldest     *prometheus.GaugeVec
}

// NewMetrics registers queue metrics on reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	const ns, sub = "routevpn", "jobs"
	m := &Metrics{
		processed: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Subsystem: sub, Name: "processed_total",
			Help: "Job attempts by kind and result (succeeded, retry, dead, lease_lost)."}, []string{"kind", "result"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: ns, Subsystem: sub, Name: "attempt_duration_seconds",
			Help:    "Job attempt execution time by kind and result.",
			Buckets: []float64{.01, .05, .1, .5, 1, 5, 15, 30, 60, 300, 900}}, []string{"kind", "result"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: ns, Subsystem: sub, Name: "in_flight",
			Help: "Job attempts currently executing in this worker."}),
		pollErrors: prometheus.NewCounter(prometheus.CounterOpts{Namespace: ns, Subsystem: sub, Name: "poll_errors_total",
			Help: "Failed attempts to claim jobs."}),
		reaped: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Subsystem: sub, Name: "lease_expired_total",
			Help: "Jobs recovered after lease expiry, by result (requeued, dead)."}, []string{"result"}),
		pruned: prometheus.NewCounter(prometheus.CounterOpts{Namespace: ns, Subsystem: sub, Name: "pruned_total",
			Help: "Finished jobs deleted by retention."}),
		depth: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Subsystem: sub, Name: "queue_depth",
			Help: "Jobs per queue and status (pending, running, dead)."}, []string{"queue", "status"}),
		oldest: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Subsystem: sub, Name: "oldest_ready_age_seconds",
			Help: "Age of the oldest ready pending job per queue."}, []string{"queue"}),
	}
	reg.MustRegister(m.processed, m.duration, m.inFlight, m.pollErrors, m.reaped, m.pruned, m.depth, m.oldest)
	return m
}

func (m *Metrics) observe(kind, result string, d time.Duration) {
	m.processed.WithLabelValues(kind, result).Inc()
	m.duration.WithLabelValues(kind, result).Observe(d.Seconds())
}

func (m *Metrics) setStats(stats []QueueStat) {
	m.depth.Reset()
	m.oldest.Reset()
	for _, s := range stats {
		m.depth.WithLabelValues(s.Queue, string(s.Status)).Set(float64(s.Count))
		if s.Status == StatusPending {
			m.oldest.WithLabelValues(s.Queue).Set(s.OldestReadyAge.Seconds())
		}
	}
}
