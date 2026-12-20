package provisioning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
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
)

// Tests of revision sync (sync.go). DecideSync and the snapshot ID are
// pure; the rest are integration tests and skip without
// ROUTEVPN_TEST_DATABASE_URL.

const testGW = "gw-1" // mailboxNode(connected) names this gateway

func TestDecideSync(t *testing.T) {
	self := uuid.New()
	store := uuid.New()
	now := time.Now()
	admin := SyncReasonAdmin
	base := SyncRow{NodeID: self, DesiredRevision: 100, DurableRevision: 40, StoreID: &store}
	rep := func(d uint64) SyncReport {
		return SyncReport{NodeID: self.String(), StoreID: store.String(), Durable: d}
	}
	for _, tc := range []struct {
		name     string
		row      SyncRow
		created  bool
		rep      SyncReport
		retained bool
		want     SyncDecision
	}{
		{"new row", base, true, rep(40), true, SyncDecision{Snapshot: true, Reason: SyncReasonCursorUnknown}},
		{"cursor 0", base, false, rep(0), true, SyncDecision{Snapshot: true, Reason: SyncReasonCursorUnknown}},
		{"above int64", base, false, rep(math.MaxInt64 + 1), true, SyncDecision{Snapshot: true, Reason: SyncReasonNodeMismatch}},
		{"store changed", base, false, SyncReport{NodeID: self.String(), StoreID: uuid.NewString(), Durable: 40}, true,
			SyncDecision{Snapshot: true, Reason: SyncReasonCursorRegressed}},
		{"store missing", base, false, SyncReport{NodeID: self.String(), Durable: 40}, true,
			SyncDecision{Snapshot: true, Reason: SyncReasonCursorRegressed}},
		{"no store recorded yet", SyncRow{NodeID: self, DesiredRevision: 100, DurableRevision: 40}, false,
			SyncReport{NodeID: self.String(), StoreID: uuid.NewString(), Durable: 40}, true, SyncDecision{Cursor: 40}},
		{"regressed", base, false, rep(39), true, SyncDecision{Snapshot: true, Reason: SyncReasonCursorRegressed}},
		{"above desired", base, false, rep(101), true, SyncDecision{Snapshot: true, Reason: SyncReasonNodeMismatch}},
		{"pruned", base, false, rep(40), false, SyncDecision{Snapshot: true, Reason: SyncReasonCursorPruned}},
		{"full requested", func() SyncRow { r := base; r.FullRequestedAt, r.FullRequestedReason = &now, &admin; return r }(), false,
			rep(40), true, SyncDecision{Snapshot: true, Reason: SyncReasonAdmin, Requested: true, Cursor: 40}},
		{"full requested, lost ack", func() SyncRow { r := base; r.FullRequestedAt, r.FullRequestedReason = &now, &admin; return r }(), false,
			rep(60), true, SyncDecision{Snapshot: true, Reason: SyncReasonAdmin, Requested: true, Cursor: 60, AdoptDurable: true}},
		{"delta", base, false, rep(40), true, SyncDecision{Cursor: 40}},
		{"lost ack", base, false, rep(70), true, SyncDecision{Cursor: 70, AdoptDurable: true}},
		{"current", base, false, rep(100), true, SyncDecision{Cursor: 100, AdoptDurable: true}},
		{"ack below durable", base, false, SyncReport{Durable: 10, FromAck: true}, true,
			SyncDecision{Snapshot: true, Reason: SyncReasonCursorRegressed}},
		{"ack lost", base, false, SyncReport{Durable: 50, FromAck: true}, true, SyncDecision{Cursor: 50, AdoptDurable: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := tc.row
			if got := DecideSync(&row, tc.created, tc.rep, tc.retained); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSnapshotIDs(t *testing.T) {
	a := &Snapshot{Fingerprint: sha256.Sum256([]byte("a"))}
	b := &Snapshot{Fingerprint: sha256.Sum256([]byte("b"))}
	id1, err := NewSnapshotID(a)
	if err != nil {
		t.Fatal(err)
	}
	id2, _ := NewSnapshotID(a)
	if id1 == id2 {
		t.Fatal("two snapshots got one ID")
	}
	if id1.Version() != 8 || id1.Variant() != uuid.RFC4122 {
		t.Fatalf("version %d variant %v", id1.Version(), id1.Variant())
	}
	if !SnapshotMatches(id1, a) || !SnapshotMatches(id2, a) || SnapshotMatches(id1, b) || SnapshotMatches(uuid.New(), a) {
		t.Fatal("fingerprint match")
	}
}

func TestDigestDefinition(t *testing.T) {
	if Digest(nil, nil) != sha256.Sum256(nil) {
		t.Fatal("empty set")
	}
	a := uuid.MustParse("0b9c6f1e-0000-7000-8000-000000000002")
	b := uuid.MustParse("0b9c6f1e-0000-7000-8000-00000000000a")
	want := sha256.Sum256([]byte(a.String() + " 1\n" + b.String() + " 12\n"))
	if Digest([]uuid.UUID{b, a}, []int64{12, 1}) != want {
		t.Fatal("digest differs from the documented definition")
	}
	// The golden vector shared with the Agent (routevpn-agent store tests).
	got := Digest([]uuid.UUID{uuid.MustParse("00000000-0000-4000-8000-00000000000a")}, []int64{1})
	if hex.EncodeToString(got[:]) != "5dadf5d3eb4136a1502e067c4786f872b63b8c7fc212a611a22f4dfa60540475" {
		t.Fatalf("golden vector: %x", got)
	}
}

// eligible marks the node as reporting peersync.v1 with the awg backend.
func eligible(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE vpn_node_status SET capabilities = ARRAY['peers.v1', 'peersync.v1'],
		engine_backend = 'awg' WHERE node_id = $1`, nodeID); err != nil {
		t.Fatal(err)
	}
}

func syncRow(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID) *SyncRow {
	t.Helper()
	r, err := GetSyncRow(context.Background(), pool, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func seal(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID) {
	t.Helper()
	if _, err := SealPending(context.Background(), pool, nodeID); err != nil {
		t.Fatal(err)
	}
}

func createOn(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID, host int) *Peer {
	t.Helper()
	var p *Peer
	inTx(t, pool, func(tx pgx.Tx) (err error) {
		p, err = CreatePeer(context.Background(), tx, newPeerInput(t, pool, nodeID, host))
		return err
	})
	return p
}

func revoke(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, reason string) {
	t.Helper()
	inTx(t, pool, func(tx pgx.Tx) error {
		_, err := RequestRevoke(context.Background(), tx, id, reason)
		return err
	})
}

// TestJoinSync: a node joins only with peersync.v1 and the awg backend,
// only through the gateway that holds its stream, and not once it is
// decommissioned; joining expires its pending mailbox peer commands and is
// idempotent.
func TestJoinSync(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)

	// Negative: no capability, then the capability without awg.
	if _, _, err := JoinSync(ctx, pool, testGW, node); !errors.Is(err, ErrSyncNotEligible) {
		t.Fatalf("without peersync.v1: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET capabilities = ARRAY['peersync.v1'], engine_backend = 'xui' WHERE node_id = $1`,
		node); err != nil {
		t.Fatal(err)
	}
	if _, _, err := JoinSync(ctx, pool, testGW, node); !errors.Is(err, ErrSyncNotEligible) {
		t.Fatalf("with the xui backend: %v", err)
	}
	eligible(t, pool, node)
	if _, _, err := JoinSync(ctx, pool, "gw-other", node); !errors.Is(err, ErrNotStreamOwner) {
		t.Fatalf("another gateway: %v", err)
	}
	if syncRow(t, pool, node) != nil {
		t.Fatal("a refused join wrote a row")
	}

	// Pending peer commands expire; other states stay.
	for _, st := range []string{"pending", "sent", "completed"} {
		if _, err := pool.Exec(ctx, `INSERT INTO agent_commands (id, node_id, kind, message, status, expires_at, sent_at, sent_by, completed_at, result_status, result)
			VALUES (gen_random_uuid(), $1, 'ensure_peer', '\x01', $2, now() + interval '20 seconds',
			        CASE WHEN $2 = 'pending' THEN NULL ELSE now() END, CASE WHEN $2 = 'pending' THEN NULL ELSE 'gw-1' END,
			        CASE WHEN $2 = 'completed' THEN now() END, CASE WHEN $2 = 'completed' THEN 'ok' END,
			        CASE WHEN $2 = 'completed' THEN '\x'::bytea END)`, node, st); err != nil {
			t.Fatal(err)
		}
	}
	row, created, err := JoinSync(ctx, pool, testGW, node)
	if err != nil || !created || row == nil || row.DesiredRevision != 1 {
		t.Fatalf("join: %+v %v %v", row, created, err)
	}
	var expired, sent int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'expired'), count(*) FILTER (WHERE status = 'sent')
		FROM agent_commands WHERE node_id = $1`, node).Scan(&expired, &sent); err != nil || expired != 1 || sent != 1 {
		t.Fatalf("commands: expired %d sent %d %v", expired, sent, err)
	}
	if _, created, err := JoinSync(ctx, pool, testGW, node); err != nil || created {
		t.Fatalf("second join: %v %v", created, err)
	}

	// A decommissioned node cannot join.
	other := mailboxNode(t, pool, true)
	eligible(t, pool, other)
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET admin_state = 'disabled', decommissioned_at = now(), decommission_reason = 'x'
		WHERE id = $1`, other); err != nil {
		t.Fatal(err)
	}
	if _, _, err := JoinSync(ctx, pool, testGW, other); !errors.Is(err, ErrNotStreamOwner) {
		t.Fatalf("decommissioned: %v", err)
	}
}

// TestLeaveSync: leaving deletes the sync row and the node's log and queues
// a reconciliation, only for the stream's gateway; a later join starts
// again without colliding with old revisions.
func TestLeaveSync(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	eligible(t, pool, node)
	if _, _, err := JoinSync(ctx, pool, testGW, node); err != nil {
		t.Fatal(err)
	}
	createOn(t, pool, node, 2)
	seal(t, pool, node)
	if _, err := LeaveSync(ctx, pool, "gw-other", node); !errors.Is(err, ErrNotStreamOwner) {
		t.Fatalf("another gateway: %v", err)
	}
	left, err := LeaveSync(ctx, pool, testGW, node)
	if err != nil || !left {
		t.Fatalf("leave: %v %v", left, err)
	}
	if syncRow(t, pool, node) != nil || len(nodeChanges(t, pool, node)) != 0 {
		t.Fatal("row or log left")
	}
	// One reconciliation, debounced: it runs at the end of its window.
	var jobs, debounced int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE run_at > now())
		FROM jobs WHERE kind = $1 AND payload->>'node_id' = $2 AND payload->>'reason' = $3`,
		KindReconcileNode, node.String(), ReconcileNodeAgentConnected).Scan(&jobs, &debounced); err != nil || jobs != 1 || debounced != 1 {
		t.Fatalf("reconcile jobs: %d (%d debounced) %v", jobs, debounced, err)
	}
	if left, err := LeaveSync(ctx, pool, testGW, node); err != nil || left {
		t.Fatalf("second leave: %v %v", left, err)
	}
	// Join again; a new change seals from 1 without a collision.
	if _, created, err := JoinSync(ctx, pool, testGW, node); err != nil || !created {
		t.Fatal(err)
	}
	createOn(t, pool, node, 3)
	seal(t, pool, node)
	if r := syncRow(t, pool, node); r.DesiredRevision != 2 {
		t.Fatalf("desired %d", r.DesiredRevision)
	}
}

// TestBuildDelta: a delta carries the node's changes only, upserts for live
// peers and removes at the current generation for the others, removes and
// priority for enforcement; it refuses a range the log no longer covers.
func TestBuildDelta(t *testing.T) {
	pool, url := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	a := syncOn(t, pool, mailboxNode(t, pool, true))
	b := syncOn(t, pool, mailboxNode(t, pool, true))
	p1 := createOn(t, pool, a, 2)
	p2 := createOn(t, pool, a, 3)
	createOn(t, pool, b, 2)
	seal(t, pool, a)
	seal(t, pool, b)

	d, err := BuildDelta(ctx, pool, a, 0)
	if err != nil || d == nil || d.From != 0 || d.To != 2 || len(d.Upserts) != 2 || len(d.Removes) != 0 || d.Priority != 0 {
		t.Fatalf("delta: %+v %v", d, err)
	}
	for _, u := range d.Upserts {
		if u.GetPeerId() != p1.ID.String() && u.GetPeerId() != p2.ID.String() {
			t.Fatalf("foreign peer %s", u.GetPeerId())
		}
		if u.GetGeneration() != 1 || len(u.GetPublicKey()) != 32 || len(u.GetAllowedIps()) != 1 {
			t.Fatalf("peer: %+v", u)
		}
	}
	if d, err := BuildDelta(ctx, pool, a, 2); err != nil || d != nil {
		t.Fatalf("nothing new: %+v %v", d, err)
	}

	// p1 moved (priority 0), then p2 revoked for enforcement.
	revoke(t, pool, p1.ID, RevokeMoved)
	revoke(t, pool, p2.ID, ReasonDeviceRevoked)
	seal(t, pool, a)
	d, err = BuildDelta(ctx, pool, a, 2)
	if err != nil || d.To != 4 || len(d.Upserts) != 0 || len(d.Removes) != 2 || d.Priority != 1 {
		t.Fatalf("removes: %+v %v", d, err)
	}
	for _, r := range d.Removes {
		if r.GetGeneration() != 2 {
			t.Fatalf("remove at %d", r.GetGeneration())
		}
	}
	// From 0 the state is the current one: both are removes now.
	if d, err := BuildDelta(ctx, pool, a, 0); err != nil || len(d.Upserts) != 0 || len(d.Removes) != 2 {
		t.Fatalf("from 0: %+v %v", d, err)
	}

	// A pruned revision makes the range unusable.
	if _, err := dbtest.OwnerPool(t, url).Exec(ctx, `DELETE FROM vpn_node_changes WHERE node_id = $1 AND revision = 3`, a); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildDelta(ctx, pool, a, 2); !errors.Is(err, ErrCursorPruned) {
		t.Fatalf("pruned: %v", err)
	}
	if d, err := BuildDelta(ctx, pool, a, 3); err != nil || d.To != 4 {
		t.Fatalf("after the gap: %+v %v", d, err)
	}
}

// TestDeltaUnderConcurrentCommits: changes committed while deltas are read
// are all delivered, in contiguous deltas, and nothing of another node is.
func TestDeltaUnderConcurrentCommits(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	other := syncOn(t, pool, mailboxNode(t, pool, true))
	var mu sync.Mutex
	created := map[string]bool{}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				host := 2 + w*20 + i
				// Inputs first: a transaction must not wait for a second
				// pool connection.
				in, inOther := newPeerInput(t, pool, node, host), newPeerInput(t, pool, other, host)
				var p *Peer
				if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) (err error) {
					p, err = CreatePeer(ctx, tx, in)
					if err != nil {
						return err
					}
					_, err = CreatePeer(ctx, tx, inOther)
					return err
				}); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				created[p.ID.String()] = true
				mu.Unlock()
			}
		}()
	}
	delivered := map[string]bool{}
	var cursor int64
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for finished := false; ; {
		select {
		case <-done:
			finished = true
		default:
		}
		seal(t, pool, node)
		d, err := BuildDelta(ctx, pool, node, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if d != nil {
			if d.From != cursor {
				t.Fatalf("delta from %d, cursor %d", d.From, cursor)
			}
			for _, u := range d.Upserts {
				delivered[u.GetPeerId()] = true
			}
			cursor = d.To
		}
		if finished && d == nil {
			break
		}
	}
	if len(created) != 40 || len(delivered) != len(created) {
		t.Fatalf("created %d delivered %d", len(created), len(delivered))
	}
	for id := range delivered {
		if !created[id] {
			t.Fatalf("delivered a peer of another node: %s", id)
		}
	}
}

// TestRecordDeltaAck: the durable cursor moves only contiguously, only up
// to the desired revision and only for the stream's gateway.
func TestRecordDeltaAck(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	for i := 0; i < 4; i++ {
		createOn(t, pool, node, 2+i)
	}
	seal(t, pool, node)
	if ok, err := RecordDeltaAck(ctx, pool, testGW, node, 1, 3); err != nil || ok {
		t.Fatalf("not contiguous: %v %v", ok, err)
	}
	if ok, err := RecordDeltaAck(ctx, pool, testGW, node, 0, 5); err != nil || ok {
		t.Fatalf("above desired: %v %v", ok, err)
	}
	if _, err := RecordDeltaAck(ctx, pool, "gw-other", node, 0, 2); !errors.Is(err, ErrNotStreamOwner) {
		t.Fatalf("another gateway: %v", err)
	}
	if ok, err := RecordDeltaAck(ctx, pool, testGW, node, 0, 2); err != nil || !ok {
		t.Fatalf("ack: %v %v", ok, err)
	}
	if ok, err := RecordDeltaAck(ctx, pool, testGW, node, 0, 2); err != nil || ok {
		t.Fatalf("replay: %v %v", ok, err)
	}
	if r := syncRow(t, pool, node); r.DurableRevision != 2 || r.SentRevision != 2 || r.LastAckAt == nil {
		t.Fatalf("row: %+v", r)
	}
	if ok, err := AdoptDurable(ctx, pool, testGW, node, 1); err != nil || ok {
		t.Fatalf("adopt lower: %v %v", ok, err)
	}
	if ok, err := AdoptDurable(ctx, pool, testGW, node, 4); err != nil || !ok {
		t.Fatalf("adopt: %v %v", ok, err)
	}
	if err := MarkSent(ctx, pool, "gw-other", node, 4); !errors.Is(err, ErrNotStreamOwner) {
		t.Fatalf("mark sent elsewhere: %v", err)
	}
}

// TestBuildSnapshot: a snapshot holds the live peers and the probe peers as
// upserts and the revoking peers as removes, in peer order; it is
// reproducible at its target; it refuses while unsealed changes are
// visible; an empty node is one empty chunk.
func TestBuildSnapshot(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	empty, err := BuildSnapshot(ctx, pool, node)
	if err != nil || len(empty.Chunks) != 1 || empty.Entries != 0 || empty.Target != 0 {
		t.Fatalf("empty: %+v %v", empty, err)
	}

	live := createOn(t, pool, node, 2)
	active := createOn(t, pool, node, 3)
	revoking := createOn(t, pool, node, 4)
	gone := createOn(t, pool, node, 5)
	revoke(t, pool, revoking.ID, ReasonSubscriptionEnded)
	revoke(t, pool, gone.ID, RevokeAdmin)
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'revoked', revoked_at = now() WHERE id = $1`, gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'active', activated_at = now(), applied_generation = 1 WHERE id = $1`,
		active.ID); err != nil {
		t.Fatal(err)
	}
	probe := &ProbePeer{ID: uuid.New(), NodeID: node, EngineID: DefaultEngineID, PublicKey: make([]byte, 32),
		PrivateKeySealed: make([]byte, 60), Address: netip.MustParsePrefix("10.8.0.254/32")}
	if _, err := ReplaceProbePeer(ctx, pool, probe); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildSnapshot(ctx, pool, node); !errors.Is(err, ErrPendingChanges) {
		t.Fatalf("pending: %v", err)
	}
	seal(t, pool, node)
	s1, err := BuildSnapshot(ctx, pool, node)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Target != syncRow(t, pool, node).DesiredRevision || len(s1.Chunks) != 1 || s1.Entries != 4 {
		t.Fatalf("snapshot: target %d chunks %d entries %d", s1.Target, len(s1.Chunks), s1.Entries)
	}
	ups := map[string]uint64{}
	var prev string
	for _, u := range s1.Chunks[0].Upserts {
		ups[u.GetPeerId()] = u.GetGeneration()
		if u.GetPeerId() < prev {
			t.Fatal("upserts out of order")
		}
		prev = u.GetPeerId()
	}
	if len(ups) != 3 || ups[live.ID.String()] != 1 || ups[active.ID.String()] != 1 || ups[probe.ID.String()] != 1 {
		t.Fatalf("upserts: %v", ups)
	}
	rm := s1.Chunks[0].Removes
	if len(rm) != 1 || rm[0].GetPeerId() != revoking.ID.String() || rm[0].GetGeneration() != 2 {
		t.Fatalf("removes: %v", rm)
	}
	// Bookkeeping without a change row (activation) keeps it identical.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'active', activated_at = now(), applied_generation = 1 WHERE id = $1`,
		live.ID); err != nil {
		t.Fatal(err)
	}
	s2, err := BuildSnapshot(ctx, pool, node)
	if err != nil || s2.Fingerprint != s1.Fingerprint || s2.Target != s1.Target {
		t.Fatalf("not reproducible: %v", err)
	}
	// A confirmed revocation changes the content: a new ID is needed.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'revoked', revoked_at = now() WHERE id = $1`, revoking.ID); err != nil {
		t.Fatal(err)
	}
	s3, err := BuildSnapshot(ctx, pool, node)
	if err != nil || s3.Fingerprint == s1.Fingerprint {
		t.Fatalf("content change not seen: %v", err)
	}
	id, _ := NewSnapshotID(s1)
	if SnapshotMatches(id, s3) || !SnapshotMatches(id, s2) {
		t.Fatal("snapshot ID reuse rule")
	}

	// The digest is over the upserts at the desired revision.
	dg, err := NodeDigest(ctx, pool, node)
	if err != nil || dg.Pending || dg.Count != 3 || dg.Revision != s3.Target {
		t.Fatalf("digest: %+v %v", dg, err)
	}
	if dg.Digest != Digest([]uuid.UUID{live.ID, active.ID, probe.ID}, []int64{1, 1, 1}) {
		t.Fatal("digest value")
	}
}

