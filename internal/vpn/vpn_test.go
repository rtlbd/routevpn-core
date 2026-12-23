package vpn_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// allow is a rate limiter that never limits.
type allow struct{}

func (allow) Hit(context.Context, ratelimit.Rule, string) (ratelimit.Decision, error) {
	return ratelimit.Decision{Allowed: true}, nil
}

// limiting is a rate limiter that enforces each rule's limit per rule and
// key in memory, like the Valkey limiter.
type limiting struct {
	mu   sync.Mutex
	hits map[string]int64
}

func (l *limiting) Hit(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = map[string]int64{}
	}
	l.hits[r.Name+"|"+key]++
	n := l.hits[r.Name+"|"+key]
	d := ratelimit.Decision{Allowed: n <= r.Limit, Count: n, Limit: r.Limit}
	if !d.Allowed {
		d.RetryAfter = time.Minute
	}
	return d, nil
}

// fakeAgent is an in-memory Agent behind the command mailbox interface.
type fakeAgent struct {
	mu    sync.Mutex
	peers map[uuid.UUID]map[string]uint64 // node -> peer -> generation
	// sent is the last definition of each peer (EnsurePeer or Reconcile).
	sent    map[string]*agentv1.Peer
	offline atomic.Bool
	reject  atomic.Bool
	calls   atomic.Int64
	// beforeReconcile runs when a Reconcile arrives, before it is applied
	// (simulates commands that overtake it). The fake keeps no tombstones.
	beforeReconcile func()
	// beforeEnsure runs when an EnsurePeer arrives, before it is applied.
	beforeEnsure func()
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{peers: map[uuid.UUID]map[string]uint64{}, sent: map[string]*agentv1.Peer{}}
}

// lastSent returns the last definition of a peer the Agent received.
func (a *fakeAgent) lastSent(peerID uuid.UUID) *agentv1.Peer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sent[peerID.String()]
}

func (a *fakeAgent) Execute(_ context.Context, nodeID uuid.UUID, _ string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	a.calls.Add(1)
	if _, ok := msg.GetCommand().(*agentv1.ConnectResponse_Reconcile); ok && a.beforeReconcile != nil {
		hook := a.beforeReconcile
		a.beforeReconcile = nil
		hook()
	}
	if _, ok := msg.GetCommand().(*agentv1.ConnectResponse_EnsurePeer); ok && a.beforeEnsure != nil {
		hook := a.beforeEnsure
		a.beforeEnsure = nil
		hook()
	}
	if a.offline.Load() {
		return nil, provisioning.ErrNodeOffline
	}
	if a.reject.Load() {
		return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT, Message: "bad peer"}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	node := a.peers[nodeID]
	if node == nil {
		node = map[string]uint64{}
		a.peers[nodeID] = node
	}
	ok := agentv1.CommandStatus_COMMAND_STATUS_OK
	switch c := msg.GetCommand().(type) {
	case *agentv1.ConnectResponse_EnsurePeer:
		p := c.EnsurePeer.GetPeer()
		a.sent[p.GetPeerId()] = p
		if g := node[p.GetPeerId()]; g < p.GetGeneration() {
			node[p.GetPeerId()] = p.GetGeneration()
		}
		return &agentv1.CommandResult{Status: ok, Result: &agentv1.CommandResult_EnsurePeer{
			EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: node[p.GetPeerId()]}}}, nil
	case *agentv1.ConnectResponse_RevokePeer:
		_, had := node[c.RevokePeer.GetPeerId()]
		delete(node, c.RevokePeer.GetPeerId())
		return &agentv1.CommandResult{Status: ok, Result: &agentv1.CommandResult_RevokePeer{RevokePeer: &agentv1.RevokePeerResult{Removed: had}}}, nil
	case *agentv1.ConnectResponse_Reconcile:
		next := map[string]uint64{}
		res := &agentv1.ReconcileResult{}
		for _, p := range c.Reconcile.GetDesired() {
			a.sent[p.GetPeerId()] = p
			if _, had := node[p.GetPeerId()]; !had {
				res.Created++
			}
			next[p.GetPeerId()] = p.GetGeneration()
			res.Applied = append(res.Applied, &agentv1.AppliedPeer{PeerId: p.GetPeerId(), Generation: p.GetGeneration()})
		}
		for id := range node {
			if _, keep := next[id]; !keep {
				res.Removed++
			}
		}
		a.peers[nodeID] = next
		return &agentv1.CommandResult{Status: ok, Result: &agentv1.CommandResult_Reconcile{Reconcile: res}}, nil
	}
	return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT}, nil
}

func (a *fakeAgent) has(nodeID uuid.UUID, peerID uuid.UUID) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.peers[nodeID][peerID.String()]
	return ok
}

type fixture struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	svc     *vpn.Service
	prov    *provisioning.Provisioner
	agent   *fakeAgent
	usersv  *users.Service
	subs    *subscriptions.Service
	devs    *devices.Service
	plans   *plans.Service
	boss    *authctx.Principal
	planID  uuid.UUID
	done    map[uuid.UUID]bool
	attempt int
}

// testSealer seals Core-generated device keys (ADR-0034).
func testSealer(t *testing.T) *devices.KeySealer {
	t.Helper()
	k, err := devices.NewKeySealer(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, ctx: context.Background(), pool: pool, agent: newFakeAgent(), done: map[uuid.UUID]bool{}, attempt: 1}
	rbac := admin.Repository{}
	f.usersv = users.NewService(pool, rbac, auth.Repository{}, rbac)
	f.subs = subscriptions.NewService(pool, f.usersv, logger.Discard(), nil)
	f.devs = devices.NewService(pool, f.usersv, allow{}, nil, testSealer(t))
	f.plans = plans.NewService(pool)
	f.usersv.AddLifecycleHook(f.subs)
	f.usersv.AddLifecycleHook(f.devs)
	f.svc = vpn.NewService(pool, scheduler.NewSeeded(7), allow{}, f.usersv, vpn.DefaultClientSettings(), f.devs)
	var err error
	if f.prov, err = provisioning.NewProvisioner(pool, f.agent, logger.Discard(), nil); err != nil {
		t.Fatal(err)
	}
	f.boss = f.staff(admin.RoleSuperadmin)
	plan, err := f.plans.Create(f.ctx, f.boss, "basic", plans.Fields{Name: ptr("Basic"), DurationDays: ptr(30), DeviceLimit: ptr(5)})
	if err != nil {
		t.Fatal(err)
	}
	f.planID = plan.ID
	return f
}

