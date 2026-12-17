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

// TestBackupManagementMigration: after 00043 destinations, operations,
// settings and the runner's state hold their constraints, at most one
// operation runs and at most one restore waits, the permissions go to
// superadmin and admin, and rolling back removes everything.
func TestBackupManagementMigration(t *testing.T) {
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

	// Permissions.
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		WHERE rp.permission LIKE 'backups:%' AND r.name IN ('superadmin', 'admin')`).Scan(&n); err != nil || n != 6 {
		t.Fatalf("superadmin and admin backup permissions = %d, %v; want 6", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		WHERE rp.permission LIKE 'backups:%' AND r.name NOT IN ('superadmin', 'admin')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("other roles hold %d backup permissions, %v", n, err)
	}

	// Destinations.
	sealed := make([]byte, 60)
	ins := `INSERT INTO backup_destinations (name, provider, endpoint, bucket, prefix, region, access_key_id, secret_sealed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
	must(ins, "R2", "cloudflare_r2", "https://acc.r2.cloudflarestorage.com", "routevpn-backups", "routevpn", "auto", "AKID123", sealed)
	must(ins, "RouteS3", "garage", "https://s3.example.net", "backups", "core/prod", "garage", "GK31c2f2", sealed)
	refused("backup_destinations_name_uq", ins, "r2", "s3", "https://other.example", "bucket", "routevpn", "auto", "k", sealed)
	refused("backup_destinations_provider_valid", ins, "x", "ftp", "https://x.example", "bucket", "routevpn", "auto", "k", sealed)
	refused("backup_destinations_endpoint_format", ins, "x", "s3", "https://x.example/path", "bucket", "routevpn", "auto", "k", sealed)
	refused("backup_destinations_endpoint_format", ins, "x", "s3", "file:///etc", "bucket", "routevpn", "auto", "k", sealed)
	refused("backup_destinations_bucket_format", ins, "x", "s3", "https://x.example", "Bucket", "routevpn", "auto", "k", sealed)
	refused("backup_destinations_prefix_format", ins, "x", "s3", "https://x.example", "bucket", "a/../b", "auto", "k", sealed)
	refused("backup_destinations_prefix_format", ins, "x", "s3", "https://x.example", "bucket", "/abs", "auto", "k", sealed)
	refused("backup_destinations_access_key_format", ins, "x", "s3", "https://x.example", "bucket", "p", "auto", "a b", sealed)
	refused("backup_destinations_secret_length", ins, "x", "s3", "https://x.example", "bucket", "p", "auto", "k", []byte("short"))

	// Operations.
	opIns := `INSERT INTO backup_operations (kind, params, reason) VALUES ($1, $2, $3)`
	must(opIns, "backup_logical", `{}`, nil)
	refused("backup_operations_kind_valid", opIns, "shell", `{}`, nil)
	refused("backup_operations_params_object", opIns, "backup_full", `[]`, nil)
	refused("backup_operations_restore_reason", opIns, "restore_pitr", `{"target":"latest"}`, nil)
	must(opIns, "restore_pitr", `{"target":"latest"}`, "drill")
	refused("backup_operations_one_restore", opIns, "restore_logical", `{}`, "second")
	must(`UPDATE backup_operations SET status = 'running', started_at = now() WHERE kind = 'backup_logical'`)
	refused("backup_operations_one_running",
		`UPDATE backup_operations SET status = 'running', started_at = now() WHERE kind = 'restore_pitr'`)
	refused("backup_operations_times", `UPDATE backup_operations SET status = 'succeeded' WHERE kind = 'backup_logical'`)
	must(`UPDATE backup_operations SET status = 'succeeded', finished_at = now() WHERE kind = 'backup_logical'`)
	refused("backup_operations_secret_while_active",
		`UPDATE backup_operations SET secret_sealed = $1 WHERE kind = 'backup_logical'`, sealed)
	must(`UPDATE backup_operations SET secret_sealed = $1 WHERE kind = 'restore_pitr'`, sealed)
	refused("backup_operations_secret_while_active",
		`UPDATE backup_operations SET status = 'cancelled', finished_at = now() WHERE kind = 'restore_pitr'`)

	// Settings: one row, seeded with the schedule of deployments/systemd.
	var keepDays, keepFull int
	var pitr string
	if err := pool.QueryRow(ctx, `SELECT logical_keep_days, pitr_keep_full, pitr_time::text FROM backup_settings`).
		Scan(&keepDays, &keepFull, &pitr); err != nil || keepDays != 14 || keepFull != 2 || pitr != "02:30:00" {
		t.Fatalf("settings = %d %d %s, %v", keepDays, keepFull, pitr, err)
	}
	refused("backup_settings_pkey", `INSERT INTO backup_settings (id) VALUES (true)`)
	refused("backup_settings_single_row", `INSERT INTO backup_settings (id) VALUES (false)`)
	refused("backup_settings_keep_days_range", `UPDATE backup_settings SET logical_keep_days = 0`)
	refused("backup_settings_minute_times", `UPDATE backup_settings SET pitr_time = '02:30:15'`)

	// Runner state.
	refused("backup_runner_state_recipient_format",
		`INSERT INTO backup_runner_state (heartbeat_at, hostname, runner_version, age_recipient) VALUES (now(), 'h', '1', 'AGE-SECRET-KEY-1X')`)
	must(`INSERT INTO backup_runner_state (heartbeat_at, hostname, runner_version) VALUES (now(), 'db-1', '1')`)
	// An X25519 recipient, or the post-quantum one age 1.4 makes by default.
	must(`UPDATE backup_runner_state SET age_recipient = 'age1' || repeat('q', 58)`)
	must(`UPDATE backup_runner_state SET age_recipient = 'age1pq1' || repeat('q', 1952)`)
	refused("backup_runner_state_recipient_format", `UPDATE backup_runner_state SET age_recipient = 'age1pq1' || repeat('q', 58)`)

	// backup_runs.destination_id: only for off-host copies; deleting the
	// destination keeps the run.
	must(`INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes, destination_id)
		SELECT 'offsite', 'offsite-x', now(), now(), 1, id FROM backup_destinations WHERE name = 'R2'`)
	refused("backup_runs_destination_kind", `INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes, destination_id)
		SELECT 'logical', 'routevpn-x', now(), now(), 1, id FROM backup_destinations WHERE name = 'R2'`)
	must(`DELETE FROM backup_destinations WHERE name = 'R2'`)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM backup_runs WHERE label = 'offsite-x' AND destination_id IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("run of a deleted destination: %d, %v", n, err)
	}

	if _, err := m.DownTo(ctx, 42); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"backup_destinations", "backup_operations", "backup_settings", "backup_runner_state"} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, rel).Scan(&exists); err != nil || exists {
			t.Fatalf("%s after rollback: %t, %v", rel, exists, err)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM permissions WHERE name LIKE 'backups:%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("backup permissions after rollback: %d, %v", n, err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
