// Package nodes owns the VPN node fleet: inventory, administrative state,
// enrolment with single-use tokens, node client certificates, heartbeats and
// health. Design: docs/modules/nodes.md, docs/grpc/node-registration.md.
//
// The package is transport-neutral: the node gateway (internal/app/nodegw)
// maps gRPC calls onto Register, Authenticate, Renew and Heartbeat, and the
// REST API maps admin endpoints onto the Admin* methods.
//
// Locking order (deadlock freedom): the vpn_nodes row first, then its
// enrolment token or certificate rows, then its vpn_node_status row, and
// audit.Record last. Writers lock the node row with FOR NO KEY UPDATE, never
// FOR UPDATE: heartbeats lock the status row and then, through the foreign
// key of their sample, take FOR KEY SHARE on the node row, which FOR UPDATE
// would block (a deadlock against Register, which locks node then status).
package nodes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead  authctx.Permission = "nodes:read"
	PermWrite authctx.Permission = "nodes:write"
	PermEnrol authctx.Permission = "nodes:enrol"
)

// Protocol timing. Both the gateway (which tells agents the interval) and
// the worker (which detects missed heartbeats) use these values.
const (
	HeartbeatInterval = 15 * time.Second
	// MissedHeartbeats without a heartbeat make a node unhealthy.
	MissedHeartbeats = 3
	HeartbeatTimeout = MissedHeartbeats * HeartbeatInterval
	// RecoveryHeartbeats consecutive good heartbeats make an unhealthy node
	// healthy again.
	RecoveryHeartbeats = 3
	EnrolmentTokenTTL  = time.Hour
	HeartbeatRetention = 7 * 24 * time.Hour
	// DefaultCertificateTTL is the lifetime of node client certificates.
	DefaultCertificateTTL = 30 * 24 * time.Hour
)

// AdminState is the operator-controlled state of a node.
type AdminState string

// Administrative states. Only enabled nodes receive new peers (Phase 5).
const (
	StateEnabled     AdminState = "enabled"
	StateDisabled    AdminState = "disabled"
	StateMaintenance AdminState = "maintenance"
	StateDraining    AdminState = "draining"
)

// ValidAdminState reports whether s is a known state.
func ValidAdminState(s AdminState) bool {
	switch s {
	case StateEnabled, StateDisabled, StateMaintenance, StateDraining:
		return true
	}
	return false
}

// Health is the Core's view of a node.
type Health string

// Health states.
const (
	HealthUnknown   Health = "unknown"
	HealthHealthy   Health = "healthy"
	HealthUnhealthy Health = "unhealthy"
)

// Reasons for HealthUnhealthy.
const (
	ReasonHeartbeatMissed = "heartbeat_missed"
	ReasonEngineDegraded  = "engine_degraded"
	ReasonEngineDown      = "engine_down"
)

// EnrolmentStatus records whether a node has ever completed enrolment.
type EnrolmentStatus string

// Enrolment statuses.
const (
	EnrolmentPending  EnrolmentStatus = "pending"
	EnrolmentEnrolled EnrolmentStatus = "enrolled"
)

// Limits (mirrored by CHECK constraints in migration 00011).
const (
	MaxPeers        = 20_000
	MaxBandwidth    = 1_000_000
	maxReasonLength = 500
	maxCityLength   = 100
	maxListed       = 1000
	maxCertificates = 100
	// MaxHeartbeatsListed bounds GET /admin/nodes/{id}/heartbeats.
	MaxHeartbeatsListed = 500
)

// Errors.
var (
	ErrNotFound            = errors.New("nodes: node not found")
	ErrNameTaken           = errors.New("nodes: a node with this name already exists")
	ErrForbidden           = errors.New("nodes: forbidden")
	ErrNotEnrolled         = errors.New("nodes: the node has not completed enrolment")
	ErrCertificateNotFound = errors.New("nodes: certificate not found")
	// ErrDecommissioned refuses changes to a decommissioned node.
	ErrDecommissioned = errors.New("nodes: the node is decommissioned")
	// ErrStillEnabled refuses to decommission an enabled node.
	ErrStillEnabled = errors.New("nodes: an enabled node cannot be decommissioned")
	// ErrNotRetired refuses to delete an enrolled node that is not
	// decommissioned.
	ErrNotRetired = errors.New("nodes: an enrolled node must be decommissioned before it is deleted")
	// ErrHasHistory refuses to delete a node that had peers, sessions or
	// usage.
	ErrHasHistory = errors.New("nodes: the node had customers and can only be decommissioned")
)

// Node is a VPN server in the fleet with its live status.
type Node struct {
	ID                  uuid.UUID
	Name                string
	CountryCode         string
	City                string
	RegionCode          string
	PublicHost          string
	VPNPort             int
	MaxPeers            int
	BandwidthMbps       int
	EnrolmentStatus     EnrolmentStatus
	EnrolledAt          *time.Time
	AdminState          AdminState
	AdminStateReason    *string
	AdminStateChangedAt time.Time
	CreatedBy           *uuid.UUID
	CreatedAt           time.Time
	UpdatedAt           time.Time
	// AutoEnable is set for a node created by Setup with auto-enabling: the
	// worker enables it once a connection probe succeeds (ADR-0030).
	// Changing the node's administrative state by hand clears it.
	AutoEnable bool
	// FleetEnabled: an operator opted the node into the fleet (ADR-0048,
	// migration 00062); fleet eligibility requires it.
	FleetEnabled bool
	// SetupKind is how the one-command setup installs the node's server
	// (migration 00066): nil for a node created with Create or before setup
	// kinds existed. Fixed at setup.
	SetupKind *SetupKind
	Status    Status
	// DecommissionedAt is set once the node was retired for good
	// (Decommission); DecommissionedBy and DecommissionReason with it.
	DecommissionedAt   *time.Time
	DecommissionedBy   *uuid.UUID
	DecommissionReason *string
	// Latest is the most recent heartbeat sample (nil before the first).
	Latest *HeartbeatSample
	// Tiers are the plan tiers the node serves (subscriptions of other
	// tiers are never placed on it).
	Tiers []string
	// Latitude and Longitude are the node's position set by an
	// administrator (ADR-0040): both nil or both set.
	Latitude, Longitude *float64
	// Engine is the node's "default" engine as the Agent last reported it
	// (nil until it does, or for a node whose engines all have other IDs).
	Engine *Engine
	// Engines are all engines the Agent has reported, withdrawn ones
	// included, by engine ID.
	Engines []*Engine
	// Sync is the node's revision sync (ADR-0048), nil for a node on the
	// mailbox path. Set only by the admin reads and writes (attachSync);
	// nil on every other path.
	Sync *Sync
}

