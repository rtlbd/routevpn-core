// Package retention deletes detail rows that are no longer needed, in small
// batches, from a periodic worker task (ADR-0023).
//
// Where devices connect from (ADR-0049 §6) is pruned too: the connect
// history (device_connections) and the devices' last address and location,
// which are cleared rather than deleted.
//
// Never pruned: the audit log, subscription history, the money and wallet
// ledgers, invoices and payments, and the usage totals (usage_daily,
// usage_terms), which are the roll-up of the usage ledger. Other prunes live
// with their modules: jobs (queue runner), authentication tokens and
// sessions (auth_cleanup), idempotency keys, node heartbeats and enrolment
// tokens, agent commands, and Core processes that stopped reporting
// (system_sample).
package retention

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// Batch bounds each DELETE, so pruning never holds long locks or produces
// large transactions.
const Batch = 5000

// maxBatchesPerRun bounds one run; the backlog continues on the next run.
const maxBatchesPerRun = 200

// rule is one pruned table: how to delete one batch older than a cutoff.
type rule struct {
	table string
	days  int
	// query deletes (for devices and vpn_session_addresses: clears) at most $2 rows older than $1
	// and returns nothing, or, when counted, the number deleted.
	query string
	// counted is true when the query returns the number of rows deleted.
	counted bool
}

// Service runs the prunes.
type Service struct {
	pool    *pgxpool.Pool
	rules   []rule
	log     *slog.Logger
	deleted *prometheus.CounterVec
}