func ptr[T any](v T) *T { return &v }

func (f *fixture) staff(role string) *authctx.Principal {
	f.t.Helper()
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(f.ctx, f.pool, u.ID); err != nil {
		f.t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(f.ctx, f.pool, u.ID, role, nil); err != nil {
		f.t.Fatal(err)
	}
	perms, _ := admin.Repository{}.UserPermissions(f.ctx, f.pool, u.ID)
	return &authctx.Principal{UserID: u.ID, Permissions: perms}
}

// customer creates an active, subscribed account with one device.
func (f *fixture) customer(subscribe bool) (*authctx.Principal, uuid.UUID) {
	f.t.Helper()
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(f.ctx, f.pool, u.ID); err != nil {
		f.t.Fatal(err)
	}
	p := &authctx.Principal{UserID: u.ID}
	sub, err := f.subs.Grant(f.ctx, f.boss, u.ID, f.planID, "")
	if err != nil {
		f.t.Fatal(err)
	}
	dev := f.device(p) // registering a device needs a subscription
	if !subscribe {
		if _, err := f.subs.Cancel(f.ctx, f.boss, sub.ID, false, "test"); err != nil {
			f.t.Fatal(err)
		}
	}
	return p, dev
}

func wgKey(t *testing.T) string {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}

func (f *fixture) device(p *authctx.Principal) uuid.UUID {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET device_limit = 100 WHERE user_id = $1`, p.UserID); err != nil {
		f.t.Fatal(err)
	}
	d, err := f.devs.Register(f.ctx, p, devices.Input{Name: "Phone", Platform: devices.PlatformAndroid, PublicKey: wgKey(f.t)})
	if err != nil {
		f.t.Fatal(err)
	}
	return d.ID
}

type nodeOpts struct {
	region   string
	country  string
	maxPeers int
	cidr     string
}

// node creates an eligible node (enrolled, enabled, healthy, connected,
// peer-capable, engine reported, with a pool).
func (f *fixture) node(name string, o nodeOpts) uuid.UUID {
	f.t.Helper()
	if o.region == "" {
		o.region = "sg"
	}
	if o.maxPeers == 0 {
		o.maxPeers = 100
	}
	if o.cidr == "" {
		o.cidr = "10.66.0.0/24"
	}
	if o.country == "" {
		o.country = "SG"
	}
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
		VALUES ($1, $4, 'Singapore', $2, $1 || '.example.net', 51820, $3, 1000, 'enrolled', now(), 'enabled') RETURNING id`,
		name, o.region, o.maxPeers, o.country).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_status (node_id, health, stream_gateway, stream_seen_at, capabilities, last_heartbeat_at)
		VALUES ($1, 'healthy', 'gw-test', now(), '{peers.v1}', now())`, id); err != nil {
		f.t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
		VALUES ($1, 'amneziawg', $2, 51820, $3, '{}')`, id, key, o.cidr); err != nil {
		f.t.Fatal(err)
	}
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		_, _, err := ipam.Set(f.ctx, tx, id, "default", netip.MustParsePrefix(o.cidr), f.boss.UserID)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// run executes every not-yet-run job of the provisioning kinds, repeatedly,
// until none is left; it returns the errors by job kind.
func (f *fixture) run() map[string][]error {
	f.t.Helper()
	errs := map[string][]error{}
	for range 10 {
		rows, err := f.pool.Query(f.ctx, `SELECT id, kind, payload, max_attempts FROM jobs
			WHERE queue = 'provisioning' ORDER BY priority DESC, created_at`)
		if err != nil {
			f.t.Fatal(err)
		}
		type j struct {
			id      uuid.UUID
			kind    string
			payload []byte
			max     int
		}
		var jobs []j
		for rows.Next() {
			var x j
			if err := rows.Scan(&x.id, &x.kind, &x.payload, &x.max); err != nil {
				f.t.Fatal(err)
			}
			if !f.done[x.id] {
				jobs = append(jobs, x)
			}
		}
		rows.Close()
		if len(jobs) == 0 {
			return errs
		}
		for _, x := range jobs {
			f.done[x.id] = true
			if err := f.prov.Handle(f.ctx, &queue.Job{ID: x.id, Kind: x.kind, Payload: json.RawMessage(x.payload),
				Attempt: f.attempt, MaxAttempts: x.max}); err != nil {
				errs[x.kind] = append(errs[x.kind], err)
			}
		}
	}
	return errs
}

