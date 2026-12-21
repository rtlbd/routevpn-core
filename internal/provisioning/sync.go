package provisioning

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Revision sync (ADR-0048 Phase 2B, capability peersync.v1).
//
// A node that has a vpn_node_sync row "syncs by revision": the node gateway
// that holds its Connect stream sends it PeerSync messages built from the
// change log (changes.go) instead of the mailbox commands EnsurePeer,
// RevokePeer and Reconcile. This file holds the database side of it:
//
//   - joining and leaving (JoinSync, LeaveSync, DropNodeSync): the one
//     predicate everywhere is "the vpn_node_sync row exists";
//   - the resume decision on every stream open (DecideSync, ResumeSync),
//     from the cursor the Agent reports in Event.sync_status;
//   - snapshot-consistent deltas and snapshots (BuildDelta, BuildSnapshot,
//     BuildPriorityRemoves), each read in one REPEATABLE READ READ ONLY
//     transaction;
//   - the gateway's bookkeeping (MarkSent, RecordDeltaAck, AdoptDurable,
//     RecordSnapshotStart, RecordSnapshotDone, RequestSnapshot);
//   - the job fallback of the legacy jobs (syncFallback) and the worker's
//     sealer (SealDue).
//
// Every write the gateway makes is guarded by vpn_node_status.stream_gateway
// = the gateway (as ClaimCommands is): a gateway left with a superseded
// stream writes nothing (ErrNotStreamOwner). The guard is a plain read, not
// a lock, so no lock order changes.

// CapabilityPeerSync is the Agent capability of revision sync. An Agent
// advertises it only with ENGINE_BACKEND=awg; the Core also requires the
// heartbeat's engine_backend to be EngineBackendAWG (decision 24).
const (
	CapabilityPeerSync = "peersync.v1"
	EngineBackendAWG   = "awg"
)

// Snapshot reasons (vpn_node_sync.last_full_reason and
// full_requested_reason; the CHECKs of migration 00048).
const (
	SyncReasonCursorUnknown   = "cursor_unknown"
	SyncReasonCursorPruned    = "cursor_pruned"
	SyncReasonCursorRegressed = "cursor_regressed"
	SyncReasonNodeMismatch    = "node_mismatch"
	SyncReasonDigestMismatch  = "digest_mismatch"
	SyncReasonAgentRequest    = "agent_request"
	SyncReasonAdmin           = "admin"
)

// SyncReasons are the snapshot reasons, in a fixed order (metric labels).
func SyncReasons() []string {
	return []string{SyncReasonCursorUnknown, SyncReasonCursorPruned, SyncReasonCursorRegressed, SyncReasonNodeMismatch,
		SyncReasonDigestMismatch, SyncReasonAgentRequest, SyncReasonAdmin}
}

// Limits of revision sync.
const (
	// MaxDeltaRevisions bounds the revisions one delta covers, so a delta
	// stays far below the 4 MiB message limit.
	MaxDeltaRevisions = 4096
	// SnapshotChunkEntries bounds the peers (upserts and removes) of one
	// snapshot chunk: about 2 MiB at the largest session peer, about
	// 3.1 MiB at the largest fleet installation (dual stack and not_after;
	// TestFleetChunkFitsTheMessageLimit).
	SnapshotChunkEntries = 16384
	// AgentRequestInterval: at most one snapshot per node and interval is
	// served for an Agent's SyncRequest.
	AgentRequestInterval = time.Minute
	// DigestRepairInterval: at most one digest_mismatch snapshot per node
	// and interval, so a persistent disagreement cannot loop.
	DigestRepairInterval = 15 * time.Minute
	// SnapshotStartInterval: at most one snapshot is built per node and
	// interval, whatever the reason, except the first snapshot of a sync
	// row (last_full_at NULL: the join's cursor_unknown). Building reads the
	// node's whole desired state; the Agent controls most of the reasons
	// (its cursor, store_id, requests), so the limit is kept in the
	// database and holds across streams and gateways (SnapshotWait).
	SnapshotStartInterval = time.Minute
	// SealAfter is the age of a pending change the worker's sealer seals
	// (node_sync_seal); the gateway seals its connected nodes at once.
	SealAfter = 10 * time.Second
)

// Errors of revision sync.
var (
	// ErrSyncNotEligible: the node does not report peersync.v1 with the
	// awg engine backend (yet).
	ErrSyncNotEligible = errors.New("provisioning: node is not eligible for revision sync")
	// ErrNotStreamOwner: the gateway does not hold the node's stream (the
	// Agent connected elsewhere); it must write nothing for the node.
	ErrNotStreamOwner = errors.New("provisioning: this gateway does not hold the node's stream")
	// ErrPendingChanges: BuildSnapshot saw unsealed changes; seal and retry.
	ErrPendingChanges = errors.New("provisioning: the node has unsealed changes")
	// ErrCursorPruned: the change log no longer holds every revision a
	// delta needs; the node needs a cursor_pruned snapshot.
	ErrCursorPruned = errors.New("provisioning: the node's change log no longer covers its cursor")
	// ErrSyncForeignNode: a cursor report names another node. It is a
	// contract violation, not a resume reason: nothing is recorded.
	ErrSyncForeignNode = errors.New("provisioning: sync status for another node")
)

// SyncRow is a node's vpn_node_sync row.
type SyncRow struct {
	NodeID              uuid.UUID
	DesiredRevision     int64
	SentRevision        int64
	DurableRevision     int64
	SnapshotRevision    int64
	SnapshotID          *uuid.UUID
	SnapshotTarget      *int64
	StoreID             *uuid.UUID
	FullRequestedAt     *time.Time
	FullRequestedReason *string
	LastFullReason      *string
	LastFullAt          *time.Time
	LastAckAt           *time.Time
}

const syncColumns = `node_id, desired_revision, sent_revision, durable_revision, snapshot_revision, snapshot_id,
	snapshot_target_revision, store_id, full_requested_at, full_requested_reason, last_full_reason, last_full_at, last_ack_at`

func scanSyncRow(row pgx.Row) (*SyncRow, error) {
	var r SyncRow
	err := row.Scan(&r.NodeID, &r.DesiredRevision, &r.SentRevision, &r.DurableRevision, &r.SnapshotRevision, &r.SnapshotID,
		&r.SnapshotTarget, &r.StoreID, &r.FullRequestedAt, &r.FullRequestedReason, &r.LastFullReason, &r.LastFullAt, &r.LastAckAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("provisioning: read node sync row: %w", err)
	}
	return &r, nil
}

// GetSyncRow returns the node's sync row, or nil if it does not sync by
// revision.
func GetSyncRow(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (*SyncRow, error) {
	return scanSyncRow(db.QueryRow(ctx, `SELECT `+syncColumns+` FROM vpn_node_sync WHERE node_id = $1`, nodeID))
}

// NodeSyncs reports whether the node syncs by revision (it has a
// vpn_node_sync row).
func NodeSyncs(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (bool, error) {
	var ok bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_node_sync WHERE node_id = $1)`, nodeID).Scan(&ok); err != nil {
		return false, fmt.Errorf("provisioning: node sync lookup: %w", err)
	}
	return ok, nil
}

// ownsStream reports whether gateway holds the node's stream (a plain read).
func ownsStream(ctx context.Context, db database.DBTX, gateway string, nodeID uuid.UUID) (bool, error) {
	var ok bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_node_status WHERE node_id = $1 AND stream_gateway = $2)`,
		nodeID, gateway).Scan(&ok); err != nil {
		return false, fmt.Errorf("provisioning: stream owner lookup: %w", err)
	}
	return ok, nil
}

