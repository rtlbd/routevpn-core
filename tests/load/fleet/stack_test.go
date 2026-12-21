//go:build load

package fleet_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/app/nodegw"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// settings are the test's scale and options (environment variables).
type settings struct {
	devices, nodes  int
	repeat          int
	revokeSamples   int
	revokeBurst     int
	renewJobs       int
	concurrency     int
	sweepRenewal    bool
	watchPath       string
	minFree         uint64
	out             string
	poolConnections int32
}

func envInt(t *testing.T, name string, def, lo, hi int) int {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		t.Fatalf("%s must be an integer in %d..%d, got %q", name, lo, hi, v)
	}
	return n
}

func loadSettings(t *testing.T) settings {
	t.Helper()
	s := settings{
		// The fleet pool has 65,532 usable IPv4 addresses (ipam.PoolSize).
		devices:       envInt(t, "FLEET_LOAD_DEVICES", 2000, 10, 65532),
		nodes:         envInt(t, "FLEET_LOAD_NODES", 5, 1, 100),
		repeat:        envInt(t, "FLEET_LOAD_REPEAT", 3, 1, 20),
		revokeSamples: envInt(t, "FLEET_LOAD_REVOKE_SAMPLES", 5, 1, 100),
		revokeBurst:   envInt(t, "FLEET_LOAD_REVOKE_BURST", 100, 0, 10000),
		// Accounts renewed through device jobs (0: every remaining one).
		renewJobs:    envInt(t, "FLEET_LOAD_RENEW_JOBS", 0, 0, 65532),
		concurrency:  envInt(t, "FLEET_LOAD_WORKER_CONCURRENCY", 8, 1, 512),
		sweepRenewal: os.Getenv("FLEET_LOAD_SWEEP_RENEWAL") != "0",
		watchPath:    os.Getenv("FLEET_LOAD_WATCH_PATH"),
		minFree:      uint64(envInt(t, "FLEET_LOAD_MIN_FREE_GB", 4, 0, 10000)) << 30,
		out:          os.Getenv("FLEET_LOAD_OUT"),
		// DATABASE_MAX_CONNS' default, for the gateway's and the worker's
		// pools each (separate processes in production).
		poolConnections: int32(envInt(t, "FLEET_LOAD_POOL_CONNS", 20, 4, 1000)),
	}
	if s.revokeSamples+s.revokeBurst >= s.devices {
		t.Fatalf("FLEET_LOAD_REVOKE_SAMPLES + FLEET_LOAD_REVOKE_BURST (%d) must be below FLEET_LOAD_DEVICES (%d)",
			s.revokeSamples+s.revokeBurst, s.devices)
	}
	if s.watchPath != "" {
		if _, err := freeBytes(s.watchPath); err != nil {
			t.Fatalf("FLEET_LOAD_WATCH_PATH: %v", err)
		}
	}
	return s
}

// stack is the Core under test: one database; a node gateway with revision
// sync on and its own pool; a worker side (provisioner, its periodic tasks
// and a job queue runner) with its own pool; and one in-process sync Agent
// per fleet node.
type stack struct {
	t   *testing.T
	cfg settings
	ctx context.Context
	// abort cancels ctx (the disk watchdog); why says why.
	abort context.CancelFunc
	why   atomic.Value
	// overran lists the periodic task runs cancelled at their limit.
	overran []string

	db             *pgxpool.Pool // the test's own queries
	appURL         string
	gwPool, wkPool *pgxpool.Pool
	tracer         *stmtTracer
	gwReg, wkReg   *prometheus.Registry
	warnings       atomic.Int64

	root     *pki.CA
	nodesSvc *nodes.Service
	boss     *authctx.Principal
	addr     string

	prov  *provisioning.Provisioner
	fleet provisioning.FleetSettings
	tasks map[string]periodic.Task

	nodeIDs []uuid.UUID
	agents  []*syncAgent

	rep *report
}

// countingHandler counts the records it passes on (warnings and errors of
// the gateway and the worker).
type countingHandler struct {
	slog.Handler
	n *atomic.Int64
}

func (h countingHandler) Handle(ctx context.Context, r slog.Record) error {
	h.n.Add(1)
	return h.Handler.Handle(ctx, r)
}

func (h countingHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return countingHandler{Handler: h.Handler.WithAttrs(a), n: h.n}
}

