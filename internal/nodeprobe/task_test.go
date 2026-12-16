package nodeprobe

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// TestTaskEnablesANodeAfterARealConnection runs the worker task against
// the database and a node that answers through a real AmneziaWG tunnel:
// set up, enrolled and healthy, the node is enabled by the task alone. The
// node's data path starts late, as 3x-ui's does, and the task runs through
// the worker's periodic runner with an interval shorter than the probe.
func TestTaskEnablesANodeAfterARealConnection(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	now := time.Now()
	root, err := pki.NewRootCA("test root", now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := root.NewIntermediateCA("test issuing", now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := nodes.NewService(pool, nodes.Options{CA: ca, MinAgentVersion: "1.0.0", Registerer: prometheus.NewRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	u, err := users.Create(ctx, pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, pool, u.ID, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	perms, err := admin.Repository{}.UserPermissions(ctx, pool, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	boss := &authctx.Principal{UserID: u.ID, Permissions: perms}

	node := newFakeNodeServing(t, params, 3*time.Second, true)
	str := func(s string) *string { return &s }
	port := node.port
	r, err := svc.Setup(ctx, boss, nodes.Fields{Name: str("de-1"), CountryCode: str("de"), City: str("Frankfurt"),
		RegionCode: str("EU"), PublicHost: str("127.0.0.1"), VPNPort: &port}, nodes.SetupOptions{AutoEnable: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Pool.Prefix.String() != "10.64.0.0/16" {
		t.Fatalf("pool %v (the fake node serves 10.64.0.1)", r.Pool.Prefix)
	}

	// The Agent enrols and reports the inbound the setup created.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "agent"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	e, err := svc.Register(ctx, nodes.RegisterInput{Token: r.Token.Token, CSR: der, AgentVersion: "1.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := svc.Authenticate(ctx, e.Cert.Cert)
	if err != nil {
		t.Fatal(err)
	}
	report := map[string]string{}
	for _, p := range params {
		report[p.Key] = p.Value
	}
	if _, err := svc.Heartbeat(ctx, id, nodes.HeartbeatInput{AgentVersion: "1.2.0", EngineStatus: nodes.EngineOK,
		MemoryTotalBytes: 1 << 30, Capabilities: []string{"engine.3xui", "peers.v1"},
		Engine: &nodes.EngineReport{Kind: nodes.EngineAmneziaWG, ServerPublicKey: node.pub, ListenPort: uint32(port),

			IPv4Subnet: r.Pool.Prefix.String(), Params: report}}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = 'gw-1', stream_seen_at = now() WHERE node_id = $1`,
		r.Node.ID); err != nil {
		t.Fatal(err)
	}

	p := &Prober{Commands: node, URL: "http://10.64.0.1/", HandshakeTimeout: 10 * time.Second, TrafficTimeout: 10 * time.Second}
	task := Task(svc, p, time.Second, 10*time.Minute, logger.Discard())
	runner, err := periodic.New(pool, []periodic.Task{task}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	runner.RunOnce(ctx, task)
	n, err := svc.AdminGet(ctx, boss, r.Node.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := n.Status.Probe.Last
	if last == nil || !last.OK {
		t.Fatalf("probe: %+v", last)
	}
	if n.AdminState != nodes.StateEnabled || n.AutoEnable {
		t.Fatalf("node not enabled: state %s auto %v", n.AdminState, n.AutoEnable)
	}
	// The probe peer used the pool's probe address and was removed.
	node.mu.Lock()
	ensured, revoked := node.ensured, node.revoked
	node.mu.Unlock()
	if len(ensured) != 1 || len(revoked) != 1 || ensured[0] != revoked[0] {
		t.Fatalf("probe peer: ensured %v revoked %v", ensured, revoked)
	}
	// Nothing is due any more.
	if err := task.Run(ctx); err != nil {
		t.Fatal(err)
	}
	node.mu.Lock()
	if len(node.ensured) != 1 {
		node.mu.Unlock()
		t.Fatal("an enabled node was probed again: " + strconv.Itoa(len(node.ensured)))
	}
	node.mu.Unlock()

	// The routine probe: once the interval has passed, the enabled node is
	// probed again through a real tunnel and stays enabled.
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET last_probe_at = now() - interval '11 minutes', stream_seen_at = now() WHERE node_id = $1`,
		r.Node.ID); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if err := task.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err = svc.AdminGet(ctx, boss, r.Node.ID); err != nil {
		t.Fatal(err)
	}
	if last := n.Status.Probe.Last; last == nil || !last.OK || last.At.Before(before.Add(-time.Second)) || n.AdminState != nodes.StateEnabled {
		t.Fatalf("routine probe: %+v state %s", last, n.AdminState)
	}
	node.mu.Lock()
	defer node.mu.Unlock()
	if len(node.ensured) != 2 || len(node.revoked) != 2 {
		t.Fatalf("routine probe peer: ensured %v revoked %v", node.ensured, node.revoked)
	}
}
