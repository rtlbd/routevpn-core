package api

import (
	"context"
	"slices"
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