// revokeLive revokes the device's live peer as an administrator would. A
// disconnect no longer does (ADR-0028); tests that need a peer gone use
// this. It reports whether there was a live peer.
func (f *fixture) revokeLive(dev uuid.UUID) bool {
	f.t.Helper()
	var ok bool
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		cur, err := provisioning.LiveSessionPeerForDevice(f.ctx, tx, dev, true)
		if errors.Is(err, provisioning.ErrPeerNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		ok, err = provisioning.RequestRevoke(f.ctx, tx, cur.ID, provisioning.RevokeAdmin)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return ok
}

// ageUse moves a peer's last use back by d, as if nobody had connected
// with it since.
func (f *fixture) ageUse(id uuid.UUID, d time.Duration) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET last_used_at = last_used_at - make_interval(secs => $2) WHERE id = $1`,
		id, d.Seconds()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) peer(id uuid.UUID) *provisioning.Peer {
	f.t.Helper()
	p, err := provisioning.GetPeer(f.ctx, f.pool, id, false)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func TestConnectProvisionDisconnect(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	cust, dev := f.customer(true)

	peer, created, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil || !created || peer.Status != provisioning.PeerProvisioning || peer.NodeID != nodeID ||
		peer.Address.String() != "10.66.0.2/32" || peer.Generation != 1 {
		t.Fatalf("connect: %+v %v %v", peer, created, err)
	}
	again, created, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil || created || again.ID != peer.ID {
		t.Fatalf("second connect must return the same peer: %+v %v %v", again, created, err)
	}
	conn, err := f.svc.GetConnection(f.ctx, cust, peer.ID)
	if err != nil || conn.Config != nil || conn.Node.RegionCode != "sg" {
		t.Fatalf("config before activation: %+v %v", conn, err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if !f.agent.has(nodeID, peer.ID) || f.peer(peer.ID).Status != provisioning.PeerActive {
		t.Fatalf("not provisioned: %+v", f.peer(peer.ID))
	}
	conn, err = f.svc.GetConnection(f.ctx, cust, peer.ID)
	if err != nil || conn.Config == nil {
		t.Fatalf("config: %+v %v", conn, err)
	}
	c := conn.Config
	if c.Address != "10.66.0.2/32" || c.Endpoint != "sg-1.example.net:51820" || len(c.ServerPublicKey) != 44 ||
		strings.Contains(c.Text, "PrivateKey") || !strings.Contains(c.Text, "AllowedIPs = 0.0.0.0/0, ::/0") ||
		!strings.Contains(c.Text, "DNS = 1.1.1.1, 1.0.0.1") || c.MTU != 1280 {
		t.Fatalf("client config: %+v\n%s", c, c.Text)
	}
	other, _ := f.customer(true)
	if _, err := f.svc.GetConnection(f.ctx, other, peer.ID); !errors.Is(err, vpn.ErrPeerNotFound) {
		t.Fatalf("another user's connection: %v", err)
	}
	if list, err := f.svc.ListConnections(f.ctx, cust, false); err != nil || len(list) != 1 {
		t.Fatalf("list: %d %v", len(list), err)
	}

	// Disconnect leaves the peer on the node (ADR-0028): no change reaches
	// the Agent, and reconnecting returns the same peer.
	if ok, err := f.svc.Disconnect(f.ctx, cust, dev); err != nil || !ok {
		t.Fatalf("disconnect: %v %v", ok, err)
	}
	if ok, err := f.svc.Disconnect(f.ctx, cust, dev); err != nil || !ok {
		t.Fatalf("second disconnect: %v %v", ok, err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if got := f.peer(peer.ID); got.Status != provisioning.PeerActive || got.Generation != 1 || !f.agent.has(nodeID, peer.ID) {
		t.Fatalf("after disconnect: %+v", got)
	}
	again, created, err = f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil || created || again.ID != peer.ID {
		t.Fatalf("reconnect after disconnect must return the same peer: %+v %v %v", again, created, err)
	}

	// The idle sweep removes it once nobody has used it for the TTL: not
	// before, and the reconnect above counts as use.
	if n, err := provisioning.SweepIdlePeers(f.ctx, f.pool, time.Hour); err != nil || n != 0 {
		t.Fatalf("sweep of a peer in use: %d %v", n, err)
	}
	f.ageUse(peer.ID, 2*time.Hour)
	if n, err := provisioning.SweepIdlePeers(f.ctx, f.pool, time.Hour); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if got := f.peer(peer.ID); got.Status != provisioning.PeerRevoking || got.Generation != 2 || *got.RevokeReason != provisioning.RevokeIdle {
		t.Fatalf("after the sweep: %+v", got)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if f.agent.has(nodeID, peer.ID) || f.peer(peer.ID).Status != provisioning.PeerRevoked {
		t.Fatal("not revoked on the node")
	}
	if n, err := provisioning.SweepIdlePeers(f.ctx, f.pool, time.Hour); err != nil || n != 0 {
		t.Fatalf("second sweep: %d %v", n, err)
	}
	if ok, err := f.svc.Disconnect(f.ctx, cust, dev); err != nil || ok {
		t.Fatalf("disconnect without a live peer: %v %v", ok, err)
	}
	if _, err := f.svc.Disconnect(f.ctx, other, dev); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("disconnect another user's device: %v", err)
	}
	events, err := provisioning.PeerEvents(f.ctx, f.pool, peer.ID)
	var seq []string
	for _, e := range events {
		seq = append(seq, e.Event)
	}
	if err != nil || strings.Join(seq, ",") != "requested,activated,revoke_requested,revoked" {
		t.Fatalf("history: %v %v", seq, err)
	}

	// Reconnecting gets a new peer; the released address is quarantined.
	p2, created, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil || !created || p2.Address.String() != "10.66.0.3/32" {
		t.Fatalf("reconnect: %+v %v", p2, err)
	}
}

func TestConnectRules(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	unsub, dev := f.customer(false)
	if _, _, err := f.svc.Connect(f.ctx, unsub, dev, ""); !errors.Is(err, vpn.ErrSubscriptionRequired) {
		t.Fatalf("no subscription: %v", err)
	}
	cust, dev2 := f.customer(true)
	if _, _, err := f.svc.Connect(f.ctx, cust, dev, ""); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("another user's device: %v", err)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev2, "Not A Region"); !errors.Is(err, vpn.ErrInvalidRegion) {
		t.Fatalf("invalid region: %v", err)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev2, "de"); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("region without servers: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET allowed_regions = '{de}' WHERE user_id = $1`, cust.UserID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev2, "sg"); !errors.Is(err, vpn.ErrRegionNotAllowed) {
		t.Fatalf("region outside the plan: %v", err)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev2, ""); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("plan regions have no servers: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET allowed_regions = '{}' WHERE user_id = $1`, cust.UserID); err != nil {
		t.Fatal(err)
	}
	// Every eligibility condition is enforced in the database path too.
	for name, q := range map[string][2]string{
		"disabled":       {`UPDATE vpn_nodes SET admin_state = 'draining' WHERE id = $1`, `UPDATE vpn_nodes SET admin_state = 'enabled' WHERE id = $1`},
		"unhealthy":      {`UPDATE vpn_node_status SET health = 'unhealthy', health_reason = 'heartbeat_missed' WHERE node_id = $1`, `UPDATE vpn_node_status SET health = 'healthy', health_reason = NULL WHERE node_id = $1`},
		"stale stream":   {`UPDATE vpn_node_status SET stream_seen_at = now() - interval '5 minutes' WHERE node_id = $1`, `UPDATE vpn_node_status SET stream_seen_at = now() WHERE node_id = $1`},
		"old agent":      {`UPDATE vpn_node_status SET capabilities = '{}' WHERE node_id = $1`, `UPDATE vpn_node_status SET capabilities = '{peers.v1}' WHERE node_id = $1`},
		"no engine":      {`DELETE FROM vpn_node_engines WHERE node_id = $1`, `INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet) VALUES ($1, 'amneziawg', decode(repeat('ab', 32), 'hex'), 51820, '10.66.0.0/24')`},
		"subnet differs": {`UPDATE vpn_node_engines SET ipv4_subnet = '10.99.0.0/24' WHERE node_id = $1`, `UPDATE vpn_node_engines SET ipv4_subnet = '10.66.0.0/24' WHERE node_id = $1`},
	} {
		if _, err := f.pool.Exec(f.ctx, q[0], nodeID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.svc.Connect(f.ctx, cust, dev2, ""); !errors.Is(err, vpn.ErrNoServer) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := f.pool.Exec(f.ctx, q[1], nodeID); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev2, "sg"); err != nil {
		t.Fatalf("eligible again: %v", err)
	}
	// A revoked device cannot connect.
	if err := f.devs.Revoke(f.ctx, cust, dev2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev2, ""); !errors.Is(err, vpn.ErrDeviceRevoked) {
		t.Fatalf("revoked device: %v", err)
	}
	// A suspended account cannot connect, whatever its token says.
	sus, dev3 := f.customer(true)
	if _, err := f.pool.Exec(f.ctx, `UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`, sus.UserID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Connect(f.ctx, sus, dev3, ""); !errors.Is(err, vpn.ErrAccountInactive) {
		t.Fatalf("suspended account: %v", err)
	}
}

// TestConnectRateLimitPerDevice: each device has 60 connects an hour of
// its own; one device using up its allowance does not stop another device
// of the same account.
func TestConnectRateLimitPerDevice(t *testing.T) {
	f := newFixture(t)
	f.node("sg-1", nodeOpts{})
	svc := vpn.NewService(f.pool, scheduler.NewSeeded(7), &limiting{}, f.usersv, vpn.DefaultClientSettings(), f.devs)
	cust, phone := f.customer(true)
	laptop := f.device(cust)
	var first uuid.UUID
	for i := range 60 {
		peer, created, err := svc.Connect(f.ctx, cust, phone, "")
		if err != nil {
			t.Fatalf("connect %d: %v", i+1, err)
		}
		if i == 0 {
			first = peer.ID
		} else if created || peer.ID != first {
			t.Fatalf("connect %d created a new peer", i+1)
		}
	}
	var rl *ratelimit.ExceededError
	if _, _, err := svc.Connect(f.ctx, cust, phone, ""); !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatalf("61st connect of one device: %v, want a rate limit with Retry-After", err)
	}
	if _, created, err := svc.Connect(f.ctx, cust, laptop, ""); err != nil || !created {
		t.Fatalf("the account's second device: created=%v %v", created, err)
	}
	// Another account's device is still not found (the limit is checked
	// first, but grants nothing).
	other, otherDev := f.customer(true)
	if _, _, err := svc.Connect(f.ctx, cust, otherDev, ""); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("another account's device: %v", err)
	}
	if _, _, err := svc.Connect(f.ctx, other, otherDev, ""); err != nil {
		t.Fatalf("the other account is not limited: %v", err)
	}
}

