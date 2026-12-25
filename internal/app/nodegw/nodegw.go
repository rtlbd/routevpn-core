// Package nodegw is the composition root of the RouteVPN node gateway: the
// gRPC endpoint that RouteVPN Agents dial out to (agent protocol v1,
// api/proto/routevpn/agent/v1). It is a separate process from the REST API
// so that the issuing CA key is held only here and the Agent listener is
// isolated from public client traffic (ADR-0017).
package nodegw

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pires/go-proxyproto"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/ipcountry"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/cache"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/health"
	"github.com/rtlbd/routevpn-core/internal/platform/ops"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/sysinfo"
	"github.com/rtlbd/routevpn-core/internal/telemetry"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/migrations"
)

// ServiceName identifies this process in logs, metrics and PostgreSQL.
const ServiceName = "routevpn-nodegw"

// maxMessageBytes bounds gRPC messages in both directions.
const maxMessageBytes = 4 << 20

// Gateway is a configured, listening gRPC server.
type Gateway struct {
	srv *grpc.Server
	ln  net.Listener
	log *slog.Logger
	hub *hub
}

// Options are the gateway's dependencies.
type Options struct {
	Addr       string
	CertFile   string
	KeyFile    string
	ClientCAs  *x509.CertPool
	Nodes      NodeService
	Limiter    ratelimit.Hitter
	Log        *slog.Logger
	Registerer prometheus.Registerer
	// Pool, Sessions, Usage and ID serve the Connect stream: the command
	// mailbox, handshake telemetry, usage counters, and this gateway's
	// identity in vpn_node_status.
	Pool     *pgxpool.Pool
	Sessions HandshakeRecorder
	Usage    UsageRecorder
	ID       string
	// ProxyProtocolFrom are the load balancers that send a PROXY protocol
	// header (v1 or v2) carrying the Agent's address; empty disables it.
	ProxyProtocolFrom []netip.Prefix
	// SyncEnabled turns revision sync on (NODE_SYNC_ENABLED, ADR-0048).
	// Off, no node joins it and a node that has a sync row is moved back
	// to the mailbox path on its next stream.
	SyncEnabled bool
	// AuditLocation is AUDIT_RECORD_LOCATION: the audit hash version of
	// the records the gateway writes (audit.WithLocation).
	AuditLocation bool
}

// proxyHeaderTimeout bounds how long a trusted load balancer may take to
// send the PROXY header.
const proxyHeaderTimeout = 5 * time.Second

// proxyListener wraps ln for a gateway behind layer-4 load balancers
// (TLS is end to end, so the balancer cannot add X-Forwarded-For). A
// connection from a trusted balancer must start with a PROXY header, whose
// source address then becomes the peer address (enrolment rate limits and
// logs see the Agent, not the balancer). A connection from anywhere else
// must not send one: it is refused, so the header cannot be spoofed.
// Direct connections without a header keep working.
func proxyListener(ln net.Listener, trusted []netip.Prefix) (net.Listener, error) {
	if len(trusted) == 0 {
		return ln, nil
	}
	ranges := make([]string, len(trusted))
	for i, p := range trusted {
		ranges[i] = p.String()
	}
	policy, err := proxyproto.PolicyFromRanges(ranges, proxyproto.REQUIRE, proxyproto.REJECT)
	if err != nil {
		return nil, fmt.Errorf("node gateway: PROXY protocol sources: %w", err)
	}
	return &proxyproto.Listener{Listener: ln, ConnPolicy: policy, ReadHeaderTimeout: proxyHeaderTimeout}, nil
}

// NewID returns a gateway identity: the host name and a random suffix.
func NewID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "nodegw"
	}
	if len(host) > 150 {
		host = host[:150]
	}
	return host + "-" + uuid.NewString()[:8]
}