// Status is a node's live state.
type Status struct {
	Health          Health
	HealthReason    *string
	HealthChangedAt time.Time
	ConsecutiveOK   int
	LastHeartbeatAt *time.Time
	AgentVersion    *string
	Capabilities    []string
	Probe           ProbeStatus
	// System is what the latest heartbeat reported about the host (Agent
	// 0.1.3 and later); nil when it reported nothing.
	System *HostInfo
}

// HostInfo describes a node's host and its software. Empty strings and a
// zero CPUCores mean unknown.
type HostInfo struct {
	OSName        string
	KernelRelease string
	Architecture  string
	CPUModel      string
	CPUCores      int
	PanelVersion  string
	XrayVersion   string
	// EngineBackend is the backend the Agent drives: "xui" (3x-ui) or
	// "awg" (direct AmneziaWG engines, ADR-0048). Other values from a newer
	// Agent are kept as reported.
	EngineBackend string
	// AWGVersion is the amneziawg-go release an "awg" node runs.
	AWGVersion string
}

// HostMetrics is a heartbeat's load, swap and root filesystem.
type HostMetrics struct {
	Load1, Load5, Load15          float64
	SwapUsedBytes, SwapTotalBytes int64
	DiskUsedBytes, DiskTotalBytes int64
}

// ProbeStatus is the state of a node's connection probe (ADR-0030).
type ProbeStatus struct {
	// RequestedAt is set while an operator's probe request waits.
	RequestedAt *time.Time
	// NextAt is when the setup flow probes again after a failure.
	NextAt *time.Time
	// Last is the most recent probe (nil before the first).
	Last *ProbeResult
	// Failures counts consecutive failed probes.
	Failures int
	// PeerInstalled: the node holds the probe's permanent peer for its
	// current pools (ADR-0039), so a probe changes nothing on it and the
	// routine probe covers it.
	PeerInstalled bool
}

// TunnelFailing reports whether the node is enabled and its last
// ProbeFailingAfter (or more) probes failed: customers probably cannot
// connect although its Agent reports.
func (n *Node) TunnelFailing() bool {
	p := n.Status.Probe
	return n.AdminState == StateEnabled && n.DecommissionedAt == nil && p.Last != nil && !p.Last.OK && p.Failures >= ProbeFailingAfter
}

// ProbeResult is one completed probe.
type ProbeResult struct {
	At       time.Time
	OK       bool
	Stage    string
	Error    *string
	Duration time.Duration
}

// HeartbeatSample is one stored heartbeat.
type HeartbeatSample struct {
	ReceivedAt       time.Time
	EngineStatus     EngineStatus
	EngineMessage    *string
	CPUPercent       float64
	MemoryUsedBytes  int64
	MemoryTotalBytes int64
	RxBytesPerSec    int64
	TxBytesPerSec    int64
	ActivePeers      int
	UptimeSeconds    int64
	// RoundTripMs is the node's latency: how long the Agent's previous
	// Heartbeat call took. Nil when the Agent did not report it.
	RoundTripMs *int
	// Host is the host's load, swap and disk; nil when not reported.
	Host *HostMetrics
}

// Certificate is a client certificate issued to a node.
type Certificate struct {
	ID            uuid.UUID
	NodeID        uuid.UUID
	Serial        string
	Fingerprint   []byte
	Issuer        string
	NotBefore     time.Time
	NotAfter      time.Time
	IssuedVia     string
	CreatedAt     time.Time
	RevokedAt     *time.Time
	RevokedReason *string
	RevokedBy     *uuid.UUID
}

// Options configures a Service.
type Options struct {
	// CA signs node certificates. Required for Register and Renew (node
	// gateway only); the API and worker leave it nil.
	CA *pki.CA
	// CertificateTTL defaults to DefaultCertificateTTL.
	CertificateTTL time.Duration
	// MinAgentVersion is the oldest Agent accepted (default "0.1.0").
	MinAgentVersion string
	Log             *slog.Logger
	Registerer      prometheus.Registerer
}

// Service implements node management.
type Service struct {
	pool       *pgxpool.Pool
	ca         *pki.CA
	certTTL    time.Duration
	minAgent   version
	log        *slog.Logger
	events     *prometheus.CounterVec
	transition *prometheus.CounterVec
	fleet      *prometheus.GaugeVec
	// tunnelFailing and latencyHigh count enabled nodes (refreshFleet).
	tunnelFailing, latencyHigh prometheus.Gauge
	// diskHigh and loadHigh count enabled, healthy nodes (refreshFleet).
	diskHigh, loadHigh prometheus.Gauge
}

