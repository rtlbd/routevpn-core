package provisioning

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultIdleTTL is how long an active peer may go unused before
// SweepIdlePeers removes it (VPN_PEER_IDLE_TTL).
const DefaultIdleTTL = 24 * time.Hour

// idleSweepBatch bounds the peers one sweep transaction revokes.
const idleSweepBatch = 500

// SweepIdlePeers revokes, with reason idle, the active peers nobody used
// for ttl: no connect returned them (last_used_at) and the Agent reported
// no handshake (ADR-0028). A disconnect does not remove a peer, because
// every peer change on a 3x-ui inbound resets the sessions of all its
// clients; unused peers are removed here instead, so their removals reach
// the Agent together and it applies them in one change. It returns how
// many peers it revoked.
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

func sweepIdleBatch(ctx context.Context, pool *pgxpool.Pool, ttl time.Duration) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// SKIP LOCKED: a peer that a connect holds is in use. A connect that
		// comes after the lock waits for it, finds the peer revoking and
		// places a new one.
		rows, err := tx.Query(ctx, `
			SELECT p.id FROM vpn_peers p
			WHERE p.status = 'active' AND p.last_used_at < now() - make_interval(secs => $1)
			  AND NOT EXISTS (SELECT 1 FROM vpn_sessions s
			                  WHERE s.peer_id = p.id AND s.last_handshake_at >= now() - make_interval(secs => $1))
			ORDER BY p.last_used_at
			LIMIT $2
			FOR UPDATE OF p SKIP LOCKED`, ttl.Seconds(), idleSweepBatch)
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

// TouchPeer records that a connect returned the peer, in tx (the caller
// holds the peer's row lock).
func TouchPeer(ctx context.Context, tx pgx.Tx, peerID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE vpn_peers SET last_used_at = now() WHERE id = $1`, peerID)
	return err
}
