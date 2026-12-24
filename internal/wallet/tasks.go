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

// Reconcile checks every wallet against what is recorded about its money:
//
//   - the balance equals the sum of its ledger rows, and each row's
//     balance_after continues the previous one;
//   - an approved top-up has exactly one ledger row, of its customer and
//     amount, and any other top-up has none;
//   - a payment with the wallet was debited once in full, and what was
//     refunded of it was credited; no other payment has rows in a wallet.
//
// It returns the customers for whom something does not match.
func Reconcile(ctx context.Context, db database.DBTX) ([]uuid.UUID, error) {
	rows, err := db.Query(ctx, `
		WITH t AS (
		    SELECT user_id, amount_minor, balance_after, sum(amount_minor) OVER (PARTITION BY user_id ORDER BY id) AS running
		    FROM customer_wallet_transactions),
		l AS (
		    SELECT user_id, sum(amount_minor) AS total, bool_or(running <> balance_after) AS broken FROM t GROUP BY user_id)
		SELECT w.user_id FROM customer_wallets w LEFT JOIN l ON l.user_id = w.user_id
		WHERE w.balance_minor <> COALESCE(l.total, 0) OR COALESCE(l.broken, false)
		UNION
		SELECT u.user_id FROM wallet_topups u LEFT JOIN customer_wallet_transactions c ON c.topup_id = u.id
		GROUP BY u.id
		HAVING count(c.id) <> CASE WHEN u.status = 'approved' THEN 1 ELSE 0 END
		    OR COALESCE(bool_or(c.user_id <> u.user_id OR c.amount_minor <> u.amount_minor OR c.currency <> u.currency), false)
		UNION
		SELECT p.user_id FROM payments p LEFT JOIN customer_wallet_transactions c ON c.payment_id = p.id
		WHERE p.provider = 'wallet' OR c.id IS NOT NULL
		GROUP BY p.id
		HAVING p.provider <> 'wallet'
		    OR COALESCE(sum(c.amount_minor) FILTER (WHERE c.kind = 'purchase'), 0) <> -p.amount_minor
		    OR COALESCE(sum(c.amount_minor) FILTER (WHERE c.kind = 'refund'), 0) <> p.refunded_minor
		    OR COALESCE(bool_or(c.user_id <> p.user_id OR c.currency <> p.currency), false)
		ORDER BY 1`)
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
		Help: "Customers whose wallet balance, ledger, top-ups or payments with the wallet do not match each other, as of the last wallet_reconcile run."})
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