// TestResumeSync records the decision: a lost ack is adopted, a changed
// store forces a snapshot that survives a takeover, sent_revision restarts
// at the durable cursor, and a pruned log forces cursor_pruned.
func TestResumeSync(t *testing.T) {
	pool, url := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	eligible(t, pool, node)
	if _, _, err := JoinSync(ctx, pool, testGW, node); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		createOn(t, pool, node, 2+i)
	}
	seal(t, pool, node)
	store := uuid.New()
	rep := func(d uint64, st uuid.UUID) SyncReport {
		return SyncReport{NodeID: node.String(), StoreID: st.String(), Durable: d}
	}
	// New row: a snapshot (cursor_unknown); the store is recorded.
	dec, row, err := ResumeSync(ctx, pool, testGW, node, rep(0, store), true)
	if err != nil || !dec.Snapshot || dec.Reason != SyncReasonCursorUnknown || row.StoreID == nil || *row.StoreID != store ||
		row.FullRequestedReason == nil || *row.FullRequestedReason != SyncReasonCursorUnknown {
		t.Fatalf("new: %+v %+v %v", dec, row, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET full_requested_at = NULL, full_requested_reason = NULL, durable_revision = 2,
		sent_revision = 4 WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	// A lost ack: the Agent has 3; durable 2 -> 3, sent -> 3.
	dec, row, err = ResumeSync(ctx, pool, testGW, node, rep(3, store), false)
	if err != nil || dec.Snapshot || dec.Cursor != 3 || row.DurableRevision != 3 || row.SentRevision != 3 {
		t.Fatalf("lost ack: %+v %+v %v", dec, row, err)
	}
	// Another gateway may not resume.
	if _, _, err := ResumeSync(ctx, pool, "gw-other", node, rep(3, store), false); !errors.Is(err, ErrNotStreamOwner) {
		t.Fatalf("other gateway: %v", err)
	}
	// A report for another node (or none) is a contract violation: refused,
	// nothing recorded, no snapshot requested.
	for _, id := range []string{uuid.NewString(), ""} {
		foreign := SyncReport{NodeID: id, StoreID: uuid.NewString(), Durable: 99}
		if _, _, err := ResumeSync(ctx, pool, testGW, node, foreign, false); !errors.Is(err, ErrSyncForeignNode) {
			t.Fatalf("foreign node %q: %v", id, err)
		}
	}
	if r := syncRow(t, pool, node); r.FullRequestedAt != nil || r.StoreID == nil || *r.StoreID != store || r.DurableRevision != 3 {
		t.Fatalf("a foreign report changed the row: %+v", r)
	}
	// A store restored from an old copy: cursor_regressed, requested.
	dec, row, err = ResumeSync(ctx, pool, testGW, node, rep(1, store), false)
	if err != nil || dec.Reason != SyncReasonCursorRegressed || row.FullRequestedReason == nil {
		t.Fatalf("regressed: %+v %+v %v", dec, row, err)
	}
	// On the next stream (another gateway took over) the request stays.
	dec, _, err = ResumeSync(ctx, pool, testGW, node, rep(3, store), false)
	if err != nil || !dec.Snapshot || dec.Reason != SyncReasonCursorRegressed {
		t.Fatalf("request kept: %+v %v", dec, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET full_requested_at = NULL, full_requested_reason = NULL WHERE node_id = $1`,
		node); err != nil {
		t.Fatal(err)
	}
	// Revision 4 pruned: cursor_pruned (counted, not "revision 4 exists").
	owner := dbtest.OwnerPool(t, url)
	if _, err := owner.Exec(ctx, `DELETE FROM vpn_node_changes WHERE node_id = $1 AND revision = 4`, node); err != nil {
		t.Fatal(err)
	}
	if dec, _, err = ResumeSync(ctx, pool, testGW, node, rep(3, store), false); err != nil || dec.Reason != SyncReasonCursorPruned {
		t.Fatalf("pruned: %+v %v", dec, err)
	}
}

// TestSnapshotRecordingAndRequests: a finished snapshot moves the cursor,
// clears a request made before it was read and keeps a later one; Agent
// requests are rate-limited through the database.
func TestSnapshotRecordingAndRequests(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	createOn(t, pool, node, 2)
	seal(t, pool, node)
	if ok, err := RequestSnapshot(ctx, pool, testGW, node, SyncReasonAgentRequest, AgentRequestInterval); err != nil || !ok {
		t.Fatalf("request: %v %v", ok, err)
	}
	if ok, err := RequestSnapshot(ctx, pool, testGW, node, SyncReasonDigestMismatch, DigestRepairInterval); err != nil || ok {
		t.Fatalf("second request while one is pending: %v %v", ok, err)
	}
	snap, err := BuildSnapshot(ctx, pool, node)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := NewSnapshotID(snap)
	// The first snapshot of the row is never held back.
	if wait, err := SnapshotWait(ctx, pool, node, SnapshotStartInterval); err != nil || wait != 0 {
		t.Fatalf("first snapshot waits %v %v", wait, err)
	}
	if _, err := RecordSnapshotStart(ctx, pool, "gw-other", node, id, snap.Target, SyncReasonAgentRequest); !errors.Is(err, ErrNotStreamOwner) {
		t.Fatalf("start by another gateway: %v", err)
	}
	started, err := RecordSnapshotStart(ctx, pool, testGW, node, id, snap.Target, SyncReasonAgentRequest)
	if err != nil || started.IsZero() {
		t.Fatal(err)
	}
	// The start is recorded (reason and time) and rate-limits the next
	// build of the node, in the database.
	if r := syncRow(t, pool, node); r.LastFullReason == nil || *r.LastFullReason != SyncReasonAgentRequest || r.LastFullAt == nil ||
		!r.LastFullAt.Equal(started) {
		t.Fatalf("start not recorded: %+v", r)
	}
	if wait, err := SnapshotWait(ctx, pool, node, SnapshotStartInterval); err != nil || wait <= 50*time.Second || wait > SnapshotStartInterval {
		t.Fatalf("next build waits %v %v", wait, err)
	}
	if wait, err := SnapshotWait(ctx, pool, node, 0); err != nil || wait != 0 {
		t.Fatalf("zero interval: %v %v", wait, err)
	}
	if _, err := SnapshotWait(ctx, pool, mailboxNode(t, pool, true), SnapshotStartInterval); !errors.Is(err, ErrNodeNotSynced) {
		t.Fatalf("legacy node: %v", err)
	}
	if ok, err := RecordSnapshotDone(ctx, pool, "gw-other", node, id, snap.Target, snap.BuiltAt); !errors.Is(err, ErrNotStreamOwner) || ok {
		t.Fatalf("other gateway: %v %v", ok, err)
	}
	if ok, err := RecordSnapshotDone(ctx, pool, testGW, node, id, snap.Target, snap.BuiltAt); err != nil || !ok {
		t.Fatalf("done: %v %v", ok, err)
	}
	r := syncRow(t, pool, node)
	if r.DurableRevision != snap.Target || r.SnapshotRevision != snap.Target || r.FullRequestedAt != nil ||
		r.LastFullReason == nil || *r.LastFullReason != SyncReasonAgentRequest {
		t.Fatalf("row: %+v", r)
	}
	// Rate limit: another Agent request within the interval is refused,
	// another reason is not.
	if ok, err := RequestSnapshot(ctx, pool, testGW, node, SyncReasonAgentRequest, AgentRequestInterval); err != nil || ok {
		t.Fatalf("rate limit: %v %v", ok, err)
	}
	if ok, err := RequestSnapshot(ctx, pool, testGW, node, SyncReasonAgentRequest, 0); err != nil || !ok {
		t.Fatalf("after the interval: %v %v", ok, err)
	}
	// A request made after the snapshot was read stays pending.
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET full_requested_at = now() + interval '1 second', full_requested_reason = 'admin'
		WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordSnapshotDone(ctx, pool, testGW, node, id, snap.Target, snap.BuiltAt); err != nil {
		t.Fatal(err)
	}
	if r := syncRow(t, pool, node); r.FullRequestedAt == nil {
		t.Fatal("a later request was cleared")
	}
	// The worker's request (no gateway) reports whether the node syncs.
	if syncs, err := RequestFullSync(ctx, pool, mailboxNode(t, pool, false), SyncReasonAdmin); err != nil || syncs {
		t.Fatalf("legacy node: %v %v", syncs, err)
	}
	// Leaving and joining again gives a new sync row, but not a new
	// unlimited snapshot: the last start is kept on the node status row.
	if left, err := LeaveSync(ctx, pool, testGW, node); err != nil || !left {
		t.Fatalf("leave: %v %v", left, err)
	}
	eligible(t, pool, node)
	if _, created, err := JoinSync(ctx, pool, testGW, node); err != nil || !created {
		t.Fatalf("join: %v %v", created, err)
	}
	if r := syncRow(t, pool, node); r.LastFullAt != nil {
		t.Fatalf("a new row with a snapshot start: %+v", r)
	}
	if wait, err := SnapshotWait(ctx, pool, node, SnapshotStartInterval); err != nil || wait <= 50*time.Second || wait > SnapshotStartInterval {
		t.Fatalf("build after leave and join waits %v %v", wait, err)
	}
}

// TestBuildPriorityRemoves: only enforcement removes above the given
// revision, of peers that are not live.
func TestBuildPriorityRemoves(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	a := createOn(t, pool, node, 2)
	b := createOn(t, pool, node, 3)
	seal(t, pool, node)                         // T = 2
	revoke(t, pool, a.ID, RevokeIdle)           // priority 0
	revoke(t, pool, b.ID, ReasonAccountDeleted) // priority 1
	createOn(t, pool, node, 4)
	seal(t, pool, node)
	rm, upTo, err := BuildPriorityRemoves(ctx, pool, node, 2)
	if err != nil || upTo != 5 || len(rm) != 1 || rm[0].GetPeerId() != b.ID.String() || rm[0].GetGeneration() != 2 {
		t.Fatalf("removes: %v %d %v", rm, upTo, err)
	}
	if rm, upTo, err := BuildPriorityRemoves(ctx, pool, node, 5); err != nil || len(rm) != 0 || upTo != 5 {
		t.Fatalf("nothing above: %v %d %v", rm, upTo, err)
	}
}

// TestJobFallbackSwitchOver: a writer that read "no sync row" just before
// the node joined and committed after the join's snapshot was read wrote
// no change row; its job writes the missing row instead of using the
// mailbox, and the next delta carries the change. A job whose row exists
// writes nothing; a node without a sync row keeps the mailbox.
func TestJobFallbackSwitchOver(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	legacy := mailboxNode(t, pool, true)
	eligible(t, pool, node)
	exec := &countingAgent{}
	prov, err := NewProvisioner(pool, exec, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	victim := createOn(t, pool, node, 9) // revoked in the race below

	// The writer reads "no sync row".
	in := newPeerInput(t, pool, node, 2)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	created, err := CreatePeer(ctx, tx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RequestRevoke(ctx, tx, victim.ID, ReasonDeviceRevoked); err != nil {
		t.Fatal(err)
	}
	// The node joins and its snapshot is read before the writer commits.
	if _, _, err := JoinSync(ctx, pool, testGW, node); err != nil {
		t.Fatal(err)
	}
	seal(t, pool, node)
	snap, err := BuildSnapshot(ctx, pool, node)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(nodeChanges(t, pool, node)) != 0 {
		t.Fatal("the racing writer wrote a row")
	}
	for _, u := range snap.Chunks[0].Upserts {
		if u.GetPeerId() == created.ID.String() {
			t.Fatal("the snapshot saw the uncommitted peer")
		}
	}
	// The jobs write the missing rows and use no mailbox.
	runJob(t, ctx, prov, KindProvisionPeer, peerJob{created.ID, 1})
	runJob(t, ctx, prov, KindRevokePeer, peerJob{victim.ID, 2})
	if exec.calls() != 0 {
		t.Fatal("a job on a sync node used the mailbox")
	}
	rows := nodeChanges(t, pool, node)
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	runJob(t, ctx, prov, KindProvisionPeer, peerJob{created.ID, 1}) // a retry writes nothing
	if len(nodeChanges(t, pool, node)) != 2 {
		t.Fatal("a repeated job wrote a second row")
	}
	seal(t, pool, node)
	d, err := BuildDelta(ctx, pool, node, snap.Target)
	if err != nil || len(d.Upserts) != 1 || d.Upserts[0].GetPeerId() != created.ID.String() ||
		len(d.Removes) != 1 || d.Removes[0].GetPeerId() != victim.ID.String() || d.Priority != 1 {
		t.Fatalf("delta: %+v %v", d, err)
	}
	if peerStatus(t, pool, created.ID) != PeerProvisioning || peerStatus(t, pool, victim.ID) != PeerRevoking {
		t.Fatal("a job changed a peer's status without an engine result")
	}

	// Mixed fleet: the legacy node's job uses the mailbox as before.
	lp := createOn(t, pool, legacy, 2)
	runJob(t, ctx, prov, KindProvisionPeer, peerJob{lp.ID, 1})
	if exec.calls() != 1 || peerStatus(t, pool, lp.ID) != PeerActive || len(nodeChanges(t, pool, legacy)) != 0 {
		t.Fatalf("legacy node: calls %d", exec.calls())
	}
}

// countingAgent applies every command (readyAgent) and counts them.
type countingAgent struct {
	mu sync.Mutex
	n  int
	readyAgent
}

func (a *countingAgent) Execute(ctx context.Context, nodeID uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	a.mu.Lock()
	a.n++
	a.mu.Unlock()
	return a.readyAgent.Execute(ctx, nodeID, kind, msg)
}

func (a *countingAgent) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.n
}

// TestReconcileOnSyncNodes: reconciliation jobs send nothing to a sync
// node; an operator's one and a re-enrolment request a snapshot; the
// periodic schedule leaves sync nodes out.
func TestReconcileOnSyncNodes(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	legacy := mailboxNode(t, pool, true)
	for _, id := range []uuid.UUID{node, legacy} {
		if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET capabilities = ARRAY['peers.v1'] WHERE node_id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
	exec := &countingAgent{}
	prov, err := NewProvisioner(pool, exec, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{ReconcileNodePeriodic, ReconcileNodeAgentConnected, ReconcileNodeEngineRestarted,
		ReconcileNodePeerDrift, ReconcileNodeRecovered, ReconcileNodeSuperseded} {
		runJob(t, ctx, prov, KindReconcileNode, ReconcileNode{NodeID: node, Reason: reason, RequestedAt: time.Now()})
	}
	if exec.calls() != 0 || syncRow(t, pool, node).FullRequestedAt != nil {
		t.Fatal("a reconciliation reached a sync node")
	}
	runJob(t, ctx, prov, KindReconcileNode, ReconcileNode{NodeID: node, Reason: ReconcileNodeAdmin, RequestedAt: time.Now()})
	r := syncRow(t, pool, node)
	if exec.calls() != 0 || r.FullRequestedAt == nil || *r.FullRequestedReason != SyncReasonAdmin {
		t.Fatalf("admin: %+v", r)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET full_requested_at = NULL, full_requested_reason = NULL`); err != nil {
		t.Fatal(err)
	}
	runJob(t, ctx, prov, KindReconcileNode, ReconcileNode{NodeID: node, Reason: ReconcileNodeReEnrolled, RequestedAt: time.Now()})
	if r := syncRow(t, pool, node); r.FullRequestedAt == nil {
		t.Fatal("re-enrolment requested no snapshot")
	}
	// The legacy node is reconciled by the mailbox.
	runJob(t, ctx, prov, KindReconcileNode, ReconcileNode{NodeID: legacy, Reason: ReconcileNodeAdmin, RequestedAt: time.Now()})
	if exec.calls() != 1 {
		t.Fatalf("legacy reconcile: %d calls", exec.calls())
	}
	n, err := ScheduleReconciles(ctx, pool, time.Now())
	if err != nil || n != 1 {
		t.Fatalf("scheduled %d %v", n, err)
	}
	var jobs []string
	rows, err := pool.Query(ctx, `SELECT payload->>'node_id' FROM jobs WHERE kind = $1 AND payload->>'reason' = 'periodic'`, KindReconcileNode)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(jobs) != 1 || jobs[0] != legacy.String() {
		t.Fatalf("periodic jobs: %v %v", jobs, err)
	}
}

// TestProbePeersInTheLog: replacing a probe peer of a sync node logs an
// upsert of the new peer and a remove of the old one; a legacy node gets
// no rows.
func TestProbePeersInTheLog(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	legacy := mailboxNode(t, pool, true)
	newInput(t, pool, node, 2) // the pool
	probe := func(n uuid.UUID) *ProbePeer {
		return &ProbePeer{ID: uuid.New(), NodeID: n, EngineID: DefaultEngineID, PublicKey: make([]byte, 32),
			PrivateKeySealed: make([]byte, 60), Address: netip.MustParsePrefix("10.8.0.254/32")}
	}
	first, second := probe(node), probe(node)
	if _, err := ReplaceProbePeer(ctx, pool, first); err != nil {
		t.Fatal(err)
	}
	old, err := ReplaceProbePeer(ctx, pool, second)
	if err != nil || old == nil || old.ID != first.ID {
		t.Fatalf("replace: %v %v", old, err)
	}
	rows := nodeChanges(t, pool, node)
	want := []changeRow{{Peer: first.ID, Gen: 1, Kind: ChangeUpsert}, {Peer: first.ID, Gen: 2, Kind: ChangeRemove},
		{Peer: second.ID, Gen: 1, Kind: ChangeUpsert}}
	if len(rows) != len(want) {
		t.Fatalf("rows: %+v", rows)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Fatalf("row %d: %+v, want %+v", i, rows[i], want[i])
		}
	}
	seal(t, pool, node)
	d, err := BuildDelta(ctx, pool, node, 0)
	if err != nil || len(d.Upserts) != 1 || d.Upserts[0].GetPeerId() != second.ID.String() ||
		len(d.Removes) != 1 || d.Removes[0].GetPeerId() != first.ID.String() || d.Removes[0].GetGeneration() != 2 {
		t.Fatalf("delta: %+v %v", d, err)
	}
	newInput(t, pool, legacy, 2)
	if _, err := ReplaceProbePeer(ctx, pool, probe(legacy)); err != nil {
		t.Fatal(err)
	}
	if len(nodeChanges(t, pool, legacy)) != 0 {
		t.Fatal("legacy node got rows")
	}
	if ok, err := ProbePeerInstalled(ctx, pool, second.ID); err != nil || ok {
		t.Fatalf("installed: %v %v", ok, err)
	}
}

func newInput(t *testing.T, pool *pgxpool.Pool, nodeID uuid.UUID, host int) NewPeer {
	t.Helper()
	return newPeerInput(t, pool, nodeID, host)
}

// TestSealDueAndHealth: the worker's sealer seals every sync node with
// pending changes, connected or not, and the health gauges see the
// backlog (the lag only of connected nodes).
func TestSealDueAndHealth(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	online := syncOn(t, pool, mailboxNode(t, pool, true))
	offline := syncOn(t, pool, mailboxNode(t, pool, false))
	createOn(t, pool, online, 2)
	createOn(t, pool, offline, 2)
	time.Sleep(20 * time.Millisecond) // a measurable age on the database clock
	h, err := ReadSyncHealth(ctx, pool)
	if err != nil || h.Nodes != 2 || h.OldestPendingSeconds <= 0 || h.LagSeconds != 0 {
		t.Fatalf("before: %+v %v", h, err)
	}
	if n, err := SealDue(ctx, pool, time.Hour); err != nil || n != 0 {
		t.Fatalf("young rows sealed: %d %v", n, err)
	}
	n, err := SealDue(ctx, pool, 0)
	if err != nil || n != 2 {
		t.Fatalf("sealed %d %v", n, err)
	}
	h, err = ReadSyncHealth(ctx, pool)
	if err != nil || h.OldestPendingSeconds != 0 || h.LagSeconds <= 0 {
		t.Fatalf("after: %+v %v", h, err)
	}
	due, err := GatewaySyncDue(ctx, pool, testGW, []uuid.UUID{online, offline})
	if err != nil || len(due) != 1 || due[0] != online {
		t.Fatalf("due: %v %v", due, err)
	}
	// The task runs the same and sets the gauges.
	prov, err := NewProvisioner(pool, &countingAgent{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := prov.sealSyncNodes(ctx); err != nil {
		t.Fatal(err)
	}
	// The lag covers connected nodes only: an offline backlog is expected.
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = NULL, stream_seen_at = NULL WHERE node_id = $1`, online); err != nil {
		t.Fatal(err)
	}
	if h, err = ReadSyncHealth(ctx, pool); err != nil || h.Nodes != 2 || h.LagSeconds != 0 {
		t.Fatalf("offline only: %+v %v", h, err)
	}
}
