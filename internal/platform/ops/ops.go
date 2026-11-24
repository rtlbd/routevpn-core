// Package ops builds the internal operations listener shared by the API and
// worker processes: liveness, readiness and Prometheus metrics. This listener
// must never be routed through the public reverse proxy.
package ops

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/routetechnologies/routevpn-core/internal/platform/health"
	"github.com/routetechnologies/routevpn-core/internal/platform/httpx/middleware"
	"github.com/routetechnologies/routevpn-core/internal/platform/server"
	"github.com/routetechnologies/routevpn-core/internal/telemetry"
)

// NewRouter returns the ops handler: GET /healthz, /readyz and /metrics.
func NewRouter(log *slog.Logger, reg *prometheus.Registry, ready *health.Readiness) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recover(log), middleware.SecurityHeaders(false))
	r.Method(http.MethodGet, "/healthz", health.LivenessHandler())
	r.Method(http.MethodGet, "/readyz", ready.Handler())
	r.Method(http.MethodGet, "/metrics", telemetry.Handler(reg))
	return r
}

// Listen binds the ops server on addr.
func Listen(addr string, log *slog.Logger, reg *prometheus.Registry, ready *health.Readiness) (*server.Server, error) {
	return server.Listen(server.Options{
		Name:              "ops",
		Addr:              addr,
		Handler:           NewRouter(log, reg, ready),
		ReadTimeout:       10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ShutdownTimeout:   5 * time.Second,
	}, log)
}