// New returns the service; reg may be nil.
func New(pool *pgxpool.Pool, cfg config.RetentionConfig, log *slog.Logger, reg prometheus.Registerer) (*Service, error) {
	s := &Service{pool: pool, log: log,
		deleted: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "retention", Name: "deleted_total",
			Help: "Rows deleted by the data retention task, by table (for devices: devices whose last address and location were cleared; for vpn_session_addresses: sessions whose addresses were cleared)."}, []string{"table"}),
		rules: []rule{
			// Only prune_usage_ledger may delete ledger rows (migration 00021).
			{table: "usage_ledger", days: cfg.UsageLedgerDays, counted: true,
				query: `SELECT prune_usage_ledger($1, $2)`},
			// Pending notifications are never pruned: they are still to be sent.
			{table: "notifications", days: cfg.NotificationsDays,
				query: `DELETE FROM notifications WHERE id IN (SELECT id FROM notifications
					WHERE status <> 'pending' AND created_at < $1 ORDER BY created_at LIMIT $2)`},
			// Only processed events. A provider redelivering a pruned event
			// creates a new event and job (keyed on the event row); processing
			// it again finds the payment already settled and changes nothing
			// (TestCheckoutWebhookAndFulfilment).
			{table: "payment_events", days: cfg.PaymentEventsDays,
				query: `DELETE FROM payment_events WHERE id IN (SELECT id FROM payment_events
					WHERE processed_at IS NOT NULL AND processed_at < $1 ORDER BY processed_at LIMIT $2)`},
			// Only ended sessions; open ones are still in use.
			{table: "vpn_sessions", days: cfg.VPNSessionsDays,
				query: `DELETE FROM vpn_sessions WHERE id IN (SELECT id FROM vpn_sessions
					WHERE ended_at IS NOT NULL AND ended_at < $1 ORDER BY ended_at LIMIT $2
					FOR UPDATE SKIP LOCKED)`},
			// Where VPN connections came from (ADR-0058 §7), personal data:
			// the sessions stay, their addresses and countries are cleared
			// after the window of ADR-0049's records, also where sessions
			// are kept longer or forever (vpn_sessions_origin_ended_idx).
			// Deleting an account erases them at once, but a release from
			// before ADR-0058 (a rollback, a rolling upgrade) does not:
			// what it left is erased here, whatever its age.
			{table: "vpn_session_addresses", days: cfg.DeviceConnectionsDays, counted: true,
				query: `WITH old AS (
					    SELECT id FROM vpn_sessions WHERE ended_at IS NOT NULL AND first_ip IS NOT NULL AND ended_at < $1
					    ORDER BY ended_at LIMIT $2 FOR UPDATE SKIP LOCKED
					), orphaned AS (
					    SELECT s.id FROM users u JOIN vpn_sessions s ON s.user_id = u.id
					    WHERE u.status = 'deleted' AND s.first_ip IS NOT NULL LIMIT $2 FOR UPDATE OF s SKIP LOCKED
					), cleared AS (
					    UPDATE vpn_sessions SET first_ip = NULL, first_country = NULL, last_ip = NULL, last_country = NULL
					    WHERE id IN (SELECT id FROM old UNION SELECT id FROM orphaned)
					    RETURNING 1
					)
					SELECT count(*) FROM cleared`},
			{table: "vpn_peer_events", days: cfg.PeerEventsDays,
				query: `DELETE FROM vpn_peer_events WHERE id IN (SELECT id FROM vpn_peer_events
					WHERE created_at < $1 ORDER BY created_at LIMIT $2)`},
			// The node change log (ADR-0048 decisions 8 and 27): the
			// active-node window is the retention window ($1). A sealed
			// change is kept while its node has a sync row, was in
			// contact within the window (a heartbeat: last_heartbeat_at
			// survives a closed stream, stream_seen_at does not) and
			// has not durably stored it (revision > durable_revision);
			// a node away longer gets a full snapshot when it returns.
			// A pending change (revision NULL) of a sync node is never
			// pruned: it has no revision yet, so its loss could not be
			// detected as a gap and the node would never receive it.
			// Rows of nodes without a sync row are pruned by age.
			// Hard cap: a sealed change older than four windows is
			// pruned whatever its node, so a node that heartbeats but
			// never stores bounds the log; it gets a cursor_pruned
			// snapshot instead. The cap is now - 4 windows =
			// $1 - 3 * (now() - $1), so the rule still binds only the
			// cutoff and the batch. Pending rows have no cap.
			{table: "vpn_node_changes", days: cfg.NodeChangesDays,
				query: `DELETE FROM vpn_node_changes WHERE id IN (SELECT c.id FROM vpn_node_changes c
					WHERE c.created_at < $1
					  AND ((c.revision IS NOT NULL AND c.created_at < $1::timestamptz - 3 * (now() - $1::timestamptz))
					       OR NOT EXISTS (SELECT 1 FROM vpn_node_sync s LEFT JOIN vpn_node_status ns ON ns.node_id = s.node_id
					                      WHERE s.node_id = c.node_id
					                        AND (c.revision IS NULL
					                             OR (c.revision > s.durable_revision AND ns.last_heartbeat_at >= $1))))
					ORDER BY c.created_at LIMIT $2)`},
			// The worker's samples of the Core server (ADR-0044); the
			// primary key is the sample's minute.
			{table: "core_host_samples", days: cfg.SystemSamplesDays,
				query: `DELETE FROM core_host_samples WHERE sampled_at IN (SELECT sampled_at FROM core_host_samples
					WHERE sampled_at < $1 ORDER BY sampled_at LIMIT $2)`},
			// Where devices connect from (ADR-0049 §6), personal data.
			// A device's last known location is cleared once it is older
			// than the window (devices_last_location_idx); its last
			// address too, unless a connect within the window (a row
			// kept below) set it. The outer condition is checked again
			// on a row a connect changed meanwhile, so a fresh location
			// stays; a fresh address may be cleared in that race, which
			// only ever drops data.
			{table: "devices", days: cfg.DeviceConnectionsDays,
				query: `UPDATE devices d SET last_country = NULL, last_city = NULL, last_lat = NULL, last_lon = NULL,
					       last_location_at = NULL,
					       last_ip = CASE WHEN recent.id IS NULL THEN NULL ELSE d.last_ip END,
					       last_via_node = CASE WHEN recent.id IS NULL THEN NULL ELSE d.last_via_node END
					FROM (SELECT id FROM devices WHERE last_location_at < $1 ORDER BY last_location_at LIMIT $2) old
					LEFT JOIN LATERAL (SELECT c.id FROM device_connections c
					                   WHERE c.device_id = old.id AND c.connected_at >= $1 LIMIT 1) recent ON true
					WHERE d.id = old.id AND d.last_location_at < $1`},
			// The connect history. Deleting a device's last row older
			// than the window also clears the device's last address,
			// which that connect set: every connect writes a row, so a
			// device without a row within the window has not connected
			// within it (one that only ever came through a node has no
			// last_location_at for the rule above to find). Counted by
			// the rows deleted.
			{table: "device_connections", days: cfg.DeviceConnectionsDays, counted: true,
				query: `WITH gone AS (
					    DELETE FROM device_connections WHERE id IN (SELECT id FROM device_connections
					        WHERE connected_at < $1 ORDER BY connected_at LIMIT $2)
					    RETURNING device_id
					), cleared AS (
					    UPDATE devices d SET last_ip = NULL, last_via_node = NULL
					    WHERE d.id IN (SELECT device_id FROM gone)
					      AND (d.last_ip IS NOT NULL OR d.last_via_node IS NOT NULL)
					      AND NOT EXISTS (SELECT 1 FROM device_connections c
					                      WHERE c.device_id = d.id AND c.connected_at >= $1)
					    RETURNING 1
					)
					SELECT count(*) FROM gone`},
		},
	}
	if reg != nil {
		if err := reg.Register(s.deleted); err != nil {
			return nil, err
		}
	}
	for _, r := range s.rules {
		s.deleted.WithLabelValues(r.table)
	}
	return s, nil
}

// Run prunes every table once and returns the rows deleted per table. A
// table's window is measured from the database clock.
func (s *Service) Run(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	for _, r := range s.rules {
		if r.days == 0 {
			continue
		}
		var cutoff time.Time
		if err := s.pool.QueryRow(ctx, `SELECT now() - make_interval(days => $1)`, r.days).Scan(&cutoff); err != nil {
			return out, err
		}
		for range maxBatchesPerRun {
			var n int64
			if r.counted {
				if err := s.pool.QueryRow(ctx, r.query, cutoff, Batch).Scan(&n); err != nil {
					return out, err
				}
			} else {
				tag, err := s.pool.Exec(ctx, r.query, cutoff, Batch)
				if err != nil {
					return out, err
				}
				n = tag.RowsAffected()
			}
			out[r.table] += n
			s.deleted.WithLabelValues(r.table).Add(float64(n))
			if n < Batch || ctx.Err() != nil {
				break
			}
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
	return out, nil
}

// Task runs Run hourly in the worker.
func (s *Service) Task() periodic.Task {
	return periodic.Task{Name: "data_retention", Interval: time.Hour, Run: func(ctx context.Context) error {
		out, err := s.Run(ctx)
		for table, n := range out {
			if n > 0 {
				s.log.InfoContext(ctx, "pruned old rows", slog.String("table", table), slog.Int64("rows", n))
			}
		}
		return err
	}}
}
