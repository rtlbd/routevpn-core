package provisioning

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// RevokeNodeDecommissioned is the revocation reason of peers that were
// still provisioning or active when their node was decommissioned.
const RevokeNodeDecommissioned = "node_decommissioned"

// retiredDetail is the event detail of a revocation the Core confirmed
// itself because the node's Agent never will.
const retiredDetail = "node decommissioned; removal not confirmed by the Agent"

// RetiredPeers counts what RetireNodePeers changed, by the status each peer
// had before.
type RetiredPeers struct {
	Provisioning int
	Active       int
	Revoking     int
}

// Total is the number of peers revoked.
func (r RetiredPeers) Total() int { return r.Provisioning + r.Active + r.Revoking }

// LockNodePeers locks the node's live peers in ID order, in tx. A caller
// that will also lock the node row takes these locks first: Connect locks a
// device's live peer before the node row (scheduler.Lock), so the reverse
// order could deadlock against it.
func LockNodePeers(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT id FROM vpn_peers WHERE node_id = $1 AND status IN ('provisioning', 'active', 'revoking')
		ORDER BY id FOR UPDATE`, nodeID)
	if err != nil {
		return err
	}
	_, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	return err
}

// RetireNodePeers marks every live peer of a decommissioned node revoked,
// in tx. It is the Core's stand-in for the Agent's confirmation, which will
// never come: the node's certificates are revoked in the same transaction.
//
// It follows the state machine (docs/architecture/control-plane.md): a
// provisioning or active peer is moved to revoking with a new generation
// (reason node_decommissioned) and then to revoked; a revoking peer keeps
// its reason and generation and becomes revoked. Both steps are recorded as
// peer events. applied_generation is left alone: the Agent applied nothing.
// Released addresses are quarantined by IPAM from revoked_at like any other
// (they are never reused anyway: the node gets no peers again), and open
// sessions are closed as sessions.CloseForPeer does.
//
// On a node that syncs by revision, each peer that was provisioning or
// active gets a pending removal in the change log (priority 1); a revoking
// peer got its removal when it was requested.
//
// Pending provision and revoke jobs of these peers find them revoked and do
// nothing. The caller has locked the node's live peers (LockNodePeers) and
// then the node's row (FOR NO KEY UPDATE), and the node is not enabled, so
// no new peer can be placed on it. Peers created by a transaction that
// committed between those two locks are locked here, in ID order like
// every other multi-peer transaction. It is set-based so a full node
// (20 000 peers) fits one request.
func RetireNodePeers(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) (RetiredPeers, error) {
	var out RetiredPeers
	rows, err := tx.Query(ctx, `SELECT id FROM vpn_peers WHERE node_id = $1 AND status IN ('provisioning', 'active', 'revoking')
		ORDER BY id FOR UPDATE`, nodeID)
	if err != nil {
		return out, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) == 0 {
		return out, err
	}
	// One statement: the old status comes from the locked rows (a FROM
	// subquery reads them before the update).
	rows, err = tx.Query(ctx, `
		UPDATE vpn_peers p SET status = 'revoked',
		       generation = CASE WHEN old.status = 'revoking' THEN p.generation ELSE p.generation + 1 END,
		       revoke_requested_at = COALESCE(p.revoke_requested_at, now()),
		       revoke_reason = COALESCE(p.revoke_reason, $2),
		       revoked_at = now(), last_error = NULL
		FROM (SELECT id, status FROM vpn_peers WHERE id = ANY($1)) old
		WHERE p.id = old.id AND old.status IN ('provisioning', 'active', 'revoking')
		RETURNING p.id, old.status, p.generation`, ids, RevokeNodeDecommissioned)
	if err != nil {
		return out, err
	}
	type changed struct {
		id   uuid.UUID
		from PeerStatus
		gen  int64
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (changed, error) {
		var c changed
		err := r.Scan(&c.id, &c.from, &c.gen)
		return c, err
	})
	if err != nil {
		return out, err
	}
	var reqIDs, allIDs []uuid.UUID
	var reqFrom []string
	var reqGen, allGen []int64
	for _, c := range list {
		switch c.from {
		case PeerProvisioning:
			out.Provisioning++
		case PeerActive:
			out.Active++
		case PeerRevoking:
			out.Revoking++
		case PeerRevoked, PeerFailed:
			// Not selected.
		}
		if c.from != PeerRevoking {
			reqIDs, reqFrom, reqGen = append(reqIDs, c.id), append(reqFrom, string(c.from)), append(reqGen, c.gen)
		}
		allIDs, allGen = append(allIDs, c.id), append(allGen, c.gen)
	}
	// History in order: revoke_requested (for peers that were live), then
	// revoked. Two statements, so the identity values keep that order.
	if len(reqIDs) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation, detail)
			SELECT id, 'revoke_requested', f, 'revoking', g, $4 FROM unnest($1::uuid[], $2::text[], $3::bigint[]) AS t(id, f, g)
			ORDER BY id`, reqIDs, reqFrom, reqGen, RevokeNodeDecommissioned); err != nil {
			return out, err
		}
		// On a node that syncs by revision, one removal per peer that was
		// live, at its new generation, in one statement (changes.go). A
		// revoking peer's removal was recorded when it was requested.
		if err := writeChanges(ctx, tx, nodeID, reqIDs, reqGen, ChangeRemove, RevokePriority(RevokeNodeDecommissioned)); err != nil {
			return out, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation, detail)
		SELECT id, 'revoked', 'revoking', 'revoked', g, $3 FROM unnest($1::uuid[], $2::bigint[]) AS t(id, g)
		ORDER BY id`, allIDs, allGen, retiredDetail); err != nil {
		return out, err
	}
	// As sessions.CloseForPeer, for every retired peer at once.
	if _, err := tx.Exec(ctx, `UPDATE vpn_sessions SET ended_at = GREATEST(now(), last_handshake_at), end_reason = 'peer_revoked'
		WHERE id IN (SELECT id FROM vpn_sessions WHERE peer_id = ANY($1) AND ended_at IS NULL ORDER BY peer_id FOR UPDATE)`, allIDs); err != nil {
		return out, err
	}
	return out, nil
}

// ExpireNodeCommands expires the node's undelivered Agent commands, in tx,
// so no gateway sends them; the jobs that wrote them retry or find their
// peers final. It returns the number expired.
func ExpireNodeCommands(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE agent_commands SET status = 'expired' WHERE node_id = $1 AND status IN ('pending', 'sent')`, nodeID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
