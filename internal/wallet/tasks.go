package wallet

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// Reconcile checks every wallet against its ledger: the balance equals the
// sum of its rows, and each row's balance_after continues the previous one.
// It returns the customers whose wallet does not reconcile.
func Reconcile(ctx context.Context, db database.DBTX) ([]uuid.UUID, error) {
	rows, err := db.Query(ctx, `
		WITH t AS (
		    SELECT user_id, amount_minor, balance_after, sum(amount_minor) OVER (PARTITION BY user_id ORDER BY id) AS running
		    FROM customer_wallet_transactions),
		l AS (
		    SELECT user_id, sum(amount_minor) AS total, bool_or(running <> balance_after) AS broken FROM t GROUP BY user_id)
		SELECT w.user_id FROM customer_wallets w LEFT JOIN l ON l.user_id = w.user_id
		WHERE w.balance_minor <> COALESCE(l.total, 0) OR COALESCE(l.broken, false)
		ORDER BY w.user_id`)
	if err != nil {
		return nil, fmt.Errorf("wallet: reconcile: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// Tasks are the worker's: wallet_reconcile checks the books once a day
// (alert RouteVPNWalletUnreconciled), and wallet_status measures every
// minute how long top-ups wait (alert RouteVPNWalletTopupsWaiting). Every
// worker replica exports what its own runs found; the alerts take the
// maximum. reg may be nil.
func Tasks(db database.DBTX, log *slog.Logger, reg prometheus.Registerer) ([]periodic.Task, error) {
	unreconciled := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "wallet", Name: "unreconciled",
		Help: "Customer wallets whose balance or running balances do not equal their ledger, as of the last wallet_reconcile run."})
	oldest := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "wallet", Name: "oldest_pending_topup_seconds",
		Help: "Age of the oldest top-up waiting for a decision (database clock), as of the last wallet_status run; 0 when none."})
	if reg != nil {
		for _, c := range []prometheus.Collector{unreconciled, oldest} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return []periodic.Task{
		{Name: "wallet_reconcile", Interval: 24 * time.Hour, Timeout: 10 * time.Minute, Run: func(ctx context.Context) error {
			bad, err := Reconcile(ctx, db)
			if err != nil {
				return err
			}
			unreconciled.Set(float64(len(bad)))
			for i, id := range bad {
				if i == 20 {
					break // enough to start with; the gauge has the number
				}
				log.ErrorContext(ctx, "wallet does not match its ledger", slog.String("user_id", id.String()))
			}
			return nil
		}},
		{Name: "wallet_status", Interval: time.Minute, Run: func(ctx context.Context) error {
			var age float64
			if err := db.QueryRow(ctx, `SELECT COALESCE(extract(epoch FROM now() - min(created_at)), 0)::float8
				FROM wallet_topups WHERE status = 'pending'`).Scan(&age); err != nil {
				return fmt.Errorf("wallet: oldest pending top-up: %w", err)
			}
			oldest.Set(age)
			return nil
		}},
	}, nil
}