// New binds the listener and builds the gRPC server.
func New(o Options) (*Gateway, *metrics, error) {
	m, err := newMetrics(o.Registerer)
	if err != nil {
		return nil, nil, err
	}
	reloader, err := newCertReloader(o.CertFile, o.KeyFile, func(c *x509.Certificate) {
		m.expiry.WithLabelValues("server").Set(float64(c.NotAfter.Unix()))
		o.Log.Info("gateway TLS certificate loaded", slog.String("subject", c.Subject.CommonName),
			slog.Time("not_after", c.NotAfter))
	}, func(err error) {
		o.Log.Error("gateway TLS certificate reload failed; keeping the previous one", slog.String("error", err.Error()))
	})
	if err != nil {
		return nil, nil, err
	}
	if o.ID == "" {
		o.ID = NewID()
	}
	h := newHub(o.ID, o.Pool, o.Nodes, o.Sessions, o.Usage, o.Log, m)
	h.syncEnabled = o.SyncEnabled
	s := &server{nodes: o.Nodes, limiter: o.Limiter, log: o.Log, metrics: m, hub: h, auditLocation: o.AuditLocation}
	srv := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(serverTLS(reloader, o.ClientCAs))),
		grpc.MaxRecvMsgSize(maxMessageBytes),
		grpc.MaxSendMsgSize(maxMessageBytes),
		grpc.MaxConcurrentStreams(64),
		grpc.ConnectionTimeout(10*time.Second),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time: 30 * time.Second, Timeout: 10 * time.Second,
			// Periodic reconnects spread agents across gateway replicas.
			MaxConnectionAge: time.Hour, MaxConnectionAgeGrace: 30 * time.Second,
		}),
		grpc.ChainUnaryInterceptor(s.unaryInterceptor),
		grpc.ChainStreamInterceptor(s.streamInterceptor),
	)
	agentv1.RegisterAgentServiceServer(srv, s)
	raw, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", o.Addr)
	if err != nil {
		return nil, nil, fmt.Errorf("node gateway: listen on %s: %w", o.Addr, err)
	}
	ln, err := proxyListener(raw, o.ProxyProtocolFrom)
	if err != nil {
		_ = raw.Close()
		return nil, nil, err
	}
	return &Gateway{srv: srv, ln: ln, log: o.Log, hub: h}, m, nil
}

// Addr returns the bound address.
func (g *Gateway) Addr() net.Addr { return g.ln.Addr() }

// Serve blocks until ctx is cancelled (then stops gracefully, waiting up to
// shutdown for in-flight calls) or the server fails.
func (g *Gateway) Serve(ctx context.Context, shutdown time.Duration) error {
	errCh := make(chan error, 1)
	go func() {
		g.log.Info("grpc server listening", slog.String("addr", g.ln.Addr().String()), slog.String("gateway_id", g.hub.id))
		errCh <- g.srv.Serve(g.ln)
	}()
	hubCtx, stopHub := context.WithCancel(context.WithoutCancel(ctx))
	hubDone := make(chan struct{})
	go func() { defer close(hubDone); g.hub.run(hubCtx) }()
	defer func() { stopHub(); <-hubDone }()
	select {
	case err := <-errCh:
		return fmt.Errorf("node gateway: %w", err)
	case <-ctx.Done():
	}
	// Agent streams never end on their own: close them so the graceful stop
	// only waits for in-flight unary calls. Agents reconnect elsewhere.
	g.hub.closeAll()
	done := make(chan struct{})
	go func() { g.srv.GracefulStop(); close(done) }()
	select {
	case <-done:
	case <-time.After(shutdown):
		g.log.Warn("graceful stop timed out; closing connections")
		g.srv.Stop()
		<-done
	}
	if err := <-errCh; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("node gateway: %w", err)
	}
	g.log.Info("grpc server stopped")
	return nil
}

