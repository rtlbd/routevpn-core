package sysinfo

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseStat(t *testing.T) {
	cpu, booted, err := ParseStat(fixture(t, "proc/stat"))
	if err != nil {
		t.Fatal(err)
	}
	// user+nice+system+idle+iowait+irq+softirq+steal; guest is in user.
	if cpu != (CPUTimes{Total: 60377929, Idle: 46845166}) {
		t.Fatalf("cpu = %+v", cpu)
	}
	if !booted.Equal(time.Unix(1766050000, 0)) || booted.Location() != time.UTC {
		t.Fatalf("booted = %v", booted)
	}
	for name, in := range map[string]string{
		"empty":         "",
		"no btime":      "cpu  1 2 3 4\n",
		"no cpu":        "btime 1766050000\n",
		"short cpu":     "cpu  1 2 3\nbtime 1\n",
		"bad number":    "cpu  1 2 x 4\nbtime 1\n",
		"bad btime":     "cpu  1 2 3 4\nbtime -5\n",
		"btime garbage": "cpu  1 2 3 4\nbtime 1 2\n",
	} {
		if _, _, err := ParseStat([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Old kernels have only four fields.
	if cpu, _, err := ParseStat([]byte("cpu 10 0 10 80\nbtime 1\n")); err != nil || cpu != (CPUTimes{Total: 100, Idle: 80}) {
		t.Fatalf("four fields: %+v %v", cpu, err)
	}
}

func TestBusyPercent(t *testing.T) {
	for _, c := range []struct {
		name          string
		before, after CPUTimes
		want          float64
	}{
		{"quarter busy", CPUTimes{Total: 1000, Idle: 800}, CPUTimes{Total: 1400, Idle: 1100}, 25},
		{"all busy", CPUTimes{Total: 1000, Idle: 800}, CPUTimes{Total: 1100, Idle: 800}, 100},
		{"all idle", CPUTimes{Total: 1000, Idle: 800}, CPUTimes{Total: 1100, Idle: 900}, 0},
		{"no time passed", CPUTimes{Total: 1000, Idle: 800}, CPUTimes{Total: 1000, Idle: 800}, 0},
		{"counter went back", CPUTimes{Total: 1000, Idle: 800}, CPUTimes{Total: 900, Idle: 700}, 0},
		{"idle went back", CPUTimes{Total: 1000, Idle: 800}, CPUTimes{Total: 1100, Idle: 700}, 100},
		{"more idle than time", CPUTimes{Total: 1000, Idle: 800}, CPUTimes{Total: 1100, Idle: 1000}, 0},
	} {
		if got := BusyPercent(c.before, c.after); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestParseMeminfo(t *testing.T) {
	m, err := ParseMeminfo(fixture(t, "proc/meminfo"))
	if err != nil {
		t.Fatal(err)
	}
	if m != (Memory{TotalBytes: 16706543616, AvailableBytes: 9876544 * 1024, SwapTotalBytes: 4294963200, SwapFreeBytes: 3145724 * 1024}) {
		t.Fatalf("memory = %+v", m)
	}
	if m.UsedBytes() != 6592962560 || m.SwapUsedBytes() != 1073741824 {
		t.Fatalf("used %d, swap used %d", m.UsedBytes(), m.SwapUsedBytes())
	}
	// Without MemAvailable: free + buffers + cached.
	old, err := ParseMeminfo(fixture(t, "proc-arm/meminfo"))
	if err != nil || old.AvailableBytes != 400*1024 || old.UsedBytes() != 600*1024 || old.SwapUsedBytes() != 0 {
		t.Fatalf("old kernel: %+v %v", old, err)
	}
	// Figures that do not add up are clamped, never negative.
	odd, err := ParseMeminfo([]byte("MemTotal: 100 kB\nMemAvailable: 200 kB\nSwapTotal: 10 kB\nSwapFree: 20 kB\n"))
	if err != nil || odd.UsedBytes() != 0 || odd.SwapUsedBytes() != 0 || odd.AvailableBytes != odd.TotalBytes {
		t.Fatalf("odd: %+v %v", odd, err)
	}
	for _, in := range []string{"", "MemFree: 1 kB\n", "MemTotal: 0 kB\n", "MemTotal: x kB\n"} {
		if _, err := ParseMeminfo([]byte(in)); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestParseLoadavg(t *testing.T) {
	l, err := ParseLoadavg(fixture(t, "proc/loadavg"))
	if err != nil || l != (Load{One: 0.52, Five: 0.58, Fifteen: 0.59}) {
		t.Fatalf("load = %+v %v", l, err)
	}
	for _, in := range []string{"", "0.1 0.2", "0.1 x 0.3", "-1 0 0", "NaN 0 0", "Inf 0 0"} {
		if _, err := ParseLoadavg([]byte(in)); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestParseCPUInfo(t *testing.T) {
	if got := ParseCPUInfo(fixture(t, "proc/cpuinfo")); got != (CPUInfo{Model: "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz", Cores: 2}) {
		t.Fatalf("x86: %+v", got)
	}
	// ARM: no model name; Model is preferred to Hardware.
	if got := ParseCPUInfo(fixture(t, "proc-arm/cpuinfo")); got != (CPUInfo{Model: "Raspberry Pi 4 Model B Rev 1.4", Cores: 4}) {
		t.Fatalf("arm: %+v", got)
	}
	if got := ParseCPUInfo(nil); got != (CPUInfo{}) {
		t.Fatalf("empty: %+v", got)
	}
}

func TestParseOSRelease(t *testing.T) {
	for file, want := range map[string]string{
		"ubuntu":               "Ubuntu 26.04 LTS",
		"debian-single-quoted": "Debian GNU/Linux 13 (trixie)",
		"escaped":              `Acme "Edge" Linux $1 \ 2`,
		"name-only":            "Alpine",
		"empty":                "",
	} {
		if got := ParseOSRelease(fixture(t, "os-release/"+file)); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
	// Control characters are dropped; the name is bounded.
	long := make([]byte, 0, 300)
	for range 300 {
		long = append(long, 'a')
	}
	if got := ParseOSRelease([]byte("PRETTY_NAME=\"a\x1b[31mb\"\n")); got != "a[31mb" {
		t.Errorf("control characters: %q", got)
	}
	if got := ParseOSRelease(append([]byte("PRETTY_NAME="), long...)); len(got) != 200 {
		t.Errorf("long name: %d characters", len(got))
	}
}

func TestParseStatmRSS(t *testing.T) {
	if n, err := ParseStatmRSS(fixture(t, "statm"), 4096); err != nil || n != 8388608 {
		t.Fatalf("rss = %d %v", n, err)
	}
	for _, in := range []string{"", "1", "1 x", "1 -2"} {
		if _, err := ParseStatmRSS([]byte(in), 4096); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	if _, err := ParseStatmRSS([]byte("1 2"), 0); err == nil {
		t.Error("page size 0 accepted")
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.10.0", "1.9.9", 1},
		{"0.2.0", "0.10.0", -1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0-rc.2", "1.0.0-rc.1", 1},
		{"junk", "0.0.1", -1},
		{"1.2", "1.2.0", -1},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
		if got := CompareVersions(c.b, c.a); got != -c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.b, c.a, got, -c.want)
		}
	}
	ptr := func(s string) *string { return &s }
	list := []AgentVersion{{nil, 1}, {ptr("0.9.0"), 2}, {ptr("0.10.0"), 3}, {ptr("0.10.0-rc.1"), 4}}
	SortAgentVersions(list)
	var got []string
	for _, a := range list {
		if a.Version == nil {
			got = append(got, "none")
		} else {
			got = append(got, *a.Version)
		}
	}
	if want := []string{"0.10.0", "0.10.0-rc.1", "0.9.0", "none"}; len(got) != 4 || got[0] != want[0] || got[1] != want[1] ||
		got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("sorted: %v", got)
	}
}

func TestParseValkeyInfo(t *testing.T) {
	const info = "# Server\r\nredis_version:7.2.4\r\nvalkey_version:9.2.1\r\nos:Linux\r\n\r\n# Clients\r\nconnected_clients:7\r\n\r\n" +
		"# Memory\r\nused_memory:1234567\r\nused_memory_human:1.18M\r\nmaxmemory:268435456\r\n"
	v, err := ParseValkeyInfo(info)
	if err != nil || v.Version != "9.2.1" || v.UsedMemoryBytes != 1234567 || v.MaxMemoryBytes == nil ||
		*v.MaxMemoryBytes != 268435456 || v.ConnectedClients != 7 {
		t.Fatalf("info: %+v %v", v, err)
	}
	// Redis-compatible servers without valkey_version; no memory limit.
	v, err = ParseValkeyInfo("redis_version:7.2.4\nused_memory:10\nmaxmemory:0\nconnected_clients:1\n")
	if err != nil || v.Version != "7.2.4" || v.MaxMemoryBytes != nil {
		t.Fatalf("redis: %+v %v", v, err)
	}
	for _, in := range []string{"", "used_memory:10\n", "valkey_version:9\nused_memory:x\n"} {
		if _, err := ParseValkeyInfo(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestBuildOf(t *testing.T) {
	b := BuildOf(buildinfo.Info{Version: "v0.2.7", Commit: "0123456789abcdef0123456789abcdef01234567",
		BuildTime: "2026-12-01T10:00:00+06:00", GoVersion: "go1.27.5"})
	if b.Version != "v0.2.7" || b.Commit != "0123456789abcdef0123456789abcdef01234567" || b.GoVersion != "go1.27.5" ||
		b.BuildTime == nil || !b.BuildTime.Equal(time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)) || b.BuildTime.Location() != time.UTC {
		t.Fatalf("release build: %+v", b)
	}
	// A local build: buildinfo says "unknown".
	b = BuildOf(buildinfo.Info{Version: "dev", Commit: "unknown", BuildTime: "unknown", GoVersion: "go1.27.5"})
	if b.Version != "dev" || b.Commit != "" || b.BuildTime != nil {
		t.Fatalf("local build: %+v", b)
	}
	if b := BuildOf(buildinfo.Info{}); b.Version != "unknown" || b.GoVersion != "unknown" {
		t.Fatalf("empty build: %+v", b)
	}
}

// The sampler reads the fixtures (Linux only: uname and statfs are real).
func TestSamplerRead(t *testing.T) {
	if !supported {
		t.Skip("the host is sampled on Linux only")
	}
	procFS := fstest.MapFS{}
	for _, f := range []string{"stat", "meminfo", "loadavg", "cpuinfo"} {
		procFS[f] = &fstest.MapFile{Data: fixture(t, "proc/"+f)}
	}
	disk := t.TempDir()
	s := &Sampler{proc: procFS, osRelease: filepath.Join("testdata", "os-release", "ubuntu"), diskPath: disk,
		cpuWindow: time.Millisecond, log: logger.Discard()}
	r, err := s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The same /proc/stat twice: no time passed.
	if r.CPUPercent != 0 || !r.BootedAt.Equal(time.Unix(1766050000, 0)) || r.CPUCores != 2 || r.CPUModel == nil ||
		*r.CPUModel != "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz" || r.OSName == nil || *r.OSName != "Ubuntu 26.04 LTS" ||
		r.Load.One != 0.52 || r.Memory.TotalBytes != 16706543616 {
		t.Fatalf("reading: %+v", r)
	}
	if r.Kernel == "" || r.Kernel == "unknown" || r.Architecture == "" {
		t.Fatalf("uname: %q %q", r.Kernel, r.Architecture)
	}
	if r.DiskUsedBytes == nil || r.DiskTotalBytes == nil || *r.DiskTotalBytes <= 0 || *r.DiskUsedBytes > *r.DiskTotalBytes {
		t.Fatalf("disk: %v %v", r.DiskUsedBytes, r.DiskTotalBytes)
	}

	// Missing os-release, disk path and cpuinfo: empty figures, no error.
	delete(procFS, "cpuinfo")
	s.osRelease = filepath.Join(disk, "no-such-file")
	s.diskPath = filepath.Join(disk, "no-such-dir")
	r, err = s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.OSName != nil || r.DiskUsedBytes != nil || r.DiskTotalBytes != nil || r.CPUModel != nil || r.CPUCores < 1 {
		t.Fatalf("missing files: %+v", r)
	}

	// /proc/meminfo is required.
	delete(procFS, "meminfo")
	if _, err := s.Read(context.Background()); err == nil {
		t.Fatal("read without /proc/meminfo")
	}
	// A cancelled context stops the wait between the two reads.
	s.cpuWindow = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Read(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

// The real /proc of the test machine parses (Linux only).
func TestSamplerReadsThisMachine(t *testing.T) {
	if !supported {
		t.Skip("the host is sampled on Linux only")
	}
	s := &Sampler{proc: os.DirFS("/proc"), osRelease: "/etc/os-release", diskPath: "/", cpuWindow: 50 * time.Millisecond,
		log: logger.Discard()}
	r, err := s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Memory.TotalBytes <= 0 || r.CPUCores < 1 || r.CPUPercent < 0 || r.CPUPercent > 100 || r.BootedAt.IsZero() {
		t.Fatalf("reading: %+v", r)
	}
	if rss := selfRSS(); rss == nil || *rss <= 0 {
		t.Fatalf("rss: %v", rss)
	}
}
