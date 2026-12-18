package sysinfo

import (
	"context"
	"errors"
	"math"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/migrations"
)

// Integration tests: they skip without ROUTEVPN_TEST_DATABASE_URL
// (make test-integration). dbtest's pool connects as the application role
// (routevpn_app), so every query here runs with the services' rights.

var (
	reader   = &authctx.Principal{UserID: uuid.New(), Permissions: []authctx.Permission{PermRead}}
	outsider = &authctx.Principal{UserID: uuid.New(), Permissions: []authctx.Permission{"nodes:read"}}
	release  = buildinfo.Info{Version: "v0.2.7", Commit: "0123456789abcdef0123456789abcdef01234567",
		BuildTime: "2026-12-01T10:00:00Z", GoVersion: "go1.27.5"}
)

func exec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func fixtureSampler(t *testing.T, pool *pgxpool.Pool) *Sampler {
	t.Helper()
	procFS := fstest.MapFS{}
	for _, f := range []string{"stat", "meminfo", "loadavg", "cpuinfo"} {
		procFS[f] = &fstest.MapFile{Data: fixture(t, "proc/"+f)}
	}
	return &Sampler{pool: pool, proc: procFS, osRelease: "testdata/os-release/ubuntu", diskPath: t.TempDir(),
		cpuWindow: time.Millisecond, log: logger.Discard()}
}