// ownerGuard is the WHERE clause of every gateway write to vpn_node_sync:
// $1 is the node, $2 the gateway.
const ownerGuard = `EXISTS (SELECT 1 FROM vpn_node_status ns WHERE ns.node_id = $1 AND ns.stream_gateway = $2)`

// guarded runs a gateway write to vpn_node_sync and reports whether it
// changed the row; when it did not, ErrNotStreamOwner says why if the
// gateway no longer holds the stream.
func guarded(ctx context.Context, db database.DBTX, gateway string, nodeID uuid.UUID, sql string, args ...any) (bool, error) {
	tag, err := db.Exec(ctx, sql, append([]any{nodeID, gateway}, args...)...)
	if err != nil {
		return false, fmt.Errorf("provisioning: update node sync row: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return true, nil
	}
	owner, err := ownsStream(ctx, db, gateway, nodeID)
	if err != nil {
		return false, err
	}
	if !owner {
		return false, ErrNotStreamOwner
	}
	return false, nil
}

// SyncEligible reports whether the node's latest heartbeat reports the
// capability peersync.v1 with the awg engine backend (a plain read; JoinSync
// checks it again in its transaction).
func SyncEligible(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (bool, error) {
	var ok bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_node_status WHERE node_id = $1 AND $2 = ANY(capabilities)
		AND engine_backend = $3)`, nodeID, CapabilityPeerSync, EngineBackendAWG).Scan(&ok); err != nil {
		return false, fmt.Errorf("provisioning: read sync eligibility: %w", err)
	}
	return ok, nil
}

// legacyPeerCommands are the mailbox commands that revision sync replaces.
var legacyPeerCommands = []string{CommandEnsurePeer, CommandRevokePeer, CommandReconcile}

// JoinSync makes the node sync by revision, for the gateway that holds its
// stream. It requires the capability peersync.v1 and the awg engine backend
// in the node's latest heartbeat (ErrSyncNotEligible otherwise; the
// gateway retries while the first heartbeat is on its way) and the stream
// marker (ErrNotStreamOwner). In one transaction it inserts the sync row
// (an existing one is kept: created reports which) and expires the node's
// pending legacy peer commands, whose jobs then retry and take the job
// fallback (decision 28). A new row starts at revision 1, or at the highest
// revision the node still has in the log (a row left by a writer that
// raced LeaveSync), so a revision is never assigned twice. Revision 1 of a
// new row is the empty initial state and has no change row: a snapshot's
// target must be at least 1, because an Agent's cursor 0 means "no sync
// state" (cursor_unknown) and a snapshot at 0 would be sent again on every
// stream.
//
// Lock order: the node row (FOR SHARE, so a concurrent decommission either
// finishes first and is seen, or waits and then deletes the new row), the
// node's commands, the sync row; the same order as Decommission.
func JoinSync(ctx context.Context, pool *pgxpool.Pool, gateway string, nodeID uuid.UUID) (row *SyncRow, created bool, err error) {
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		created = false
		var active bool
		err := tx.QueryRow(ctx, `SELECT decommissioned_at IS NULL FROM vpn_nodes WHERE id = $1 FOR SHARE`, nodeID).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !active) {
			return ErrNotStreamOwner
		}
		if err != nil {
			return fmt.Errorf("provisioning: lock node: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_commands SET status = 'expired'
			WHERE node_id = $1 AND status = 'pending' AND kind = ANY($2)`, nodeID, legacyPeerCommands); err != nil {
			return fmt.Errorf("provisioning: expire legacy peer commands: %w", err)
		}
		var owner, capable, awg bool
		err = tx.QueryRow(ctx, `SELECT stream_gateway IS NOT DISTINCT FROM $2, $3 = ANY(capabilities), COALESCE(engine_backend = $4, false)
			FROM vpn_node_status WHERE node_id = $1`, nodeID, gateway, CapabilityPeerSync, EngineBackendAWG).Scan(&owner, &capable, &awg)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotStreamOwner
		}
		if err != nil {
			return fmt.Errorf("provisioning: read node status: %w", err)
		}
		if !owner {
			return ErrNotStreamOwner
		}
		if !capable || !awg {
			return ErrSyncNotEligible
		}
		tag, err := tx.Exec(ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision)
			VALUES ($1, GREATEST(1, COALESCE((SELECT max(revision) FROM vpn_node_changes WHERE node_id = $1), 0)))
			ON CONFLICT (node_id) DO NOTHING`, nodeID)
		if err != nil {
			return fmt.Errorf("provisioning: insert node sync row: %w", err)
		}
		created = tag.RowsAffected() == 1
		row, err = GetSyncRow(ctx, tx, nodeID)
		return err
	})
	return row, created, err
}

// LeaveSync moves the node back to the mailbox path: an Agent that
// connected without sending Event.sync_status (downgraded, or reinstalled
// with the 3x-ui backend). In one transaction, for the gateway that holds
// the stream, it deletes the node's sync row and its change log (a later
// join starts again from a snapshot, still under the node's snapshot build
// limit: SnapshotWait) and queues a reconciliation, which sends the full
// desired set by the mailbox: it removes peers whose removal only the log
// carried and activates peers only the log delivered, so no revocation is
// lost. The reconciliation is debounced (ReconcileDebounce, shared with the
// agent_connected reconciliation of the stream's open): a node that leaves
// and joins repeatedly gets at most one per window, and one that joined
// again before it runs skips it (handleReconcile). It reports false if the
// node had no sync row.
//
// Fleet installations live only on sync nodes (ADR-0048 Phase 3). In the
// same transaction every provisioning or active fleet row of the node is
// moved to revoking with a new generation (reason node_drained, priority
// 0), in one statement with its revoke_requested events, and gets neither
// a change row nor a job (plan section 3 item 5): the mailbox
// reconciliation leaves them out of its desired set, so the Agent removes
// them, and confirms them set-based. Sending them through the mailbox
// instead would need a Reconcile of up to 65,000 peers, above the 4 MiB
// message limit.
//
// Lock order: the sync row (the delete waits for writers holding
// LockNodeSyncShared), the log, then the fleet rows; the update reads the
// rows those writers committed.
func LeaveSync(ctx context.Context, pool *pgxpool.Pool, gateway string, nodeID uuid.UUID) (left bool, err error) {
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		left = false
		// The sync row first, then the log: the sealer's lock order.
		ok, err := guarded(ctx, tx, gateway, nodeID, `DELETE FROM vpn_node_sync WHERE node_id = $1 AND `+ownerGuard)
		if err != nil || !ok {
			return err
		}
		left = true
		if _, err := tx.Exec(ctx, `DELETE FROM vpn_node_changes WHERE node_id = $1`, nodeID); err != nil {
			return fmt.Errorf("provisioning: delete node changes: %w", err)
		}
		if _, err := revokeNodeFleet(ctx, tx, nodeID, RevokeNodeDrained); err != nil {
			return err
		}
		return EnqueueReconcileNodeDebounced(ctx, tx, nodeID, ReconcileNodeAgentConnected, ReconcileDebounce)
	})
	return left, err
}

// revokeNodeFleet moves every provisioning or active fleet installation of
// the node to revoking with a new generation and reason, and records a
// revoke_requested event for each, in one statement, in tx; rows are
// locked in ID order (as by every multi-peer transaction). It writes no
// change row and queues no job. It returns the number revoked.
func revokeNodeFleet(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, reason string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		WITH upd AS (
			UPDATE vpn_peers p SET status = 'revoking', generation = p.generation + 1, revoke_requested_at = now(), revoke_reason = $2
			FROM (SELECT id, status FROM vpn_peers WHERE node_id = $1 AND scope = 'fleet' AND status IN ('provisioning', 'active')
			      ORDER BY id FOR UPDATE) old
			WHERE p.id = old.id AND p.status IN ('provisioning', 'active')
			RETURNING p.id, old.status, p.generation)
		INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation, detail)
		SELECT id, 'revoke_requested', status, 'revoking', generation, $2 FROM upd ORDER BY id`, nodeID, reason)
	if err != nil {
		return 0, fmt.Errorf("provisioning: revoke the node's fleet installations: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DropNodeSync deletes the node's sync row, in tx (decommissioning). The
// node's change rows stay until retention prunes them (they no longer
// belong to a sync node); nothing is ever sent to the node again, and its
// Agent removes every peer when the gateway refuses its certificate.
func DropNodeSync(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM vpn_node_sync WHERE node_id = $1`, nodeID); err != nil {
		return fmt.Errorf("provisioning: delete node sync row: %w", err)
	}
	return nil
}

// SyncReport is the Agent's cursor as Event.sync_status reports it, or as a
// SyncAck carries it (FromAck: no store identity; the node was checked).
type SyncReport struct {
	NodeID  string
	StoreID string
	Durable uint64
	FromAck bool
}

// SyncDecision is how a node's sync resumes.
type SyncDecision struct {
	// Snapshot: send a full snapshot, for Reason.
	Snapshot bool
	Reason   string
	// Cursor is the Agent's cursor a delta continues from (not Snapshot).
	Cursor int64
	// AdoptDurable: the Agent stored more than the Core recorded (an ack
	// that was lost): durable_revision becomes Cursor.
	AdoptDurable bool
	// Requested: the snapshot is a pending request (full_requested_at) and
	// the Agent's cursor (Cursor) passed every check, so deltas from it
	// stay valid while the snapshot waits for its rate limit.
	Requested bool
}

// Values of the decision label of routevpn_nodegw_sync_resume_total
// besides the snapshot reasons.
const (
	ResumeDelta         = "delta"
	ResumeFullRequested = "full_requested"
)

// Label is the decision as a metric label.
func (d SyncDecision) Label(row *SyncRow) string {
	if !d.Snapshot {
		return ResumeDelta
	}
	if row != nil && row.FullRequestedAt != nil && d.Reason == fullReason(row) {
		return ResumeFullRequested
	}
	return d.Reason
}

func fullReason(row *SyncRow) string {
	if row.FullRequestedReason != nil {
		return *row.FullRequestedReason
	}
	return SyncReasonAdmin
}

// SameNode reports whether a node_id sent by an Agent names node (a UUID
// in any spelling uuid.Parse accepts).
func SameNode(reported string, node uuid.UUID) bool {
	id, err := uuid.Parse(reported)
	return err == nil && id == node
}

// DecideSync decides how a node's sync resumes from the cursor the Agent
// reports (ADR-0048 item 3, plan §23). It is pure; retainedOK says whether
// the change log holds every revision in (reported, desired]. The caller
// has checked the report's node_id: a foreign one is a contract violation
// (ErrSyncForeignNode) and decides nothing. In order:
//
//   - a cursor above 2^63-1 cannot be the Core's: node_mismatch;
//   - a new row or cursor 0: cursor_unknown;
//   - a changed store_id, or a cursor below the recorded durable_revision
//     (a store restored from an old copy): cursor_regressed;
//   - a cursor above desired_revision (the Core restored from a backup):
//     node_mismatch;
//   - revisions missing from the log: cursor_pruned;
//   - a requested full snapshot: its reason;
//   - otherwise a delta from the reported cursor, adopting it as durable
//     when it is above the recorded one (a lost ack).
func DecideSync(row *SyncRow, created bool, rep SyncReport, retainedOK bool) SyncDecision {
	snap := func(reason string) SyncDecision { return SyncDecision{Snapshot: true, Reason: reason} }
	if rep.Durable > math.MaxInt64 {
		return snap(SyncReasonNodeMismatch)
	}
	cur := int64(rep.Durable)
	if row == nil || created || cur == 0 {
		return snap(SyncReasonCursorUnknown)
	}
	if !rep.FromAck && row.StoreID != nil {
		if id, err := uuid.Parse(rep.StoreID); err != nil || id != *row.StoreID {
			return snap(SyncReasonCursorRegressed)
		}
	}
	switch {
	case cur < row.DurableRevision:
		return snap(SyncReasonCursorRegressed)
	case cur > row.DesiredRevision:
		return snap(SyncReasonNodeMismatch)
	case !retainedOK:
		return snap(SyncReasonCursorPruned)
	case row.FullRequestedAt != nil:
		return SyncDecision{Snapshot: true, Reason: fullReason(row), Requested: true, Cursor: cur, AdoptDurable: cur > row.DurableRevision}
	}
	return SyncDecision{Cursor: cur, AdoptDurable: cur > row.DurableRevision}
}

// retained reports whether the node's log holds every revision in
// (from, to]: the count, never only "revision from+1 exists".
func retained(ctx context.Context, db database.DBTX, nodeID uuid.UUID, from, to int64) (bool, error) {
	if to <= from {
		return true, nil
	}
	var n int64
	if err := db.QueryRow(ctx, `SELECT count(*) FROM vpn_node_changes WHERE node_id = $1 AND revision > $2 AND revision <= $3`,
		nodeID, from, to).Scan(&n); err != nil {
		return false, fmt.Errorf("provisioning: count node changes: %w", err)
	}
	return n == to-from, nil
}

// ResumeSync decides how the node's sync resumes (DecideSync) and records
// it, in one transaction, for the gateway that holds the stream: the
// reported store_id, durable_revision when an ack was lost, sent_revision =
// durable_revision (nothing is in flight on a new stream), and, for a
// snapshot, full_requested_at/_reason unless a request is already pending,
// so a gateway that takes the stream over also sends one. A report for
// another node is refused (ErrSyncForeignNode) before anything is read; the
// UPDATE carries the stream owner guard, so a takeover between the read and
// the write records nothing (ErrNotStreamOwner).
func ResumeSync(ctx context.Context, pool *pgxpool.Pool, gateway string, nodeID uuid.UUID, rep SyncReport, created bool) (SyncDecision, *SyncRow, error) {
	var dec SyncDecision
	var row *SyncRow
	if !rep.FromAck && !SameNode(rep.NodeID, nodeID) {
		return dec, nil, ErrSyncForeignNode
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		row, err = scanSyncRow(tx.QueryRow(ctx, `SELECT `+syncColumns+` FROM vpn_node_sync WHERE node_id = $1 FOR NO KEY UPDATE`, nodeID))
		if err != nil {
			return err
		}
		owner, err := ownsStream(ctx, tx, gateway, nodeID)
		if err != nil {
			return err
		}
		if row == nil || !owner {
			return ErrNotStreamOwner
		}
		retainedOK := true
		if rep.Durable <= math.MaxInt64 {
			if cur := int64(rep.Durable); cur > 0 && cur >= row.DurableRevision && cur <= row.DesiredRevision {
				if retainedOK, err = retained(ctx, tx, nodeID, cur, row.DesiredRevision); err != nil {
					return err
				}
			}
		}
		dec = DecideSync(row, created, rep, retainedOK)
		var store *uuid.UUID
		if !rep.FromAck {
			if id, err := uuid.Parse(rep.StoreID); err == nil {
				store = &id
			}
		}
		durable := row.DurableRevision
		if dec.AdoptDurable {
			durable = dec.Cursor
		}
		tag, err := tx.Exec(ctx, `UPDATE vpn_node_sync SET store_id = COALESCE($3, store_id),
			durable_revision = $4, sent_revision = $4,
			last_ack_at = CASE WHEN $4 > durable_revision THEN now() ELSE last_ack_at END,
			full_requested_at = CASE WHEN $5 AND full_requested_at IS NULL THEN now() ELSE full_requested_at END,
			full_requested_reason = CASE WHEN $5 AND full_requested_at IS NULL THEN $6 ELSE full_requested_reason END
			WHERE node_id = $1 AND `+ownerGuard, nodeID, gateway, store, durable, dec.Snapshot, dec.Reason)
		if err != nil {
			return fmt.Errorf("provisioning: record sync resume: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotStreamOwner
		}
		row, err = GetSyncRow(ctx, tx, nodeID)
		return err
	})
	return dec, row, err
}

// MarkSent records that revisions up to to were sent on the stream.
func MarkSent(ctx context.Context, db database.DBTX, gateway string, nodeID uuid.UUID, to int64) error {
	_, err := guarded(ctx, db, gateway, nodeID, `UPDATE vpn_node_sync SET sent_revision = $3
		WHERE node_id = $1 AND $3 <= desired_revision AND `+ownerGuard, to)
	return err
}

// RecordDeltaAck records the Agent's durable receipt of the delta
// (from, to]. The cursor stays contiguous: it moves only from from. It
// reports false (nothing changed) when the recorded cursor is not from.
func RecordDeltaAck(ctx context.Context, db database.DBTX, gateway string, nodeID uuid.UUID, from, to int64) (bool, error) {
	return guarded(ctx, db, gateway, nodeID, `UPDATE vpn_node_sync SET durable_revision = $4, last_ack_at = now(),
		sent_revision = GREATEST(sent_revision, $4)
		WHERE node_id = $1 AND durable_revision = $3 AND $4 > $3 AND $4 <= desired_revision AND `+ownerGuard, from, to)
}

// AdoptDurable raises durable_revision to the cursor the Agent reported
// when that is above the recorded one and not above desired_revision (an
// ack that was lost).
func AdoptDurable(ctx context.Context, db database.DBTX, gateway string, nodeID uuid.UUID, to int64) (bool, error) {
	return guarded(ctx, db, gateway, nodeID, `UPDATE vpn_node_sync SET durable_revision = $3, last_ack_at = now(),
		sent_revision = GREATEST(sent_revision, $3)
		WHERE node_id = $1 AND durable_revision < $3 AND $3 <= desired_revision AND `+ownerGuard, to)
}

// EnsureFirstRevision moves a sync row still at desired_revision 0 to 1
// (the empty initial state; see JoinSync), so a snapshot's target is never
// 0. It reports whether it changed the row.
func EnsureFirstRevision(ctx context.Context, db database.DBTX, gateway string, nodeID uuid.UUID) (bool, error) {
	return guarded(ctx, db, gateway, nodeID, `UPDATE vpn_node_sync SET desired_revision = 1
		WHERE node_id = $1 AND desired_revision = 0 AND `+ownerGuard)
}

// RecordSnapshotStart records the snapshot transfer the gateway starts: its
// ID and target revision, and its reason and start time (last_full_reason
// and last_full_at: "why the last full snapshot was sent"), on which
// SnapshotWait and RequestSnapshot rate-limit. It returns the database time
// of the start.
func RecordSnapshotStart(ctx context.Context, db database.DBTX, gateway string, nodeID, snapshotID uuid.UUID, target int64,
	reason string,
) (time.Time, error) {
	var at time.Time
	// The start is also kept on the node's status row, which outlives the
	// sync row, so a leave and rejoin does not reset the build limit
	// (SnapshotWait).
	err := db.QueryRow(ctx, `WITH s AS (
			UPDATE vpn_node_sync SET snapshot_id = $3, snapshot_target_revision = $4,
				sent_revision = $4, last_full_reason = $5, last_full_at = now()
			WHERE node_id = $1 AND $4 <= desired_revision AND `+ownerGuard+` RETURNING last_full_at),
		st AS (UPDATE vpn_node_status SET sync_snapshot_started_at = s.last_full_at FROM s WHERE vpn_node_status.node_id = $1)
		SELECT last_full_at FROM s`,
		nodeID, gateway, snapshotID, target, reason).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		owner, oerr := ownsStream(ctx, db, gateway, nodeID)
		switch {
		case oerr != nil:
			return at, oerr
		case !owner:
			return at, ErrNotStreamOwner
		}
		return at, fmt.Errorf("provisioning: snapshot target %d above the desired revision", target)
	}
	if err != nil {
		return at, fmt.Errorf("provisioning: record snapshot start: %w", err)
	}
	return at, nil
}

// SnapshotWait returns how long the gateway must wait before it may build
// another snapshot of the node (database clock): zero when no snapshot of
// the node was ever started (its very first cursor_unknown is never held
// back) or the last one started at least interval ago. The last start is
// the later of the sync row's last_full_at and the node status row's
// sync_snapshot_started_at, which survives LeaveSync: a node that leaves
// and joins again gets a new sync row but not a new free snapshot.
func SnapshotWait(ctx context.Context, db database.DBTX, nodeID uuid.UUID, interval time.Duration) (time.Duration, error) {
	var secs float64
	err := db.QueryRow(ctx, `SELECT COALESCE(GREATEST(extract(epoch FROM GREATEST(s.last_full_at, ns.sync_snapshot_started_at)
			+ make_interval(secs => $2) - now()), 0), 0)::float8
		FROM vpn_node_sync s LEFT JOIN vpn_node_status ns ON ns.node_id = s.node_id
		WHERE s.node_id = $1`, nodeID, interval.Seconds()).Scan(&secs)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNodeNotSynced
	}
	if err != nil {
		return 0, fmt.Errorf("provisioning: read snapshot rate limit: %w", err)
	}
	return time.Duration(secs * float64(time.Second)), nil
}

// RecordSnapshotDone records the Agent's durable receipt of a complete
// snapshot: durable_revision and snapshot_revision become its target, and a
// full request made before the content was current (asOf, database time:
// when it was read, or when content read earlier at the same desired
// revision was sent again) is cleared; a later one stays pending.
func RecordSnapshotDone(ctx context.Context, db database.DBTX, gateway string, nodeID, snapshotID uuid.UUID, target int64,
	asOf time.Time,
) (bool, error) {
	return guarded(ctx, db, gateway, nodeID, `UPDATE vpn_node_sync SET durable_revision = $4, snapshot_revision = $4,
		sent_revision = GREATEST(sent_revision, $4), last_ack_at = now(),
		full_requested_at = CASE WHEN full_requested_at <= $5 THEN NULL ELSE full_requested_at END,
		full_requested_reason = CASE WHEN full_requested_at <= $5 THEN NULL ELSE full_requested_reason END
		WHERE node_id = $1 AND snapshot_id = $3 AND snapshot_target_revision = $4 AND `+ownerGuard,
		snapshotID, target, asOf)
}

// RequestFullSync asks for a full snapshot of a sync node (an operator's
// reconciliation, a re-enrolment, or a gap the gateway found). A request
// already pending is kept. It reports whether the node syncs by revision.
func RequestFullSync(ctx context.Context, db database.DBTX, nodeID uuid.UUID, reason string) (bool, error) {
	var syncs bool
	if err := db.QueryRow(ctx, `WITH u AS (UPDATE vpn_node_sync SET full_requested_at = now(), full_requested_reason = $2
		WHERE node_id = $1 AND full_requested_at IS NULL RETURNING 1)
		SELECT EXISTS (SELECT 1 FROM vpn_node_sync WHERE node_id = $1)`, nodeID, reason).Scan(&syncs); err != nil {
		return false, fmt.Errorf("provisioning: request full sync: %w", err)
	}
	return syncs, nil
}

// RequestSnapshot is the gateway's RequestFullSync, rate-limited per node
// in the database: it refuses (false) when a snapshot for the same reason
// was started within interval, or one is pending already.
func RequestSnapshot(ctx context.Context, db database.DBTX, gateway string, nodeID uuid.UUID, reason string, interval time.Duration) (bool, error) {
	return guarded(ctx, db, gateway, nodeID, `UPDATE vpn_node_sync SET full_requested_at = now(), full_requested_reason = $3
		WHERE node_id = $1 AND full_requested_at IS NULL
		  AND NOT (last_full_reason IS NOT DISTINCT FROM $3 AND last_full_at > now() - make_interval(secs => $4))
		  AND `+ownerGuard, reason, interval.Seconds())
}

// --- reading deltas and snapshots -------------------------------------------------

// readOnlySnapshot runs f in a REPEATABLE READ READ ONLY transaction: every
// read sees one snapshot of the database.
func readOnlySnapshot(ctx context.Context, pool *pgxpool.Pool, f func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, f)
}

func multiEngineNode(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (bool, error) {
	var ok bool
	if err := db.QueryRow(ctx, `SELECT COALESCE((SELECT $2 = ANY(capabilities) FROM vpn_node_status WHERE node_id = $1), false)`,
		nodeID, CapabilityEngines).Scan(&ok); err != nil {
		return false, fmt.Errorf("provisioning: read node capabilities: %w", err)
	}
	return ok, nil
}

// syncable reports whether a live peer belongs in the Agent's desired set.
// An Agent without engines.v1 knows one engine, as for Reconcile: peers of
// other engines are left out (and so removed).
func syncable(peer *Peer, multiEngine bool) bool {
	return (peer.Status == PeerProvisioning || peer.Status == PeerActive) && (multiEngine || peer.EngineID == DefaultEngineID)
}

func probeSyncable(p *ProbePeer, multiEngine bool) bool {
	return multiEngine || p.EngineID == DefaultEngineID
}

// syncPeer is the peer as a PeerSync carries it: the mailbox's peer
// (protoPeer) plus its local expiry, not_after, when the row has one (a
// fleet installation; ADR-0048 decision 37). A session peer has none and
// is sent exactly as before. EnsurePeer and Reconcile never carry it
// (agent.proto).
func syncPeer(peer *Peer) *agentv1.Peer {
	out := protoPeer(peer)
	if peer.NotAfter != nil {
		out.NotAfter = timestamppb.New(*peer.NotAfter)
	}
	return out
}

func removeOf(id uuid.UUID, gen int64) *agentv1.PeerRemove {
	return &agentv1.PeerRemove{PeerId: id.String(), Generation: uint64(gen)} //nolint:gosec // generation >= 1 (CHECK)
}

// Delta is the node's changes in (From, To], as one PeerSync DELTA.
type Delta struct {
	From, To int64
	Upserts  []*agentv1.Peer
	Removes  []*agentv1.PeerRemove
	// Priority is 1 when any change in the range is enforcement.
	Priority uint32
}

// BuildDelta reads the node's changes after from, up to MaxDeltaRevisions
// revisions, in one REPEATABLE READ READ ONLY transaction (plan §8.2): the
// target, the changed peers and their state come from one snapshot. Each
// changed peer becomes an upsert when it is live on the node (provisioning
// or active), and otherwise a remove at its current generation; a peer
// that is not the node's (a probe peer that was replaced, or a peer that is
// gone) is removed at the highest generation of its change rows, unless it
// is one of the node's current probe peers. It returns nil when nothing is
// newer than from, and ErrCursorPruned when a revision in the range is no
// longer in the log.
func BuildDelta(ctx context.Context, pool *pgxpool.Pool, nodeID uuid.UUID, from int64) (*Delta, error) {
	var d *Delta
	err := readOnlySnapshot(ctx, pool, func(tx pgx.Tx) error {
		d = nil
		var desired int64
		if err := tx.QueryRow(ctx, `SELECT desired_revision FROM vpn_node_sync WHERE node_id = $1`, nodeID).Scan(&desired); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNodeNotSynced
			}
			return fmt.Errorf("provisioning: read desired revision: %w", err)
		}
		if desired <= from {
			return nil
		}
		to := min(desired, from+MaxDeltaRevisions)
		ok, err := retained(ctx, tx, nodeID, from, to)
		if err != nil {
			return err
		}
		if !ok {
			return ErrCursorPruned
		}
		multi, err := multiEngineNode(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT peer_id, max(priority), max(generation) FROM vpn_node_changes
			WHERE node_id = $1 AND revision > $2 AND revision <= $3 GROUP BY peer_id ORDER BY peer_id`, nodeID, from, to)
		if err != nil {
			return fmt.Errorf("provisioning: read node changes: %w", err)
		}
		type changed struct {
			id       uuid.UUID
			priority int16
			gen      int64
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (changed, error) {
			var c changed
			err := r.Scan(&c.id, &c.priority, &c.gen)
			return c, err
		})
		if err != nil {
			return fmt.Errorf("provisioning: read node changes: %w", err)
		}
		ids := make([]uuid.UUID, len(list))
		for i, c := range list {
			ids[i] = c.id
		}
		peers, err := nodePeersByID(ctx, tx, nodeID, ids)
		if err != nil {
			return err
		}
		probes, err := desiredProbePeers(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		probeByID := map[uuid.UUID]*ProbePeer{}
		for _, p := range probes {
			probeByID[p.ID] = p
		}
		d = &Delta{From: from, To: to}
		for _, c := range list {
			if c.priority > PriorityNormal {
				d.Priority = 1
			}
			if peer, ok := peers[c.id]; ok {
				if syncable(peer, multi) {
					d.Upserts = append(d.Upserts, syncPeer(peer))
				} else {
					d.Removes = append(d.Removes, removeOf(peer.ID, peer.Generation))
				}
				continue
			}
			if pp, ok := probeByID[c.id]; ok && probeSyncable(pp, multi) {
				d.Upserts = append(d.Upserts, pp.Proto())
				continue
			}
			d.Removes = append(d.Removes, removeOf(c.id, c.gen))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// nodePeersByID reads the given peers of the node (other nodes' peers are
// left out).
func nodePeersByID(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]*Peer, error) {
	out := map[uuid.UUID]*Peer{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+peerColumns+peerFrom+` WHERE p.id = ANY($2) AND p.node_id = $1`, nodeID, ids)
	if err != nil {
		return nil, fmt.Errorf("provisioning: read peers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanPeer(rows)
		if err != nil {
			return nil, fmt.Errorf("provisioning: read peers: %w", err)
		}
		out[p.ID] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("provisioning: read peers: %w", err)
	}
	return out, nil
}

// BuildPriorityRemoves reads the enforcement removes (priority 1) sealed
// above revision above, for a REMOVE_ONLY message while a snapshot is in
// transfer: removes are never held back (ADR-0048 item 3). Only removes
// whose peer is not live (anymore) are returned, at the peer's current
// generation, or the change row's for a peer that is not the node's. upTo
// is the highest revision covered: the desired revision read, at most
// MaxDeltaRevisions above above (so one message stays small).
func BuildPriorityRemoves(ctx context.Context, pool *pgxpool.Pool, nodeID uuid.UUID, above int64) (removes []*agentv1.PeerRemove, upTo int64, err error) {
	err = readOnlySnapshot(ctx, pool, func(tx pgx.Tx) error {
		removes = nil
		if err := tx.QueryRow(ctx, `SELECT desired_revision FROM vpn_node_sync WHERE node_id = $1`, nodeID).Scan(&upTo); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNodeNotSynced
			}
			return fmt.Errorf("provisioning: read desired revision: %w", err)
		}
		if upTo <= above {
			return nil
		}
		upTo = min(upTo, above+MaxDeltaRevisions)
		rows, err := tx.Query(ctx, `
			SELECT c.peer_id, COALESCE(p.generation, max(c.generation))
			FROM vpn_node_changes c
			LEFT JOIN vpn_peers p ON p.id = c.peer_id AND p.node_id = c.node_id
			WHERE c.node_id = $1 AND c.revision > $2 AND c.revision <= $3 AND c.kind = 'remove' AND c.priority = 1
			  AND (p.id IS NULL OR p.status NOT IN ('provisioning', 'active'))
			GROUP BY c.peer_id, p.generation ORDER BY c.peer_id`, nodeID, above, upTo)
		if err != nil {
			return fmt.Errorf("provisioning: read priority removes: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*agentv1.PeerRemove, error) {
			var id uuid.UUID
			var gen int64
			if err := r.Scan(&id, &gen); err != nil {
				return nil, err
			}
			return removeOf(id, gen), nil
		})
		if err != nil {
			return fmt.Errorf("provisioning: read priority removes: %w", err)
		}
		removes = list
		return nil
	})
	return removes, upTo, err
}

// syncEntry is one peer of a node's desired state: an upsert (Peer set) or
// a remove at Generation.
type syncEntry struct {
	ID         uuid.UUID
	Generation int64
	Peer       *agentv1.Peer
}

// desiredState reads the node's desired state in tx: the live peers and the
// current probe peers as upserts, and the revoking peers as removes at
// their generation; ordered by peer ID.
func desiredState(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) ([]syncEntry, error) {
	multi, err := multiEngineNode(ctx, tx, nodeID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT `+peerColumns+peerFrom+`
		WHERE p.node_id = $1 AND p.status IN ('provisioning', 'active', 'revoking') ORDER BY p.id`, nodeID)
	if err != nil {
		return nil, fmt.Errorf("provisioning: read node peers: %w", err)
	}
	var out []syncEntry
	for rows.Next() {
		peer, err := scanPeer(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("provisioning: read node peers: %w", err)
		}
		switch {
		case peer.Status == PeerRevoking:
			out = append(out, syncEntry{ID: peer.ID, Generation: peer.Generation})
		case syncable(peer, multi):
			out = append(out, syncEntry{ID: peer.ID, Generation: peer.Generation, Peer: syncPeer(peer)})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("provisioning: read node peers: %w", err)
	}
	probes, err := desiredProbePeers(ctx, tx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("provisioning: read probe peers: %w", err)
	}
	for _, pp := range probes {
		if probeSyncable(pp, multi) {
			out = append(out, syncEntry{ID: pp.ID, Generation: ProbePeerGeneration, Peer: pp.Proto()})
		}
	}
	slices.SortFunc(out, func(a, b syncEntry) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out, nil
}

// hasPending reports whether tx sees unsealed changes of the node.
func hasPending(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) (bool, error) {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_node_changes WHERE node_id = $1 AND revision IS NULL)`,
		nodeID).Scan(&ok); err != nil {
		return false, fmt.Errorf("provisioning: read pending changes: %w", err)
	}
	return ok, nil
}

// SnapshotChunk is one chunk of a snapshot.
type SnapshotChunk struct {
	Upserts []*agentv1.Peer
	Removes []*agentv1.PeerRemove
}

// Snapshot is a node's full desired state at Target.
type Snapshot struct {
	Target int64
	Chunks []SnapshotChunk
	// Entries counts the upserts and removes.
	Entries int
	// Fingerprint identifies the content (node, target, every entry); a
	// retried transfer reuses its snapshot ID only when it is unchanged.
	Fingerprint [32]byte
	// BuiltAt is the database time of the read.
	BuiltAt time.Time
}

// BuildSnapshot reads the node's full desired state at its desired
// revision T, in one REPEATABLE READ READ ONLY transaction: upserts for the
// live peers and the current probe peers, and removes at their generation
// for the peers being revoked, ordered by peer ID and cut into chunks of
// SnapshotChunkEntries (an empty set is one empty chunk). Because every
// change of a node's desired set writes a change row, the state with no
// unsealed change visible is the state at T; if one is visible it returns
// ErrPendingChanges (seal and retry).
func BuildSnapshot(ctx context.Context, pool *pgxpool.Pool, nodeID uuid.UUID) (*Snapshot, error) {
	var snap *Snapshot
	err := readOnlySnapshot(ctx, pool, func(tx pgx.Tx) error {
		snap = &Snapshot{}
		if err := tx.QueryRow(ctx, `SELECT desired_revision, now() FROM vpn_node_sync WHERE node_id = $1`, nodeID).
			Scan(&snap.Target, &snap.BuiltAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNodeNotSynced
			}
			return fmt.Errorf("provisioning: read desired revision: %w", err)
		}
		pending, err := hasPending(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		if pending {
			return ErrPendingChanges
		}
		entries, err := desiredState(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		snap.Entries = len(entries)
		h := sha256.New()
		_, _ = fmt.Fprintf(h, "routevpn snapshot %s %d\n", nodeID, snap.Target)
		chunk := SnapshotChunk{}
		n := 0
		for _, e := range entries {
			if e.Peer != nil {
				_, _ = fmt.Fprintf(h, "u %s %d %x %s %s%s\n", e.ID, e.Generation, e.Peer.GetPublicKey(),
					strings.Join(e.Peer.GetAllowedIps(), ","), e.Peer.GetEngineId(), fingerprintNotAfter(e.Peer))
				chunk.Upserts = append(chunk.Upserts, e.Peer)
			} else {
				_, _ = fmt.Fprintf(h, "r %s %d\n", e.ID, e.Generation)
				chunk.Removes = append(chunk.Removes, removeOf(e.ID, e.Generation))
			}
			if n++; n == SnapshotChunkEntries {
				snap.Chunks = append(snap.Chunks, chunk)
				chunk, n = SnapshotChunk{}, 0
			}
		}
		if n > 0 || len(snap.Chunks) == 0 {
			snap.Chunks = append(snap.Chunks, chunk)
		}
		copy(snap.Fingerprint[:], h.Sum(nil))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

// fingerprintNotAfter is the snapshot fingerprint's part for a peer's
// not_after: empty without one (a session peer's line, and so the
// fingerprint of a node without fleet installations, is what it was before
// Phase 3), else " na=" and the time in Unix nanoseconds, so a renewal that
// moves only not_after changes the snapshot's ID.
func fingerprintNotAfter(p *agentv1.Peer) string {
	if p.GetNotAfter() == nil {
		return ""
	}
	return " na=" + strconv.FormatInt(p.GetNotAfter().AsTime().UnixNano(), 10)
}

// NewSnapshotID returns a new snapshot ID for snap: an RFC 9562 version 8
// UUID whose first 48 bits are the current Unix time in milliseconds, then
// 12 random bits, and whose last 62 bits are taken from the snapshot's
// fingerprint. A new snapshot always gets a new ID (time and random bits);
// SnapshotMatches tells whether a stored ID was made for identical content.
func NewSnapshotID(snap *Snapshot) (uuid.UUID, error) {
	var id uuid.UUID
	ms := uint64(time.Now().UnixMilli())
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], ms)
	copy(id[0:6], ts[2:8])
	if _, err := rand.Read(id[6:8]); err != nil {
		return uuid.Nil, fmt.Errorf("provisioning: snapshot id: %w", err)
	}
	copy(id[8:16], snap.Fingerprint[:8])
	id[6] = (id[6] & 0x0f) | 0x80 // version 8
	id[8] = (id[8] & 0x3f) | 0x80 // variant 10
	return id, nil
}

// SnapshotMatches reports whether id was made by NewSnapshotID for content
// with snap's fingerprint.
func SnapshotMatches(id uuid.UUID, snap *Snapshot) bool {
	if id[6]>>4 != 8 || id[8]>>6 != 2 {
		return false
	}
	return id[8]&0x3f == snap.Fingerprint[0]&0x3f && bytes.Equal(id[9:16], snap.Fingerprint[1:8])
}

// DesiredDigest is the node's desired-set digest (agent-protocol.md
// "Desired-set digest") at Revision.
type DesiredDigest struct {
	Revision int64
	Digest   [32]byte
	Count    int
	// Pending: unsealed changes were visible, so the set may be newer than
	// Revision and the digest must not be compared.
	Pending bool
}

// Digest computes a desired-set digest: SHA-256 over one line
// "<peer_id> <generation>\n" per desired peer, sorted by the lower-case
// UUID text (which is byte order of the UUID); probe peers included, peers
// being revoked excluded. An empty set hashes the empty string.
func Digest(ids []uuid.UUID, gens []int64) [32]byte {
	type line struct {
		id  uuid.UUID
		gen int64
	}
	lines := make([]line, len(ids))
	for i := range ids {
		lines[i] = line{ids[i], gens[i]}
	}
	slices.SortFunc(lines, func(a, b line) int { return bytes.Compare(a.id[:], b.id[:]) })
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l.id.String() + " " + strconv.FormatInt(l.gen, 10) + "\n"))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// NodeDigest reads the node's desired set at its desired revision, in one
// REPEATABLE READ READ ONLY transaction, and returns its digest.
func NodeDigest(ctx context.Context, pool *pgxpool.Pool, nodeID uuid.UUID) (*DesiredDigest, error) {
	var out *DesiredDigest
	err := readOnlySnapshot(ctx, pool, func(tx pgx.Tx) error {
		out = &DesiredDigest{}
		if err := tx.QueryRow(ctx, `SELECT desired_revision FROM vpn_node_sync WHERE node_id = $1`, nodeID).Scan(&out.Revision); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNodeNotSynced
			}
			return fmt.Errorf("provisioning: read desired revision: %w", err)
		}
		pending, err := hasPending(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		out.Pending = pending
		entries, err := desiredState(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		var ids []uuid.UUID
		var gens []int64
		for _, e := range entries {
			if e.Peer != nil {
				ids, gens = append(ids, e.ID), append(gens, e.Generation)
			}
		}
		out.Count = len(ids)
		out.Digest = Digest(ids, gens)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// --- sealing ---------------------------------------------------------------------

// SealPending seals all of the node's pending changes, each batch in its
// own short transaction (SealChanges), and returns the number sealed.
func SealPending(ctx context.Context, pool *pgxpool.Pool, nodeID uuid.UUID) (int64, error) {
	var total int64
	for {
		var n int64
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			from, to, err := SealChanges(ctx, tx, nodeID)
			n = to - from + 1
			return err
		}); err != nil {
			return total, err
		}
		total += n
		if n < MaxSealBatch {
			return total, nil
		}
	}
}

// SealDue seals the pending changes older than age of every sync node,
// connected or not (the worker's node_sync_seal task): a gateway seals only
// the nodes it holds streams of, and the age measured on an offline node's
// pending rows would otherwise grow without bound. It returns the number of
// nodes sealed.
func SealDue(ctx context.Context, pool *pgxpool.Pool, age time.Duration) (int, error) {
	rows, err := pool.Query(ctx, `SELECT s.node_id FROM vpn_node_sync s
		WHERE EXISTS (SELECT 1 FROM vpn_node_changes c WHERE c.node_id = s.node_id AND c.revision IS NULL
		              AND c.created_at < now() - make_interval(secs => $1))
		ORDER BY s.node_id`, age.Seconds())
	if err != nil {
		return 0, fmt.Errorf("provisioning: find nodes to seal: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("provisioning: find nodes to seal: %w", err)
	}
	var errs []error
	for _, id := range ids {
		if _, err := SealPending(ctx, pool, id); err != nil && !errors.Is(err, ErrNodeNotSynced) {
			errs = append(errs, err)
		}
	}
	return len(ids), errors.Join(errs...)
}

// SyncHealth is the fleet's revision sync backlog, for the worker's gauges.
type SyncHealth struct {
	// Nodes is the number of sync nodes.
	Nodes int
	// OldestPendingSeconds is the age of the oldest unsealed change of any
	// sync node (0 when none).
	OldestPendingSeconds float64
	// LagSeconds is, over the sync nodes with an open Agent stream, the
	// largest age of the oldest sealed change the node has not durably
	// stored (0 when none). Offline nodes are left out: their backlog is
	// expected and the node alerts cover them; a connected node that lags
	// means delivery is stuck.
	LagSeconds float64
	// RevokeUnconfirmedSeconds is, over the sync nodes with an open Agent
	// stream, the age of the oldest revoking peer whose remove the node has
	// durably stored (its change row is at or below durable_revision) but
	// whose engine result has not arrived, from the later of the revocation
	// request and the sealing (0 when none). The Agent removes the key and
	// reports it within seconds; a lasting value means engine results are
	// lost or the engine keeps failing to remove the key.
	RevokeUnconfirmedSeconds float64
	// RevokePendingSeconds is the age of the oldest revoking peer of any
	// sync node, from its revocation request (0 when none): whether or not
	// the node is connected, has stored the remove, or still has its change
	// row (retention may prune it). It reads only vpn_peers, so it clears
	// only when the peer is revoked (the node's confirmed removal) or the
	// node stops syncing (decommission, or a leave, whose reconciliation
	// then owns the revocation). While it is above zero the key may still
	// be configured on the node.
	RevokePendingSeconds float64
	// MailboxRevokePendingSeconds is the same age over the peers of nodes
	// without a sync row (the mailbox path, including a node in the window
	// after it left revision sync), from vpn_peers only (0 when none).
	MailboxRevokePendingSeconds float64
}

// ReadSyncHealth reads SyncHealth (database clock).
func ReadSyncHealth(ctx context.Context, db database.DBTX) (SyncHealth, error) {
	var h SyncHealth
	if err := db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM vpn_node_sync),
		COALESCE((SELECT extract(epoch FROM now() - min(c.created_at)) FROM vpn_node_changes c
		          JOIN vpn_node_sync s ON s.node_id = c.node_id WHERE c.revision IS NULL), 0)::float8,
		COALESCE((SELECT max(extract(epoch FROM now() - (SELECT min(c.sealed_at) FROM vpn_node_changes c
		                                                 WHERE c.node_id = s.node_id AND c.revision > s.durable_revision)))
		          FROM vpn_node_sync s JOIN vpn_node_status ns ON ns.node_id = s.node_id
		          WHERE ns.stream_gateway IS NOT NULL), 0)::float8,
		COALESCE((SELECT extract(epoch FROM now() - min(GREATEST(p.revoke_requested_at, c.sealed_at)))
		          FROM vpn_node_sync s
		          JOIN vpn_node_status ns ON ns.node_id = s.node_id AND ns.stream_gateway IS NOT NULL
		          JOIN vpn_peers p ON p.node_id = s.node_id AND p.status = 'revoking'
		          JOIN vpn_node_changes c ON c.peer_id = p.id AND c.generation = p.generation AND c.node_id = s.node_id
		               AND c.kind = 'remove' AND c.revision IS NOT NULL AND c.revision <= s.durable_revision), 0)::float8,
		COALESCE((SELECT extract(epoch FROM now() - min(p.revoke_requested_at))
		          FROM vpn_node_sync s JOIN vpn_peers p ON p.node_id = s.node_id AND p.status = 'revoking'), 0)::float8,
		COALESCE((SELECT extract(epoch FROM now() - min(p.revoke_requested_at))
		          FROM vpn_nodes n JOIN vpn_peers p ON p.node_id = n.id AND p.status = 'revoking'
		          WHERE NOT EXISTS (SELECT 1 FROM vpn_node_sync s WHERE s.node_id = n.id)), 0)::float8`).
		Scan(&h.Nodes, &h.OldestPendingSeconds, &h.LagSeconds, &h.RevokeUnconfirmedSeconds, &h.RevokePendingSeconds,
			&h.MailboxRevokePendingSeconds); err != nil {
		return h, fmt.Errorf("provisioning: read sync health: %w", err)
	}
	return h, nil
}

// GatewaySyncDue returns those of the given nodes whose stream this gateway
// holds and that have something to send: a requested snapshot, sealed
// revisions not sent yet, or unsealed changes (one query per tick).
func GatewaySyncDue(ctx context.Context, db database.DBTX, gateway string, nodes []uuid.UUID) ([]uuid.UUID, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `SELECT s.node_id FROM vpn_node_sync s
		JOIN vpn_node_status ns ON ns.node_id = s.node_id AND ns.stream_gateway = $2
		WHERE s.node_id = ANY($1)
		  AND (s.full_requested_at IS NOT NULL OR s.desired_revision > s.sent_revision
		       OR EXISTS (SELECT 1 FROM vpn_node_changes c WHERE c.node_id = s.node_id AND c.revision IS NULL))`, nodes, gateway)
	if err != nil {
		return nil, fmt.Errorf("provisioning: find nodes to sync: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("provisioning: find nodes to sync: %w", err)
	}
	return ids, nil
}

// --- the legacy jobs on sync nodes ------------------------------------------------

// syncFallback is the job fallback of decision 28: on a node that syncs by
// revision, a provisioning or revocation job does not use the mailbox; it
// writes the change row for its (peer, generation) if there is none (a
// writer that read "no sync row" just before the node joined and committed
// after the join's snapshot was read), and reports synced. On other nodes
// it writes nothing and reports false: the job takes the mailbox path
// unchanged. wrote reports that the row was missing and was written. The
// lookup uses vpn_node_changes_peer_generation_idx.
func syncFallback(ctx context.Context, db database.DBTX, nodeID, peerID uuid.UUID, gen int64, kind string, priority int16) (synced, wrote bool, err error) {
	if err := db.QueryRow(ctx, `WITH ins AS (
			INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind, priority)
			SELECT $1, $2, $3, $4, $5
			WHERE EXISTS (SELECT 1 FROM vpn_node_sync WHERE node_id = $1)
			  AND NOT EXISTS (SELECT 1 FROM vpn_node_changes WHERE peer_id = $2 AND generation = $3)
			RETURNING 1)
		SELECT EXISTS (SELECT 1 FROM vpn_node_sync WHERE node_id = $1), EXISTS (SELECT 1 FROM ins)`,
		nodeID, peerID, gen, kind, priority).Scan(&synced, &wrote); err != nil {
		return false, false, fmt.Errorf("provisioning: sync fallback: %w", err)
	}
	return synced, wrote, nil
}