func TestConcurrentConnectsRespectCapacity(t *testing.T) {
	f := newFixture(t)
	f.node("sg-1", nodeOpts{maxPeers: 3})
	type acct struct {
		p   *authctx.Principal
		dev uuid.UUID
	}
	var accts []acct
	for range 8 {
		p, d := f.customer(true)
		accts = append(accts, acct{p, d})
	}
	var wg sync.WaitGroup
	var ok, full atomic.Int64
	for _, a := range accts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := f.svc.Connect(f.ctx, a.p, a.dev, "")
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, vpn.ErrNoServer):
				full.Add(1)
			default:
				t.Errorf("connect: %v", err)
			}
		}()
	}
	wg.Wait()
	var live int
	_ = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM vpn_peers WHERE status IN ('provisioning', 'active', 'revoking')`).Scan(&live)
	if ok.Load() != 3 || full.Load() != 5 || live != 3 {
		t.Fatalf("ok=%d full=%d live=%d", ok.Load(), full.Load(), live)
	}
	// On the full node, a device that holds a slot gets its connection back.
	var holder acct
	for _, a := range accts {
		if _, err := provisioning.LiveSessionPeerForDevice(f.ctx, f.pool, a.dev, false); err == nil {
			holder = a
			break
		}
	}
	before, _ := provisioning.LiveSessionPeerForDevice(f.ctx, f.pool, holder.dev, false)
	again, created, err := f.svc.Connect(f.ctx, holder.p, holder.dev, "")
	if err != nil || created || again.ID != before.ID {
		t.Fatalf("reconnect on a full node: %v created=%v", err, created)
	}
}

func TestRevocationFanoutMoveAndOrdering(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{})
	de := f.node("de-1", nodeOpts{region: "de", cidr: "10.67.0.0/24"})
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "sg")
	if err != nil || peer.NodeID != sg {
		t.Fatalf("connect sg: %+v %v", peer, err)
	}
	f.run()

	// Choosing another region moves the device.
	moved, created, err := f.svc.Connect(f.ctx, cust, dev, "de")
	if err != nil || !created || moved.NodeID != de {
		t.Fatalf("move: %+v %v", moved, err)
	}
	if old := f.peer(peer.ID); old.Status != provisioning.PeerRevoking || *old.RevokeReason != "moved" {
		t.Fatalf("old peer: %+v", old)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if f.agent.has(sg, peer.ID) || !f.agent.has(de, moved.ID) {
		t.Fatal("move not applied on the nodes")
	}

	// Rotating the device key revokes the peer through the outbox fan-out.
	if _, err := f.devs.RotateKey(f.ctx, cust, dev, wgKey(t)); err != nil {
		t.Fatal(err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if got := f.peer(moved.ID); got.Status != provisioning.PeerRevoked || *got.RevokeReason != "key_rotated" || f.agent.has(de, moved.ID) {
		t.Fatalf("after key rotation: %+v", got)
	}

	// A user-level revocation does not touch peers created after it.
	fresh, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := provisioning.EnqueueRevokePeers(f.ctx, f.pool, provisioning.RevokePeers{UserID: &cust.UserID,
		Reason: provisioning.ReasonSubscriptionEnded, RequestedAt: fresh.CreatedAt.Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	f.run()
	if got := f.peer(fresh.ID); got.Status != provisioning.PeerActive {
		t.Fatalf("a later peer was revoked by an older request: %+v", got)
	}
	// Ending the subscription revokes it.
	subs, _, _ := f.subs.ListOwn(f.ctx, cust, nil, 10)
	if _, err := f.subs.Cancel(f.ctx, f.boss, subs[0].ID, false, "test"); err != nil {
		t.Fatal(err)
	}
	f.run()
	if got := f.peer(fresh.ID); got.Status != provisioning.PeerRevoked || *got.RevokeReason != "subscription_ended" {
		t.Fatalf("after cancellation: %+v", got)
	}
}

func TestFailuresAndReconcile(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	cust, dev := f.customer(true)

	// Offline: retried later, the error is recorded.
	f.agent.offline.Store(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	errs := f.run()
	if len(errs[provisioning.KindProvisionPeer]) != 1 || !errors.Is(errs[provisioning.KindProvisionPeer][0], provisioning.ErrNodeOffline) {
		t.Fatalf("offline: %v", errs)
	}
	if got := f.peer(peer.ID); got.Status != provisioning.PeerProvisioning || got.LastError == nil {
		t.Fatalf("after offline attempt: %+v", got)
	}
	// A reconciliation of an offline node finishes without retrying: the
	// Agent's next stream queues one.
	if err := provisioning.EnqueueReconcileNode(f.ctx, f.pool, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin,
		RequestedAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if errs := f.run(); len(errs[provisioning.KindReconcileNode]) != 0 {
		t.Fatalf("offline reconcile: %v", errs)
	}
	// Reconciliation provisions it once the node is back.
	f.agent.offline.Store(false)
	if err := provisioning.EnqueueReconcileNode(f.ctx, f.pool, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin}); err != nil {
		t.Fatal(err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("reconcile: %v", errs)
	}
	if got := f.peer(peer.ID); got.Status != provisioning.PeerActive || got.LastError != nil || !f.agent.has(nodeID, peer.ID) {
		t.Fatalf("after reconcile: %+v", got)
	}
	// A peer the Agent holds but the Core revoked is removed by reconcile.
	f.revokeLive(dev)
	f.agent.offline.Store(true)
	f.run()
	f.agent.offline.Store(false)
	if err := provisioning.EnqueueReconcileNode(f.ctx, f.pool, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodePeriodic,
		RequestedAt: time.Now().Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	f.run()
	if got := f.peer(peer.ID); got.Status != provisioning.PeerRevoked || f.agent.has(nodeID, peer.ID) {
		t.Fatalf("revoking peer after reconcile: %+v", got)
	}

	// A rejected command fails the peer for good; its address is quarantined.
	f.agent.reject.Store(true)
	p2, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	errs = f.run()
	if len(errs[provisioning.KindProvisionPeer]) != 1 || !queue.IsPermanent(errs[provisioning.KindProvisionPeer][0]) {
		t.Fatalf("rejected: %v", errs)
	}
	if got := f.peer(p2.ID); got.Status != provisioning.PeerFailed {
		t.Fatalf("after rejection: %+v", got)
	}
	f.agent.reject.Store(false)
	p3, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil || p3.Address == p2.Address || p3.Address == peer.Address {
		t.Fatalf("quarantine after failure: %v %v %v", p3.Address, p2.Address, err)
	}

	// Exhausted attempts fail the peer too.
	f.revokeLive(dev)
	f.run()
	f.agent.offline.Store(true)
	f.attempt = 30
	p4, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	f.run()
	if got := f.peer(p4.ID); got.Status != provisioning.PeerFailed {
		t.Fatalf("after the last attempt: %+v", got)
	}
}

// runPeerJob runs the queued job of kind for the peer at once.
func (f *fixture) runPeerJob(kind string, peerID uuid.UUID) {
	f.t.Helper()
	var id uuid.UUID
	var payload []byte
	var maxAttempts int
	if err := f.pool.QueryRow(f.ctx, `SELECT id, payload, max_attempts FROM jobs WHERE kind = $1 AND payload->>'peer_id' = $2
		ORDER BY created_at DESC LIMIT 1`, kind, peerID.String()).Scan(&id, &payload, &maxAttempts); err != nil {
		f.t.Fatal(err)
	}
	f.done[id] = true
	if err := f.prov.Handle(f.ctx, &queue.Job{ID: id, Kind: kind, Payload: json.RawMessage(payload), Attempt: 1, MaxAttempts: maxAttempts}); err != nil {
		f.t.Fatal(err)
	}
}

// TestReconcileKeepsTheProbePeer: the node's permanent probe peer
// (ADR-0039) is part of its desired peers, so a reconciliation keeps it on
// the node and records it as installed; a probe peer made for an earlier
// pool is left out, so the Agent removes it.
func TestReconcileKeepsTheProbePeer(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	probeID := uuid.New()
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_probe_peers (id, node_id, engine_id, public_key, private_key_sealed, address)
		VALUES ($1, $2, 'default', $3, $4, $5)`, probeID, nodeID, bytes.Repeat([]byte{5}, 32), bytes.Repeat([]byte{6}, 60),
		netip.PrefixFrom(ipam.ProbeAddress(netip.MustParsePrefix("10.66.0.0/24")), 32)); err != nil {
		t.Fatal(err)
	}
	reconcile := func() {
		t.Helper()
		if err := provisioning.EnqueueReconcileNode(f.ctx, f.pool, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin,
			RequestedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if errs := f.run(); len(errs) != 0 {
			t.Fatalf("reconcile: %v", errs)
		}
	}
	reconcile()
	sent := f.agent.lastSent(probeID)
	if !f.agent.has(nodeID, probeID) || sent == nil || sent.GetGeneration() != provisioning.ProbePeerGeneration ||
		sent.GetEngineId() != "" || len(sent.GetAllowedIps()) != 1 || sent.GetAllowedIps()[0] != "10.66.0.254/32" {
		t.Fatalf("probe peer not kept on the node: %v", sent)
	}
	var installed bool
	if err := f.pool.QueryRow(f.ctx, `SELECT installed_at IS NOT NULL FROM vpn_probe_peers WHERE id = $1`, probeID).Scan(&installed); err != nil {
		t.Fatal(err)
	}
	if !installed {
		t.Fatal("the probe peer was not recorded as installed")
	}
	// The probe peer has no vpn_peers row: it must not make every
	// reconciliation look superseded (which queued one every 10 s, forever).
	var followUps int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'reason' = $2`,
		provisioning.KindReconcileNode, provisioning.ReconcileNodeSuperseded).Scan(&followUps); err != nil || followUps != 0 {
		t.Fatalf("superseded follow-ups after a reconcile with only the probe peer: %d %v", followUps, err)
	}

	// Its address is not the pool's probe address any more (the pool
	// changed): left out, so the Agent removes it.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_probe_peers SET address = '10.66.0.200/32' WHERE id = $1`, probeID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	reconcile()
	if f.agent.has(nodeID, probeID) {
		t.Fatal("a probe peer for another pool was kept")
	}
}

