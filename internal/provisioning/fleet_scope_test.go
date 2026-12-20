package provisioning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

// Integration tests of the scope-aware paths (ADR-0048 Phase 3, step 3C):
// existing code with fleet installations present. Nothing creates fleet
// rows before Phase 3D, so the tests insert them directly with the
// device's fleet address from ipam.AllocateFleet. They skip without
// ROUTEVPN_TEST_DATABASE_URL.

// fleetDevice creates a user, an active device and its key (no pool).
type fleetDevice struct{ user, device, key uuid.UUID }

func newFleetDevice(t *testing.T, pool *pgxpool.Pool) fleetDevice {
	t.Helper()
	var d fleetDevice
	if err := pool.QueryRow(context.Background(), `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($1) || md5($1), 'hex') FROM d RETURNING id, device_id)
		SELECT d.user_id, d.id, k.id FROM d JOIN k ON k.device_id = d.id`, uuid.NewString()+"@example.com").
		Scan(&d.user, &d.device, &d.key); err != nil {
		t.Fatal(err)
	}
	return d
}

// fleetDeviceOf is the fleet device of a NewPeer input (its user, device
// and key).
func fleetDeviceOf(in NewPeer) fleetDevice {
	return fleetDevice{user: in.UserID, device: in.DeviceID, key: in.DeviceKeyID}
}

// installFleet inserts a fleet installation of the device on the node's
// default engine with the device's fleet address (allocated if it holds
// none), in the given status; notAfter may be nil.
func installFleet(t *testing.T, pool *pgxpool.Pool, node uuid.UUID, d fleetDevice, status PeerStatus, notAfter *time.Time) *Peer {
	t.Helper()
	ctx := context.Background()
	cols := map[PeerStatus]string{
		PeerProvisioning: `'provisioning', 1, 0, NULL, NULL, NULL`,
		PeerActive:       `'active', 1, 1, now(), NULL, NULL`,
		PeerRevoking:     `'revoking', 2, 1, now(), 'device_revoked', now()`,
	}[status]
	var id uuid.UUID
	inTx(t, pool, func(tx pgx.Tx) error {
		addr, err := ipam.AllocateFleet(ctx, tx, d.device, ipam.IPv4)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address, not_after,
			status, generation, applied_generation, activated_at, revoke_reason, revoke_requested_at)
			VALUES ($1, $2, $3, $4, 'fleet', $5, $6, COALESCE($7, now() + interval '30 days'), `+cols+`) RETURNING id`,
			d.user, d.device, d.key, node, addr.PoolID, addr.Address, notAfter).Scan(&id)
	})
	p, err := GetPeer(ctx, pool, id, false)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// handshake opens (or moves) the peer's session with a handshake at the
// given time.
func handshake(t *testing.T, pool *pgxpool.Pool, p *Peer, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
		VALUES ($1, $2, $3, $4, $5, $5)`, p.ID, p.UserID, p.DeviceID, p.NodeID, at); err != nil {
		t.Fatal(err)
	}
}

