package migrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestCustomerWalletsMigration: the constraints of 00076, what the
// application role may not change, and the way down and up again.
func TestCustomerWalletsMigration(t *testing.T) {
	ctx := context.Background()
	dsn := dbtest.NewDatabase(t)
	m, err := database.NewMigratorFromURL(dsn, migrations.FS, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	refused := func(constraint, q string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, q, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Errorf("%s: want %s, got %v", q, constraint, err)
		}
	}
	user := func(email string) (id string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := user("a@example.com"), user("b@example.com")

	refused("wallet_settings_pkey", `INSERT INTO wallet_settings DEFAULT VALUES`)
	refused("wallet_settings_one_row", `INSERT INTO wallet_settings (singleton) VALUES (false)`)
	refused("wallet_settings_bkash_format", `UPDATE wallet_settings SET bkash_number = '0171234567'`)
	refused("wallet_settings_nagad_format", `UPDATE wallet_settings SET nagad_number = '+8801712345678'`)
	must(`UPDATE wallet_settings SET bkash_number = '01712345678'`)

	must(`INSERT INTO customer_wallets (user_id, currency) VALUES ($1, 'BDT')`, a)
	refused("customer_wallets_balance_range", `UPDATE customer_wallets SET balance_minor = -1`)

	topup := `INSERT INTO wallet_topups (id, user_id, method, reference, amount_minor, currency, status, decided_at, reject_reason)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, 'BDT', $5, CASE WHEN $5 <> 'pending' THEN now() END, $6)`
	must(topup, a, "bkash", "9KD3XY71QA", 100, "pending", nil)
	// A reference is taken for everybody, whatever the method, until the
	// top-up is rejected or cancelled.
	refused("wallet_topups_reference_uq", topup, a, "bkash", "9KD3XY71QA", 100, "pending", nil)
	refused("wallet_topups_reference_uq", topup, b, "bkash", "9KD3XY71QA", 100, "pending", nil)
	refused("wallet_topups_reference_uq", topup, b, "nagad", "9KD3XY71QA", 100, "approved", nil)
	must(topup, b, "bkash", "9KD3XY71QA", 100, "rejected", "Not received")
	must(topup, a, "bkash", "9KD3XY71QC", 100, "approved", nil)
	refused("wallet_topups_reference_uq", topup, b, "bkash", "9KD3XY71QC", 100, "pending", nil)
	must(topup, b, "bkash", "9KD3XY71QD", 100, "cancelled", nil)
	must(topup, b, "bkash", "9KD3XY71QD", 100, "pending", nil)
	refused("wallet_topups_reference_format", topup, a, "bkash", "9kd3xy71qa", 100, "pending", nil)
	refused("wallet_topups_reference_format", topup, a, "bank", "FT 2026-1", 100, "pending", nil)
	refused("wallet_topups_method_valid", topup, a, "card", "9KD3XY71QB", 100, "pending", nil)
	refused("wallet_topups_amount_range", topup, a, "bkash", "9KD3XY71QB", 0, "pending", nil)
	refused("wallet_topups_reason_consistency", topup, a, "bkash", "9KD3XY71QB", 100, "rejected", nil)
	refused("wallet_topups_decided_consistency", `UPDATE wallet_topups SET decided_at = now() WHERE status = 'pending'`)

	ledger := `INSERT INTO customer_wallet_transactions (user_id, kind, amount_minor, balance_after, currency, topup_id, description)
		VALUES ($1, $2, $3, $4, 'BDT', (SELECT id FROM wallet_topups WHERE $5 AND status = 'approved' AND user_id = $1), 'x')`
	must(ledger, a, "topup", 100, 100, true)
	refused("customer_wallet_transactions_topup_uq", ledger, a, "topup", 100, 200, true)
	refused("customer_wallet_transactions_sign", ledger, a, "topup", -100, 0, true)
	refused("customer_wallet_transactions_sign", ledger, a, "forfeit", 100, 200, false)
	refused("customer_wallet_transactions_sign", ledger, a, "adjustment", 0, 100, false)
	refused("customer_wallet_transactions_balance_range", ledger, a, "adjustment", -200, -100, false)
	refused("customer_wallet_transactions_topup_consistency", ledger, a, "topup", 100, 200, false)
	refused("customer_wallet_transactions_payment_consistency", ledger, a, "purchase", -100, 0, false)
	refused("customer_wallet_transactions_wallet_fk", ledger, b, "adjustment", 100, 100, false)

	for raw, want := range map[string]string{
		"9KD3XY71QA": "9KD3XY71QA", " 9kd3 xy71-qa\u200b": "9KD3XY71QA", "TrxID: 9KD3XY71QA": "9KD3XY71QA",
		"bKash TrxID 9KD3XY71QA": "9KD3XY71QA", "৯KD৩XY৭১QA": "9KD3XY71QA", "9KD3\u00a0XY71\u202fQA": "9KD3XY71QA",
		"FT/2026.1": "FT20261", "a-1": "", "নগদ": "", "": "",
	} {
		var got *string
		if err := pool.QueryRow(ctx, `SELECT payment_reference_key($1)`, raw).Scan(&got); err != nil || (got == nil) != (want == "") || (got != nil && *got != want) {
			t.Errorf("payment_reference_key(%q) = %v, want %q (%v)", raw, got, want, err)
		}
	}

	asApp := func(q string) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE routevpn_app`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, q)
			return err
		})
	}
	for _, q := range []string{
		`UPDATE customer_wallet_transactions SET amount_minor = 1`, `DELETE FROM customer_wallet_transactions`,
		`TRUNCATE customer_wallet_transactions`, `UPDATE wallet_topups SET amount_minor = 5`, `UPDATE wallet_topups SET reference = 'ABCD'`,
		`UPDATE wallet_topups SET user_id = user_id`, `DELETE FROM wallet_topups`, `DELETE FROM customer_wallets`,
		`UPDATE customer_wallets SET user_id = user_id`, `DELETE FROM wallet_settings`,
	} {
		var pgErr *pgconn.PgError
		if err := asApp(q); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s as routevpn_app: %v", q, err)
		}
	}
	for _, q := range []string{
		`SELECT payment_reference_key('x')`, `SELECT 1 FROM customer_wallets FOR UPDATE`, `SELECT 1 FROM wallet_topups FOR UPDATE`, `UPDATE customer_wallets SET balance_minor = 100`,
		`UPDATE wallet_topups SET status = 'rejected', reject_reason = 'x', decided_at = now(), decided_by = user_id WHERE status = 'pending'`,
		`UPDATE wallet_settings SET bkash_number = NULL, nagad_number = '01812345678', updated_at = now()`,
	} {
		if err := asApp(q); err != nil {
			t.Errorf("%s as routevpn_app: %v", q, err)
		}
	}
	// The owner is stopped by the trigger.
	if _, err := pool.Exec(ctx, `DELETE FROM customer_wallet_transactions`); err == nil {
		t.Error("the ledger allowed a delete")
	}
	must(`INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'wallet_topped_up', 'a', '{}')`, a)

	if _, err := m.DownTo(ctx, 75); err != nil {
		t.Fatalf("down: %v", err)
	}
	refused("notifications_template_valid", `INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'wallet_topped_up', 'b', '{}')`, a)
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
