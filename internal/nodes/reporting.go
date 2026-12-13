package nodes

import (
	"errors"
	"time"

	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// Idle clocks and heartbeats.
//
// The idle peer sweep (provisioning.SweepIdlePeers) removes peers nobody
// used for the idle TTL, and "used" is known from the handshakes a node
// reports. A node that could not report must not make its peers look
// unused, so the sweep leaves the peers of a node that is not reporting
// alone, and the time a node could not report does not count: the heartbeat
// that ends a gap longer than provisioning.MaxReportingGap starts the idle
// clocks of the node's peers again, in the transaction that records it.
//
// The status row is the only record of how long a node was away, and a
// heartbeat overwrites it. Heartbeat therefore reads the row before changing
// it (reportingBefore) and idleClockRestart decides from that.

// reportingBefore is what a node's status row said before a heartbeat was
// applied to it.
type reportingBefore struct {
	health Health
	// changedAt is health_changed_at: for a node that is not healthy, the
	// last change of its health or reason.
	changedAt time.Time
	// lastBeat is last_heartbeat_at (nil after an enrolment, which erases it).
	lastBeat *time.Time
}

// Why idle clocks were restarted (the "cause" log attribute).
const (
	// restartEnrolled: the first heartbeat after an enrolment. Enrolment
	// resets the status row, so how long the node was away is not known.
	restartEnrolled = "enrolled"
	// restartSilent: no heartbeat arrived for the gap (the Agent, the
	// gateway or the whole Core was away, or the database was restored from
	// a backup).
	restartSilent = "heartbeats_stopped"
	// restartUnhealthy: heartbeats may have continued, but the node was not
	// healthy for the gap.
	restartUnhealthy = "unhealthy"
)

// errPeerLocksNeeded rolls back a heartbeat that must restart idle clocks
// but did not lock the node's peers first; Heartbeat runs it again with
// those locks.
var errPeerLocksNeeded = errors.New("nodes: the heartbeat needs the node's peer locks")

// idleClockRestart decides whether the heartbeat received at now, which
// leaves the node with health after (changed: its health or reason
// changes), must restart the idle clocks of the node's peers. gap is how
// long the node could not report according to the status row:
//
//   - a healthy node was last known to report at its previous heartbeat.
//     That covers what no health sweep saw: an outage of the gateway or of
//     the whole Core, and a database restored from a backup;
//   - a node that is not healthy was not reporting since its health or
//     reason last changed, or since its previous heartbeat if that is
//     earlier (the health sweep noticed late, or not until the worker was
//     back);
//   - after an enrolment the record is gone, so the clocks always restart.
//
// So the first heartbeat after a silence measures from the previous
// heartbeat, not from when the health sweep noticed. A later heartbeat of
// a node that stayed unhealthy (the one that makes it healthy again) finds
// last_heartbeat_at already moved and measures from health_changed_at,
// which for a silence is when the health sweep noticed it (45 to 55 s
// after the last heartbeat before it).
//
// A heartbeat that leaves an unhealthy node as it is does not restart
// anything while health_changed_at still holds the record: the heartbeat
// that makes the node healthy, or changes its reason and so overwrites the
// record, acts on it. Without this a node that stays unhealthy would update
// all its peers on every heartbeat.
//
// What the record cannot tell: gaps of at most MaxReportingGap each that
// follow each other are measured one by one and not added up, because
// every change of health or reason starts a new measurement. A silence of
// up to MaxReportingGap on a row that is still healthy, ended by a
// heartbeat that makes the node unhealthy, followed by up to
// MaxReportingGap unhealthy, restarts nothing (this returns false twice),
// and neither does an unhealthy period whose reason changes more often
// than every MaxReportingGap.
func idleClockRestart(before reportingBefore, now time.Time, after Health, changed bool) (gap time.Duration, cause string, restart bool) {
	if before.health == HealthUnknown || before.lastBeat == nil {
		return now.Sub(before.changedAt), restartEnrolled, true
	}
	gap, cause = now.Sub(*before.lastBeat), restartSilent
	if before.health != HealthHealthy {
		unhealthyFor := now.Sub(before.changedAt)
		if after != HealthHealthy && !changed && unhealthyFor > provisioning.MaxReportingGap {
			return unhealthyFor, restartUnhealthy, false
		}
		if unhealthyFor > gap {
			gap, cause = unhealthyFor, restartUnhealthy
		}
	}
	return gap, cause, gap > provisioning.MaxReportingGap
}
