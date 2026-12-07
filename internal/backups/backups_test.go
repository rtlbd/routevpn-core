package backups_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// The pool connects as the application role, so this also proves the
// role can read the archiver statistics and the catalogue it needs.
func TestObserveAndExport(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	owner := dbtest.OwnerPool(t, dsn)
	ctx := context.Background()

	st, err := backups.Observe(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range backups.Kinds {
		at, ok := st.LastBackup[k]
		if !ok || !at.IsZero() {
			t.Fatalf("%s before any backup: %v %v", k, at, ok)
		}
	}

	// The scripts record runs as the owner; the application cannot.
	finished := time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC)
	for _, q := range []struct {
		kind, label string
		at          time.Time
		lsn         any
	}{
		{"full", "20261127T030000Z-full", finished.Add(-24 * time.Hour), "0/3000028"},
		{"full", "20261128T030000Z-full", finished, "0/9000028"},
		{"logical", "routevpn-20261128T020000Z", finished.Add(-time.Hour), nil},
		{"offsite", "offsite-20261128T041500Z", finished.Add(time.Hour), nil},
		{"offsite_wal", "offsite-wal-20261128T04", finished.Add(2 * time.Hour), nil},
	} {
		if _, err := owner.Exec(ctx, `INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes, start_lsn)
			VALUES ($1, $2, $3, $3, 1, $4::pg_lsn)`, q.kind, q.label, q.at, q.lsn); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := owner.Exec(ctx, `INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes) VALUES ('full', 'nolsn', now(), now(), 1)`); err == nil {
		t.Fatal("a physical backup without a start LSN was accepted")
	}
	if _, err := owner.Exec(ctx, `INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes, start_lsn) VALUES ('offsite', 'withlsn', now(), now(), 1, '0/1'::pg_lsn)`); err == nil {
		t.Fatal("an off-host copy with a start LSN was accepted")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes) VALUES ('logical', 'forged', now(), now(), 1)`); err == nil {
		t.Fatal("the application role could record a backup")
	}

	st, err = backups.Observe(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if !st.LastBackup["full"].Equal(finished) || !st.LastBackup["logical"].Equal(finished.Add(-time.Hour)) || !st.LastBackup["incremental"].IsZero() ||
		!st.LastBackup["offsite"].Equal(finished.Add(time.Hour)) || !st.LastBackup["offsite_wal"].Equal(finished.Add(2*time.Hour)) {
		t.Fatalf("newest per kind: %v", st.LastBackup)
	}

	reg := prometheus.NewRegistry()
	m, err := backups.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	st.Archiving = true
	st.LastArchive = finished
	st.Failures = 3
	m.Set(st)
	// The incremental kind is exported as 0 (none recorded).
	if err := testutil.GatherAndCompare(reg, strings.NewReader(fmt.Sprintf(`
# HELP routevpn_backup_last_success_timestamp_seconds When the newest recorded backup of each kind finished (Unix time; 0 if none).
# TYPE routevpn_backup_last_success_timestamp_seconds gauge
routevpn_backup_last_success_timestamp_seconds{kind="full"} %d
routevpn_backup_last_success_timestamp_seconds{kind="incremental"} 0
routevpn_backup_last_success_timestamp_seconds{kind="logical"} %d
routevpn_backup_last_success_timestamp_seconds{kind="offsite"} %d
routevpn_backup_last_success_timestamp_seconds{kind="offsite_wal"} %d
`, finished.Unix(), finished.Add(-time.Hour).Unix(), finished.Add(time.Hour).Unix(), finished.Add(2*time.Hour).Unix())), "routevpn_backup_last_success_timestamp_seconds"); err != nil {
		t.Fatal(err)
	}
	if n, err := testutil.GatherAndCount(reg); err != nil || n != 4+len(backups.Kinds) {
		t.Fatalf("series %d %v", n, err)
	}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP routevpn_wal_archive_enabled 1 when PostgreSQL archives WAL (archive_mode on or always), else 0.
# TYPE routevpn_wal_archive_enabled gauge
routevpn_wal_archive_enabled 1
# HELP routevpn_wal_archive_failures Failed WAL archive attempts since the PostgreSQL statistics were reset.
# TYPE routevpn_wal_archive_failures gauge
routevpn_wal_archive_failures 3
`), "routevpn_wal_archive_enabled", "routevpn_wal_archive_failures"); err != nil {
		t.Fatal(err)
	}

	task, err := backups.Task(pool, nil)
	if err != nil || task.Name != "backup_status" || task.Interval != backups.Interval {
		t.Fatalf("task %+v %v", task, err)
	}
	if err := task.Run(ctx); err != nil {
		t.Fatalf("task run: %v", err)
	}
}
