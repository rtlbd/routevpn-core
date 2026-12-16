package api

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/config/configtest"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
)

func TestNewSchedulerFromConfig(t *testing.T) {
	// A Config not built by config.Load: legacy with the default limits.
	s, err := newScheduler(config.SchedulerConfig{}, nil)
	if err != nil || s.Mode() != scheduler.ModeLegacy {
		t.Fatalf("zero config: %v %v", s, err)
	}

	// What config.Load produces, in each mode, with its metrics registered.
	for _, mode := range []string{"legacy", "shadow", "geo"} {
		env := configtest.APIEnv(t, "postgres://app:pw@db.internal:5432/routevpn?sslmode=disable")
		env["SCHEDULER_AUTO_MODE"] = mode
		cfg, err := config.Load(config.FromMap(env, nil), config.ComponentAPI)
		if err != nil {
			t.Fatal(err)
		}
		reg := prometheus.NewRegistry()
		s, err := newScheduler(cfg.Scheduler, reg)
		if err != nil || string(s.Mode()) != mode {
			t.Fatalf("%s: %v %v", mode, s, err)
		}
		if n, err := testutil.GatherAndCount(reg, "routevpn_scheduler_decisions_total", "routevpn_scheduler_moves_total"); err != nil || n == 0 {
			t.Fatalf("%s: metrics not registered: %d %v", mode, n, err)
		}
		// One scheduler per registry: a second one would double-register.
		if _, err := newScheduler(cfg.Scheduler, reg); err == nil {
			t.Fatalf("%s: second scheduler on one registry", mode)
		}
	}

	for name, tc := range map[string]struct {
		c    config.SchedulerConfig
		want string
	}{
		"unknown mode": {config.SchedulerConfig{AutoMode: "fastest"}, "SCHEDULER_AUTO_MODE"},
		"move below band": {config.SchedulerConfig{AutoMode: "geo", CPUMax: 95, MemoryMax: 0.95, UplinkMax: 0.9,
			NearBand: 50 * time.Millisecond, MoveRTT: 10 * time.Millisecond}, "below the near band"},
	} {
		if _, err := newScheduler(tc.c, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
