package nodes

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Revision sync of a node (ADR-0048 Phase 2, migration 00048), as the admin
// node views show it. A node syncs by revision exactly when it has a
// vpn_node_sync row; Node.Sync is nil for every other node (the mailbox
// path). The node gateway writes the row and the change log
// (internal/provisioning/changes.go); this file only reads them.

// SyncState summarises a sync node's progress for the dashboard badge.
type SyncState string

// Sync states, in the order the rules are tried (syncState).
const (
	// SyncSnapshot: a full snapshot is being sent and the Agent has not
	// stored it yet.
	SyncSnapshot SyncState = "snapshot"
	// SyncInSync: the Agent has stored every revision and no pending change
	// is older than SyncPendingGrace.
	SyncInSync SyncState = "in_sync"
	// SyncLagging: the oldest change the Agent has not stored is older than
	// SyncLagAfter.
	SyncLagging SyncState = "lagging"
	// SyncCatchingUp: anything else; the Agent is storing changes.
	SyncCatchingUp SyncState = "catching_up"
)

// Thresholds of the sync states.
const (
	// SyncPendingGrace is how old a pending (not yet sealed) change may be
	// on a node that is otherwise in sync: the sealer runs within it.
	SyncPendingGrace = 10 * time.Second
	// SyncLagAfter: a node whose oldest unstored change is older is
	// lagging.
	SyncLagAfter = 60 * time.Second
)

// Sync is a sync node's revision state, computed when the node is read.
type Sync struct {
	State SyncState
	// DesiredRevision is the highest revision sealed for the node;
	// DurableRevision the highest the Agent has durably stored.
	DesiredRevision int64
	DurableRevision int64
	LastAckAt       *time.Time
	LastFullAt      *time.Time
	// LastFullReason is why the last full snapshot was sent (set with
	// LastFullAt).
	LastFullReason *string
	// OldestUnstored is the age of the oldest change the Agent has not
	// stored: sealed above DurableRevision, or pending. Nil when none.
	OldestUnstored *time.Duration
	// FailedPeers counts the node's live peers (provisioning, active,
	// revoking) whose latest apply the Agent reported as failed.
	FailedPeers int
}

// Behind is the number of sealed revisions the Agent has not stored.
func (s *Sync) Behind() int64 { return s.DesiredRevision - s.DurableRevision }

// syncState applies the state rules in order: snapshot, in_sync, lagging,
// catching_up. oldestPending and oldestUnstored are nil when there is no
// such change.
func syncState(snapshotting bool, desired, durable int64, oldestPending, oldestUnstored *time.Duration) SyncState {
	switch {
	case snapshotting:
		return SyncSnapshot
	case durable == desired && (oldestPending == nil || *oldestPending <= SyncPendingGrace):
		return SyncInSync
	case oldestUnstored != nil && *oldestUnstored > SyncLagAfter:
		return SyncLagging
	default:
		return SyncCatchingUp
	}
}

// syncQuery reads the sync state of the given nodes in one set-based query
// (nodes without a vpn_node_sync row return no row). Ages are measured with
// the database's clock. The lateral subqueries can use the change log's
// indexes: vpn_node_changes_node_revision_uq for the sealed changes above
// the receipt, vpn_node_changes_pending_idx for the pending ones, and
// vpn_peers_node_live_idx for the failed peers.
const syncQuery = `
	SELECT s.node_id, s.desired_revision, s.durable_revision,
	       s.snapshot_id IS NOT NULL AND s.snapshot_revision < s.snapshot_target_revision,
	       s.last_ack_at, s.last_full_at, s.last_full_reason,
	       extract(epoch FROM now() - pending.oldest)::float8,
	       extract(epoch FROM now() - least(sealed.oldest, pending.oldest))::float8,
	       failed.n
	FROM vpn_node_sync s
	CROSS JOIN LATERAL (
		SELECT min(c.created_at) AS oldest FROM vpn_node_changes c
		WHERE c.node_id = s.node_id AND c.revision > s.durable_revision
	) sealed
	CROSS JOIN LATERAL (
		SELECT min(c.created_at) AS oldest FROM vpn_node_changes c
		WHERE c.node_id = s.node_id AND c.revision IS NULL
	) pending
	CROSS JOIN LATERAL (
		SELECT count(*) AS n FROM vpn_peers p
		WHERE p.node_id = s.node_id AND p.status IN ('provisioning', 'active', 'revoking') AND p.apply_failed_at IS NOT NULL
	) failed
	WHERE s.node_id = ANY($1)`

// age turns a number of seconds (NULL when there is no change) into a
// duration, clamped at zero: a change committed by a transaction that
// started after the reading one is "younger than now".
func age(seconds *float64) *time.Duration {
	if seconds == nil {
		return nil
	}
	d := max(time.Duration(*seconds*float64(time.Second)), 0)
	return &d
}

// attachSync sets Sync on the nodes that have a vpn_node_sync row, in one
// query, and nil on the others.
func attachSync(ctx context.Context, db database.DBTX, ns ...*Node) error {
	if len(ns) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(ns))
	byID := make(map[uuid.UUID]*Node, len(ns))
	for i, n := range ns {
		ids[i] = n.ID
		byID[n.ID] = n
		n.Sync = nil
	}
	rows, err := db.Query(ctx, syncQuery, ids)
	if err != nil {
		return fmt.Errorf("nodes: read sync state: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id                   uuid.UUID
			s                    Sync
			snapshotting         bool
			pendingSec, unstored *float64
			failed               int64
		)
		if err := rows.Scan(&id, &s.DesiredRevision, &s.DurableRevision, &snapshotting, &s.LastAckAt, &s.LastFullAt,
			&s.LastFullReason, &pendingSec, &unstored, &failed); err != nil {
			return fmt.Errorf("nodes: read sync state: %w", err)
		}
		pending := age(pendingSec)
		s.OldestUnstored = age(unstored)
		s.FailedPeers = int(failed)
		s.State = syncState(snapshotting, s.DesiredRevision, s.DurableRevision, pending, s.OldestUnstored)
		if n := byID[id]; n != nil {
			n.Sync = &s
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("nodes: read sync state: %w", err)
	}
	return nil
}

// getAdmin reads a node for an admin response: get without a lock, plus
// its sync state.
func getAdmin(ctx context.Context, db database.DBTX, id uuid.UUID) (*Node, error) {
	n, err := get(ctx, db, id, false)
	if err != nil {
		return nil, err
	}
	if err := attachSync(ctx, db, n); err != nil {
		return nil, err
	}
	return n, nil
}
