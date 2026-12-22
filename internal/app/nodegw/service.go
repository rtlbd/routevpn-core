package nodegw

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"runtime/debug"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// NodeService is the part of *nodes.Service the gateway uses.
type NodeService interface {
	Register(ctx context.Context, in nodes.RegisterInput) (*nodes.Enrolment, error)
	Authenticate(ctx context.Context, leaf *x509.Certificate) (*nodes.Identity, error)
	Renew(ctx context.Context, id *nodes.Identity, csr []byte) (*pki.Issued, error)
	Heartbeat(ctx context.Context, id *nodes.Identity, in nodes.HeartbeatInput) (*nodes.HeartbeatResult, error)
}

// registerRule limits enrolment attempts per source address (fail closed:
// enrolment is a credential exchange).
var registerRule = ratelimit.Rule{Name: "nodegw.register.ip", Limit: 10, Window: time.Minute}

// callTimeout bounds every unary call.
const callTimeout = 10 * time.Second

// methods that may be called without a client certificate.
var anonymousMethods = map[string]bool{
	agentv1.AgentService_RegisterNode_FullMethodName: true,
}

type identityKey struct{}

func identityFrom(ctx context.Context) *nodes.Identity {
	id, _ := ctx.Value(identityKey{}).(*nodes.Identity)
	return id
}

// server implements agentv1.AgentServiceServer.
type server struct {
	agentv1.UnimplementedAgentServiceServer
	nodes   NodeService
	limiter ratelimit.Hitter
	log     *slog.Logger
	metrics *metrics
	hub     *hub
	// auditLocation is AUDIT_RECORD_LOCATION, set on every call's
	// context: gRPC call contexts do not derive from Run's.
	auditLocation bool
}

type metrics struct {
	requests       *prometheus.CounterVec
	duration       *prometheus.HistogramVec
	expiry         *prometheus.GaugeVec
	streams        prometheus.Gauge
	streamMessages *prometheus.CounterVec
	sync           *syncMetrics
}

// syncMetrics are the revision sync metrics (ADR-0048). Every label has a
// fixed, small set of values.
type syncMetrics struct {
	// sent: PeerSync messages by mode.
	sent *prometheus.CounterVec
	// acks: answers to PeerSync by outcome.
	acks *prometheus.CounterVec
	// membership: joins, resumptions, leaves and refusals.
	membership *prometheus.CounterVec
	// cycles: leaves of revision sync by node class (fleet: opted into the
	// fleet; standard: not). Each leave revokes the node's fleet
	// installations and restarts its FleetSyncHold.
	cycles *prometheus.CounterVec
	// resume: the resume decision on a stream open or a cursor report.
	resume *prometheus.CounterVec
	// snapshots: snapshot transfers started, by reason.
	snapshots *prometheus.CounterVec
	// requests: Agent snapshot requests, accepted or rate-limited.
	requests *prometheus.CounterVec
	// results: engine apply results that changed something, by outcome.
	results *prometheus.CounterVec
	// dropped: engine apply results that changed nothing, by reason.
	dropped *prometheus.CounterVec
	// digests: desired-set digest checks, by outcome.
	digests *prometheus.CounterVec
	// legacyDropped: mailbox peer commands not sent to a sync node.
	legacyDropped prometheus.Counter
	// builds: snapshot reads (built), resends of the last read (reused)
	// and reads held back by the per-node limit (rate_limited).
	builds *prometheus.CounterVec
	// violations: Agent messages that break the contract, by message.
	violations *prometheus.CounterVec
	// eventsDropped: revision sync events over the per-stream limit.
	eventsDropped *prometheus.CounterVec
	// applyFailures: engine apply results that could not be recorded (the
	// stream is ended so the Agent sends them again).
	applyFailures prometheus.Counter
	// stateFailures: streams ended because the node's sync membership
	// could not be read or ended.
	stateFailures prometheus.Counter
	// ready and revoke: seconds to activation and to confirmed removal
	// on the sync path (database clock).
	ready  *prometheus.HistogramVec
	revoke *prometheus.HistogramVec
}