// NewService returns a node service.
func NewService(pool *pgxpool.Pool, o Options) (*Service, error) {
	if o.CertificateTTL == 0 {
		o.CertificateTTL = DefaultCertificateTTL
	}
	if o.CertificateTTL < 2*time.Hour || o.CertificateTTL > 90*24*time.Hour {
		return nil, errors.New("nodes: certificate lifetime must be between 2h and 90 days")
	}
	if o.MinAgentVersion == "" {
		o.MinAgentVersion = "0.1.0"
	}
	minV, ok := parseVersion(o.MinAgentVersion)
	if !ok {
		return nil, fmt.Errorf("nodes: invalid minimum agent version %q", o.MinAgentVersion)
	}
	if o.CA != nil {
		// Stored with every certificate (CHECK: 1-500 characters).
		if n := len(o.CA.Cert.Subject.String()); n < 1 || n > 500 {
			return nil, errors.New("nodes: the issuing CA subject must be 1-500 characters")
		}
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	s := &Service{pool: pool, ca: o.CA, certTTL: o.CertificateTTL, minAgent: minV, log: o.Log}
	s.events = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "node", Name: "events_total",
		Help: "Node lifecycle events (created, enrolled, enrolment_rejected, certificate_renewed, certificate_revoked, authentication_failed, probe_succeeded, probe_failed, tunnel_failing, auto_enabled, fleet_auto_enabled, decommissioned, deleted, idle_clocks_restarted).",
	}, []string{"event"})
	s.transition = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "node", Name: "health_transitions_total",
		Help: "Node health transitions by new health and reason.",
	}, []string{"health", "reason"})
	s.fleet = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "routevpn", Name: "nodes",
		Help: "Enrolled nodes by health and administrative state (refreshed by the worker's health sweep).",
	}, []string{"health", "admin_state"})
	s.tunnelFailing = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "routevpn", Name: "nodes_tunnel_failing",
		Help: "Enabled nodes whose last connection probes failed (ProbeFailingAfter or more in a row; refreshed by the worker's health sweep).",
	})
	s.latencyHigh = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "routevpn", Name: "nodes_latency_high",
		Help: "Enabled, reporting nodes whose average heartbeat round trip over the last 5 minutes exceeds 500 ms (refreshed by the worker's health sweep).",
	})
	s.diskHigh = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "routevpn", Name: "nodes_disk_high",
		Help: "Enabled, healthy nodes whose root filesystem is at least 90% full in their latest heartbeat (refreshed by the worker's health sweep).",
	})
	s.loadHigh = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "routevpn", Name: "nodes_load_high",
		Help: "Enabled, healthy nodes whose 15-minute load average exceeds their CPU count in their latest heartbeat (refreshed by the worker's health sweep).",
	})
	if o.Registerer != nil {
		for _, c := range []prometheus.Collector{s.events, s.transition, s.fleet, s.tunnelFailing, s.latencyHigh, s.diskHigh, s.loadHigh} {
			if err := o.Registerer.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// --- validation -------------------------------------------------------------

var (
	namePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	countryPattern = regexp.MustCompile(`^[A-Z]{2}$`)
	regionPattern  = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]{1,16})?$`)
	labelPattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// tierPattern is the plans' tier format (internal/plans).
	tierPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// DefaultTier is served by a node created without tiers, and is the tier
// of plans created without one.
const DefaultTier = "standard"

// MaxTiers bounds the tiers of one node (CHECK in migration 00023).
const MaxTiers = 16

type fieldErrors []users.FieldError

func (f *fieldErrors) add(field, reason string) {
	*f = append(*f, users.FieldError{Field: field, Reason: reason})
}

func (f fieldErrors) err() error {
	if len(f) == 0 {
		return nil
	}
	return &users.ValidationError{Fields: f}
}

func cleanText(s string) string { return strings.TrimSpace(s) }

func hasControl(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) }) >= 0
}

// NormalizeHost validates a node's public address: a DNS name (lower-cased,
// without a trailing dot) or an IP address literal without brackets or zone.
func NormalizeHost(h string) (string, bool) {
	h = strings.TrimSpace(h)
	if h == "" || len(h) > 253 {
		return "", false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		if a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			return "", false
		}
		return a.Unmap().String(), true
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, l := range labels {
		if !labelPattern.MatchString(l) {
			return "", false
		}
	}
	// A purely numeric last label would be read as an IPv4 address.
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", false
	}
	return h, true
}

// Fields are the operator-editable attributes of a node. Nil fields are
// unchanged on update; on create every field is required.
type Fields struct {
	Name          *string
	CountryCode   *string
	City          *string
	RegionCode    *string
	PublicHost    *string
	VPNPort       *int
	MaxPeers      *int
	BandwidthMbps *int
	// Tiers default to {standard} on create.
	Tiers *[]string
	// Latitude and Longitude are the node's position (ADR-0040), given
	// together; optional on create. ClearPosition removes the position on
	// update (the scheduler then uses the country centroid); it cannot be
	// combined with a new one.
	Latitude, Longitude *float64
	ClearPosition       bool
}

func (f *Fields) normalise() error {
	var fe fieldErrors
	if f.Name != nil {
		v := strings.ToLower(cleanText(*f.Name))
		if !namePattern.MatchString(v) {
			fe.add("name", "must be 2-63 lowercase letters, digits or '-', starting with a letter or digit")
		}
		f.Name = &v
	}
	if f.CountryCode != nil {
		v := strings.ToUpper(cleanText(*f.CountryCode))
		if !countryPattern.MatchString(v) {
			fe.add("country_code", "must be two letters (ISO 3166-1 alpha-2 format)")
		}
		f.CountryCode = &v
	}
	if f.City != nil {
		v := cleanText(*f.City)
		if n := utf8.RuneCountInString(v); n < 1 || n > maxCityLength || hasControl(v) || !utf8.ValidString(v) {
			fe.add("city", "must be 1-100 characters without control characters")
		}
		f.City = &v
	}
	if f.RegionCode != nil {
		v := strings.ToLower(cleanText(*f.RegionCode))
		if !regionPattern.MatchString(v) {
			fe.add("region_code", "must look like 'sg' or 'us-east' (two letters, optional '-' suffix)")
		}
		f.RegionCode = &v
	}
	if f.PublicHost != nil {
		v, ok := NormalizeHost(*f.PublicHost)
		if !ok {
			fe.add("public_host", "must be a DNS name or an IP address")
		}
		f.PublicHost = &v
	}
	if f.VPNPort != nil && (*f.VPNPort < 1 || *f.VPNPort > 65535) {
		fe.add("vpn_port", "must be between 1 and 65535")
	}
	if f.MaxPeers != nil && (*f.MaxPeers < 1 || *f.MaxPeers > MaxPeers) {
		fe.add("max_peers", fmt.Sprintf("must be between 1 and %d", MaxPeers))
	}
	if f.BandwidthMbps != nil && (*f.BandwidthMbps < 1 || *f.BandwidthMbps > MaxBandwidth) {
		fe.add("bandwidth_mbps", fmt.Sprintf("must be between 1 and %d", MaxBandwidth))
	}
	if f.Tiers != nil {
		seen := map[string]bool{}
		var tiers []string
		ok := len(*f.Tiers) >= 1 && len(*f.Tiers) <= MaxTiers
		for _, t := range *f.Tiers {
			t = strings.ToLower(cleanText(t))
			if !tierPattern.MatchString(t) {
				ok = false
			}
			if !seen[t] {
				seen[t] = true
				tiers = append(tiers, t)
			}
		}
		if !ok {
			fe.add("tiers", fmt.Sprintf("must be 1-%d plan tiers (1-32 lowercase letters, digits, '_' or '-', starting with a letter)", MaxTiers))
		}
		slices.Sort(tiers)
		f.Tiers = &tiers
	}
	f.checkPosition(&fe)
	return fe.err()
}

// checkPosition validates the node's position: both coordinates or
// neither, in range, and not together with ClearPosition.
func (f *Fields) checkPosition(fe *fieldErrors) {
	const together = "latitude and longitude are set together"
	switch {
	case f.ClearPosition && (f.Latitude != nil || f.Longitude != nil):
		fe.add("latitude", "cannot be set and removed at once")
		return
	case f.Latitude == nil && f.Longitude != nil:
		fe.add("latitude", together)
		return
	case f.Latitude != nil && f.Longitude == nil:
		fe.add("longitude", together)
		return
	}
	if f.Latitude != nil && !inRange(*f.Latitude, MaxLatitude) {
		fe.add("latitude", fmt.Sprintf("must be between -%d and %d degrees", MaxLatitude, MaxLatitude))
	}
	if f.Longitude != nil && !inRange(*f.Longitude, MaxLongitude) {
		fe.add("longitude", fmt.Sprintf("must be between -%d and %d degrees", MaxLongitude, MaxLongitude))
	}
}

// Bounds of a node's position in degrees.
const (
	MaxLatitude  = 90
	MaxLongitude = 180
)

func inRange(v float64, bound float64) bool {
	return !math.IsNaN(v) && v >= -bound && v <= bound
}

func validReason(reason *string) (*string, error) {
	if reason == nil {
		return nil, nil
	}
	v := cleanText(*reason)
	if v == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(v) > maxReasonLength || hasControl(v) || !utf8.ValidString(v) {
		var fe fieldErrors
		fe.add("reason", "must be at most 500 characters without control characters")
		return nil, fe.err()
	}
	return &v, nil
}

// --- reads ------------------------------------------------------------------

const nodeColumns = `
	n.id, n.name, n.country_code, n.city, n.region_code, n.public_host, n.vpn_port, n.max_peers,
	n.bandwidth_mbps, n.enrolment_status, n.enrolled_at, n.admin_state, n.admin_state_reason,
	n.admin_state_changed_at, n.created_by, n.created_at, n.updated_at, n.auto_enable,
	s.health, s.health_reason, s.health_changed_at, s.consecutive_ok, s.last_heartbeat_at,
	s.agent_version, s.capabilities,
	s.probe_requested_at, s.probe_next_at, s.last_probe_at, s.last_probe_ok, s.last_probe_stage, s.last_probe_error,
	s.last_probe_ms, s.probe_failures, ` + probePeerInstalled + `,
	h.received_at, h.engine_status, h.engine_message, h.cpu_percent, h.memory_used_bytes,
	h.memory_total_bytes, h.rx_bytes_per_sec, h.tx_bytes_per_sec, h.active_peers, h.uptime_seconds, h.round_trip_ms,
	` + heartbeatHostColumns + `,
	s.os_name, s.kernel_release, s.architecture, s.cpu_model, s.cpu_cores, s.panel_version, s.xray_version,
	s.engine_backend, s.awg_version,
	n.tiers,
	e.kind, e.server_public_key, e.listen_port, e.ipv4_subnet, e.ipv6_subnet, e.params, e.reported_at, e.withdrawn_at,
	n.decommissioned_at, n.decommissioned_by, n.decommission_reason,
	n.latitude, n.longitude, n.fleet_enabled, n.setup_kind`

const nodeFrom = `
	FROM vpn_nodes n
	JOIN vpn_node_status s ON s.node_id = n.id
	LEFT JOIN vpn_node_engines e ON e.node_id = n.id AND e.engine_id = 'default'
	LEFT JOIN LATERAL (
		SELECT * FROM vpn_node_heartbeats hb WHERE hb.node_id = n.id ORDER BY hb.received_at DESC, hb.id DESC LIMIT 1
	) h ON true`

func scanNode(row pgx.Row) (*Node, error) {
	var n Node
	var (
		receivedAt                        *time.Time
		engine                            *string
		engineMsg                         *string
		cpu                               *float32
		memUsed, memTotal, rx, tx, uptime *int64
		peers, roundTrip                  *int32
		engKind                           *string
		engKey, engParams                 []byte
		engPort                           *int32
		engAt, engWithdrawn               *time.Time
		engSubnet, engSubnet6             *netip.Prefix
		probeAt                           *time.Time
		probeOK                           *bool
		probeStage, probeErr              *string
		probeMs                           *int32
		host                              hostScan
		sys                               systemScan
	)
	err := row.Scan(&n.ID, &n.Name, &n.CountryCode, &n.City, &n.RegionCode, &n.PublicHost, &n.VPNPort, &n.MaxPeers,
		&n.BandwidthMbps, &n.EnrolmentStatus, &n.EnrolledAt, &n.AdminState, &n.AdminStateReason,
		&n.AdminStateChangedAt, &n.CreatedBy, &n.CreatedAt, &n.UpdatedAt, &n.AutoEnable,
		&n.Status.Health, &n.Status.HealthReason, &n.Status.HealthChangedAt, &n.Status.ConsecutiveOK,
		&n.Status.LastHeartbeatAt, &n.Status.AgentVersion, &n.Status.Capabilities,
		&n.Status.Probe.RequestedAt, &n.Status.Probe.NextAt, &probeAt, &probeOK, &probeStage, &probeErr, &probeMs,
		&n.Status.Probe.Failures, &n.Status.Probe.PeerInstalled,
		&receivedAt, &engine, &engineMsg, &cpu, &memUsed, &memTotal, &rx, &tx, &peers, &uptime, &roundTrip,
		&host.l1, &host.l5, &host.l15, &host.swapU, &host.swapT, &host.diskU, &host.diskT,
		&sys.os, &sys.kernel, &sys.arch, &sys.cpu, &sys.cores, &sys.panel, &sys.xray,
		&sys.backend, &sys.awg,
		&n.Tiers,
		&engKind, &engKey, &engPort, &engSubnet, &engSubnet6, &engParams, &engAt, &engWithdrawn,
		&n.DecommissionedAt, &n.DecommissionedBy, &n.DecommissionReason,
		&n.Latitude, &n.Longitude, &n.FleetEnabled, &n.SetupKind)
	if err != nil {
		return nil, err
	}
	if engKind != nil {
		params, err := DecodeEngineParams(engParams)
		if err != nil {
			return nil, fmt.Errorf("nodes: stored engine parameters: %w", err)
		}
		n.Engine = &Engine{ID: DefaultEngineID, Kind: *engKind, ServerPublicKey: engKey, ListenPort: int(*engPort), IPv4Subnet: *engSubnet,
			Params: params, ReportedAt: *engAt, WithdrawnAt: engWithdrawn}
		if engSubnet6 != nil {
			n.Engine.IPv6Subnet = *engSubnet6
		}
	}
	if receivedAt != nil {
		n.Latest = &HeartbeatSample{
			ReceivedAt: *receivedAt, EngineStatus: EngineStatus(*engine), EngineMessage: engineMsg,
			CPUPercent: float64(*cpu), MemoryUsedBytes: *memUsed, MemoryTotalBytes: *memTotal,
			RxBytesPerSec: *rx, TxBytesPerSec: *tx, ActivePeers: int(*peers), UptimeSeconds: *uptime,
		}
		if roundTrip != nil {
			ms := int(*roundTrip)
			n.Latest.RoundTripMs = &ms
		}
		n.Latest.Host = host.metrics()
	}
	n.Status.System = sys.info()
	if n.Status.Capabilities == nil {
		n.Status.Capabilities = []string{}
	}
	if probeAt != nil && probeOK != nil && probeStage != nil && probeMs != nil {
		n.Status.Probe.Last = &ProbeResult{At: *probeAt, OK: *probeOK, Stage: *probeStage, Error: probeErr,
			Duration: time.Duration(*probeMs) * time.Millisecond}
	}
	return &n, nil
}

// get reads a node (forUpdate locks its vpn_nodes row).
func get(ctx context.Context, db database.DBTX, id uuid.UUID, forUpdate bool) (*Node, error) {
	if forUpdate {
		var exists bool
		// NO KEY UPDATE: see the locking order in the package comment.
		if err := db.QueryRow(ctx, `SELECT true FROM vpn_nodes WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&exists); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, err
		}
	}
	n, err := scanNode(db.QueryRow(ctx, `SELECT `+nodeColumns+nodeFrom+` WHERE n.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := attachEngines(ctx, db, []*Node{n}); err != nil {
		return nil, err
	}
	return n, nil
}

// attachEngines loads the engines of nodes in one query.
func attachEngines(ctx context.Context, db database.DBTX, ns []*Node) error {
	if len(ns) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(ns))
	byID := make(map[uuid.UUID]*Node, len(ns))
	for i, n := range ns {
		ids[i] = n.ID
		byID[n.ID] = n
		n.Engines = []*Engine{}
	}
	rows, err := db.Query(ctx, `SELECT node_id, `+engineColumns+` FROM vpn_node_engines WHERE node_id = ANY($1) ORDER BY node_id, engine_id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var nodeID uuid.UUID
		e, err := scanEngine(prefixRow{rows, &nodeID})
		if err != nil {
			return err
		}
		byID[nodeID].Engines = append(byID[nodeID].Engines, e)
	}
	return rows.Err()
}