func (h countingHandler) WithGroup(g string) slog.Handler {
	return countingHandler{Handler: h.Handler.WithGroup(g), n: h.n}
}

// allowAll is the gateway's rate limiter: the enrolment limit is not under
// test.
type allowAll struct{}

func (allowAll) Hit(context.Context, ratelimit.Rule, string) (ratelimit.Decision, error) {
	return ratelimit.Decision{Allowed: true}, nil
}

func newPool(t *testing.T, url string, conns int32, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("pool config: %v", err)
	}
	cfg.MaxConns = conns
	if tracer != nil {
		cfg.ConnConfig.Tracer = tracer
	}
	p, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func newStack(t *testing.T, cfg settings, rep *report) *stack {
	t.Helper()
	db, appURL := dbtest.NewMigratedPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := &stack{t: t, cfg: cfg, ctx: ctx, abort: cancel, db: db, appURL: appURL, tracer: newStmtTracer(), gwReg: prometheus.NewRegistry(),
		wkReg: prometheus.NewRegistry(), fleet: provisioning.FleetSettings{Mode: provisioning.FleetModeAll}, rep: rep}
	t.Cleanup(cancel)
	s.gwPool = newPool(t, appURL, cfg.poolConnections, nil)
	s.wkPool = newPool(t, appURL, cfg.poolConnections, s.tracer)
	s.watchDisk()
	log := slog.New(countingHandler{Handler: slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}), n: &s.warnings})
	s.startGateway(log)
	s.startWorker(log)

	u, err := users.Create(ctx, db, "load-admin-"+uuid.NewString()[:8]+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, db, u.ID, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	perms, err := admin.Repository{}.UserPermissions(ctx, db, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.boss = &authctx.Principal{UserID: u.ID, Permissions: perms}
	return s
}

// watchDisk aborts the run when the watched file system has less than
// FLEET_LOAD_MIN_FREE_GB free (FLEET_LOAD_WATCH_PATH; off when unset).
func (s *stack) watchDisk() {
	if s.cfg.watchPath == "" {
		return
	}
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-t.C:
			}
			free, err := freeBytes(s.cfg.watchPath)
			if err == nil && free < s.cfg.minFree {
				s.why.Store(fmt.Sprintf("free space on %s fell to %.1f GiB (limit %d GiB)", s.cfg.watchPath,
					float64(free)/(1<<30), s.cfg.minFree>>30))
				s.abort()
				return
			}
		}
	}()
}

// alive fails the test if the run was aborted.
func (s *stack) alive() {
	s.t.Helper()
	if s.ctx.Err() != nil {
		why, _ := s.why.Load().(string)
		if why == "" {
			why = s.ctx.Err().Error()
		}
		s.t.Fatalf("run aborted: %s", why)
	}
	for i, a := range s.agents {
		if err := a.failure(); err != nil {
			s.t.Fatalf("the Agent of node %d lost its stream: %v", i, err)
		}
	}
}

func (s *stack) must(err error, what string) {
	s.t.Helper()
	if err != nil {
		s.alive()
		s.t.Fatalf("%s: %v", what, err)
	}
}

// waitFor polls cond every interval until it holds and returns how long
// that took; it fails the test after timeout.
func (s *stack) waitFor(what string, timeout, interval time.Duration, cond func() (bool, error)) time.Duration {
	s.t.Helper()
	start := time.Now()
	for {
		s.alive()
		ok, err := cond()
		s.must(err, what)
		if ok {
			return time.Since(start)
		}
		if time.Since(start) > timeout {
			s.t.Fatalf("not reached within %v: %s", timeout, what)
		}
		select {
		case <-s.ctx.Done():
		case <-time.After(interval):
		}
	}
}