func newSyncMetrics() *syncMetrics {
	counter := func(name, help string, labels ...string) *prometheus.CounterVec {
		return prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "nodegw", Name: name, Help: help}, labels)
	}
	m := &syncMetrics{
		sent: counter("sync_messages_total", "PeerSync messages sent to Agents, by mode (delta, snapshot_begin, snapshot_chunk, snapshot_end, remove_only).", "mode"),
		acks: counter("sync_acks_total", "Answers to PeerSync messages, by outcome (ok, failed_precondition, unavailable, invalid_argument, "+
			"invalid, timeout, late).", "outcome"),
		membership: counter("sync_membership_total", "Revision sync membership events: joined (new sync row), resumed, left "+
			"(back to the mailbox), refused (no peersync.v1 with the awg backend).", "event"),
		cycles: counter("sync_cycles_total", "Revision sync leave/join cycles: nodes that left revision sync (back to the mailbox), "+
			"by node class (fleet: opted into the fleet, its fleet installations revoked; standard). Each restarts the node's "+
			"10-minute hold before fleet installations are created on it again.", "class"),
		resume: counter("sync_resume_total", "Resume decisions from the Agent's reported cursor: delta, or the snapshot reason "+
			"(cursor_unknown, cursor_pruned, cursor_regressed, node_mismatch, digest_mismatch, agent_request, admin).", "decision"),
		snapshots: counter("sync_snapshots_total", "Snapshot transfers started (a retry counts again), by reason.", "reason"),
		requests:  counter("sync_requests_total", "Agent snapshot requests (SyncRequest), by outcome (accepted, rate_limited, ignored).", "outcome"),
		results: counter("sync_results_total", "Engine apply results that changed something, by outcome (activated, revoked, applied, "+
			"failed, probe_installed).", "outcome"),
		dropped: counter("sync_results_dropped_total", "Engine apply results that changed nothing, by reason (invalid, foreign_node, "+
			"foreign_peer, stale, future_generation, not_owner, not_sync_node, repeated, remove_failed, too_many).", "reason"),
		builds: counter("sync_snapshot_builds_total", "Snapshot reads of a node's desired state (built), transfers that sent the "+
			"last read again at an unchanged desired revision (reused), and reads held back by the per-node limit (rate_limited).", "result"),
		violations: counter("sync_violations_total", "Agent messages that break the peersync.v1 contract and are ignored, by message "+
			"(sync_status: a cursor report for another node).", "message"),
		eventsDropped: counter("sync_events_dropped_total", "Revision sync events dropped over the per-stream limit, by event "+
			"(peer_apply, sync_status, sync_request).", "event"),
		digests: counter("sync_digest_checks_total", "Desired-set digest checks, by outcome (match, mismatch).", "outcome"),
		legacyDropped: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "nodegw", Name: "sync_legacy_commands_dropped_total",
			Help: "Mailbox peer commands (EnsurePeer, RevokePeer, Reconcile) expired instead of sent, because the node syncs by revision."}),
		applyFailures: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "nodegw", Name: "sync_apply_failures_total",
			Help: "Engine apply results (PeerApplyStatus) that could not be recorded; each ends the Agent's stream so it sends them again."}),
		stateFailures: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "nodegw", Name: "sync_state_failures_total",
			Help: "Agent streams ended UNAVAILABLE because the node's revision sync membership could not be read or ended (the next stream tries again)."}),
		ready: prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "peer_ready_seconds",
			Help: "Seconds from a VPN peer's creation to its activation (database clock), observed once per peer when it becomes active, " +
				"by the path that activated it (the node gateway: sync for session peers, fleet for fleet installations).",
			Buckets: sessions.ConnectLatencyBuckets()}, []string{"path"}),
		revoke: prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "peer_revoke_seconds",
			Help: "Seconds from a VPN peer's revocation request (revoke_requested_at) to the node's confirmed removal (database clock), " +
				"by path (sync: an engine apply result).",
			Buckets: sessions.ConnectLatencyBuckets()}, []string{"path"}),
	}
	// Every fixed label value starts at 0, so an alert on increase() sees
	// the first event after a restart (a series that appears at 1 has no
	// increase).
	for vec, values := range map[*prometheus.CounterVec][]string{
		m.sent:          {"delta", "snapshot_begin", "snapshot_chunk", "snapshot_end", "remove_only"},
		m.acks:          {"ok", "failed_precondition", "unavailable", "invalid_argument", "invalid", "timeout", "late"},
		m.membership:    {"joined", "resumed", "left", "refused"},
		m.cycles:        {provisioning.NodeClassFleet, provisioning.NodeClassStandard},
		m.requests:      {"accepted", "rate_limited", "ignored"},
		m.results:       {"activated", "revoked", "applied", "failed", "probe_installed"},
		m.dropped:       append(provisioning.ApplyDropReasons(), "foreign_node", "too_many"),
		m.builds:        {"built", "reused", "rate_limited"},
		m.violations:    {"sync_status"},
		m.eventsDropped: {eventPeerApply.String(), eventSyncStatus.String(), eventSyncRequest.String()},
		m.digests:       {"match", "mismatch"},
	} {
		for _, v := range values {
			vec.WithLabelValues(v)
		}
	}
	// Histograms too, so the fleet path shows from the start.
	m.ready.WithLabelValues("sync")
	m.ready.WithLabelValues("fleet")
	m.revoke.WithLabelValues("sync")
	return m
}

