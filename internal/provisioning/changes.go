package provisioning

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The node change log (ADR-0048 Phase 2, migration 00048).
//
// A node that syncs by revision (it has a vpn_node_sync row; none has one
// before Phase 2B) receives its desired peers as node-scoped, gap-free
// revisions instead of mailbox commands. Every change of a peer's desired
// state on such a node is recorded as one vpn_node_changes row, in two
// steps:
//
//   - The writer (writeChanges) runs inside the transaction that changes
//     the peer: CreatePeer (an upsert at generation 1), RequestRevoke (a
//     remove at the new generation) and RetireNodePeers (a remove per peer
//     that was still provisioning or active). It only inserts pending rows
//     (revision NULL) and reads vpn_node_sync without locking it. A
//     transaction that touches several nodes (a connect that moves a
//     device, the idle sweep, the revocation outbox) therefore takes no
//     node lock in any order and cannot deadlock on them, and a rolled-back
//     savepoint (vpn.Service.placeOn) takes its rows with it.
//   - The sealer (SealChanges) runs later in its own short transaction: it
//     locks the node's vpn_node_sync row, numbers the node's pending rows
//     desired_revision+1, +2, ... in id order and moves desired_revision on
//     by the count. The row lock serialises sealers per node, so revisions
//     are gap-free and unique per node. Revisions follow id (insert) order
//     within a seal batch, not commit order: a writer that commits after a
//     seal (even with a lower id) is sealed in a later batch. The order of
//     two changes of one peer is carried by the peer's generation, on
//     which the Agent fences. The database seals a row once (trigger
//     vpn_node_changes_seal_once): revision NULL to a value with
//     sealed_at, nothing else changed; un-sealing and re-numbering are
//     refused.
//
// Status bookkeeping that does not change what the node should have
// writes no row: activation, the confirmed revocation, a recorded error, a
// failed peer and the idle clocks. Rows carry identities and generations
// only, never key material; the peer's state is read from vpn_peers when a
// revision is sent. Nodes without a vpn_node_sync row get no rows and keep
// the mailbox path unchanged.

// Kinds of a change row: the intended effect on the node.
const (
	ChangeUpsert = "upsert"
	ChangeRemove = "remove"
)

// Priorities of a change row. Enforcement (a removal the customer is no
// longer entitled to keep) is delivered first.
const (
	PriorityNormal      int16 = 0
	PriorityEnforcement int16 = 1
)

// enforcementReasons are the revocation reasons whose removal is
// enforcement (priority 1). The others (moved, idle, the historical
// disconnected) are housekeeping: the customer may still use the service.
var enforcementReasons = map[string]bool{
	ReasonDeviceRevoked: true, ReasonKeyRotated: true, ReasonSubscriptionSuspended: true,
	ReasonSubscriptionEnded: true, ReasonAccountSuspended: true, ReasonAccountDeleted: true,
	ReasonBandwidthExceeded: true, RevokeAdmin: true, RevokeNodeDecommissioned: true,
}

// RevokePriority is the change priority of a removal for reason.
func RevokePriority(reason string) int16 {
	if enforcementReasons[reason] {
		return PriorityEnforcement
	}
	return PriorityNormal
}

