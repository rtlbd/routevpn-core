package sysinfo

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/valkey-io/valkey-go"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/promquery"
)

// valkeyTimeout bounds the Valkey questions of one overview: Valkey down
// must not hold the page.
const valkeyTimeout = 2 * time.Second

// largestTables is how many tables the overview lists.
const largestTables = 5

// Options configure the Service.
type Options struct {
	// Pool is read as the application role.
	Pool database.DBTX
	// Valkey may be nil: the overview then has no Valkey.
	Valkey valkey.Client
	// SchemaLatest is the newest migration this build knows
	// (database.SchemaChecker.Expected).
	SchemaLatest int64
	// Build is the answering process's build (buildinfo.Get).
	Build buildinfo.Info
	Log   *slog.Logger
	// Prometheus answers AppMetrics; nil means PROMETHEUS_URL is not set.
	Prometheus *promquery.Client
	// PrometheusTimeout bounds all the queries of one AppMetrics answer
	// (default DefaultPrometheusTimeout).
	PrometheusTimeout time.Duration
	// Now defaults to time.Now (AppMetrics only; the rest uses the
	// database's clock).
	Now func() time.Time
}

// Service answers the System page; it only reads.
type Service struct{ o Options }

// NewService returns the service.
func NewService(o Options) *Service { return &Service{o: o} }

// Build is a binary's version.
type Build struct {
	Version string
	// Commit is "" when unknown.
	Commit string
	// BuildTime is nil when unknown.
	BuildTime *time.Time
	GoVersion string
}

// Host is the server as the worker last sampled it.
type Host struct {
	SampledAt    time.Time
	OSName       *string
	Kernel       string
	Architecture string
	CPUModel     *string
	CPUCores     int
	BootedAt     time.Time
	CPUPercent   float64
	Load1        float64
	Load5        float64
	Load15       float64
	MemoryUsed   int64
	MemoryTotal  int64
	SwapUsed     int64
	SwapTotal    int64
	DiskUsed     *int64
	DiskTotal    *int64
}

// ProcessStatus is a Core process as it last reported itself.
type ProcessStatus struct {
	Component  string
	Instance   string
	Version    string
	Commit     string
	StartedAt  time.Time
	LastSeenAt time.Time
	// Stale: not seen for StaleAfter (database clock).
	Stale      bool
	RSSBytes   *int64
	Goroutines int
}

// TableSize is a table's size with its indexes and TOAST.
type TableSize struct {
	Name  string
	Bytes int64
}

// Database is the PostgreSQL database the Core uses.
type Database struct {
	Version        string
	SizeBytes      int64
	Connections    int
	MaxConnections int
	SchemaCurrent  int64
	SchemaLatest   int64
	LargestTables  []TableSize
}

// Valkey is the Valkey server the Core uses.
type Valkey struct {
	Version         string
	UsedMemoryBytes int64
	// MaxMemoryBytes is nil without a limit.
	MaxMemoryBytes   *int64
	Keys             int64
	ConnectedClients int
}

// AgentVersion counts the nodes that run one Agent version.
type AgentVersion struct {
	// Version is nil for nodes that never reported one.
	Version *string
	Nodes   int
}

// Overview is the System page.
type Overview struct {
	CheckedAt time.Time
	Build     Build
	// Host is nil before the worker's first sample.
	Host      *Host
	Processes []ProcessStatus
	Database  Database
	// Valkey is nil when Valkey did not answer.
	Valkey *Valkey
	Agents []AgentVersion
}

// BuildOf converts buildinfo to a Build.
func BuildOf(info buildinfo.Info) Build {
	return Build{Version: versionOf(info), Commit: CommitOf(info), BuildTime: BuildTimeOf(info),
		GoVersion: orUnknown(cleanText(info.GoVersion, 64))}
}

// Overview assembles the System page (system:read).
func (s *Service) Overview(ctx context.Context, actor *authctx.Principal) (*Overview, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	out := &Overview{Build: BuildOf(s.o.Build)}
	if err := s.o.Pool.QueryRow(ctx, `SELECT now()`).Scan(&out.CheckedAt); err != nil {
		return nil, fmt.Errorf("sysinfo: overview: %w", err)
	}
	var err error
	if out.Host, err = s.host(ctx); err != nil {
		return nil, err
	}
	if out.Processes, err = s.processes(ctx); err != nil {
		return nil, err
	}
	if err := s.database(ctx, &out.Database); err != nil {
		return nil, err
	}
	if out.Agents, err = s.agents(ctx); err != nil {
		return nil, err
	}
	out.Valkey = s.valkey(ctx)
	return out, nil
}