func (m *syncMetrics) collectors() []prometheus.Collector {
	return []prometheus.Collector{m.sent, m.acks, m.membership, m.cycles, m.resume, m.snapshots, m.requests, m.results, m.dropped, m.digests,
		m.legacyDropped, m.builds, m.violations, m.eventsDropped, m.applyFailures, m.stateFailures, m.ready, m.revoke}
}

func newMetrics(reg prometheus.Registerer) (*metrics, error) {
	m := &metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "nodegw", Name: "requests_total",
			Help: "Agent gRPC calls by method and status code.",
		}, []string{"method", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "routevpn", Subsystem: "nodegw", Name: "request_duration_seconds",
			Help:    "Agent gRPC call duration by method.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"method"}),
		expiry: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "routevpn", Subsystem: "nodegw", Name: "certificate_expiry_timestamp_seconds",
			Help: "Expiry (Unix time) of the gateway's server certificate, the issuing CA and the trust anchors.",
		}, []string{"certificate"}),
	}
	m.streams = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "routevpn", Subsystem: "nodegw", Name: "streams",
		Help: "Agent Connect streams open on this gateway.",
	})
	m.streamMessages = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "nodegw", Name: "stream_messages_total",
		Help: "Messages received on Agent streams, by type.",
	}, []string{"type"})
	m.sync = newSyncMetrics()
	for _, c := range append([]prometheus.Collector{m.requests, m.duration, m.expiry, m.streams, m.streamMessages}, m.sync.collectors()...) {
		if err := reg.Register(c); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func shortMethod(full string) string {
	if i := strings.LastIndexByte(full, '/'); i >= 0 {
		return full[i+1:]
	}
	return full
}

// unaryInterceptor recovers panics, bounds the call, authenticates the
// node (every method except RegisterNode), rate limits enrolment, and
// records metrics and an access log line. It never logs request bodies:
// they carry enrolment tokens and CSRs.
func (s *server) unaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	ctx = audit.WithLocation(ctx, s.auditLocation)
	start := time.Now()
	method := shortMethod(info.FullMethod)
	remote := peerAddr(ctx)
	defer func() {
		if p := recover(); p != nil {
			s.log.ErrorContext(ctx, "panic in gRPC handler", slog.String("method", method), slog.Any("panic", p),
				slog.String("stack", string(debug.Stack())))
			err = status.Error(codes.Internal, "internal error")
		}
		code := status.Code(err)
		s.metrics.requests.WithLabelValues(method, code.String()).Inc()
		s.metrics.duration.WithLabelValues(method).Observe(time.Since(start).Seconds())
		attrs := []any{slog.String("method", method), slog.String("code", code.String()),
			slog.Duration("duration", time.Since(start)), slog.String("remote", remote.String())}
		if id := identityFrom(ctx); id != nil {
			attrs = append(attrs, slog.String("node_id", id.NodeID.String()))
		}
		level := slog.LevelDebug // heartbeats every 15 s per node
		if code != codes.OK || method != "Heartbeat" {
			level = slog.LevelInfo
		}
		if code == codes.Internal || code == codes.Unknown {
			level = slog.LevelError
		}
		s.log.Log(ctx, level, "agent call", attrs...)
	}()

	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	if anonymousMethods[info.FullMethod] {
		if err := ratelimit.Enforce(ctx, s.limiter, registerRule, ratelimit.IPKey(remote)); err != nil {
			var ex *ratelimit.ExceededError
			if errors.As(err, &ex) {
				return nil, status.Error(codes.ResourceExhausted, "too many enrolment attempts; retry later")
			}
			s.log.ErrorContext(ctx, "enrolment rate limiter unavailable", slog.String("error", err.Error()))
			return nil, status.Error(codes.Unavailable, "temporarily unavailable")
		}
		return handler(ctx, req)
	}

	leaf := clientLeaf(ctx)
	if leaf == nil {
		return nil, status.Error(codes.Unauthenticated, "a client certificate is required")
	}
	id, err := s.nodes.Authenticate(ctx, leaf)
	if err != nil {
		var ae *nodes.AuthError
		if errors.As(err, &ae) {
			s.log.WarnContext(ctx, "node certificate rejected", slog.String("reason", ae.Reason),
				slog.String("serial", leaf.SerialNumber.Text(16)), slog.String("remote", remote.String()))
			return nil, status.Error(codes.Unauthenticated, "client certificate not accepted")
		}
		return nil, s.internal(ctx, err)
	}
	return handler(context.WithValue(ctx, identityKey{}, id), req)
}

