package nodegw

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// testPKI is a root, an issuing CA and the gateway's server certificate
// written to files.
type testPKI struct {
	root, issuing      *pki.CA
	dir                string
	certFile, keyFile  string
	rootPEM, issuerPEM []byte
	issuerKeyPEM       []byte
}

func newPKI(t *testing.T) *testPKI {
	t.Helper()
	now := time.Now()
	root, err := pki.NewRootCA("test root", now, 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	issuing, err := root.NewIntermediateCA("test issuing", now, 180*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p := &testPKI{root: root, issuing: issuing, dir: t.TempDir(),
		rootPEM: pki.EncodeCertificatesPEM(root.Cert.Raw), issuerPEM: pki.EncodeCertificatesPEM(issuing.Chain...)}
	p.issuerKeyPEM, _ = pki.EncodePrivateKeyPEM(issuing.Key)
	p.certFile, p.keyFile = filepath.Join(p.dir, "server.crt"), filepath.Join(p.dir, "server.key")
	p.writeServer(t, "nodegw")
	return p
}

func (p *testPKI) writeServer(t *testing.T, cn string) {
	t.Helper()
	srv, key, err := p.issuing.IssueServerCertificate(cn, []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, time.Now(), 90*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, _ := pki.EncodePrivateKeyPEM(key)
	if err := os.WriteFile(p.certFile, pki.EncodeCertificatesPEM(append([][]byte{srv.DER()}, srv.Chain...)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
}

type fakeLimiter struct {
	deny, fail atomic.Bool
}

func (f *fakeLimiter) Hit(context.Context, ratelimit.Rule, string) (ratelimit.Decision, error) {
	if f.fail.Load() {
		return ratelimit.Decision{}, ratelimit.ErrUnavailable
	}
	return ratelimit.Decision{Allowed: !f.deny.Load(), RetryAfter: time.Second}, nil
}

type harness struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	pki     *testPKI
	svc     *nodes.Service
	limiter *fakeLimiter
	addr    string
	boss    *authctx.Principal
	reg     *prometheus.Registry
	gw      *Gateway
	stop    context.CancelFunc
	// mod adjusts every gateway of the test before it serves (second too).
	mod func(*Gateway)
}

// startGateway starts a gateway with revision sync enabled
// (NODE_SYNC_ENABLED) and the production limits.
func startGateway(t *testing.T) *harness {
	t.Helper()
	return startGatewayWith(t, nil)
}

// startGatewayWith starts a gateway; mod (if not nil) adjusts it before it
// serves, for example to turn revision sync off or to shorten a limit.
func startGatewayWith(t *testing.T, mod func(*Gateway)) *harness {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	p := newPKI(t)
	reg := prometheus.NewRegistry()
	svc, err := nodes.NewService(pool, nodes.Options{CA: p.issuing, MinAgentVersion: "1.0.0", Registerer: reg})
	if err != nil {
		t.Fatal(err)
	}
	roots, _, err := loadTrust(p.rootPEM)
	if err != nil {
		t.Fatal(err)
	}
	lim := &fakeLimiter{}
	sess, err := sessions.NewService(pool, reg)
	if err != nil {
		t.Fatal(err)
	}
	use, err := usage.NewService(pool, logger.Discard(), reg)
	if err != nil {
		t.Fatal(err)
	}
	g, _, err := New(Options{Addr: "127.0.0.1:0", CertFile: p.certFile, KeyFile: p.keyFile, ClientCAs: roots,
		Nodes: svc, Limiter: lim, Log: logger.Discard(), Registerer: reg, Pool: pool, Sessions: sess, Usage: use, ID: "gw-test",
		SyncEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	g.hub.refreshEvery = 200 * time.Millisecond
	if mod != nil {
		mod(g)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.Serve(ctx, 5*time.Second) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	u, err := users.Create(context.Background(), pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(context.Background(), pool, u.ID, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	perms, _ := admin.Repository{}.UserPermissions(context.Background(), pool, u.ID)
	return &harness{t: t, ctx: context.Background(), pool: pool, pki: p, svc: svc, limiter: lim, addr: g.Addr().String(),
		boss: &authctx.Principal{UserID: u.ID, Permissions: perms}, reg: reg, gw: g, stop: cancel, mod: mod}
}

// client dials the gateway, presenting cert (if not nil) as the client
// certificate.
func (h *harness) client(cert *tls.Certificate, mutate func(*tls.Config)) agentv1.AgentServiceClient {
	h.t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(h.pki.root.Cert)
	cfg := &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS13}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	if mutate != nil {
		mutate(cfg)
	}
	conn, err := grpc.NewClient(h.addr, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = conn.Close() })
	return agentv1.NewAgentServiceClient(conn)
}

func newKey(t *testing.T) crypto.Signer {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func csrDER(t *testing.T, key crypto.Signer) []byte {
	t.Helper()
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "agent"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func tlsCert(c *agentv1.IssuedCertificate, key crypto.Signer) *tls.Certificate {
	return &tls.Certificate{Certificate: append([][]byte{c.GetCertificateDer()}, c.GetChainDer()...), PrivateKey: key}
}

func (h *harness) node(name string) uuid.UUID {
	h.t.Helper()
	n, err := h.svc.Create(h.ctx, h.boss, nodes.Fields{Name: &name, CountryCode: ptr("SG"), City: ptr("Singapore"),
		RegionCode: ptr("sg"), PublicHost: ptr("sg.example.net"), VPNPort: ptr(51820), MaxPeers: ptr(10), BandwidthMbps: ptr(100)})
	if err != nil {
		h.t.Fatal(err)
	}
	return n.ID
}

func (h *harness) token(id uuid.UUID) string {
	h.t.Helper()
	tok, err := h.svc.IssueEnrolmentToken(h.ctx, h.boss, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return tok.Token
}

func ptr[T any](v T) *T { return &v }

func wantCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func beat() *agentv1.HeartbeatRequest {
	return &agentv1.HeartbeatRequest{AgentVersion: "1.0.0", EngineStatus: agentv1.EngineStatus_ENGINE_STATUS_OK,
		Metrics: &agentv1.NodeMetrics{CpuPercent: 5, MemoryUsedBytes: 1, MemoryTotalBytes: 2, ActivePeers: 0}}
}

func TestEnrolHeartbeatRenewRevoke(t *testing.T) {
	h := startGateway(t)
	ctx := context.Background()
	anon := h.client(nil, nil)
	nodeID := h.node("sg-1")

	// Without a client certificate only RegisterNode is reachable.
	_, err := anon.Heartbeat(ctx, beat())
	wantCode(t, err, codes.Unauthenticated)
	_, err = anon.RenewCertificate(ctx, &agentv1.RenewCertificateRequest{CsrDer: csrDER(t, newKey(t))})
	wantCode(t, err, codes.Unauthenticated)

	key := newKey(t)
	_, err = anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: "rvn_enrol_" + strings.Repeat("x", 43), CsrDer: csrDER(t, key), AgentVersion: "1.0.0"})
	wantCode(t, err, codes.Unauthenticated)
	tok := h.token(nodeID)
	_, err = anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: tok, CsrDer: []byte("junk"), AgentVersion: "1.0.0"})
	wantCode(t, err, codes.InvalidArgument)
	_, err = anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: tok, CsrDer: csrDER(t, key), AgentVersion: "0.9.0"})
	wantCode(t, err, codes.FailedPrecondition)
	reg, err := anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: tok, CsrDer: csrDER(t, key), AgentVersion: "1.0.0",
		Capabilities: []string{"engine.3xui"}})
	if err != nil {
		t.Fatal(err)
	}
	if reg.GetNodeId() != nodeID.String() || reg.GetHeartbeatInterval().AsDuration() != nodes.HeartbeatInterval ||
		len(reg.GetCertificate().GetChainDer()) != 1 || !reg.GetCertificate().GetRenewAfter().AsTime().Before(reg.GetCertificate().GetNotAfter().AsTime()) {
		t.Fatalf("register response: %v", reg)
	}
	_, err = anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: tok, CsrDer: csrDER(t, newKey(t)), AgentVersion: "1.0.0"})
	wantCode(t, err, codes.Unauthenticated) // single use

	// Mutual TLS with the issued certificate.
	agent := h.client(tlsCert(reg.GetCertificate(), key), nil)
	resp, err := agent.Heartbeat(ctx, beat())
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetHealth() != agentv1.HealthState_HEALTH_STATE_HEALTHY || resp.GetAdminState() != agentv1.AdminState_ADMIN_STATE_DISABLED ||
		resp.GetHeartbeatInterval().AsDuration() != nodes.HeartbeatInterval ||
		!resp.GetCertificateRenewAfter().AsTime().Equal(reg.GetCertificate().GetRenewAfter().AsTime()) ||
		time.Since(resp.GetServerTime().AsTime()) > time.Minute {
		t.Fatalf("heartbeat: %v", resp)
	}
	_, err = agent.Heartbeat(ctx, &agentv1.HeartbeatRequest{AgentVersion: "1.0.0", EngineStatus: agentv1.EngineStatus_ENGINE_STATUS_OK})
	wantCode(t, err, codes.InvalidArgument) // no metrics
	bad := beat()
	bad.EngineStatus = agentv1.EngineStatus_ENGINE_STATUS_UNSPECIFIED
	_, err = agent.Heartbeat(ctx, bad)
	wantCode(t, err, codes.InvalidArgument)
	// Engine info is validated and stored.
	withEngine := beat()
	withEngine.Engine = &agentv1.EngineInfo{Kind: "amneziawg", ServerPublicKey: make([]byte, 32), ListenPort: 51820, Ipv4Subnet: "10.8.1.0/24",
		Params: map[string]string{"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "71"}}
	_, err = agent.Heartbeat(ctx, withEngine)
	wantCode(t, err, codes.InvalidArgument) // S1+56 == S2
	withEngine.Engine.Params["S2"] = "35"
	if _, err := agent.Heartbeat(ctx, withEngine); err != nil {
		t.Fatal(err)
	}
	if e, err := nodes.GetEngine(ctx, h.pool, nodeID, nodes.DefaultEngineID); err != nil || e == nil || e.ListenPort != 51820 ||
		e.IPv4Subnet.String() != "10.8.1.0/24" || len(e.Params) != 5 {
		t.Fatalf("stored engine: %+v %v", e, err)
	}
	// The sealing key travels with the heartbeat (ADR-0035).
	sealed := beat()
	sealed.Capabilities = append(sealed.Capabilities, nodes.CapabilityEngineSettings)
	_, err = agent.Heartbeat(ctx, sealed)
	wantCode(t, err, codes.InvalidArgument) // capability without a key
	sealed.SealingPublicKey = make([]byte, 32)
	sealed.SealingPublicKey[31] = 5
	if _, err := agent.Heartbeat(ctx, sealed); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := h.pool.QueryRow(ctx, `SELECT sealing_public_key FROM vpn_node_status WHERE node_id = $1`, nodeID).Scan(&stored); err != nil ||
		len(stored) != 32 || stored[31] != 5 {
		t.Fatalf("stored sealing key: %x %v", stored, err)
	}
	// The previous call's round trip is the node's latency.
	timed := beat()
	timed.PreviousRoundTrip = &durationpb.Duration{Seconds: -1, Nanos: 5} // signs differ: invalid
	_, err = agent.Heartbeat(ctx, timed)
	wantCode(t, err, codes.InvalidArgument)
	timed.PreviousRoundTrip = durationpb.New(2 * time.Minute)
	_, err = agent.Heartbeat(ctx, timed)
	wantCode(t, err, codes.InvalidArgument) // over 60 s
	timed.PreviousRoundTrip = durationpb.New(42 * time.Millisecond)
	if _, err := agent.Heartbeat(ctx, timed); err != nil {
		t.Fatal(err)
	}
	var rtt int
	if err := h.pool.QueryRow(ctx, `SELECT round_trip_ms FROM vpn_node_heartbeats WHERE node_id = $1 ORDER BY id DESC LIMIT 1`, nodeID).Scan(&rtt); err != nil ||
		rtt != 42 {
		t.Fatalf("stored round trip: %d %v", rtt, err)
	}
	// The host's load, swap, disk and facts (Agent 0.1.3 and later).
	detailed := beat()
	detailed.Metrics.Host = &agentv1.HostMetrics{Load_1M: 0.5, Load_5M: 0.25, Load_15M: 0.125, SwapTotalBytes: 2048,
		SwapUsedBytes: 1024, DiskUsedBytes: 300, DiskTotalBytes: 1000}
	detailed.HostInfo = &agentv1.HostInfo{OsName: "Debian GNU/Linux 13 (trixie)", KernelRelease: "6.12.0", Architecture: "aarch64",
		CpuCores: 1 << 20, EngineBackend: "awg", AwgVersion: "3.1.20261116"}
	_, err = agent.Heartbeat(ctx, detailed)
	wantCode(t, err, codes.InvalidArgument) // more cores than the bound
	detailed.HostInfo.CpuCores = 2
	detailed.HostInfo.AwgVersion = "3.1\n20261116"
	_, err = agent.Heartbeat(ctx, detailed)
	wantCode(t, err, codes.InvalidArgument) // a control character in the AmneziaWG version
	detailed.HostInfo.AwgVersion = "3.1.20261116"
	if _, err := agent.Heartbeat(ctx, detailed); err != nil {
		t.Fatal(err)
	}
	var load15 float32
	var disk int64
	var osName, arch, backend, awgVersion string
	var cores int
	if err := h.pool.QueryRow(ctx, `
		SELECT h.load_15m, h.disk_used_bytes, s.os_name, s.architecture, s.cpu_cores, s.engine_backend, s.awg_version
		FROM vpn_node_heartbeats h JOIN vpn_node_status s ON s.node_id = h.node_id
		WHERE h.node_id = $1 ORDER BY h.id DESC LIMIT 1`, nodeID).Scan(&load15, &disk, &osName, &arch, &cores, &backend, &awgVersion); err != nil ||
		load15 != 0.125 || disk != 300 || osName != "Debian GNU/Linux 13 (trixie)" || arch != "aarch64" || cores != 2 ||
		backend != "awg" || awgVersion != "3.1.20261116" {
		t.Fatalf("stored host details: %v %d %q %q %d %q %q %v", load15, disk, osName, arch, cores, backend, awgVersion, err)
	}
	down := beat()
	down.EngineStatus = agentv1.EngineStatus_ENGINE_STATUS_DOWN
	if r, err := agent.Heartbeat(ctx, down); err != nil || r.GetHealth() != agentv1.HealthState_HEALTH_STATE_UNHEALTHY {
		t.Fatalf("down: %v %v", r, err)
	}
	_, err = agent.RenewCertificate(ctx, &agentv1.RenewCertificateRequest{CsrDer: csrDER(t, newKey(t))})
	wantCode(t, err, codes.FailedPrecondition) // too early

	// Revocation applies to the open connection's next call.
	certs, err := h.svc.AdminCertificates(ctx, h.boss, nodeID)
	if err != nil || len(certs) != 1 {
		t.Fatalf("certificates: %v %v", certs, err)
	}
	if _, err := h.svc.RevokeCertificate(ctx, h.boss, nodeID, certs[0].ID); err != nil {
		t.Fatal(err)
	}
	_, err = agent.Heartbeat(ctx, beat())
	wantCode(t, err, codes.Unauthenticated)

	if v := counterValue(t, h.reg, "routevpn_nodegw_requests_total", map[string]string{"method": "Heartbeat", "code": "OK"}); v != 6 {
		t.Fatalf("heartbeat OK count: %v", v)
	}
}

func counterValue(t *testing.T, reg *prometheus.Registry, name string, want map[string]string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			ok := true
			for _, l := range m.GetLabel() {
				if v, has := want[l.GetName()]; has && v != l.GetValue() {
					ok = false
				}
			}
			if ok {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestTLSPolicy(t *testing.T) {
	h := startGateway(t)
	ctx := context.Background()
	nodeID := h.node("sg-1")
	key := newKey(t)
	reg, err := h.client(nil, nil).RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: h.token(nodeID), CsrDer: csrDER(t, key), AgentVersion: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}

	// TLS 1.2 is refused.
	_, err = h.client(nil, func(c *tls.Config) { c.MinVersion, c.MaxVersion = tls.VersionTLS12, tls.VersionTLS12 }).
		RegisterNode(ctx, &agentv1.RegisterNodeRequest{})
	wantCode(t, err, codes.Unavailable)

	// A client certificate from another CA fails the handshake.
	otherRoot, _ := pki.NewRootCA("other", time.Now(), 24*time.Hour)
	otherIssuer, _ := otherRoot.NewIntermediateCA("other issuing", time.Now(), 24*time.Hour)
	csr, _ := pki.ParseCSR(csrDER(t, key))
	foreign, err := otherIssuer.IssueNodeCertificate(csr, nodeID, time.Now(), 12*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	foreignCert := &tls.Certificate{Certificate: append([][]byte{foreign.DER()}, foreign.Chain...), PrivateKey: key}
	_, err = h.client(foreignCert, nil).Heartbeat(ctx, beat())
	if status.Code(err) != codes.Unavailable && status.Code(err) != codes.Unauthenticated {
		t.Fatalf("foreign CA: %v", err)
	}

	// A certificate from the right CA that the Core never issued is refused.
	stray, _ := h.pki.issuing.IssueNodeCertificate(csr, nodeID, time.Now(), 12*time.Hour)
	_, err = h.client(&tls.Certificate{Certificate: append([][]byte{stray.DER()}, stray.Chain...), PrivateKey: key}, nil).Heartbeat(ctx, beat())
	wantCode(t, err, codes.Unauthenticated)

	// The gateway's server certificate is not a client certificate.
	srv, srvKey, _ := h.pki.issuing.IssueServerCertificate("x", []string{"x.example"}, nil, time.Now(), time.Hour*24)
	_, err = h.client(&tls.Certificate{Certificate: append([][]byte{srv.DER()}, srv.Chain...), PrivateKey: srvKey}, nil).Heartbeat(ctx, beat())
	if status.Code(err) != codes.Unavailable && status.Code(err) != codes.Unauthenticated {
		t.Fatalf("server certificate as client: %v", err)
	}

	// The issued certificate works.
	if _, err := h.client(tlsCert(reg.GetCertificate(), key), nil).Heartbeat(ctx, beat()); err != nil {
		t.Fatal(err)
	}
}

func TestEnrolmentRateLimit(t *testing.T) {
	h := startGateway(t)
	ctx := context.Background()
	anon := h.client(nil, nil)
	h.limiter.deny.Store(true)
	_, err := anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{})
	wantCode(t, err, codes.ResourceExhausted)
	h.limiter.deny.Store(false)
	h.limiter.fail.Store(true)
	_, err = anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{})
	wantCode(t, err, codes.Unavailable)
}

func TestCertReloader(t *testing.T) {
	p := newPKI(t)
	var loaded []string
	r, err := newCertReloader(p.certFile, p.keyFile, func(c *x509.Certificate) { loaded = append(loaded, c.Subject.CommonName) }, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	r.now = func() time.Time { return clock }
	first, _ := r.get(nil)

	// A new pair is picked up after the check interval.
	p.writeServer(t, "rotated")
	future := time.Now().Add(time.Minute)
	for _, f := range []string{p.certFile, p.keyFile} {
		if err := os.Chtimes(f, future, future); err != nil {
			t.Fatal(err)
		}
	}
	if c, _ := r.get(nil); c != first {
		t.Fatal("reloaded before the check interval")
	}
	clock = clock.Add(reloadCheck)
	second, _ := r.get(nil)
	if second == first || strings.Join(loaded, ",") != "nodegw,rotated" {
		t.Fatalf("not reloaded: %v", loaded)
	}

	// A broken file keeps the previous certificate.
	var reloadErr error
	r.onError = func(err error) { reloadErr = err }
	if err := os.WriteFile(p.keyFile, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := future.Add(time.Minute)
	_ = os.Chtimes(p.keyFile, later, later)
	clock = clock.Add(reloadCheck)
	if c, _ := r.get(nil); c != second || reloadErr == nil {
		t.Fatalf("broken pair replaced the certificate: %v", reloadErr)
	}

	// A client certificate cannot serve.
	key := newKey(t)
	csr, _ := pki.ParseCSR(csrDER(t, key))
	nodeCert, err := p.issuing.IssueNodeCertificate(csr, uuid.New(), time.Now(), 12*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, _ := pki.EncodePrivateKeyPEM(key)
	cf, kf := filepath.Join(p.dir, "node.crt"), filepath.Join(p.dir, "node.key")
	if err := os.WriteFile(cf, pki.EncodeCertificatesPEM(nodeCert.DER()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kf, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newCertReloader(cf, kf, nil, nil); err == nil || !strings.Contains(err.Error(), "server authentication") {
		t.Fatalf("client certificate accepted as server certificate: %v", err)
	}
	if _, err := newCertReloader(filepath.Join(p.dir, "missing"), p.keyFile, nil, nil); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestIssuerMustChainToTrustBundle(t *testing.T) {
	p := newPKI(t)
	roots, _, _ := loadTrust(p.rootPEM)
	if err := checkIssuerChains(p.issuing, roots, time.Now()); err != nil {
		t.Fatal(err)
	}
	other := newPKI(t)
	if err := checkIssuerChains(other.issuing, roots, time.Now()); err == nil {
		t.Fatal("foreign issuer accepted")
	}
	if _, _, err := loadTrust([]byte("nope")); err == nil {
		t.Fatal("garbage bundle accepted")
	}
}

func TestRunStartsAndStopsCleanly(t *testing.T) {
	_, dsn := dbtest.NewMigratedPool(t)
	vk := os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")
	if vk == "" {
		t.Skip("integration test skipped: ROUTEVPN_TEST_VALKEY_ADDR is not set")
	}
	p := newPKI(t)
	files := map[string]string{
		"/pki/server.crt": mustRead(t, p.certFile), "/pki/server.key": mustRead(t, p.keyFile),
		"/pki/root.crt": string(p.rootPEM), "/pki/issuing.crt": string(p.issuerPEM), "/pki/issuing.key": string(p.issuerKeyPEM),
	}
	env := map[string]string{
		"DATABASE_URL": dsn, "VALKEY_ADDRS": vk, "VALKEY_PASSWORD": os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD"),
		"OPS_ADDR": "127.0.0.1:0", "NODEGW_GRPC_ADDR": "127.0.0.1:0", "STARTUP_DEPENDENCY_TIMEOUT": "5s",
		"NODEGW_TLS_CERT_FILE": p.certFile, "NODEGW_TLS_KEY_FILE": p.keyFile,
		"NODEGW_CLIENT_CA_FILE": "/pki/root.crt", "NODEGW_ISSUING_CA_CERT_FILE": "/pki/issuing.crt",
		"NODEGW_ISSUING_CA_KEY_FILE": "/pki/issuing.key",
	}
	// The gateway reads the TLS pair from disk at runtime; the config source
	// must also find them for validation.
	files[p.certFile], files[p.keyFile] = files["/pki/server.crt"], files["/pki/server.key"]
	cfg, err := config.Load(config.FromMap(env, files), config.ComponentNodeGateway)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, logger.Discard()) }()
	time.Sleep(500 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("gateway exited early: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("gateway did not stop")
	}

	// A wrong issuing CA key is refused at startup.
	files["/pki/issuing.key"] = string(mustKeyPEM(t))
	cfg, err = config.Load(config.FromMap(env, files), config.ComponentNodeGateway)
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), cfg, logger.Discard()); err == nil || !errors.Is(err, pki.ErrInvalidIssuer) {
		t.Fatalf("mismatched issuing key: %v", err)
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustKeyPEM(t *testing.T) []byte {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := pki.EncodePrivateKeyPEM(k)
	return p
}
