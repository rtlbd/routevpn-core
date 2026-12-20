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

// ProbeRanges is a subquery, for LEFT JOIN LATERAL ProbeRanges r ON true
// after a FROM item pr(node_id, engine_id) naming the engine, that yields
// the address ranges whose probe addresses (ipam.ProbeAddress) the
// engine's probe peer uses: r.r4 and r.r6 (cidr; NULL when there is none),
// and r.fleet.
//
// An engine's ranges are its pools (ip_pools), as before ADR-0048 Phase 3.
// A fleet engine has no pool (owner decision D1): when the engine's
// reported IPv4 subnet is the IPv4 fleet range and no pool equals it (a
// converted node may keep an older pool with history, which cannot be
// deleted), its ranges are the fleet ranges instead, r.fleet is true, and
// the probe peer gets the fleet probe address 10.200.255.254 (which fleet
// IPAM never hands out) and, if the engine's IPv6 subnet is the IPv6 fleet
// range, that range's probe address. The choice follows the engine's
// subnet, not the fleet_address.v1 capability, so a flapping capability
// never replaces the probe peer (a peer change on the engine). An engine
// whose pool equals its subnet keeps the pool path exactly, whatever the
// range.
const ProbeRanges = `(SELECT CASE WHEN x.fleet THEN x.f4 ELSE x.p4 END AS r4, CASE WHEN x.fleet THEN x.f6 ELSE x.p6 END AS r6, x.fleet
	FROM (SELECT p4.cidr AS p4, p6.cidr AS p6, f4.cidr AS f4, f6.cidr AS f6,
	             COALESCE(e.ipv4_subnet = f4.cidr AND p4.cidr IS DISTINCT FROM e.ipv4_subnet, false) AS fleet
	      FROM (SELECT 1) one
	      LEFT JOIN vpn_node_engines e ON e.node_id = pr.node_id AND e.engine_id = pr.engine_id
	      LEFT JOIN ip_pools p4 ON p4.node_id = pr.node_id AND p4.engine_id = pr.engine_id AND p4.family = 4
	      LEFT JOIN ip_pools p6 ON p6.node_id = pr.node_id AND p6.engine_id = pr.engine_id AND p6.family = 6
	      LEFT JOIN vpn_fleet_pools f4 ON f4.family = 4
	      LEFT JOIN vpn_fleet_pools f6 ON f6.family = 6 AND f6.cidr = e.ipv6_subnet) x)`

// desiredProbePeers returns the node's probe peers that belong on it: those
// whose addresses are still the probe addresses of their engine's ranges
// (ProbeRanges: its pools, or the fleet ranges on a fleet engine); a
// peer made for an earlier pool is left out, so the Agent removes it. The
// address expressions mirror ipam.ProbeAddress.
func desiredProbePeers(ctx context.Context, db database.DBTX, nodeID uuid.UUID) ([]*ProbePeer, error) {
	rows, err := db.Query(ctx, `
		SELECT `+probePeerColumns+`
		FROM vpn_probe_peers pp
		CROSS JOIN LATERAL (SELECT pp.node_id, pp.engine_id) pr
		LEFT JOIN LATERAL `+ProbeRanges+` r ON true
		WHERE pp.node_id = $1 AND r.r4 IS NOT NULL
		  AND pp.address = set_masklen(broadcast(r.r4) - 1, 32)
		  AND pp.address_v6 IS NOT DISTINCT FROM CASE WHEN r.r6 IS NULL THEN NULL ELSE set_masklen(broadcast(r.r6), 128) END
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
