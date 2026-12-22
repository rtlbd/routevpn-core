// Package config loads and validates process configuration from environment
// variables. Every secret-bearing variable may alternatively be supplied as a
// file path through the corresponding <NAME>_FILE variable (for Docker or
// orchestrator secrets). The package has no dependency on other internal
// packages so that it can be loaded before anything else is initialised.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Environment identifies the deployment environment.
type Environment string

// Supported environments.
const (
	EnvDevelopment Environment = "development"
	EnvTest        Environment = "test"
	EnvStaging     Environment = "staging"
	EnvProduction  Environment = "production"
)

// IsProduction reports whether strict production validation applies.
func (e Environment) IsProduction() bool { return e == EnvProduction }

// Component selects which configuration sections are loaded and validated.
type Component int

// Components of the system. Each binary loads only the sections it needs so
// that, for example, the migration job does not require Valkey credentials.
const (
	ComponentAPI Component = iota + 1
	ComponentWorker
	ComponentMigrate
	// ComponentAdmin is the operator CLI (cmd/admin): database and password
	// hashing only.
	ComponentAdmin
	// ComponentNodeGateway is the gRPC endpoint for RouteVPN Agents
	// (cmd/nodegw): database, Valkey, TLS material and the issuing CA.
	ComponentNodeGateway
)

// Config is the complete, validated process configuration.
type Config struct {
	Env       Environment
	Log       LogConfig
	Database  DatabaseConfig
	Startup   StartupConfig
	HTTP      HTTPConfig
	Ops       OpsConfig
	Readiness ReadinessConfig
	Valkey    ValkeyConfig
	Worker    WorkerConfig
	// Retention is loaded for ComponentWorker only.
	Retention RetentionConfig
	Auth      AuthConfig
	Argon2    Argon2Config
	Email     EmailConfig
	// NodeGateway is loaded for ComponentNodeGateway only.
	NodeGateway NodeGatewayConfig
	// VPNClient is loaded for ComponentAPI only.
	VPNClient VPNClientConfig
	// Fleet is loaded for ComponentAPI and ComponentWorker.
	Fleet FleetConfig
	// NodeSetup is loaded for ComponentAPI only.
	NodeSetup NodeSetupConfig
	// AppRelease is loaded for ComponentAPI only.
	AppRelease AppReleaseConfig
	// NodeProbe is loaded for ComponentWorker only.
	NodeProbe NodeProbeConfig
	// Scheduler is loaded for ComponentAPI only.
	Scheduler SchedulerConfig
	// WebAuthn is loaded for ComponentAPI only.
	WebAuthn WebAuthnConfig
	// System is loaded for ComponentWorker only.
	System SystemConfig
	// Prometheus is loaded for ComponentAPI only.
	Prometheus PrometheusConfig
	// Audit is loaded for every component that writes audit records
	// (API, worker, node gateway, admin CLI).
	Audit AuditConfig
}

// AuditConfig configures the audit log.
type AuditConfig struct {
	// RecordLocation (AUDIT_RECORD_LOCATION) writes new audit records in
	// hash version 2 with the client's country and city (ADR-0049 §4).
	// Off: version 1 with no location, the form a release before
	// ADR-0049 verifies, so a rollback keeps its chain check working.
	// Every process that writes audit records must have the same value.
	RecordLocation bool
}

// LogConfig configures structured logging.
type LogConfig struct {
	Level slog.Level
}

// DatabaseConfig configures the PostgreSQL connection pool.
type DatabaseConfig struct {
	URL               Secret
	MaxConns          int32
	MinConns          int32
	MaxConnLifetime   time.Duration
	MaxConnIdleTime   time.Duration
	HealthCheckPeriod time.Duration
	ConnectTimeout    time.Duration
	StatementTimeout  time.Duration
	// AllowPrivilegedRole lets a service run as a superuser or a role that
	// owns the schema (refused in production otherwise; ADR-0022).
	AllowPrivilegedRole bool
	// AppUser and AppPassword (ComponentMigrate only) name the
	// least-privileged login role that `migrate up` provisions.
	AppUser     string
	AppPassword Secret
}

// StartupConfig controls dependency waiting at process start.
type StartupConfig struct {
	DependencyTimeout time.Duration
}

