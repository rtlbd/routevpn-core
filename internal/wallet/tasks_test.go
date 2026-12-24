package wallet_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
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
			# HELP routevpn_wallet_unreconciled Customers whose wallet balance, ledger, top-ups or payments with the wallet do not match each other, as of the last wallet_reconcile run.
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

// TestReconcileFindsMissingAndForeignRows: the balance and the ledger agree
// in every case, but not with the top-ups and the payments.
func TestReconcileFindsMissingAndForeignRows(t *testing.T) {
	pool, _ := dbtest.NewMigratedOwnerPool(t)
	f := newFixture(t, pool)
	f.offer()
	a, b := f.customer(), f.customer()
	f.fund(b, 50_000)
	f.fund(a, 100_000)
	bought, err := f.pay.PayWithWallet(f.ctx, a, f.plan.ID, 30_000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pay.Refund(f.ctx, f.boss, bought.Payment.ID, 10_000, "partly"); err != nil {
		t.Fatal(err)
	}
	credited, err := f.svc.TopUp(f.ctx, f.boss, a.UserID, wallet.MethodCash, 5_000, "LAST-ROW-1")
	if err != nil {
		t.Fatal(err)
	}
	pending := f.submit(a, 7_000, "PENDING123")
	if _, err := f.pay.RecordManual(f.ctx, f.boss, a.UserID, f.plan.ID, "BDT", "BANK-1", ""); err != nil {
		t.Fatal(err)
	}
	f.booksBalance()

	pay, top := bought.Payment.ID, credited.ID
	setBalance := `UPDATE customer_wallets w SET balance_minor = (SELECT sum(amount_minor) FROM customer_wallet_transactions t WHERE t.user_id = w.user_id)`
	addRow := func(kind string, amount int) string {
		return fmt.Sprintf(`INSERT INTO customer_wallet_transactions (user_id, kind, amount_minor, balance_after, currency, payment_id, description)
			SELECT user_id, '%s', %d, balance_minor + %d, currency, $1, 'forged' FROM customer_wallets WHERE user_id = $2`, kind, amount, amount)
	}
	type step struct {
		q    string
		args []any
	}
	for name, steps := range map[string][]step{
		"approved without a ledger row": {{`UPDATE wallet_topups SET status = 'approved', decided_at = now() WHERE id = $1`, []any{pending.ID}}},
		"ledger row of a top-up removed": {{`DELETE FROM customer_wallet_transactions WHERE topup_id = $1`, []any{top}},
			{setBalance, nil}},
		"top-up of another amount":        {{`UPDATE wallet_topups SET amount_minor = 500 WHERE id = $1`, []any{top}}},
		"credited but no longer approved": {{`UPDATE wallet_topups SET status = 'cancelled', decided_by = NULL WHERE id = $1`, []any{top}}},
		"payment without a debit": {{`UPDATE payments SET provider = 'wallet', provider_ref = NULL WHERE user_id = $1 AND provider = 'manual'`,
			[]any{a.UserID}}},
		"debit of a payment that is not with the wallet": {{`UPDATE payments SET provider = 'manual' WHERE id = $1`, []any{pay}}},
		"debit of another amount": {{`UPDATE customer_wallet_transactions SET amount_minor = -29000 WHERE payment_id = $1 AND kind = 'purchase'`, []any{pay}},
			{`UPDATE customer_wallet_transactions SET balance_after = balance_after + 1000 WHERE user_id = $1 AND id >=
				(SELECT id FROM customer_wallet_transactions WHERE payment_id = $2 AND kind = 'purchase')`, []any{a.UserID, pay}},
			{setBalance, nil}},
		"refund not credited":         {{`UPDATE payments SET refunded_minor = 20000 WHERE id = $1`, []any{pay}}},
		"credited but not refunded":   {{addRow("refund", 2_000), []any{pay, a.UserID}}, {setBalance, nil}},
		"refund of a manual payment":  {{addRow("refund", 2_000), []any{f.manualPayment(a), a.UserID}}, {setBalance, nil}},
		"refund to another customer":  {{addRow("refund", 2_000), []any{pay, b.UserID}}, {setBalance, nil}},
		"top-up of another customer":  {{`UPDATE wallet_topups SET user_id = $2 WHERE id = $1`, []any{top, b.UserID}}},
		"refund counted, never given": {{`DELETE FROM customer_wallet_transactions WHERE topup_id = $1 OR (payment_id = $2 AND kind = 'refund')`, []any{top, pay}}, {setBalance, nil}},
	} {
		tx, err := pool.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Whoever can do this is the owner of the database.
		steps = append([]step{{`ALTER TABLE customer_wallet_transactions DISABLE TRIGGER USER`, nil}}, steps...)
		for _, s := range steps {
			tag, err := tx.Exec(f.ctx, s.q, s.args...)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !strings.HasPrefix(s.q, "ALTER") && tag.RowsAffected() == 0 {
				t.Fatalf("%s: %s changed nothing", name, s.q)
			}
		}
		// Nothing for the check of balances alone to find.
		var off int
		if err := tx.QueryRow(f.ctx, `SELECT count(*) FROM (SELECT t.balance_after, sum(t.amount_minor) OVER (PARTITION BY t.user_id ORDER BY t.id) AS running
			FROM customer_wallet_transactions t) r WHERE running <> balance_after`).Scan(&off); err != nil || off != 0 {
			t.Fatalf("%s: %d running balances are off (%v)", name, off, err)
		}
		want := a.UserID
		if name == "top-up of another customer" {
			want = b.UserID // whose top-up it says it is
		}
		if bad, err := wallet.Reconcile(f.ctx, tx); err != nil || len(bad) != 1 || bad[0] != want {
			t.Errorf("%s: found %v (%v), want %s", name, bad, err, want)
		}
		if err := tx.Rollback(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.booksBalance()
}

// manualPayment returns the customer's manual payment.
func (f *fixture) manualPayment(p *authctx.Principal) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `SELECT id FROM payments WHERE user_id = $1 AND provider = 'manual'`, p.UserID).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}