func (s *stack) startGateway(log *slog.Logger) {
	t := s.t
	now := time.Now()
	root, err := pki.NewRootCA("load root", now, 24*time.Hour)
	s.must(err, "root CA")
	issuing, err := root.NewIntermediateCA("load issuing", now, 24*time.Hour)
	s.must(err, "issuing CA")
	srv, key, err := issuing.IssueServerCertificate("nodegw", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, now, 24*time.Hour)
	s.must(err, "server certificate")
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	keyPEM, err := pki.EncodePrivateKeyPEM(key)
	s.must(err, "server key")
	s.must(os.WriteFile(certFile, pki.EncodeCertificatesPEM(append([][]byte{srv.DER()}, srv.Chain...)...), 0o600), "write certificate")
	s.must(os.WriteFile(keyFile, keyPEM, 0o600), "write key")
	s.root = root
	roots := x509.NewCertPool()
	roots.AddCert(root.Cert)

	s.nodesSvc, err = nodes.NewService(s.gwPool, nodes.Options{CA: issuing, MinAgentVersion: "1.0.0", Registerer: s.gwReg, Log: log})
	s.must(err, "nodes service")
	sess, err := sessions.NewService(s.gwPool, s.gwReg)
	s.must(err, "sessions service")
	use, err := usage.NewService(s.gwPool, log, s.gwReg)
	s.must(err, "usage service")
	gw, _, err := nodegw.New(nodegw.Options{Addr: "127.0.0.1:0", CertFile: certFile, KeyFile: keyFile, ClientCAs: roots,
		Nodes: s.nodesSvc, Limiter: allowAll{}, Log: log, Registerer: s.gwReg, Pool: s.gwPool, Sessions: sess, Usage: use,
		ID: "gw-load", SyncEnabled: true})
	s.must(err, "node gateway")
	s.addr = gw.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- gw.Serve(ctx, 5*time.Second) }()
	t.Cleanup(func() {
		s.abort() // the Agents first
		cancel()
		if err := <-done; err != nil {
			t.Errorf("gateway: %v", err)
		}
	})
}

// startWorker builds the provisioner (as cmd/worker does, mode all) and runs
// a job queue runner for the provisioning queue with the worker's default
// settings for the whole test. The periodic tasks are run by the test, one
// at a time, with their production timeouts (runTask).
func (s *stack) startWorker(log *slog.Logger) {
	var err error
	s.prov, err = provisioning.NewProvisioner(s.wkPool, provisioning.NewMailbox(s.wkPool), log, s.wkReg)
	s.must(err, "provisioner")
	s.prov.Fleet = s.fleet
	s.tasks = map[string]periodic.Task{}
	for _, task := range s.prov.Tasks() {
		s.tasks[task.Name] = task
	}
	reg := queue.NewRegistry()
	s.must(s.prov.Register(reg), "register handlers")
	runner, err := queue.NewRunner(queue.RunnerConfig{WorkerID: "load-worker", Queues: []string{provisioning.Queue},
		Concurrency: s.cfg.concurrency, PollInterval: time.Second, LeaseGrace: 30 * time.Second, ShutdownTimeout: 30 * time.Second,
		ReaperInterval: 15 * time.Second, JobRetention: 30 * 24 * time.Hour, Backoff: queue.Backoff{Base: 2 * time.Second, Max: 30 * time.Minute, Jitter: 0.2}},
		queue.NewStore(s.wkPool), reg, queue.NewMetrics(s.wkReg), log)
	s.must(err, "queue runner")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	s.t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			s.t.Errorf("queue runner: %v", err)
		}
	})
}

// analyze vacuums the fleet tables and refreshes their planner statistics
// as the database owner (the application role may not VACUUM or ANALYZE),
// as autovacuum does in production, so that the plans measured at full
// scale do not depend on when autovacuum last ran. The vacuum matters to
// the plan bounds: the backfill updates every installation from
// provisioning to active, which leaves a dead index entry per row until
// it is vacuumed, so an index probe would count each installation twice.
func (s *stack) analyze() time.Duration {
	owner, err := url.Parse(dbtest.AdminURL(s.t))
	s.must(err, "parse the admin URL")
	app, err := url.Parse(s.appURL)
	s.must(err, "parse the database URL")
	owner.Path = app.Path
	conn, err := pgx.Connect(s.ctx, owner.String())
	s.must(err, "connect as the owner")
	defer func() { _ = conn.Close(context.Background()) }()
	start := time.Now()
	_, err = conn.Exec(s.ctx, `VACUUM (ANALYZE) vpn_peers, vpn_node_changes, vpn_peer_events, devices, users, subscriptions, device_keys,
		device_addresses, usage_terms, vpn_nodes, vpn_node_status, vpn_node_sync`)
	s.must(err, "VACUUM (ANALYZE)")
	return time.Since(start)
}

