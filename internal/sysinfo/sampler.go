package sysinfo

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// HostReading is one reading of the server the worker runs on. In a
// container /proc shows the host's CPU, memory and load.
type HostReading struct {
	// OSName is nil when the os-release file is not mounted.
	OSName       *string
	Kernel       string
	Architecture string
	// CPUModel is nil when /proc/cpuinfo names none.
	CPUModel   *string
	CPUCores   int
	BootedAt   time.Time
	CPUPercent float64
	Load       Load
	Memory     Memory
	// DiskUsedBytes and DiskTotalBytes are nil when the disk path does not
	// exist.
	DiskUsedBytes  *int64
	DiskTotalBytes *int64
}

// Sampler reads the host and records it (the worker's system_sample task).
type Sampler struct {
	pool      *pgxpool.Pool
	proc      fs.FS
	osRelease string
	diskPath  string
	cpuWindow time.Duration
	log       *slog.Logger
}

// NewSampler returns the sampler of the worker.
func NewSampler(pool *pgxpool.Pool, cfg config.SystemConfig, log *slog.Logger) *Sampler {
	return &Sampler{pool: pool, proc: os.DirFS("/proc"), osRelease: cfg.OSReleasePath, diskPath: cfg.DiskPath,
		cpuWindow: cpuWindow, log: log}
}

// Read reads the host: /proc/stat twice, cpuWindow apart, for the CPU
// share, then memory, load, CPU model, uname, os-release and the disk.
func (s *Sampler) Read(ctx context.Context) (*HostReading, error) {
	if !supported {
		return nil, fmt.Errorf("sysinfo: sampling the host on %s: %w", runtime.GOOS, errors.ErrUnsupported)
	}
	before, booted, err := s.stat()
	if err != nil {
		return nil, err
	}
	t := time.NewTimer(s.cpuWindow)
	select {
	case <-ctx.Done():
		t.Stop()
		return nil, ctx.Err()
	case <-t.C:
	}
	after, _, err := s.stat()
	if err != nil {
		return nil, err
	}
	r := &HostReading{BootedAt: booted, CPUPercent: BusyPercent(before, after)}

	b, err := fs.ReadFile(s.proc, "meminfo")
	if err != nil {
		return nil, fmt.Errorf("sysinfo: read /proc/meminfo: %w", err)
	}
	if r.Memory, err = ParseMeminfo(b); err != nil {
		return nil, err
	}
	if b, err = fs.ReadFile(s.proc, "loadavg"); err != nil {
		return nil, fmt.Errorf("sysinfo: read /proc/loadavg: %w", err)
	}
	if r.Load, err = ParseLoadavg(b); err != nil {
		return nil, err
	}
	// The CPU model is optional; the count falls back to this process's
	// view.
	var cpu CPUInfo
	if b, err := fs.ReadFile(s.proc, "cpuinfo"); err == nil {
		cpu = ParseCPUInfo(b)
	}
	if cpu.Model != "" {
		r.CPUModel = &cpu.Model
	}
	r.CPUCores = cpu.Cores
	if r.CPUCores < 1 {
		r.CPUCores = runtime.NumCPU()
	}
	r.CPUCores = min(max(r.CPUCores, 1), 4096)

	release, machine, err := uname()
	if err != nil {
		return nil, fmt.Errorf("sysinfo: uname: %w", err)
	}
	r.Kernel = orUnknown(cleanText(release, 200))
	r.Architecture = cleanText(machine, 64)
	if r.Architecture == "" {
		r.Architecture = runtime.GOARCH
	}
	r.OSName = s.osName(ctx)
	r.DiskUsedBytes, r.DiskTotalBytes = s.disk(ctx)
	return r, nil
}

func (s *Sampler) stat() (CPUTimes, time.Time, error) {
	b, err := fs.ReadFile(s.proc, "stat")
	if err != nil {
		return CPUTimes{}, time.Time{}, fmt.Errorf("sysinfo: read /proc/stat: %w", err)
	}
	return ParseStat(b)
}

// osName reads PRETTY_NAME from the os-release file; nil when the file is
// missing (not mounted) or names nothing.
func (s *Sampler) osName(ctx context.Context) *string {
	if s.osRelease == "" {
		return nil
	}
	b, err := os.ReadFile(s.osRelease)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.log.WarnContext(ctx, "cannot read the host's os-release", slog.String("error", err.Error()))
		}
		return nil
	}
	if name := ParseOSRelease(b); name != "" {
		return &name
	}
	return nil
}

// disk measures the filesystem of the disk path; nil when the path is
// missing or cannot be measured.
func (s *Sampler) disk(ctx context.Context) (used, total *int64) {
	if s.diskPath == "" {
		return nil, nil
	}
	u, t, ok, err := diskUsage(s.diskPath)
	if err != nil {
		s.log.WarnContext(ctx, "cannot measure the disk", slog.String("error", err.Error()))
		return nil, nil
	}
	if !ok {
		return nil, nil
	}
	return &u, &t
}

// Record writes r: the host row, the sample of the current database minute
// (nothing when that minute already has one, so a second worker or a
// retried run adds nothing), and deletes processes not seen for
// ProcessRetention. It reports whether a sample was added.
func (s *Sampler) Record(ctx context.Context, r *HostReading) (bool, error) {
	var added bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO core_host (id, os_name, kernel, architecture, cpu_model, cpu_cores, booted_at, updated_at)
			VALUES (1, $1, $2, $3, $4, $5, $6, now())
			ON CONFLICT (id) DO UPDATE SET os_name = EXCLUDED.os_name, kernel = EXCLUDED.kernel,
				architecture = EXCLUDED.architecture, cpu_model = EXCLUDED.cpu_model, cpu_cores = EXCLUDED.cpu_cores,
				booted_at = EXCLUDED.booted_at, updated_at = EXCLUDED.updated_at`,
			r.OSName, r.Kernel, r.Architecture, r.CPUModel, r.CPUCores, r.BootedAt); err != nil {
			return fmt.Errorf("sysinfo: record host: %w", err)
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO core_host_samples (sampled_at, cpu_percent, load_1m, load_5m, load_15m, memory_used_bytes,
				memory_total_bytes, swap_used_bytes, swap_total_bytes, disk_used_bytes, disk_total_bytes)
			VALUES (date_bin('1 minute', now(), timestamptz '2000-01-01 00:00:00+00'), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (sampled_at) DO NOTHING`,
			clamp(r.CPUPercent, 0, 100), max(r.Load.One, 0), max(r.Load.Five, 0), max(r.Load.Fifteen, 0),
			r.Memory.UsedBytes(), r.Memory.TotalBytes, r.Memory.SwapUsedBytes(), r.Memory.SwapTotalBytes,
			r.DiskUsedBytes, r.DiskTotalBytes)
		if err != nil {
			return fmt.Errorf("sysinfo: record sample: %w", err)
		}
		added = tag.RowsAffected() == 1
		if _, err := tx.Exec(ctx, `DELETE FROM core_processes WHERE last_seen_at < now() - make_interval(secs => $1)`,
			ProcessRetention.Seconds()); err != nil {
			return fmt.Errorf("sysinfo: prune processes: %w", err)
		}
		return nil
	})
	return added, err
}

// Task samples the host every SampleInterval (worker). Off Linux it does
// nothing.
func (s *Sampler) Task() periodic.Task {
	return periodic.Task{Name: "system_sample", Interval: SampleInterval, Run: func(ctx context.Context) error {
		if !supported {
			return nil
		}
		r, err := s.Read(ctx)
		if err != nil {
			return err
		}
		_, err = s.Record(ctx, r)
		return err
	}}
}
