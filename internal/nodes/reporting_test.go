package nodes

import (
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

func TestIdleClockRestart(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	beat := func(d time.Duration) *time.Time { t := ago(d); return &t }
	const (
		short = provisioning.MaxReportingGap - time.Second
		long  = provisioning.MaxReportingGap + time.Second
		tick  = HeartbeatInterval
	)
	for _, c := range []struct {
		name    string
		before  reportingBefore
		after   Health
		changed bool
		restart bool
		gap     time.Duration
		cause   string
	}{
		// A healthy node: only the time since its previous heartbeat counts.
		{"steady", reportingBefore{HealthHealthy, ago(48 * time.Hour), beat(tick)}, HealthHealthy, false, false, tick, restartSilent},
		{"healthy, short silence", reportingBefore{HealthHealthy, ago(48 * time.Hour), beat(short)}, HealthHealthy, false, false, short, restartSilent},
		{"healthy, exactly the limit", reportingBefore{HealthHealthy, ago(48 * time.Hour), beat(provisioning.MaxReportingGap)}, HealthHealthy, false, false,
			provisioning.MaxReportingGap, restartSilent},
		// No health sweep ran (the Core was down), or the row came from a backup.
		{"healthy, long silence", reportingBefore{HealthHealthy, ago(48 * time.Hour), beat(long)}, HealthHealthy, false, true, long, restartSilent},
		{"healthy, restored from a backup", reportingBefore{HealthHealthy, ago(30 * 24 * time.Hour), beat(26 * time.Hour)}, HealthHealthy, false, true,
			26 * time.Hour, restartSilent},
		// The heartbeat reports a broken engine: it overwrites the record of
		// the silence before it, so the silence is acted on now.
		{"healthy, long silence, engine down", reportingBefore{HealthHealthy, ago(48 * time.Hour), beat(long)}, HealthUnhealthy, true, true, long, restartSilent},
		{"healthy, engine down", reportingBefore{HealthHealthy, ago(48 * time.Hour), beat(tick)}, HealthUnhealthy, true, false, tick, restartSilent},

		// An unhealthy node that stays as it is: health_changed_at keeps the
		// record, so nothing restarts on these heartbeats, however many.
		{"unhealthy, long, unchanged", reportingBefore{HealthUnhealthy, ago(3 * time.Hour), beat(tick)}, HealthUnhealthy, false, false, 3 * time.Hour, restartUnhealthy},
		{"unhealthy, long, first heartbeat after the silence", reportingBefore{HealthUnhealthy, ago(3 * time.Hour), beat(3*time.Hour + time.Minute)},
			HealthUnhealthy, false, false, 3 * time.Hour, restartUnhealthy},
		{"unhealthy, short, unchanged", reportingBefore{HealthUnhealthy, ago(short), beat(tick)}, HealthUnhealthy, false, false, short, restartUnhealthy},
		// The health sweep noticed late (the worker was down too): the
		// silence is longer than health_changed_at says, and this heartbeat
		// overwrites last_heartbeat_at.
		{"unhealthy, noticed late", reportingBefore{HealthUnhealthy, ago(time.Minute), beat(2 * time.Hour)}, HealthUnhealthy, false, true, 2 * time.Hour, restartSilent},
		// Recovery.
		{"recovered after a long time", reportingBefore{HealthUnhealthy, ago(3 * time.Hour), beat(tick)}, HealthHealthy, true, true, 3 * time.Hour, restartUnhealthy},
		{"recovered after a short time", reportingBefore{HealthUnhealthy, ago(short), beat(tick)}, HealthHealthy, true, false, short, restartUnhealthy},
		// The reason changes: health_changed_at is about to move.
		{"reason changes after a long time", reportingBefore{HealthUnhealthy, ago(long), beat(tick)}, HealthUnhealthy, true, true, long, restartUnhealthy},
		{"reason changes after a short time", reportingBefore{HealthUnhealthy, ago(short), beat(tick)}, HealthUnhealthy, true, false, short, restartUnhealthy},

		// Enrolment erased the record.
		{"first heartbeat after enrolment", reportingBefore{HealthUnknown, ago(time.Minute), nil}, HealthHealthy, true, true, time.Minute, restartEnrolled},
		{"first heartbeat after enrolment, engine down", reportingBefore{HealthUnknown, ago(time.Minute), nil}, HealthUnhealthy, true, true, time.Minute, restartEnrolled},
		{"no previous heartbeat", reportingBefore{HealthHealthy, ago(time.Hour), nil}, HealthHealthy, false, true, time.Hour, restartEnrolled},
		// Two heartbeats in transactions that started in the other order.
		{"previous heartbeat is later", reportingBefore{HealthHealthy, ago(time.Hour), beat(-time.Second)}, HealthHealthy, false, false, -time.Second, restartSilent},
	} {
		gap, cause, restart := idleClockRestart(c.before, now, c.after, c.changed)
		if restart != c.restart || gap != c.gap || cause != c.cause {
			t.Errorf("%s: got restart=%v gap=%v cause=%q, want restart=%v gap=%v cause=%q", c.name, restart, gap, cause, c.restart, c.gap, c.cause)
		}
	}
}

// TestReportingGapFitsTheOtherTimings keeps the limit between what an
// ordinary interruption takes and what loses a handshake.
func TestReportingGapFitsTheOtherTimings(t *testing.T) {
	// A node that missed its heartbeats and came straight back is unhealthy
	// for the detection time plus the recovery heartbeats. A gateway restart
	// or an Agent reconnect must stay well below the limit, or every deploy
	// would restart the idle clocks of the whole fleet.
	const sweepInterval = 10 * time.Second // SweepTask
	blip := HeartbeatTimeout + sweepInterval + RecoveryHeartbeats*HeartbeatInterval
	if provisioning.MaxReportingGap < 2*blip {
		t.Errorf("MaxReportingGap %v is too close to an ordinary interruption (%v)", provisioning.MaxReportingGap, blip)
	}
	// Above the limit a handshake may be older than the Core accepts when
	// it arrives, so the limit must leave room below that window for the
	// stream to reconnect and for the first report.
	if provisioning.MaxReportingGap > sessions.Timeout-2*time.Minute {
		t.Errorf("MaxReportingGap %v leaves no room below sessions.Timeout (%v)", provisioning.MaxReportingGap, sessions.Timeout)
	}
	// The idle sweep's "reporting now" must not be stricter than the health
	// sweep: a node that sends its heartbeats on time is always fresh.
	if provisioning.StreamFreshness < HeartbeatTimeout {
		t.Errorf("StreamFreshness %v is below HeartbeatTimeout %v", provisioning.StreamFreshness, HeartbeatTimeout)
	}
}
