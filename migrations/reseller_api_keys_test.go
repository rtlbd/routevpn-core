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

// TestResellerAPIKeysMigration: 00073 and 00074 on a database that already
// has a reseller with a ledger row, the constraints, what the application
// role may not change, and the way down and up again.
func TestResellerAPIKeysMigration(t *testing.T) {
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
	if _, err := m.DownTo(ctx, 72); err != nil {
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
	const (
		rid = "0190a000-0000-7000-8000-000000000001"
		kid = "0190a000-0000-7000-8000-000000000002"
	)
	var uid string
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('r@example.com', '!') RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	ledger := `INSERT INTO reseller_transactions (reseller_id, kind, amount_minor, balance_after, currency, description) VALUES ('` + rid + `', 'credit', 100, 100, 'BDT', 'x')`
	must(`INSERT INTO resellers (id, user_id, name, currency, balance_minor) VALUES ($1, $2, 'Shop', 'BDT', 100)`, rid, uid)
	must(ledger)

	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up with data: %v", err)
	}
	var enabled bool
	if err := pool.QueryRow(ctx, `SELECT api_enabled FROM resellers WHERE id = $1`, rid).Scan(&enabled); err != nil || enabled {
		t.Fatalf("existing reseller: enabled %t, %v", enabled, err)
	}
	// What the previous release writes still fits.
	must(ledger)

	refused("resellers_api_enabled_has_limit", `UPDATE resellers SET api_enabled = true WHERE id = $1`, rid)
	refused("resellers_api_daily_limit_range", `UPDATE resellers SET api_daily_limit_minor = 0 WHERE id = $1`, rid)
	must(`UPDATE resellers SET api_enabled = true, api_daily_limit_minor = 5 WHERE id = $1`, rid)

	insert := `INSERT INTO reseller_api_keys (id, reseller_id, name, key_hash, key_hint, scopes, daily_limit_minor) VALUES ($1, '` + rid + `', $2, decode(repeat($3, 32), 'hex'), $4, $5, $6)`
	must(insert, kid, "Shop", "ab", "a_-9", []string{"cards"}, 5)
	other := "0190a000-0000-7000-8000-000000000003"
	refused("reseller_api_keys_hash_uq", insert, other, "Copy", "ab", "aaaa", []string{}, nil)
	refused("reseller_api_keys_hash_length", `UPDATE reseller_api_keys SET key_hash = '\x00' WHERE id = $1`, kid)
	refused("reseller_api_keys_name_length", insert, other, "", "cd", "aaaa", []string{}, nil)
	refused("reseller_api_keys_hint_format", insert, other, "X", "cd", "aaaaa", []string{}, nil)
	refused("reseller_api_keys_scopes_valid", insert, other, "X", "cd", "aaaa", []string{"admin"}, 5)
	refused("reseller_api_keys_limit_range", insert, other, "X", "cd", "aaaa", []string{"cards"}, 0)
	refused("reseller_api_keys_limit_matches_scopes", insert, other, "X", "cd", "aaaa", []string{"cards"}, nil)
	refused("reseller_api_keys_limit_matches_scopes", insert, other, "X", "cd", "aaaa", []string{}, 5)
	refused("reseller_transactions_api_key_purchase", `INSERT INTO reseller_transactions (reseller_id, kind, amount_minor, balance_after, currency, description, api_key_id)
		VALUES ($1, 'credit', 100, 100, 'BDT', 'x', $2)`, rid, kid)
	must(`INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'reseller_api_key_created', 'a', '{}')`, uid)

	// The application role: revoking and the last use only, no deleting.
	asApp := func(q string, args ...any) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE routevpn_app`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, q, args...)
			return err
		})
	}
	for _, q := range []string{
		`DELETE FROM reseller_api_keys`, `UPDATE reseller_api_keys SET scopes = '{}', daily_limit_minor = NULL`,
		`UPDATE reseller_api_keys SET key_hash = key_hash`, `UPDATE reseller_api_keys SET allowed_ips = '{}'`,
		`UPDATE reseller_card_orders SET reference = 'x'`, `DELETE FROM reseller_card_orders`,
	} {
		var pgErr *pgconn.PgError
		if err := asApp(q); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s as routevpn_app: %v", q, err)
		}
	}
	if err := asApp(`UPDATE reseller_api_keys SET last_used_at = now(), last_used_ip = '203.0.113.7', revoked_at = now(), revoked_by = $1`, uid); err != nil {
		t.Errorf("revoking as routevpn_app: %v", err)
	}

	var unvalidated int
	var index bool
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_constraint WHERE NOT convalidated AND conname IN ('resellers_api_daily_limit_range',
			'resellers_api_enabled_has_limit', 'reseller_transactions_api_key_fk', 'reseller_transactions_api_key_purchase')),
		EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = 'reseller_transactions_api_idx'::regclass AND indisvalid)`).Scan(&unvalidated, &index); err != nil {
		t.Fatal(err)
	}
	if unvalidated != 0 || !index {
		t.Fatalf("%d constraints not validated, index %t", unvalidated, index)
	}

	if _, err := m.DownTo(ctx, 72); err != nil {
		t.Fatalf("down: %v", err)
	}
	refused("notifications_template_valid", `INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'reseller_api_key_created', 'b', '{}')`, uid)
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
