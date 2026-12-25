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

// TestPlanChangesMigration: 00078 over existing rows, its constraints and
// grants, and the way down and up again.
func TestPlanChangesMigration(t *testing.T) {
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
	if _, err := m.DownTo(ctx, 77); err != nil {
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
	// A customer of the release before.
	user := id(`INSERT INTO users (email, password_hash) VALUES ('a@example.com', '!') RETURNING id`)
	plan := id(`INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('gold', 'Gold', 30, 1) RETURNING id`)
	sub := id(`INSERT INTO subscriptions (user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit, tier, allowed_regions, starts_at, ends_at)
		VALUES ($1, $2, 'active', 'admin', 'gold', 'Gold', 30, 1, 'standard', '{}', now(), now() + interval '30 days') RETURNING id`, user, plan)
	must(`INSERT INTO wallet_auto_renewals (user_id, enabled, subscription_id, plan_id, agreed_minor, currency, agreed_days) VALUES ($1, true, $2, $3, 30000, 'BDT', 30)`, user, sub, plan)
	event := `INSERT INTO subscription_history (subscription_id, event, from_status, to_status, ends_at_before, ends_at_after, actor_type) VALUES ($1, 'plan_changed', 'active', 'active', now(), now(), 'system')`
	refused("subscription_history_event_valid", event, sub)

	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	var kept bool
	if err := pool.QueryRow(ctx, `SELECT s.terms_from IS NULL AND s.terms_base = 0 AND r.next_plan_id IS NULL AND r.enabled
		FROM subscriptions s JOIN wallet_auto_renewals r ON r.subscription_id = s.id`).Scan(&kept); err != nil || !kept {
		t.Fatalf("existing rows changed: %v", err)
	}
	must(event, sub)
	refused("subscriptions_terms_consistency", `UPDATE subscriptions SET terms_from = now()`)
	refused("subscriptions_terms_consistency", `UPDATE subscriptions SET terms_base = 1`)
	refused("subscriptions_terms_consistency", `UPDATE subscriptions SET terms_from = now(), terms_base = -1`)
	refused("subscriptions_terms_consistency", `UPDATE subscriptions SET terms_first_bytes = 1`)
	refused("subscriptions_terms_consistency", `UPDATE subscriptions SET terms_from = now(), terms_base = 1, terms_first_bytes = 0`)
	must(`UPDATE subscriptions SET terms_from = now(), terms_base = 1, terms_first_bytes = 1`)
	next := `UPDATE wallet_auto_renewals SET next_plan_id = $1, next_minor = $2, next_days = $3`
	for _, bad := range [][]any{{plan, nil, 30}, {plan, 100, nil}, {nil, 100, 30}, {plan, 0, 30}, {plan, 100, 0}, {plan, 1_000_000_000_001, 30}} {
		refused("wallet_auto_renewals_next_consistency", next, bad...)
	}
	refused("wallet_auto_renewals_next_plan_fk", next, user, 100, 30)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE routevpn_app`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET terms_from = now(), terms_base = 2`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, next, plan, 100, 30)
		return err
	}); err != nil {
		t.Fatalf("as routevpn_app: %v", err)
	}
	// The release before turns automatic renewal off: the change goes too.
	// One that waits beside a renewal that is off stays.
	waits := func(want bool) {
		t.Helper()
		var got bool
		if err := pool.QueryRow(ctx, `SELECT next_plan_id IS NOT NULL FROM wallet_auto_renewals`).Scan(&got); err != nil || got != want {
			t.Fatalf("a change waits: %t %v, want %t", got, err, want)
		}
	}
	waits(true)
	must(`UPDATE wallet_auto_renewals SET enabled = false WHERE enabled`)
	waits(false)
	must(next, plan, 100, 30)
	must(`UPDATE wallet_auto_renewals SET enabled = false`)
	waits(true)

	if _, err := m.DownTo(ctx, 77); err != nil {
		t.Fatalf("down: %v", err)
	}
	refused("subscription_history_event_valid", event, sub)
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	must(event, sub)
}