func jobsFor(t *testing.T, pool *pgxpool.Pool, kind string, peerID uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'peer_id' = $2`,
		kind, peerID.String()).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestScopeAwareLookups: with a session peer and several fleet
// installations of one device, the session lookup returns the session
// peer only (it used to return an arbitrary live row, plan gap 3); the
// fleet lookups return installations by node and the most recently used
// one (decision 36); the customer's connection list shows the session
// peer and one fleet installation per device.
func TestScopeAwareLookups(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	sessionNode := mailboxNode(t, pool, false)
	f1, f2, f3 := mailboxNode(t, pool, false), mailboxNode(t, pool, false), mailboxNode(t, pool, false)
	in := newPeerInput(t, pool, sessionNode, 2)
	dev := fleetDeviceOf(in)
	// Fleet rows first, so a lookup without the scope would see them.
	a1 := installFleet(t, pool, f1, dev, PeerActive, nil)
	a2 := installFleet(t, pool, f2, dev, PeerActive, nil)
	p3 := installFleet(t, pool, f3, dev, PeerProvisioning, nil)
	if a1.Address != a2.Address || a1.Address != p3.Address || !ipam.FleetIPv4.Contains(a1.Address.Addr()) {
		t.Fatalf("one fleet address per device: %v %v %v", a1.Address, a2.Address, p3.Address)
	}
	if _, err := LiveSessionPeerForDevice(ctx, pool, dev.device, false); !errors.Is(err, ErrPeerNotFound) {
		t.Fatalf("session lookup with fleet rows only: %v", err)
	}
	var session *Peer
	inTx(t, pool, func(tx pgx.Tx) (err error) {
		session, err = CreatePeer(ctx, tx, in)
		return err
	})
	for range 5 {
		got, err := LiveSessionPeerForDevice(ctx, pool, dev.device, false)
		if err != nil || got.ID != session.ID || got.Scope != ScopeSession {
			t.Fatalf("session lookup: %+v %v", got, err)
		}
	}
	inTx(t, pool, func(tx pgx.Tx) error {
		got, err := LiveSessionPeerForDevice(ctx, tx, dev.device, true)
		if err != nil || got.ID != session.ID {
			return fmt.Errorf("locked session lookup: %v %w", got, err)
		}
		return nil
	})

	list, err := FleetPeersForDevice(ctx, pool, dev.device)
	if err != nil || len(list) != 3 {
		t.Fatalf("fleet installations: %d %v", len(list), err)
	}
	for i := 1; i < len(list); i++ {
		if bytes.Compare(list[i-1].NodeID[:], list[i].NodeID[:]) >= 0 {
			t.Fatal("installations not ordered by node")
		}
	}
	if got, err := LiveFleetPeer(ctx, pool, dev.device, f2, DefaultEngineID, false); err != nil || got.ID != a2.ID {
		t.Fatalf("installation on f2: %+v %v", got, err)
	}
	if _, err := LiveFleetPeer(ctx, pool, dev.device, sessionNode, DefaultEngineID, false); !errors.Is(err, ErrPeerNotFound) {
		t.Fatalf("the session node has no installation: %v", err)
	}

	// Most recently used: newest handshake, else the idle clock.
	if got, err := RecentFleetPeerForDevice(ctx, pool, dev.device, true); err != nil || (got.ID != a1.ID && got.ID != a2.ID) {
		t.Fatalf("recent without handshakes: %+v %v", got, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET last_used_at = now() + interval '1 minute' WHERE id = $1`, a1.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := RecentFleetPeerForDevice(ctx, pool, dev.device, true); got == nil || got.ID != a1.ID {
		t.Fatalf("recent by idle clock: %+v", got)
	}
	now := time.Now()
	handshake(t, pool, a1, now.Add(-5*time.Minute))
	handshake(t, pool, a2, now.Add(-time.Minute))
	handshake(t, pool, p3, now)
	if got, _ := RecentFleetPeerForDevice(ctx, pool, dev.device, true); got == nil || got.ID != a2.ID {
		t.Fatalf("recent active by handshake: %+v", got)
	}
	if got, _ := RecentFleetPeerForDevice(ctx, pool, dev.device, false); got == nil || got.ID != p3.ID {
		t.Fatalf("recent live by handshake: %+v", got)
	}

	// The customer's list: the session peer and one installation.
	conns, err := ListConnections(ctx, pool, dev.user, true, 100)
	if err != nil || len(conns) != 2 {
		t.Fatalf("connections: %d %v", len(conns), err)
	}
	ids := map[uuid.UUID]bool{conns[0].ID: true, conns[1].ID: true}
	if !ids[session.ID] || !ids[p3.ID] {
		t.Fatalf("connections %v, want the session peer and the most recent installation", ids)
	}
	// Another user's list is empty.
	if other, err := ListConnections(ctx, pool, uuid.New(), false, 100); err != nil || len(other) != 0 {
		t.Fatalf("another user's connections: %d %v", len(other), err)
	}
	// History: a revoked installation does not add a row.
	revoke(t, pool, a1.ID, ReasonDeviceRevoked)
	if conns, err := ListConnections(ctx, pool, dev.user, false, 100); err != nil || len(conns) != 2 {
		t.Fatalf("all connections: %d %v", len(conns), err)
	}
	// The admin list still shows every row.
	if all, err := ListPeers(ctx, pool, PeerFilter{DeviceID: dev.device}); err != nil || len(all) != 4 {
		t.Fatalf("admin list: %d %v", len(all), err)
	}
}

