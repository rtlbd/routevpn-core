package provisioning

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// Engine apply results (ADR-0048 Phase 2B): Event.peer_apply carries what
// the node's engine holds after the Agent applied a revision, peer by peer
// and generation by generation. Only these results make an installation
// active or revoked on a sync node; the durable receipt (SyncAck) changes
// no peer.

// MaxApplyResults bounds the results of one PeerApplyStatus.
const MaxApplyResults = 1000

// maxApplyReason bounds a stored apply failure reason: the contract allows
// 64 characters; the column allows 500.
const maxApplyReason = 64

// Reasons a result is dropped (label values of
// routevpn_nodegw_sync_results_dropped_total).
const (
	DropInvalid          = "invalid"
	DropForeignPeer      = "foreign_peer"
	DropStale            = "stale"
	DropFutureGeneration = "future_generation"
	DropNotStreamOwner   = "not_owner"
	// DropNotSyncNode: the node has no vpn_node_sync row (it never joined,
	// or left revision sync); its peers follow the mailbox path.
	DropNotSyncNode = "not_sync_node"
	// DropRepeated: a failure result with the reason the peer's row
	// already records for its generation, within FailureRefreshInterval.
	DropRepeated = "repeated"
	// DropRemoveFailed: a failed REMOVE at the generation of a peer that
	// is no longer live (revoked or failed, for example by a mailbox
	// reconciliation after a leave, or by decommissioning): the key may
	// still be on the node. Counted apart from stale results so it can
	// alert.
	DropRemoveFailed = "remove_failed"
)

// FailureRefreshInterval: a repeated identical failure result refreshes
// apply_failed_at at most this often (the Agent resends unconfirmed
// results every 60 s and on every stream).
const FailureRefreshInterval = time.Minute

// ApplyDropReasons lists the drop reasons in a fixed order.
func ApplyDropReasons() []string {
	return []string{DropInvalid, DropForeignPeer, DropStale, DropFutureGeneration, DropNotStreamOwner, DropNotSyncNode, DropRepeated, DropRemoveFailed}
}

// Errors of ApplyResults: the whole message is refused.
var (
	ErrApplyForeignNode   = errors.New("provisioning: apply status for another node")
	ErrApplyBatchTooLarge = fmt.Errorf("provisioning: more than %d apply results", MaxApplyResults)
)

// ApplyOutcome is what one PeerApplyStatus changed.
type ApplyOutcome struct {
	// Activated, Revoked: peers made active or revoked. Failed: failures
	// recorded. Applied: other successful results (already active, or
	// a newer applied generation). Probes: probe peers marked installed.
	Activated, Revoked, Failed, Applied, Probes int
	// Dropped counts results that changed nothing, by reason.
	Dropped map[string]int
	// ReadySeconds are the session peers' creation-to-activation times,
	// ReadyFleetSeconds the fleet installations' (ADR-0048 Phase 3:
	// routevpn_vpn_peer_ready_seconds{path="fleet"}); RevokeSeconds the
	// revocations' request-to-confirmation times (database clock).
	// Observe them after the commit.
	ReadySeconds, ReadyFleetSeconds, RevokeSeconds []float64
}

func (o *ApplyOutcome) drop(reason string) {
	if o.Dropped == nil {
		o.Dropped = map[string]int{}
	}
	o.Dropped[reason]++
}

type applyResult struct {
	id     uuid.UUID
	gen    int64
	remove bool
	ok     bool
	retry  bool
	reason string
}

// cleanReason makes a node-reported reason safe to store: one line,
// printable, at most maxApplyReason bytes.
func cleanReason(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s)
	s = strings.TrimSpace(truncateUTF8(s, maxApplyReason))
	if s == "" {
		return "unspecified"
	}
	return s
}

