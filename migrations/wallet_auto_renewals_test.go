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

// TestWalletAutoRenewalsMigration: the constraints of 00077, what the
// application role may not change, and the way down and up again.
func TestWalletAutoRenewalsMigration(t *testing.T) {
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
	id := func(q string, args ...any) (id string) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a := id(`INSERT INTO users (email, password_hash) VALUES ('a@example.com', '!') RETURNING id`)
	b := id(`INSERT INTO users (email, password_hash) VALUES ('b@example.com', '!') RETURNING id`)
	plan := id(`INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('gold', 'Gold', 30, 1) RETURNING id`)

	sub := id(`INSERT INTO subscriptions (user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit, tier, allowed_regions, starts_at, ends_at)
		VALUES ($1, $2, 'active', 'admin', 'gold', 'Gold', 30, 1, 'standard', '{}', now(), now() + interval '30 days') RETURNING id`, a, plan)

	insert := `INSERT INTO wallet_auto_renewals (user_id, enabled, subscription_id, plan_id, agreed_minor, currency, agreed_days) VALUES ($1, true, $2, $3, $4, $5, $6)`
	must(insert, a, sub, plan, 30_000, "BDT", 30)
	refused("wallet_auto_renewals_pkey", insert, a, sub, plan, 30_000, "BDT", 30)
	refused("wallet_auto_renewals_agreed_range", insert, b, sub, plan, 0, "BDT", 30)
	refused("wallet_auto_renewals_agreed_range", insert, b, sub, plan, 1_000_000_000_001, "BDT", 30)
	refused("wallet_auto_renewals_currency_format", insert, b, sub, plan, 30_000, "bdt", 30)
	refused("wallet_auto_renewals_days_range", insert, b, sub, plan, 30_000, "BDT", 0)
	refused("wallet_auto_renewals_user_fk", insert, plan, sub, plan, 30_000, "BDT", 30)
	refused("wallet_auto_renewals_subscription_fk", insert, b, plan, plan, 30_000, "BDT", 30)
	refused("wallet_auto_renewals_plan_fk", insert, b, sub, a, 30_000, "BDT", 30)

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
		`DELETE FROM wallet_auto_renewals`, `TRUNCATE wallet_auto_renewals`, `UPDATE wallet_auto_renewals SET user_id = user_id`,
		`UPDATE wallet_auto_renewals SET created_at = now()`,
	} {
		var pgErr *pgconn.PgError
		if err := asApp(q); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s as routevpn_app: %v", q, err)
		}
	}
	for _, q := range []string{
		`SELECT 1 FROM wallet_auto_renewals FOR UPDATE`,
		`UPDATE wallet_auto_renewals SET enabled = false`,
		`INSERT INTO wallet_auto_renewals (user_id, enabled, subscription_id, plan_id, agreed_minor, currency, agreed_days)
			SELECT user_id, true, subscription_id, plan_id, 40000, 'BDT', 31 FROM wallet_auto_renewals
			ON CONFLICT (user_id) DO UPDATE SET enabled = EXCLUDED.enabled, subscription_id = EXCLUDED.subscription_id, plan_id = EXCLUDED.plan_id, agreed_minor = EXCLUDED.agreed_minor,
				currency = EXCLUDED.currency, agreed_days = EXCLUDED.agreed_days`,
	} {
		if err := asApp(q); err != nil {
			t.Errorf("%s as routevpn_app: %v", q, err)
		}
	}
	var touched bool
	if err := pool.QueryRow(ctx, `SELECT updated_at > created_at AND agreed_minor = 40000 FROM wallet_auto_renewals`).Scan(&touched); err != nil || !touched {
		t.Errorf("updated_at does not follow a change: %v", err)
	}

	notice := `INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, $2, 'x', '{}')`
	templates := []string{"subscription_renewed", "renewal_needs_money", "renewal_needs_agreement"}
	for _, tmpl := range append(templates, "wallet_topped_up") {
		must(notice, a, tmpl)
	}
	if _, err := m.DownTo(ctx, 76); err != nil {
		t.Fatalf("down: %v", err)
	}
	for _, tmpl := range templates {
		refused("notifications_template_valid", notice, b, tmpl)
	}
	must(notice, b, "wallet_topped_up")
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM notifications`).Scan(&left); err != nil || left != 2 {
		t.Errorf("%d notifications left, want the 2 of the older template (%v)", left, err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	must(insert, a, sub, plan, 30_000, "BDT", 30)
}