// HTTPConfig configures the public REST API listener.
type HTTPConfig struct {
	Addr              string
	ReadTimeout       time.Duration
	ReadHeaderTimeout time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	RequestTimeout    time.Duration
	ShutdownTimeout   time.Duration
	DrainDelay        time.Duration
	MaxBodyBytes      int64
	MaxHeaderBytes    int
	TrustedProxies    []netip.Prefix
	CORSAllowedOrigin []string
	HSTS              bool
}

// OpsConfig configures the internal operations listener (metrics, probes).
type OpsConfig struct {
	Addr string
}

// ReadinessConfig configures readiness probing.
type ReadinessConfig struct {
	CheckTimeout time.Duration
}

// ValkeyConfig configures the Valkey client.
type ValkeyConfig struct {
	Addrs         []string
	Username      string
	Password      Secret
	DB            int
	TLS           bool
	TLSServerName string
	DialTimeout   time.Duration
	// SentinelMaster, when set, makes Addrs the Sentinel addresses: the
	// client asks them for the current primary of this master set and
	// follows failovers. Username/Password authenticate to Valkey itself;
	// SentinelUsername/SentinelPassword to the Sentinels.
	SentinelMaster   string
	SentinelUsername string
	SentinelPassword Secret
}

// WorkerConfig configures the background job worker.
type WorkerConfig struct {
	ID              string
	Queues          []string
	Concurrency     int
	PollInterval    time.Duration
	LeaseGrace      time.Duration
	ShutdownTimeout time.Duration
	ReaperInterval  time.Duration
	JobRetention    time.Duration
	BackoffBase     time.Duration
	BackoffMax      time.Duration
	// PeerIdleTTL is how long an active VPN peer may go unused (no connect
	// and no handshake) before vpn_idle_peer_sweep removes it (ADR-0028).
	PeerIdleTTL time.Duration
}

// RetentionConfig sets how many days detail rows are kept before the
// worker's data_retention task deletes them (ADR-0023). 0 keeps them
// forever. Audit logs, money ledgers and usage totals are never pruned.
type RetentionConfig struct {
	UsageLedgerDays   int
	NotificationsDays int
	PaymentEventsDays int
	VPNSessionsDays   int
	PeerEventsDays    int
	// NodeChangesDays keeps the node change log (vpn_node_changes,
	// ADR-0048); it is also the active-node window: a change a node in
	// contact within it has not stored yet is kept, up to four windows
	// for a sealed change. 1-3650, never forever.
	NodeChangesDays int
	// SystemSamplesDays keeps the worker's samples of the Core server
	// (core_host_samples, ADR-0044); 1-365, never forever.
	SystemSamplesDays int
	// DeviceConnectionsDays keeps the devices' connect history
	// (device_connections) and their last address and location
	// (ADR-0049 §6); 7-3650, never forever: it is personal data.
	DeviceConnectionsDays int
}

// SystemConfig is where the worker's system_sample task reads the host
// (ADR-0044). A path that does not exist leaves its figure empty.
type SystemConfig struct {
	// OSReleasePath is the host's os-release file, mounted read-only.
	OSReleasePath string
	// DiskPath is a directory on the filesystem to measure (in Compose an
	// empty volume, so the filesystem of Docker's volumes).
	DiskPath string
}

// Source abstracts where configuration values come from, so that loading is
// deterministic in tests.
type Source struct {
	Lookup   func(key string) (string, bool)
	ReadFile func(path string) ([]byte, error)
}

// FromEnvironment returns a Source backed by the process environment and the
// local filesystem.
func FromEnvironment() Source {
	return Source{Lookup: os.LookupEnv, ReadFile: os.ReadFile}
}

// FromMap returns a Source backed by a map; files are looked up in files.
func FromMap(env map[string]string, files map[string]string) Source {
	return Source{
		Lookup: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		ReadFile: func(p string) ([]byte, error) {
			v, ok := files[p]
			if !ok {
				return nil, fmt.Errorf("open %s: %w", p, os.ErrNotExist)
			}
			return []byte(v), nil
		},
	}
}