// writeChanges records pending changes of the given peers (at the given
// generations, pairwise) on one node, in tx, if the node syncs by revision.
// It inserts with revision NULL and takes no lock on vpn_node_sync: the
// EXISTS is a plain read. The only lock is the foreign key's KEY SHARE on
// the vpn_nodes row, the lock a peer insert already takes; it does not
// conflict with the FOR NO KEY UPDATE of scheduler.Lock and Decommission,
// only with a node deletion, which a node with peers never reaches. Rows
// are inserted in peer id order.
func writeChanges(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, peerIDs []uuid.UUID, gens []int64, kind string, priority int16) error {
	if len(peerIDs) != len(gens) {
		return errors.New("provisioning: change rows need one generation per peer")
	}
	if len(peerIDs) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind, priority)
		SELECT $1, t.peer_id, t.generation, $4, $5 FROM unnest($2::uuid[], $3::bigint[]) AS t(peer_id, generation)
		WHERE EXISTS (SELECT 1 FROM vpn_node_sync WHERE node_id = $1)
		ORDER BY t.peer_id`, nodeID, peerIDs, gens, kind, priority); err != nil {
		return fmt.Errorf("provisioning: write node changes: %w", err)
	}
	return nil
}

// writeChange records one pending change (writeChanges).
func writeChange(ctx context.Context, tx pgx.Tx, nodeID, peerID uuid.UUID, gen int64, kind string, priority int16) error {
	return writeChanges(ctx, tx, nodeID, []uuid.UUID{peerID}, []int64{gen}, kind, priority)
}

// ErrNodeNotSynced is returned by SealChanges for a node without a
// vpn_node_sync row (a node on the mailbox path).
var ErrNodeNotSynced = errors.New("provisioning: node does not sync by revision")

// MaxSealBatch bounds the rows one SealChanges call seals, so a backlog
// (a node retired with a full peer set, or a long gap between seals) is
// sealed in transactions of bounded size. A caller that sealed exactly
// MaxSealBatch rows calls again.
const MaxSealBatch = 10_000

// SealChanges assigns revisions to the node's pending change rows, in tx
// (the caller's own short transaction; the node gateway in Phase 2B). It
// locks the node's vpn_node_sync row, numbers up to MaxSealBatch pending
// rows desired_revision+1, +2, ... in id order, stamps sealed_at and moves
// desired_revision on by the count. It returns the sealed range [from, to];
// from > to (from = to+1 = desired_revision+1) when nothing was pending.
// A node without a sync row returns ErrNodeNotSynced.
//
// The sync row is locked FOR NO KEY UPDATE (the sealer changes no key):
// it serialises sealers and conflicts with LeaveSync's delete, but not
// with the FOR KEY SHARE of LockNodeSyncShared, so writers of fleet
// installations never wait for a seal.
//
// Two sealers of one node wait for each other on the sync row; the second
// one reads the first one's revision and rows once it has the lock (READ
// COMMITTED), so it never assigns a revision twice. The pending rows are
// locked before they are numbered, so a row deleted concurrently (retention)
// is skipped without leaving a gap.
func SealChanges(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) (from, to int64, err error) {
	var base int64
	err = tx.QueryRow(ctx, `SELECT desired_revision FROM vpn_node_sync WHERE node_id = $1 FOR NO KEY UPDATE`, nodeID).Scan(&base)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, ErrNodeNotSynced
	}
	if err != nil {
		return 0, 0, fmt.Errorf("provisioning: lock node sync row: %w", err)
	}
	// FOR UPDATE cannot share a query level with a window function: the
	// inner query locks the rows, the outer one numbers them.
	tag, err := tx.Exec(ctx, `
		UPDATE vpn_node_changes c SET revision = $2 + p.rn, sealed_at = now()
		FROM (SELECT l.id, row_number() OVER (ORDER BY l.id) AS rn
		      FROM (SELECT id FROM vpn_node_changes WHERE node_id = $1 AND revision IS NULL
		            ORDER BY id LIMIT $3 FOR UPDATE) l) p
		WHERE c.id = p.id`, nodeID, base, MaxSealBatch)
	if err != nil {
		return 0, 0, fmt.Errorf("provisioning: seal node changes: %w", err)
	}
	n := tag.RowsAffected()
	if n == 0 {
		return base + 1, base, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE vpn_node_sync SET desired_revision = desired_revision + $2 WHERE node_id = $1`,
		nodeID, n); err != nil {
		return 0, 0, fmt.Errorf("provisioning: advance desired revision: %w", err)
	}
	return base + 1, base + n, nil
}

// LockNodeSyncShared locks the node's vpn_node_sync row FOR KEY SHARE, in
// tx, and reports whether the node syncs by revision. A transaction that
// creates fleet installations (ADR-0048 Phase 3D) calls it before it
// inserts them and creates nothing when it reports false: fleet rows live
// only on sync nodes, and the lock holds LeaveSync (whose delete of the row
// conflicts with it) until the transaction ends, so LeaveSync's set-based
// revocation sees every fleet row of the node and none is left live on a
// node that has left revision sync (plan section 3 item 1). It does not
// conflict with the sealer (FOR NO KEY UPDATE) or with other writers.
//
// Lock order: the sync row before any peer row of the node, as LeaveSync
// (the sync row, then the node's fleet rows) and Decommission (LockNodeSync,
// then the node's peers) take them. A creator that holds this lock
// inserts new rows only and never waits for an existing peer row of the
// node (the fleet reconciler, fleet.go).
func LockNodeSyncShared(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT true FROM vpn_node_sync WHERE node_id = $1 FOR KEY SHARE`, nodeID).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("provisioning: lock node sync row: %w", err)
	}
	return true, nil
}

// LockNodeSync locks the node's vpn_node_sync row FOR UPDATE, in tx, if it
// has one (Decommission, before the node's peers). It waits for every
// writer that holds LockNodeSyncShared, and writers that come later wait
// for this transaction; once it has deleted the row (DropNodeSync) they
// find none and create nothing. A node without a sync row takes no lock.
func LockNodeSync(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM vpn_node_sync WHERE node_id = $1 FOR UPDATE`, nodeID); err != nil {
		return fmt.Errorf("provisioning: lock node sync row: %w", err)
	}
	return nil
}