func (s *Service) host(ctx context.Context) (*Host, error) {
	var h Host
	err := s.o.Pool.QueryRow(ctx, `
		SELECT h.os_name, h.kernel, h.architecture, h.cpu_model, h.cpu_cores, h.booted_at,
		       x.sampled_at, x.cpu_percent, x.load_1m, x.load_5m, x.load_15m, x.memory_used_bytes, x.memory_total_bytes,
		       x.swap_used_bytes, x.swap_total_bytes, x.disk_used_bytes, x.disk_total_bytes
		FROM core_host h
		CROSS JOIN LATERAL (SELECT * FROM core_host_samples ORDER BY sampled_at DESC LIMIT 1) x
		WHERE h.id = 1`).Scan(&h.OSName, &h.Kernel, &h.Architecture, &h.CPUModel, &h.CPUCores, &h.BootedAt,
		&h.SampledAt, &h.CPUPercent, &h.Load1, &h.Load5, &h.Load15, &h.MemoryUsed, &h.MemoryTotal,
		&h.SwapUsed, &h.SwapTotal, &h.DiskUsed, &h.DiskTotal)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sysinfo: host: %w", err)
	}
	return &h, nil
}

func (s *Service) processes(ctx context.Context) ([]ProcessStatus, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT component, instance, version, commit, started_at, last_seen_at,
		       last_seen_at < now() - make_interval(secs => $1), memory_rss_bytes, goroutines
		FROM core_processes
		WHERE last_seen_at >= now() - make_interval(secs => $2)
		ORDER BY component, instance`, StaleAfter.Seconds(), ProcessWindow.Seconds())
	if err != nil {
		return nil, fmt.Errorf("sysinfo: processes: %w", err)
	}
	defer rows.Close()
	out := []ProcessStatus{}
	for rows.Next() {
		var p ProcessStatus
		if err := rows.Scan(&p.Component, &p.Instance, &p.Version, &p.Commit, &p.StartedAt, &p.LastSeenAt, &p.Stale,
			&p.RSSBytes, &p.Goroutines); err != nil {
			return nil, fmt.Errorf("sysinfo: processes: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sysinfo: processes: %w", err)
	}
	return out, nil
}

func (s *Service) database(ctx context.Context, d *Database) error {
	// Readable by the application role: pg_database_size needs CONNECT,
	// pg_stat_activity shows every backend's database to any role, and
	// goose_db_version is readable for the readiness check (00020).
	if err := s.o.Pool.QueryRow(ctx, `
		SELECT current_setting('server_version'), pg_database_size(current_database()),
		       (SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()),
		       current_setting('max_connections')::integer,
		       (SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied)`).Scan(
		&d.Version, &d.SizeBytes, &d.Connections, &d.MaxConnections, &d.SchemaCurrent); err != nil {
		return fmt.Errorf("sysinfo: database: %w", err)
	}
	d.SchemaLatest = s.o.SchemaLatest
	rows, err := s.o.Pool.Query(ctx, `
		SELECT c.relname, pg_total_relation_size(c.oid)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r'
		ORDER BY 2 DESC, 1 LIMIT $1`, largestTables)
	if err != nil {
		return fmt.Errorf("sysinfo: largest tables: %w", err)
	}
	defer rows.Close()
	d.LargestTables = []TableSize{}
	for rows.Next() {
		var t TableSize
		if err := rows.Scan(&t.Name, &t.Bytes); err != nil {
			return fmt.Errorf("sysinfo: largest tables: %w", err)
		}
		d.LargestTables = append(d.LargestTables, t)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sysinfo: largest tables: %w", err)
	}
	return nil
}

func (s *Service) agents(ctx context.Context) ([]AgentVersion, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT st.agent_version, count(*)
		FROM vpn_nodes n LEFT JOIN vpn_node_status st ON st.node_id = n.id
		WHERE n.enrolment_status = 'enrolled' AND n.decommissioned_at IS NULL
		GROUP BY 1`)
	if err != nil {
		return nil, fmt.Errorf("sysinfo: agents: %w", err)
	}
	defer rows.Close()
	out := []AgentVersion{}
	for rows.Next() {
		var a AgentVersion
		if err := rows.Scan(&a.Version, &a.Nodes); err != nil {
			return nil, fmt.Errorf("sysinfo: agents: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sysinfo: agents: %w", err)
	}
	SortAgentVersions(out)
	return out, nil
}

