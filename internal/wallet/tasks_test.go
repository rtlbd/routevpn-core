package wallet_test

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

// TestTasks: the reconciliation finds a changed balance and a forged ledger
// row, and the oldest top-up that waits is measured.
func TestTasks(t *testing.T) {
	// The owner: the application role may do none of this tampering.
	pool, _ := dbtest.NewMigratedOwnerPool(t)
	f := newFixture(t, pool)
	f.offer()
	reg := prometheus.NewRegistry()
	tasks, err := wallet.Tasks(pool, logger.Discard(), reg)
	if err != nil {
		t.Fatal(err)
	}
	gauges := func(unreconciled string) {
		t.Helper()
		for _, task := range tasks {
			if err := task.Run(f.ctx); err != nil {
				t.Fatalf("%s: %v", task.Name, err)
			}
		}
		if err := testutil.GatherAndCompare(reg, strings.NewReader(`
			# HELP routevpn_wallet_unreconciled Customer wallets whose balance or running balances do not equal their ledger, as of the last wallet_reconcile run.
			# TYPE routevpn_wallet_unreconciled gauge
			routevpn_wallet_unreconciled `+unreconciled+"\n"), "routevpn_wallet_unreconciled"); err != nil {
			t.Fatal(err)
		}
	}
	oldest := func() float64 {
		t.Helper()
		fams, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range fams {
			if m.GetName() == "routevpn_wallet_oldest_pending_topup_seconds" {
				return m.GetMetric()[0].GetGauge().GetValue()
			}
		}
		t.Fatal("no gauge")
		return 0
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(f.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}

	a, b := f.customer(), f.customer()
	f.fund(a, 50_000)
	f.fund(a, 10_000)
	f.fund(b, 50_000)
	gauges("0")
	if v := oldest(); v != 0 {
		t.Fatalf("nothing waits, but %v", v)
	}
	top := f.submit(b, 10_000, "OLDEST1234")
	exec(`UPDATE wallet_topups SET created_at = now() - interval '3 hours' WHERE id = $1`, top.ID)

	exec(`UPDATE customer_wallets SET balance_minor = balance_minor + 1 WHERE user_id = $1`, a.UserID)
	gauges("1")
	if v := oldest(); v < 10_800 || v > 11_000 {
		t.Fatalf("oldest pending: %v", v)
	}
	// A row whose running balance is wrong, although the sum is right.
	exec(`UPDATE customer_wallets SET balance_minor = balance_minor + 1 WHERE user_id = $1`, b.UserID)
	exec(`INSERT INTO customer_wallet_transactions (user_id, kind, amount_minor, balance_after, currency, description)
		VALUES ($1, 'adjustment', 1, 7, 'BDT', 'forged')`, b.UserID)
	gauges("2")
	bad, err := wallet.Reconcile(f.ctx, pool)
	if err != nil || len(bad) != 2 {
		t.Fatalf("reconcile: %v %v", bad, err)
	}
}