// activateSyncSQL is activateSQL for a sync node's peer: the update is
// bound to the reporting node.
const activateSyncSQL = `UPDATE vpn_peers SET status = 'active', activated_at = now(), applied_generation = $2, last_error = NULL,
	last_apply_error = NULL, apply_failed_at = NULL
	WHERE id = $1 AND status = 'provisioning' AND generation = $2 AND node_id = $3
	RETURNING extract(epoch FROM activated_at - created_at)::float8, scope`

// ApplyResults applies a node's engine results, in one transaction, for
// the gateway that holds the node's stream, and only while the node syncs
// by revision (its vpn_node_sync row exists; a node on the mailbox path
// changes nothing this way). Every result is bound to the
// node: a result for a peer that is not the node's is dropped and counted,
// and every peer update is filtered by node_id. Peer rows are locked in
// peer ID order, like every other multi-peer transaction. For a result at
// the peer's current generation:
//
//   - UPSERT ok: applied_generation rises (never falls), a recorded apply
//     failure is cleared, and a provisioning peer becomes active (event
//     activated, detail peersync);
//   - REMOVE ok: a revoking peer becomes revoked and its open sessions
//     end, as after a RevokePeer (confirmRevoked);
//   - not ok: last_apply_error (cleaned, at most 64 characters) and
//     apply_failed_at are set and the status is kept; an event
//     command_failed is written only on the transition into failure
//     (apply_failed_at was NULL), and at most once per peer and generation,
//     so a node that alternates results cannot grow the event history; the
//     reason the row already records, again within FailureRefreshInterval,
//     writes nothing (DropRepeated).
//
// Results for an older generation, repeated results and results for final
// peers change nothing (results are resent after a reconnect); results for
// a newer generation than the Core issued are dropped. An ok UPSERT of one
// of the node's probe peers marks it installed. A message for another node,
// or with more than MaxApplyResults results, is refused whole.
func ApplyResults(ctx context.Context, pool *pgxpool.Pool, gateway string, nodeID uuid.UUID, st *agentv1.PeerApplyStatus) (ApplyOutcome, error) {
	var out ApplyOutcome
	if !SameNode(st.GetNodeId(), nodeID) {
		return out, ErrApplyForeignNode
	}
	if len(st.GetResults()) > MaxApplyResults {
		return out, ErrApplyBatchTooLarge
	}
	var list []applyResult
	for _, r := range st.GetResults() {
		id, err := uuid.Parse(r.GetPeerId())
		if err != nil || r.GetGeneration() == 0 || r.GetGeneration() > math.MaxInt64 ||
			(r.GetOp() != agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT && r.GetOp() != agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE) {
			out.drop(DropInvalid)
			continue
		}
		gen := int64(r.GetGeneration()) //nolint:gosec // checked against MaxInt64 above
		list = append(list, applyResult{id: id, gen: gen, remove: r.GetOp() == agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE,
			ok: r.GetOk(), retry: r.GetRetryable(), reason: r.GetReason()})
	}
	if len(list) == 0 {
		return out, nil
	}
	// Peer ID order (the lock order), then generation.
	slices.SortStableFunc(list, func(a, b applyResult) int {
		if c := bytes.Compare(a.id[:], b.id[:]); c != 0 {
			return c
		}
		return cmp.Compare(a.gen, b.gen)
	})
	ids := make([]uuid.UUID, 0, len(list))
	for _, r := range list {
		if len(ids) == 0 || ids[len(ids)-1] != r.id {
			ids = append(ids, r.id)
		}
	}
	probes, err := ProbePeerIDs(ctx, pool, nodeID)
	if err != nil {
		return out, fmt.Errorf("provisioning: read probe peers: %w", err)
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		out = ApplyOutcome{Dropped: out.Dropped}
		type state struct {
			status PeerStatus
			gen    int64
		}
		rows, err := tx.Query(ctx, `SELECT id, status, generation FROM vpn_peers WHERE id = ANY($2) AND node_id = $1
			ORDER BY id FOR UPDATE`, nodeID, ids)
		if err != nil {
			return fmt.Errorf("provisioning: lock peers: %w", err)
		}
		peers := map[uuid.UUID]*state{}
		for rows.Next() {
			var id uuid.UUID
			var s state
			if err := rows.Scan(&id, &s.status, &s.gen); err != nil {
				rows.Close()
				return fmt.Errorf("provisioning: lock peers: %w", err)
			}
			peers[id] = &s
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("provisioning: lock peers: %w", err)
		}
		var owner, syncs bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_node_status WHERE node_id = $1 AND stream_gateway = $2),
			EXISTS (SELECT 1 FROM vpn_node_sync WHERE node_id = $1)`, nodeID, gateway).Scan(&owner, &syncs); err != nil {
			return fmt.Errorf("provisioning: read stream owner: %w", err)
		}
		if !owner || !syncs {
			reason := DropNotStreamOwner
			if owner {
				reason = DropNotSyncNode
			}
			for range list {
				out.drop(reason)
			}
			return nil
		}
		for _, r := range list {
			p, ok := peers[r.id]
			if !ok {
				if probes[r.id] {
					if r.ok && !r.remove {
						if err := MarkProbePeerInstalled(ctx, tx, r.id); err != nil {
							return fmt.Errorf("provisioning: mark probe peer installed: %w", err)
						}
						out.Probes++
					}
					continue
				}
				out.drop(DropForeignPeer)
				continue
			}
			switch {
			case r.gen > p.gen:
				out.drop(DropFutureGeneration)
				continue
			case r.gen < p.gen:
				out.drop(DropStale)
				continue
			}
			// Keep the status this transaction left, for a repeated result.
			if p.status, err = applyOne(ctx, tx, nodeID, r, p.status, &out); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ApplyOutcome{Dropped: out.Dropped}, err
	}
	return out, nil
}

// applyOne applies one result at the peer's current generation and
// returns the peer's status afterwards.
func applyOne(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, r applyResult, status PeerStatus, out *ApplyOutcome) (PeerStatus, error) {
	switch {
	case r.ok && !r.remove:
		if status != PeerProvisioning && status != PeerActive {
			out.drop(DropStale)
			return status, nil
		}
		if status == PeerProvisioning {
			var secs float64
			var scope string
			err := tx.QueryRow(ctx, activateSyncSQL, r.id, r.gen, nodeID).Scan(&secs, &scope)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return status, fmt.Errorf("provisioning: activate peer: %w", err)
			}
			if err == nil {
				from := PeerProvisioning
				if err := recordEvent(ctx, tx, r.id, "activated", &from, PeerActive, r.gen, "peersync"); err != nil {
					return status, fmt.Errorf("provisioning: record activation: %w", err)
				}
				out.Activated++
				if scope == ScopeFleet {
					out.ReadyFleetSeconds = append(out.ReadyFleetSeconds, secs)
				} else {
					out.ReadySeconds = append(out.ReadySeconds, secs)
				}
				return PeerActive, nil
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE vpn_peers SET applied_generation = GREATEST(applied_generation, $2),
			last_apply_error = NULL, apply_failed_at = NULL
			WHERE id = $1 AND node_id = $3 AND generation = $2 AND (applied_generation < $2 OR last_apply_error IS NOT NULL)`,
			r.id, r.gen, nodeID)
		if err != nil {
			return status, fmt.Errorf("provisioning: record applied generation: %w", err)
		}
		if tag.RowsAffected() > 0 {
			out.Applied++
		} else {
			out.drop(DropStale)
		}
		return status, nil
	case r.ok && r.remove:
		if status != PeerRevoking {
			out.drop(DropStale)
			return status, nil
		}
		ok, secs, err := confirmRevoked(ctx, tx, r.id, r.gen, nodeID, "peersync")
		if err != nil {
			return status, err
		}
		if !ok {
			out.drop(DropStale)
			return status, nil
		}
		out.Revoked++
		out.RevokeSeconds = append(out.RevokeSeconds, secs)
		return PeerRevoked, nil
	}
	if !status.Live() {
		if r.remove && (status == PeerRevoked || status == PeerFailed) {
			out.drop(DropRemoveFailed)
			return status, nil
		}
		out.drop(DropStale)
		return status, nil
	}
	reason := cleanReason(r.reason)
	// One event per peer and generation, on the transition into failure:
	// a later failure only updates the reason and time. The same failure
	// again within FailureRefreshInterval writes nothing (the Agent resends
	// unconfirmed results on every stream and every minute; a repeat must
	// not rewrite the row).
	var repeated, event bool
	if err := tx.QueryRow(ctx, `WITH old AS (
			SELECT apply_failed_at, last_apply_error IS NOT DISTINCT FROM $3
				AND apply_failed_at > now() - make_interval(secs => $5) AS repeated
			FROM vpn_peers WHERE id = $1 AND node_id = $4 AND generation = $2),
		upd AS (UPDATE vpn_peers p SET last_apply_error = $3, apply_failed_at = now()
			FROM old WHERE p.id = $1 AND NOT old.repeated)
		SELECT repeated, NOT repeated AND apply_failed_at IS NULL AND NOT EXISTS (SELECT 1 FROM vpn_peer_events e
			WHERE e.peer_id = $1 AND e.generation = $2 AND e.event = 'command_failed' AND e.detail LIKE 'peersync %')
		FROM old`,
		r.id, r.gen, reason, nodeID, FailureRefreshInterval.Seconds()).Scan(&repeated, &event); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			out.drop(DropStale)
			return status, nil
		}
		return status, fmt.Errorf("provisioning: record apply failure: %w", err)
	}
	if repeated {
		out.drop(DropRepeated)
		return status, nil
	}
	out.Failed++
	if !event {
		return status, nil
	}
	op := "upsert"
	if r.remove {
		op = "remove"
	}
	detail := "peersync " + op + " failed: " + reason
	if !r.retry {
		detail += " (not retried)"
	}
	return status, recordEvent(ctx, tx, r.id, "command_failed", &status, status, r.gen, detail)
}