// TestIdleSweepSkipsFleetInstallations: the idle sweep revokes an unused
// session peer and never a fleet installation, however long unused (plan
// gap 6); idle clocks are locked and restarted for session peers only.
func TestIdleSweepSkipsFleetInstallations(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := statusNode(t, pool, reporting)
	session := peerOn(t, pool, node, PeerActive, 2, 2*sweepTTL)
	fleet := installFleet(t, pool, node, newFleetDevice(t, pool), PeerActive, nil)
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET last_used_at = now() - interval '30 days' WHERE id = $1`, fleet.ID); err != nil {
		t.Fatal(err)
	}
	inTx(t, pool, func(tx pgx.Tx) error {
		ids, err := LockIdleClocks(ctx, tx, node)
		if err != nil {
			return err
		}
		if len(ids) != 1 || ids[0] != session {
			return fmt.Errorf("idle clocks locked: %v", ids)
		}
		return nil
	})
	n, err := SweepIdlePeers(ctx, pool, sweepTTL)
	if err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if peerStatus(t, pool, session) != PeerRevoking || peerStatus(t, pool, fleet.ID) != PeerActive {
		t.Fatalf("after the sweep: session %s fleet %s", peerStatus(t, pool, session), peerStatus(t, pool, fleet.ID))
	}
	if n, err := SweepIdlePeers(ctx, pool, sweepTTL); err != nil || n != 0 {
		t.Fatalf("second sweep: %d %v", n, err)
	}
}

// TestFleetRevocationQueuesNoJob: revoking a fleet installation writes its
// change row on a sync node and queues no vpn.revoke_peer job, anywhere
// (plan section 3 item 1); a session peer is revoked exactly as before. The
// fan-out of an outbox revocation follows the same rule per row.
func TestFleetRevocationQueuesNoJob(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	synced := syncOn(t, pool, mailboxNode(t, pool, true))
	mailbox := mailboxNode(t, pool, true)
	dev := newFleetDevice(t, pool)
	onSync := installFleet(t, pool, synced, dev, PeerActive, nil)
	onMailbox := installFleet(t, pool, mailbox, dev, PeerActive, nil)
	other := installFleet(t, pool, synced, newFleetDevice(t, pool), PeerProvisioning, nil)

	revoke(t, pool, onSync.ID, ReasonDeviceRevoked)
	revoke(t, pool, other.ID, RevokeNodeDrained)
	revoke(t, pool, onMailbox.ID, ReasonDeviceRevoked)
	for _, p := range []*Peer{onSync, onMailbox, other} {
		if got := peerStatus(t, pool, p.ID); got != PeerRevoking {
			t.Fatalf("%v: %s", p.ID, got)
		}
		if n := jobsFor(t, pool, KindRevokePeer, p.ID); n != 0 {
			t.Fatalf("a revoke job for a fleet installation: %d", n)
		}
	}
	got := nodeChanges(t, pool, synced)
	if len(got) != 2 {
		t.Fatalf("sync node changes: %+v", got)
	}
	prio := map[uuid.UUID]int16{}
	for _, c := range got {
		if c.Kind != ChangeRemove || c.Gen != 2 {
			t.Fatalf("change %+v", c)
		}
		prio[c.Peer] = c.Priority
	}
	if prio[onSync.ID] != PriorityEnforcement || prio[other.ID] != PriorityNormal {
		t.Fatalf("priorities %v", prio)
	}
	if n := len(nodeChanges(t, pool, mailbox)); n != 0 {
		t.Fatalf("changes for a mailbox node: %d", n)
	}

	// A session peer still gets its job.
	s := createOn(t, pool, synced, 2)
	revoke(t, pool, s.ID, ReasonDeviceRevoked)
	if n := jobsFor(t, pool, KindRevokePeer, s.ID); n != 1 {
		t.Fatalf("session peer revoke jobs: %d", n)
	}

	// The outbox fan-out: a user's session peer gets a job, its fleet
	// installations none.
	p, err := NewProvisioner(pool, &readyAgent{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	sess := createOn(t, pool, mailbox, 3)
	user := sess.UserID
	inst := installFleet(t, pool, synced, fleetDevice{user: user, device: sess.DeviceID, key: sess.DeviceKeyID}, PeerActive, nil)
	runJob(t, ctx, p, KindRevokePeers, RevokePeers{UserID: &user, Reason: ReasonAccountSuspended, RequestedAt: time.Now().Add(time.Minute)})
	if peerStatus(t, pool, sess.ID) != PeerRevoking || peerStatus(t, pool, inst.ID) != PeerRevoking {
		t.Fatal("fan-out did not revoke both")
	}
	if jobsFor(t, pool, KindRevokePeer, sess.ID) != 1 || jobsFor(t, pool, KindRevokePeer, inst.ID) != 0 {
		t.Fatal("fan-out jobs: want one for the session peer only")
	}
}

// TestFleetJobsNeverUseTheMailbox: a per-peer job of a fleet installation
// (queued by an older release) takes the change log on a sync node, as
// for session peers, and on a node without a sync row ends without a
// mailbox command, counted as fleet_refused.
func TestFleetJobsNeverUseTheMailbox(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	synced := syncOn(t, pool, mailboxNode(t, pool, true))
	mailbox := mailboxNode(t, pool, true)
	agent := &countingAgent{}
	reg := prometheus.NewRegistry()
	p, err := NewProvisioner(pool, agent, logger.Discard(), reg)
	if err != nil {
		t.Fatal(err)
	}
	dev := newFleetDevice(t, pool)
	newOnSync := installFleet(t, pool, synced, dev, PeerProvisioning, nil)
	newOnMailbox := installFleet(t, pool, mailbox, dev, PeerProvisioning, nil)
	runJob(t, ctx, p, KindProvisionPeer, peerJob{newOnSync.ID, 1})
	runJob(t, ctx, p, KindProvisionPeer, peerJob{newOnMailbox.ID, 1})
	goneOnSync := installFleet(t, pool, synced, newFleetDevice(t, pool), PeerRevoking, nil)
	goneOnMailbox := installFleet(t, pool, mailbox, newFleetDevice(t, pool), PeerRevoking, nil)
	runJob(t, ctx, p, KindRevokePeer, peerJob{goneOnSync.ID, 2})
	runJob(t, ctx, p, KindRevokePeer, peerJob{goneOnMailbox.ID, 2})

	if agent.calls() != 0 {
		t.Fatalf("mailbox commands for fleet installations: %d", agent.calls())
	}
	got := nodeChanges(t, pool, synced)
	if len(got) != 2 || got[0].Peer != newOnSync.ID || got[0].Kind != ChangeUpsert ||
		got[1].Peer != goneOnSync.ID || got[1].Kind != ChangeRemove || got[1].Priority != PriorityEnforcement {
		t.Fatalf("job fallback rows: %+v", got)
	}
	for kind, want := range map[string]float64{KindProvisionPeer: 1, KindRevokePeer: 1} {
		if n := testutil.ToFloat64(p.syncSkipped.WithLabelValues(kind, "fleet_refused")); n != want {
			t.Fatalf("%s fleet_refused: %v", kind, n)
		}
	}
	// Nothing changed state: the peers wait for the change log or the
	// node's reconciliation.
	if peerStatus(t, pool, newOnMailbox.ID) != PeerProvisioning || peerStatus(t, pool, goneOnMailbox.ID) != PeerRevoking {
		t.Fatal("a refused job changed a peer")
	}
}

// desiredAgent answers Reconcile with every desired peer applied and
// records the desired set.
type desiredAgent struct {
	readyAgent
	mu      sync.Mutex
	desired []string
}

func (a *desiredAgent) Execute(ctx context.Context, nodeID uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	if r := msg.GetReconcile(); r != nil {
		a.mu.Lock()
		a.desired = a.desired[:0]
		for _, d := range r.GetDesired() {
			a.desired = append(a.desired, d.GetPeerId())
			if d.GetNotAfter() != nil {
				a.mu.Unlock()
				return nil, errors.New("a Reconcile carried not_after")
			}
		}
		a.mu.Unlock()
	}
	return a.readyAgent.Execute(ctx, nodeID, kind, msg)
}

// TestLeaveSyncRevokesFleetSetBased: a node that leaves revision sync has
// every live fleet installation moved to revoking in one statement
// (reason node_drained, a new generation, an event each), without change
// rows or jobs; the mailbox reconciliation that follows leaves them out of
// the desired set and confirms them together, ends their sessions, and
// treats the session peers as before (plan section 3 item 5).
func TestLeaveSyncRevokesFleetSetBased(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	eligible(t, pool, node)
	if _, _, err := JoinSync(ctx, pool, testGW, node); err != nil {
		t.Fatal(err)
	}
	session := createOn(t, pool, node, 2)
	var live []*Peer
	for i := range 4 {
		st := PeerActive
		if i == 3 {
			st = PeerProvisioning
		}
		live = append(live, installFleet(t, pool, node, newFleetDevice(t, pool), st, nil))
	}
	already := installFleet(t, pool, node, newFleetDevice(t, pool), PeerRevoking, nil)
	handshake(t, pool, live[0], time.Now())
	elsewhere := installFleet(t, pool, syncOn(t, pool, mailboxNode(t, pool, true)), newFleetDevice(t, pool), PeerActive, nil)
	seal(t, pool, node)

	left, err := LeaveSync(ctx, pool, testGW, node)
	if err != nil || !left {
		t.Fatalf("leave: %v %v", left, err)
	}
	for _, p := range live {
		got, err := GetPeer(ctx, pool, p.ID, false)
		if err != nil || got.Status != PeerRevoking || got.Generation != p.Generation+1 || got.RevokeReason == nil ||
			*got.RevokeReason != RevokeNodeDrained {
			t.Fatalf("fleet row after the leave: %+v %v", got, err)
		}
		if events(t, pool, p.ID, "revoke_requested") != 1 || jobsFor(t, pool, KindRevokePeer, p.ID) != 0 {
			t.Fatal("want one revoke_requested event and no job per installation")
		}
	}
	if got, _ := GetPeer(ctx, pool, already.ID, false); got.Generation != already.Generation || *got.RevokeReason != ReasonDeviceRevoked {
		t.Fatalf("an installation already revoking was changed: %+v", got)
	}
	if got, _ := GetPeer(ctx, pool, session.ID, false); got.Status != PeerProvisioning || got.Generation != 1 {
		t.Fatalf("the session peer was changed: %+v", got)
	}
	if got, _ := GetPeer(ctx, pool, elsewhere.ID, false); got.Status != PeerActive {
		t.Fatal("another node's installation was revoked")
	}
	if len(nodeChanges(t, pool, node)) != 0 {
		t.Fatal("change rows for a node without a sync row")
	}
	// A revocation after the leave finds the rows revoking.
	inTx(t, pool, func(tx pgx.Tx) error {
		ok, err := RequestRevoke(ctx, tx, live[1].ID, ReasonDeviceRevoked)
		if ok {
			return errors.New("a revoking installation was revoked again")
		}
		return err
	})

	// The mailbox reconciliation: the session peer only in the desired
	// set, every fleet row confirmed.
	agent := &desiredAgent{}
	p, err := NewProvisioner(pool, agent, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	runJob(t, ctx, p, KindReconcileNode, ReconcileNode{NodeID: node, Reason: ReconcileNodeAgentConnected, RequestedAt: time.Now()})
	agent.mu.Lock()
	desired := append([]string(nil), agent.desired...)
	agent.mu.Unlock()
	if len(desired) != 1 || desired[0] != session.ID.String() {
		t.Fatalf("desired set %v, want only the session peer", desired)
	}
	for _, x := range append(live, already) {
		got, _ := GetPeer(ctx, pool, x.ID, false)
		if got.Status != PeerRevoked || got.RevokedAt == nil || got.AppliedGeneration != got.Generation {
			t.Fatalf("fleet row after the reconciliation: %+v", got)
		}
		if events(t, pool, x.ID, "revoked") != 1 {
			t.Fatal("want one revoked event")
		}
	}
	var open int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_sessions WHERE peer_id = $1 AND ended_at IS NULL`, live[0].ID).Scan(&open); err != nil || open != 0 {
		t.Fatalf("open sessions of a confirmed installation: %d %v", open, err)
	}
	if peerStatus(t, pool, session.ID) != PeerActive {
		t.Fatal("the session peer was not activated by the reconciliation")
	}
	// No follow-up for a superseded snapshot: nothing changed.
	var followUps int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'reason' = $2`,
		KindReconcileNode, ReconcileNodeSuperseded).Scan(&followUps); err != nil || followUps != 0 {
		t.Fatalf("follow-up reconciliations: %d %v", followUps, err)
	}
}

// TestLockNodeSyncShared: the shared lock that fleet writers take on a
// node's sync row (Phase 3D) never waits for the sealer and holds LeaveSync
// until the writer commits; LeaveSync then also revokes the rows the
// writer inserted. A node without a sync row reports false.
func TestLockNodeSyncShared(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	eligible(t, pool, node)
	if _, _, err := JoinSync(ctx, pool, testGW, node); err != nil {
		t.Fatal(err)
	}
	createOn(t, pool, node, 2) // a pending change for the sealer
	inTx(t, pool, func(tx pgx.Tx) error {
		ok, err := LockNodeSyncShared(ctx, tx, mailboxNode(t, pool, false))
		if ok || err != nil {
			return fmt.Errorf("a node without a sync row: %v %w", ok, err)
		}
		return nil
	})

	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback(ctx) }()
	if ok, err := LockNodeSyncShared(ctx, writer, node); err != nil || !ok {
		t.Fatalf("shared lock: %v %v", ok, err)
	}
	// The sealer does not wait.
	sealCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pgx.BeginFunc(sealCtx, pool, func(tx pgx.Tx) error {
		_, _, err := SealChanges(sealCtx, tx, node)
		return err
	}); err != nil {
		t.Fatalf("the sealer waited for the shared lock: %v", err)
	}
	// LeaveSync waits.
	done := make(chan error, 1)
	go func() {
		_, err := LeaveSync(ctx, pool, testGW, node)
		done <- err
	}()
	waitForLockWait(t, pool)
	d := newFleetDevice(t, pool)
	addr := func() *ipam.DeviceAddress {
		a, err := ipam.AllocateFleet(ctx, writer, d.device, ipam.IPv4)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}()
	var inserted uuid.UUID
	if err := writer.QueryRow(ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address, not_after)
		VALUES ($1, $2, $3, $4, 'fleet', $5, $6, now() + interval '30 days') RETURNING id`, d.user, d.device, d.key, node, addr.PoolID, addr.Address).Scan(&inserted); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("LeaveSync did not wait for the writer: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := peerStatus(t, pool, inserted); got != PeerRevoking {
		t.Fatalf("the writer's installation after the leave: %s", got)
	}
}