func newService(t *testing.T, pool *pgxpool.Pool, vk valkey.Client) *Service {
	t.Helper()
	schema, err := database.NewSchemaChecker(pool, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	return NewService(Options{Pool: pool, Valkey: vk, SchemaLatest: schema.Expected(), Build: release, Log: logger.Discard()})
}

// The sample of a minute is written once, however often the task runs in
// that minute, and the host row follows the latest reading.
func TestSamplerRecord(t *testing.T) {
	if !supported {
		t.Skip("the host is sampled on Linux only")
	}
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	s := fixtureSampler(t, pool)
	svc := newService(t, pool, nil)

	o, err := svc.Overview(ctx, reader)
	if err != nil || o.Host != nil {
		t.Fatalf("before the first sample: %+v %v", o, err)
	}

	// A process not seen for 8 days goes; one seen 6 days ago stays.
	exec(t, pool, `INSERT INTO core_processes (component, instance, version, commit, go_version, started_at, last_seen_at, goroutines) VALUES
		('worker', 'old', 'v0.1.0', '', 'go1.27.5', now() - interval '9 days', now() - interval '8 days', 1),
		('worker', 'recent', 'v0.1.0', '', 'go1.27.5', now() - interval '9 days', now() - interval '6 days', 1)`)

	r, err := s.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.CPUPercent = 42.5
	added, err := s.Record(ctx, r)
	if err != nil || !added {
		t.Fatalf("first record: %t %v", added, err)
	}
	// The same minute again (a second worker, or a retried run) adds
	// nothing; a run may straddle a minute boundary, so allow one more.
	r2 := *r
	r2.CPUPercent = 99
	r2.Kernel = "6.99.0-test"
	added2, err := s.Record(ctx, &r2)
	if err != nil {
		t.Fatal(err)
	}
	var samples int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM core_host_samples`).Scan(&samples); err != nil {
		t.Fatal(err)
	}
	if (added2 && samples != 2) || (!added2 && samples != 1) {
		t.Fatalf("samples after two records: %d (second added: %t)", samples, added2)
	}
	if !added2 {
		var cpu float64
		if err := pool.QueryRow(ctx, `SELECT cpu_percent FROM core_host_samples`).Scan(&cpu); err != nil || cpu != 42.5 {
			t.Fatalf("the minute's sample changed: %v %v", cpu, err)
		}
	}
	var instances []string
	rows, err := pool.Query(ctx, `SELECT instance FROM core_processes ORDER BY instance`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var i string
		if err := rows.Scan(&i); err != nil {
			t.Fatal(err)
		}
		instances = append(instances, i)
	}
	if rows.Err() != nil || len(instances) != 1 || instances[0] != "recent" {
		t.Fatalf("processes after the prune: %v %v", instances, rows.Err())
	}

	o, err = svc.Overview(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	h := o.Host
	if h == nil || h.Kernel != "6.99.0-test" || h.OSName == nil || *h.OSName != "Ubuntu 26.04 LTS" || h.CPUCores != 2 ||
		h.CPUModel == nil || h.MemoryTotal != 16706543616 || h.MemoryUsed != 6592962560 || h.SwapUsed != 1073741824 ||
		h.Load1 != float64(float32(0.52)) || h.DiskTotal == nil || h.DiskUsed == nil || !h.BootedAt.Equal(time.Unix(1766050000, 0)) {
		t.Fatalf("host: %+v", h)
	}
	if h.SampledAt.Second() != 0 || h.SampledAt.After(o.CheckedAt) {
		t.Fatalf("sampled_at %v, checked_at %v", h.SampledAt, o.CheckedAt)
	}

	// The periodic task does the same.
	task := s.Task()
	if task.Name != "system_sample" || task.Interval != time.Minute {
		t.Fatalf("task: %+v", task)
	}
	if err := task.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestHeartbeat(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	rss := int64(50 << 20)
	p := Process{Component: ComponentAPI, Instance: "api-1", Build: release, RSSBytes: &rss, Goroutines: 12}

	first, err := Beat(ctx, pool, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE core_processes SET last_seen_at = last_seen_at - interval '1 minute', started_at = started_at - interval '1 minute'`)
	started := first.Add(-time.Minute)
	p.Goroutines = 30
	p.RSSBytes = nil
	again, err := Beat(ctx, pool, p, &started)
	if err != nil || !again.Equal(started) {
		t.Fatalf("second beat: %v %v (want %v)", again, err, started)
	}
	var (
		version, commit, goVersion string
		buildTime                  *time.Time
		gotRSS                     *int64
		goroutines                 int
		fresh                      bool
	)
	if err := pool.QueryRow(ctx, `SELECT version, commit, build_time, go_version, memory_rss_bytes, goroutines,
		last_seen_at > now() - interval '30 seconds' FROM core_processes WHERE component = 'api' AND instance = 'api-1'`).Scan(
		&version, &commit, &buildTime, &goVersion, &gotRSS, &goroutines, &fresh); err != nil {
		t.Fatal(err)
	}
	if version != "v0.2.7" || commit != release.Commit || buildTime == nil || !buildTime.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) ||
		goVersion != "go1.27.5" || gotRSS != nil || goroutines != 30 || !fresh {
		t.Fatalf("row: %s %s %v %s %v %d %t", version, commit, buildTime, goVersion, gotRSS, goroutines, fresh)
	}
	// A restarted process of the same host name starts again.
	restarted, err := Beat(ctx, pool, Process{Component: ComponentAPI, Instance: "api-1", Build: buildinfo.Info{Version: "dev",
		Commit: "unknown", BuildTime: "unknown", GoVersion: "go1.27.5"}}, nil)
	if err != nil || !restarted.After(started) {
		t.Fatalf("restart: %v %v", restarted, err)
	}
	if err := pool.QueryRow(ctx, `SELECT commit, build_time FROM core_processes WHERE instance = 'api-1'`).Scan(&commit, &buildTime); err != nil ||
		commit != "" || buildTime != nil {
		t.Fatalf("local build: %q %v %v", commit, buildTime, err)
	}

	// The goroutine reports at once and stops with its context.
	hctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); Heartbeat(hctx, pool, ComponentWorker, release, logger.Discard()) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM core_processes WHERE component = 'worker' AND instance = $1`,
			Hostname()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no heartbeat row")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Heartbeat did not stop with its context")
	}
}

func TestOverview(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	svc := newService(t, pool, nil)

	if _, err := svc.Overview(ctx, outsider); !errors.Is(err, ErrForbidden) {
		t.Fatalf("without system:read: %v", err)
	}
	if _, err := svc.Overview(ctx, nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("without a principal: %v", err)
	}

	// Processes: fresh, stale (5 minutes), gone (25 hours).
	for _, p := range []struct{ component, instance, age string }{
		{"worker", "w-2", "0 seconds"}, {"api", "a-1", "10 seconds"}, {"worker", "w-1", "5 minutes"}, {"nodegw", "g-1", "25 hours"},
	} {
		exec(t, pool, `INSERT INTO core_processes (component, instance, version, commit, go_version, started_at, last_seen_at, goroutines)
			VALUES ($1, $2, 'v0.2.7', '', 'go1.27.5', now() - interval '1 day', now() - $3::interval, 5)`, p.component, p.instance, p.age)
	}
	// Nodes: two on 0.9.0, one on 0.10.0, one enrolled that never
	// reported, one pending and one decommissioned (both left out).
	node := func(name, status string, version *string, decommissioned bool) {
		t.Helper()
		var id uuid.UUID
		enrolledAt, admin, decomAt, reason := "now()", "'disabled'", "NULL", "NULL"
		if status == "pending" {
			enrolledAt = "NULL"
		}
		if decommissioned {
			decomAt, reason = "now()", "'retired'"
		}
		if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
			bandwidth_mbps, enrolment_status, enrolled_at, admin_state, decommissioned_at, decommission_reason)
			VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000, $2, `+enrolledAt+`, `+admin+`, `+decomAt+`, `+reason+`)
			RETURNING id`, name, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if version != nil {
			exec(t, pool, `INSERT INTO vpn_node_status (node_id, agent_version) VALUES ($1, $2)`, id, *version)
		}
	}
	v := func(s string) *string { return &s }
	node("sg-1", "enrolled", v("0.9.0"), false)
	node("sg-2", "enrolled", v("0.9.0"), false)
	node("sg-3", "enrolled", v("0.10.0"), false)
	node("sg-4", "enrolled", nil, false)
	node("sg-5", "pending", nil, false)
	node("sg-6", "enrolled", v("1.0.0"), true)

	o, err := svc.Overview(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	if o.CheckedAt.IsZero() || time.Since(o.CheckedAt).Abs() > time.Minute {
		t.Fatalf("checked_at %v", o.CheckedAt)
	}
	if o.Build.Version != "v0.2.7" || o.Build.Commit != release.Commit || o.Build.BuildTime == nil || o.Build.GoVersion != "go1.27.5" {
		t.Fatalf("build: %+v", o.Build)
	}
	if o.Host != nil || o.Valkey != nil {
		t.Fatalf("host %+v, valkey %+v", o.Host, o.Valkey)
	}
	type proc struct {
		key   string
		stale bool
	}
	var got []proc
	for _, p := range o.Processes {
		got = append(got, proc{p.Component + "/" + p.Instance, p.Stale})
	}
	want := []proc{{"api/a-1", false}, {"worker/w-1", true}, {"worker/w-2", false}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("processes: %+v", got)
	}

	d := o.Database
	if d.Version == "" || d.SizeBytes <= 0 || d.Connections < 1 || d.MaxConnections < 1 {
		t.Fatalf("database: %+v", d)
	}
	if d.SchemaLatest < 45 || d.SchemaCurrent != d.SchemaLatest {
		t.Fatalf("schema current %d, latest %d", d.SchemaCurrent, d.SchemaLatest)
	}
	if len(d.LargestTables) != largestTables {
		t.Fatalf("largest tables: %+v", d.LargestTables)
	}
	for i, tb := range d.LargestTables {
		if tb.Name == "" || tb.Bytes <= 0 || (i > 0 && tb.Bytes > d.LargestTables[i-1].Bytes) {
			t.Fatalf("largest tables: %+v", d.LargestTables)
		}
	}

	var agents []string
	for _, a := range o.Agents {
		name := "none"
		if a.Version != nil {
			name = *a.Version
		}
		agents = append(agents, name+":"+string(rune('0'+a.Nodes)))
	}
	if len(agents) != 3 || agents[0] != "0.10.0:1" || agents[1] != "0.9.0:2" || agents[2] != "none:1" {
		t.Fatalf("agents: %v", agents)
	}
}

