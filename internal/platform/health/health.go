// Package health implements liveness and readiness probes.
//
// Liveness (/healthz) answers "is the process able to serve HTTP at all?" and
// never checks dependencies, so a database outage does not cause orchestrators
// to restart every instance at once.
//
// Readiness (/readyz) answers "should this instance receive traffic?" and runs
// every registered dependency check concurrently under a timeout. Responses
// report only check names and ok/fail; failure details go to the server log,
// never to the (potentially public) response body.
package health

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// CheckFunc reports a dependency's health; a nil error means healthy.
type CheckFunc func(ctx context.Context) error

// Status values used in probe responses.
const (
	StatusOK       = "ok"
	StatusFail     = "fail"
	StatusReady    = "ready"
	StatusNotReady = "not_ready"
	StatusDraining = "draining"
)

type namedCheck struct {
	name string
	fn   CheckFunc
}

// Readiness aggregates dependency checks.
type Readiness struct {
	mu       sync.RWMutex
	checks   []namedCheck
	timeout  time.Duration
	draining atomic.Bool
	log      *slog.Logger
	gauge    *prometheus.GaugeVec
}

// NewReadiness returns an empty readiness aggregator. reg may be nil.
func NewReadiness(timeout time.Duration, log *slog.Logger, reg prometheus.Registerer) *Readiness {
	r := &Readiness{timeout: timeout, log: log}
	if reg != nil {
		r.gauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "routevpn",
			Name:      "dependency_up",
			Help:      "Result of the most recent readiness check per dependency (1 = healthy).",
		}, []string{"dependency"})
		reg.MustRegister(r.gauge)
	}
	return r
}

// Add registers a named check. Names must be unique and stable; they appear
// in probe responses and metrics labels.
func (r *Readiness) Add(name string, fn CheckFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.checks {
		if c.name == name {
			panic("health: duplicate readiness check " + name)
		}
	}
	r.checks = append(r.checks, namedCheck{name: name, fn: fn})
}

// SetDraining marks the instance as shutting down. From then on readiness
// fails so that load balancers stop routing new traffic here.
func (r *Readiness) SetDraining() { r.draining.Store(true) }

// Draining reports whether SetDraining was called.
func (r *Readiness) Draining() bool { return r.draining.Load() }

// Result is the outcome of a readiness evaluation.
type Result struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks,omitempty"`
}

// Ready reports whether the result allows traffic.
func (res Result) Ready() bool { return res.Status == StatusReady }

// Check evaluates all checks concurrently.
func (r *Readiness) Check(ctx context.Context) Result {
	if r.Draining() {
		return Result{Status: StatusDraining}
	}
	r.mu.RLock()
	checks := append([]namedCheck(nil), r.checks...)
	r.mu.RUnlock()

	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	type outcome struct {
		name string
		err  error
	}
	results := make(chan outcome, len(checks))
	for _, c := range checks {
		go func() {
			results <- outcome{name: c.name, err: runCheck(ctx, c.fn)}
		}()
	}
	res := Result{Status: StatusReady, Checks: make(map[string]string, len(checks))}
	for range checks {
		o := <-results
		if o.err != nil {
			res.Status = StatusNotReady
			res.Checks[o.name] = StatusFail
			r.log.WarnContext(ctx, "readiness check failed", slog.String("check", o.name), slog.String("error", o.err.Error()))
		} else {
			res.Checks[o.name] = StatusOK
		}
		if r.gauge != nil {
			v := 0.0
			if o.err == nil {
				v = 1
			}
			r.gauge.WithLabelValues(o.name).Set(v)
		}
	}
	return res
}

// runCheck executes fn, converting a panic or a check that ignores its
// context deadline into a failure.
func runCheck(ctx context.Context, fn CheckFunc) (err error) {
	done := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- errPanic
			}
		}()
		done <- fn(ctx)
	}()
	select {
	case err = <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type healthError string

func (e healthError) Error() string { return string(e) }

const errPanic = healthError("check panicked")

// Handler serves the readiness result: 200 when ready, 503 otherwise.
func (r *Readiness) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		res := r.Check(req.Context())
		status := http.StatusOK
		if !res.Ready() {
			status = http.StatusServiceUnavailable
		}
		writeProbe(w, status, res)
	})
}

// LivenessHandler always answers 200 while the process can serve HTTP.
func LivenessHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeProbe(w, http.StatusOK, Result{Status: StatusOK})
	})
}

func writeProbe(w http.ResponseWriter, status int, res Result) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(res)
}

// Names returns the registered check names, sorted.
func (r *Readiness) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.checks))
	for _, c := range r.checks {
		out = append(out, c.name)
	}
	sort.Strings(out)
	return out
}
