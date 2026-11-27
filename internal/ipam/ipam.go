// Package ipam allocates tunnel addresses for VPN peers from per-node pools.
//
// A node has one IPv4 pool (the schema keeps the family for IPv6 later).
// The first host address is the node's own tunnel address; network and
// broadcast addresses are never allocated. Addresses are unique among the
// peers that may still exist on the node (a partial unique index), and a
// released address (revoked peer, or a failed one whose state on the node is
// unknown) is quarantined for Quarantine before reuse so that stale client
// configurations cannot collide. Allocation takes the lowest free
// address under a row lock on the pool. Design: docs/modules/ipam.md.
//
// Locking order: the vpn_nodes row (by the caller), then the ip_pools row.
package ipam

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Quarantine is how long a released address stays unavailable.
const Quarantine = 24 * time.Hour

// Prefix limits for IPv4 pools (mirrored by a CHECK in migration 00013).
const (
	MinPrefixBits = 16
	MaxPrefixBits = 29
)

// Errors.
var (
	ErrNoPool        = errors.New("ipam: the node has no address pool")
	ErrPoolExhausted = errors.New("ipam: the address pool is exhausted")
	ErrInvalidPrefix = errors.New("ipam: invalid pool prefix")
	ErrPoolInUse     = errors.New("ipam: the pool has live peers; it cannot be changed")
)

// Pool is a node's tunnel address pool.
type Pool struct {
	ID        uuid.UUID
	NodeID    uuid.UUID
	Family    int
	Prefix    netip.Prefix
	CreatedBy *uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ServerAddress is the node's own tunnel address (the first host).
func (p *Pool) ServerAddress() netip.Addr { return p.Prefix.Addr().Next() }

// Size is the number of addresses peers can get (excluding network,
// server and broadcast addresses).
func (p *Pool) Size() int64 { return int64(1)<<(32-p.Prefix.Bits()) - 3 }

// private ranges a tunnel pool may use: RFC 1918 and the shared address
// space of RFC 6598.
var private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
}

// ParsePrefix validates a pool prefix: IPv4, written as its network address,
// /16 to /29, inside a private range.
func ParsePrefix(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%w: %q is not a CIDR prefix", ErrInvalidPrefix, s)
	}
	if !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("%w: only IPv4 pools are supported", ErrInvalidPrefix)
	}
	if p != p.Masked() {
		return netip.Prefix{}, fmt.Errorf("%w: use the network address (%s)", ErrInvalidPrefix, p.Masked())
	}
	if p.Bits() < MinPrefixBits || p.Bits() > MaxPrefixBits {
		return netip.Prefix{}, fmt.Errorf("%w: prefix length must be /%d to /%d", ErrInvalidPrefix, MinPrefixBits, MaxPrefixBits)
	}
	for _, r := range private {
		if r.Bits() <= p.Bits() && r.Contains(p.Addr()) {
			return p, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("%w: must be inside 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 or 100.64.0.0/10", ErrInvalidPrefix)
}

const poolColumns = `id, node_id, family, cidr, created_by, created_at, updated_at`

func scanPool(row pgx.Row) (*Pool, error) {
	var p Pool
	var fam int16
	if err := row.Scan(&p.ID, &p.NodeID, &fam, &p.Prefix, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoPool
		}
		return nil, err
	}
	p.Family = int(fam)
	return &p, nil
}

// ForNode returns the node's IPv4 pool (forUpdate locks it).
func ForNode(ctx context.Context, db database.DBTX, nodeID uuid.UUID, forUpdate bool) (*Pool, error) {
	q := `SELECT ` + poolColumns + ` FROM ip_pools WHERE node_id = $1 AND family = 4`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanPool(db.QueryRow(ctx, q, nodeID))
}

// Set creates the node's pool or changes its prefix. A prefix can only be
// changed while no live peer (provisioning, active or revoking) uses the
// pool. The caller holds the node row lock.
func Set(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, prefix netip.Prefix, actor uuid.UUID) (*Pool, bool, error) {
	if _, err := ParsePrefix(prefix.String()); err != nil {
		return nil, false, err
	}
	cur, err := ForNode(ctx, tx, nodeID, true)
	if errors.Is(err, ErrNoPool) {
		p, err := scanPool(tx.QueryRow(ctx, `INSERT INTO ip_pools (node_id, family, cidr, created_by) VALUES ($1, 4, $2, $3)
			RETURNING `+poolColumns, nodeID, prefix, actor))
		return p, true, err
	}
	if err != nil {
		return nil, false, err
	}
	if cur.Prefix == prefix {
		return cur, false, nil
	}
	var live bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_peers WHERE pool_id = $1 AND status IN ('provisioning', 'active', 'revoking'))`,
		cur.ID).Scan(&live); err != nil {
		return nil, false, err
	}
	if live {
		return nil, false, ErrPoolInUse
	}
	p, err := scanPool(tx.QueryRow(ctx, `UPDATE ip_pools SET cidr = $2 WHERE id = $1 RETURNING `+poolColumns, cur.ID, prefix))
	return p, true, err
}

// Allocate returns the lowest free peer address of the pool as a /32. It
// locks the pool row; call it in the transaction that inserts the peer.
func Allocate(ctx context.Context, tx pgx.Tx, poolID uuid.UUID) (netip.Prefix, error) {
	var prefix netip.Prefix
	if err := tx.QueryRow(ctx, `SELECT cidr FROM ip_pools WHERE id = $1 FOR UPDATE`, poolID).Scan(&prefix); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return netip.Prefix{}, ErrNoPool
		}
		return netip.Prefix{}, err
	}
	// Offsets 0 (network), 1 (the node) and the last (broadcast) are skipped.
	var addr netip.Prefix
	err := tx.QueryRow(ctx, `
		SELECT set_masklen(network($2::cidr) + g, 32)
		FROM generate_series(2::bigint, (2::bigint ^ (32 - masklen($2::cidr)))::bigint - 2) AS g
		WHERE NOT EXISTS (
			SELECT 1 FROM vpn_peers v
			WHERE v.pool_id = $1 AND v.address = set_masklen(network($2::cidr) + g, 32)
			  AND (v.status IN ('provisioning', 'active', 'revoking')
			       OR (v.status IN ('revoked', 'failed') AND COALESCE(v.revoked_at, v.updated_at) > now() - make_interval(secs => $3))))
		ORDER BY g
		LIMIT 1`, poolID, prefix, Quarantine.Seconds()).Scan(&addr)
	if errors.Is(err, pgx.ErrNoRows) {
		return netip.Prefix{}, ErrPoolExhausted
	}
	if err != nil {
		return netip.Prefix{}, err
	}
	return addr, nil
}

// Usage counts the addresses held by live or quarantined peers.
func Usage(ctx context.Context, db database.DBTX, poolID uuid.UUID) (live, quarantined int64, err error) {
	err = db.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status IN ('provisioning', 'active', 'revoking')),
		       count(DISTINCT address) FILTER (WHERE status IN ('revoked', 'failed') AND COALESCE(revoked_at, updated_at) > now() - make_interval(secs => $2))
		FROM vpn_peers WHERE pool_id = $1`, poolID, Quarantine.Seconds()).Scan(&live, &quarantined)
	return live, quarantined, err
}
