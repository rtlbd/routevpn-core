package nodes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// Errors returned to agents. The gateway maps them to gRPC status codes.
var (
	// ErrInvalidToken covers unknown, used, revoked and expired enrolment
	// tokens alike, so a caller learns nothing about which.
	ErrInvalidToken     = errors.New("nodes: invalid or expired enrolment token")
	ErrInvalidCSR       = errors.New("nodes: invalid certificate signing request")
	ErrKeyReused        = errors.New("nodes: this key was already used for a certificate; generate a new key pair")
	ErrAgentTooOld      = errors.New("nodes: agent version is below the supported minimum")
	ErrInvalidAgent     = errors.New("nodes: invalid agent version or capabilities")
	ErrRenewalTooEarly  = errors.New("nodes: the certificate is too new to renew")
	ErrInvalidHeartbeat = errors.New("nodes: invalid heartbeat")
	ErrNoCA             = errors.New("nodes: no issuing CA configured")
)

// AuthError rejects a node certificate; Reason feeds metrics and logs.
type AuthError struct{ Reason string }

func (e *AuthError) Error() string { return "nodes: certificate not accepted (" + e.Reason + ")" }

// Authentication failure reasons.
const (
	AuthUnknownCertificate = "unknown_certificate"
	AuthRevoked            = "revoked"
	AuthExpired            = "expired"
	AuthIdentityMismatch   = "identity_mismatch"
	AuthNoIdentity         = "no_node_identity"
	AuthDecommissioned     = "node_decommissioned"
)

// --- enrolment tokens ---------------------------------------------------------

// enrolPrefix makes leaked enrolment tokens recognisable to secret scanners.
const enrolPrefix = "rvn_enrol_"

var tokenPattern = regexp.MustCompile(`^rvn_enrol_[A-Za-z0-9_-]{43}$`)

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

// EnrolmentToken is a newly issued token. The plaintext is returned once
// and never stored.
type EnrolmentToken struct {
	NodeID    uuid.UUID
	Token     string
	ExpiresAt time.Time
}

// IssueEnrolmentToken creates a single-use token that lets an Agent enrol
// as this node within EnrolmentTokenTTL. Any earlier unused token of the
// node stops working. Issuing a token for an enrolled node allows
// re-enrolment (for example after a key compromise): the old certificates
// are revoked when the new enrolment completes. A fleet node that still
// waits for its automatic enable also needs nodes:write (canIssueToken).
func (s *Service) IssueEnrolmentToken(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) (*EnrolmentToken, error) {
	if !actor.Has(PermEnrol) {
		return nil, ErrForbidden
	}
	var out *EnrolmentToken
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := get(ctx, tx, nodeID, true)
		if err != nil {
			return err
		}
		if n.DecommissionedAt != nil {
			return ErrDecommissioned
		}
		out, err = issueToken(ctx, tx, actor, n)
		return err
	})
	return out, err
}

// fleetOptInPending reports whether n was set up as a fleet node and still
// waits for its automatic enable, which also opts it into the fleet
// (ADR-0048 decision 55).
func fleetOptInPending(n *Node) bool { return n.IsFleetSetup() && n.AutoEnable }

// canIssueToken refuses a token for a node whose next successful probe
// would opt it into the fleet unless the actor may also change nodes
// (nodes:write): a new token re-arms that opt-in, which the setup itself
// requires nodes:write and nodes:enrol for (threat model T71).
func canIssueToken(actor *authctx.Principal, n *Node) error {
	if fleetOptInPending(n) && !actor.Has(PermWrite) {
		return ErrForbidden
	}
	return nil
}

