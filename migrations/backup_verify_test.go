package migrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestBackupVerifyMigration: after 00046 a test restore (verify_logical) can
// be queued, needs no reason, and at most one waits or runs, beside a
// restore; rolling back removes the test restores and refuses the kind again.
func TestBackupVerifyMigration(t *testing.T) {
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

	opIns := `INSERT INTO backup_operations (kind, params, reason) VALUES ($1, $2, $3)`
	dump := `{"source":"local","dump":"routevpn-20261219T034500Z"}`
	must(opIns, "verify_logical", dump, nil)
	refused("backup_operations_one_verify", opIns, "verify_logical", dump, nil)
	// A restore can wait beside it; the runner takes them one at a time.
	must(opIns, "restore_logical", dump, "drill")
	refused("backup_operations_kind_valid", opIns, "verify_pitr", `{}`, nil)
	// Once it has finished, another can be queued.
	must(`UPDATE backup_operations SET status = 'running', started_at = now() WHERE kind = 'verify_logical'`)
	refused("backup_operations_one_verify", opIns, "verify_logical", dump, nil)
	must(`UPDATE backup_operations SET status = 'succeeded', finished_at = now() WHERE kind = 'verify_logical'`)
	must(opIns, "verify_logical", dump, nil)

	if _, err := m.DownTo(ctx, 45); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM backup_operations WHERE kind = 'verify_logical'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("test restores after rollback: %d, %v", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM backup_operations WHERE kind = 'restore_logical'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the restore after rollback: %d, %v", n, err)
	}
	refused("backup_operations_kind_valid", opIns, "verify_logical", dump, nil)
}