func peerAddr(ctx context.Context) netip.Addr {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return netip.Addr{}
	}
	if tcp, ok := p.Addr.(*net.TCPAddr); ok {
		a, _ := netip.AddrFromSlice(tcp.IP)
		return a.Unmap()
	}
	ap, err := netip.ParseAddrPort(p.Addr.String())
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// clientLeaf returns the verified client certificate, or nil.
func clientLeaf(ctx context.Context) *x509.Certificate {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil
	}
	ti, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(ti.State.VerifiedChains) == 0 || len(ti.State.VerifiedChains[0]) == 0 {
		return nil
	}
	return ti.State.VerifiedChains[0][0]
}

func (s *server) internal(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, "deadline exceeded")
	}
	if errors.Is(err, context.Canceled) {
		return status.Error(codes.Canceled, "canceled")
	}
	s.log.ErrorContext(ctx, "agent call failed", slog.String("error", err.Error()))
	return status.Error(codes.Internal, "internal error")
}

// toStatus maps domain errors to gRPC status codes (docs/grpc/agent-protocol.md#errors).
func (s *server) toStatus(ctx context.Context, err error) error {
	msg := strings.TrimPrefix(err.Error(), "nodes: ")
	var ae *nodes.AuthError
	switch {
	case errors.Is(err, nodes.ErrInvalidToken):
		return status.Error(codes.Unauthenticated, "invalid or expired enrolment token")
	case errors.As(err, &ae), errors.Is(err, nodes.ErrNotFound):
		return status.Error(codes.Unauthenticated, "client certificate not accepted")
	case errors.Is(err, nodes.ErrInvalidCSR), errors.Is(err, nodes.ErrInvalidAgent), errors.Is(err, nodes.ErrInvalidHeartbeat):
		return status.Error(codes.InvalidArgument, msg)
	case errors.Is(err, nodes.ErrKeyReused):
		return status.Error(codes.AlreadyExists, msg)
	case errors.Is(err, nodes.ErrAgentTooOld), errors.Is(err, nodes.ErrRenewalTooEarly):
		return status.Error(codes.FailedPrecondition, msg)
	case errors.Is(err, pki.ErrIssuerExpiring):
		s.log.ErrorContext(ctx, "the issuing CA expires too soon to issue node certificates; rotate it")
		return status.Error(codes.Unavailable, "certificate issuance is temporarily unavailable")
	}
	return s.internal(ctx, err)
}