// issueToken replaces the node's unused tokens with a new one and audits
// it. The caller holds the node row lock.
func issueToken(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, n *Node) (*EnrolmentToken, error) {
	if err := canIssueToken(actor, n); err != nil {
		return nil, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	token := enrolPrefix + base64.RawURLEncoding.EncodeToString(raw)
	tag, err := tx.Exec(ctx, `UPDATE vpn_node_enrolment_tokens SET revoked_at = now()
		WHERE node_id = $1 AND used_at IS NULL AND revoked_at IS NULL`, n.ID)
	if err != nil {
		return nil, err
	}
	var expires time.Time
	if err := tx.QueryRow(ctx, `
		INSERT INTO vpn_node_enrolment_tokens (node_id, token_hash, created_by, expires_at)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4)) RETURNING expires_at`,
		n.ID, hashToken(token), actor.UserID, EnrolmentTokenTTL.Seconds()).Scan(&expires); err != nil {
		return nil, err
	}
	ev := audit.User(actor.UserID, "admin.node_enrolment_token_issued").
		Target("vpn_node", n.ID.String()).With("re_enrolment", n.EnrolmentStatus == EnrolmentEnrolled).
		With("replaced_tokens", tag.RowsAffected())
	if n.SetupKind != nil {
		ev = ev.With("kind", string(*n.SetupKind))
	}
	if fleetOptInPending(n) {
		ev = ev.With("fleet_opt_in_pending", true)
	}
	return &EnrolmentToken{NodeID: n.ID, Token: token, ExpiresAt: expires}, audit.Record(ctx, tx, ev)
}

// --- agent identity -------------------------------------------------------------

type version struct {
	major, minor, patch int
	pre                 string
}

var versionPattern = regexp.MustCompile(`^([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})(?:-([0-9A-Za-z.-]{1,32}))?$`)

func parseVersion(s string) (version, bool) {
	m := versionPattern.FindStringSubmatch(s)
	if m == nil {
		return version{}, false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	c, _ := strconv.Atoi(m[3])
	return version{a, b, c, m[4]}, true
}

// less orders versions by major, minor and patch; a pre-release sorts before
// its release, and pre-releases compare as strings.
func (v version) less(o version) bool {
	if v.major != o.major {
		return v.major < o.major
	}
	if v.minor != o.minor {
		return v.minor < o.minor
	}
	if v.patch != o.patch {
		return v.patch < o.patch
	}
	switch {
	case v.pre == o.pre:
		return false
	case v.pre == "":
		return false
	case o.pre == "":
		return true
	}
	return v.pre < o.pre
}

var capabilityPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

const maxCapabilities = 32

// checkAgent validates an Agent's version and capabilities and returns the
// capabilities sorted without duplicates.
func (s *Service) checkAgent(agentVersion string, caps []string) ([]string, error) {
	v, ok := parseVersion(agentVersion)
	if !ok {
		return nil, fmt.Errorf("%w: agent_version must be a semantic version such as 1.2.3", ErrInvalidAgent)
	}
	if v.less(s.minAgent) {
		return nil, ErrAgentTooOld
	}
	if len(caps) > maxCapabilities {
		return nil, fmt.Errorf("%w: at most %d capabilities", ErrInvalidAgent, maxCapabilities)
	}
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		if !capabilityPattern.MatchString(c) {
			return nil, fmt.Errorf("%w: capability %q is malformed", ErrInvalidAgent, truncate(c, 64))
		}
		out = append(out, c)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- registration ---------------------------------------------------------------

// RegisterInput is an enrolment request from an Agent.
type RegisterInput struct {
	Token        string
	CSR          []byte
	AgentVersion string
	Capabilities []string
}

// Enrolment is the result of a successful registration.
type Enrolment struct {
	NodeID uuid.UUID
	Cert   *pki.Issued
}

// Register enrols a node: it consumes the token, signs the CSR, revokes any
// earlier certificates of the node and resets its health to unknown.
func (s *Service) Register(ctx context.Context, in RegisterInput) (*Enrolment, error) {
	if s.ca == nil {
		return nil, ErrNoCA
	}
	if !tokenPattern.MatchString(in.Token) {
		s.events.WithLabelValues("enrolment_rejected").Inc()
		return nil, ErrInvalidToken
	}
	caps, err := s.checkAgent(in.AgentVersion, in.Capabilities)
	if err != nil {
		return nil, err
	}
	csr, err := pki.ParseCSR(in.CSR)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCSR, err)
	}
	hash := hashToken(in.Token)

	var out *Enrolment
	var rejected string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Find the node without locking the token, then lock in the module
		// order: node row, token row.
		var nodeID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT node_id FROM vpn_node_enrolment_tokens WHERE token_hash = $1`, hash).Scan(&nodeID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				rejected = "unknown"
				return nil
			}
			return err
		}
		n, err := get(ctx, tx, nodeID, true)
		if errors.Is(err, ErrNotFound) {
			// Deleted between the two lookups, its tokens with it.
			rejected = "unknown"
			return nil
		}
		if err != nil {
			return err
		}
		var tokenID uuid.UUID
		var used, revoked, expired bool
		if err := tx.QueryRow(ctx, `
			SELECT id, used_at IS NOT NULL, revoked_at IS NOT NULL, expires_at <= now()
			FROM vpn_node_enrolment_tokens WHERE token_hash = $1 FOR UPDATE`, hash).Scan(&tokenID, &used, &revoked, &expired); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				// Pruned between the two lookups.
				rejected = "unknown"
				return nil
			}
			return err
		}
		switch {
		case n.DecommissionedAt != nil:
			// Its tokens were revoked with it; checked anyway.
			rejected = "decommissioned"
		case used:
			rejected = "used"
		case revoked:
			rejected = "revoked"
		case expired:
			rejected = "expired"
		}
		if rejected != "" {
			// Reuse of a known token is a security signal: audit it (the
			// transaction commits; Register still fails).
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "nodes.enrolment_rejected"}.
				Target("vpn_node", nodeID.String()).With("reason", rejected))
		}

		issued, err := s.ca.IssueNodeCertificate(csr, nodeID, time.Now(), s.certTTL)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE vpn_node_enrolment_tokens SET used_at = now() WHERE id = $1`, tokenID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE vpn_node_certificates SET revoked_at = now(), revoked_reason = 're_enrolled'
			WHERE node_id = $1 AND revoked_at IS NULL`, nodeID); err != nil {
			return err
		}
		if err := insertCert(ctx, tx, nodeID, issued, "enrolment"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE vpn_nodes SET enrolment_status = 'enrolled', enrolled_at = COALESCE(enrolled_at, now())
			WHERE id = $1`, nodeID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE vpn_node_status SET health = 'unknown', health_reason = NULL,
			       health_changed_at = CASE WHEN health <> 'unknown' THEN now() ELSE health_changed_at END,
			       consecutive_ok = 0, last_heartbeat_at = NULL, agent_version = $2, capabilities = $3,
			       cpu_ewma = NULL, memory_ratio = NULL, uplink_ratio_ewma = NULL, load_updated_at = NULL, booted_at = NULL
			WHERE node_id = $1`, nodeID, in.AgentVersion, caps); err != nil {
			return err
		}
		reEnrolment := n.EnrolmentStatus == EnrolmentEnrolled
		if reEnrolment {
			// The node may have lost or kept peers: compare with the database.
			if err := provisioning.EnqueueReconcileNode(ctx, tx, provisioning.ReconcileNode{
				NodeID: nodeID, Reason: provisioning.ReconcileNodeReEnrolled,
			}); err != nil {
				return err
			}
		}
		out = &Enrolment{NodeID: nodeID, Cert: issued}
		return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "nodes.enrolled"}.
			Target("vpn_node", nodeID.String()).With("serial", serialHex(issued.Cert)).
			With("agent_version", in.AgentVersion).With("re_enrolment", reEnrolment))
	})
	if err != nil {
		return nil, err
	}
	if rejected != "" {
		s.events.WithLabelValues("enrolment_rejected").Inc()
		s.log.WarnContext(ctx, "node enrolment rejected", slog.String("reason", rejected))
		return nil, ErrInvalidToken
	}
	s.events.WithLabelValues("enrolled").Inc()
	s.log.InfoContext(ctx, "node enrolled", slog.String("node_id", out.NodeID.String()),
		slog.String("serial", serialHex(out.Cert.Cert)))
	return out, nil
}

func serialHex(c *x509.Certificate) string { return hex.EncodeToString(c.SerialNumber.Bytes()) }

func insertCert(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, issued *pki.Issued, via string) error {
	c := issued.Cert
	fp := pki.CertFingerprint(c.Raw)
	spki := pki.SPKIFingerprint(c)
	_, err := tx.Exec(ctx, `
		INSERT INTO vpn_node_certificates (node_id, serial, fingerprint, spki_fingerprint, issuer, not_before, not_after, issued_via)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		nodeID, serialHex(c), fp[:], spki[:], c.Issuer.String(), c.NotBefore, c.NotAfter, via)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "vpn_node_certificates_spki_uq" {
		return ErrKeyReused
	}
	return err
}

