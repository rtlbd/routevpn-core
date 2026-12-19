package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/sysinfo"
)

// TestSystemHTTPFlow reads the System page over the admin API (ADR-0044):
// who may, the exact shape of the contract's SystemOverview and
// SystemMetricsSeries, and the range validation.
func TestSystemHTTPFlow(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	adm, _ := s.staffWithMFA("adm", admin.RoleAdmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")

	for _, path := range []string{"/api/v1/admin/system", "/api/v1/admin/system/metrics", "/api/v1/admin/system/metrics?range=1h"} {
		s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
		s.expect(s.do("GET", path, cust, nil), 403, "")
		s.expect(s.do("GET", path, support, nil), 403, "forbidden")
		s.expect(s.do("GET", path, boss, nil), 200, "")
		s.expect(s.do("GET", path, adm, nil), 200, "")
	}

	// Before any sample and heartbeat: no host, no processes.
	r := s.do("GET", "/api/v1/admin/system", adm, nil)
	d := r.data()
	if got := keys(t, d, "data"); !slices.Equal(got, []string{"agents", "build", "checked_at", "database", "host", "processes", "valkey"}) {
		t.Fatalf("overview keys: %v", got)
	}
	if d["host"] != nil || len(d["processes"].([]any)) != 0 || len(d["agents"].([]any)) != 0 {
		t.Fatalf("empty system: %s", r.raw)
	}
	if got := keys(t, d["build"], "build"); !slices.Equal(got, []string{"build_time", "commit", "go_version", "version"}) {
		t.Fatalf("build keys: %v", got)
	}
	if b := d["build"].(map[string]any); b["version"] != buildinfo.Get().Version || b["go_version"] == "" || b["commit"] == "unknown" {
		t.Fatalf("build: %v", b)
	}
	db := d["database"].(map[string]any)
	if got := keys(t, db, "database"); !slices.Equal(got, []string{"connections", "largest_tables", "max_connections", "schema_current",
		"schema_latest", "size_bytes", "version"}) {
		t.Fatalf("database keys: %v", got)
	}
	if db["schema_current"] != db["schema_latest"] || db["schema_latest"].(float64) < 45 || len(db["largest_tables"].([]any)) != 5 {
		t.Fatalf("database: %v", db)
	}
	if got := keys(t, db["largest_tables"].([]any)[0], "table"); !slices.Equal(got, []string{"bytes", "name"}) {
		t.Fatalf("table keys: %v", got)
	}
	// The stack's Valkey answers.
	if got := keys(t, d["valkey"], "valkey"); !slices.Equal(got, []string{"connected_clients", "keys", "max_memory_bytes", "used_memory_bytes", "version"}) {
		t.Fatalf("valkey keys: %v (%s)", got, r.raw)
	}

	// A heartbeat and a sample.
	if _, err := sysinfo.Beat(ctx, s.pool, sysinfo.Self(sysinfo.ComponentAPI, buildinfo.Get()), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO core_host (id, os_name, kernel, architecture, cpu_model, cpu_cores, booted_at)
		VALUES (1, 'Ubuntu 26.04 LTS', '6.14.0-24-generic', 'x86_64', NULL, 4, now() - interval '3 days')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO core_host_samples (sampled_at, cpu_percent, load_1m, load_5m, load_15m, memory_used_bytes,
		memory_total_bytes, swap_used_bytes, swap_total_bytes)
		VALUES (date_bin('1 minute', now(), timestamptz '2000-01-01 00:00:00+00'), 12.34, 0.52, 0.58, 0.59, 1000, 4000, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	r = s.do("GET", "/api/v1/admin/system", boss, nil)
	d = r.data()
	h := d["host"]
	if got := keys(t, h, "host"); !slices.Equal(got, []string{"architecture", "booted_at", "cpu_cores", "cpu_model", "cpu_percent",
		"disk_total_bytes", "disk_used_bytes", "kernel", "load_15m", "load_1m", "load_5m", "memory_total_bytes", "memory_used_bytes",
		"os_name", "sampled_at", "swap_total_bytes", "swap_used_bytes"}) {
		t.Fatalf("host keys: %v", got)
	}
	if hm := h.(map[string]any); hm["cpu_percent"] != 12.34 || hm["load_1m"] != 0.52 || hm["os_name"] != "Ubuntu 26.04 LTS" ||
		hm["cpu_model"] != nil || hm["disk_used_bytes"] != nil {
		t.Fatalf("host: %v", hm)
	}
	procs := d["processes"].([]any)
	if len(procs) != 1 {
		t.Fatalf("processes: %s", r.raw)
	}
	if got := keys(t, procs[0], "process"); !slices.Equal(got, []string{"commit", "component", "goroutines", "instance", "last_seen_at",
		"memory_rss_bytes", "stale", "started_at", "version"}) {
		t.Fatalf("process keys: %v", got)
	}
	if p := procs[0].(map[string]any); p["component"] != "api" || p["stale"] != false {
		t.Fatalf("process: %v", p)
	}

	// Metrics: 24h by default; every range; anything else is refused.
	r = s.do("GET", "/api/v1/admin/system/metrics", adm, nil)
	m := r.data()
	if got := keys(t, m, "metrics"); !slices.Equal(got, []string{"from", "points", "range", "step_seconds", "to"}) {
		t.Fatalf("metrics keys: %v", got)
	}
	if m["range"] != "24h" || m["step_seconds"] != float64(300) || len(m["points"].([]any)) != 1 {
		t.Fatalf("24h: %s", r.raw)
	}
	if got := keys(t, m["points"].([]any)[0], "point"); !slices.Equal(got, []string{"at", "cpu_percent", "disk_total_bytes",
		"disk_used_bytes", "load_1m", "memory_total_bytes", "memory_used_bytes", "samples"}) {
		t.Fatalf("point keys: %v", got)
	}
	for rng, step := range map[string]float64{"1h": 60, "24h": 300, "7d": 1800, "30d": 7200} {
		r := s.do("GET", "/api/v1/admin/system/metrics?range="+rng, boss, nil)
		s.expect(r, 200, "")
		if r.data()["range"] != rng || r.data()["step_seconds"] != step {
			t.Fatalf("%s: %s", rng, r.raw)
		}
	}
	for _, bad := range []string{"2h", "1H", "30d%20", "all"} {
		r := s.do("GET", "/api/v1/admin/system/metrics?range="+bad, adm, nil)
		s.expect(r, 422, "validation_failed")
		if got := detailFields(t, r); !slices.Equal(got, []string{"range"}) {
			t.Fatalf("%s: details %v", bad, got)
		}
	}
}

// The contract's AppMetricsPoint and AppMetricsCurrent fields, sorted.
//
//nolint:misspell // "signins" is the contract's spelling
var (
	appMetricsPointKeys = []string{"agent_commands_failed_per_hour", "agents_connected", "at",
		"jobs_failed_per_hour", "jobs_running", "jobs_waiting", "latency_p50_seconds", "latency_p95_seconds",
		"notifications_failed_per_hour", "oldest_waiting_seconds", "payments_failed_per_hour", "payments_succeeded_per_hour",
		"rate_limited_per_minute", "requests_per_minute", "server_errors_per_minute", "sessions_open", "signins_failed_per_hour",
		"signins_succeeded_per_hour", "traffic_rx_bytes_per_second", "traffic_tx_bytes_per_second"}
	appMetricsCurrentKeys = []string{"agents_connected", "jobs_waiting", "latency_p95_seconds", "nodes", "oldest_waiting_seconds",
		"payments_failed_24h", "requests_per_minute", "server_error_ratio", "sessions_open", "signins_failed_24h"}
)

// TestSystemAppMetricsHTTPFlow reads the application's metrics over the
// admin API: who may, the contract's AppMetrics shape without Prometheus
// and with a Prometheus that answers, and the range validation.
func TestSystemAppMetricsHTTPFlow(t *testing.T) {
	s := newStack(t)
	adm, _ := s.staffWithMFA("adm", admin.RoleAdmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")

	for _, path := range []string{"/api/v1/admin/system/app-metrics", "/api/v1/admin/system/app-metrics?range=1h"} {
		s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
		s.expect(s.do("GET", path, cust, nil), 403, "")
		s.expect(s.do("GET", path, support, nil), 403, "forbidden")
		s.expect(s.do("GET", path, adm, nil), 200, "")
	}

	// PROMETHEUS_URL is not set: 200, every figure null, no points.
	r := s.do("GET", "/api/v1/admin/system/app-metrics", adm, nil)
	m := r.data()
	if got := keys(t, m, "app metrics"); !slices.Equal(got, []string{"current", "from", "points", "prometheus", "range", "step_seconds", "to"}) {
		t.Fatalf("keys: %v", got)
	}
	if m["prometheus"] != "not_configured" || m["range"] != "24h" || m["step_seconds"] != float64(300) || len(m["points"].([]any)) != 0 {
		t.Fatalf("not configured: %s", r.raw)
	}
	checkAppMetricsCurrent(t, m["current"], true)
	for rng, step := range map[string]float64{"1h": 60, "24h": 300, "7d": 1800} {
		r := s.do("GET", "/api/v1/admin/system/app-metrics?range="+rng, adm, nil)
		s.expect(r, 200, "")
		if r.data()["range"] != rng || r.data()["step_seconds"] != step {
			t.Fatalf("%s: %s", rng, r.raw)
		}
	}
	for _, bad := range []string{"30d", "2h", "1H", "all"} {
		r := s.do("GET", "/api/v1/admin/system/app-metrics?range="+bad, adm, nil)
		s.expect(r, 422, "validation_failed")
		if got := detailFields(t, r); !slices.Equal(got, []string{"range"}) {
			t.Fatalf("%s: details %v", bad, got)
		}
	}
}

// TestSystemAppMetricsFromPrometheus points PROMETHEUS_URL at a fake
// Prometheus that answers every query with one value.
func TestSystemAppMetricsFromPrometheus(t *testing.T) {
	var asked atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		q := r.URL.Query()
		if r.URL.Path == "/api/v1/query_range" {
			start, err := strconv.ParseFloat(q.Get("start"), 64)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"status":"error","errorType":"bad_data","error":"start"}`))
				return
			}
			_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"2"]]}]}}`, int64(start))
			return
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[%s,"0.5"]}]}}`, q.Get("time"))
	}))
	defer prom.Close()
	s := newStack(t, map[string]string{"PROMETHEUS_URL": prom.URL + "/"})
	adm, _ := s.staffWithMFA("adm", admin.RoleAdmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)

	s.expect(s.do("GET", "/api/v1/admin/system/app-metrics", support, nil), 403, "forbidden")
	if n := asked.Load(); n != 0 {
		t.Fatalf("Prometheus asked %d times for a forbidden caller", n)
	}

	r := s.do("GET", "/api/v1/admin/system/app-metrics?range=1h", adm, nil)
	s.expect(r, 200, "")
	m := r.data()
	if m["prometheus"] != "ok" || m["range"] != "1h" || m["step_seconds"] != float64(60) {
		t.Fatalf("answer: %s", r.raw)
	}
	points := m["points"].([]any)
	if len(points) != 61 {
		t.Fatalf("%d points", len(points))
	}
	if got := keys(t, points[0], "point"); !slices.Equal(got, appMetricsPointKeys) {
		t.Fatalf("point keys: %v", got)
	}
	// The fake has a value at the first step only; the rest are null.
	first, second := points[0].(map[string]any), points[1].(map[string]any)
	if first["at"] != m["from"] || first["requests_per_minute"] != float64(2) || second["requests_per_minute"] != nil {
		t.Fatalf("points: %v / %v", first, second)
	}
	c := m["current"].(map[string]any)
	checkAppMetricsCurrent(t, c, false)
	// 0.5 rounds to 1 for the integer figures.
	if c["requests_per_minute"] != 0.5 || c["server_error_ratio"] != 0.5 || c["nodes"] != float64(1) || c["jobs_waiting"] != float64(1) {
		t.Fatalf("current: %v", c)
	}
}

func checkAppMetricsCurrent(t *testing.T, current any, allNull bool) {
	t.Helper()
	got := keys(t, current, "current")
	if !slices.Equal(got, appMetricsCurrentKeys) {
		t.Fatalf("current keys: %v", got)
	}
	for k, v := range current.(map[string]any) {
		if (v == nil) != allNull {
			t.Fatalf("current %s = %v", k, v)
		}
	}
}