// Run starts the node gateway and blocks until ctx is cancelled and
// shutdown completes.
func Run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	ctx = audit.WithLocation(ctx, cfg.Audit.RecordLocation)
	info := buildinfo.Get()
	reg := telemetry.NewRegistry("nodegw", info)
	gw := cfg.NodeGateway

	ca, err := pki.LoadIssuingCA(gw.IssuingCACert, []byte(gw.IssuingCAKey.Reveal()))
	if err != nil {
		return err
	}
	roots, anchors, err := loadTrust(gw.ClientCA)
	if err != nil {
		return err
	}
	if err := checkIssuerChains(ca, roots, time.Now()); err != nil {
		return err
	}

	pool, err := database.Connect(ctx, cfg, ServiceName, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	telemetry.RegisterPoolCollector(reg, pool)
	schema, err := database.NewSchemaChecker(pool, migrations.FS)
	if err != nil {
		return err
	}
	// Refuse to serve Agents against an outdated schema.
	if err := schema.Check(ctx); err != nil {
		return err
	}
	vk, err := cache.Connect(ctx, cfg, ServiceName, log)
	if err != nil {
		return err
	}
	defer vk.Close()

	svc, err := nodes.NewService(pool, nodes.Options{
		CA: ca, CertificateTTL: gw.CertificateTTL, MinAgentVersion: gw.MinAgentVersion, Log: log, Registerer: reg,
	})
	if err != nil {
		return err
	}
	sess, err := sessions.NewService(pool, reg)
	if err != nil {
		return err
	}
	// The countries of the addresses devices connect from (ADR-0058). Only
	// the gateway stores them, so only it loads the list.
	countries, err := ipcountry.Load()
	if err != nil {
		return fmt.Errorf("node gateway: %w", err)
	}
	sess.WithCountries(countries)
	use, err := usage.NewService(pool, log, reg)
	if err != nil {
		return err
	}
	g, m, err := New(Options{
		Addr: gw.Addr, CertFile: gw.TLSCertFile, KeyFile: gw.TLSKeyFile, ClientCAs: roots,
		Nodes: svc, Limiter: ratelimit.New(vk, reg), Log: log, Registerer: reg,
		Pool: pool, Sessions: sess, Usage: use, ProxyProtocolFrom: gw.ProxyProtocolFrom, SyncEnabled: gw.SyncEnabled,
		AuditLocation: cfg.Audit.RecordLocation,
	})
	if err != nil {
		return err
	}
	m.expiry.WithLabelValues("issuing_ca").Set(float64(ca.Cert.NotAfter.Unix()))
	// The earliest-expiring trust anchor is what matters for the alert.
	earliest := anchors[0].NotAfter
	for _, a := range anchors[1:] {
		if a.NotAfter.Before(earliest) {
			earliest = a.NotAfter
		}
	}
	m.expiry.WithLabelValues("trust_anchor").Set(float64(earliest.Unix()))

	ready := health.NewReadiness(cfg.Readiness.CheckTimeout, log, reg)
	ready.Add("database", func(ctx context.Context) error { return database.Ping(ctx, pool) })
	ready.Add("schema", schema.Check)
	ready.Add("valkey", func(ctx context.Context) error { return cache.Ping(ctx, vk) })
	opsSrv, err := ops.Listen(cfg.Ops.Addr, log, reg, ready)
	if err != nil {
		return err
	}
	log.Info("routevpn node gateway started", slog.String("env", string(cfg.Env)), slog.String("commit", info.Commit),
		slog.String("issuing_ca", ca.Cert.Subject.CommonName), slog.Time("issuing_ca_not_after", ca.Cert.NotAfter),
		slog.Duration("node_certificate_ttl", gw.CertificateTTL))

	gwCtx, stopGW := context.WithCancel(context.WithoutCancel(ctx))
	defer stopGW()
	opsCtx, stopOps := context.WithCancel(context.WithoutCancel(ctx))
	defer stopOps()
	gwErr := make(chan error, 1)
	opsErr := make(chan error, 1)
	// The System page's process row (ADR-0044); stops with the gateway,
	// before the pool closes.
	beatDone := make(chan struct{})
	go func() { defer close(beatDone); sysinfo.Heartbeat(gwCtx, pool, sysinfo.ComponentNodeGW, info, log) }()
	defer func() { stopGW(); <-beatDone }()
	go func() { gwErr <- g.Serve(gwCtx, gw.ShutdownTimeout) }()
	go func() { opsErr <- opsSrv.Serve(opsCtx) }()

	var runErr error
	gwDone, opsDone := false, false
	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
	case runErr = <-gwErr:
		gwDone = true
	case runErr = <-opsErr:
		opsDone = true
	}
	ready.SetDraining()
	if gw.DrainDelay > 0 && runErr == nil {
		time.Sleep(gw.DrainDelay)
	}
	stopGW()
	if !gwDone {
		runErr = errors.Join(runErr, <-gwErr)
	}
	stopOps()
	if !opsDone {
		runErr = errors.Join(runErr, <-opsErr)
	}
	if runErr == nil {
		log.Info("routevpn node gateway stopped cleanly")
	}
	return runErr
}