// --- authentication -------------------------------------------------------------

// Identity is an authenticated node, valid for one call.
type Identity struct {
	NodeID        uuid.UUID
	CertificateID uuid.UUID
	NotBefore     time.Time
	NotAfter      time.Time
}

// RenewAfter is when the presented certificate should be renewed.
func (i *Identity) RenewAfter() time.Time {
	return i.NotBefore.Add(i.NotAfter.Sub(i.NotBefore) * 2 / 3)
}

// Authenticate maps a client certificate (already verified against the
// trust bundle by TLS) to its node. The certificate must have been issued
// by this Core, be unrevoked and unexpired, and its URI SAN must name the
// node it was issued to. It runs on every call, so revocation takes effect
// immediately, also on open connections.
func (s *Service) Authenticate(ctx context.Context, leaf *x509.Certificate) (*Identity, error) {
	fail := func(reason string) (*Identity, error) {
		s.events.WithLabelValues("authentication_failed").Inc()
		return nil, &AuthError{Reason: reason}
	}
	sanNode, err := pki.NodeIDFromCert(leaf)
	if err != nil {
		return fail(AuthNoIdentity)
	}
	fp := pki.CertFingerprint(leaf.Raw)
	var id Identity
	var revoked, expired, decommissioned bool
	err = s.pool.QueryRow(ctx, `
		SELECT c.id, c.node_id, c.not_before, c.not_after, c.revoked_at IS NOT NULL, c.not_after <= now(),
		       n.decommissioned_at IS NOT NULL
		FROM vpn_node_certificates c JOIN vpn_nodes n ON n.id = c.node_id WHERE c.fingerprint = $1`, fp[:]).
		Scan(&id.CertificateID, &id.NodeID, &id.NotBefore, &id.NotAfter, &revoked, &expired, &decommissioned)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(AuthUnknownCertificate)
	}
	if err != nil {
		return nil, err
	}
	if id.NodeID != sanNode {
		// Only possible if the issuing CA signed a certificate outside this
		// service: a security incident.
		if aerr := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "nodes.identity_mismatch"}.
				Target("vpn_node", id.NodeID.String()).With("certificate_node_id", sanNode.String()))
		}); aerr != nil {
			s.log.ErrorContext(ctx, "auditing a node identity mismatch failed", slog.String("error", aerr.Error()))
		}
		s.log.ErrorContext(ctx, "node certificate names another node", slog.String("node_id", id.NodeID.String()),
			slog.String("certificate_node_id", sanNode.String()))
		return fail(AuthIdentityMismatch)
	}
	if decommissioned {
		// Its certificates were revoked with it; checked anyway.
		return fail(AuthDecommissioned)
	}
	if revoked {
		return fail(AuthRevoked)
	}
	if expired {
		return fail(AuthExpired)
	}
	return &id, nil
}