// TestSyncCarriesNotAfter: deltas and snapshots carry a fleet
// installation's not_after (decision 37) and session peers none, as
// before; the snapshot fingerprint covers not_after (a renewal that moves
// only not_after gets a new snapshot ID) and is unchanged for a node
// without one; the desired-set digest stays the protocol's (peer ID and
// generation; a renewal bumps the generation).
func TestSyncCarriesNotAfter(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	session := createOn(t, pool, node, 2)
	ends := time.Date(2027, 3, 1, 12, 30, 15, 123456000, time.UTC)
	fleet := installFleet(t, pool, node, newFleetDevice(t, pool), PeerActive, &ends)
	inTx(t, pool, func(tx pgx.Tx) error {
		return writeChange(ctx, tx, node, fleet.ID, fleet.Generation, ChangeUpsert, PriorityNormal)
	})
	seal(t, pool, node)

	d, err := BuildDelta(ctx, pool, node, 0)
	if err != nil || d == nil || len(d.Upserts) != 2 {
		t.Fatalf("delta: %+v %v", d, err)
	}
	for _, u := range d.Upserts {
		switch u.GetPeerId() {
		case session.ID.String():
			if u.GetNotAfter() != nil {
				t.Fatal("a session peer carries not_after")
			}
		case fleet.ID.String():
			if u.GetNotAfter() == nil || !u.GetNotAfter().AsTime().Equal(ends) {
				t.Fatalf("fleet not_after %v, want %v", u.GetNotAfter(), ends)
			}
		default:
			t.Fatalf("unexpected upsert %s", u.GetPeerId())
		}
	}
	snap, err := BuildSnapshot(ctx, pool, node)
	if err != nil || len(snap.Chunks) != 1 || len(snap.Chunks[0].Upserts) != 2 {
		t.Fatalf("snapshot: %+v %v", snap, err)
	}
	for _, u := range snap.Chunks[0].Upserts {
		if (u.GetPeerId() == fleet.ID.String()) != (u.GetNotAfter() != nil) {
			t.Fatalf("snapshot upsert %s not_after %v", u.GetPeerId(), u.GetNotAfter())
		}
	}
	digest, err := NodeDigest(ctx, pool, node)
	if err != nil {
		t.Fatal(err)
	}
	// Only not_after moves: a new fingerprint, the same digest.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET not_after = not_after + interval '30 days' WHERE id = $1`, fleet.ID); err != nil {
		t.Fatal(err)
	}
	again, err := BuildSnapshot(ctx, pool, node)
	if err != nil {
		t.Fatal(err)
	}
	if again.Fingerprint == snap.Fingerprint {
		t.Fatal("the fingerprint ignores not_after")
	}
	id, err := NewSnapshotID(snap)
	if err != nil || SnapshotMatches(id, again) {
		t.Fatal("a snapshot ID matched content with another not_after")
	}
	if d2, err := NodeDigest(ctx, pool, node); err != nil || d2.Digest != digest.Digest || d2.Count != 2 {
		t.Fatalf("digest changed with not_after: %v", err)
	}
	if same, _ := BuildSnapshot(ctx, pool, node); same.Fingerprint != again.Fingerprint {
		t.Fatal("the fingerprint is not reproducible")
	}

	// A node with session peers only: the fingerprint of Phase 2B.
	plain := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, plain, 3)
	seal(t, pool, plain)
	ps, err := BuildSnapshot(ctx, pool, plain)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "routevpn snapshot %s %d\n", plain, ps.Target)
	_, _ = fmt.Fprintf(h, "u %s %d %x %s %s\n", p.ID, p.Generation, p.PublicKey, strings.Join(p.AllowedIPs(), ","), "")
	var want [32]byte
	copy(want[:], h.Sum(nil))
	if ps.Fingerprint != want {
		t.Fatal("the fingerprint of a node without not_after changed")
	}
}