// confirmRevoked makes a revoking peer of the given generation revoked, in
// tx, and ends its open sessions (sessions.CloseForPeer); it reports
// whether it changed the peer and, bound to a node (nodeID not Nil; the
// sync path), the seconds from the revocation request to now. It is the
// common step of RevokePeer, a reconciliation and an engine apply result.
func confirmRevoked(ctx context.Context, tx pgx.Tx, peerID uuid.UUID, gen int64, nodeID uuid.UUID, detail string) (bool, float64, error) {
	var secs float64
	if nodeID == uuid.Nil {
		tag, err := tx.Exec(ctx, `UPDATE vpn_peers SET status = 'revoked', revoked_at = now(), applied_generation = $2, last_error = NULL
		WHERE id = $1 AND status = 'revoking' AND generation = $2`, peerID, gen)
		if err != nil || tag.RowsAffected() == 0 {
			return false, 0, err
		}
	} else {
		err := tx.QueryRow(ctx, `UPDATE vpn_peers SET status = 'revoked', revoked_at = now(), applied_generation = $2, last_error = NULL,
			last_apply_error = NULL, apply_failed_at = NULL
			WHERE id = $1 AND status = 'revoking' AND generation = $2 AND node_id = $3
			RETURNING extract(epoch FROM revoked_at - revoke_requested_at)::float8`, peerID, gen, nodeID).Scan(&secs)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, 0, nil
		}
		if err != nil {
			return false, 0, fmt.Errorf("provisioning: confirm revocation: %w", err)
		}
	}
	if err := sessions.CloseForPeer(ctx, tx, peerID); err != nil {
		return false, 0, err
	}
	from := PeerRevoking
	if err := recordEvent(ctx, tx, peerID, "revoked", &from, PeerRevoked, gen, detail); err != nil {
		return false, 0, err
	}
	return true, secs, nil
}
