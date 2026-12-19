package sysinfo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/promquery"
)

// The application's own metrics, read from Prometheus for the System page
// (GET /api/v1/admin/system/app-metrics). The queries are fixed here; the
// caller only picks a range.
//
// Null or zero: a figure is nil where Prometheus has no value. Where a
// metric only appears after its first event (a counter vector, the queue
// depth of a status no job has), the query falls back to 0 while the
// process that would report it is scraped and up (`up{job=...} == 1`), so
// "nothing happened" reads 0 and "nobody reports" reads null. Queries
// never invent a figure for a process Prometheus does not see.

// Prometheus is the state of Prometheus in an AppMetrics answer.
type Prometheus string

// States of Prometheus.
const (
	PrometheusOK            Prometheus = "ok"
	PrometheusNotConfigured Prometheus = "not_configured"
	PrometheusUnreachable   Prometheus = "unreachable"
)

const (
	// DefaultPrometheusTimeout bounds all the queries of one answer.
	DefaultPrometheusTimeout = 5 * time.Second
	// promInFlight is how many queries run at once.
	promInFlight = 6
	// currentWindow is the rate window of the current figures.
	currentWindow = 5 * time.Minute
)

// AppMetricsRanges are the windows GET /admin/system/app-metrics offers
// (at most 337 steps).
func AppMetricsRanges() []MetricsRange {
	return []MetricsRange{
		{Name: "1h", Window: time.Hour, Step: time.Minute},
		{Name: "24h", Window: 24 * time.Hour, Step: 5 * time.Minute},
		{Name: "7d", Window: 7 * 24 * time.Hour, Step: 30 * time.Minute},
	}
}

// AppRangeByName returns the named range of AppMetricsRanges.
func AppRangeByName(name string) (MetricsRange, bool) {
	for _, r := range AppMetricsRanges() {
		if r.Name == name {
			return r, true
		}
	}
	return MetricsRange{}, false
}

// AppMetricsCurrent are the figures now; rates over the last 5 minutes.
type AppMetricsCurrent struct {
	RequestsPerMinute *float64
	// ServerErrorRatio is 0, not nil, when the API is scraped but had no
	// request in the last 5 minutes: no request, no failed request.
	ServerErrorRatio     *float64
	LatencyP95Seconds    *float64
	JobsWaiting          *int64
	OldestWaitingSeconds *float64
	AgentsConnected      *int64
	Nodes                *int64
	SessionsOpen         *int64
	SigninsFailed24h     *int64
	PaymentsFailed24h    *int64
}

// AppMetricsPoint are the figures at one step.
type AppMetricsPoint struct {
	At                         time.Time
	RequestsPerMinute          *float64
	ServerErrorsPerMinute      *float64
	LatencyP95Seconds          *float64
	LatencyP50Seconds          *float64
	JobsWaiting                *float64
	JobsRunning                *float64
	JobsFailedPerHour          *float64
	OldestWaitingSeconds       *float64
	AgentsConnected            *float64
	AgentCommandsFailedPerHour *float64
	SessionsOpen               *float64
	TrafficRxBytesPerSecond    *float64
	TrafficTxBytesPerSecond    *float64
	SigninsSucceededPerHour    *float64
	SigninsFailedPerHour       *float64
	RateLimitedPerMinute       *float64
	PaymentsSucceededPerHour   *float64
	PaymentsFailedPerHour      *float64
	NotificationsFailedPerHour *float64
}

// AppMetrics is the answer of AppMetrics. Unless Prometheus is
// PrometheusOK, every figure is nil and Points is empty.
type AppMetrics struct {
	Prometheus Prometheus
	Range      MetricsRange
	// From is the first step (a whole step since the Unix epoch), To the
	// time of the request.
	From    time.Time
	To      time.Time
	Current AppMetricsCurrent
	// Points has one point per step from From, oldest first.
	Points []AppMetricsPoint
}

// Selectors and "process is scraped and up" fallbacks (see the comment
// at the top of the file).
const (
	selAPI    = `job="routevpn-api",server="public"`
	apiUp     = `max(up{job="routevpn-api"} == 1) * 0`
	workerUp  = `max(up{job="routevpn-worker"} == 1) * 0`
	nodegwUp  = `max(up{job="routevpn-nodegw"} == 1) * 0`
	signInOps = `operation=~"login|mfa_verify|passkey_login|login_code_verify"`
	// failedPayments are payments that failed and checkouts that could not
	// be started.
	failedPayments = `outcome=~"failed|checkout_failed"`
	// failedJobs are attempts that failed (and will be retried) or left
	// the job dead (routevpn_jobs_processed_total has no "failed" result).
	failedJobs = `result=~"retry|dead"`
)