// Load reads and validates the configuration sections required by component.
// All problems are reported together.
func Load(src Source, component Component) (Config, error) {
	if src.Lookup == nil || src.ReadFile == nil {
		return Config{}, errors.New("config: source is incomplete")
	}
	l := &loader{src: src}
	var c Config

	c.Env = Environment(strings.ToLower(l.str("APP_ENV", string(EnvDevelopment))))
	switch c.Env {
	case EnvDevelopment, EnvTest, EnvStaging, EnvProduction:
	default:
		l.errorf("APP_ENV: unsupported value %q (want development, test, staging or production)", c.Env)
	}
	c.Log.Level = l.logLevel("LOG_LEVEL", slog.LevelInfo)

	c.Database = DatabaseConfig{
		URL:               l.secret("DATABASE_URL", true),
		MaxConns:          l.int32Range("DATABASE_MAX_CONNS", 20, 1, 1000),
		MinConns:          l.int32Range("DATABASE_MIN_CONNS", 2, 0, 1000),
		MaxConnLifetime:   l.duration("DATABASE_MAX_CONN_LIFETIME", time.Hour, time.Minute, 24*time.Hour),
		MaxConnIdleTime:   l.duration("DATABASE_MAX_CONN_IDLE_TIME", 15*time.Minute, time.Second, 24*time.Hour),
		HealthCheckPeriod: l.duration("DATABASE_HEALTH_CHECK_PERIOD", 30*time.Second, time.Second, time.Hour),
		ConnectTimeout:    l.duration("DATABASE_CONNECT_TIMEOUT", 5*time.Second, 100*time.Millisecond, time.Minute),
		StatementTimeout:  l.duration("DATABASE_STATEMENT_TIMEOUT", 30*time.Second, 0, time.Hour),
	}
	if component == ComponentMigrate {
		c.Database.AppUser = l.str("DATABASE_APP_USER", "")
		c.Database.AppPassword = l.secret("DATABASE_APP_PASSWORD", false)
		switch {
		case c.Database.AppUser == "" && c.Database.AppPassword.IsSet():
			l.errorf("DATABASE_APP_PASSWORD is set but DATABASE_APP_USER is not")
		case c.Database.AppUser == "":
		case !validRoleName(c.Database.AppUser):
			l.errorf("DATABASE_APP_USER: must be a lower-case PostgreSQL role name (letters, digits, underscores; at most 63)")
		case len(c.Database.AppPassword.Reveal()) < 16:
			l.errorf("DATABASE_APP_PASSWORD: required with DATABASE_APP_USER, at least 16 characters")
		case !printableASCII(c.Database.AppPassword.Reveal()):
			// The role's SCRAM verifier is computed without SASLprep.
			l.errorf("DATABASE_APP_PASSWORD: must be printable ASCII without spaces (e.g. openssl rand -hex 24)")
		}
	} else {
		c.Database.AllowPrivilegedRole = l.boolean("DATABASE_ALLOW_PRIVILEGED_ROLE", false)
	}
	if c.Database.MinConns > c.Database.MaxConns {
		l.errorf("DATABASE_MIN_CONNS (%d) must not exceed DATABASE_MAX_CONNS (%d)", c.Database.MinConns, c.Database.MaxConns)
	}
	if u := c.Database.URL.Reveal(); u != "" {
		validateDatabaseURL(l, u, c.Env)
	}
	c.Startup.DependencyTimeout = l.duration("STARTUP_DEPENDENCY_TIMEOUT", 60*time.Second, time.Second, 30*time.Minute)
	if component != ComponentMigrate {
		c.Audit.RecordLocation = l.boolean("AUDIT_RECORD_LOCATION", false)
	}

	if component == ComponentAPI || component == ComponentWorker || component == ComponentNodeGateway {
		c.Ops.Addr = l.str("OPS_ADDR", ":9091")
		validateListenAddr(l, "OPS_ADDR", c.Ops.Addr)
		c.Readiness.CheckTimeout = l.duration("READINESS_CHECK_TIMEOUT", 2*time.Second, 100*time.Millisecond, time.Minute)
	}

	if component == ComponentAPI {
		loadHTTP(l, &c)
		loadValkey(l, &c)
		loadAuth(l, &c)
		loadVPNClient(l, &c)
		loadNodeSetup(l, &c)
		loadFleet(l, &c)
		loadAppRelease(l, &c)
		loadScheduler(l, &c)
		loadWebAuthn(l, &c)
		loadPrometheus(l, &c)
	}
	if component == ComponentAPI || component == ComponentAdmin {
		loadArgon2(l, &c)
	}
	if component == ComponentWorker {
		loadWorker(l, &c)
		loadEmail(l, &c)
		loadNodeProbe(l, &c)
		loadTOTPKey(l, &c)
		loadFleet(l, &c)
	}
	if component == ComponentNodeGateway {
		loadValkey(l, &c)
		loadNodeGateway(l, &c)
	}

	if err := errors.Join(l.errs...); err != nil {
		return Config{}, fmt.Errorf("invalid configuration:\n%w", err)
	}
	return c, nil
}

