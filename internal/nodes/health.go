package nodes

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// Sweep marks nodes whose heartbeats stopped as unhealthy
// (heartbeat_missed) and resets the recovery count of unhealthy nodes that
// went silent again. Rows locked by an in-flight heartbeat are skipped: that
// heartbeat refreshes them anyway. It returns the number of nodes that
// became unhealthy.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `
		WITH due AS (
			SELECT node_id, health FROM vpn_node_status
			WHERE last_heartbeat_at < now() - make_interval(secs => $1)
			  AND (health <> 'unhealthy' OR consecutive_ok > 0)
			  -- A decommissioned node is silent for good; its health stays as it was.
			  AND node_id NOT IN (SELECT id FROM vpn_nodes WHERE decommissioned_at IS NOT NULL)
			FOR UPDATE SKIP LOCKED
		)
		UPDATE vpn_node_status s
		SET health = 'unhealthy',
		    health_reason = CASE WHEN due.health = 'unhealthy' THEN s.health_reason ELSE 'heartbeat_missed' END,
		    health_changed_at = CASE WHEN due.health = 'unhealthy' THEN s.health_changed_at ELSE now() END,
		    consecutive_ok = 0
		FROM due WHERE s.node_id = due.node_id
		RETURNING s.node_id, due.health`, HeartbeatTimeout.Seconds())
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var became []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		var was Health
		if err := rows.Scan(&id, &was); err != nil {
			return 0, err
		}
		if was != HealthUnhealthy {
			became = append(became, id)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	reason := ReasonHeartbeatMissed
	for _, id := range became {
		s.recordTransition(ctx, id, HealthUnhealthy, &reason)
	}
	return len(became), s.refreshFleet(ctx)
}

// refreshFleet updates the routevpn_nodes gauge from the database.
func (s *Service) refreshFleet(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		SELECT s.health, n.admin_state, count(*)
		FROM vpn_nodes n JOIN vpn_node_status s ON s.node_id = n.id
		WHERE n.enrolment_status = 'enrolled' AND n.decommissioned_at IS NULL
		GROUP BY 1, 2`)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := map[[2]string]float64{}
	for rows.Next() {
		var h, st string
		var n int64
		if err := rows.Scan(&h, &st, &n); err != nil {
			return err
		}
		counts[[2]string{h, st}] = float64(n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Publish every combination so that a state dropping to zero is
	// visible rather than disappearing.
	for _, h := range []Health{HealthUnknown, HealthHealthy, HealthUnhealthy} {
		for _, st := range []AdminState{StateEnabled, StateDisabled, StateMaintenance, StateDraining} {
			s.fleet.WithLabelValues(string(h), string(st)).Set(counts[[2]string{string(h), string(st)}])
		}
	}
	var failing, slow int64
	if err := s.pool.QueryRow(ctx, `
		SELECT
		  count(*) FILTER (WHERE s.last_probe_ok = false AND s.probe_failures >= $1),
		  count(*) FILTER (WHERE s.health = 'healthy' AND (
		    SELECT avg(h.round_trip_ms) FROM vpn_node_heartbeats h
		    WHERE h.node_id = n.id AND h.received_at > now() - interval '5 minutes') > $2)
		FROM vpn_nodes n JOIN vpn_node_status s ON s.node_id = n.id
		WHERE n.enrolment_status = 'enrolled' AND n.decommissioned_at IS NULL AND n.admin_state = 'enabled'`,
		ProbeFailingAfter, HighLatency.Milliseconds()).Scan(&failing, &slow); err != nil {
		return err
	}
	s.tunnelFailing.Set(float64(failing))
	s.latencyHigh.Set(float64(slow))
	var disk, load int64
	if err := s.pool.QueryRow(ctx, `
		SELECT
		  count(*) FILTER (WHERE h.disk_used_bytes::double precision >= h.disk_total_bytes * $1::double precision),
		  count(*) FILTER (WHERE h.load_15m > s.cpu_cores)
		FROM vpn_nodes n JOIN vpn_node_status s ON s.node_id = n.id
		CROSS JOIN LATERAL (
		    SELECT hb.disk_used_bytes, hb.disk_total_bytes, hb.load_15m FROM vpn_node_heartbeats hb
		    WHERE hb.node_id = n.id ORDER BY hb.received_at DESC, hb.id DESC LIMIT 1) h
		WHERE n.enrolment_status = 'enrolled' AND n.decommissioned_at IS NULL AND n.admin_state = 'enabled'
		  AND s.health = 'healthy'`, HighDiskUse).Scan(&disk, &load); err != nil {
		return err
	}
	s.diskHigh.Set(float64(disk))
	s.loadHigh.Set(float64(load))
	return nil
}

// HighDiskUse is the share of a node's root filesystem in use from which
// it counts as nearly full (routevpn_nodes_disk_high).
const HighDiskUse = 0.9

// HighLatency is the heartbeat round trip above which a node's latency
// counts as high (routevpn_nodes_latency_high; the dashboard uses the same
// threshold).
const HighLatency = 500 * time.Millisecond

// SweepTask runs Sweep in the worker. The interval keeps detection within
// HeartbeatTimeout plus 10 seconds.
func (s *Service) SweepTask(log *slog.Logger) periodic.Task {
	return periodic.Task{
		Name:     "node_health_sweep",
		Interval: 10 * time.Second,
		Run: func(ctx context.Context) error {
			n, err := s.Sweep(ctx)
			if n > 0 {
				log.WarnContext(ctx, "nodes missed their heartbeats", slog.Int("count", n))
			}
			return err
		},
	}
}

// pruneBatch bounds each DELETE so that pruning never holds long locks.
const pruneBatch = 10_000

// Prune deletes heartbeat samples older than HeartbeatRetention and
// enrolment tokens that expired more than HeartbeatRetention ago.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	var total int64
	for {
		tag, err := s.pool.Exec(ctx, `
			DELETE FROM vpn_node_heartbeats WHERE id IN (
				SELECT id FROM vpn_node_heartbeats WHERE received_at < now() - make_interval(secs => $1) LIMIT $2)`,
			HeartbeatRetention.Seconds(), pruneBatch)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < pruneBatch || ctx.Err() != nil {
			break
		}
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM vpn_node_enrolment_tokens WHERE expires_at < now() - make_interval(secs => $1)`,
		HeartbeatRetention.Seconds())
	if err != nil {
		return total, err
	}
	return total + tag.RowsAffected(), nil
}

// PruneTask runs Prune hourly in the worker.
func (s *Service) PruneTask(log *slog.Logger) periodic.Task {
	return periodic.Task{
		Name:     "node_heartbeat_prune",
		Interval: time.Hour,
		Run: func(ctx context.Context) error {
			n, err := s.Prune(ctx)
			if n > 0 {
				log.InfoContext(ctx, "pruned node heartbeat history", slog.Int64("rows", n))
			}
			return err
		},
	}
}
