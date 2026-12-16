package nodes

import (
	"math"
	"time"
)

// Smoothed load figures (ADR-0040 §4). Every heartbeat updates them in
// vpn_node_status, in the transaction that records it, so the scheduler's
// candidate query reads one row per node instead of the heartbeat history.

const (
	// LoadHalfLife is the half-life of the CPU and uplink means.
	LoadHalfLife = 5 * time.Minute
	// LoadResetGap is the longest gap between two heartbeats over which the
	// means carry on. After a longer one (the node was down, or reported
	// through an older Core) they start again from the next sample.
	LoadResetGap = 15 * time.Minute
	// maxUptime bounds the uptime used for booted_at, so that an absurd
	// report cannot overflow the subtraction (about 100 years).
	maxUptime = 100 * 365 * 24 * time.Hour
)

// nodeLoad is a node's smoothed load as stored in vpn_node_status.
type nodeLoad struct {
	// CPU is the mean of cpu_percent (0-100).
	CPU float64
	// MemoryRatio is used / total memory of the latest heartbeat (0-1);
	// nil when the Agent reported no total.
	MemoryRatio *float64
	// UplinkRatio is the mean share of the node's bandwidth in use: the
	// larger of rx and tx in bits per second over bandwidth_mbps (0-1).
	UplinkRatio float64
	// UpdatedAt is the heartbeat that last updated the means.
	UpdatedAt time.Time
	// BootedAt is when the node last started (receive time - uptime).
	BootedAt time.Time
}

// loadSample is one heartbeat's figures.
type loadSample struct {
	at                time.Time
	cpu               float64
	memUsed, memTotal int64
	rx, tx            int64
	bandwidthMbps     int
	uptime            int64 // seconds
}

// nextLoad folds a heartbeat into the stored load. prev is nil before the
// first heartbeat (or after re-enrolment). Each mean moves towards the
// sample by alpha = 1 - 2^(-dt/LoadHalfLife), where dt is the time since
// prev.UpdatedAt; the first sample, or one after a gap longer than
// LoadResetGap, replaces the means. A sample with a receive time before
// prev.UpdatedAt (two heartbeats of a node whose transactions overlapped)
// leaves the means and UpdatedAt as they are.
func nextLoad(prev *nodeLoad, s loadSample) nodeLoad {
	up := time.Duration(min(max(s.uptime, 0), int64(maxUptime/time.Second))) * time.Second
	out := nodeLoad{
		CPU:         clamp(s.cpu, 0, 100),
		UplinkRatio: uplinkRatio(s.rx, s.tx, s.bandwidthMbps),
		UpdatedAt:   s.at,
		BootedAt:    s.at.Add(-up),
	}
	if s.memTotal > 0 {
		r := clamp(float64(s.memUsed)/float64(s.memTotal), 0, 1)
		out.MemoryRatio = &r
	}
	if prev == nil {
		return out
	}
	dt := s.at.Sub(prev.UpdatedAt)
	switch {
	case dt > LoadResetGap:
		return out
	case dt < 0:
		out.CPU, out.UplinkRatio, out.UpdatedAt = prev.CPU, prev.UplinkRatio, prev.UpdatedAt
		return out
	}
	alpha := 1 - math.Exp2(-dt.Seconds()/LoadHalfLife.Seconds())
	out.CPU = clamp(prev.CPU+alpha*(out.CPU-prev.CPU), 0, 100)
	out.UplinkRatio = clamp(prev.UplinkRatio+alpha*(out.UplinkRatio-prev.UplinkRatio), 0, 1)
	return out
}

// uplinkRatio is max(rx, tx) * 8 / (bandwidthMbps * 10^6), capped at 1.
// A node without a bandwidth (never stored: the column is at least 1)
// counts as saturated.
func uplinkRatio(rx, tx int64, bandwidthMbps int) float64 {
	if bandwidthMbps <= 0 {
		return 1
	}
	return clamp(float64(max(rx, tx, 0))*8/(float64(bandwidthMbps)*1e6), 0, 1)
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	return min(max(v, lo), hi)
}