// runTask runs one of the provisioner's periodic tasks once, under its
// production time limit, and returns how long it took (runTaskOnce).
func (s *stack) runTask(name string) time.Duration {
	s.t.Helper()
	d, _ := s.runTaskOnce(name)
	return d
}

// runTaskOnce runs one of the provisioner's periodic tasks once, under its
// production time limit (Timeout, else Interval, as the periodic runner
// does). A run cancelled at the limit is what the worker would do: it is
// recorded as a finding, fails the test when the test ends (the phases
// still run, as the worker's next run would continue), and reported as
// overran; any other error fails the test at once.
func (s *stack) runTaskOnce(name string) (d time.Duration, overran bool) {
	s.t.Helper()
	task, ok := s.tasks[name]
	if !ok {
		s.t.Fatalf("no periodic task %q", name)
	}
	limit := task.Interval
	if task.Timeout > 0 {
		limit = task.Timeout
	}
	ctx, cancel := context.WithTimeout(s.ctx, limit)
	defer cancel()
	start := time.Now()
	err := task.Run(ctx)
	d = time.Since(start)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && s.ctx.Err() == nil {
		msg := fmt.Sprintf("%s was cancelled at its %v limit after %s", name, limit, secs(d))
		s.overran = append(s.overran, msg)
		s.rep.add("findings", "periodic task past its production time limit", "%s", msg)
		return d, true
	}
	s.must(err, "periodic task "+name)
	return d, false
}

// metric reads a counter or gauge (labels must match exactly the given
// ones) from reg; 0 if absent.
func metric(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()
	fams, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var sum float64
	for _, f := range fams {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			if !labelsMatch(m, labels) {
				continue
			}
			switch {
			case m.GetCounter() != nil:
				sum += m.GetCounter().GetValue()
			case m.GetGauge() != nil:
				sum += m.GetGauge().GetValue()
			}
		}
	}
	return sum
}