// TestFleetChunkFitsTheMessageLimit: a snapshot chunk of
// SnapshotChunkEntries fleet installations at their largest (dual stack,
// not_after, the longest engine ID and generation) stays below 7/8 of the
// 4 MiB message limit of cmd/nodegw (plan section 3: recheck the chunk
// bound with not_after and IPv6). It measures about 3.1 MiB.
func TestFleetChunkFitsTheMessageLimit(t *testing.T) {
	notAfter := timestamppb.New(time.Date(2099, 12, 31, 23, 59, 59, 999999999, time.UTC))
	ps := &agentv1.PeerSync{NodeId: uuid.NewString(), Mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK,
		SnapshotId: uuid.NewString(), ToRevision: 1 << 62, ChunkCount: 5, ChunkIndex: 4}
	for i := range SnapshotChunkEntries {
		ps.Upsert = append(ps.Upsert, &agentv1.Peer{PeerId: uuid.NewString(), PublicKey: bytes.Repeat([]byte{0xff}, 32),
			AllowedIps: []string{
				netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 200, byte(i >> 8), byte(i)}), 32).String(),
				"fdff:ffff:ffff:ffff:ffff:ffff:ffff:fffe/128"},
			Generation: 1 << 62, EngineId: strings.Repeat("e", 32), NotAfter: notAfter})
	}
	msg := &agentv1.ConnectResponse{CommandId: uuid.NewString(), Command: &agentv1.ConnectResponse_PeerSync{PeerSync: ps}}
	n := proto.Size(msg)
	if n > 7*(4<<20)/8 {
		t.Fatalf("a full fleet chunk is %d bytes", n)
	}
	t.Logf("full fleet snapshot chunk: %d bytes (%d entries)", n, SnapshotChunkEntries)
}