func issued(c *pki.Issued) *agentv1.IssuedCertificate {
	return &agentv1.IssuedCertificate{
		CertificateDer: c.DER(),
		ChainDer:       c.Chain,
		NotAfter:       timestamppb.New(c.Cert.NotAfter),
		RenewAfter:     timestamppb.New(pki.RenewAfter(c.Cert)),
	}
}

// RegisterNode implements agentv1.AgentServiceServer.
func (s *server) RegisterNode(ctx context.Context, req *agentv1.RegisterNodeRequest) (*agentv1.RegisterNodeResponse, error) {
	e, err := s.nodes.Register(ctx, nodes.RegisterInput{
		Token: req.GetEnrolmentToken(), CSR: req.GetCsrDer(),
		AgentVersion: req.GetAgentVersion(), Capabilities: req.GetCapabilities(),
	})
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	return &agentv1.RegisterNodeResponse{
		NodeId:            e.NodeID.String(),
		Certificate:       issued(e.Cert),
		HeartbeatInterval: durationpb.New(nodes.HeartbeatInterval),
	}, nil
}

// RenewCertificate implements agentv1.AgentServiceServer.
func (s *server) RenewCertificate(ctx context.Context, req *agentv1.RenewCertificateRequest) (*agentv1.RenewCertificateResponse, error) {
	c, err := s.nodes.Renew(ctx, identityFrom(ctx), req.GetCsrDer())
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	return &agentv1.RenewCertificateResponse{Certificate: issued(c)}, nil
}

var engineStatus = map[agentv1.EngineStatus]nodes.EngineStatus{
	agentv1.EngineStatus_ENGINE_STATUS_OK:       nodes.EngineOK,
	agentv1.EngineStatus_ENGINE_STATUS_DEGRADED: nodes.EngineDegraded,
	agentv1.EngineStatus_ENGINE_STATUS_DOWN:     nodes.EngineDown,
}

var adminState = map[nodes.AdminState]agentv1.AdminState{
	nodes.StateEnabled:     agentv1.AdminState_ADMIN_STATE_ENABLED,
	nodes.StateDisabled:    agentv1.AdminState_ADMIN_STATE_DISABLED,
	nodes.StateMaintenance: agentv1.AdminState_ADMIN_STATE_MAINTENANCE,
	nodes.StateDraining:    agentv1.AdminState_ADMIN_STATE_DRAINING,
}

var healthState = map[nodes.Health]agentv1.HealthState{
	nodes.HealthUnknown:   agentv1.HealthState_HEALTH_STATE_UNKNOWN,
	nodes.HealthHealthy:   agentv1.HealthState_HEALTH_STATE_HEALTHY,
	nodes.HealthUnhealthy: agentv1.HealthState_HEALTH_STATE_UNHEALTHY,
}

