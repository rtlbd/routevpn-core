package nodegw

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// TestSyncRemovesAheadOfDeltaBacklog: a node more than one delta behind
// (here 4,601 revisions, as after a large fleet installation; ADR-0048
// Phase 3 plan section 3 item 2) gets the enforcement remove sealed at the
// end of the backlog as REMOVE_ONLY before the deltas, not after 4,096
// earlier revisions; the deltas then follow from the unchanged cursor.
func TestSyncRemovesAheadOfDeltaBacklog(t *testing.T) {
	h := startGatewayWith(t, noBuildLimit)
	nodeID, cert := h.enrolled("sy-ahead")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)
	c := h.createPeer(nodeID)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f := newFakeSyncAgent(t, nodeID)
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool {
		return f.inSync(h) && h.peerStatus(a) == "active" && h.peerStatus(c) == "active"
	})
	start := h.syncRow(nodeID).DesiredRevision
	f.mu.Lock()
	f.modes = nil
	f.mu.Unlock()

	// One transaction: 4,600 upserts of a (a backlog), then the
	// enforcement revocation of c, sealed together.
	const backlog = provisioning.MaxDeltaRevisions + 504
	if err := pgx.BeginFunc(h.ctx, h.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(h.ctx, `INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind)
			SELECT $1, $2, 1, 'upsert' FROM generate_series(1, $3)`, nodeID, a, backlog); err != nil {
			return err
		}
		if _, err := provisioning.RequestRevoke(h.ctx, tx, c, provisioning.ReasonSubscriptionEnded); err != nil {
			return err
		}
		_, _, err := provisioning.SealChanges(h.ctx, tx, nodeID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := h.syncRow(nodeID).DesiredRevision; got != start+backlog+1 {
		t.Fatalf("desired revision %d, want %d", got, start+backlog+1)
	}

	eventually(t, "the backlog and the removal", func() bool {
		return f.inSync(h) && h.peerStatus(c) == "revoked"
	})
	_, peers, modes, _ := f.state()
	if !slices.Equal(modes, []string{"remove_only", "delta", "delta"}) {
		t.Fatalf("modes %v, want the remove ahead of both deltas", modes)
	}
	if _, ok := peers[c.String()]; ok || len(peers) != 1 || h.peerStatus(a) != "active" {
		t.Fatalf("agent set %v", peers)
	}
}