// TestFleetRevokeReasonsAreNotEnforcement: node_drained and fleet_disabled
// remove installations the customer is still entitled to (the node left
// the fleet, or fleet mode was turned off): priority 0, never sent ahead
// as enforcement removes (decided for Phase 3).
func TestFleetRevokeReasonsAreNotEnforcement(t *testing.T) {
	for _, r := range []string{RevokeNodeDrained, RevokeFleetDisabled} {
		if RevokePriority(r) != PriorityNormal {
			t.Fatalf("%s: priority %d", r, RevokePriority(r))
		}
	}
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	drained := installFleet(t, pool, node, newFleetDevice(t, pool), PeerActive, nil)
	disabled := installFleet(t, pool, node, newFleetDevice(t, pool), PeerActive, nil)
	enforced := installFleet(t, pool, node, newFleetDevice(t, pool), PeerActive, nil)
	revoke(t, pool, drained.ID, RevokeNodeDrained)
	revoke(t, pool, disabled.ID, RevokeFleetDisabled)
	revoke(t, pool, enforced.ID, ReasonSubscriptionEnded)
	seal(t, pool, node)
	removes, _, err := BuildPriorityRemoves(ctx, pool, node, 0)
	if err != nil || len(removes) != 1 || removes[0].GetPeerId() != enforced.ID.String() {
		t.Fatalf("enforcement removes: %v %v", removes, err)
	}
	d, err := BuildDelta(ctx, pool, node, 0)
	if err != nil || len(d.Removes) != 3 || d.Priority != 1 {
		t.Fatalf("delta: %+v %v", d, err)
	}
}

// fleetNode makes a node fleet-eligible: enrolled and enabled, a sync
// row, the awg backend, fleet_address.v1 held, one engine on the IPv4
// fleet range.
func fleetNode(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET enrolment_status = 'enrolled', enrolled_at = now(), admin_state = 'enabled',
		fleet_enabled = true WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	// In revision sync for longer than FleetSyncHold.
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET created_at = now() - interval '1 hour' WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET engine_backend = 'awg', capabilities = ARRAY['peers.v1', 'peersync.v1', $2],
		fleet_capable_since = now() - interval '1 hour' WHERE node_id = $1`, node, ipam.CapabilityFleetAddress); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
		VALUES ($1, 'amneziawg', decode(repeat('ab', 32), 'hex'), 51820, '10.200.0.0/16', '{}')`, node); err != nil {
		t.Fatal(err)
	}
	return node
}