// The sign-in figures' names are the contract's field names, which
// misspell reads as a misspelling of "signings".
//
//nolint:misspell // contract field names
const (
	figSignInsSucceededPerHour = "signins_succeeded_per_hour"
	figSignInsFailedPerHour    = "signins_failed_per_hour"
	figSignInsFailed24h        = "signins_failed_24h"
)

func requestsExpr(w string) string {
	return `sum(rate(routevpn_http_requests_total{` + selAPI + `}[` + w + `])) * 60`
}

func serverErrorsExpr(w string) string {
	return `(sum(rate(routevpn_http_requests_total{` + selAPI + `,code=~"5.."}[` + w + `]))` +
		` or sum(rate(routevpn_http_requests_total{` + selAPI + `}[` + w + `])) * 0) * 60`
}

func latencyExpr(q, w string) string {
	return `histogram_quantile(` + q + `, sum by (le) (rate(routevpn_http_request_duration_seconds_bucket{` + selAPI + `}[` + w + `])))`
}

func jobsDepthExpr(status string) string {
	return `sum(max by (queue) (routevpn_jobs_queue_depth{status="` + status + `"})) or ` + workerUp
}

const oldestWaitingExpr = `max(routevpn_jobs_oldest_ready_age_seconds) or ` + workerUp

// counterRate is sum(rate(metric{sel}[w])) * per, or 0 while fallback is
// up.
func counterRate(metric, sel, w string, per int, fallback string) string {
	e := `sum(rate(` + metric + `{` + sel + `}[` + w + `]))`
	if per != 1 {
		e += ` * ` + strconv.Itoa(per)
	}
	return e + ` or ` + fallback
}

// counterIncrease24h is the rounded increase of metric{sel} over 24 hours.
func counterIncrease24h(metric, sel, fallback string) string {
	return `round(sum(increase(` + metric + `{` + sel + `}[24h]))) or ` + fallback
}

// seriesQuery is one series of the points.
type seriesQuery struct {
	name  string
	expr  func(w string) string
	field func(p *AppMetricsPoint) **float64
}