func loadHTTP(l *loader, c *Config) {
	c.HTTP = HTTPConfig{
		Addr:              l.str("HTTP_ADDR", ":8080"),
		ReadTimeout:       l.duration("HTTP_READ_TIMEOUT", 15*time.Second, time.Second, 10*time.Minute),
		ReadHeaderTimeout: l.duration("HTTP_READ_HEADER_TIMEOUT", 5*time.Second, time.Second, time.Minute),
		WriteTimeout:      l.duration("HTTP_WRITE_TIMEOUT", 30*time.Second, time.Second, 10*time.Minute),
		IdleTimeout:       l.duration("HTTP_IDLE_TIMEOUT", 120*time.Second, time.Second, time.Hour),
		RequestTimeout:    l.duration("HTTP_REQUEST_TIMEOUT", 20*time.Second, time.Second, 10*time.Minute),
		ShutdownTimeout:   l.duration("HTTP_SHUTDOWN_TIMEOUT", 20*time.Second, time.Second, 10*time.Minute),
		DrainDelay:        l.duration("HTTP_DRAIN_DELAY", 0, 0, 5*time.Minute),
		MaxBodyBytes:      int64(l.intRange("HTTP_MAX_BODY_BYTES", 1<<20, 1024, 64<<20)),
		MaxHeaderBytes:    l.intRange("HTTP_MAX_HEADER_BYTES", 32<<10, 4<<10, 1<<20),
		TrustedProxies:    l.prefixes("HTTP_TRUSTED_PROXIES"),
		CORSAllowedOrigin: l.list("HTTP_CORS_ALLOWED_ORIGINS"),
		HSTS:              l.boolean("HTTP_HSTS_ENABLED", false),
	}
	validateListenAddr(l, "HTTP_ADDR", c.HTTP.Addr)
	if c.HTTP.RequestTimeout >= c.HTTP.WriteTimeout {
		l.errorf("HTTP_REQUEST_TIMEOUT (%s) must be shorter than HTTP_WRITE_TIMEOUT (%s)", c.HTTP.RequestTimeout, c.HTTP.WriteTimeout)
	}
	if c.HTTP.ReadHeaderTimeout > c.HTTP.ReadTimeout {
		l.errorf("HTTP_READ_HEADER_TIMEOUT must not exceed HTTP_READ_TIMEOUT")
	}
	if _, port, err := splitHostPort(c.HTTP.Addr); err == nil && port != "0" && c.HTTP.Addr == c.Ops.Addr {
		// Port 0 asks the kernel for an ephemeral port, so equal values differ.
		l.errorf("HTTP_ADDR and OPS_ADDR must differ")
	}
	for _, o := range c.HTTP.CORSAllowedOrigin {
		validateOrigin(l, o, c.Env)
	}
	if c.Env.IsProduction() {
		for _, p := range c.HTTP.TrustedProxies {
			validateTrustedProxy(l, p)
		}
	}
}

// Trusted proxies may set the client address (X-Forwarded-For), which rate
// limits, lockout and the audit log rely on. Only the edge connects to the
// API, so production refuses ranges wider than one subnet: a whole private
// range would also trust every other container, or anything else on the
// host's networks, that can reach the API directly.
const (
	minTrustedProxyBits4 = 24
	minTrustedProxyBits6 = 64
)

func validateTrustedProxy(l *loader, p netip.Prefix) {
	minBits := minTrustedProxyBits6
	if p.Addr().Is4() {
		minBits = minTrustedProxyBits4
	}
	if p.Bits() < minBits {
		l.errorf("HTTP_TRUSTED_PROXIES: %s is too broad for production (at most /%d for IPv4, /%d for IPv6); "+
			"trust only the edge's address or subnet (EDGE_SUBNET in deployments/compose.production.yaml)",
			p, minTrustedProxyBits4, minTrustedProxyBits6)
	}
}