func labelsMatch(m *dto.Metric, want map[string]string) bool {
	for k, v := range want {
		found := false
		for _, l := range m.GetLabel() {
			if l.GetName() == k && l.GetValue() == v {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// client dials the gateway with an optional client certificate, as an
// Agent does (TLS 1.3, the deployment's root).
func (s *stack) client(cert *tls.Certificate) agentv1.AgentServiceClient {
	s.t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(s.root.Cert)
	cfg := &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS13}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	conn, err := grpc.NewClient(s.addr, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	s.must(err, "dial the gateway")
	s.t.Cleanup(func() { _ = conn.Close() })
	return agentv1.NewAgentServiceClient(conn)
}

func ptr[T any](v T) *T { return &v }

// heartbeat is an awg fleet node's heartbeat: peersync.v1 and
// fleet_address.v1, the awg backend, one engine "default" on the IPv4
// fleet range.
func heartbeat(serverKey []byte) *agentv1.HeartbeatRequest {
	return &agentv1.HeartbeatRequest{AgentVersion: "1.0.0", EngineStatus: agentv1.EngineStatus_ENGINE_STATUS_OK,
		Metrics:      &agentv1.NodeMetrics{CpuPercent: 5, MemoryUsedBytes: 1 << 30, MemoryTotalBytes: 4 << 30, UptimeSeconds: 3600},
		Capabilities: []string{"peers.v1", provisioning.CapabilityPeerSync, ipam.CapabilityFleetAddress},
		Engine: &agentv1.EngineInfo{Kind: "amneziawg", ServerPublicKey: serverKey, ListenPort: 51820, Ipv4Subnet: ipam.FleetIPv4.String(),
			Params: map[string]string{"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35"}},
		HostInfo: &agentv1.HostInfo{OsName: "Debian GNU/Linux 13 (trixie)", EngineBackend: provisioning.EngineBackendAWG}}
}

// enrolNodes creates the fleet nodes through the nodes service, enrols
// each over gRPC (RegisterNode with a CSR), sends heartbeats until the node
// is healthy, enables it and opts it into the fleet (SetAdminState and
// SetFleetEnabled, as the admin API does) and connects its sync Agent, which joins
// revision sync and stores the first (empty) snapshot. The only shortcut:
// each sync row's created_at is moved an hour back, because the
// 10-minute sync hold (FleetSyncHold, decision 52) is not under test.
func (s *stack) enrolNodes() {
	t, ctx := s.t, s.ctx
	var wg sync.WaitGroup
	errs := make([]error, s.cfg.nodes)
	s.nodeIDs = make([]uuid.UUID, s.cfg.nodes)
	s.agents = make([]*syncAgent, s.cfg.nodes)
	for i := range s.cfg.nodes {
		name := fmt.Sprintf("fleet-%02d", i)
		n, err := s.nodesSvc.Create(ctx, s.boss, nodes.Fields{Name: &name, CountryCode: ptr("SG"), City: ptr("Singapore"),
			RegionCode: ptr("sg"), PublicHost: ptr(name + ".example.net"), VPNPort: ptr(51820), MaxPeers: ptr(10), BandwidthMbps: ptr(1000)})
		s.must(err, "create node")
		tok, err := s.nodesSvc.IssueEnrolmentToken(ctx, s.boss, n.ID)
		s.must(err, "enrolment token")
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		s.must(err, "node key")
		csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "agent"}}, key)
		s.must(err, "CSR")
		reg, err := s.client(nil).RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: tok.Token, CsrDer: csr,
			AgentVersion: "1.0.0", Capabilities: []string{"peers.v1"}})
		s.must(err, "register node")
		cert := &tls.Certificate{Certificate: append([][]byte{reg.GetCertificate().GetCertificateDer()}, reg.GetCertificate().GetChainDer()...),
			PrivateKey: key}
		c := s.client(cert)
		serverKey := make([]byte, 32)
		_, _ = rand.Read(serverKey)
		s.nodeIDs[i] = n.ID
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.bringUp(i, n.ID, c, serverKey)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		s.must(err, fmt.Sprintf("bring up node %d", i))
	}
	_, err := s.db.Exec(ctx, `UPDATE vpn_node_sync SET created_at = created_at - interval '1 hour' WHERE node_id = ANY($1)`, s.nodeIDs)
	s.must(err, "move the sync hold")
	states, err := provisioning.FleetNodeStates(ctx, s.db, s.nodeIDs...)
	s.must(err, "fleet node states")
	for _, st := range states {
		if r := st.Ineligible(provisioning.FleetOptions{}); r != "" || !st.SyncHeld {
			t.Fatalf("node %s is not a fleet node: %q (sync held %v)", st.NodeID, r, st.SyncHeld)
		}
	}
}

// bringUp heartbeats until the node is healthy, enables it, opts it into
// the fleet, starts its Agent and waits for its first snapshot.
func (s *stack) bringUp(i int, id uuid.UUID, c agentv1.AgentServiceClient, serverKey []byte) error {
	ctx := s.ctx
	for beat := 0; ; beat++ {
		if _, err := c.Heartbeat(ctx, heartbeat(serverKey)); err != nil {
			return fmt.Errorf("heartbeat: %w", err)
		}
		var health string
		if err := s.db.QueryRow(ctx, `SELECT health FROM vpn_node_status WHERE node_id = $1`, id).Scan(&health); err != nil {
			return err
		}
		if health == string(nodes.HealthHealthy) {
			break
		}
		if beat == 20 {
			return fmt.Errorf("node %d not healthy after %d heartbeats (%s)", i, beat+1, health)
		}
	}
	if _, err := s.nodesSvc.SetAdminState(ctx, s.boss, id, nodes.StateEnabled, nil); err != nil {
		return fmt.Errorf("enable: %w", err)
	}
	if _, err := s.nodesSvc.SetFleetEnabled(ctx, s.boss, id, true); err != nil {
		return fmt.Errorf("opt into the fleet: %w", err)
	}
	a := newSyncAgent(id)
	s.agents[i] = a
	if err := a.run(ctx, c); err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	go func() { // heartbeats keep the node healthy and its capability held
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_, _ = c.Heartbeat(ctx, heartbeat(serverKey)) // a missed beat shows in the node's health
			}
		}
	}()
	deadline := time.Now().Add(time.Minute)
	for {
		row, err := provisioning.GetSyncRow(ctx, s.db, id)
		if err != nil {
			return err
		}
		if row != nil && row.SnapshotRevision > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("node %d: no first snapshot stored within a minute (row %+v)", i, row)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