// Valkey answers INFO and DBSIZE; a Valkey that does not answer leaves
// the overview without it instead of failing it.
func TestOverviewValkey(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	addr := os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("integration test skipped: ROUTEVPN_TEST_VALKEY_ADDR is not set")
	}
	ctx := context.Background()
	vk, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}, Password: os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD"),
		DisableCache: true})
	if err != nil {
		t.Fatal(err)
	}
	o, err := newService(t, pool, vk).Overview(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	if o.Valkey == nil || o.Valkey.Version == "" || o.Valkey.UsedMemoryBytes <= 0 || o.Valkey.ConnectedClients < 1 || o.Valkey.Keys < 0 {
		t.Fatalf("valkey: %+v", o.Valkey)
	}
	vk.Close()
	o, err = newService(t, pool, vk).Overview(ctx, reader)
	if err != nil || o.Valkey != nil {
		t.Fatalf("closed client: %+v %v", o, err)
	}
}

func TestMetrics(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	svc := newService(t, pool, nil)

	if _, err := svc.Metrics(ctx, outsider, "24h"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("without system:read: %v", err)
	}
	for _, bad := range []string{"", "2h", "30D", "1h "} {
		if _, err := svc.Metrics(ctx, reader, bad); !errors.Is(err, ErrInvalidRange) {
			t.Fatalf("range %q: %v", bad, err)
		}
	}
	// No samples: an empty series.
	m, err := svc.Metrics(ctx, reader, "1h")
	if err != nil || len(m.Points) != 0 || m.Points == nil {
		t.Fatalf("empty: %+v %v", m, err)
	}

	// Three samples in the first minutes of a whole two hours at least
	// three hours ago, one five minutes ago and one 20 days ago.
	const ins = `INSERT INTO core_host_samples (sampled_at, cpu_percent, load_1m, load_5m, load_15m, memory_used_bytes,
		memory_total_bytes, swap_used_bytes, swap_total_bytes, disk_used_bytes, disk_total_bytes)
		VALUES ($1, $2, $3, 0, 0, $4, $5, 0, 0, $6, $7)`
	var base, recent, old time.Time
	if err := pool.QueryRow(ctx, `SELECT date_bin('2 hours', now() - interval '3 hours', timestamptz '2000-01-01 00:00:00+00'),
		date_bin('1 minute', now() - interval '5 minutes', timestamptz '2000-01-01 00:00:00+00'),
		date_bin('1 minute', now() - interval '20 days', timestamptz '2000-01-01 00:00:00+00')`).Scan(&base, &recent, &old); err != nil {
		t.Fatal(err)
	}
	i64 := func(n int64) *int64 { return &n }
	exec(t, pool, ins, base, 10, 1.0, 100, 1000, i64(1), i64(10))
	exec(t, pool, ins, base.Add(time.Minute), 20, 2.0, 200, 2000, i64(2), i64(10))
	exec(t, pool, ins, base.Add(2*time.Minute), 30, 3.0, 300, 1500, nil, nil)
	exec(t, pool, ins, recent, 50, 0.5, 500, 1000, nil, nil)
	exec(t, pool, ins, old, 70, 0.7, 700, 1000, i64(5), i64(10))

	for _, c := range []struct {
		rng    string
		step   time.Duration
		points []time.Time
	}{
		{"1h", time.Minute, []time.Time{recent}},
		{"24h", 5 * time.Minute, []time.Time{base, recent.Truncate(5 * time.Minute)}},
		{"7d", 30 * time.Minute, []time.Time{base, recent.Truncate(30 * time.Minute)}},
		{"30d", 2 * time.Hour, []time.Time{old.Truncate(2 * time.Hour), base, recent.Truncate(2 * time.Hour)}},
	} {
		m, err := svc.Metrics(ctx, reader, c.rng)
		if err != nil {
			t.Fatal(err)
		}
		if m.Range.Name != c.rng || m.Range.Step != c.step || !m.From.Equal(m.From.Truncate(c.step)) ||
			m.To.Sub(m.From) < m.Range.Window || m.To.Sub(m.From) > m.Range.Window+c.step {
			t.Fatalf("%s: range %+v from %v to %v", c.rng, m.Range, m.From, m.To)
		}
		if len(m.Points) != len(c.points) {
			t.Fatalf("%s: %d points, want %d: %+v", c.rng, len(m.Points), len(c.points), m.Points)
		}
		for i, p := range m.Points {
			if !p.At.Equal(c.points[i]) {
				t.Errorf("%s: point %d at %v, want %v", c.rng, i, p.At, c.points[i])
			}
			if p.At.Equal(base) {
				// Averages, the largest total, and the latest disk measurement.
				if p.Samples != 3 || math.Abs(p.CPUPercent-20) > 1e-6 || p.MemoryUsedBytes != 200 || p.MemoryTotalBytes != 2000 ||
					math.Abs(p.Load1-2) > 1e-6 || p.DiskUsedBytes == nil || *p.DiskUsedBytes != 2 || *p.DiskTotalBytes != 10 {
					t.Errorf("%s: base bucket %+v", c.rng, p)
				}
			}
			if p.At.Equal(c.points[len(c.points)-1]) && (p.Samples != 1 || p.CPUPercent != 50 || p.DiskUsedBytes != nil) {
				t.Errorf("%s: recent bucket %+v", c.rng, p)
			}
		}
	}
}
