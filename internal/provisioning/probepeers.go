package provisioning

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Permanent connection-probe peers (ADR-0039, migration 00039). The
// connection probe (internal/nodeprobe) keeps one peer per node and engine
// on the node, so that a probe adds nothing to the inbound and does not
// reset its customers' sessions (ADR-0028). They are part of the node's
// desired peers (handleReconcile) but are no vpn_peers rows: they hold no
// capacity, open no sessions and count no usage.

// ProbePeerGeneration is the generation of every probe peer. A probe peer
// never changes: another one, with a new ID, replaces it. Its removal uses
// ProbePeerGeneration+1.
const ProbePeerGeneration = 1

// ProbePeer is a node's permanent connection-probe peer.
type ProbePeer struct {
	ID       uuid.UUID
	NodeID   uuid.UUID
	EngineID string
	// PublicKey is the probe's X25519 public key; PrivateKeySealed its
	// private key, sealed by the prober (never stored in clear).
	PublicKey        []byte
	PrivateKeySealed []byte
	// Address and AddressV6 (nil unless dual stack) are the pools' probe
	// addresses (ipam.ProbeAddress) when the peer was made.
	Address     netip.Prefix
	AddressV6   *netip.Prefix
	CreatedAt   time.Time
	InstalledAt *time.Time
}

// AllowedIPs returns the peer's tunnel addresses as the Agent applies them.
func (p *ProbePeer) AllowedIPs() []string {
	out := []string{p.Address.String()}
	if p.AddressV6 != nil {
		out = append(out, p.AddressV6.String())
	}
	return out
}

// Proto is the peer as the Agent's EnsurePeer and Reconcile carry it.
func (p *ProbePeer) Proto() *agentv1.Peer {
	engine := ""
	if p.EngineID != DefaultEngineID {
		engine = p.EngineID
	}
	return &agentv1.Peer{PeerId: p.ID.String(), PublicKey: p.PublicKey, EngineId: engine,
		AllowedIps: p.AllowedIPs(), Generation: ProbePeerGeneration}
}

// probePeerColumns select a vpn_probe_peers row aliased pp.
const probePeerColumns = `pp.id, pp.node_id, pp.engine_id, pp.public_key, pp.private_key_sealed, pp.address, pp.address_v6,
	pp.created_at, pp.installed_at`

func scanProbePeer(row pgx.Row) (*ProbePeer, error) {
	var p ProbePeer
	err := row.Scan(&p.ID, &p.NodeID, &p.EngineID, &p.PublicKey, &p.PrivateKeySealed, &p.Address, &p.AddressV6,
		&p.CreatedAt, &p.InstalledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// GetProbePeer returns the node's probe peer for the engine, or nil.
func GetProbePeer(ctx context.Context, db database.DBTX, nodeID uuid.UUID, engineID string) (*ProbePeer, error) {
	return scanProbePeer(db.QueryRow(ctx, `SELECT `+probePeerColumns+` FROM vpn_probe_peers pp WHERE pp.node_id = $1 AND pp.engine_id = $2`,
		nodeID, engineID))
}

// ReplaceProbePeer stores p as the node's probe peer for its engine and
// returns the one it replaced (nil if none), which the caller removes from
// the node. Both happen in one transaction. On a node that syncs by
// revision the same transaction records an upsert of the new peer and a
// remove of the replaced one (generation ProbePeerGeneration+1) in the
// change log (ADR-0048 decision 26 as amended), so the node's snapshots and
// deltas carry its probe peers; the caller then uses no mailbox command.
func ReplaceProbePeer(ctx context.Context, db *pgxpool.Pool, p *ProbePeer) (old *ProbePeer, err error) {
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		old, err = scanProbePeer(tx.QueryRow(ctx, `DELETE FROM vpn_probe_peers pp WHERE pp.node_id = $1 AND pp.engine_id = $2
			RETURNING `+probePeerColumns, p.NodeID, p.EngineID))
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO vpn_probe_peers (id, node_id, engine_id, public_key, private_key_sealed, address, address_v6)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING created_at`,
			p.ID, p.NodeID, p.EngineID, p.PublicKey, p.PrivateKeySealed, p.Address, p.AddressV6).Scan(&p.CreatedAt); err != nil {
			return err
		}
		if old != nil {
			if err := writeChange(ctx, tx, p.NodeID, old.ID, ProbePeerGeneration+1, ChangeRemove, PriorityNormal); err != nil {
				return err
			}
		}
		return writeChange(ctx, tx, p.NodeID, p.ID, ProbePeerGeneration, ChangeUpsert, PriorityNormal)
	})
	return old, err
}

// ProbePeerInstalled reports whether the probe peer was confirmed on its
// node (installed_at set); false for an unknown peer.
func ProbePeerInstalled(ctx context.Context, db database.DBTX, id uuid.UUID) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx, `SELECT installed_at IS NOT NULL FROM vpn_probe_peers WHERE id = $1`, id).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return ok, err
}

// MarkProbePeerInstalled records that the Agent confirmed the peer.
func MarkProbePeerInstalled(ctx context.Context, db database.DBTX, id uuid.UUID) error {
	_, err := db.Exec(ctx, `UPDATE vpn_probe_peers SET installed_at = now() WHERE id = $1 AND installed_at IS NULL`, id)
	return err
}

// ProbePeerIDs returns the IDs of the node's probe peers. Their handshakes
// and usage are not a customer's: the node gateway leaves them out.
func ProbePeerIDs(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := db.Query(ctx, `SELECT id FROM vpn_probe_peers WHERE node_id = $1`, nodeID)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// desiredProbePeers returns the node's probe peers that belong on it: those
// whose addresses are still their pools' probe addresses (a peer made for
// an earlier pool is left out, so the Agent removes it). The address
// expressions mirror ipam.ProbeAddress.
func desiredProbePeers(ctx context.Context, db database.DBTX, nodeID uuid.UUID) ([]*ProbePeer, error) {
	rows, err := db.Query(ctx, `
		SELECT `+probePeerColumns+`
		FROM vpn_probe_peers pp
		JOIN ip_pools p4 ON p4.node_id = pp.node_id AND p4.engine_id = pp.engine_id AND p4.family = 4
		LEFT JOIN ip_pools p6 ON p6.node_id = pp.node_id AND p6.engine_id = pp.engine_id AND p6.family = 6
		WHERE pp.node_id = $1
		  AND pp.address = set_masklen(broadcast(p4.cidr) - 1, 32)
		  AND pp.address_v6 IS NOT DISTINCT FROM CASE WHEN p6.cidr IS NULL THEN NULL ELSE set_masklen(broadcast(p6.cidr), 128) END
		ORDER BY pp.id`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ProbePeer
	for rows.Next() {
		p, err := scanProbePeer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
