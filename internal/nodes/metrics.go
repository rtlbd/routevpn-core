package nodes

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// MetricsRange is a window of a node's metrics series and the width of its
// buckets.
type MetricsRange struct {
	Name   string
	Window time.Duration
	Step   time.Duration
}

// MetricsRanges are the windows GET /admin/nodes/{id}/metrics offers. Each
// has at most 336 buckets; heartbeats are kept for HeartbeatRetention (7
// days), so the longest window is that.
var MetricsRanges = []MetricsRange{
	{Name: "1h", Window: time.Hour, Step: time.Minute},
	{Name: "24h", Window: 24 * time.Hour, Step: 5 * time.Minute},
	{Name: "7d", Window: 7 * 24 * time.Hour, Step: 30 * time.Minute},
}

// MetricsPoint is the average of a node's heartbeats in one bucket.
type MetricsPoint struct {
	// At is the bucket's start.
	At time.Time
	// Samples is the number of heartbeats in the bucket (at least 1:
	// buckets without heartbeats are left out).
	Samples          int
	CPUPercent       float64
	MemoryUsedBytes  int64
	MemoryTotalBytes int64
	RxBytesPerSec    int64
	TxBytesPerSec    int64
	ActivePeers      float64
	// RoundTripMs and Load1 average the heartbeats that reported them; nil
	// when none in the bucket did.
	RoundTripMs *float64
	Load1       *float64
	// DiskUsedBytes and DiskTotalBytes are the bucket's latest report; nil
	// when none in the bucket reported the disk.
	DiskUsedBytes  *int64
	DiskTotalBytes *int64
}

// MetricsSeries is a node's heartbeats averaged over buckets of Range.Step,
// oldest first, from From to To.
type MetricsSeries struct {
	Range  MetricsRange
	From   time.Time
	To     time.Time
	Points []MetricsPoint
}

// AdminMetrics returns a node's heartbeats averaged over the buckets of the
// named range (see MetricsRanges).
func (s *Service) AdminMetrics(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID, rangeName string) (*MetricsSeries, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	var rng *MetricsRange
	for i := range MetricsRanges {
		if MetricsRanges[i].Name == rangeName {
			rng = &MetricsRanges[i]
		}
	}
	if rng == nil {
		var fe fieldErrors
		fe.add("range", "must be 1h, 24h or 7d")
		return nil, fe.err()
	}
	if _, err := get(ctx, s.pool, nodeID, false); err != nil {
		return nil, err
	}
	out := &MetricsSeries{Range: *rng, Points: []MetricsPoint{}}
	if err := s.pool.QueryRow(ctx, `SELECT now()`).Scan(&out.To); err != nil {
		return nil, err
	}
	// The first bucket starts at a whole step, so that a bucket's average
	// does not change with the moment of the request.
	out.From = out.To.Add(-rng.Window).Truncate(rng.Step)
	rows, err := s.pool.Query(ctx, `
		SELECT date_bin(make_interval(secs => $2), h.received_at, timestamptz '2000-01-01 00:00:00+00') AS bucket,
		       count(*),
		       avg(h.cpu_percent),
		       avg(h.memory_used_bytes)::bigint,
		       max(h.memory_total_bytes),
		       avg(h.rx_bytes_per_sec)::bigint,
		       avg(h.tx_bytes_per_sec)::bigint,
		       avg(h.active_peers)::double precision,
		       avg(h.round_trip_ms)::double precision,
		       avg(h.load_1m),
		       (array_agg(h.disk_used_bytes ORDER BY h.received_at DESC) FILTER (WHERE h.disk_used_bytes IS NOT NULL))[1],
		       (array_agg(h.disk_total_bytes ORDER BY h.received_at DESC) FILTER (WHERE h.disk_total_bytes IS NOT NULL))[1]
		FROM vpn_node_heartbeats h
		WHERE h.node_id = $1 AND h.received_at >= $3 AND h.received_at <= $4
		GROUP BY 1 ORDER BY 1`, nodeID, rng.Step.Seconds(), out.From, out.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p MetricsPoint
		if err := rows.Scan(&p.At, &p.Samples, &p.CPUPercent, &p.MemoryUsedBytes, &p.MemoryTotalBytes, &p.RxBytesPerSec,
			&p.TxBytesPerSec, &p.ActivePeers, &p.RoundTripMs, &p.Load1, &p.DiskUsedBytes, &p.DiskTotalBytes); err != nil {
			return nil, err
		}
		out.Points = append(out.Points, p)
	}
	return out, rows.Err()
}