// prefixRow scans a leading node_id column before an engine row.
type prefixRow struct {
	rows   pgx.Rows
	nodeID *uuid.UUID
}

func (r prefixRow) Scan(dest ...any) error { return r.rows.Scan(append([]any{r.nodeID}, dest...)...) }

// Filter narrows AdminList. Zero values match every node that is not
// decommissioned.
type Filter struct {
	AdminState AdminState
	Health     Health
	RegionCode string
	// IncludeDecommissioned also lists decommissioned nodes.
	IncludeDecommissioned bool
}

// AdminList returns nodes ordered by name (at most 1000; fleets are small).
func (s *Service) AdminList(ctx context.Context, actor *authctx.Principal, f Filter) ([]*Node, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	var fe fieldErrors
	if f.AdminState != "" && !ValidAdminState(f.AdminState) {
		fe.add("admin_state", "must be enabled, disabled, maintenance or draining")
	}
	if f.Health != "" && f.Health != HealthUnknown && f.Health != HealthHealthy && f.Health != HealthUnhealthy {
		fe.add("health", "must be unknown, healthy or unhealthy")
	}
	// Normalised like on create and update.
	f.RegionCode = strings.ToLower(strings.TrimSpace(f.RegionCode))
	if f.RegionCode != "" && !regionPattern.MatchString(f.RegionCode) {
		fe.add("region_code", "is not a region code")
	}
	if err := fe.err(); err != nil {
		return nil, err
	}
	q := `SELECT ` + nodeColumns + nodeFrom + ` WHERE ($1 = '' OR n.admin_state = $1) AND ($2 = '' OR s.health = $2)
		AND ($3 = '' OR n.region_code = $3) AND ($4 OR n.decommissioned_at IS NULL) ORDER BY n.name LIMIT ` + fmt.Sprint(maxListed)
	rows, err := s.pool.Query(ctx, q, string(f.AdminState), string(f.Health), f.RegionCode, f.IncludeDecommissioned)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := attachEngines(ctx, s.pool, out); err != nil {
		return nil, err
	}
	if err := attachSync(ctx, s.pool, out...); err != nil {
		return nil, err
	}
	return out, nil
}

