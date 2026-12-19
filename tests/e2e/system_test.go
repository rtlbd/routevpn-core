//go:build e2e

package e2e

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestSystemAppMetrics reads the System page's application metrics
// (ADR-0047) through Nginx: the answer without Prometheus and, when the
// stack runs the observability profile (ROUTEVPN_E2E_PROMETHEUS_URL), the
// figures from it. Who may read them (customers and support may not) is
// covered by TestSystemAppMetricsHTTPFlow in internal/app/api; a customer
// made here would spend the sign-up rate limits the later tests need.
func TestSystemAppMetrics(t *testing.T) {
	const path = "/api/v1/admin/system/app-metrics"
	must(t, call(t, "GET", path, "", nil), 401, "")

	admin, _ := adminSession(t)
	must(t, call(t, "GET", path+"?range=30d", admin, nil), 422, "")

	withProm := strings.TrimSpace(os.Getenv("ROUTEVPN_E2E_PROMETHEUS_URL")) != ""
	wait := 3 * time.Minute
	if v := os.Getenv("ROUTEVPN_E2E_DASHBOARD_WAIT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatalf("ROUTEVPN_E2E_DASHBOARD_WAIT: %v", err)
		}
		wait = d
	}
	deadline := time.Now().Add(wait)
	for {
		d := must(t, call(t, "GET", path+"?range=1h", admin, nil), 200, "").data()
		state, _ := d["prometheus"].(string)
		points, _ := d["points"].([]any)
		current, _ := d["current"].(map[string]any)
		if d["range"] != "1h" || d["step_seconds"] != float64(60) || current == nil {
			t.Fatalf("shape: %v", d)
		}
		switch {
		case state == "ok":
			if len(points) < 2 || len(points) > 62 {
				t.Fatalf("1h: %d points, want one a minute", len(points))
			}
			// The API answers this very request, so Prometheus has
			// scraped requests once it has scraped twice.
			if current["requests_per_minute"] != nil {
				return
			}
		case withProm:
			t.Fatalf("prometheus: %q with ROUTEVPN_E2E_PROMETHEUS_URL set", state)
		case state == "unreachable" || state == "not_configured":
			if len(points) != 0 {
				t.Fatalf("%s with %d points", state, len(points))
			}
			for k, v := range current {
				if v != nil {
					t.Fatalf("%s: current.%s = %v, want null", state, k, v)
				}
			}
			return
		default:
			t.Fatalf("prometheus: %q", state)
		}
		if time.Now().After(deadline) {
			t.Fatalf("no request rate from Prometheus after %s: %v", wait, current)
		}
		time.Sleep(10 * time.Second)
	}
}
