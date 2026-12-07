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
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{m.archiving, m.lastArchive, m.lastFailure, m.failures, m.lastBackup} {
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
}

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
	return st, rows.Err()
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
