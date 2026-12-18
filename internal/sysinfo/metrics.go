package sysinfo

import (
	"context"
	"fmt"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// MetricsRange is a window of the host's series and the width of its
// buckets.
type MetricsRange struct {
	Name   string
	Window time.Duration
	Step   time.Duration
}

// MetricsRanges are the windows GET /admin/system/metrics offers; each has
// at most 360 buckets. Samples are kept for SYSTEM_SAMPLES_DAYS (default
// 30), so with a shorter retention the 30-day series starts later.
func MetricsRanges() []MetricsRange {
	return []MetricsRange{
		{Name: "1h", Window: time.Hour, Step: time.Minute},
		{Name: "24h", Window: 24 * time.Hour, Step: 5 * time.Minute},
		{Name: "7d", Window: 7 * 24 * time.Hour, Step: 30 * time.Minute},
		{Name: "30d", Window: 30 * 24 * time.Hour, Step: 2 * time.Hour},
	}
}

// RangeByName returns the named range.
func RangeByName(name string) (MetricsRange, bool) {
	for _, r := range MetricsRanges() {
		if r.Name == name {
			return r, true
		}
	}
	return MetricsRange{}, false
}

// MetricsPoint is the average of the host's samples in one bucket.
type MetricsPoint struct {
	// At is the bucket's start.
	At time.Time
	// Samples is at least 1: buckets without samples are left out.
	Samples          int
	CPUPercent       float64
	MemoryUsedBytes  int64
	MemoryTotalBytes int64
	Load1            float64
	// DiskUsedBytes and DiskTotalBytes are the bucket's latest
	// measurement; nil when none in the bucket measured the disk.
	DiskUsedBytes  *int64
	DiskTotalBytes *int64
}

// MetricsSeries is the host's samples averaged over buckets of Range.Step,
// oldest first, from From to To.
type MetricsSeries struct {
	Range  MetricsRange
	From   time.Time
	To     time.Time
	Points []MetricsPoint
}

// Metrics returns the host's samples averaged over the buckets of the named
// range (system:read; ErrInvalidRange for an unknown name).
func (s *Service) Metrics(ctx context.Context, actor *authctx.Principal, rangeName string) (*MetricsSeries, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	rng, ok := RangeByName(rangeName)
	if !ok {
		return nil, ErrInvalidRange
	}
	out := &MetricsSeries{Range: rng, Points: []MetricsPoint{}}
	if err := s.o.Pool.QueryRow(ctx, `SELECT now()`).Scan(&out.To); err != nil {
		return nil, fmt.Errorf("sysinfo: metrics: %w", err)
	}
	// The first bucket starts at a whole step, so that a bucket's average
	// does not change with the moment of the request.
	out.From = out.To.Add(-rng.Window).Truncate(rng.Step)
	rows, err := s.o.Pool.Query(ctx, `
		SELECT date_bin(make_interval(secs => $1), x.sampled_at, timestamptz '2000-01-01 00:00:00+00') AS bucket,
		       count(*),
		       avg(x.cpu_percent)::double precision,
		       avg(x.memory_used_bytes)::bigint,
		       max(x.memory_total_bytes),
		       avg(x.load_1m)::double precision,
		       (array_agg(x.disk_used_bytes ORDER BY x.sampled_at DESC) FILTER (WHERE x.disk_used_bytes IS NOT NULL))[1],
		       (array_agg(x.disk_total_bytes ORDER BY x.sampled_at DESC) FILTER (WHERE x.disk_total_bytes IS NOT NULL))[1]
		FROM core_host_samples x
		WHERE x.sampled_at >= $2 AND x.sampled_at <= $3
		GROUP BY 1 ORDER BY 1`, rng.Step.Seconds(), out.From, out.To)
	if err != nil {
		return nil, fmt.Errorf("sysinfo: metrics: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p MetricsPoint
		if err := rows.Scan(&p.At, &p.Samples, &p.CPUPercent, &p.MemoryUsedBytes, &p.MemoryTotalBytes, &p.Load1,
			&p.DiskUsedBytes, &p.DiskTotalBytes); err != nil {
			return nil, fmt.Errorf("sysinfo: metrics: %w", err)
		}
		p.CPUPercent = clamp(p.CPUPercent, 0, 100)
		p.Load1 = max(p.Load1, 0)
		out.Points = append(out.Points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sysinfo: metrics: %w", err)
	}
	return out, nil
}
