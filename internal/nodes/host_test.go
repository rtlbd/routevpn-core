package nodes_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

func hostBeat() nodes.HeartbeatInput {
	in := okBeat()
	in.Host = &nodes.HostMetricsInput{Load1: 0.92, Load5: 1.1, Load15: 0.87, SwapUsedBytes: 0, SwapTotalBytes: 1 << 30,
		DiskUsedBytes: 17 << 30, DiskTotalBytes: 20 << 30}
	in.System = &nodes.HostInfo{OSName: " Ubuntu 24.04.3 LTS ", KernelRelease: "6.8.0-79-generic", Architecture: "x86_64",
		CPUModel: "AMD EPYC 7543 32-Core Processor", CPUCores: 4, PanelVersion: "3.12.0", XrayVersion: "25.9.11",
		EngineBackend: " awg ", AWGVersion: "3.1.20261116"}
	return in
}

// Agents from 0.1.3 report load, swap, disk and host facts: the Core stores
// them with the heartbeat and the status, shows them, and clears the facts
// when a heartbeat no longer reports them (an older Agent again).
func TestHeartbeatStoresHostDetails(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	get := func() *nodes.Node {
		t.Helper()
		got, err := f.svc.AdminGet(f.ctx, f.boss, n.ID)
		if err != nil || got.Latest == nil {
			t.Fatalf("AdminGet: %+v %v", got, err)
		}
		return got
	}

	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.Latest.Host != nil || got.Status.System != nil {
		t.Fatalf("host details without a report: %+v %+v", got.Latest.Host, got.Status.System)
	}

	if _, err := f.svc.Heartbeat(f.ctx, id, hostBeat()); err != nil {
		t.Fatal(err)
	}
	got := get()
	h := got.Latest.Host
	if h == nil || h.Load1 < 0.919 || h.Load1 > 0.921 || h.Load5 < 1.09 || h.Load15 < 0.86 || h.SwapTotalBytes != 1<<30 ||
		h.DiskUsedBytes != 17<<30 || h.DiskTotalBytes != 20<<30 {
		t.Fatalf("host metrics: %+v", h)
	}
	want := nodes.HostInfo{OSName: "Ubuntu 24.04.3 LTS", KernelRelease: "6.8.0-79-generic", Architecture: "x86_64",
		CPUModel: "AMD EPYC 7543 32-Core Processor", CPUCores: 4, PanelVersion: "3.12.0", XrayVersion: "25.9.11",
		EngineBackend: "awg", AWGVersion: "3.1.20261116"}
	if got.Status.System == nil || *got.Status.System != want {
		t.Fatalf("host info: %+v", got.Status.System)
	}
	// The list shows them too, and the history has them per heartbeat.
	list, err := f.svc.AdminList(f.ctx, f.boss, nodes.Filter{})
	if err != nil || len(list) == 0 || list[0].Status.System == nil || list[0].Latest.Host == nil {
		t.Fatalf("list: %+v %v", list, err)
	}
	hist, err := f.svc.AdminHeartbeats(f.ctx, f.boss, n.ID, 10)
	if err != nil || len(hist) != 2 || hist[0].Host == nil || hist[1].Host != nil {
		t.Fatalf("history: %+v %v", hist, err)
	}

	// Unknown facts are left out; a heartbeat with none clears them.
	partial := hostBeat()
	partial.System = &nodes.HostInfo{Architecture: "aarch64"}
	if _, err := f.svc.Heartbeat(f.ctx, id, partial); err != nil {
		t.Fatal(err)
	}
	if s := get().Status.System; s == nil || *s != (nodes.HostInfo{Architecture: "aarch64"}) {
		t.Fatalf("partial info: %+v", s)
	}
	if f.count(`SELECT count(*) FROM vpn_node_status WHERE node_id = $1 AND os_name IS NULL AND cpu_cores IS NULL
		AND engine_backend IS NULL AND awg_version IS NULL`, n.ID) != 1 {
		t.Fatal("unknown facts not stored as NULL")
	}
	// An older Agent reports no engine backend; a newer one may report a
	// backend this Core does not know yet, which is kept as reported.
	for _, backend := range []string{"xui", "nftables-next"} {
		in := hostBeat()
		in.System.EngineBackend, in.System.AWGVersion = backend, ""
		if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
			t.Fatalf("backend %q: %v", backend, err)
		}
		if s := get().Status.System; s == nil || s.EngineBackend != backend || s.AWGVersion != "" {
			t.Fatalf("backend %q: %+v", backend, s)
		}
		if f.count(`SELECT count(*) FROM vpn_node_status WHERE node_id = $1 AND engine_backend = $2 AND awg_version IS NULL`,
			n.ID, backend) != 1 {
			t.Fatalf("backend %q not stored with a NULL awg_version", backend)
		}
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}
	if s := get().Status.System; s != nil {
		t.Fatalf("facts kept without a report: %+v", s)
	}

	// Invalid details reject the whole heartbeat.
	beats := f.count(`SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1`, n.ID)
	for name, mod := range map[string]func(*nodes.HeartbeatInput){
		"negative load":   func(in *nodes.HeartbeatInput) { in.Host.Load5 = -0.1 },
		"huge load":       func(in *nodes.HeartbeatInput) { in.Host.Load15 = nodes.MaxLoadAverage + 1 },
		"swap over total": func(in *nodes.HeartbeatInput) { in.Host.SwapUsedBytes = in.Host.SwapTotalBytes + 1 },
		"no disk":         func(in *nodes.HeartbeatInput) { in.Host.DiskTotalBytes, in.Host.DiskUsedBytes = 0, 0 },
		"disk over total": func(in *nodes.HeartbeatInput) { in.Host.DiskUsedBytes = in.Host.DiskTotalBytes + 1 },
		"disk overflow":   func(in *nodes.HeartbeatInput) { in.Host.DiskTotalBytes = 1 << 63 },
		"long text":       func(in *nodes.HeartbeatInput) { in.System.CPUModel = strings.Repeat("x", nodes.MaxHostTextRune+1) },
		"control char":    func(in *nodes.HeartbeatInput) { in.System.OSName = "Ubuntu\n24.04" },
		"long backend": func(in *nodes.HeartbeatInput) {
			in.System.EngineBackend = strings.Repeat("a", nodes.MaxHostTextRune+1)
		},
		"backend control char": func(in *nodes.HeartbeatInput) { in.System.EngineBackend = "awg\x00" },
		"awg invalid utf-8":    func(in *nodes.HeartbeatInput) { in.System.AWGVersion = "3.1\xff" },
		"awg control char":     func(in *nodes.HeartbeatInput) { in.System.AWGVersion = "3.1\t20261116" },
		"too many cores":       func(in *nodes.HeartbeatInput) { in.System.CPUCores = nodes.MaxCPUCores + 1 },
	} {
		in := hostBeat()
		mod(&in)
		if _, err := f.svc.Heartbeat(f.ctx, id, in); !errors.Is(err, nodes.ErrInvalidHeartbeat) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if f.count(`SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1`, n.ID) != beats {
		t.Fatal("rejected heartbeat was recorded")
	}
	// The bounds are accepted.
	in := hostBeat()
	in.Host.Load1, in.Host.SwapUsedBytes, in.Host.SwapTotalBytes = nodes.MaxLoadAverage, 0, 0
	in.Host.DiskUsedBytes = in.Host.DiskTotalBytes
	in.System.CPUModel, in.System.CPUCores = strings.Repeat("é", nodes.MaxHostTextRune), nodes.MaxCPUCores
	in.System.EngineBackend, in.System.AWGVersion = strings.Repeat("b", nodes.MaxHostTextRune), strings.Repeat("ৃ", nodes.MaxHostTextRune)
	if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
		t.Fatalf("bounds: %v", err)
	}
}

