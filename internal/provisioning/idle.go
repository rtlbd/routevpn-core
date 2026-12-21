package provisioning

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// DefaultIdleTTL is how long an active peer may go unused before
// SweepIdlePeers removes it (VPN_PEER_IDLE_TTL).
const DefaultIdleTTL = 24 * time.Hour

// idleSweepBatch bounds the peers one sweep transaction revokes.
const idleSweepBatch = 500

// MaxReportingGap is the longest a node may be unable to report handshakes
// before the idle clocks of its peers start again (RestartIdleClocks).
//
// The Core drops a handshake that is older than sessions.Timeout when it
// arrives, so after a longer gap it cannot tell "not used" from "used, but
// the node could not say so". The limit is half that window, not all of
// it: the gap is measured between two heartbeats, while handshakes arrive
// on the Agent's stream, which comes back on its own schedule, and carry
// the node's clock. With the whole window, a handshake from the start of a
// gap of eight to ten minutes could arrive too old and be lost without a
// clock restarting.
const MaxReportingGap = sessions.Timeout / 2

// SweepIdlePeers revokes, with reason idle, the active peers nobody used
// for ttl: their idle clock (last_used_at) started that long ago and the
// Agent reported no handshake since (ADR-0028). A disconnect does not
// remove a peer, because every peer change on a 3x-ui inbound resets the
// sessions of all its clients; unused peers are removed here instead, so
// their removals reach the Agent together and it applies them in one
// change. It returns how many peers it revoked.
//
// Only session peers are swept. A fleet installation (ADR-0048 Phase 3) is
// one of a device's installations on every fleet node and is used on one
// node at a time, so a sweep by handshake would revoke almost all of them
// every day (plan gap 6); fleet installations are removed only when the
// device loses its entitlement or its fleet address is reclaimed, or the
// node leaves the fleet.
//
// "The node did not report a handshake" must not be read as "the customer
// did not use the VPN" (ADR-0028, amendment of 2026-12-13). Two rules keep
// them apart:
//
//   - only peers of a node that is reporting now are considered: healthy,
//     with a heartbeat and a confirmed stream within StreamFreshness.
//     Handshakes arrive on the stream only, so a node that still sends
//     heartbeats but has no stream is not reporting either. Nothing is
//     revoked on a node that is away, however long, and nothing at all when
//     the worker starts after an outage or a restore that goes back more
//     than StreamFreshness (every stored heartbeat is too old then; after a
//     shorter one the sweep runs as usual);
//   - time the node could not report does not count: the heartbeat that
//     ends a gap longer than MaxReportingGap starts the idle clocks of the
//     node's peers again (nodes.Service.Heartbeat, RestartIdleClocks), in
//     the transaction that makes the node count as reporting.
func SweepIdlePeers(ctx context.Context, pool *pgxpool.Pool, ttl time.Duration) (int, error) {
	total := 0
	for {
		n, err := sweepIdleBatch(ctx, pool, ttl)
		total += n
		if err != nil || n < idleSweepBatch {
			return total, err
		}
	}
}

// idleSweepSQL selects a batch of idle active session peers ($1 the TTL
// in seconds, $2 the batch, $3 StreamFreshness in seconds). Its predicate
// matches vpn_peers_session_active_last_used_idx (migration 00059), so
// fleet installations are never walked (TestIdleSweepUsesTheSessionIndex).
const idleSweepSQL = `
			SELECT p.id FROM vpn_peers p
			JOIN vpn_node_status ns ON ns.node_id = p.node_id
			WHERE p.status = 'active' AND p.scope = 'session' AND p.last_used_at < now() - make_interval(secs => $1)
			  AND ns.health = 'healthy'
			  AND ns.last_heartbeat_at > now() - make_interval(secs => $3)
			  AND ns.stream_seen_at > now() - make_interval(secs => $3)
			  AND NOT EXISTS (SELECT 1 FROM vpn_sessions s
			                  WHERE s.peer_id = p.id AND s.last_handshake_at >= now() - make_interval(secs => $1))
			ORDER BY p.last_used_at
			LIMIT $2
			FOR UPDATE OF p SKIP LOCKED`

func sweepIdleBatch(ctx context.Context, pool *pgxpool.Pool, ttl time.Duration) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// SKIP LOCKED: a peer that a connect holds is in use. A connect that
		// comes after the lock waits for it, finds the peer revoking and
		// places a new one.
		//
		// The node's status is read in the same statement as the peer's
		// clock. A heartbeat that ends a long gap restarts the clocks in
		// the transaction that makes the node healthy and fresh again, so
		// one snapshot never holds a reporting node with clocks from before
		// its gap.
		rows, err := tx.Query(ctx, idleSweepSQL, ttl.Seconds(), idleSweepBatch, StreamFreshness.Seconds())
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			ok, err := RequestRevoke(ctx, tx, id, RevokeIdle)
			if err != nil {
				return err
			}
			if ok {
				n++
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// TouchPeer starts the peer's idle clock again because a connect returned
// it, in tx (the caller holds the peer's row lock).
func TouchPeer(ctx context.Context, tx pgx.Tx, peerID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE vpn_peers SET last_used_at = now() WHERE id = $1`, peerID)
	return err
}

// LockIdleClocks locks, in ID order, the peers of the node that have an
// idle clock (provisioning and active session peers: a provisioning peer
// keeps its clock when it becomes active) and returns their IDs for
// RestartIdleClocks. Fleet installations are not swept for idleness
// (SweepIdlePeers), so their clocks are neither locked nor restarted: a
// fleet node's heartbeat after a gap would otherwise lock and update up to
// 65,000 rows.
//
// A caller that also locks the node's status row takes these locks first.
// The only transactions that hold peer rows and a status row are
// Decommission (LockNodePeers, the node row, then the status row) and the
// heartbeat that restarts idle clocks (these peers, then the status row);
// Connect locks peers and the node row but never a status row. The lock is
// FOR NO KEY UPDATE, what the update of last_used_at takes anyway, so it
// does not block the foreign-key checks of sessions, events and usage
// rows.
func LockIdleClocks(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM vpn_peers WHERE node_id = $1 AND scope = 'session' AND status IN ('provisioning', 'active')
		ORDER BY id FOR NO KEY UPDATE`, nodeID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// RestartIdleClocks starts the idle clocks of the given peers again, in
// tx: their node could not report handshakes for longer than
// MaxReportingGap, so the time until now says nothing about their use. The
// caller locked the peers with LockIdleClocks in the same transaction, so
// the update waits for no lock. It is one statement for a whole node
// (nodes.MaxPeers rows at most) and runs only on the heartbeat that ends a
// gap, never on every heartbeat. nodes.Service.Heartbeat calls it before it
// locks the node's status row, so the row is not held while this runs. It
// returns the number of clocks restarted.
func RestartIdleClocks(ctx context.Context, tx pgx.Tx, peerIDs []uuid.UUID) (int, error) {
	if len(peerIDs) == 0 {
		return 0, nil
	}
	// GREATEST: a connect that started after this transaction and touched
	// the peer before it was locked here has the later time.
	tag, err := tx.Exec(ctx, `UPDATE vpn_peers SET last_used_at = GREATEST(last_used_at, now())
		WHERE id = ANY($1) AND status IN ('provisioning', 'active')`, peerIDs)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