// AdminGet returns one node.
func (s *Service) AdminGet(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Node, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return getAdmin(ctx, s.pool, id)
}

// --- admin writes -----------------------------------------------------------

// mapNameTaken maps a duplicate node name to ErrNameTaken: a name is
// unique among the nodes that are not decommissioned
// (vpn_nodes_name_active_uq, migration 00067), so a new node may reuse a
// decommissioned node's name. vpn_nodes_name_uq is the all-time index
// before 00068, which a rollback of 00068 builds again.
func mapNameTaken(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		(pgErr.ConstraintName == "vpn_nodes_name_active_uq" || pgErr.ConstraintName == "vpn_nodes_name_uq") {
		return ErrNameTaken
	}
	return err
}

// Create adds a node in state pending enrolment and administratively
// disabled. It is enabled after it has enrolled.
func (s *Service) Create(ctx context.Context, actor *authctx.Principal, f Fields) (*Node, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if err := f.checkCreate(); err != nil {
		return nil, err
	}
	var out *Node
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, err := insertNode(ctx, tx, actor, f, false, nil)
		if err != nil {
			return err
		}
		if out, err = getAdmin(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_created").Target("vpn_node", id.String()).
			With("name", *f.Name).With("region_code", *f.RegionCode).With("tiers", *f.Tiers))
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues("created").Inc()
	return out, nil
}