func loadValkey(l *loader, c *Config) {
	c.Valkey = ValkeyConfig{
		Addrs:         l.list("VALKEY_ADDRS"),
		Username:      l.str("VALKEY_USERNAME", ""),
		Password:      l.secret("VALKEY_PASSWORD", false),
		DB:            l.intRange("VALKEY_DB", 0, 0, 15),
		TLS:           l.boolean("VALKEY_TLS_ENABLED", false),
		TLSServerName: l.str("VALKEY_TLS_SERVER_NAME", ""),
		DialTimeout:   l.duration("VALKEY_DIAL_TIMEOUT", 5*time.Second, 100*time.Millisecond, time.Minute),

		SentinelMaster:   l.str("VALKEY_SENTINEL_MASTER", ""),
		SentinelUsername: l.str("VALKEY_SENTINEL_USERNAME", ""),
		SentinelPassword: l.secret("VALKEY_SENTINEL_PASSWORD", false),
	}
	if m := c.Valkey.SentinelMaster; m != "" && !sentinelMasterPattern.MatchString(m) {
		l.errorf("VALKEY_SENTINEL_MASTER: must be 1-64 letters, digits, '.', '_' or '-'")
	}
	if c.Valkey.SentinelMaster == "" && (c.Valkey.SentinelUsername != "" || c.Valkey.SentinelPassword.IsSet()) {
		l.errorf("VALKEY_SENTINEL_USERNAME/VALKEY_SENTINEL_PASSWORD are set but VALKEY_SENTINEL_MASTER is not")
	}
	if len(c.Valkey.Addrs) == 0 {
		c.Valkey.Addrs = []string{"localhost:6379"}
	}
	for _, a := range c.Valkey.Addrs {
		if _, _, err := splitHostPort(a); err != nil {
			l.errorf("VALKEY_ADDRS: %q is not host:port", a)
		}
	}
	if c.Env.IsProduction() && c.Valkey.Password.Reveal() == "" {
		l.errorf("VALKEY_PASSWORD (or VALKEY_PASSWORD_FILE) is required in production")
	}
}

func loadWorker(l *loader, c *Config) {
	host, _ := os.Hostname()
	defaultID := fmt.Sprintf("%s-%d", host, os.Getpid())
	c.Worker = WorkerConfig{
		ID:              l.str("WORKER_ID", defaultID),
		Queues:          l.list("WORKER_QUEUES"),
		Concurrency:     l.intRange("WORKER_CONCURRENCY", 8, 1, 512),
		PollInterval:    l.duration("WORKER_POLL_INTERVAL", time.Second, 50*time.Millisecond, time.Minute),
		LeaseGrace:      l.duration("WORKER_LEASE_GRACE", 30*time.Second, time.Second, time.Hour),
		ShutdownTimeout: l.duration("WORKER_SHUTDOWN_TIMEOUT", 30*time.Second, time.Second, time.Hour),
		ReaperInterval:  l.duration("WORKER_REAPER_INTERVAL", 15*time.Second, time.Second, time.Hour),
		JobRetention:    l.duration("WORKER_JOB_RETENTION", 30*24*time.Hour, time.Hour, 3650*24*time.Hour),
		BackoffBase:     l.duration("WORKER_BACKOFF_BASE", 2*time.Second, 10*time.Millisecond, time.Hour),
		BackoffMax:      l.duration("WORKER_BACKOFF_MAX", 30*time.Minute, time.Second, 7*24*time.Hour),
		PeerIdleTTL:     l.duration("VPN_PEER_IDLE_TTL", 24*time.Hour, time.Hour, 90*24*time.Hour),
	}
	c.Retention = RetentionConfig{
		UsageLedgerDays:   l.retentionDays("RETENTION_USAGE_LEDGER_DAYS", 400, 90),
		NotificationsDays: l.retentionDays("RETENTION_NOTIFICATIONS_DAYS", 90, 7),
		PaymentEventsDays: l.retentionDays("RETENTION_PAYMENT_EVENTS_DAYS", 30, 7),
		VPNSessionsDays:   l.retentionDays("RETENTION_VPN_SESSIONS_DAYS", 180, 7),
		PeerEventsDays:    l.retentionDays("RETENTION_PEER_EVENTS_DAYS", 180, 7),
		NodeChangesDays:   l.intRange("RETENTION_NODE_CHANGES_DAYS", 7, 1, 3650),
		SystemSamplesDays: l.intRange("SYSTEM_SAMPLES_DAYS", 30, 1, 365),
		// Personal data (ADR-0049): bounded, never forever.
		DeviceConnectionsDays: l.intRange("RETENTION_DEVICE_CONNECTIONS_DAYS", 180, 7, 3650),
	}
	c.System = SystemConfig{
		OSReleasePath: l.str("SYSTEM_OS_RELEASE_PATH", "/host/os-release"),
		DiskPath:      l.str("SYSTEM_DISK_PATH", "/var/lib/routevpn/disk"),
	}
	for _, p := range [...][2]string{{"SYSTEM_OS_RELEASE_PATH", c.System.OSReleasePath}, {"SYSTEM_DISK_PATH", c.System.DiskPath}} {
		if !strings.HasPrefix(p[1], "/") {
			l.errorf("%s: must be an absolute path", p[0])
		}
	}
	if len(c.Worker.Queues) == 0 {
		// "provisioning" carries the VPN peer jobs (Phase 5).
		c.Worker.Queues = []string{"default", "provisioning"}
	}
	if c.Worker.ID == "" || len(c.Worker.ID) > 200 {
		l.errorf("WORKER_ID must be 1-200 characters")
	}
	if c.Worker.BackoffBase > c.Worker.BackoffMax {
		l.errorf("WORKER_BACKOFF_BASE must not exceed WORKER_BACKOFF_MAX")
	}
	// The idle sweep finds use of a peer in its sessions' handshakes
	// (ADR-0028). If data_retention deletes ended sessions before the idle
	// TTL has passed, a peer used within the TTL loses its only evidence of
	// use and is revoked as idle.
	if days := c.Retention.VPNSessionsDays; days > 0 && time.Duration(days)*24*time.Hour < c.Worker.PeerIdleTTL {
		l.errorf("RETENTION_VPN_SESSIONS_DAYS (%d days) must be 0 or cover VPN_PEER_IDLE_TTL (%s): "+
			"the idle sweep reads handshakes from the sessions this retention deletes", days, c.Worker.PeerIdleTTL)
	}
}

