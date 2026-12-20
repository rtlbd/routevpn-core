package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// Integration tests of the node change log (changes.go); they skip without
// ROUTEVPN_TEST_DATABASE_URL.

// syncOn gives the node a vpn_node_sync row: it now syncs by revision.
func syncOn(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID) uuid.UUID {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO vpn_node_sync (node_id) VALUES ($1)`, nodeID); err != nil {
		t.Fatal(err)
	}
	return nodeID
}

type changeRow struct {
	Peer     uuid.UUID
	Gen      int64
	Kind     string
	Priority int16
	Revision *int64
}

// nodeChanges returns the node's change rows in id order.
func nodeChanges(t *testing.T, db *pgxpool.Pool, nodeID uuid.UUID) []changeRow {
	t.Helper()
	rows, err := db.Query(context.Background(), `SELECT peer_id, generation, kind, priority, revision
		FROM vpn_node_changes WHERE node_id = $1 ORDER BY id`, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (changeRow, error) {
		var c changeRow
		err := r.Scan(&c.Peer, &c.Gen, &c.Kind, &c.Priority, &c.Revision)
		return c, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func countChanges(t *testing.T, db *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(), `SELECT count(*) FROM vpn_node_changes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// newPeerInput creates a user, a device and its key, and the node's IPv4
// pool, and describes a peer for CreatePeer at 10.8.0.host.
func newPeerInput(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID, host int) NewPeer {
	t.Helper()
	ctx := context.Background()
	n := NewPeer{NodeID: nodeID, Address: netip.MustParsePrefix(fmt.Sprintf("10.8.0.%d/32", host))}
	if err := pool.QueryRow(ctx, `
		INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.8.0.0/24')
		ON CONFLICT (node_id, engine_id, family) DO UPDATE SET cidr = EXCLUDED.cidr RETURNING id`, nodeID).Scan(&n.PoolID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($1) || md5($1), 'hex') FROM d RETURNING id, device_id)
		SELECT d.user_id, d.id, k.id FROM d JOIN k ON k.device_id = d.id`, uuid.NewString()+"@example.com").
		Scan(&n.UserID, &n.DeviceID, &n.DeviceKeyID); err != nil {
		t.Fatal(err)
	}
	return n
}

func inTx(t *testing.T, pool *pgxpool.Pool, f func(tx pgx.Tx) error) {
	t.Helper()
	if err := pgx.BeginFunc(context.Background(), pool, f); err != nil {
		t.Fatal(err)
	}
}

func TestRevokePriority(t *testing.T) {
	for reason, want := range map[string]int16{
		ReasonDeviceRevoked: 1, ReasonKeyRotated: 1, ReasonSubscriptionSuspended: 1, ReasonSubscriptionEnded: 1,
		ReasonAccountSuspended: 1, ReasonAccountDeleted: 1, ReasonBandwidthExceeded: 1, RevokeAdmin: 1, RevokeNodeDecommissioned: 1,
		RevokeMoved: 0, RevokeIdle: 0, RevokeDisconnected: 0, "unknown": 0,
	} {
		if got := RevokePriority(reason); got != want {
			t.Errorf("%s: priority %d, want %d", reason, got, want)
		}
	}
	// Every outbox reason is enforcement.
	for reason := range validReasons {
		if RevokePriority(reason) != PriorityEnforcement {
			t.Errorf("outbox reason %s is not enforcement", reason)
		}
	}
}

// TestChangeLogCreateAndRevoke: CreatePeer and RequestRevoke write exactly
// one pending row per change on a node that syncs by revision, with the
// kind, generation and priority of the change, and none on a node that
// does not. A revocation of a peer that is no longer live writes nothing.
func TestChangeLogCreateAndRevoke(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	synced := syncOn(t, pool, mailboxNode(t, pool, false))
	plain := mailboxNode(t, pool, false)

	// D1: create.
	var created, plainPeer *Peer
	inTx(t, pool, func(tx pgx.Tx) error {
		var err error
		if created, err = CreatePeer(ctx, tx, newPeerInput(t, pool, synced, 2)); err != nil {
			return err
		}
		plainPeer, err = CreatePeer(ctx, tx, newPeerInput(t, pool, plain, 2))
		return err
	})
	got := nodeChanges(t, pool, synced)
	if len(got) != 1 || got[0] != (changeRow{Peer: created.ID, Gen: 1, Kind: ChangeUpsert, Priority: 0}) {
		t.Fatalf("create: %+v", got)
	}

	// D2: revoke, for every reason.
	reasons := []string{ReasonDeviceRevoked, ReasonKeyRotated, ReasonSubscriptionSuspended, ReasonSubscriptionEnded,
		ReasonAccountSuspended, ReasonAccountDeleted, ReasonBandwidthExceeded, RevokeAdmin, RevokeMoved, RevokeIdle, RevokeDisconnected}
	want := got
	for i, reason := range reasons {
		id := peerOn(t, pool, synced, PeerActive, 10+i, 0)
		var ok bool
		inTx(t, pool, func(tx pgx.Tx) (err error) {
			ok, err = RequestRevoke(ctx, tx, id, reason)
			return err
		})
		if !ok {
			t.Fatalf("%s: not revoked", reason)
		}
		want = append(want, changeRow{Peer: id, Gen: 2, Kind: ChangeRemove, Priority: RevokePriority(reason)})
	}
	// A provisioning peer (the one created above) is revoked at generation 2 too.
	inTx(t, pool, func(tx pgx.Tx) error {
		_, err := RequestRevoke(ctx, tx, created.ID, RevokeMoved)
		return err
	})
	want = append(want, changeRow{Peer: created.ID, Gen: 2, Kind: ChangeRemove, Priority: 0})
	got = nodeChanges(t, pool, synced)
	if len(got) != len(want) {
		t.Fatalf("rows: %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d: %+v, want %+v", i, got[i], want[i])
		}
	}

	// Already revoking, revoked or failed: nothing.
	before := countChanges(t, pool)
	revoked := peerOn(t, pool, synced, PeerRevoked, 100, 0)
	for _, id := range []uuid.UUID{created.ID, revoked} {
		var ok bool
		inTx(t, pool, func(tx pgx.Tx) (err error) {
			ok, err = RequestRevoke(ctx, tx, id, RevokeAdmin)
			return err
		})
		if ok {
			t.Errorf("peer %s revoked again", id)
		}
	}
	if n := countChanges(t, pool); n != before {
		t.Errorf("a revocation of a peer that is not live wrote %d rows", n-before)
	}

	// A node without a sync row gets nothing, for either change.
	inTx(t, pool, func(tx pgx.Tx) error {
		_, err := RequestRevoke(ctx, tx, plainPeer.ID, RevokeAdmin)
		return err
	})
	if rows := nodeChanges(t, pool, plain); len(rows) != 0 {
		t.Fatalf("node without sync row: %+v", rows)
	}
}

// TestChangeLogOutboxAndIdleSweep: the revocation outbox and the idle
// sweep, which revoke through RequestRevoke in transactions that touch
// several peers, record their removals with the reason's priority.
func TestChangeLogOutboxAndIdleSweep(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	p, err := NewProvisioner(pool, &readyAgent{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}

	synced := syncOn(t, pool, mailboxNode(t, pool, false))
	id := peerOn(t, pool, synced, PeerActive, 2, 0)
	peer, err := GetPeer(ctx, pool, id, false)
	if err != nil {
		t.Fatal(err)
	}
	runJob(t, ctx, p, KindRevokePeers, RevokePeers{DeviceID: &peer.DeviceID, Reason: ReasonSubscriptionSuspended,
		RequestedAt: time.Now().Add(time.Hour)})
	if got := nodeChanges(t, pool, synced); len(got) != 1 || got[0] != (changeRow{Peer: id, Gen: 2, Kind: ChangeRemove, Priority: 1}) {
		t.Fatalf("outbox: %+v", got)
	}

	idleNode := syncOn(t, pool, statusNode(t, pool, reporting))
	idle := peerOn(t, pool, idleNode, PeerActive, 2, 2*sweepTTL)
	if n, err := SweepIdlePeers(ctx, pool, sweepTTL); err != nil || n != 1 {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	if got := nodeChanges(t, pool, idleNode); len(got) != 1 || got[0] != (changeRow{Peer: idle, Gen: 2, Kind: ChangeRemove, Priority: 0}) {
		t.Fatalf("idle sweep: %+v", got)
	}
}

// TestChangeLogRetireNodePeers: a decommission writes one removal per peer
// that was provisioning or active, at its new generation, with priority 1,
// in one statement; a revoking peer (its removal is in the log already)
// and a finished one get none. A node without a sync row gets nothing.
func TestChangeLogRetireNodePeers(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	for _, synced := range []bool{true, false} {
		node := mailboxNode(t, pool, false)
		if synced {
			syncOn(t, pool, node)
		}
		prov := peerOn(t, pool, node, PeerProvisioning, 2, 0)
		act := peerOn(t, pool, node, PeerActive, 3, 0)
		peerOn(t, pool, node, PeerRevoking, 4, 0)
		peerOn(t, pool, node, PeerRevoked, 5, 0)
		var retired RetiredPeers
		inTx(t, pool, func(tx pgx.Tx) (err error) {
			retired, err = RetireNodePeers(ctx, tx, node)
			return err
		})
		if retired.Total() != 3 {
			t.Fatalf("retired: %+v", retired)
		}
		got := nodeChanges(t, pool, node)
		if !synced {
			if len(got) != 0 {
				t.Fatalf("node without sync row: %+v", got)
			}
			continue
		}
		want := map[uuid.UUID]changeRow{
			prov: {Peer: prov, Gen: 2, Kind: ChangeRemove, Priority: 1},
			act:  {Peer: act, Gen: 2, Kind: ChangeRemove, Priority: 1},
		}
		if len(got) != len(want) {
			t.Fatalf("rows: %+v", got)
		}
		for _, c := range got {
			if c != want[c.Peer] {
				t.Errorf("row %+v, want %+v", c, want[c.Peer])
			}
		}
		// In peer id order.
		if got[0].Peer.String() > got[1].Peer.String() {
			t.Errorf("rows not in peer id order: %+v", got)
		}
	}
}

// TestChangeLogSavepointRollback: rows written inside a savepoint that is
// rolled back (vpn.Service.placeOn failing over to another node) go with
// it; the rest of the transaction keeps its own.
func TestChangeLogSavepointRollback(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	synced := syncOn(t, pool, mailboxNode(t, pool, false))
	active := peerOn(t, pool, synced, PeerActive, 2, 0)
	var kept *Peer
	inTx(t, pool, func(tx pgx.Tx) error {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := CreatePeer(ctx, sp, newPeerInput(t, pool, synced, 3)); err != nil {
			return err
		}
		if ok, err := RequestRevoke(ctx, sp, active, RevokeMoved); err != nil || !ok {
			return fmt.Errorf("revoke (revoked %t): %w", ok, err)
		}
		if err := sp.Rollback(ctx); err != nil {
			return err
		}
		kept, err = CreatePeer(ctx, tx, newPeerInput(t, pool, synced, 4))
		return err
	})
	got := nodeChanges(t, pool, synced)
	if len(got) != 1 || got[0].Peer != kept.ID || got[0].Kind != ChangeUpsert {
		t.Fatalf("rows after the rolled-back savepoint: %+v", got)
	}
	if peerStatus(t, pool, active) != PeerActive {
		t.Fatal("the rolled-back revocation stuck")
	}
}

// provisionJob is the first attempt of the peer's vpn.provision_peer job
// at generation 1.
func provisionJob(t *testing.T, peerID uuid.UUID) *queue.Job {
	t.Helper()
	raw, err := json.Marshal(peerJob{peerID, 1})
	if err != nil {
		t.Fatal(err)
	}
	return &queue.Job{ID: uuid.New(), Kind: KindProvisionPeer, Payload: raw, Attempt: 1, MaxAttempts: 30}
}

// applyingAgent applies EnsurePeer (like readyAgent) and RevokePeer.
type applyingAgent struct{ readyAgent }

func (a *applyingAgent) Execute(ctx context.Context, nodeID uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	if msg.GetRevokePeer() != nil {
		return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_OK,
			Result: &agentv1.CommandResult_RevokePeer{RevokePeer: &agentv1.RevokePeerResult{Removed: true}}}, nil
	}
	return a.readyAgent.Execute(ctx, nodeID, kind, msg)
}

// failingAgent answers every command with status.
type failingAgent struct{ status agentv1.CommandStatus }

func (a failingAgent) Execute(context.Context, uuid.UUID, string, *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	return &agentv1.CommandResult{Status: a.status, Message: "no"}, nil
}

// TestChangeLogBookkeepingWritesNothing: status bookkeeping that does not
// change what the node should have writes no row: activation, the
// confirmed revocation, a recorded error, a failed peer and the idle
// clocks.
func TestChangeLogBookkeepingWritesNothing(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	synced := syncOn(t, pool, mailboxNode(t, pool, true))
	prov, err := NewProvisioner(pool, &applyingAgent{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var peer *Peer
	inTx(t, pool, func(tx pgx.Tx) (err error) {
		peer, err = CreatePeer(ctx, tx, newPeerInput(t, pool, synced, 2))
		return err
	})
	expect := func(step string, n int) {
		t.Helper()
		if got := countChanges(t, pool); got != n {
			t.Fatalf("%s: %d rows, want %d", step, got, n)
		}
	}
	expect("create", 1)
	runJob(t, ctx, prov, KindProvisionPeer, peerJob{peer.ID, 1})
	if peerStatus(t, pool, peer.ID) != PeerActive {
		t.Fatal("not activated")
	}
	expect("activation", 1)

	// Idle clocks: a connect's touch and a restart after a reporting gap.
	inTx(t, pool, func(tx pgx.Tx) error {
		if err := TouchPeer(ctx, tx, peer.ID); err != nil {
			return err
		}
		ids, err := LockIdleClocks(ctx, tx, synced)
		if err != nil {
			return err
		}
		_, err = RestartIdleClocks(ctx, tx, ids)
		return err
	})
	expect("idle clocks", 1)

	inTx(t, pool, func(tx pgx.Tx) error {
		_, err := RequestRevoke(ctx, tx, peer.ID, RevokeAdmin)
		return err
	})
	expect("revoke", 2)
	runJob(t, ctx, prov, KindRevokePeer, peerJob{peer.ID, 2})
	if peerStatus(t, pool, peer.ID) != PeerRevoked {
		t.Fatal("not revoked")
	}
	expect("confirmed revocation", 2)

	// A command that fails is recorded on the peer (noteError); one the
	// Agent rejects fails the peer (markFailed). Neither is a change.
	var failed *Peer
	inTx(t, pool, func(tx pgx.Tx) (err error) {
		failed, err = CreatePeer(ctx, tx, newPeerInput(t, pool, synced, 3))
		return err
	})
	expect("second create", 3)
	retry, err := NewProvisioner(pool, failingAgent{agentv1.CommandStatus_COMMAND_STATUS_UNAVAILABLE}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := retry.Handle(ctx, provisionJob(t, failed.ID)); err == nil {
		t.Fatal("a failed command succeeded")
	}
	if p, err := GetPeer(ctx, pool, failed.ID, false); err != nil || p.LastError == nil {
		t.Fatalf("error not recorded: %+v %v", p, err)
	}
	expect("recorded error", 3)
	reject, err := NewProvisioner(pool, failingAgent{agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = reject.Handle(ctx, provisionJob(t, failed.ID)) // permanent failure, asserted below
	if peerStatus(t, pool, failed.ID) != PeerFailed {
		t.Fatal("not failed")
	}
	expect("failed peer", 3)
}

// TestSealChanges: revisions are contiguous from desired_revision+1 in id
// order, desired_revision moves on by the count, a second call seals
// nothing, and a node without a sync row is refused.
func TestSealChanges(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, false))
	other := syncOn(t, pool, mailboxNode(t, pool, false))
	plain := mailboxNode(t, pool, false)
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET desired_revision = 7, durable_revision = 7 WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	write := func(nodeID uuid.UUID, n int) {
		t.Helper()
		inTx(t, pool, func(tx pgx.Tx) error {
			for range n {
				if err := writeChange(ctx, tx, nodeID, uuid.New(), 1, ChangeUpsert, PriorityNormal); err != nil {
					return err
				}
			}
			return nil
		})
	}
	seal := func(nodeID uuid.UUID) (from, to int64, err error) {
		t.Helper()
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) (err error) {
			from, to, err = SealChanges(ctx, tx, nodeID)
			return err
		})
		return from, to, err
	}
	desired := func(nodeID uuid.UUID) int64 {
		t.Helper()
		var d int64
		if err := pool.QueryRow(ctx, `SELECT desired_revision FROM vpn_node_sync WHERE node_id = $1`, nodeID).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}

	write(node, 3)
	write(other, 2)
	write(node, 2)
	if from, to, err := seal(node); err != nil || from != 8 || to != 12 {
		t.Fatalf("seal: %d..%d, %v", from, to, err)
	}
	rows := nodeChanges(t, pool, node)
	for i, c := range rows {
		if c.Revision == nil || *c.Revision != int64(8+i) {
			t.Errorf("row %d: revision %v, want %d", i, c.Revision, 8+i)
		}
	}
	var unsealed int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_node_changes WHERE node_id = $1 AND (revision IS NULL OR sealed_at IS NULL)`, node).
		Scan(&unsealed); err != nil || unsealed != 0 {
		t.Fatalf("unsealed rows: %d %v", unsealed, err)
	}
	if d := desired(node); d != 12 {
		t.Fatalf("desired_revision %d, want 12", d)
	}
	// The other node's rows are its own business.
	if rows := nodeChanges(t, pool, other); len(rows) != 2 || rows[0].Revision != nil || desired(other) != 0 {
		t.Fatalf("other node touched: %+v", rows)
	}
	// Idempotent: nothing pending, nothing sealed, nothing moved.
	if from, to, err := seal(node); err != nil || from != 13 || to != 12 || desired(node) != 12 {
		t.Fatalf("second seal: %d..%d, %v", from, to, err)
	}
	if _, _, err := seal(plain); !errors.Is(err, ErrNodeNotSynced) {
		t.Fatalf("node without sync row: %v", err)
	}
	if from, to, err := seal(other); err != nil || from != 1 || to != 2 {
		t.Fatalf("other node: %d..%d, %v", from, to, err)
	}

	// A backlog larger than one batch is sealed in batches, gap-free.
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind)
		SELECT $1, gen_random_uuid(), 1, 'remove' FROM generate_series(1, $2)`, node, MaxSealBatch+5); err != nil {
		t.Fatal(err)
	}
	if from, to, err := seal(node); err != nil || from != 13 || to != 12+MaxSealBatch {
		t.Fatalf("first batch: %d..%d, %v", from, to, err)
	}
	if from, to, err := seal(node); err != nil || from != 13+MaxSealBatch || to != 17+MaxSealBatch {
		t.Fatalf("second batch: %d..%d, %v", from, to, err)
	}
	assertGapFree(t, pool, node, 17+MaxSealBatch, true)
}

// assertGapFree checks that the node's rows are all sealed, that their
// revisions are distinct and contiguous up to desired_revision, which is
// desired, and, with idOrder, that they follow the row ids. Rows sealed in
// one call always follow their ids; across calls a writer that committed
// late (with a lower id) is sealed by a later call, after rows with higher
// ids, so concurrent tests check contiguity only.
func assertGapFree(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID, desired int64, idOrder bool) {
	t.Helper()
	var n, distinct, minRev, maxRev, d int64
	var sealed, ordered bool
	if err := pool.QueryRow(context.Background(), `
		SELECT count(*), count(DISTINCT revision), COALESCE(min(revision), 0), COALESCE(max(revision), 0),
		       (SELECT desired_revision FROM vpn_node_sync WHERE node_id = $1),
		       bool_and(revision IS NOT NULL), COALESCE(bool_and(prev IS NULL OR revision = prev + 1), true)
		FROM (SELECT revision, lag(revision) OVER (ORDER BY id) AS prev FROM vpn_node_changes WHERE node_id = $1) r`, nodeID).
		Scan(&n, &distinct, &minRev, &maxRev, &d, &sealed, &ordered); err != nil {
		t.Fatal(err)
	}
	if !sealed || d != desired || maxRev != desired || distinct != n || maxRev-minRev+1 != n || (idOrder && !ordered) {
		t.Fatalf("revisions: %d rows (%d distinct), %d..%d, all sealed %t, desired %d (want %d), in id order %t",
			n, distinct, minRev, maxRev, sealed, d, desired, ordered)
	}
}

// waitForLockWait polls until a backend waits on a lock.
func waitForLockWait(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no backend waits on a lock")
}

// TestSealChangesConcurrently: a writer is never blocked by a sealer that
// holds the node's sync row; a second sealer waits for the first and
// continues where it stopped; many writers and two sealers on separate
// connections never assign a revision twice or leave a gap.
func TestSealChangesConcurrently(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, false))
	write := func(ctx context.Context, n int) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			for range n {
				if err := writeChange(ctx, tx, node, uuid.New(), 1, ChangeRemove, PriorityEnforcement); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err := write(ctx, 3); err != nil {
		t.Fatal(err)
	}

	txA, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = txA.Rollback(ctx) }() // after Commit a no-op
	if from, to, err := SealChanges(ctx, txA, node); err != nil || from != 1 || to != 3 {
		t.Fatalf("sealer A: %d..%d, %v", from, to, err)
	}
	// A writer commits while A holds the sync row: it takes no lock on it.
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if err := write(wctx, 2); err != nil {
		cancel()
		t.Fatalf("a writer waited for the sealer: %v", err)
	}
	cancel()
	type result struct {
		from, to int64
		err      error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) (err error) {
			r.from, r.to, err = SealChanges(ctx, tx, node)
			return err
		})
		done <- r
	}()
	waitForLockWait(t, pool) // B waits for A's row lock
	if err := txA.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || r.from != 4 || r.to != 5 {
		t.Fatalf("sealer B: %d..%d, %v", r.from, r.to, r.err)
	}
	assertGapFree(t, pool, node, 5, true)

	// Stress: four writers and two sealers.
	const writers, perWriter = 4, 50
	var wg sync.WaitGroup
	errs := make(chan error, writers+2)
	stop := make(chan struct{})
	for range writers {
		wg.Go(func() {
			for range perWriter {
				if err := write(ctx, 1); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	var sealers sync.WaitGroup
	for range 2 {
		sealers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
					_, _, err := SealChanges(ctx, tx, node)
					return err
				}); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	sealers.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	// What the sealers left pending is sealed now.
	inTx(t, pool, func(tx pgx.Tx) error {
		_, _, err := SealChanges(ctx, tx, node)
		return err
	})
	assertGapFree(t, pool, node, 5+writers*perWriter, false)
}

// TestChangeLogTwoNodesNoDeadlock: two transactions that revoke peers on
// two sync nodes in opposite order both commit. With the plan's original
// writer (a row lock on vpn_node_sync per change) they would deadlock.
func TestChangeLogTwoNodesNoDeadlock(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	n1 := syncOn(t, pool, mailboxNode(t, pool, false))
	n2 := syncOn(t, pool, mailboxNode(t, pool, false))
	a1, a2 := peerOn(t, pool, n1, PeerActive, 2, 0), peerOn(t, pool, n1, PeerActive, 3, 0)
	b1, b2 := peerOn(t, pool, n2, PeerActive, 2, 0), peerOn(t, pool, n2, PeerActive, 3, 0)

	// Both transactions write their first change before either writes its
	// second.
	var first sync.WaitGroup
	first.Add(2)
	run := func(x, y uuid.UUID) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := RequestRevoke(ctx, tx, x, RevokeMoved); err != nil {
				first.Done()
				return err
			}
			first.Done()
			first.Wait()
			_, err := RequestRevoke(ctx, tx, y, RevokeMoved)
			return err
		})
	}
	errs := make(chan error, 2)
	go func() { errs <- run(a1, b1) }() // node 1, then node 2
	go func() { errs <- run(b2, a2) }() // node 2, then node 1
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("a transaction failed: %v", err)
		}
	}
	if len(nodeChanges(t, pool, n1)) != 2 || len(nodeChanges(t, pool, n2)) != 2 {
		t.Fatalf("rows: %d and %d", len(nodeChanges(t, pool, n1)), len(nodeChanges(t, pool, n2)))
	}
	// And both nodes seal independently.
	for _, n := range []uuid.UUID{n1, n2} {
		inTx(t, pool, func(tx pgx.Tx) error {
			_, _, err := SealChanges(ctx, tx, n)
			return err
		})
		assertGapFree(t, pool, n, 2, true)
	}
}
