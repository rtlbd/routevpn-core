package sysinfo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/promquery"
)

var (
	appReader = &authctx.Principal{Permissions: []authctx.Permission{PermRead}}
	// appNow is 10:00:30 UTC: the 1h range starts at 09:00:00.
	appNow = time.Date(2026, 12, 19, 10, 0, 30, 0, time.UTC)
)

// syncBuffer is a log sink for concurrent writers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// fakeProm answers the fixed queries by figure name: answer returns the
// HTTP status and body for a figure ("current:<name>" or "series:<name>").
type fakeProm struct {
	exprs   map[string]string // expression -> "kind:name"
	answer  func(figure string, r *http.Request) (int, string)
	mu      sync.Mutex
	seen    map[string]int
	params  []string
	unknown []string
}

func newFakeProm(t *testing.T, w string, answer func(figure string, r *http.Request) (int, string)) *fakeProm {
	f := &fakeProm{exprs: map[string]string{}, answer: answer, seen: map[string]int{}}
	for _, q := range seriesQueries() {
		f.exprs["range "+q.expr(w)] = "series:" + q.name
	}
	for _, q := range currentQueries() {
		f.exprs["instant "+q.expr] = "current:" + q.name
	}
	return f
}

func (f *fakeProm) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	kind := "instant"
	if r.URL.Path == "/api/v1/query_range" {
		kind = "range"
	}
	q := r.URL.Query()
	figure, ok := f.exprs[kind+" "+q.Get("query")]
	f.mu.Lock()
	if !ok {
		f.unknown = append(f.unknown, kind+" "+q.Get("query"))
	}
	f.seen[figure]++
	if kind == "range" {
		f.params = append(f.params, q.Get("start")+"|"+q.Get("end")+"|"+q.Get("step"))
	} else {
		f.params = append(f.params, q.Get("time"))
	}
	f.mu.Unlock()
	status, body := f.answer(figure, r)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func vector(v string) string {
	return `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1797674430,"` + v + `"]}]}}`
}

const empty = `{"status":"success","data":{"resultType":"vector","result":[]}}`
const emptyMatrix = `{"status":"success","data":{"resultType":"matrix","result":[]}}`

func matrix(values map[int64]string) string {
	pairs := make([]string, 0, len(values))
	for _, ts := range slices.Sorted(maps.Keys(values)) {
		pairs = append(pairs, fmt.Sprintf(`[%d,"%s"]`, ts, values[ts]))
	}
	return `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[` + strings.Join(pairs, ",") + `]}]}}`
}

func newAppService(t *testing.T, url string, log *slog.Logger) *Service {
	t.Helper()
	o := Options{Log: log, Now: func() time.Time { return appNow }}
	if url != "" {
		c, err := promquery.New(promquery.Options{BaseURL: url})
		if err != nil {
			t.Fatal(err)
		}
		o.Prometheus = c
	}
	return NewService(o)
}

func TestAppMetricsRanges(t *testing.T) {
	want := map[string][2]time.Duration{"1h": {time.Hour, time.Minute}, "24h": {24 * time.Hour, 5 * time.Minute},
		"7d": {7 * 24 * time.Hour, 30 * time.Minute}}
	for name, w := range want {
		r, ok := AppRangeByName(name)
		if !ok || r.Window != w[0] || r.Step != w[1] {
			t.Fatalf("%s: %+v", name, r)
		}
		if steps := int(r.Window/r.Step) + 1; steps > 361 {
			t.Fatalf("%s: %d points", name, steps)
		}
	}
	svc := newAppService(t, "", nil)
	for _, bad := range []string{"", "30d", "2h", "1H", "24h "} {
		if _, err := svc.AppMetrics(context.Background(), appReader, bad); !errors.Is(err, ErrInvalidRange) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestAppMetricsForbidden(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	svc := newAppService(t, srv.URL, nil)
	other := &authctx.Principal{Permissions: []authctx.Permission{"users:read", "nodes:read"}}
	for _, p := range []*authctx.Principal{nil, {}, other} {
		if _, err := svc.AppMetrics(context.Background(), p, "24h"); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%+v: %v", p, err)
		}
	}
	// Permission is checked before the range.
	if _, err := svc.AppMetrics(context.Background(), other, "bogus"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("bogus range: %v", err)
	}
	if hits != 0 {
		t.Fatalf("Prometheus asked %d times for a forbidden caller", hits)
	}
}

func TestAppMetricsNotConfigured(t *testing.T) {
	m, err := newAppService(t, "", nil).AppMetrics(context.Background(), appReader, "24h")
	if err != nil {
		t.Fatal(err)
	}
	if m.Prometheus != PrometheusNotConfigured || len(m.Points) != 0 || m.Points == nil || m.Current != (AppMetricsCurrent{}) {
		t.Fatalf("not configured: %+v", m)
	}
	// 10:00:30 - 24h = 09:00:30 the day before, floored to 5 minutes.
	if want := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC); !m.From.Equal(want) || !m.To.Equal(appNow) || m.Range.Name != "24h" {
		t.Fatalf("window: %v - %v", m.From, m.To)
	}
}