func validateDatabaseURL(l *loader, raw string, env Environment) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
		// Never echo the value: it contains credentials.
		l.errorf("DATABASE_URL: must be a postgres:// or postgresql:// URL with a host")
		return
	}
	// In production the server's certificate must be verified: anything else
	// (disable, allow, prefer, require, or no sslmode, which means prefer) can
	// be intercepted. A database on the same host or private network may be
	// accepted explicitly with DATABASE_ALLOW_INSECURE=true.
	if env.IsProduction() {
		switch mode := u.Query().Get("sslmode"); mode {
		case "verify-ca", "verify-full":
		default:
			if !l.boolean("DATABASE_ALLOW_INSECURE", false) {
				if mode == "" {
					mode = "unset (prefer)"
				}
				l.errorf("DATABASE_URL: sslmode %s does not verify the server in production; use verify-full "+
					"(with sslrootcert) or set DATABASE_ALLOW_INSECURE=true for a co-located database", mode)
			}
		}
	}
}

func validateListenAddr(l *loader, key, addr string) {
	if _, port, err := splitHostPort(addr); err != nil || port == "" {
		l.errorf("%s: %q is not a valid [host]:port listen address", key, addr)
	}
}

func validateOrigin(l *loader, origin string, env Environment) {
	if origin == "*" {
		l.errorf("HTTP_CORS_ALLOWED_ORIGINS: wildcard origin is not allowed; list explicit origins")
		return
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		l.errorf("HTTP_CORS_ALLOWED_ORIGINS: %q is not a bare origin (scheme://host[:port])", origin)
		return
	}
	switch u.Scheme {
	case "https":
	case "http":
		if env.IsProduction() {
			l.errorf("HTTP_CORS_ALLOWED_ORIGINS: %q must use https in production", origin)
		}
	default:
		l.errorf("HTTP_CORS_ALLOWED_ORIGINS: %q must use http or https", origin)
	}
}

// validRoleName mirrors database.ValidRoleName (config must not import the
// database package).
func validRoleName(name string) bool {
	if name == "" || len(name) > 63 || name == "routevpn_app" {
		return false
	}
	for i, r := range name {
		if !(r == '_' || (r >= 'a' && r <= 'z') || (i > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// sentinelMasterPattern bounds a Valkey Sentinel master set name.
var sentinelMasterPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
