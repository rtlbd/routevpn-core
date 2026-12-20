package nodes_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// syncNode gives the node a vpn_node_sync row with the given revisions.
func (f *fixture) syncNode(id uuid.UUID, desired, durable int64) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision, durable_revision) VALUES ($1, $2, $3)`,
		id, desired, durable); err != nil {
		f.t.Fatal(err)
	}
}

// change inserts a change log row created ago: sealed at revision rev, or
// pending when rev is 0.
func (f *fixture) change(nodeID uuid.UUID, rev int64, ago time.Duration) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `
		INSERT INTO vpn_node_changes (node_id, revision, peer_id, generation, kind, created_at, sealed_at)
		VALUES ($1, NULLIF($2::bigint, 0), $3, 1, 'upsert', now() - $4::float8 * interval '1 second',
		        CASE WHEN $2::bigint = 0 THEN NULL ELSE now() - $4::float8 * interval '1 second' END)`,
		nodeID, rev, uuid.New(), ago.Seconds()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) adminSync(id uuid.UUID) *nodes.Sync {
	f.t.Helper()
	n, err := f.svc.AdminGet(f.ctx, f.support, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return n.Sync
}

// within reports whether the oldest unstored age is in [lo, hi] seconds.
func within(s *nodes.Sync, lo, hi float64) bool {
	return s.OldestUnstored != nil && s.OldestUnstored.Seconds() >= lo && s.OldestUnstored.Seconds() <= hi
}

func TestAdminNodeSync(t *testing.T) {
	f := newFixture(t)

	// A node without a sync row is on the mailbox path: no sync state.
	mailbox := f.node("mb-1")
	if mailbox.Sync != nil {
		t.Fatalf("create response of a new node: %+v", mailbox.Sync)
	}
	failedOnMailbox := f.peerOn(mailbox.ID, "active", 2)

	// in_sync: every revision stored, one pending change younger than 10 s.
	inSync := f.node("sync-in")
	f.syncNode(inSync.ID, 3, 3)
	for rev := int64(1); rev <= 3; rev++ {
		f.change(inSync.ID, rev, 20*time.Minute)
	}
	f.change(inSync.ID, 0, 2*time.Second)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_sync SET last_ack_at = now() - interval '1 second',
		last_full_at = now() - interval '1 hour', last_full_reason = 'cursor_unknown' WHERE node_id = $1`, inSync.ID); err != nil {
		t.Fatal(err)
	}
	// Failed peers: live ones count (provisioning, active, revoking), a
	// revoked one and one without a failure do not.
	failing := []uuid.UUID{f.peerOn(inSync.ID, "provisioning", 2), f.peerOn(inSync.ID, "active", 3), f.peerOn(inSync.ID, "revoking", 4)}
	revoked := f.peerOn(inSync.ID, "revoked", 5)
	_ = f.peerOn(inSync.ID, "active", 6)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET last_apply_error = 'uapi: set peer failed', apply_failed_at = now()
		WHERE id = ANY($1)`, append(failing, revoked, failedOnMailbox)); err != nil {
		t.Fatal(err)
	}
	s := f.adminSync(inSync.ID)
	if s == nil || s.State != nodes.SyncInSync || s.DesiredRevision != 3 || s.DurableRevision != 3 || s.Behind() != 0 ||
		s.FailedPeers != 3 || !within(s, 1, 10) || s.LastAckAt == nil || s.LastFullAt == nil ||
		s.LastFullReason == nil || *s.LastFullReason != "cursor_unknown" {
		t.Fatalf("in_sync: %+v", s)
	}

	// catching_up: two sealed revisions not stored yet, the oldest 5 s old.
	catching := f.node("sync-catching")
	f.syncNode(catching.ID, 5, 3)
	f.change(catching.ID, 3, 10*time.Minute) // stored: not counted
	f.change(catching.ID, 4, 5*time.Second)
	f.change(catching.ID, 5, 3*time.Second)
	s = f.adminSync(catching.ID)
	if s == nil || s.State != nodes.SyncCatchingUp || s.Behind() != 2 || !within(s, 4, 30) || s.FailedPeers != 0 ||
		s.LastAckAt != nil || s.LastFullAt != nil || s.LastFullReason != nil {
		t.Fatalf("catching_up: %+v", s)
	}

	// catching_up too: every sealed revision stored, but a pending change
	// waits for more than 10 s (and less than 60 s).
	pendingOld := f.node("sync-pending")
	f.syncNode(pendingOld.ID, 0, 0)
	f.change(pendingOld.ID, 0, 20*time.Second)
	if s = f.adminSync(pendingOld.ID); s == nil || s.State != nodes.SyncCatchingUp || s.Behind() != 0 || !within(s, 19, 50) {
		t.Fatalf("old pending change: %+v", s)
	}

	// lagging: the oldest unstored change is two minutes old; a younger
	// pending change does not hide it.
	lagging := f.node("sync-lagging")
	f.syncNode(lagging.ID, 5, 2)
	f.change(lagging.ID, 3, 2*time.Minute)
	f.change(lagging.ID, 4, time.Minute+30*time.Second)
	f.change(lagging.ID, 5, 30*time.Second)
	f.change(lagging.ID, 0, time.Second)
	if s = f.adminSync(lagging.ID); s == nil || s.State != nodes.SyncLagging || s.Behind() != 3 || !within(s, 119, 150) {
		t.Fatalf("lagging: %+v", s)
	}

	// lagging from a pending change alone (the sealer is not running).
	stuck := f.node("sync-stuck")
	f.syncNode(stuck.ID, 0, 0)
	f.change(stuck.ID, 0, 5*time.Minute)
	if s = f.adminSync(stuck.ID); s == nil || s.State != nodes.SyncLagging || !within(s, 299, 330) {
		t.Fatalf("stuck pending change: %+v", s)
	}

	// snapshot: a snapshot built at revision 5 that the Agent has not
	// stored yet wins over the lag.
	snap := f.node("sync-snapshot")
	f.syncNode(snap.ID, 5, 0)
	f.change(snap.ID, 1, 10*time.Minute)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_sync SET snapshot_id = $2, snapshot_target_revision = 5, snapshot_revision = 0,
		last_full_at = now(), last_full_reason = 'cursor_regressed' WHERE node_id = $1`, snap.ID, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if s = f.adminSync(snap.ID); s == nil || s.State != nodes.SyncSnapshot || s.Behind() != 5 ||
		s.LastFullReason == nil || *s.LastFullReason != "cursor_regressed" {
		t.Fatalf("snapshot: %+v", s)
	}
	// Once the Agent stored it, the node is in sync again.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_sync SET snapshot_revision = 5, durable_revision = 5 WHERE node_id = $1`, snap.ID); err != nil {
		t.Fatal(err)
	}
	if s = f.adminSync(snap.ID); s == nil || s.State != nodes.SyncInSync || s.Behind() != 0 || s.OldestUnstored != nil {
		t.Fatalf("snapshot stored: %+v", s)
	}

	// The mailbox node: null, although one of its peers failed.
	if n, err := f.svc.AdminGet(f.ctx, f.boss, mailbox.ID); err != nil || n.Sync != nil {
		t.Fatalf("mailbox node: %+v %v", n, err)
	}

	// The list reads every node's state in one go, the same as AdminGet.
	list, err := f.svc.AdminList(f.ctx, f.support, nodes.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]nodes.SyncState{inSync.ID: nodes.SyncInSync, catching.ID: nodes.SyncCatchingUp,
		pendingOld.ID: nodes.SyncCatchingUp, lagging.ID: nodes.SyncLagging, stuck.ID: nodes.SyncLagging, snap.ID: nodes.SyncInSync}
	if len(list) != 7 {
		t.Fatalf("listed %d nodes", len(list))
	}
	for _, n := range list {
		st, ok := want[n.ID]
		switch {
		case !ok && n.Sync != nil:
			t.Errorf("list: mailbox node %s has sync %+v", n.Name, n.Sync)
		case ok && (n.Sync == nil || n.Sync.State != st):
			t.Errorf("list: node %s sync %+v, want %s", n.Name, n.Sync, st)
		}
	}
	if n := list[0]; n.Name != "mb-1" {
		t.Fatalf("list order: %s first", n.Name)
	}

	// Admin writes answer with the sync state too.
	n, err := f.svc.SetAdminState(f.ctx, f.boss, lagging.ID, nodes.StateMaintenance, nil)
	if err != nil || n.Sync == nil || n.Sync.State != nodes.SyncLagging {
		t.Fatalf("state change response: %+v %v", n, err)
	}
	if n, err = f.svc.SetAdminState(f.ctx, f.boss, lagging.ID, nodes.StateMaintenance, nil); err != nil || n.Sync == nil {
		t.Fatalf("unchanged state response: %+v %v", n, err)
	}
	if n, err = f.svc.Update(f.ctx, f.boss, inSync.ID, nodes.Fields{City: ptr("Jurong")}); err != nil || n.Sync == nil || n.Sync.FailedPeers != 3 {
		t.Fatalf("update response: %+v %v", n, err)
	}

	// Authorisation: nodes:read is required, as for every node read.
	nobody := &authctx.Principal{UserID: f.boss.UserID}
	if _, err := f.svc.AdminGet(f.ctx, nobody, inSync.ID); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("get without nodes:read: %v", err)
	}
	if _, err := f.svc.AdminList(f.ctx, nobody, nodes.Filter{}); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("list without nodes:read: %v", err)
	}
}