func TestAppMetricsOK(t *testing.T) {
	from := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC).Unix()
	logs := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	fake := newFakeProm(t, "300s", func(figure string, _ *http.Request) (int, string) {
		switch figure {
		case "series:requests_per_minute":
			// Gaps at steps 3 and 4, NaN at 5, a value off the grid,
			// and float noise.
			v := map[int64]string{}
			for i := int64(0); i <= 60; i++ {
				if i != 3 && i != 4 {
					v[from+i*60] = strconv.FormatFloat(float64(i)+0.123456, 'f', -1, 64)
				}
			}
			v[from+5*60] = "NaN"
			v[from+90] = "99"
			v[from+61*60] = "99"
			return 200, matrix(v)
		case "series:latency_p95_seconds":
			return 200, matrix(map[int64]string{from: "0.0123456", from + 60: "+Inf", from + 120: "-0.0000001"})
		case "series:jobs_failed_per_hour":
			// A Prometheus-side failure of one query.
			return 422, `{"status":"error","errorType":"execution","error":"found duplicate series"}`
		case "series:jobs_waiting":
			return 200, matrix(map[int64]string{from + 60*60: "4"})
		case "current:requests_per_minute":
			return 200, vector("30.000000000000004")
		case "current:server_error_ratio":
			return 200, vector("0.25")
		case "current:latency_p95_seconds":
			return 200, vector("NaN")
		case "current:jobs_waiting":
			return 200, vector("2.6")
		case "current:nodes":
			return 200, vector("3")
		case "current:oldest_waiting_seconds":
			return 400, `{"status":"error","errorType":"bad_data","error":"parse error"}`
		case "current:" + figSignInsFailed24h:
			return 200, vector("0")
		}
		if strings.HasPrefix(figure, "series:") {
			return 200, emptyMatrix
		}
		return 200, empty
	})
	srv := httptest.NewServer(fake)
	defer srv.Close()

	m, err := newAppService(t, srv.URL, log).AppMetrics(context.Background(), appReader, "1h")
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.unknown) != 0 {
		t.Fatalf("unexpected queries: %v", fake.unknown)
	}
	if len(fake.seen) != len(seriesQueries())+len(currentQueries()) {
		t.Fatalf("queries run: %v", fake.seen)
	}
	for figure, n := range fake.seen {
		if n != 1 {
			t.Fatalf("%s asked %d times", figure, n)
		}
	}
	for _, p := range fake.params {
		if p != "1797670800.000|1797674430.000|60" && p != "1797674430.000" {
			t.Fatalf("parameters %q", p)
		}
	}

	if m.Prometheus != PrometheusOK || m.Range.Name != "1h" || m.From.Unix() != from || !m.To.Equal(appNow) {
		t.Fatalf("answer: %s %s %v %v", m.Prometheus, m.Range.Name, m.From, m.To)
	}
	if len(m.Points) != 61 {
		t.Fatalf("%d points", len(m.Points))
	}
	for i, p := range m.Points {
		if p.At.Unix() != from+int64(i)*60 || p.At.Location() != time.UTC {
			t.Fatalf("point %d at %v", i, p.At)
		}
		switch i {
		case 3, 4, 5:
			if p.RequestsPerMinute != nil {
				t.Fatalf("point %d: gap filled with %v", i, *p.RequestsPerMinute)
			}
		default:
			if want := float64(i) + 0.123; p.RequestsPerMinute == nil || *p.RequestsPerMinute != want {
				t.Fatalf("point %d: requests %v, want %v", i, p.RequestsPerMinute, want)
			}
		}
		if p.JobsFailedPerHour != nil || p.ServerErrorsPerMinute != nil || p.NotificationsFailedPerHour != nil {
			t.Fatalf("point %d: values from nowhere: %+v", i, p)
		}
		if (i == 60) != (p.JobsWaiting != nil) {
			t.Fatalf("point %d: jobs waiting %v", i, p.JobsWaiting)
		}
	}
	if l := m.Points[0].LatencyP95Seconds; l == nil || *l != 0.0123 {
		t.Fatalf("latency rounded to %v", l)
	}
	if m.Points[1].LatencyP95Seconds != nil {
		t.Fatal("+Inf kept")
	}
	if l := m.Points[2].LatencyP95Seconds; l == nil || *l != 0 {
		t.Fatalf("negative noise: %v", l)
	}
	if *m.Points[60].JobsWaiting != 4 {
		t.Fatalf("jobs waiting: %v", *m.Points[60].JobsWaiting)
	}

	c := m.Current
	if c.RequestsPerMinute == nil || *c.RequestsPerMinute != 30 {
		t.Fatalf("requests: %v", c.RequestsPerMinute)
	}
	if c.ServerErrorRatio == nil || *c.ServerErrorRatio != 0.25 {
		t.Fatalf("ratio: %v", c.ServerErrorRatio)
	}
	if c.LatencyP95Seconds != nil || c.OldestWaitingSeconds != nil || c.AgentsConnected != nil || c.PaymentsFailed24h != nil {
		t.Fatalf("figures from nowhere: %+v", c)
	}
	if c.JobsWaiting == nil || *c.JobsWaiting != 3 || c.Nodes == nil || *c.Nodes != 3 || c.SigninsFailed24h == nil || *c.SigninsFailed24h != 0 {
		t.Fatalf("integers: %+v", c)
	}

	out := logs.String()
	for _, want := range []string{"figure=jobs_failed_per_hour", "figure=oldest_waiting_seconds", "level=WARN"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "unreachable") {
		t.Fatalf("query errors logged as unreachable:\n%s", out)
	}
}

