// Package telemetry owns Prometheus instrumentation shared across RouteVPN
// processes: the per-process registry, build information, HTTP server metrics
// and PostgreSQL pool metrics. Domain modules register their own metrics on
// the registry passed to them at construction.
package telemetry

import (
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/routetechnologies/routevpn-core/internal/platform/buildinfo"
)

// Namespace prefixes every RouteVPN metric.
const Namespace = "routevpn"

// NewRegistry returns a registry with Go runtime, process and build metrics.
// A dedicated registry (rather than the global default) keeps tests isolated
// and avoids hidden global state.
func NewRegistry(component string, info buildinfo.Info) *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	build := prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: Namespace,
		Name:      "build_info",
		Help:      "Build information of the running binary (value is always 1).",
		ConstLabels: prometheus.Labels{
			"component":  component,
			"version":    info.Version,
			"commit":     info.Commit,
			"go_version": info.GoVersion,
		},
	})
	build.Set(1)
	reg.MustRegister(build)
	return reg
}

// Handler exposes the registry in the Prometheus text format.
func Handler(reg *prometheus.Registry) http.Handler {
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{
		Registry:          reg,
		EnableOpenMetrics: true,
		Timeout:           10 * time.Second,
	})
}

// HTTPMetrics records RED metrics for an HTTP server. Route labels must be
// route *patterns* (e.g. /api/v1/devices/{id}), never raw paths, to keep
// label cardinality bounded.
type HTTPMetrics struct {
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
	inFlight prometheus.Gauge
}

// NewHTTPMetrics registers HTTP metrics for the named server.
func NewHTTPMetrics(reg prometheus.Registerer, server string) *HTTPMetrics {
	labels := prometheus.Labels{"server": server}
	m := &HTTPMetrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "http", Name: "requests_total",
			Help: "HTTP requests by method, route pattern and status code.", ConstLabels: labels,
		}, []string{"method", "route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: Namespace, Subsystem: "http", Name: "request_duration_seconds",
			Help: "HTTP request latency by method and route pattern.", ConstLabels: labels,
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30},
		}, []string{"method", "route"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: Namespace, Subsystem: "http", Name: "requests_in_flight",
			Help: "HTTP requests currently being served.", ConstLabels: labels,
		}),
	}
	reg.MustRegister(m.requests, m.duration, m.inFlight)
	return m
}

// Start marks a request as in flight and returns a function that records it.
func (m *HTTPMetrics) Start() func(method, route string, code int, elapsed time.Duration) {
	m.inFlight.Inc()
	return func(method, route string, code int, elapsed time.Duration) {
		m.inFlight.Dec()
		method = normaliseMethod(method)
		m.requests.WithLabelValues(method, route, strconv.Itoa(code)).Inc()
		m.duration.WithLabelValues(method, route).Observe(elapsed.Seconds())
	}
}

// normaliseMethod bounds the method label to known verbs.
func normaliseMethod(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return m
	default:
		return "OTHER"
	}
}

// poolCollector exports pgxpool statistics at scrape time.
type poolCollector struct {
	pool                                                         *pgxpool.Pool
	acquired, idle, total, max, constructing                     *prometheus.Desc
	acquireCount, acquireDuration, emptyAcquire, canceledAcquire *prometheus.Desc
}

// RegisterPoolCollector exports connection pool metrics for pool.
func RegisterPoolCollector(reg prometheus.Registerer, pool *pgxpool.Pool) {
	d := func(name, help string) *prometheus.Desc {
		return prometheus.NewDesc(prometheus.BuildFQName(Namespace, "db_pool", name), help, nil, nil)
	}
	reg.MustRegister(&poolCollector{
		pool:            pool,
		acquired:        d("acquired_connections", "Connections currently checked out of the pool."),
		idle:            d("idle_connections", "Idle connections in the pool."),
		total:           d("total_connections", "Total connections in the pool."),
		max:             d("max_connections", "Configured maximum pool size."),
		constructing:    d("constructing_connections", "Connections being established."),
		acquireCount:    d("acquires_total", "Successful connection acquisitions."),
		acquireDuration: d("acquire_duration_seconds_total", "Total time spent acquiring connections."),
		emptyAcquire:    d("empty_acquires_total", "Acquisitions that had to wait for a connection."),
		canceledAcquire: d("canceled_acquires_total", "Acquisitions cancelled by their context."),
	})
}

func (c *poolCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{c.acquired, c.idle, c.total, c.max, c.constructing,
		c.acquireCount, c.acquireDuration, c.emptyAcquire, c.canceledAcquire} {
		ch <- d
	}
}

func (c *poolCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.pool.Stat()
	ch <- prometheus.MustNewConstMetric(c.acquired, prometheus.GaugeValue, float64(s.AcquiredConns()))
	ch <- prometheus.MustNewConstMetric(c.idle, prometheus.GaugeValue, float64(s.IdleConns()))
	ch <- prometheus.MustNewConstMetric(c.total, prometheus.GaugeValue, float64(s.TotalConns()))
	ch <- prometheus.MustNewConstMetric(c.max, prometheus.GaugeValue, float64(s.MaxConns()))
	ch <- prometheus.MustNewConstMetric(c.constructing, prometheus.GaugeValue, float64(s.ConstructingConns()))
	ch <- prometheus.MustNewConstMetric(c.acquireCount, prometheus.CounterValue, float64(s.AcquireCount()))
	ch <- prometheus.MustNewConstMetric(c.acquireDuration, prometheus.CounterValue, s.AcquireDuration().Seconds())
	ch <- prometheus.MustNewConstMetric(c.emptyAcquire, prometheus.CounterValue, float64(s.EmptyAcquireCount()))
	ch <- prometheus.MustNewConstMetric(c.canceledAcquire, prometheus.CounterValue, float64(s.CanceledAcquireCount()))
}