// TestFleetNodeEligibility: each condition of plan section 1 and
// decisions 29, 33, 34 and 39 in turn, and the capability hysteresis.
func TestFleetNodeEligibility(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := fleetNode(t, pool)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, append([]any{node}, args...)...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	state := func() FleetNodeState {
		t.Helper()
		s, err := FleetNodeStates(ctx, pool, node)
		if err != nil || len(s) != 1 {
			t.Fatalf("state: %v %v", s, err)
		}
		return s[0]
	}
	want := func(step, reason string, o FleetOptions) {
		t.Helper()
		if got := state().Ineligible(o); got != reason {
			t.Fatalf("%s: ineligible %q, want %q (%+v)", step, got, reason, state())
		}
	}
	off := FleetOptions{}
	want("fleet node", "", off)
	if all, err := FleetEligibleNodes(ctx, pool, off); err != nil || len(all) != 1 || all[0].NodeID != node || all[0].EngineID != DefaultEngineID {
		t.Fatalf("eligible nodes: %+v %v", all, err)
	}
	other := mailboxNode(t, pool, true) // an ordinary node
	if s, _ := FleetNodeStates(ctx, pool, other); len(s) != 1 || s[0].Ineligible(off) != FleetNotEnrolled {
		t.Fatalf("an ordinary node: %+v", s)
	}

	// Admin states: maintenance keeps it, draining and disabled do not.
	exec(`UPDATE vpn_nodes SET admin_state = 'maintenance' WHERE id = $1`)
	want("maintenance", "", off)
	exec(`UPDATE vpn_nodes SET admin_state = 'draining' WHERE id = $1`)
	want("draining", FleetAdminState, off)
	exec(`UPDATE vpn_nodes SET admin_state = 'disabled' WHERE id = $1`)
	want("disabled", FleetAdminState, off)
	exec(`UPDATE vpn_nodes SET admin_state = 'enabled' WHERE id = $1`)
	// The operator's opt-in (security review S1): an Agent that reports
	// the capability is not enough.
	exec(`UPDATE vpn_nodes SET fleet_enabled = false WHERE id = $1`)
	want("opted out", FleetNotEnabled, off)
	exec(`UPDATE vpn_nodes SET fleet_enabled = true WHERE id = $1`)
	want("opted in", "", off)
	// Health does not matter.
	exec(`UPDATE vpn_node_status SET health = 'unhealthy', health_reason = 'engine_down' WHERE node_id = $1`)
	want("unhealthy", "", off)

	// The capability, with hysteresis.
	exec(`UPDATE vpn_node_status SET fleet_capable_lost_at = now() - interval '9 minutes' WHERE node_id = $1`)
	want("lost 9 minutes ago", "", off)
	exec(`UPDATE vpn_node_status SET fleet_capable_lost_at = now() - interval '11 minutes' WHERE node_id = $1`)
	want("lost 11 minutes ago", FleetNoCapability, off)
	exec(`UPDATE vpn_node_status SET fleet_capable_since = NULL, fleet_capable_lost_at = NULL WHERE node_id = $1`)
	want("never reported", FleetNoCapability, off)
	exec(`UPDATE vpn_node_status SET fleet_capable_since = now() WHERE node_id = $1`)
	want("reported again", "", off)

	// The backend and the engine.
	exec(`UPDATE vpn_node_status SET engine_backend = 'xui' WHERE node_id = $1`)
	want("3x-ui backend", FleetNotAWG, off)
	exec(`UPDATE vpn_node_status SET engine_backend = 'awg' WHERE node_id = $1`)
	exec(`INSERT INTO vpn_node_engines (node_id, engine_id, kind, server_public_key, listen_port, ipv4_subnet, params)
		VALUES ($1, 'eu2', 'amneziawg', decode(repeat('cd', 32), 'hex'), 51830, '10.201.0.0/24', '{}')`)
	want("two engines", FleetEngineCount, off)
	exec(`UPDATE vpn_node_engines SET withdrawn_at = now() WHERE node_id = $1 AND engine_id = 'eu2'`)
	want("the second engine withdrawn", "", off)
	exec(`UPDATE vpn_node_engines SET ipv4_subnet = '10.200.0.0/24' WHERE node_id = $1 AND engine_id = 'default'`)
	want("a /24 inside the fleet range", FleetEngineSubnet, off)
	exec(`UPDATE vpn_node_engines SET ipv4_subnet = '10.200.0.0/16' WHERE node_id = $1 AND engine_id = 'default'`)

	// IPv6: none until it is enabled, then only the fleet range.
	exec(`UPDATE vpn_node_engines SET ipv6_subnet = 'fd12:3456:789a::/64' WHERE node_id = $1 AND engine_id = 'default'`)
	want("IPv6 subnet, IPv6 off", FleetEngineIPv6, off)
	on := FleetOptions{IPv6: true}
	want("IPv6 subnet, no IPv6 fleet pool", FleetEngineIPv6, on)
	if err := ipam.EnsureFleetPools(ctx, pool, netip.MustParsePrefix("fd12:3456:789a::/64")); err != nil {
		t.Fatal(err)
	}
	want("IPv6 fleet subnet, IPv6 on", "", on)
	want("IPv6 fleet subnet, IPv6 off", FleetEngineIPv6, off)
	exec(`UPDATE vpn_node_engines SET ipv6_subnet = NULL WHERE node_id = $1 AND engine_id = 'default'`)

	// No sync row; a live session peer.
	exec(`DELETE FROM vpn_node_sync WHERE node_id = $1`)
	want("left sync", FleetNotSynced, off)
	exec(`INSERT INTO vpn_node_sync (node_id) VALUES ($1)`)
	// A fresh sync row: eligible, but in its hold (security review S2).
	if st := state(); st.Ineligible(off) != "" || st.SyncHeld {
		t.Fatalf("just joined: %+v", st)
	}
	exec(`UPDATE vpn_node_sync SET created_at = now() - interval '11 minutes' WHERE node_id = $1`)
	if !state().SyncHeld {
		t.Fatal("in sync for 11 minutes: not held")
	}
	s := peerOn(t, pool, node, PeerRevoking, 2, 0)
	want("a revoking session peer", FleetHasSessionPeers, off)
	exec(`UPDATE vpn_peers SET status = 'revoked', revoked_at = now() WHERE id = $2 AND node_id = $1`, s)
	want("session peers gone", "", off)
	// Fleet installations do not count as session peers.
	installFleet(t, pool, node, newFleetDevice(t, pool), PeerActive, nil)
	want("with an installation", "", off)

	// Decommissioned nodes are left out of the list.
	exec(`UPDATE vpn_nodes SET admin_state = 'disabled', decommissioned_at = now(), decommission_reason = 'x' WHERE id = $1`)
	want("decommissioned", FleetDecommissioned, off)
	if all, err := FleetEligibleNodes(ctx, pool, off); err != nil || len(all) != 0 {
		t.Fatalf("eligible nodes after decommissioning: %+v %v", all, err)
	}
}