func seriesQueries() []seriesQuery {
	return []seriesQuery{
		{"requests_per_minute", requestsExpr, func(p *AppMetricsPoint) **float64 { return &p.RequestsPerMinute }},
		{"server_errors_per_minute", serverErrorsExpr, func(p *AppMetricsPoint) **float64 { return &p.ServerErrorsPerMinute }},
		{"latency_p95_seconds", func(w string) string { return latencyExpr("0.95", w) },
			func(p *AppMetricsPoint) **float64 { return &p.LatencyP95Seconds }},
		{"latency_p50_seconds", func(w string) string { return latencyExpr("0.5", w) },
			func(p *AppMetricsPoint) **float64 { return &p.LatencyP50Seconds }},
		{"jobs_waiting", func(string) string { return jobsDepthExpr("pending") },
			func(p *AppMetricsPoint) **float64 { return &p.JobsWaiting }},
		{"jobs_running", func(string) string { return jobsDepthExpr("running") },
			func(p *AppMetricsPoint) **float64 { return &p.JobsRunning }},
		{"jobs_failed_per_hour", func(w string) string {
			return counterRate("routevpn_jobs_processed_total", failedJobs, w, 3600, workerUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.JobsFailedPerHour }},
		{"oldest_waiting_seconds", func(string) string { return oldestWaitingExpr },
			func(p *AppMetricsPoint) **float64 { return &p.OldestWaitingSeconds }},
		{"agents_connected", func(string) string { return `sum(routevpn_nodegw_streams)` },
			func(p *AppMetricsPoint) **float64 { return &p.AgentsConnected }},
		// The worker sends the commands (provisioning jobs).
		{"agent_commands_failed_per_hour", func(w string) string {
			return counterRate("routevpn_vpn_agent_commands_total", `outcome!="ok"`, w, 3600, workerUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.AgentCommandsFailedPerHour }},
		// Every worker and node gateway exports the gauge; only the
		// worker's session sweep sets it (from the database).
		{"sessions_open", func(string) string { return `max(routevpn_vpn_sessions_open)` },
			func(p *AppMetricsPoint) **float64 { return &p.SessionsOpen }},
		// The node gateway accounts the traffic.
		{"traffic_rx_bytes_per_second", func(w string) string {
			return counterRate("routevpn_usage_bytes_total", `direction="rx"`, w, 1, nodegwUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.TrafficRxBytesPerSecond }},
		{"traffic_tx_bytes_per_second", func(w string) string {
			return counterRate("routevpn_usage_bytes_total", `direction="tx"`, w, 1, nodegwUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.TrafficTxBytesPerSecond }},
		{figSignInsSucceededPerHour, func(w string) string {
			return counterRate("routevpn_auth_operations_total", signInOps+`,result="succeeded"`, w, 3600, apiUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.SigninsSucceededPerHour }},
		{figSignInsFailedPerHour, func(w string) string {
			return counterRate("routevpn_auth_operations_total", signInOps+`,result="failed"`, w, 3600, apiUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.SigninsFailedPerHour }},
		{"rate_limited_per_minute", func(w string) string {
			return counterRate("routevpn_ratelimit_decisions_total", `result="limited"`, w, 60, apiUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.RateLimitedPerMinute }},
		{"payments_succeeded_per_hour", func(w string) string {
			return counterRate("routevpn_payments_outcomes_total", `outcome="succeeded"`, w, 3600, apiUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.PaymentsSucceededPerHour }},
		{"payments_failed_per_hour", func(w string) string {
			return counterRate("routevpn_payments_outcomes_total", failedPayments, w, 3600, apiUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.PaymentsFailedPerHour }},
		// The worker delivers notifications.
		{"notifications_failed_per_hour", func(w string) string {
			return counterRate("routevpn_notifications_deliveries_total", `outcome="failed"`, w, 3600, workerUp)
		}, func(p *AppMetricsPoint) **float64 { return &p.NotificationsFailedPerHour }},
	}
}

// currentQuery is one figure of AppMetricsCurrent.
type currentQuery struct {
	name string
	expr string
	set  func(c *AppMetricsCurrent, v float64)
}

func setFloat(dst **float64) func(float64) {
	return func(v float64) { *dst = ptr(roundFigure(max(v, 0))) }
}

func setInt(dst **int64) func(float64) {
	return func(v float64) { n := int64(math.Round(max(v, 0))); *dst = &n }
}

func currentQueries() []currentQuery {
	w := promDuration(currentWindow)
	total := `sum(rate(routevpn_http_requests_total{` + selAPI + `}[` + w + `]))`
	errs := `sum(rate(routevpn_http_requests_total{` + selAPI + `,code=~"5.."}[` + w + `]))`
	return []currentQuery{
		{"requests_per_minute", requestsExpr(w), func(c *AppMetricsCurrent, v float64) { setFloat(&c.RequestsPerMinute)(v) }},
		// No request in the window: 0 / 1e-9 = 0 (see ServerErrorRatio).
		{"server_error_ratio", `(` + errs + ` or ` + total + ` * 0) / clamp_min(` + total + `, 1e-9)`,
			func(c *AppMetricsCurrent, v float64) { c.ServerErrorRatio = ptr(roundFigure(min(max(v, 0), 1))) }},
		{"latency_p95_seconds", latencyExpr("0.95", w), func(c *AppMetricsCurrent, v float64) { setFloat(&c.LatencyP95Seconds)(v) }},
		{"jobs_waiting", jobsDepthExpr("pending"), func(c *AppMetricsCurrent, v float64) { setInt(&c.JobsWaiting)(v) }},
		{"oldest_waiting_seconds", oldestWaitingExpr, func(c *AppMetricsCurrent, v float64) { setFloat(&c.OldestWaitingSeconds)(v) }},
		{"agents_connected", `sum(routevpn_nodegw_streams)`, func(c *AppMetricsCurrent, v float64) { setInt(&c.AgentsConnected)(v) }},
		// API and worker replicas publish the same counts from the
		// database: the maximum per state, then the sum.
		{"nodes", `sum(max by (health, admin_state) (routevpn_nodes))`, func(c *AppMetricsCurrent, v float64) { setInt(&c.Nodes)(v) }},
		{"sessions_open", `max(routevpn_vpn_sessions_open)`, func(c *AppMetricsCurrent, v float64) { setInt(&c.SessionsOpen)(v) }},
		{figSignInsFailed24h, counterIncrease24h("routevpn_auth_operations_total", signInOps+`,result="failed"`, apiUp),
			func(c *AppMetricsCurrent, v float64) { setInt(&c.SigninsFailed24h)(v) }},
		{"payments_failed_24h", counterIncrease24h("routevpn_payments_outcomes_total", failedPayments, apiUp),
			func(c *AppMetricsCurrent, v float64) { setInt(&c.PaymentsFailed24h)(v) }},
	}
}

// AppMetrics reads the application's metrics over the named range from
// Prometheus (system:read; ErrInvalidRange for a range not in
// AppMetricsRanges). Prometheus not configured or not answering is not an
// error: the answer says so and holds no figures.
func (s *Service) AppMetrics(ctx context.Context, actor *authctx.Principal, rangeName string) (*AppMetrics, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	rng, ok := AppRangeByName(rangeName)
	if !ok {
		return nil, ErrInvalidRange
	}
	now := time.Now
	if s.o.Now != nil {
		now = s.o.Now
	}
	to := now().UTC()
	step := int64(rng.Step / time.Second)
	// The first step is a whole step since the epoch, so that a point's
	// value does not change with the moment of the request.
	fromUnix := to.Add(-rng.Window).Unix()
	fromUnix -= ((fromUnix % step) + step) % step
	out := &AppMetrics{Prometheus: PrometheusNotConfigured, Range: rng, From: time.Unix(fromUnix, 0).UTC(), To: to,
		Points: []AppMetricsPoint{}}
	if s.o.Prometheus == nil {
		return out, nil
	}

	timeout := s.o.PrometheusTimeout
	if timeout <= 0 {
		timeout = DefaultPrometheusTimeout
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	n := int((to.Unix()-fromUnix)/step) + 1
	points := make([]AppMetricsPoint, n)
	for i := range points {
		points[i].At = time.Unix(fromUnix+int64(i)*step, 0).UTC()
	}
	var current AppMetricsCurrent
	// W: the rate window of a step, at least 5 minutes.
	w := promDuration(max(currentWindow, rng.Step))

	var (
		unreachable atomic.Bool
		mu          sync.Mutex // guards points and current
		wg          sync.WaitGroup
		slots       = make(chan struct{}, promInFlight)
	)
	// run executes one query in its own goroutine, at most promInFlight
	// at once; all stop with qctx (cancelled at the first unreachable
	// answer or the deadline).
	run := func(name string, query func(context.Context) (promquery.Result, error), apply func(promquery.Result)) {
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
			case <-qctx.Done():
				unreachable.Store(true)
				return
			}
			defer func() { <-slots }()
			res, err := query(qctx)
			switch {
			case err == nil:
				mu.Lock()
				apply(res)
				mu.Unlock()
			case errors.Is(err, promquery.ErrUnreachable):
				unreachable.Store(true)
				cancel()
			default:
				// Prometheus refused or failed this query: the figure
				// stays null.
				s.log().WarnContext(ctx, "app metrics: prometheus query failed",
					slog.String("figure", name), slog.String("error", err.Error()))
			}
		})
	}

	for _, q := range seriesQueries() {
		expr := q.expr(w)
		run(q.name, func(c context.Context) (promquery.Result, error) {
			return s.o.Prometheus.QueryRange(c, expr, out.From, to, rng.Step)
		}, func(res promquery.Result) {
			for _, p := range firstSeries(res) {
				off := p.At.Unix() - fromUnix
				if off < 0 || off%step != 0 || off/step >= int64(n) || p.At.Nanosecond() != 0 {
					continue
				}
				*q.field(&points[off/step]) = ptr(roundFigure(max(p.Value, 0)))
			}
		})
	}
	for _, q := range currentQueries() {
		run(q.name, func(c context.Context) (promquery.Result, error) {
			return s.o.Prometheus.Query(c, q.expr, to)
		}, func(res promquery.Result) {
			if ps := firstSeries(res); len(ps) > 0 {
				q.set(&current, ps[len(ps)-1].Value)
			}
		})
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("sysinfo: app metrics: %w", err)
	}
	if unreachable.Load() {
		s.log().WarnContext(ctx, "app metrics: prometheus unreachable")
		out.Prometheus = PrometheusUnreachable
		return out, nil
	}
	out.Prometheus = PrometheusOK
	out.Current = current
	out.Points = points
	return out, nil
}

// firstSeries is the points of the result's first series: every query
// aggregates to at most one series without labels.
func firstSeries(res promquery.Result) []promquery.Point {
	if len(res.Series) == 0 {
		return nil
	}
	return res.Series[0].Points
}

// promDuration is d as a PromQL duration in whole seconds.
func promDuration(d time.Duration) string {
	return strconv.FormatInt(int64(d/time.Second), 10) + "s"
}

// roundFigure keeps three decimals for figures of at least 1 and three
// significant digits below, so that float noise
// (0.30000000000000004) does not reach the page while small figures such
// as a 4 ms latency keep their precision.
func roundFigure(v float64) float64 {
	if v == 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if math.Abs(v) >= 1 {
		return math.Round(v*1000) / 1000
	}
	scale := math.Pow10(2 - int(math.Floor(math.Log10(math.Abs(v)))))
	return math.Round(v*scale) / scale
}

func ptr[T any](v T) *T { return &v }

func (s *Service) log() *slog.Logger {
	if s.o.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.o.Log
}