// SortAgentVersions orders newest version first (semantic versions; a
// pre-release before its release), nodes without a version last.
func SortAgentVersions(a []AgentVersion) {
	slices.SortStableFunc(a, func(x, y AgentVersion) int {
		switch {
		case x.Version == nil && y.Version == nil:
			return 0
		case x.Version == nil:
			return 1
		case y.Version == nil:
			return -1
		}
		return -CompareVersions(*x.Version, *y.Version)
	})
}

// CompareVersions compares two semantic versions (an optional leading
// "v", MAJOR.MINOR.PATCH, an optional -pre-release): -1, 0 or 1. A
// pre-release sorts before its release; pre-releases compare as text.
// Versions that do not parse sort before those that do, by text.
func CompareVersions(a, b string) int {
	pa, oka := parseVersion(a)
	pb, okb := parseVersion(b)
	switch {
	case !oka && !okb:
		return cmp.Compare(a, b)
	case !oka:
		return -1
	case !okb:
		return 1
	}
	for i := range 3 {
		if c := cmp.Compare(pa.num[i], pb.num[i]); c != 0 {
			return c
		}
	}
	switch {
	case pa.pre == pb.pre:
		return 0
	case pa.pre == "":
		return 1
	case pb.pre == "":
		return -1
	}
	return cmp.Compare(pa.pre, pb.pre)
}

type version struct {
	num [3]uint64
	pre string
}

func parseVersion(s string) (version, bool) {
	s = strings.TrimPrefix(s, "v")
	core, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var v version
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return version{}, false
		}
		v.num[i] = n
	}
	v.pre = pre
	return v, true
}

// valkey asks Valkey about itself; nil (logged) when it does not answer.
func (s *Service) valkey(ctx context.Context) *Valkey {
	if s.o.Valkey == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, valkeyTimeout)
	defer cancel()
	c := s.o.Valkey
	info, err := c.Do(ctx, c.B().Info().Section("server", "memory", "clients").Build()).ToString()
	if err != nil {
		s.o.Log.WarnContext(ctx, "valkey did not answer INFO", slog.String("error", err.Error()))
		return nil
	}
	keys, err := c.Do(ctx, c.B().Dbsize().Build()).AsInt64()
	if err != nil {
		s.o.Log.WarnContext(ctx, "valkey did not answer DBSIZE", slog.String("error", err.Error()))
		return nil
	}
	v, err := ParseValkeyInfo(info)
	if err != nil {
		s.o.Log.WarnContext(ctx, "valkey INFO unreadable", slog.String("error", err.Error()))
		return nil
	}
	v.Keys = max(keys, 0)
	return v
}

// ParseValkeyInfo reads the version (valkey_version, else redis_version),
// used_memory, maxmemory (0: no limit) and connected_clients from the
// answer to INFO server memory clients.
func ParseValkeyInfo(info string) (*Valkey, error) {
	kv := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(info))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
		if ok && !strings.HasPrefix(k, "#") {
			kv[k] = v
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("sysinfo: valkey info: %w", err)
	}
	out := &Valkey{Version: cleanText(kv["valkey_version"], 64)}
	if out.Version == "" {
		out.Version = cleanText(kv["redis_version"], 64)
	}
	used, err := strconv.ParseInt(kv["used_memory"], 10, 64)
	if out.Version == "" || err != nil || used < 0 {
		return nil, errors.New("sysinfo: valkey info: no version or used_memory")
	}
	out.UsedMemoryBytes = used
	if m, err := strconv.ParseInt(kv["maxmemory"], 10, 64); err == nil && m > 0 {
		out.MaxMemoryBytes = &m
	}
	if n, err := strconv.Atoi(kv["connected_clients"]); err == nil && n >= 0 {
		out.ConnectedClients = n
	}
	return out, nil
}