// TestProbePeerOnFleetNode: a fleet engine has no pool; its probe peer at
// the fleet probe address 10.200.255.254 belongs in the node's desired
// state (snapshots and the digest keep it, so no sync removes it), also on
// a converted node that kept an older pool; a probe peer at another
// address does not. A pool that equals its engine's subnet keeps the pool
// path.
func TestProbePeerOnFleetNode(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	if got := ipam.ProbeAddress(ipam.FleetIPv4); got.String() != "10.200.255.254" {
		t.Fatalf("fleet probe address %s", got)
	}
	node := fleetNode(t, pool)
	probe := func(node uuid.UUID, addr string) *ProbePeer {
		t.Helper()
		p := &ProbePeer{ID: uuid.Must(uuid.NewV7()), NodeID: node, EngineID: DefaultEngineID, PublicKey: bytes.Repeat([]byte{3}, 32),
			PrivateKeySealed: bytes.Repeat([]byte{1}, 60), Address: netip.MustParsePrefix(addr)}
		if _, err := ReplaceProbePeer(ctx, pool, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	desired := func(node uuid.UUID) []uuid.UUID {
		t.Helper()
		ps, err := desiredProbePeers(ctx, pool, node)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uuid.UUID
		for _, p := range ps {
			ids = append(ids, p.ID)
		}
		return ids
	}
	good := probe(node, "10.200.255.254/32")
	if got := desired(node); len(got) != 1 || got[0] != good.ID {
		t.Fatalf("fleet node probe peers %v", got)
	}
	seal(t, pool, node)
	snap, err := BuildSnapshot(ctx, pool, node)
	if err != nil || len(snap.Chunks[0].Upserts) != 1 || snap.Chunks[0].Upserts[0].GetPeerId() != good.ID.String() {
		t.Fatalf("snapshot of a fleet node: %+v %v", snap, err)
	}
	if dg, err := NodeDigest(ctx, pool, node); err != nil || dg.Count != 1 {
		t.Fatalf("digest of a fleet node: %+v %v", dg, err)
	}
	// A converted node keeps an older pool inside the fleet range.
	if _, err := pool.Exec(ctx, `INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.200.3.0/24')`, node); err != nil {
		t.Fatal(err)
	}
	if got := desired(node); len(got) != 1 || got[0] != good.ID {
		t.Fatalf("with an older pool: %v", got)
	}
	// The older pool's probe address does not belong.
	bad := probe(node, "10.200.3.254/32")
	if got := desired(node); len(got) != 0 {
		t.Fatalf("a probe peer at %s belongs: %v", bad.Address, got)
	}

	// An engine whose pool equals its subnet: the pool path, unchanged.
	plain := mailboxNode(t, pool, false)
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
		VALUES ($1, 'amneziawg', decode(repeat('ab', 32), 'hex'), 51820, '10.8.0.0/24', '{}')`, plain); err != nil {
		t.Fatal(err)
	}
	newPeerInput(t, pool, plain, 2) // the pool 10.8.0.0/24
	pp := probe(plain, "10.8.0.254/32")
	if got := desired(plain); len(got) != 1 || got[0] != pp.ID {
		t.Fatalf("pool node probe peers %v", got)
	}
	probe(plain, "10.200.255.254/32")
	if got := desired(plain); len(got) != 0 {
		t.Fatalf("a pool node took the fleet probe address: %v", got)
	}
}
