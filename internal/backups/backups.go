// Package backups exports the state of PostgreSQL WAL archiving and of the
// backup catalogue (migration 00022) as metrics, so that alerts fire when
// point-in-time recovery stops being possible (docs/operations/backup-restore.md).
//
// The backups themselves are taken by scripts outside the services
// (scripts/pitr-backup.sh, scripts/backup.sh); this package only observes.
package backups

import (
	"context"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// Kinds are the backup kinds recorded in backup_runs. Each is exported, with
// 0 while none has been recorded, so a missing kind is visible.
var Kinds = []string{"full", "incremental", "logical", "offsite", "offsite_wal"}

// Interval is how often the state is refreshed.
const Interval = time.Minute

// Metrics holds the exported gauges.
type Metrics struct {
	archiving   prometheus.Gauge
	lastArchive prometheus.Gauge
	lastFailure prometheus.Gauge
	failures    prometheus.Gauge
	lastBackup  *prometheus.GaugeVec
	runner      prometheus.Gauge
	destination *prometheus.GaugeVec
	verified    prometheus.Gauge
}

// NewMetrics creates the gauges and registers them on reg (which may be nil).
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{
		archiving: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "wal_archive", Name: "enabled",
			Help: "1 when PostgreSQL archives WAL (archive_mode on or always), else 0."}),
		lastArchive: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "wal_archive", Name: "last_success_timestamp_seconds",
			Help: "When PostgreSQL last archived a WAL file (Unix time; 0 if never since the statistics were reset)."}),
		lastFailure: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "wal_archive", Name: "last_failure_timestamp_seconds",
			Help: "When archiving a WAL file last failed (Unix time; 0 if never since the statistics were reset)."}),
		failures: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "wal_archive", Name: "failures",
			Help: "Failed WAL archive attempts since the PostgreSQL statistics were reset."}),
		lastBackup: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "backup", Name: "last_success_timestamp_seconds",
			Help: "When the newest recorded backup of each kind finished (Unix time; 0 if none)."}, []string{"kind"}),
		runner: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "backup_runner", Name: "heartbeat_timestamp_seconds",
			Help: "When the backup runner on the database host last reported (Unix time; 0 if it never has; ADR-0042)."}),
		destination: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "backup_destination", Name: "last_success_timestamp_seconds",
			Help: "Per enabled dashboard destination (ADR-0042): when its newest copy of the kind finished, or when it was added or last changed if that is newer (Unix time)."},
			[]string{"destination", "kind"}),
		verified: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "backup_verify", Name: "last_success_timestamp_seconds",
			Help: "When the newest test restore of a dump succeeded (migration 00046), or before the first one when the first logical dump was recorded (Unix time; 0 if neither)."}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{m.archiving, m.lastArchive, m.lastFailure, m.failures, m.lastBackup, m.runner, m.destination, m.verified} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

// State is one observation.
type State struct {
	Archiving   bool
	LastArchive time.Time // zero if never
	LastFailure time.Time // zero if never
	Failures    int64
	LastBackup  map[string]time.Time // per kind; zero if none
	// RunnerHeartbeat is the backup runner's last report; zero if never.
	RunnerHeartbeat time.Time
	// Destinations are the enabled dashboard destinations: per name, per
	// off-host kind, the newest copy or else when the destination was
	// added or last changed.
	Destinations map[string]map[string]time.Time
	// Verified is when the newest test restore succeeded or, before the
	// first, when the first logical dump was recorded; zero if neither.
	Verified time.Time
}

// destinationKinds are the backup_runs kinds a destination receives.
var destinationKinds = []string{"offsite", "offsite_wal"}