// --- renewal --------------------------------------------------------------------

// Renew issues a new certificate for a new key pair to an authenticated
// node, once at least half of the presented certificate's lifetime has
// elapsed. Other active certificates of the node, except the presented one,
// are revoked as superseded.
func (s *Service) Renew(ctx context.Context, id *Identity, csrDER []byte) (*pki.Issued, error) {
	if s.ca == nil {
		return nil, ErrNoCA
	}
	csr, err := pki.ParseCSR(csrDER)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCSR, err)
	}
	var out *pki.Issued
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := get(ctx, tx, id.NodeID, true); err != nil {
			return err
		}
		var active, early bool
		if err := tx.QueryRow(ctx, `
			SELECT revoked_at IS NULL AND not_after > now(), now() < not_before + (not_after - not_before) / 2
			FROM vpn_node_certificates WHERE id = $1 AND node_id = $2 FOR UPDATE`, id.CertificateID, id.NodeID).Scan(&active, &early); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return &AuthError{Reason: AuthUnknownCertificate}
			}
			return err
		}
		if !active {
			return &AuthError{Reason: AuthRevoked}
		}
		if early {
			return ErrRenewalTooEarly
		}
		issued, err := s.ca.IssueNodeCertificate(csr, id.NodeID, time.Now(), s.certTTL)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE vpn_node_certificates SET revoked_at = now(), revoked_reason = 'superseded'
			WHERE node_id = $1 AND revoked_at IS NULL AND id <> $2`, id.NodeID, id.CertificateID); err != nil {
			return err
		}
		if err := insertCert(ctx, tx, id.NodeID, issued, "renewal"); err != nil {
			return err
		}
		out = issued
		return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "nodes.certificate_renewed"}.
			Target("vpn_node", id.NodeID.String()).With("serial", serialHex(issued.Cert)))
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues("certificate_renewed").Inc()
	return out, nil
}

// --- heartbeats -----------------------------------------------------------------

// EngineStatus is the Agent's report on its VPN engine.
type EngineStatus string

// Engine statuses.
const (
	EngineOK       EngineStatus = "ok"
	EngineDegraded EngineStatus = "degraded"
	EngineDown     EngineStatus = "down"
)

// HeartbeatInput is a heartbeat from an Agent. Unsigned counters arrive as
// uint64 and must fit PostgreSQL's bigint.
type HeartbeatInput struct {
	AgentVersion     string
	Capabilities     []string
	EngineStatus     EngineStatus
	EngineMessage    string
	CPUPercent       float64
	MemoryUsedBytes  uint64
	MemoryTotalBytes uint64
	RxBytesPerSec    uint64
	TxBytesPerSec    uint64
	ActivePeers      uint32
	UptimeSeconds    uint64
	// Engine is the engine's client-facing configuration (optional; nodes
	// without it receive no peers).
	Engine *EngineReport
	// Engines are all engines of a node with several (they replace Engine
	// when non-empty; capability CapabilityEngines).
	Engines []EngineReport
	// SealingPublicKey is the Agent's X25519 sealing key (ADR-0035):
	// required with CapabilityEngineSettings, 32 bytes when present.
	SealingPublicKey []byte
	// RoundTrip is how long the Agent's previous Heartbeat call took, as
	// the Agent measured it: the node's latency. Nil when not reported.
	RoundTrip *time.Duration
	// Host is the host's load, swap and disk; nil when not reported.
	Host *HostMetricsInput
	// System describes the host and its software; nil when not reported.
	System *HostInfo
}

// HostMetricsInput is a heartbeat's host metrics as the Agent sent them.
type HostMetricsInput struct {
	Load1, Load5, Load15          float64
	SwapUsedBytes, SwapTotalBytes uint64
	DiskUsedBytes, DiskTotalBytes uint64
}

// Bounds of the host details a heartbeat may report.
const (
	MaxLoadAverage  = 10000
	MaxCPUCores     = 4096
	MaxHostTextRune = 200
)

// MaxRoundTrip bounds a reported heartbeat round trip.
const MaxRoundTrip = 60 * time.Second

// CapabilityEngineSettings is the capability of an Agent that applies the
// Core's engine settings and server keys (EnsureEngine, ExportEngineKey;
// ADR-0035).
const CapabilityEngineSettings = "engine_settings.v1"

// checkSealingKey validates the reported sealing key against the
// capabilities.
func checkSealingKey(key []byte, caps []string) error {
	switch {
	case len(key) != 0 && len(key) != 32:
		return fmt.Errorf("%w: sealing_public_key must be 32 bytes", ErrInvalidHeartbeat)
	case len(key) == 0 && slices.Contains(caps, CapabilityEngineSettings):
		return fmt.Errorf("%w: sealing_public_key is required with %s", ErrInvalidHeartbeat, CapabilityEngineSettings)
	}
	return nil
}

// reportedEngines validates the heartbeat's engine set; ok is false when
// the heartbeat reports none (the stored engines are then kept).
func (in *HeartbeatInput) reportedEngines() (engines []*Engine, ok bool, err error) {
	reports := in.Engines
	if len(reports) == 0 {
		if in.Engine == nil {
			return nil, false, nil
		}
		reports = []EngineReport{*in.Engine}
	}
	// Anything beyond one engine named "default" needs an Agent that
	// honours Peer.engine_id; an older Agent would put every peer on its
	// one inbound.
	multi := len(in.Engines) > 0
	for _, r := range reports {
		if r.ID != "" && r.ID != DefaultEngineID {
			multi = true
		}
	}
	if multi && !slices.Contains(in.Capabilities, CapabilityEngines) {
		return nil, false, fmt.Errorf("%w: engines or a non-default engine_id require the capability %s", ErrInvalidHeartbeat, CapabilityEngines)
	}
	engines, err = validateEngines(reports)
	return engines, err == nil, err
}

// HeartbeatResult is what the gateway tells the Agent.
type HeartbeatResult struct {
	ServerTime time.Time
	AdminState AdminState
	Health     Health
	RenewAfter time.Time
}

// heartbeatRow is a validated heartbeat in database types.
type heartbeatRow struct {
	memUsed, memTotal, rx, tx, uptime int64
	peers                             int32
	roundTripMs                       *int64 // within 0..60000 (validate)
	host                              *HostMetrics
	// system holds the status row's host facts; nil entries are stored as
	// NULL.
	system [8]*string // os, kernel, architecture, cpu model, panel, xray, engine backend, awg
	cores  *int32
}

// bigint converts an unsigned counter to PostgreSQL's bigint range.
func bigint(v uint64) (int64, bool) {
	if v > math.MaxInt64 {
		return 0, false
	}
	return int64(v), true
}

func (in *HeartbeatInput) validate() (heartbeatRow, error) {
	var row heartbeatRow
	bad := func(msg string) (heartbeatRow, error) {
		return heartbeatRow{}, fmt.Errorf("%w: %s", ErrInvalidHeartbeat, msg)
	}
	switch in.EngineStatus {
	case EngineOK, EngineDegraded, EngineDown:
	default:
		return bad("engine_status is required")
	}
	in.EngineMessage = strings.TrimSpace(in.EngineMessage)
	if utf8.RuneCountInString(in.EngineMessage) > 200 || !utf8.ValidString(in.EngineMessage) || hasControl(in.EngineMessage) {
		return bad("engine_message must be at most 200 characters without control characters")
	}
	if math.IsNaN(in.CPUPercent) || in.CPUPercent < 0 || in.CPUPercent > 100 {
		return bad("cpu_percent must be between 0 and 100")
	}
	for _, f := range []struct {
		name string
		v    uint64
		dst  *int64
	}{
		{"memory_used_bytes", in.MemoryUsedBytes, &row.memUsed}, {"memory_total_bytes", in.MemoryTotalBytes, &row.memTotal},
		{"rx_bytes_per_second", in.RxBytesPerSec, &row.rx}, {"tx_bytes_per_second", in.TxBytesPerSec, &row.tx},
		{"uptime_seconds", in.UptimeSeconds, &row.uptime},
	} {
		n, ok := bigint(f.v)
		if !ok {
			return bad(f.name + " is out of range")
		}
		*f.dst = n
	}
	if row.memUsed > row.memTotal {
		return bad("memory_used_bytes exceeds memory_total_bytes")
	}
	if in.ActivePeers > math.MaxInt32 {
		return bad("active_peers is out of range")
	}
	row.peers = int32(in.ActivePeers)
	if in.RoundTrip != nil {
		d := *in.RoundTrip
		ms := d.Round(time.Millisecond).Milliseconds()
		if d < 0 || d > MaxRoundTrip || ms < 0 || ms > MaxRoundTrip.Milliseconds() {
			return bad("previous_round_trip must be between 0 and 60 s")
		}
		row.roundTripMs = &ms
	}
	if h := in.Host; h != nil {
		for _, l := range []struct {
			name string
			v    float64
		}{{"load_1m", h.Load1}, {"load_5m", h.Load5}, {"load_15m", h.Load15}} {
			if math.IsNaN(l.v) || l.v < 0 || l.v > MaxLoadAverage {
				return bad(fmt.Sprintf("host.%s must be between 0 and %d", l.name, MaxLoadAverage))
			}
		}
		m := HostMetrics{Load1: h.Load1, Load5: h.Load5, Load15: h.Load15}
		for _, f := range []struct {
			name string
			v    uint64
			dst  *int64
		}{
			{"swap_used_bytes", h.SwapUsedBytes, &m.SwapUsedBytes}, {"swap_total_bytes", h.SwapTotalBytes, &m.SwapTotalBytes},
			{"disk_used_bytes", h.DiskUsedBytes, &m.DiskUsedBytes}, {"disk_total_bytes", h.DiskTotalBytes, &m.DiskTotalBytes},
		} {
			n, ok := bigint(f.v)
			if !ok {
				return bad("host." + f.name + " is out of range")
			}
			*f.dst = n
		}
		switch {
		case m.SwapUsedBytes > m.SwapTotalBytes:
			return bad("host.swap_used_bytes exceeds host.swap_total_bytes")
		case m.DiskTotalBytes == 0:
			return bad("host.disk_total_bytes must be above 0")
		case m.DiskUsedBytes > m.DiskTotalBytes:
			return bad("host.disk_used_bytes exceeds host.disk_total_bytes")
		}
		row.host = &m
	}
	if sys := in.System; sys != nil {
		for i, f := range []struct {
			name string
			v    *string
		}{
			{"os_name", &sys.OSName}, {"kernel_release", &sys.KernelRelease}, {"architecture", &sys.Architecture},
			{"cpu_model", &sys.CPUModel}, {"panel_version", &sys.PanelVersion}, {"xray_version", &sys.XrayVersion},
			{"engine_backend", &sys.EngineBackend}, {"awg_version", &sys.AWGVersion},
		} {
			*f.v = strings.TrimSpace(*f.v)
			if !utf8.ValidString(*f.v) || utf8.RuneCountInString(*f.v) > MaxHostTextRune || hasControl(*f.v) {
				return bad(fmt.Sprintf("host_info.%s must be at most %d characters without control characters", f.name, MaxHostTextRune))
			}
			if *f.v != "" {
				row.system[i] = f.v
			}
		}
		if sys.CPUCores < 0 || sys.CPUCores > MaxCPUCores {
			return bad(fmt.Sprintf("host_info.cpu_cores must be at most %d", MaxCPUCores))
		}
		if sys.CPUCores > 0 {
			c := int32(sys.CPUCores)
			row.cores = &c
		}
	}
	return row, nil
}

// hostArgs are the heartbeat's host metric columns for an INSERT (all NULL
// when not reported).
func (r heartbeatRow) hostArgs() []any {
	h := r.host
	if h == nil {
		return []any{nil, nil, nil, nil, nil, nil, nil}
	}
	return []any{float32(h.Load1), float32(h.Load5), float32(h.Load15), h.SwapUsedBytes, h.SwapTotalBytes, h.DiskUsedBytes, h.DiskTotalBytes}
}

// nextHealth applies one heartbeat to the health state machine:
//
//   - an engine problem makes the node unhealthy at once;
//   - the first good heartbeat after enrolment makes it healthy;
//   - an unhealthy node becomes healthy after RecoveryHeartbeats
//     consecutive good heartbeats (and must then be reconciled).
func nextHealth(cur Health, curReason *string, okCount int, engine EngineStatus) (h Health, reason *string, count int, recovered bool) {
	if engine != EngineOK {
		r := ReasonEngineDegraded
		if engine == EngineDown {
			r = ReasonEngineDown
		}
		return HealthUnhealthy, &r, 0, false
	}
	count = min(okCount+1, 1_000_000)
	switch cur {
	case HealthUnknown:
		return HealthHealthy, nil, count, false
	case HealthUnhealthy:
		if count >= RecoveryHeartbeats {
			return HealthHealthy, nil, count, true
		}
		return HealthUnhealthy, curReason, count, false
	default:
		return HealthHealthy, nil, count, false
	}
}

// Heartbeat records a heartbeat and updates the node's health. A heartbeat
// that ends a time in which the node could not report handshakes for longer
// than provisioning.MaxReportingGap also starts the idle clocks of the
// node's peers again, in the same transaction (reporting.go).
func (s *Service) Heartbeat(ctx context.Context, id *Identity, in HeartbeatInput) (*HeartbeatResult, error) {
	row, err := in.validate()
	if err != nil {
		return nil, err
	}
	engines, reported, err := in.reportedEngines()
	if err != nil {
		return nil, err
	}
	caps, err := s.checkAgent(in.AgentVersion, in.Capabilities)
	if err != nil {
		return nil, err
	}
	if err := checkSealingKey(in.SealingPublicKey, caps); err != nil {
		return nil, err
	}
	var sealingKey []byte
	if len(in.SealingPublicKey) > 0 {
		sealingKey = in.SealingPublicKey
	}
	var res HeartbeatResult
	var changed, recovered bool
	var newHealth Health
	var newReason *string
	// What the heartbeat restarted (nothing, for nearly every heartbeat).
	var restarted struct {
		gap   time.Duration
		cause string
		peers int
	}
	// lockPeers makes the transaction lock the node's provisioning and
	// active peers and restart their idle clocks before it locks the status
	// row. Only a heartbeat that ends a long gap needs that, and that is
	// known once the status row is read; see below.
	lockPeers := false
	record := func(tx pgx.Tx) error {
		restarted.gap, restarted.cause, restarted.peers = 0, "", 0
		// restartedNow is the number of clocks this run restarted before it
		// locked the status row (second run only).
		restartedNow := 0
		if lockPeers {
			clocks, err := provisioning.LockIdleClocks(ctx, tx, id.NodeID)
			if err != nil {
				return err
			}
			// Restart here, before the status row is locked: the update of
			// up to MaxPeers rows (about a second at 20 000) then holds the
			// peers only, not the status row, which the gateway's stream
			// marker refresh and the node's other heartbeats need. It stays
			// in this transaction, so the sweep sees the new clocks exactly
			// when it sees the heartbeat that makes the node reporting.
			if restartedNow, err = provisioning.RestartIdleClocks(ctx, tx, clocks); err != nil {
				return err
			}
		}
		var before reportingBefore
		var curReason *string
		var okCount int
		var (
			prevCPU, prevUplink *float32
			prevLoadAt          *time.Time
			bandwidthMbps       int
		)
		if err := tx.QueryRow(ctx, `
			SELECT s.health, s.health_reason, s.consecutive_ok, s.health_changed_at, s.last_heartbeat_at, n.admin_state,
			       s.cpu_ewma, s.uplink_ratio_ewma, s.load_updated_at, n.bandwidth_mbps
			FROM vpn_node_status s JOIN vpn_nodes n ON n.id = s.node_id
			WHERE s.node_id = $1 FOR UPDATE OF s`, id.NodeID).Scan(&before.health, &curReason, &okCount,
			&before.changedAt, &before.lastBeat, &res.AdminState,
			&prevCPU, &prevUplink, &prevLoadAt, &bandwidthMbps); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		cur := before.health
		// Authenticate ran before this transaction. Re-check the certificate
		// now that the status row is locked (a new statement sees changes
		// committed meanwhile): a revocation or re-enrolment that won the
		// race must not be overwritten by this heartbeat.
		var valid bool
		if err := tx.QueryRow(ctx, `SELECT revoked_at IS NULL AND not_after > now() FROM vpn_node_certificates WHERE id = $1`,
			id.CertificateID).Scan(&valid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !valid {
			return &AuthError{Reason: AuthRevoked}
		}
		var msg *string
		if in.EngineMessage != "" {
			msg = &in.EngineMessage
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO vpn_node_heartbeats (node_id, engine_status, engine_message, cpu_percent, memory_used_bytes,
			    memory_total_bytes, rx_bytes_per_sec, tx_bytes_per_sec, active_peers, uptime_seconds, round_trip_ms,
			    load_1m, load_5m, load_15m, swap_used_bytes, swap_total_bytes, disk_used_bytes, disk_total_bytes)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18) RETURNING received_at`,
			append([]any{id.NodeID, string(in.EngineStatus), msg, float32(in.CPUPercent), row.memUsed, row.memTotal,
				row.rx, row.tx, row.peers, row.uptime, row.roundTripMs}, row.hostArgs()...)...).Scan(&res.ServerTime); err != nil {
			return err
		}
		var count int
		newHealth, newReason, count, recovered = nextHealth(cur, curReason, okCount, in.EngineStatus)
		changed = newHealth != cur || !equalPtr(newReason, curReason)
		// This heartbeat overwrites the record of how long the node could
		// not report. If that was long, the idle clocks of its peers start
		// again in the transaction that makes the node count as reporting,
		// so the idle sweep never sees a reporting node with clocks from
		// before the gap. The first run only decides; the second run has
		// already restarted them above and decides again here.
		//
		// If the second run finds nothing due (another heartbeat of the
		// node committed between the two runs), it has moved the clocks a
		// second time anyway. That is harmless: the first run saw a gap
		// longer than MaxReportingGap in a committed status row, the clocks
		// only move forward (GREATEST), and that move is neither counted
		// nor logged.
		if gap, cause, due := idleClockRestart(before, res.ServerTime, newHealth, changed); due {
			if !lockPeers {
				return errPeerLocksNeeded
			}
			restarted.gap, restarted.cause, restarted.peers = gap, cause, restartedNow
		}
		// The smoothed load figures the scheduler reads (ADR-0040 §4).
		var prevLoad *nodeLoad
		if prevCPU != nil && prevUplink != nil && prevLoadAt != nil {
			prevLoad = &nodeLoad{CPU: float64(*prevCPU), UplinkRatio: float64(*prevUplink), UpdatedAt: *prevLoadAt}
		}
		load := nextLoad(prevLoad, loadSample{at: res.ServerTime, cpu: in.CPUPercent, memUsed: row.memUsed,
			memTotal: row.memTotal, rx: row.rx, tx: row.tx, bandwidthMbps: bandwidthMbps, uptime: row.uptime})
		var memRatio *float32
		if load.MemoryRatio != nil {
			memRatio = new(float32(*load.MemoryRatio))
		}
		if _, err := tx.Exec(ctx, `
			UPDATE vpn_node_status SET health = $2, health_reason = $3, consecutive_ok = $4, last_heartbeat_at = $5,
			       agent_version = $6, capabilities = $7,
			       health_changed_at = CASE WHEN $8 THEN $5 ELSE health_changed_at END,
			       sealing_public_key = $9,
			       os_name = $10, kernel_release = $11, architecture = $12, cpu_model = $13, panel_version = $14,
			       xray_version = $15, cpu_cores = $16,
			       cpu_ewma = $17, memory_ratio = $18, uplink_ratio_ewma = $19, load_updated_at = $20, booted_at = $21,
			       engine_backend = $22, awg_version = $23,
			       `+fleetCapabilitySet+`
			WHERE node_id = $1`,
			id.NodeID, string(newHealth), newReason, count, res.ServerTime, in.AgentVersion, caps, changed, sealingKey,
			row.system[0], row.system[1], row.system[2], row.system[3], row.system[4], row.system[5], row.cores,
			float32(load.CPU), memRatio, float32(load.UplinkRatio), load.UpdatedAt, load.BootedAt,
			row.system[6], row.system[7], ipam.CapabilityFleetAddress, provisioning.FleetCapabilityHysteresis.Seconds()); err != nil {
			return err
		}
		if reported {
			if err := storeEngines(ctx, tx, id.NodeID, engines); err != nil {
				return err
			}
		}
		if recovered {
			return provisioning.EnqueueReconcileNode(ctx, tx, provisioning.ReconcileNode{
				NodeID: id.NodeID, Reason: provisioning.ReconcileNodeRecovered, RequestedAt: res.ServerTime,
			})
		}
		return nil
	}
	// Two transactions hold peer rows and a node's status row: Decommission
	// (peers in ID order, the node row, tokens and certificates, the status
	// row) and the heartbeat that restarts idle clocks. Both take the peers
	// first. A heartbeat holds the status row when it learns that it must
	// restart, so it is rolled back and run once more in this order: the
	// node's provisioning and active peers FOR NO KEY UPDATE in ID order,
	// the update of their clocks, then the status row FOR UPDATE, the
	// certificate re-check, the heartbeat sample (FOR KEY SHARE on the node
	// row through its foreign key), the status update, engines and the
	// reconcile job. The second run decides again under the status lock and
	// never asks for a third.
	err = pgx.BeginFunc(ctx, s.pool, record)
	if errors.Is(err, errPeerLocksNeeded) {
		lockPeers = true
		err = pgx.BeginFunc(ctx, s.pool, record)
	}
	if err != nil {
		var ae *AuthError
		if errors.As(err, &ae) {
			// Revoked between Authenticate and the status lock.
			s.events.WithLabelValues("authentication_failed").Inc()
		}
		return nil, err
	}
	if changed {
		s.recordTransition(ctx, id.NodeID, newHealth, newReason)
	}
	if restarted.peers > 0 {
		s.events.WithLabelValues("idle_clocks_restarted").Inc()
		s.log.InfoContext(ctx, "idle clocks restarted: the node could not report handshakes",
			slog.String("node_id", id.NodeID.String()), slog.Duration("gap", restarted.gap),
			slog.Int("peers", restarted.peers), slog.String("cause", restarted.cause))
	}
	res.Health = newHealth
	res.RenewAfter = id.RenewAfter()
	return &res, nil
}