// Heartbeat implements agentv1.AgentServiceServer.
func (s *server) Heartbeat(ctx context.Context, req *agentv1.HeartbeatRequest) (*agentv1.HeartbeatResponse, error) {
	m := req.GetMetrics()
	if m == nil {
		return nil, status.Error(codes.InvalidArgument, "metrics are required")
	}
	var engine *nodes.EngineReport
	if e := req.GetEngine(); e != nil {
		r := engineReport(e)
		engine = &r
	}
	// Bounded before conversion; nodes validates the set.
	if len(req.GetEngines()) > nodes.MaxEngines {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d engines", nodes.MaxEngines)
	}
	var engines []nodes.EngineReport
	for _, e := range req.GetEngines() {
		engines = append(engines, engineReport(e))
	}
	var roundTrip *time.Duration
	if rt := req.GetPreviousRoundTrip(); rt != nil {
		if err := rt.CheckValid(); err != nil {
			return nil, status.Error(codes.InvalidArgument, "previous_round_trip is not a valid duration")
		}
		d := rt.AsDuration()
		roundTrip = &d
	}
	r, err := s.nodes.Heartbeat(ctx, identityFrom(ctx), nodes.HeartbeatInput{
		Engine:           engine,
		Engines:          engines,
		AgentVersion:     req.GetAgentVersion(),
		Capabilities:     req.GetCapabilities(),
		EngineStatus:     engineStatus[req.GetEngineStatus()],
		EngineMessage:    req.GetEngineMessage(),
		CPUPercent:       m.GetCpuPercent(),
		MemoryUsedBytes:  m.GetMemoryUsedBytes(),
		MemoryTotalBytes: m.GetMemoryTotalBytes(),
		RxBytesPerSec:    m.GetRxBytesPerSecond(),
		TxBytesPerSec:    m.GetTxBytesPerSecond(),
		ActivePeers:      m.GetActivePeers(),
		UptimeSeconds:    m.GetUptimeSeconds(),
		SealingPublicKey: req.GetSealingPublicKey(),
		RoundTrip:        roundTrip,
		Host:             hostMetrics(m.GetHost()),
		System:           hostInfo(req.GetHostInfo()),
	})
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	return &agentv1.HeartbeatResponse{
		ServerTime:            timestamppb.New(r.ServerTime),
		HeartbeatInterval:     durationpb.New(nodes.HeartbeatInterval),
		AdminState:            adminState[r.AdminState],
		Health:                healthState[r.Health],
		CertificateRenewAfter: timestamppb.New(r.RenewAfter),
	}, nil
}

func engineReport(e *agentv1.EngineInfo) nodes.EngineReport {
	return nodes.EngineReport{ID: e.GetEngineId(), Kind: e.GetKind(), ServerPublicKey: e.GetServerPublicKey(), ListenPort: e.GetListenPort(),
		IPv4Subnet: e.GetIpv4Subnet(), IPv6Subnet: e.GetIpv6Subnet(), Params: e.GetParams()}
}

// hostMetrics converts a heartbeat's host metrics (nil when unset); nodes
// validates them.
func hostMetrics(h *agentv1.HostMetrics) *nodes.HostMetricsInput {
	if h == nil {
		return nil
	}
	return &nodes.HostMetricsInput{Load1: h.GetLoad_1M(), Load5: h.GetLoad_5M(), Load15: h.GetLoad_15M(),
		SwapUsedBytes: h.GetSwapUsedBytes(), SwapTotalBytes: h.GetSwapTotalBytes(),
		DiskUsedBytes: h.GetDiskUsedBytes(), DiskTotalBytes: h.GetDiskTotalBytes()}
}

// hostInfo converts a heartbeat's host facts (nil when unset); nodes
// validates them. A core count beyond the bound is passed on as such, so
// that nodes refuses it.
func hostInfo(h *agentv1.HostInfo) *nodes.HostInfo {
	if h == nil {
		return nil
	}
	cores := nodes.MaxCPUCores + 1
	if c := h.GetCpuCores(); c <= nodes.MaxCPUCores {
		cores = int(c)
	}
	return &nodes.HostInfo{OSName: h.GetOsName(), KernelRelease: h.GetKernelRelease(), Architecture: h.GetArchitecture(),
		CPUModel: h.GetCpuModel(), CPUCores: cores, PanelVersion: h.GetPanelVersion(), XrayVersion: h.GetXrayVersion(),
		EngineBackend: h.GetEngineBackend(), AWGVersion: h.GetAwgVersion()}
}
