package sysinfo

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Process is one Core process as it reports itself.
type Process struct {
	Component string
	// Instance is the host name (the container's).
	Instance string
	Build    buildinfo.Info
	// RSSBytes is nil where /proc/self/statm is unavailable.
	RSSBytes   *int64
	Goroutines int
}

// Self describes the calling process.
func Self(component string, info buildinfo.Info) Process {
	return Process{Component: component, Instance: Hostname(), Build: info, RSSBytes: selfRSS(),
		Goroutines: runtime.NumGoroutine()}
}

// Hostname is the host name, bounded as core_processes.instance is;
// "unknown" when the system has none.
func Hostname() string {
	h, err := os.Hostname()
	if h = cleanText(h, 255); err != nil || h == "" {
		return "unknown"
	}
	return h
}

// selfRSS reads the resident memory of this process; nil off Linux or
// when /proc is unreadable.
func selfRSS() *int64 {
	if !supported {
		return nil
	}
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return nil
	}
	n, err := ParseStatmRSS(b, os.Getpagesize())
	if err != nil {
		return nil
	}
	return &n
}

// Beat upserts p's row of core_processes and returns its started_at. The
// first beat of a process passes a nil startedAt: started_at is then the
// database time, also when the row is left from an earlier process of the
// same host name (a restarted container).
func Beat(ctx context.Context, db database.DBTX, p Process, startedAt *time.Time) (time.Time, error) {
	var at time.Time
	err := db.QueryRow(ctx, `
		INSERT INTO core_processes (component, instance, version, commit, build_time, go_version, started_at, last_seen_at,
			memory_rss_bytes, goroutines)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7::timestamptz, now()), now(), $8, $9)
		ON CONFLICT (component, instance) DO UPDATE SET
			version = EXCLUDED.version, commit = EXCLUDED.commit, build_time = EXCLUDED.build_time,
			go_version = EXCLUDED.go_version, started_at = EXCLUDED.started_at, last_seen_at = EXCLUDED.last_seen_at,
			memory_rss_bytes = EXCLUDED.memory_rss_bytes, goroutines = EXCLUDED.goroutines
		RETURNING started_at`,
		p.Component, cleanText(p.Instance, 255), versionOf(p.Build), CommitOf(p.Build), BuildTimeOf(p.Build),
		orUnknown(cleanText(p.Build.GoVersion, 64)), startedAt, p.RSSBytes, max(p.Goroutines, 0)).Scan(&at)
	if err != nil {
		return time.Time{}, fmt.Errorf("sysinfo: heartbeat: %w", err)
	}
	return at, nil
}

// Heartbeat reports the calling process (component api, worker or nodegw)
// at once and then every HeartbeatInterval until ctx ends. A failed beat
// is logged and never stops the process. The caller owns the goroutine.
func Heartbeat(ctx context.Context, db database.DBTX, component string, info buildinfo.Info, log *slog.Logger) {
	var started *time.Time
	beat := func() {
		bctx, cancel := context.WithTimeout(ctx, HeartbeatInterval/2)
		defer cancel()
		at, err := Beat(bctx, db, Self(component, info), started)
		if err != nil {
			if ctx.Err() == nil {
				log.WarnContext(ctx, "system heartbeat failed", slog.String("component", component), slog.String("error", err.Error()))
			}
			return
		}
		if started == nil {
			started = &at
		}
	}
	beat()
	t := time.NewTicker(HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			beat()
		}
	}
}

// versionOf is the build's version, bounded as the table requires.
func versionOf(info buildinfo.Info) string { return orUnknown(cleanText(info.Version, 100)) }

// CommitOf is the build's full commit hash; "" when buildinfo does not
// know it.
func CommitOf(info buildinfo.Info) string {
	c := cleanText(info.Commit, 64)
	if c == "unknown" {
		return ""
	}
	return c
}

// BuildTimeOf is the build's commit time; nil when unknown.
func BuildTimeOf(info buildinfo.Info) *time.Time {
	t, err := time.Parse(time.RFC3339, info.BuildTime)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
