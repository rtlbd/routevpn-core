package nodes

import (
	"math"
	"testing"
	"time"
)

func TestNextLoad(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	near := func(t *testing.T, name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	sample := func(at time.Time, cpu float64) loadSample {
		// 250 Mbit/s of 1000 out, 125 in: uplink 0.25.
		return loadSample{at: at, cpu: cpu, memUsed: 3 << 30, memTotal: 4 << 30, rx: 125e6 / 8, tx: 250e6 / 8,
			bandwidthMbps: 1000, uptime: 600}
	}

	t.Run("first sample", func(t *testing.T) {
		got := nextLoad(nil, sample(t0, 40))
		near(t, "cpu", got.CPU, 40)
		near(t, "uplink", got.UplinkRatio, 0.25)
		if got.MemoryRatio == nil {
			t.Fatal("memory ratio missing")
		}
		near(t, "memory", *got.MemoryRatio, 0.75)
		if !got.UpdatedAt.Equal(t0) || !got.BootedAt.Equal(t0.Add(-10*time.Minute)) {
			t.Fatalf("times: %v %v", got.UpdatedAt, got.BootedAt)
		}
	})

	t.Run("one half-life moves half way", func(t *testing.T) {
		prev := &nodeLoad{CPU: 20, UplinkRatio: 0.75, UpdatedAt: t0}
		got := nextLoad(prev, sample(t0.Add(LoadHalfLife), 80))
		near(t, "cpu", got.CPU, 50)
		near(t, "uplink", got.UplinkRatio, 0.5)
		if !got.UpdatedAt.Equal(t0.Add(LoadHalfLife)) {
			t.Fatalf("updated at %v", got.UpdatedAt)
		}
	})

	t.Run("a 15 s heartbeat moves a little", func(t *testing.T) {
		prev := &nodeLoad{CPU: 0, UplinkRatio: 0, UpdatedAt: t0}
		got := nextLoad(prev, sample(t0.Add(15*time.Second), 100))
		want := 100 * (1 - math.Exp2(-15.0/300))
		near(t, "cpu", got.CPU, want)
		if got.CPU < 3 || got.CPU > 4 {
			t.Fatalf("cpu after 15 s = %v", got.CPU)
		}
	})

	t.Run("no time passed keeps the mean", func(t *testing.T) {
		prev := &nodeLoad{CPU: 30, UplinkRatio: 0.1, UpdatedAt: t0}
		got := nextLoad(prev, sample(t0, 90))
		near(t, "cpu", got.CPU, 30)
		near(t, "uplink", got.UplinkRatio, 0.1)
	})

	t.Run("a gap up to the limit carries on", func(t *testing.T) {
		prev := &nodeLoad{CPU: 0, UplinkRatio: 0, UpdatedAt: t0}
		got := nextLoad(prev, sample(t0.Add(LoadResetGap), 80))
		near(t, "cpu", got.CPU, 80*(1-math.Exp2(-3)))
	})

	t.Run("a longer gap starts again", func(t *testing.T) {
		prev := &nodeLoad{CPU: 0, UplinkRatio: 1, UpdatedAt: t0}
		got := nextLoad(prev, sample(t0.Add(LoadResetGap+time.Second), 80))
		near(t, "cpu", got.CPU, 80)
		near(t, "uplink", got.UplinkRatio, 0.25)
	})

	t.Run("an earlier sample leaves the means", func(t *testing.T) {
		prev := &nodeLoad{CPU: 30, UplinkRatio: 0.1, UpdatedAt: t0}
		at := t0.Add(-time.Second)
		got := nextLoad(prev, sample(at, 90))
		near(t, "cpu", got.CPU, 30)
		near(t, "uplink", got.UplinkRatio, 0.1)
		if !got.UpdatedAt.Equal(t0) {
			t.Fatalf("updated at moved back: %v", got.UpdatedAt)
		}
		// The latest memory and boot time still come from the sample.
		near(t, "memory", *got.MemoryRatio, 0.75)
		if !got.BootedAt.Equal(at.Add(-10 * time.Minute)) {
			t.Fatalf("booted at %v", got.BootedAt)
		}
	})

	t.Run("no memory total", func(t *testing.T) {
		s := sample(t0, 10)
		s.memUsed, s.memTotal = 0, 0
		if got := nextLoad(nil, s); got.MemoryRatio != nil {
			t.Fatalf("memory ratio %v", *got.MemoryRatio)
		}
	})

	t.Run("uplink is capped", func(t *testing.T) {
		s := sample(t0, 10)
		s.bandwidthMbps = 10
		s.tx = 100e6 // 800 Mbit/s on a 10 Mbit/s node
		near(t, "uplink", nextLoad(nil, s).UplinkRatio, 1)
	})

	t.Run("absurd uptime does not overflow", func(t *testing.T) {
		s := sample(t0, 10)
		s.uptime = math.MaxInt64
		got := nextLoad(nil, s)
		if !got.BootedAt.Equal(t0.Add(-maxUptime)) {
			t.Fatalf("booted at %v", got.BootedAt)
		}
	})
}

func TestUplinkRatio(t *testing.T) {
	for _, c := range []struct {
		rx, tx int64
		mbps   int
		want   float64
	}{
		{0, 0, 100, 0},
		{12_500_000, 0, 100, 1},  // 100 Mbit/s in on 100
		{0, 6_250_000, 100, 0.5}, // 50 Mbit/s out on 100
		{1_250_000, 2_500_000, 1000, 0.02},
		{1 << 40, 0, 1, 1},
		{5, 5, 0, 1}, // never stored, but saturated rather than divided by zero
	} {
		if got := uplinkRatio(c.rx, c.tx, c.mbps); math.Abs(got-c.want) > 1e-12 {
			t.Errorf("uplinkRatio(%d, %d, %d) = %v, want %v", c.rx, c.tx, c.mbps, got, c.want)
		}
	}
}
