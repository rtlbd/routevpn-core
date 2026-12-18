package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestSystemMigration: after 00045 the process, host and sample tables
// hold their constraints, a minute has at most one sample, system:read goes
// to superadmin and admin only, and rolling back removes everything.
func TestSystemMigration(t *testing.T) {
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

	// The permission: superadmin and admin, nobody else.
	var roles []string
	rows, err := pool.Query(ctx, `SELECT r.name FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		WHERE rp.permission = 'system:read' ORDER BY r.name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		roles = append(roles, r)
	}
	if rows.Err() != nil || len(roles) != 2 || roles[0] != "admin" || roles[1] != "superadmin" {
		t.Fatalf("system:read roles = %v, %v", roles, rows.Err())
	}

	// Processes.
	const proc = `INSERT INTO core_processes (component, instance, version, commit, build_time, go_version, started_at, last_seen_at,
		memory_rss_bytes, goroutines) VALUES ($1, $2, $3, $4, NULL, $5, now(), now(), $6, $7)`
	must(proc, "api", "api-1", "v0.2.7", "", "go1.27.5", nil, 12)
	must(proc, "worker", "worker-1", "dev", "0123456789abcdef0123456789abcdef01234567", "go1.27.5", int64(50<<20), 40)
	refused("core_processes_pkey", proc, "api", "api-1", "v0.2.7", "", "go1.27.5", nil, 1)
	refused("core_processes_component_valid", proc, "agent", "a-1", "v1", "", "go1.27.5", nil, 1)
	refused("core_processes_instance_length", proc, "api", "", "v1", "", "go1.27.5", nil, 1)
	refused("core_processes_version_length", proc, "api", "api-2", "", "", "go1.27.5", nil, 1)
	refused("core_processes_commit_length", proc, "api", "api-2", "v1", strings.Repeat("a", 65), "go1.27.5", nil, 1)
	refused("core_processes_go_version_length", proc, "api", "api-2", "v1", "", "", nil, 1)
	refused("core_processes_rss_nonnegative", proc, "api", "api-2", "v1", "", "go1.27.5", int64(-1), 1)
	refused("core_processes_goroutines_nonnegative", proc, "api", "api-2", "v1", "", "go1.27.5", nil, -1)

	// Host: one row.
	const host = `INSERT INTO core_host (id, os_name, kernel, architecture, cpu_model, cpu_cores, booted_at)
		VALUES ($1, $2, $3, $4, $5, $6, now() - interval '1 day')`
	must(host, 1, nil, "6.14.0-24-generic", "x86_64", nil, 4)
	refused("core_host_single_row", host, 2, nil, "6.14.0", "x86_64", nil, 4)
	refused("core_host_pkey", host, 1, nil, "6.14.0", "x86_64", nil, 4)
	must(`DELETE FROM core_host`)
	refused("core_host_os_name_length", host, 1, "", "6.14.0", "x86_64", nil, 4)
	refused("core_host_kernel_length", host, 1, nil, "", "x86_64", nil, 4)
	refused("core_host_architecture_length", host, 1, nil, "6.14.0", "", nil, 4)
	refused("core_host_cpu_model_length", host, 1, nil, "6.14.0", "x86_64", "", 4)
	refused("core_host_cpu_cores_range", host, 1, nil, "6.14.0", "x86_64", nil, 0)

	// Samples: whole minutes, one per minute, sane figures.
	const sample = `INSERT INTO core_host_samples (sampled_at, cpu_percent, load_1m, load_5m, load_15m, memory_used_bytes,
		memory_total_bytes, swap_used_bytes, swap_total_bytes, disk_used_bytes, disk_total_bytes)
		VALUES (timestamptz '2026-12-18 10:00:00+00' + make_interval(secs => $1), $2, $3, 0.5, 0.25, $4, $5, $6, $7, $8, $9)`
	type row struct {
		secs                float64
		cpu, load           float64
		memUsed, memTotal   int64
		swapUsed, swapTotal int64
		diskUsed, diskTotal any
		constraint          string
	}
	for _, r := range []row{
		{secs: 0, cpu: 12.5, load: 1, memUsed: 1, memTotal: 2, swapUsed: 0, swapTotal: 0, diskUsed: int64(1), diskTotal: int64(2)},
		{secs: 60, cpu: 100, load: 0, memUsed: 2, memTotal: 2, swapUsed: 1, swapTotal: 1},
		{secs: 0, cpu: 1, memUsed: 1, memTotal: 2, constraint: "core_host_samples_pkey"},
		{secs: 90, cpu: 1, memUsed: 1, memTotal: 2, constraint: "core_host_samples_whole_minute"},
		{secs: 120, cpu: 100.5, memUsed: 1, memTotal: 2, constraint: "core_host_samples_cpu_range"},
		{secs: 120, cpu: -1, memUsed: 1, memTotal: 2, constraint: "core_host_samples_cpu_range"},
		{secs: 120, cpu: 1, load: -0.1, memUsed: 1, memTotal: 2, constraint: "core_host_samples_load_nonnegative"},
		{secs: 120, cpu: 1, memUsed: 3, memTotal: 2, constraint: "core_host_samples_memory_range"},
		{secs: 120, cpu: 1, memUsed: 0, memTotal: 0, constraint: "core_host_samples_memory_range"},
		{secs: 120, cpu: 1, memUsed: 1, memTotal: 2, swapUsed: 2, swapTotal: 1, constraint: "core_host_samples_swap_range"},
		{secs: 120, cpu: 1, memUsed: 1, memTotal: 2, diskUsed: int64(1), constraint: "core_host_samples_disk_pair"},
		{secs: 120, cpu: 1, memUsed: 1, memTotal: 2, diskUsed: int64(3), diskTotal: int64(2), constraint: "core_host_samples_disk_range"},
		{secs: 120, cpu: 1, memUsed: 1, memTotal: 2, diskUsed: int64(0), diskTotal: int64(0), constraint: "core_host_samples_disk_range"},
	} {
		args := []any{r.secs, r.cpu, r.load, r.memUsed, r.memTotal, r.swapUsed, r.swapTotal, r.diskUsed, r.diskTotal}
		if r.constraint == "" {
			must(sample, args...)
		} else {
			refused(r.constraint, sample, args...)
		}
	}

	// Rolling back removes the tables and the permission.
	if _, err := m.DownTo(ctx, 44); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"core_processes", "core_host", "core_host_samples"} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, rel).Scan(&exists); err != nil || exists {
			t.Fatalf("%s after rollback: %t, %v", rel, exists, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM permissions WHERE name = 'system:read')
		+ (SELECT count(*) FROM role_permissions WHERE permission = 'system:read')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("system:read after rollback: %d, %v", n, err)
	}
	// And forward again.
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
}