// checkCreate requires every attribute of a new node, defaults the tiers
// and normalises the fields.
func (f *Fields) checkCreate() error {
	var fe fieldErrors
	for _, r := range []struct {
		name    string
		missing bool
	}{
		{"name", f.Name == nil}, {"country_code", f.CountryCode == nil}, {"city", f.City == nil},
		{"region_code", f.RegionCode == nil}, {"public_host", f.PublicHost == nil}, {"vpn_port", f.VPNPort == nil},
		{"max_peers", f.MaxPeers == nil}, {"bandwidth_mbps", f.BandwidthMbps == nil},
	} {
		if r.missing {
			fe.add(r.name, "is required")
		}
	}
	if err := fe.err(); err != nil {
		return err
	}
	if f.Tiers == nil {
		f.Tiers = &[]string{DefaultTier}
	}
	return f.normalise()
}

// insertNode adds the node and its status row (checked fields); kind is
// its setup kind (nil for a node created without the one-command setup).
func insertNode(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, f Fields, autoEnable bool, kind *SetupKind) (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO vpn_nodes (id, name, country_code, city, region_code, public_host, vpn_port, max_peers,
		                       bandwidth_mbps, created_by, tiers, auto_enable, latitude, longitude, setup_kind)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		id, *f.Name, *f.CountryCode, *f.City, *f.RegionCode, *f.PublicHost, *f.VPNPort, *f.MaxPeers,
		*f.BandwidthMbps, actor.UserID, *f.Tiers, autoEnable, f.Latitude, f.Longitude, kind); err != nil {
		return uuid.Nil, mapNameTaken(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vpn_node_status (node_id) VALUES ($1)`, id); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// Update edits a node's attributes.
func (s *Service) Update(ctx context.Context, actor *authctx.Principal, id uuid.UUID, f Fields) (*Node, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if err := f.normalise(); err != nil {
		return nil, err
	}
	var sets []string
	var args []any
	var changed []string
	set := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)+1))
		changed = append(changed, col)
	}
	if f.Name != nil {
		set("name", *f.Name)
	}
	if f.CountryCode != nil {
		set("country_code", *f.CountryCode)
	}
	if f.City != nil {
		set("city", *f.City)
	}
	if f.RegionCode != nil {
		set("region_code", *f.RegionCode)
	}
	if f.PublicHost != nil {
		set("public_host", *f.PublicHost)
	}
	if f.VPNPort != nil {
		set("vpn_port", *f.VPNPort)
	}
	if f.MaxPeers != nil {
		set("max_peers", *f.MaxPeers)
	}
	if f.BandwidthMbps != nil {
		set("bandwidth_mbps", *f.BandwidthMbps)
	}
	if f.Tiers != nil {
		set("tiers", *f.Tiers)
	}
	switch {
	case f.Latitude != nil:
		set("latitude", *f.Latitude)
		set("longitude", *f.Longitude)
	case f.ClearPosition:
		set("latitude", nil)
		set("longitude", nil)
	}
	var out *Node
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.DecommissionedAt != nil {
			return ErrDecommissioned
		}
		if len(sets) > 0 {
			q := "UPDATE vpn_nodes SET " + strings.Join(sets, ", ") + " WHERE id = $1"
			if _, err := tx.Exec(ctx, q, append([]any{id}, args...)...); err != nil {
				return mapNameTaken(err)
			}
		}
		if out, err = getAdmin(ctx, tx, id); err != nil {
			return err
		}
		if len(changed) == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_updated").Target("vpn_node", id.String()).With("fields", changed))
	})
	return out, err
}

// SetAdminState changes a node's administrative state. Only an enrolled
// node can be enabled. Setting the current state again changes nothing.
func (s *Service) SetAdminState(ctx context.Context, actor *authctx.Principal, id uuid.UUID, state AdminState, reason *string) (*Node, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if !ValidAdminState(state) {
		var fe fieldErrors
		fe.add("admin_state", "must be enabled, disabled, maintenance or draining")
		return nil, fe.err()
	}
	r, err := validReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Node
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.DecommissionedAt != nil {
			return ErrDecommissioned
		}
		if cur.AdminState == state && !cur.AutoEnable {
			out = cur
			return attachSync(ctx, tx, out)
		}
		if state == StateEnabled && cur.EnrolmentStatus != EnrolmentEnrolled {
			return ErrNotEnrolled
		}
		// The operator takes over: a pending automatic enable is cancelled.
		if _, err := tx.Exec(ctx, `
			UPDATE vpn_nodes SET admin_state = $2, admin_state_reason = $3,
			       admin_state_changed_at = CASE WHEN admin_state = $2 THEN admin_state_changed_at ELSE now() END,
			       auto_enable = false
			WHERE id = $1`, id, string(state), r); err != nil {
			return err
		}
		if out, err = getAdmin(ctx, tx, id); err != nil {
			return err
		}
		ev := audit.User(actor.UserID, "admin.node_state_changed").Target("vpn_node", id.String()).
			With("from", string(cur.AdminState)).With("to", string(state))
		if cur.AutoEnable {
			ev = ev.With("auto_enable_cancelled", true)
		}
		if r != nil {
			ev = ev.With("reason", *r)
		}
		return audit.Record(ctx, tx, ev)
	})
	return out, err
}

// SetFleetEnabled opts the node into the fleet or out of it (ADR-0048,
// security review S1; vpn_nodes.fleet_enabled). Fleet eligibility requires
// it: turning it on lets the worker's reconciler install fleet devices on
// the node once the node is otherwise eligible; turning it off makes the
// reconciler revoke the node's fleet installations (node_drained, at most
// 4,096 per node and minute), as for a disabled or draining node. Setting
// the current value again changes nothing and writes no audit record. A
// decommissioned node is refused (ErrDecommissioned).
//
// On a node set up as SetupFleet that waits to be enabled (auto_enable),
// the operator takes over, as with SetAdminState: the pending automatic
// enable, and with it the automatic fleet opt-in, is cancelled and audited
// (auto_enable_cancelled), even when the value does not change, so an
// explicit "not in the fleet" before the probe is never overridden.
func (s *Service) SetFleetEnabled(ctx context.Context, actor *authctx.Principal, id uuid.UUID, enabled bool) (*Node, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	var out *Node
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.DecommissionedAt != nil {
			return ErrDecommissioned
		}
		cancel := cur.AutoEnable && cur.IsFleetSetup()
		if cur.FleetEnabled == enabled && !cancel {
			out = cur
			return attachSync(ctx, tx, out)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE vpn_nodes SET fleet_enabled = $2, auto_enable = CASE WHEN $3 THEN false ELSE auto_enable END
			WHERE id = $1`, id, enabled, cancel); err != nil {
			return err
		}
		if out, err = getAdmin(ctx, tx, id); err != nil {
			return err
		}
		ev := audit.User(actor.UserID, "admin.node_fleet_changed").Target("vpn_node", id.String()).
			With("from", cur.FleetEnabled).With("to", enabled)
		if cancel {
			ev = ev.With("auto_enable_cancelled", true)
		}
		return audit.Record(ctx, tx, ev)
	})
	return out, err
}

