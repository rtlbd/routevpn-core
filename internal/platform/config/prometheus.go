package config

import (
	"net/url"
	"strings"
)

// PrometheusConfig is where the API reads the application's own metrics
// for the System page (GET /api/v1/admin/system/app-metrics).
type PrometheusConfig struct {
	// URL is Prometheus's base URL (PROMETHEUS_URL), for example
	// http://prometheus:9090, without a trailing slash; empty means not
	// configured.
	URL string
}

func loadPrometheus(l *loader, c *Config) {
	raw := strings.TrimSpace(l.str("PROMETHEUS_URL", ""))
	if raw == "" {
		c.Prometheus = PrometheusConfig{}
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || len(raw) > 2048 {
		l.errorf("PROMETHEUS_URL: must be an http or https base URL without credentials, query or fragment (e.g. http://prometheus:9090)")
		return
	}
	c.Prometheus = PrometheusConfig{URL: strings.TrimRight(raw, "/")}
}