// The metrics series averages heartbeats over buckets and leaves out the
// buckets without any.
func TestAdminMetricsSeries(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	for range 3 {
		if _, err := f.svc.Heartbeat(f.ctx, id, hostBeat()); err != nil {
			t.Fatal(err)
		}
	}
	// Spread them: two in one minute an hour and a half ago, one 3 hours ago
	// (older Agent: no round trip, no host metrics), plus the newest now.
	if _, err := f.pool.Exec(f.ctx, `
		WITH h AS (SELECT id, row_number() OVER (ORDER BY id) AS i FROM vpn_node_heartbeats WHERE node_id = $1)
		UPDATE vpn_node_heartbeats v SET
		    received_at = date_trunc('hour', now()) - interval '90 minutes' + make_interval(secs => h.i * 10),
		    cpu_percent = h.i * 10, active_peers = h.i, round_trip_ms = 40 + h.i * 10
		FROM h WHERE v.id = h.id`, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `
		UPDATE vpn_node_heartbeats SET received_at = date_trunc('hour', now()) - interval '3 hours', round_trip_ms = NULL,
		       load_1m = NULL, load_5m = NULL, load_15m = NULL, swap_used_bytes = NULL, swap_total_bytes = NULL,
		       disk_used_bytes = NULL, disk_total_bytes = NULL
		WHERE id = (SELECT max(id) FROM vpn_node_heartbeats WHERE node_id = $1)`, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}

	s, err := f.svc.AdminMetrics(f.ctx, f.boss, n.ID, "24h")
	if err != nil {
		t.Fatal(err)
	}
	if s.Range.Step != 5*time.Minute || s.To.Sub(s.From) < 24*time.Hour || s.From.Truncate(5*time.Minute) != s.From {
		t.Fatalf("window: %+v %v %v", s.Range, s.From, s.To)
	}
	if len(s.Points) != 3 {
		t.Fatalf("points: %+v", s.Points)
	}
	old, pair, now := s.Points[0], s.Points[1], s.Points[2]
	if old.Samples != 1 || old.RoundTripMs != nil || old.Load1 != nil || old.DiskUsedBytes != nil {
		t.Fatalf("older Agent's bucket: %+v", old)
	}
	if pair.Samples != 2 || pair.CPUPercent != 15 || pair.ActivePeers != 1.5 || pair.RoundTripMs == nil || *pair.RoundTripMs != 55 ||
		pair.Load1 == nil || *pair.Load1 < 0.91 || pair.DiskUsedBytes == nil || *pair.DiskUsedBytes != 17<<30 {
		t.Fatalf("averaged bucket: %+v", pair)
	}
	if !old.At.Before(pair.At) || !pair.At.Before(now.At) || pair.At.Truncate(5*time.Minute) != pair.At {
		t.Fatalf("order: %v %v %v", old.At, pair.At, now.At)
	}
	// One hour sees only the newest heartbeat.
	if s, err := f.svc.AdminMetrics(f.ctx, f.boss, n.ID, "1h"); err != nil || len(s.Points) != 1 || s.Range.Step != time.Minute {
		t.Fatalf("1h: %+v %v", s, err)
	}
	if s, err := f.svc.AdminMetrics(f.ctx, f.boss, n.ID, "7d"); err != nil || len(s.Points) != 3 || s.Range.Step != 30*time.Minute {
		t.Fatalf("7d: %+v %v", s, err)
	}

	if _, err := f.svc.AdminMetrics(f.ctx, f.boss, n.ID, "2d"); err == nil || errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("unknown range: %v", err)
	}
	if _, err := f.svc.AdminMetrics(f.ctx, f.boss, uuid.New(), "24h"); !errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	if _, err := f.svc.AdminMetrics(f.ctx, &authctx.Principal{UserID: uuid.New()}, n.ID, "24h"); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("no permission: %v", err)
	}
	if _, err := f.svc.AdminMetrics(f.ctx, f.support, n.ID, "24h"); err != nil {
		t.Fatalf("support may read: %v", err)
	}
}
