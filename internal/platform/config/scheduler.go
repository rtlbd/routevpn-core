package config

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// SchedulerConfig configures how the API places an "auto" connect
// (ADR-0040, internal/scheduler). The values mirror scheduler.Limits; the
// scheduler validates them again when it is built.
type SchedulerConfig struct {
	// AutoMode is legacy, shadow or geo (SCHEDULER_AUTO_MODE; default
	// legacy), lower-cased.
	AutoMode string
	// NearBand is the width of the band of regions, above the nearest
	// one's estimated round trip, that the geo placement considers
	// (SCHEDULER_NEAR_BAND_MS; default 30 ms).
	NearBand time.Duration
	// MoveRTT is how much farther than the best region a device's node's
	// region must be before a connect moves it (SCHEDULER_MOVE_RTT_MS;
	// default 80 ms). At least NearBand.
	MoveRTT time.Duration
	// CPUMax excludes nodes whose smoothed CPU use is above it, in percent
	// (SCHEDULER_CPU_MAX; default 95).
	CPUMax float64
	// MemoryMax excludes nodes whose memory in use is above it, 0-1
	// (SCHEDULER_MEMORY_MAX; default 0.95).
	MemoryMax float64
	// UplinkMax excludes nodes whose smoothed uplink use is above it, 0-1
	// (SCHEDULER_UPLINK_MAX; default 0.90).
	UplinkMax float64
}

// Scheduler auto modes (scheduler.Mode).
const (
	SchedulerModeLegacy = "legacy"
	SchedulerModeShadow = "shadow"
	SchedulerModeGeo    = "geo"
)

// maxSchedulerRTTMs bounds SCHEDULER_NEAR_BAND_MS and SCHEDULER_MOVE_RTT_MS
// (the longest estimated round trip is about 411 ms).
const maxSchedulerRTTMs = 1000

func loadScheduler(l *loader, c *Config) {
	s := SchedulerConfig{
		AutoMode:  strings.ToLower(l.str("SCHEDULER_AUTO_MODE", SchedulerModeLegacy)),
		NearBand:  time.Duration(l.intRange("SCHEDULER_NEAR_BAND_MS", 30, 1, maxSchedulerRTTMs)) * time.Millisecond,
		MoveRTT:   time.Duration(l.intRange("SCHEDULER_MOVE_RTT_MS", 80, 1, maxSchedulerRTTMs)) * time.Millisecond,
		CPUMax:    l.ratio("SCHEDULER_CPU_MAX", 95, 100),
		MemoryMax: l.ratio("SCHEDULER_MEMORY_MAX", 0.95, 1),
		UplinkMax: l.ratio("SCHEDULER_UPLINK_MAX", 0.90, 1),
	}
	switch s.AutoMode {
	case SchedulerModeLegacy, SchedulerModeShadow, SchedulerModeGeo:
	default:
		l.errorf("SCHEDULER_AUTO_MODE: %q is not legacy, shadow or geo", s.AutoMode)
	}
	// A node just chosen inside the near band must not be left again at
	// the next connect: every move costs two 15 s resets (ADR-0028).
	if s.MoveRTT < s.NearBand {
		l.errorf("SCHEDULER_MOVE_RTT_MS (%d) must not be below SCHEDULER_NEAR_BAND_MS (%d)",
			s.MoveRTT.Milliseconds(), s.NearBand.Milliseconds())
	}
	c.Scheduler = s
}

// ratio reads a number in (0, maxV].
func (l *loader) ratio(key string, def, maxV float64) float64 {
	v, ok := l.raw(key)
	if !ok {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		l.errorf("%s: %q is not a number", key, v)
		return def
	}
	if f <= 0 || f > maxV {
		l.errorf("%s: %v is out of range (0, %v]", key, f, maxV)
		return def
	}
	return f
}