// Observe reads the archiver statistics and the newest backup per kind.
func Observe(ctx context.Context, db database.DBTX) (State, error) {
	var st State
	var lastArchive, lastFailure *time.Time
	err := db.QueryRow(ctx, `
		SELECT current_setting('archive_mode') IN ('on', 'always'), last_archived_time, last_failed_time, failed_count
		FROM pg_stat_archiver`).Scan(&st.Archiving, &lastArchive, &lastFailure, &st.Failures)
	if err != nil {
		return st, fmt.Errorf("backups: read archiver statistics: %w", err)
	}
	if lastArchive != nil {
		st.LastArchive = *lastArchive
	}
	if lastFailure != nil {
		st.LastFailure = *lastFailure
	}
	rows, err := db.Query(ctx, `
		SELECT k.kind, max(b.finished_at)
		FROM unnest($1::text[]) AS k (kind) LEFT JOIN backup_runs b ON b.kind = k.kind
		GROUP BY k.kind`, Kinds)
	if err != nil {
		return st, fmt.Errorf("backups: read the backup catalogue: %w", err)
	}
	defer rows.Close()
	st.LastBackup = make(map[string]time.Time, len(Kinds))
	for rows.Next() {
		var kind string
		var at *time.Time
		if err := rows.Scan(&kind, &at); err != nil {
			return st, err
		}
		if at != nil {
			st.LastBackup[kind] = *at
		} else {
			st.LastBackup[kind] = time.Time{}
		}
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	rows.Close()
	if err := observeDashboard(ctx, db, &st); err != nil {
		return st, err
	}
	return st, nil
}

// observeDashboard reads the runner's heartbeat and the dashboard's
// destinations (ADR-0042).
func observeDashboard(ctx context.Context, db database.DBTX, st *State) error {
	var hb, verified *time.Time
	err := db.QueryRow(ctx, `SELECT (SELECT heartbeat_at FROM backup_runner_state),
		coalesce((SELECT max(finished_at) FROM backup_operations WHERE kind = 'verify_logical' AND status = 'succeeded'),
			(SELECT min(finished_at) FROM backup_runs WHERE kind = 'logical'))`).Scan(&hb, &verified)
	if err != nil {
		return fmt.Errorf("backups: read the runner's heartbeat: %w", err)
	}
	if hb != nil {
		st.RunnerHeartbeat = *hb
	}
	if verified != nil {
		st.Verified = *verified
	}
	rows, err := db.Query(ctx, `
		SELECT d.name, k.kind, greatest(max(b.finished_at), d.updated_at)
		FROM backup_destinations d CROSS JOIN unnest($1::text[]) AS k (kind)
		LEFT JOIN backup_runs b ON b.destination_id = d.id AND b.kind = k.kind
		WHERE d.enabled
		GROUP BY d.id, d.name, k.kind, d.updated_at`, destinationKinds)
	if err != nil {
		return fmt.Errorf("backups: read the destinations: %w", err)
	}
	defer rows.Close()
	st.Destinations = map[string]map[string]time.Time{}
	for rows.Next() {
		var name, kind string
		var at time.Time
		if err := rows.Scan(&name, &kind, &at); err != nil {
			return err
		}
		if st.Destinations[name] == nil {
			st.Destinations[name] = map[string]time.Time{}
		}
		st.Destinations[name][kind] = at
	}
	return rows.Err()
}

func unix(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.UnixNano()) / 1e9
}

// Set publishes st.
func (m *Metrics) Set(st State) {
	if st.Archiving {
		m.archiving.Set(1)
	} else {
		m.archiving.Set(0)
	}
	m.lastArchive.Set(unix(st.LastArchive))
	m.lastFailure.Set(unix(st.LastFailure))
	m.failures.Set(float64(st.Failures))
	for _, k := range Kinds {
		m.lastBackup.WithLabelValues(k).Set(unix(st.LastBackup[k]))
	}
	m.runner.Set(unix(st.RunnerHeartbeat))
	m.verified.Set(unix(st.Verified))
	// A destination deleted or disabled leaves the series.
	m.destination.Reset()
	for name, kinds := range st.Destinations {
		for kind, at := range kinds {
			m.destination.WithLabelValues(name, kind).Set(unix(at))
		}
	}
}

// Task refreshes the metrics every Interval in the worker.
func Task(db database.DBTX, reg prometheus.Registerer) (periodic.Task, error) {
	m, err := NewMetrics(reg)
	if err != nil {
		return periodic.Task{}, err
	}
	return periodic.Task{Name: "backup_status", Interval: Interval, Run: func(ctx context.Context) error {
		st, err := Observe(ctx, db)
		if err != nil {
			return err
		}
		m.Set(st)
		return nil
	}}, nil
}
