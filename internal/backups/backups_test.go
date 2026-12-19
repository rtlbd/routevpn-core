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
	// The archive's four, one per kind, the runner's heartbeat (0: never)
	// and the last test restore.
	if n, err := testutil.GatherAndCount(reg); err != nil || n != 6+len(backups.Kinds) {
		t.Fatalf("series %d %v", n, err)
	}
	// No test restore yet: the clock starts at the first logical dump.
	if err := testutil.GatherAndCompare(reg, strings.NewReader(fmt.Sprintf(`
# HELP routevpn_backup_verify_last_success_timestamp_seconds When the newest test restore of a dump succeeded (migration 00046), or before the first one when the first logical dump was recorded (Unix time; 0 if neither).
# TYPE routevpn_backup_verify_last_success_timestamp_seconds gauge
routevpn_backup_verify_last_success_timestamp_seconds %d
`, finished.Add(-time.Hour).Unix())), "routevpn_backup_verify_last_success_timestamp_seconds"); err != nil {
		t.Fatal(err)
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

// The dashboard's runner and destinations (ADR-0042): a heartbeat, and per
// enabled destination its newest copy of each kind, or the time it was
// last changed while it has none.
func TestObserveDashboard(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	owner := dbtest.OwnerPool(t, dsn)
	ctx := context.Background()

	added := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	sealed := strings.Repeat("x", 40)
	var r2, garage string
	for _, d := range []struct {
		name    string
		enabled bool
		id      *string
	}{{"R2", true, &r2}, {"RouteS3", true, &garage}, {"Old", false, new(string)}} {
		if err := owner.QueryRow(ctx, `INSERT INTO backup_destinations (name, provider, endpoint, bucket, region, access_key_id, secret_sealed, enabled, created_at, updated_at)
			VALUES ($1, 'garage', 'https://s3.example.test', 'routevpn', 'garage', 'GK1', $2::bytea, $3, $4, $4) RETURNING id`, d.name, []byte(sealed), d.enabled, added).Scan(d.id); err != nil {
			t.Fatal(err)
		}
	}
	copied := time.Date(2026, 11, 28, 4, 15, 0, 0, time.UTC)
	for _, q := range []struct {
		kind, label, dest string
		at                time.Time
	}{
		{"offsite", "offsite-20261128T041500Z-r2", r2, copied},
		{"offsite", "offsite-20261127T041500Z-r2", r2, copied.Add(-24 * time.Hour)},
		{"offsite_wal", "offsite-wal-r2", r2, copied.Add(time.Hour)},
		{"offsite", "offsite-legacy", "", copied.Add(2 * time.Hour)},
	} {
		if _, err := owner.Exec(ctx, `INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes, destination_id)
			VALUES ($1, $2, $3, $3, 1, nullif($4, '')::uuid)`, q.kind, q.label, q.at, q.dest); err != nil {
			t.Fatal(err)
		}
	}
	st, err := backups.Observe(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if !st.RunnerHeartbeat.IsZero() {
		t.Fatalf("heartbeat before the runner reported: %v", st.RunnerHeartbeat)
	}
	want := map[string]map[string]time.Time{
		"R2":      {"offsite": copied, "offsite_wal": copied.Add(time.Hour)},
		"RouteS3": {"offsite": added, "offsite_wal": added},
	}
	if fmt.Sprint(st.Destinations) != fmt.Sprint(want) {
		t.Fatalf("destinations: %v, want %v", st.Destinations, want)
	}

	beat := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	if _, err := owner.Exec(ctx, `INSERT INTO backup_runner_state (heartbeat_at, hostname, runner_version) VALUES ($1, 'db1', '1')`, beat); err != nil {
		t.Fatal(err)
	}
	if st, err = backups.Observe(ctx, pool); err != nil || !st.RunnerHeartbeat.Equal(beat) {
		t.Fatalf("heartbeat: %v %v", st.RunnerHeartbeat, err)
	}

	reg := prometheus.NewRegistry()
	m, err := backups.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	m.Set(st)
	if err := testutil.GatherAndCompare(reg, strings.NewReader(fmt.Sprintf(`
# HELP routevpn_backup_runner_heartbeat_timestamp_seconds When the backup runner on the database host last reported (Unix time; 0 if it never has; ADR-0042).
# TYPE routevpn_backup_runner_heartbeat_timestamp_seconds gauge
routevpn_backup_runner_heartbeat_timestamp_seconds %d
`, beat.Unix())), "routevpn_backup_runner_heartbeat_timestamp_seconds"); err != nil {
		t.Fatal(err)
	}
	if n := testutil.CollectAndCount(reg, "routevpn_backup_destination_last_success_timestamp_seconds"); n != 4 {
		t.Fatalf("destination series: %d", n)
	}
	// A destination that goes away leaves the series.
	if _, err := owner.Exec(ctx, `UPDATE backup_destinations SET enabled = false WHERE id = $1`, garage); err != nil {
		t.Fatal(err)
	}
	if st, err = backups.Observe(ctx, pool); err != nil {
		t.Fatal(err)
	}
	m.Set(st)
	if n := testutil.CollectAndCount(reg, "routevpn_backup_destination_last_success_timestamp_seconds"); n != 2 {
		t.Fatalf("destination series after disabling one: %d", n)
	}
}