func TestReconcileSnapshotSuperseded(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	custA, devA := f.customer(true)
	custB, devB := f.customer(true)
	a, _, err := f.svc.Connect(f.ctx, custA, devA, "")
	if err != nil {
		t.Fatal(err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatal(errs)
	}
	// While a reconcile is in flight, A is revoked (and removed from the
	// node) and B is connected (and added to the node). The stale snapshot
	// re-adds A and removes B.
	var b *provisioning.Peer
	f.agent.beforeReconcile = func() {
		f.revokeLive(devA)
		f.runPeerJob(provisioning.KindRevokePeer, a.ID)
		var err error
		if b, _, err = f.svc.Connect(f.ctx, custB, devB, ""); err != nil {
			t.Error(err)
			return
		}
		f.runPeerJob(provisioning.KindProvisionPeer, b.ID)
	}
	before := time.Now()
	if err := provisioning.EnqueueReconcileNode(f.ctx, f.pool, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin}); err != nil {
		t.Fatal(err)
	}
	// Run only the reconcile first.
	var recID uuid.UUID
	var payload []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT id, payload FROM jobs WHERE kind = $1 AND payload->>'reason' = 'admin'`,
		provisioning.KindReconcileNode).Scan(&recID, &payload); err != nil {
		t.Fatal(err)
	}
	f.done[recID] = true
	if err := f.prov.Handle(f.ctx, &queue.Job{ID: recID, Kind: provisioning.KindReconcileNode, Payload: payload, Attempt: 1, MaxAttempts: 50}); err != nil {
		t.Fatal(err)
	}
	if !f.agent.has(nodeID, a.ID) || f.agent.has(nodeID, b.ID) {
		t.Fatal("the race was not reproduced")
	}
	if got := f.peer(a.ID); got.Status != provisioning.PeerRevoked {
		t.Fatalf("A: %+v", got)
	}
	if got := f.peer(b.ID); got.Status != provisioning.PeerActive {
		t.Fatalf("B: %+v", got)
	}
	var runAt time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT run_at FROM jobs WHERE kind = $1 AND payload->>'reason' = $2 AND payload->>'node_id' = $3`,
		provisioning.KindReconcileNode, provisioning.ReconcileNodeSuperseded, nodeID.String()).Scan(&runAt); err != nil {
		t.Fatalf("follow-up reconcile: %v", err)
	}
	if runAt.Before(before) || runAt.After(time.Now().Add(provisioning.ReconcileDebounce+time.Second)) {
		t.Fatalf("follow-up run_at %v", runAt)
	}
	// The follow-up repairs the node.
	if errs := f.run(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if f.agent.has(nodeID, a.ID) || !f.agent.has(nodeID, b.ID) {
		t.Fatal("follow-up reconcile did not repair the node")
	}
	// A reconcile without concurrent changes queues no follow-up.
	if err := provisioning.EnqueueReconcileNode(f.ctx, f.pool, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin,
		RequestedAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	f.run()
	var followUps int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'reason' = $2`,
		provisioning.KindReconcileNode, provisioning.ReconcileNodeSuperseded).Scan(&followUps); err != nil || followUps != 1 {
		t.Fatalf("follow-ups: %d %v", followUps, err)
	}
}

func TestSessionsFromHandshakes(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	other := f.node("sg-2", nodeOpts{cidr: "10.68.0.0/24"})
	sess, err := sessions.NewService(f.pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	f.run()
	if peer.NodeID != nodeID && peer.NodeID != other {
		t.Fatal("unexpected node")
	}
	foreign := other
	if peer.NodeID == other {
		foreign = nodeID
	}
	now := time.Now()
	// Another node cannot report this peer.
	if n, err := sess.Observe(f.ctx, foreign, []sessions.Handshake{{PeerID: peer.ID, At: now}}); err != nil || n != 0 {
		t.Fatalf("foreign report: %d %v", n, err)
	}
	// Future and stale handshakes are ignored.
	if n, _ := sess.Observe(f.ctx, peer.NodeID, []sessions.Handshake{{PeerID: peer.ID, At: now.Add(10 * time.Minute)}}); n != 0 {
		t.Fatal("future handshake opened a session")
	}
	if n, _ := sess.Observe(f.ctx, peer.NodeID, []sessions.Handshake{{PeerID: peer.ID, At: now.Add(-20 * time.Minute)}}); n != 0 {
		t.Fatal("stale handshake opened a session")
	}
	if n, err := sess.Observe(f.ctx, peer.NodeID, []sessions.Handshake{{PeerID: peer.ID, At: now.Add(-time.Minute)}, {PeerID: peer.ID, At: now}}); err != nil || n != 1 {
		t.Fatalf("open: %d %v", n, err)
	}
	if n, _ := sess.Observe(f.ctx, peer.NodeID, []sessions.Handshake{{PeerID: peer.ID, At: now.Add(time.Second)}}); n != 0 {
		t.Fatal("a second session opened")
	}
	list, err := f.svc.Sessions(f.ctx, cust)
	if err != nil || len(list) != 1 || list[0].StatusAt(now) != sessions.StatusConnected ||
		list[0].StatusAt(now.Add(5*time.Minute)) != sessions.StatusIdle || list[0].StatusAt(now.Add(time.Hour)) != sessions.StatusDisconnected {
		t.Fatalf("sessions: %+v %v", list, err)
	}
	var seen *time.Time
	_ = f.pool.QueryRow(f.ctx, `SELECT last_seen_at FROM devices WHERE id = $1`, dev).Scan(&seen)
	if seen == nil || seen.Sub(now) > time.Second || now.Sub(*seen) > 2*time.Second {
		t.Fatalf("device last seen: %v", seen)
	}
	// The sweep closes silent sessions at their last handshake.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_sessions SET started_at = now() - interval '1 hour', last_handshake_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	if n, err := sess.Sweep(f.ctx); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	// A new handshake opens a new session; revocation closes it.
	if n, _ := sess.Observe(f.ctx, peer.NodeID, []sessions.Handshake{{PeerID: peer.ID, At: time.Now()}}); n != 1 {
		t.Fatal("no new session after the sweep")
	}
	f.revokeLive(dev)
	f.run()
	open, _ := sessions.List(f.ctx, f.pool, sessions.Filter{PeerID: peer.ID, OpenOnly: true})
	all, _ := sessions.List(f.ctx, f.pool, sessions.Filter{PeerID: peer.ID})
	if len(open) != 0 || len(all) != 2 || *all[0].EndReason != sessions.EndPeerRevoked || *all[1].EndReason != sessions.EndTimeout {
		t.Fatalf("sessions after revoke: open %d all %d", len(open), len(all))
	}
	if _, err := sess.Observe(f.ctx, peer.NodeID, make([]sessions.Handshake, sessions.MaxBatch+1)); !errors.Is(err, sessions.ErrBatchTooLarge) {
		t.Fatalf("oversized batch: %v", err)
	}
}

func TestAdminOperations(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	support := f.staff(admin.RoleSupport)
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	f.run()
	if list, err := f.svc.AdminPeers(f.ctx, support, provisioning.PeerFilter{NodeID: nodeID, LiveOnly: true}); err != nil || len(list) != 1 {
		t.Fatalf("admin peers: %d %v", len(list), err)
	}
	if _, err := f.svc.AdminPeers(f.ctx, cust, provisioning.PeerFilter{}); !errors.Is(err, vpn.ErrForbidden) {
		t.Fatalf("customer: %v", err)
	}
	if _, events, err := f.svc.AdminPeer(f.ctx, support, peer.ID); err != nil || len(events) != 2 {
		t.Fatalf("admin peer: %d %v", len(events), err)
	}
	// Support cannot revoke the peer of a more privileged account.
	staffPeerOwner := f.staff(admin.RoleAdmin)
	if _, err := f.subs.Grant(f.ctx, f.boss, staffPeerOwner.UserID, f.planID, ""); err != nil {
		t.Fatal(err)
	}
	staffDev := f.device(staffPeerOwner)
	sp, _, err := f.svc.Connect(f.ctx, staffPeerOwner, staffDev, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdminRevoke(f.ctx, support, sp.ID); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("hierarchy: %v", err)
	}
	got, err := f.svc.AdminRevoke(f.ctx, support, peer.ID)
	if err != nil || got.Status != provisioning.PeerRevoking || *got.RevokeReason != "admin" {
		t.Fatalf("admin revoke: %+v %v", got, err)
	}
	if _, err := f.svc.AdminRevoke(f.ctx, support, peer.ID); err != nil {
		t.Fatalf("revoke twice: %v", err)
	}
	var audits int
	_ = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.peer_revoked'`).Scan(&audits)
	if audits != 1 {
		t.Fatalf("audit entries: %d", audits)
	}
	// Pools: readable by support, writable by admins only while unused.
	if v, err := f.svc.AdminPool(f.ctx, support, nodeID); err != nil || v.Pool.Prefix.String() != "10.66.0.0/24" || v.Live != 2 {
		t.Fatalf("pool: %+v %v", v, err)
	}
	if _, err := f.svc.AdminSetPool(f.ctx, support, nodeID, "10.70.0.0/24"); !errors.Is(err, vpn.ErrForbidden) {
		t.Fatalf("support set pool: %v", err)
	}
	if _, err := f.svc.AdminSetPool(f.ctx, f.boss, nodeID, "10.70.0.0/24"); !errors.Is(err, ipam.ErrPoolInUse) {
		t.Fatalf("pool in use: %v", err)
	}
	if _, err := f.svc.AdminSetPool(f.ctx, f.boss, uuid.New(), "10.70.0.0/24"); !errors.Is(err, vpn.ErrNodeNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	if err := f.svc.AdminReconcile(f.ctx, support, nodeID); !errors.Is(err, vpn.ErrForbidden) {
		t.Fatalf("support reconcile: %v", err)
	}
	if err := f.svc.AdminReconcile(f.ctx, f.boss, nodeID); err != nil {
		t.Fatal(err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	// Servers: region list without node identities.
	servers, err := f.svc.Servers(f.ctx, cust)
	if err != nil || len(servers) != 1 || servers[0].RegionCode != "sg" || !servers[0].Allowed || servers[0].Load != "low" {
		t.Fatalf("servers: %+v %v", servers, err)
	}
	unsub, _ := f.customer(false)
	if servers, _ := f.svc.Servers(f.ctx, unsub); len(servers) != 1 || servers[0].Allowed {
		t.Fatalf("servers without subscription: %+v", servers)
	}
}

// waitForLockWaiter waits until a session of the test database waits for a
// lock (or gives up after a while; the caller's assertions decide).
func (f *fixture) waitForLockWaiter() {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			f.t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConnectUsesKeyRotatedWhileWaiting(t *testing.T) {
	f := newFixture(t)
	f.node("sg-1", nodeOpts{})
	cust, dev := f.customer(true)
	// A key rotation holds the device lock while Connect starts.
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `SELECT 1 FROM devices WHERE id = $1 FOR UPDATE`, dev); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `UPDATE device_keys SET revoked_at = now(), revoked_reason = 'rotated'
		WHERE device_id = $1 AND revoked_at IS NULL`, dev); err != nil {
		t.Fatal(err)
	}
	var newKey uuid.UUID
	if err := tx.QueryRow(f.ctx, `INSERT INTO device_keys (device_id, public_key)
		VALUES ($1, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`, dev).Scan(&newKey); err != nil {
		t.Fatal(err)
	}
	type result struct {
		p   *provisioning.Peer
		err error
	}
	done := make(chan result, 1)
	go func() {
		p, _, err := f.svc.Connect(f.ctx, cust, dev, "")
		done <- result{p, err}
	}()
	f.waitForLockWaiter()
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.p.DeviceKeyID != newKey {
		t.Fatalf("connect after rotation: err=%v key=%v, want %v", r.err, r.p, newKey)
	}
}

func TestLockReleasesIneligibleNode(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	other := func() error {
		t.Helper()
		o, err := f.pool.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = o.Rollback(f.ctx) }()
		_, err = o.Exec(f.ctx, `SELECT 1 FROM vpn_nodes WHERE id = $1 FOR UPDATE NOWAIT`, nodeID)
		return err
	}
	if _, err := scheduler.Lock(f.ctx, tx, scheduler.Placement{NodeID: nodeID, EngineID: "default"}, scheduler.Request{Region: "de"}); !errors.Is(err, scheduler.ErrNotEligible) {
		t.Fatalf("ineligible: %v", err)
	}
	if err := other(); err != nil {
		t.Fatalf("an ineligible node stays locked: %v", err)
	}
	if _, err := scheduler.Lock(f.ctx, tx, scheduler.Placement{NodeID: nodeID, EngineID: "default"}, scheduler.Request{Region: "sg"}); err != nil {
		t.Fatal(err)
	}
	if err := other(); err == nil {
		t.Fatal("an eligible node is not locked")
	}
}

func TestHandshakeDuringRevocationOpensNoSession(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	f.run()
	sess, err := sessions.NewService(f.pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := provisioning.RequestRevoke(f.ctx, tx, peer.ID, provisioning.RevokeAdmin); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		n, err := sess.Observe(f.ctx, nodeID, []sessions.Handshake{{PeerID: peer.ID, At: time.Now()}})
		if err != nil {
			t.Error(err)
		}
		done <- n
	}()
	f.waitForLockWaiter()
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if n := <-done; n != 0 {
		t.Fatalf("a session was opened for a peer being revoked")
	}
	if open, _ := sessions.List(f.ctx, f.pool, sessions.Filter{PeerID: peer.ID, OpenOnly: true}); len(open) != 0 {
		t.Fatalf("open sessions: %v", open)
	}
}

func TestActivationSupersededQueuesReconcile(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	// The device's peer is revoked while EnsurePeer is in flight.
	f.agent.beforeEnsure = func() {
		f.revokeLive(dev)
	}
	f.runPeerJob(provisioning.KindProvisionPeer, peer.ID)
	if got := f.peer(peer.ID); got.Status != provisioning.PeerRevoking {
		t.Fatalf("peer: %+v", got)
	}
	var n int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'reason' = $2 AND payload->>'node_id' = $3`,
		provisioning.KindReconcileNode, provisioning.ReconcileNodeSuperseded, nodeID.String()).Scan(&n); err != nil || n != 1 {
		t.Fatalf("follow-up reconcile: %d %v", n, err)
	}
	// Revoke and reconcile leave the node without the peer.
	f.run()
	if got := f.peer(peer.ID); got.Status != provisioning.PeerRevoked || f.agent.has(nodeID, peer.ID) {
		t.Fatalf("after jobs: %+v on node=%v", got, f.agent.has(nodeID, peer.ID))
	}
}
