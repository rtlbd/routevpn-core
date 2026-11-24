package telemetry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/routetechnologies/routevpn-core/internal/platform/buildinfo"
)

func TestRegistryExposesBuildInfoAndRuntime(t *testing.T) {
	reg := NewRegistry("api", buildinfo.Info{Version: "v9", Commit: "abc", GoVersion: "go1.x"})
	srv := httptest.NewServer(Handler(reg))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	body := string(b)
	for _, want := range []string{
		`routevpn_build_info{commit="abc",component="api",go_version="go1.x",version="v9"} 1`,
		"go_goroutines",
		"process_",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output missing %q", want)
		}
	}
}

func TestHTTPMetrics(t *testing.T) {
	reg := NewRegistry("api", buildinfo.Info{})
	m := NewHTTPMetrics(reg, "public")
	done := m.Start()
	if v := testutil.ToFloat64(m.inFlight); v != 1 {
		t.Fatalf("in flight = %v", v)
	}
	done(http.MethodGet, "/api/v1/things/{id}", 404, 12*time.Millisecond)
	m.Start()("BREW", "unmatched", 405, time.Millisecond)
	if v := testutil.ToFloat64(m.inFlight); v != 0 {
		t.Fatalf("in flight after done = %v", v)
	}
	if v := testutil.ToFloat64(m.requests.WithLabelValues("GET", "/api/v1/things/{id}", "404")); v != 1 {
		t.Errorf("requests_total = %v", v)
	}
	if v := testutil.ToFloat64(m.requests.WithLabelValues("OTHER", "unmatched", "405")); v != 1 {
		t.Errorf("unknown methods must collapse to OTHER, got %v", v)
	}
}

func TestPoolCollectorLintsCleanly(t *testing.T) {
	// A pool that never connects is enough to exercise Describe/Collect.
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	reg := NewRegistry("api", buildinfo.Info{})
	RegisterPoolCollector(reg, pool)
	n, err := testutil.GatherAndCount(reg, "routevpn_db_pool_max_connections")
	if err != nil || n != 1 {
		t.Fatalf("count=%d err=%v", n, err)
	}
	problems, err := testutil.GatherAndLint(reg)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		if strings.HasPrefix(p.Metric, "routevpn_") {
			t.Errorf("lint: %s: %s", p.Metric, p.Text)
		}
	}
}
