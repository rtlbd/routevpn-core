package migrations_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestCardBatchApprovalMigration: batches made before migration 00032 count
// as approved, so cards already sold keep working; afterwards the database
// refuses a reseller batch without approval and a self-approved batch, and
// rolling back removes batches still waiting for approval.
func TestCardBatchApprovalMigration(t *testing.T) {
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
	if _, err := m.DownTo(ctx, 31); err != nil {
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
	var planID, maker, other, old string
	if err := pool.QueryRow(ctx, `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('cards', 'Cards', 30, 1) RETURNING id`).
		Scan(&planID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []*string{&maker, &other} {
		if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES (gen_random_uuid()::text || '@example.com', '!') RETURNING id`).
			Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	made := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Microsecond)
	if err := pool.QueryRow(ctx, `INSERT INTO card_batches (name, plan_id, count, created_by, created_at) VALUES ('Old', $1, 1, $2, $3) RETURNING id`,
		planID, maker, made).Scan(&old); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var approvedAt *time.Time
	var approvedBy *string
	if err := pool.QueryRow(ctx, `SELECT approved_at, approved_by FROM card_batches WHERE id = $1`, old).Scan(&approvedAt, &approvedBy); err != nil {
		t.Fatal(err)
	}
	if approvedAt == nil || !approvedAt.Equal(made) || approvedBy != nil {
		t.Fatalf("old batch approved_at=%v approved_by=%v, want %v and nil", approvedAt, approvedBy, made)
	}

	var pending string
	if err := pool.QueryRow(ctx, `INSERT INTO card_batches (name, plan_id, count, created_by) VALUES ('New', $1, 1, $2) RETURNING id`,
		planID, maker).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"self-approved":         `UPDATE card_batches SET approved_at = now(), approved_by = created_by WHERE id = '` + pending + `'`,
		"approver without time": `UPDATE card_batches SET approved_by = '` + other + `' WHERE id = '` + pending + `'`,
	} {
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var reseller string
	if err := pool.QueryRow(ctx, `INSERT INTO resellers (name, user_id, currency) VALUES ('Shop', $1, 'BDT') RETURNING id`, other).
		Scan(&reseller); err != nil {
		t.Fatalf("reseller: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO card_batches (name, plan_id, count, reseller_id) VALUES ('R', $1, 1, $2)`, planID, reseller); err == nil {
		t.Error("an unapproved reseller batch was accepted")
	}
	must(`UPDATE card_batches SET approved_at = now(), approved_by = $2 WHERE id = $1`, pending, other)
	var waiting string
	if err := pool.QueryRow(ctx, `INSERT INTO card_batches (name, plan_id, count, created_by) VALUES ('Waiting', $1, 1, $2) RETURNING id`,
		planID, maker).Scan(&waiting); err != nil {
		t.Fatal(err)
	}

	// Rolling back must not make a pending batch usable.
	if _, err := m.DownTo(ctx, 31); err != nil {
		t.Fatal(err)
	}
	var removed bool
	if err := pool.QueryRow(ctx, `SELECT removed_at IS NOT NULL FROM card_batches WHERE id = $1`, waiting).Scan(&removed); err != nil || !removed {
		t.Fatalf("pending batch after rollback: removed=%v %v", removed, err)
	}
	if err := pool.QueryRow(ctx, `SELECT removed_at IS NOT NULL FROM card_batches WHERE id = $1`, pending).Scan(&removed); err != nil || removed {
		t.Fatalf("approved batch after rollback: removed=%v %v", removed, err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
}
