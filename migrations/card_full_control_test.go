package migrations_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestCardFullControlMigration: after 00042 a staff batch may name its
// creator as approver only when self-approved, card suspension and reveal
// columns hold together, and the permissions go to the right roles.
// Rolling back refuses while a card is suspended, forgets the approver of a
// self-approved batch (so the earlier rule holds) and keeps it usable.
func TestCardFullControlMigration(t *testing.T) {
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

	var grants map[string]bool
	readGrants := func() {
		t.Helper()
		grants = map[string]bool{}
		rows, err := pool.Query(ctx, `SELECT r.name || ' ' || rp.permission FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
			WHERE rp.permission IN ('cards:reveal', 'cards:approve_own')`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var g string
			if err := rows.Scan(&g); err != nil {
				t.Fatal(err)
			}
			grants[g] = true
		}
	}
	readGrants()
	if len(grants) != 3 || !grants["superadmin cards:reveal"] || !grants["admin cards:reveal"] || !grants["superadmin cards:approve_own"] {
		t.Fatalf("grants %v", grants)
	}

	var planID, maker, batch, card string
	if err := pool.QueryRow(ctx, `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('cards', 'Cards', 30, 1) RETURNING id`).
		Scan(&planID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('boss@example.com', '!') RETURNING id`).Scan(&maker); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO card_batches (name, plan_id, count, created_by, approved_at, approved_by, self_approved)
		VALUES ('Mine', $1, 1, $2, now(), $2, true) RETURNING id`, planID, maker).Scan(&batch); err != nil {
		t.Fatalf("self-approved batch refused: %v", err)
	}
	for name, q := range map[string]string{
		"creator approves without self_approved": `INSERT INTO card_batches (name, plan_id, count, created_by, approved_at, approved_by)
			VALUES ('X', '` + planID + `', 1, '` + maker + `', now(), '` + maker + `')`,
		"self_approved while pending": `INSERT INTO card_batches (name, plan_id, count, created_by, self_approved)
			VALUES ('X', '` + planID + `', 1, '` + maker + `', true)`,
	} {
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := pool.QueryRow(ctx, `INSERT INTO cards (batch_id, code_hash, code_hint, serial) VALUES ($1, decode(repeat('01', 32), 'hex'), '1234', 1) RETURNING id`,
		batch).Scan(&card); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"suspended without reason":       `UPDATE cards SET suspended_at = now() WHERE id = '` + card + `'`,
		"reason without suspension":      `UPDATE cards SET suspend_reason = 'x' WHERE id = '` + card + `'`,
		"subscription flag alone":        `UPDATE cards SET subscription_suspended = true WHERE id = '` + card + `'`,
		"revealed without a count":       `UPDATE cards SET revealed_at = now() WHERE id = '` + card + `'`,
		"counted without a time":         `UPDATE cards SET reveal_count = 1 WHERE id = '` + card + `'`,
		"empty suspension reason":        `UPDATE cards SET suspended_at = now(), suspend_reason = '' WHERE id = '` + card + `'`,
		"revealer without a reveal time": `UPDATE cards SET revealed_by = '` + maker + `' WHERE id = '` + card + `'`,
	} {
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	must(`UPDATE cards SET revealed_at = now(), revealed_by = $2, reveal_count = 1 WHERE id = $1`, card, maker)
	must(`UPDATE cards SET suspended_at = now(), suspended_by = $2, suspend_reason = 'lost' WHERE id = $1`, card, maker)

	// Rolling back refuses while the card is suspended.
	if _, err := m.DownTo(ctx, 41); err == nil {
		t.Fatal("rolled back with a suspended card")
	}
	must(`UPDATE cards SET suspended_at = NULL, suspended_by = NULL, suspend_reason = NULL WHERE id = $1`, card)
	if _, err := m.DownTo(ctx, 41); err != nil {
		t.Fatal(err)
	}
	var approvedAt, approvedBy *string
	if err := pool.QueryRow(ctx, `SELECT approved_at::text, approved_by::text FROM card_batches WHERE id = $1`, batch).
		Scan(&approvedAt, &approvedBy); err != nil || approvedAt == nil || approvedBy != nil {
		t.Fatalf("self-approved batch after rollback: approved_at=%v approved_by=%v %v", approvedAt, approvedBy, err)
	}
	readGrants()
	if len(grants) != 0 {
		t.Fatalf("grants after rollback %v", grants)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
}