// --- certificates and heartbeats (admin views) -------------------------------

const certColumns = `id, node_id, serial, fingerprint, issuer, not_before, not_after, issued_via, created_at,
	revoked_at, revoked_reason, revoked_by`

func scanCert(row pgx.Row) (*Certificate, error) {
	var c Certificate
	err := row.Scan(&c.ID, &c.NodeID, &c.Serial, &c.Fingerprint, &c.Issuer, &c.NotBefore, &c.NotAfter, &c.IssuedVia,
		&c.CreatedAt, &c.RevokedAt, &c.RevokedReason, &c.RevokedBy)
	return &c, err
}

// AdminCertificates lists a node's certificates, newest first (at most 100).
func (s *Service) AdminCertificates(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) ([]*Certificate, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	if _, err := get(ctx, s.pool, nodeID, false); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+certColumns+` FROM vpn_node_certificates WHERE node_id = $1
		ORDER BY created_at DESC, id DESC LIMIT `+fmt.Sprint(maxCertificates), nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Certificate{}
	for rows.Next() {
		c, err := scanCert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RevokeCertificate revokes one of a node's certificates; the node gateway
// refuses it from the next call on. Revoking twice changes nothing.
func (s *Service) RevokeCertificate(ctx context.Context, actor *authctx.Principal, nodeID, certID uuid.UUID) (*Certificate, error) {
	if !actor.Has(PermEnrol) {
		return nil, ErrForbidden
	}
	var out *Certificate
	revoked := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := get(ctx, tx, nodeID, true); err != nil {
			return err
		}
		c, err := scanCert(tx.QueryRow(ctx, `SELECT `+certColumns+` FROM vpn_node_certificates
			WHERE id = $1 AND node_id = $2 FOR UPDATE`, certID, nodeID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCertificateNotFound
		}
		if err != nil {
			return err
		}
		if c.RevokedAt != nil {
			out = c
			return nil
		}
		if out, err = scanCert(tx.QueryRow(ctx, `UPDATE vpn_node_certificates
			SET revoked_at = now(), revoked_reason = 'admin', revoked_by = $2
			WHERE id = $1 RETURNING `+certColumns, certID, actor.UserID)); err != nil {
			return err
		}
		revoked = true
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_certificate_revoked").
			Target("vpn_node", nodeID.String()).With("certificate_id", certID.String()).With("serial", c.Serial))
	})
	if err != nil {
		return nil, err
	}
	if revoked {
		s.events.WithLabelValues("certificate_revoked").Inc()
	}
	return out, nil
}