// fleetCapabilitySet is the heartbeat's SET list for the fleet capability
// period (migration 00057): with the reported capabilities $7, the
// heartbeat's time $5, the capability $24 (fleet_address.v1) and the
// hysteresis $25 in seconds. While the capability is reported the period
// keeps its start (a new period starts when it comes back after the
// hysteresis ran out) and has no loss; the first heartbeat without it
// records the loss, later ones keep that time. Every expression reads the
// row's values from before the update.
const fleetCapabilitySet = `fleet_capable_since = CASE
	           WHEN $24 = ANY($7) THEN CASE
	               WHEN fleet_capable_since IS NOT NULL
	                    AND (fleet_capable_lost_at IS NULL OR fleet_capable_lost_at > $5 - make_interval(secs => $25))
	               THEN fleet_capable_since ELSE $5 END
	           ELSE fleet_capable_since END,
	       fleet_capable_lost_at = CASE
	           WHEN $24 = ANY($7) THEN NULL
	           WHEN fleet_capable_since IS NOT NULL AND fleet_capable_lost_at IS NULL THEN $5
	           ELSE fleet_capable_lost_at END`

func (s *Service) recordTransition(ctx context.Context, nodeID uuid.UUID, h Health, reason *string) {
	r := ""
	if reason != nil {
		r = *reason
	}
	s.transition.WithLabelValues(string(h), r).Inc()
	level := slog.LevelInfo
	if h == HealthUnhealthy {
		level = slog.LevelWarn
	}
	s.log.Log(ctx, level, "node health changed", slog.String("node_id", nodeID.String()),
		slog.String("health", string(h)), slog.String("reason", r))
}

func equalPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