func TestAppMetricsRateWindow(t *testing.T) {
	// 7d: 30-minute steps, so the rate window is 30 minutes; 337 points.
	var mu sync.Mutex
	queries := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries[r.URL.Query().Get("query")] = true
		mu.Unlock()
		if r.URL.Path == "/api/v1/query_range" {
			_, _ = w.Write([]byte(emptyMatrix))
			return
		}
		_, _ = w.Write([]byte(empty))
	}))
	defer srv.Close()
	m, err := newAppService(t, srv.URL, nil).AppMetrics(context.Background(), appReader, "7d")
	if err != nil {
		t.Fatal(err)
	}
	if m.Prometheus != PrometheusOK || len(m.Points) != 337 || m.Points[0].RequestsPerMinute != nil {
		t.Fatalf("7d: %s %d", m.Prometheus, len(m.Points))
	}
	for _, q := range seriesQueries() {
		if !queries[q.expr("1800s")] {
			t.Fatalf("%s not asked with the 30-minute window", q.name)
		}
	}
	if !queries[`sum(rate(routevpn_http_requests_total{job="routevpn-api",server="public"}[300s])) * 60`] {
		t.Fatal("current requests not over 5 minutes")
	}
}

func TestAppMetricsUnreachable(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	release := make(chan struct{})
	defer close(release)
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer slow.Close()

	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("Service Unavailable"))
	}))
	defer down.Close()

	// Prometheus answers some queries and then stops answering: the whole
	// answer is unreachable, never half-filled.
	var n sync.Mutex
	count := 0
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Lock()
		count++
		c := count
		n.Unlock()
		if c > 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.URL.Path == "/api/v1/query_range" {
			_, _ = w.Write([]byte(emptyMatrix))
			return
		}
		_, _ = w.Write([]byte(vector("1")))
	}))
	defer flaky.Close()

	for name, url := range map[string]string{"closed": closed.URL, "timeout": slow.URL, "503": down.URL, "flaky": flaky.URL} {
		t.Run(name, func(t *testing.T) {
			c, err := promquery.New(promquery.Options{BaseURL: url})
			if err != nil {
				t.Fatal(err)
			}
			svc := NewService(Options{Prometheus: c, PrometheusTimeout: 300 * time.Millisecond, Now: func() time.Time { return appNow }})
			start := time.Now()
			m, err := svc.AppMetrics(context.Background(), appReader, "24h")
			if err != nil {
				t.Fatal(err)
			}
			if d := time.Since(start); d > 3*time.Second {
				t.Fatalf("took %v", d)
			}
			if m.Prometheus != PrometheusUnreachable || len(m.Points) != 0 || m.Points == nil || m.Current != (AppMetricsCurrent{}) {
				t.Fatalf("answer: %+v", m)
			}
			if m.Range.Name != "24h" || m.From.IsZero() || !m.To.Equal(appNow) {
				t.Fatalf("window: %+v", m)
			}
		})
	}
}

func TestAppMetricsCallerGone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(empty)) }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newAppService(t, srv.URL, nil).AppMetrics(ctx, appReader, "1h"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller: %v", err)
	}
}

func TestRoundFigure(t *testing.T) {
	for in, want := range map[float64]float64{
		0: 0, 0.1 + 0.2: 0.3, 12.3456789: 12.346, 1234567.891234: 1234567.891, 0.004234: 0.00423, 0.98765: 0.988,
		0.00012345: 0.000123, 1: 1, 59.9999999: 60,
	} {
		if got := roundFigure(in); got != want {
			t.Errorf("roundFigure(%v) = %v, want %v", in, got, want)
		}
	}
}