// AdminHeartbeats returns a node's most recent heartbeats, newest first.
func (s *Service) AdminHeartbeats(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID, limit int) ([]HeartbeatSample, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	if limit < 1 || limit > MaxHeartbeatsListed {
		var fe fieldErrors
		fe.add("limit", fmt.Sprintf("must be between 1 and %d", MaxHeartbeatsListed))
		return nil, fe.err()
	}
	if _, err := get(ctx, s.pool, nodeID, false); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT received_at, engine_status, engine_message, cpu_percent, memory_used_bytes, memory_total_bytes,
		       rx_bytes_per_sec, tx_bytes_per_sec, active_peers, uptime_seconds, round_trip_ms,
		       `+heartbeatHostColumns+`
		FROM vpn_node_heartbeats h WHERE h.node_id = $1 ORDER BY h.received_at DESC, h.id DESC LIMIT $2`, nodeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HeartbeatSample{}
	for rows.Next() {
		var h HeartbeatSample
		var cpu float32
		var host hostScan
		if err := rows.Scan(&h.ReceivedAt, &h.EngineStatus, &h.EngineMessage, &cpu, &h.MemoryUsedBytes, &h.MemoryTotalBytes,
			&h.RxBytesPerSec, &h.TxBytesPerSec, &h.ActivePeers, &h.UptimeSeconds, &h.RoundTripMs,
			&host.l1, &host.l5, &host.l15, &host.swapU, &host.swapT, &host.diskU, &host.diskT); err != nil {
			return nil, err
		}
		h.CPUPercent = float64(cpu)
		h.Host = host.metrics()
		out = append(out, h)
	}
	return out, rows.Err()
}

// heartbeatHostColumns are a heartbeat's host metrics (alias h), in the
// order hostScan scans them.
const heartbeatHostColumns = `h.load_1m, h.load_5m, h.load_15m, h.swap_used_bytes, h.swap_total_bytes, h.disk_used_bytes, h.disk_total_bytes`

// hostScan receives heartbeatHostColumns.
type hostScan struct {
	l1, l5, l15                *float32
	swapU, swapT, diskU, diskT *int64
}

// metrics is nil unless the heartbeat reported host metrics (the columns
// are all NULL or all set, vpn_node_heartbeats_host_complete).
func (h hostScan) metrics() *HostMetrics {
	if h.l1 == nil || h.l5 == nil || h.l15 == nil || h.swapU == nil || h.swapT == nil || h.diskU == nil || h.diskT == nil {
		return nil
	}
	return &HostMetrics{Load1: float64(*h.l1), Load5: float64(*h.l5), Load15: float64(*h.l15),
		SwapUsedBytes: *h.swapU, SwapTotalBytes: *h.swapT, DiskUsedBytes: *h.diskU, DiskTotalBytes: *h.diskT}
}

// systemScan receives a status row's host facts.
type systemScan struct {
	os, kernel, arch, cpu, panel, xray, backend, awg *string
	cores                                            *int32
}

// info is nil when the latest heartbeat reported no host facts.
func (s systemScan) info() *HostInfo {
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	i := HostInfo{OSName: str(s.os), KernelRelease: str(s.kernel), Architecture: str(s.arch), CPUModel: str(s.cpu),
		PanelVersion: str(s.panel), XrayVersion: str(s.xray), EngineBackend: str(s.backend), AWGVersion: str(s.awg)}
	if s.cores != nil {
		i.CPUCores = int(*s.cores)
	}
	if i == (HostInfo{}) {
		return nil
	}
	return &i
}
