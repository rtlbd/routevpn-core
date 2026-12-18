// Package retention deletes detail rows that are no longer needed, in small
// batches, from a periodic worker task (ADR-0023).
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
	// query deletes at most $2 rows older than $1 and returns nothing, or
	// (for the usage ledger) the number deleted.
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
			Help: "Rows deleted by the data retention task, by table."}, []string{"table"}),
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
					WHERE ended_at IS NOT NULL AND ended_at < $1 ORDER BY ended_at LIMIT $2)`},
			{table: "vpn_peer_events", days: cfg.PeerEventsDays,
				query: `DELETE FROM vpn_peer_events WHERE id IN (SELECT id FROM vpn_peer_events
					WHERE created_at < $1 ORDER BY created_at LIMIT $2)`},
			// The worker's samples of the Core server (ADR-0044); the
			// primary key is the sample's minute.
			{table: "core_host_samples", days: cfg.SystemSamplesDays,
				query: `DELETE FROM core_host_samples WHERE sampled_at IN (SELECT sampled_at FROM core_host_samples
					WHERE sampled_at < $1 ORDER BY sampled_at LIMIT $2)`},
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
