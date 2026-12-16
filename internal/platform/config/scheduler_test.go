package config

import (
	"strings"
	"testing"
	"time"
)

func TestSchedulerSettings(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	want := SchedulerConfig{AutoMode: "legacy", NearBand: 30 * time.Millisecond, MoveRTT: 80 * time.Millisecond,
		CPUMax: 95, MemoryMax: 0.95, UplinkMax: 0.90}
	if c.Scheduler != want {
		t.Fatalf("defaults: %+v, want %+v", c.Scheduler, want)
	}

	env := baseEnv()
	env["SCHEDULER_AUTO_MODE"] = " Geo "
	env["SCHEDULER_NEAR_BAND_MS"] = "40"
	env["SCHEDULER_MOVE_RTT_MS"] = "40"
	env["SCHEDULER_CPU_MAX"] = "90.5"
	env["SCHEDULER_MEMORY_MAX"] = "1"
	env["SCHEDULER_UPLINK_MAX"] = "0.8"
	if c, err = Load(testSource(t, env, nil), ComponentAPI); err != nil {
		t.Fatal(err)
	}
	want = SchedulerConfig{AutoMode: "geo", NearBand: 40 * time.Millisecond, MoveRTT: 40 * time.Millisecond,
		CPUMax: 90.5, MemoryMax: 1, UplinkMax: 0.8}
	if c.Scheduler != want {
		t.Fatalf("custom: %+v, want %+v", c.Scheduler, want)
	}
	for _, mode := range []string{"legacy", "SHADOW", "geo"} {
		e := baseEnv()
		e["SCHEDULER_AUTO_MODE"] = mode
		if c, err := Load(testSource(t, e, nil), ComponentAPI); err != nil || c.Scheduler.AutoMode != strings.ToLower(mode) {
			t.Fatalf("mode %q: %q %v", mode, c.Scheduler.AutoMode, err)
		}
	}

	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"unknown mode":       {map[string]string{"SCHEDULER_AUTO_MODE": "fastest"}, "SCHEDULER_AUTO_MODE"},
		"near band zero":     {map[string]string{"SCHEDULER_NEAR_BAND_MS": "0"}, "SCHEDULER_NEAR_BAND_MS"},
		"near band too wide": {map[string]string{"SCHEDULER_NEAR_BAND_MS": "1001", "SCHEDULER_MOVE_RTT_MS": "1000"}, "SCHEDULER_NEAR_BAND_MS"},
		"near band duration": {map[string]string{"SCHEDULER_NEAR_BAND_MS": "30ms"}, "SCHEDULER_NEAR_BAND_MS"},
		"move below band":    {map[string]string{"SCHEDULER_NEAR_BAND_MS": "50", "SCHEDULER_MOVE_RTT_MS": "49"}, "must not be below"},
		"move zero":          {map[string]string{"SCHEDULER_MOVE_RTT_MS": "0"}, "SCHEDULER_MOVE_RTT_MS"},
		"cpu zero":           {map[string]string{"SCHEDULER_CPU_MAX": "0"}, "SCHEDULER_CPU_MAX"},
		"cpu above 100":      {map[string]string{"SCHEDULER_CPU_MAX": "100.1"}, "SCHEDULER_CPU_MAX"},
		"cpu not a number":   {map[string]string{"SCHEDULER_CPU_MAX": "high"}, "SCHEDULER_CPU_MAX"},
		"cpu NaN":            {map[string]string{"SCHEDULER_CPU_MAX": "NaN"}, "SCHEDULER_CPU_MAX"},
		"memory percent":     {map[string]string{"SCHEDULER_MEMORY_MAX": "95"}, "SCHEDULER_MEMORY_MAX"},
		"memory negative":    {map[string]string{"SCHEDULER_MEMORY_MAX": "-0.5"}, "SCHEDULER_MEMORY_MAX"},
		"uplink infinite":    {map[string]string{"SCHEDULER_UPLINK_MAX": "+Inf"}, "SCHEDULER_UPLINK_MAX"},
		"uplink above 1":     {map[string]string{"SCHEDULER_UPLINK_MAX": "1.5"}, "SCHEDULER_UPLINK_MAX"},
	} {
		t.Run(name, func(t *testing.T) {
			e := baseEnv()
			for k, v := range tc.env {
				e[k] = v
			}
			_, err := Load(testSource(t, e, nil), ComponentAPI)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v: %v", tc.env, err)
			}
		})
	}

	// Only the API places peers.
	e := baseEnv()
	e["SCHEDULER_AUTO_MODE"] = "fastest"
	if c, err := Load(testSource(t, e, nil), ComponentWorker); err != nil || c.Scheduler != (SchedulerConfig{}) {
		t.Fatalf("worker: %+v %v", c.Scheduler, err)
	}
}
