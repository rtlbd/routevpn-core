// Package ipam allocates tunnel addresses for VPN peers from per-engine
// pools.
//
// A node's engine (ADR-0025) has one IPv4 pool and, when it is dual stack,
// one IPv6 pool. The first host address of a pool is the engine's own
// tunnel address; the network address (and the IPv4 broadcast address) is
// never allocated, and neither is the probe address the connection probe
// uses (ADR-0030): the last IPv4 host address, the last IPv6 address. Pools of one node never overlap: 3x-ui enforces address
// uniqueness across a whole instance. Addresses are unique among the peers
// that may still exist on the node (partial unique indexes), and a released
// address (revoked peer, or a failed one whose state on the node is
// unknown) is quarantined for Quarantine before reuse so that stale client
// configurations cannot collide. Allocation takes the lowest free address
// under a row lock on the pool. Design: docs/modules/ipam.md.
//
// Locking order: the vpn_nodes row (by the caller), then the IPv4 pool
// row, then the IPv6 pool row.
//
// Fleet installations (ADR-0048 Phase 3) do not use these pools: a
// device's fleet address comes from a fleet pool (fleet.go). Per-node
// pools stay clear of the fleet ranges except on awg nodes, and fleet
// nodes have none (Set, AutoPrefix, CheckFleetOverlap).
package ipam

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Quarantine is how long a released address stays unavailable.
const Quarantine = 24 * time.Hour

// Address families.
const (
	IPv4 = 4
	IPv6 = 6
)

// Prefix limits (mirrored by a CHECK in migration 00023).
const (
	MinPrefixBits     = 16
	MaxPrefixBits     = 29
	MinIPv6PrefixBits = 64
	MaxIPv6PrefixBits = 120
)

// maxIPv6Offset bounds the host offsets IPv6 allocation considers: far
// beyond any node's peers (at most 20 000), and within bigint arithmetic.
const maxIPv6Offset = int64(1) << 40

// Errors.
var (
	ErrNoPool        = errors.New("ipam: the node has no address pool")
	ErrPoolExhausted = errors.New("ipam: the address pool is exhausted")
	ErrInvalidPrefix = errors.New("ipam: invalid pool prefix")
	ErrPoolInUse     = errors.New("ipam: the pool has live peers; it cannot be changed")
	ErrPoolOverlap   = errors.New("ipam: the prefix overlaps another pool of the node")
	ErrPoolHistory   = errors.New("ipam: earlier peers used the pool; it cannot be removed")
)

// Pool is one tunnel address pool of a node's engine.
type Pool struct {
	ID        uuid.UUID
	NodeID    uuid.UUID
	EngineID  string
	Family    int
	Prefix    netip.Prefix
	CreatedBy *uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ServerAddress is the engine's own tunnel address (the first host).
func (p *Pool) ServerAddress() netip.Addr { return p.Prefix.Addr().Next() }

// ProbeAddress is the tunnel address of the connection probe's temporary
// peer (ADR-0030), which Allocate never hands out: the last host address
// of an IPv4 pool (the one before broadcast), the last address of an IPv6
// pool.
func (p *Pool) ProbeAddress() netip.Addr { return ProbeAddress(p.Prefix) }

// ProbeAddress is Pool.ProbeAddress for a prefix (invalid for a prefix too
// small to hold one).
func ProbeAddress(prefix netip.Prefix) netip.Addr {
	if !prefix.IsValid() {
		return netip.Addr{}
	}
	b := prefix.Masked().Addr().AsSlice()
	if prefix.Addr().Is4() && prefix.Bits() > 29 || prefix.Addr().Is6() && prefix.Bits() > 126 {
		return netip.Addr{}
	}
	// Set every host bit; for IPv4 then step back from broadcast.
	for i := prefix.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 0x80 >> (i % 8)
	}
	a, _ := netip.AddrFromSlice(b)
	if a.Is4() {
		a = a.Prev()
	}
	return a
}

// Size is the number of addresses peers can get (excluding the network
// address, the server address and, for IPv4, the probe address and the
// broadcast address). Very large IPv6 pools are reported as the allocation
// bound.
func (p *Pool) Size() int64 { return PoolSize(p.Prefix) }

// PoolSize is Size for a prefix.
func PoolSize(prefix netip.Prefix) int64 {
	if prefix.Addr().Is4() {
		return int64(1)<<(32-prefix.Bits()) - 4
	}
	hostBits := 128 - prefix.Bits()
	if hostBits >= 40 {
		return maxIPv6Offset - 1
	}
	// The network address, the server address and the probe address.
	return int64(1)<<hostBits - 3
}

// private ranges a tunnel pool may use: RFC 1918 and the shared address
// space of RFC 6598 for IPv4, unique local addresses (fd00::/8, RFC 4193)
// for IPv6. Tunnel traffic leaves the node through the engine, so the
// addresses are never routed beyond it.
var (
	private4 = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"),
	}
	ula = netip.MustParsePrefix("fd00::/8")
)

// ParsePrefix validates a pool prefix written as its network address:
// IPv4 /16 to /29 inside a private range, or IPv6 /64 to /120 inside
// fd00::/8.
func ParsePrefix(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%w: %q is not a CIDR prefix", ErrInvalidPrefix, s)
	}
	if p.Addr().Is4In6() || p.Addr().Zone() != "" {
		return netip.Prefix{}, fmt.Errorf("%w: use a plain IPv4 or IPv6 prefix", ErrInvalidPrefix)
	}
	if p != p.Masked() {
		return netip.Prefix{}, fmt.Errorf("%w: use the network address (%s)", ErrInvalidPrefix, p.Masked())
	}
	if p.Addr().Is6() {
		if p.Bits() < MinIPv6PrefixBits || p.Bits() > MaxIPv6PrefixBits {
			return netip.Prefix{}, fmt.Errorf("%w: IPv6 prefix length must be /%d to /%d", ErrInvalidPrefix, MinIPv6PrefixBits, MaxIPv6PrefixBits)
		}
		if !ula.Contains(p.Addr()) {
			return netip.Prefix{}, fmt.Errorf("%w: IPv6 pools must be inside fd00::/8 (unique local addresses)", ErrInvalidPrefix)
		}
		return p, nil
	}
	if p.Bits() < MinPrefixBits || p.Bits() > MaxPrefixBits {
		return netip.Prefix{}, fmt.Errorf("%w: IPv4 prefix length must be /%d to /%d", ErrInvalidPrefix, MinPrefixBits, MaxPrefixBits)
	}
	for _, r := range private4 {
		if r.Bits() <= p.Bits() && r.Contains(p.Addr()) {
			return p, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("%w: must be inside 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 or 100.64.0.0/10", ErrInvalidPrefix)
}

// FamilyOf returns the family of a prefix.
func FamilyOf(p netip.Prefix) int {
	if p.Addr().Is4() {
		return IPv4
	}
	return IPv6
}

// AutoPrefixBits is the size of the IPv4 pool the Core chooses for a node
// set up with one command (ADR-0030): 65 532 peer addresses, far more than
// a node's max_peers (at most 20 000), so quarantined addresses never run
// it out.
const AutoPrefixBits = 16

// DefaultAutoSupernet is where automatic pools come from by default
// (NODE_SETUP_POOL_SUPERNET): 64 blocks of /16, clear of the 10.0.x.x and
// 10.1.x.x networks home routers and cloud networks often use, so a
// customer's own network rarely collides with the tunnel.
var DefaultAutoSupernet = netip.MustParsePrefix("10.64.0.0/10")

// maxAutoCandidates bounds the blocks AutoPrefix considers.
const maxAutoCandidates = 1 << 12

// ValidAutoSupernet checks a supernet for AutoPrefix: an IPv4 network
// address inside one private range, with room for at least one block of
// bits and at most maxAutoCandidates of them.
func ValidAutoSupernet(supernet netip.Prefix, bits int) error {
	if !supernet.IsValid() || !supernet.Addr().Is4() || supernet != supernet.Masked() {
		return fmt.Errorf("%w: the supernet must be an IPv4 network address", ErrInvalidPrefix)
	}
	if bits < MinPrefixBits || bits > MaxPrefixBits || supernet.Bits() > bits {
		return fmt.Errorf("%w: the supernet must hold at least one /%d", ErrInvalidPrefix, bits)
	}
	if bits-supernet.Bits() > 12 {
		return fmt.Errorf("%w: the supernet is too large (at most %d blocks of /%d)", ErrInvalidPrefix, maxAutoCandidates, bits)
	}
	for _, r := range private4 {
		if r.Bits() <= supernet.Bits() && r.Contains(supernet.Addr()) {
			return nil
		}
	}
	return fmt.Errorf("%w: the supernet must be inside 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 or 100.64.0.0/10", ErrInvalidPrefix)
}

// AutoPrefix chooses the IPv4 pool of a new node: the lowest block of bits
// inside supernet that no IPv4 pool of any node overlaps, so that every
// node has its own tunnel addresses while there is room. Pools of
// different nodes may overlap (3x-ui's address uniqueness is per instance),
// so once every block is taken the one the fewest pools overlap is reused.
// A supernet that overlaps a fleet range is refused (ErrFleetOverlap; the
// API also refuses to start with one, CheckFleetOverlap).
func AutoPrefix(ctx context.Context, db database.DBTX, supernet netip.Prefix, bits int) (netip.Prefix, error) {
	if err := ValidAutoSupernet(supernet, bits); err != nil {
		return netip.Prefix{}, err
	}
	var fleet *netip.Prefix
	if err := db.QueryRow(ctx, `SELECT cidr FROM vpn_fleet_pools WHERE cidr && $1::cidr ORDER BY family LIMIT 1`, supernet).Scan(&fleet); err != nil &&
		!errors.Is(err, pgx.ErrNoRows) {
		return netip.Prefix{}, fmt.Errorf("ipam: check fleet ranges: %w", err)
	}
	if fleet != nil {
		return netip.Prefix{}, &prefixError{kind: ErrFleetOverlap, msg: fmt.Sprintf("the pool supernet %s overlaps the fleet range %s", supernet, *fleet)}
	}
	rows, err := db.Query(ctx, `SELECT cidr FROM ip_pools WHERE family = 4 AND cidr && $1::cidr`, supernet)
	if err != nil {
		return netip.Prefix{}, err
	}
	used, err := pgx.CollectRows(rows, pgx.RowTo[netip.Prefix])
	if err != nil {
		return netip.Prefix{}, err
	}
	return pickBlock(supernet, bits, used), nil
}

// pickBlock is AutoPrefix's choice among the blocks of supernet, given the
// pools in use.
func pickBlock(supernet netip.Prefix, bits int, used []netip.Prefix) netip.Prefix {
	base := supernet.Addr().As4()
	start := binary.BigEndian.Uint32(base[:])
	step := uint32(1) << (32 - bits)
	count := 1 << (bits - supernet.Bits())
	var best netip.Prefix
	bestUses := -1
	for i := range count {
		var a [4]byte
		binary.BigEndian.PutUint32(a[:], start+uint32(i)*step)
		block := netip.PrefixFrom(netip.AddrFrom4(a), bits)
		uses := 0
		for _, u := range used {
			if u.Overlaps(block) {
				uses++
			}
		}
		if uses == 0 {
			return block
		}
		if bestUses < 0 || uses < bestUses {
			best, bestUses = block, uses
		}
	}
	return best
}

const poolColumns = `id, node_id, engine_id, family, cidr, created_by, created_at, updated_at`

func scanPool(row pgx.Row) (*Pool, error) {
	var p Pool
	var fam int16
	if err := row.Scan(&p.ID, &p.NodeID, &p.EngineID, &fam, &p.Prefix, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoPool
		}
		return nil, err
	}
	p.Family = int(fam)
	return &p, nil
}

// Get returns one pool of a node's engine (forUpdate locks it).
func Get(ctx context.Context, db database.DBTX, nodeID uuid.UUID, engineID string, family int, forUpdate bool) (*Pool, error) {
	q := `SELECT ` + poolColumns + ` FROM ip_pools WHERE node_id = $1 AND engine_id = $2 AND family = $3`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanPool(db.QueryRow(ctx, q, nodeID, engineID, family))
}

// ForNode returns the IPv4 pool of the node's "default" engine.
func ForNode(ctx context.Context, db database.DBTX, nodeID uuid.UUID, forUpdate bool) (*Pool, error) {
	return Get(ctx, db, nodeID, "default", IPv4, forUpdate)
}

// List returns the node's pools by engine and family.
func List(ctx context.Context, db database.DBTX, nodeID uuid.UUID) ([]*Pool, error) {
	rows, err := db.Query(ctx, `SELECT `+poolColumns+` FROM ip_pools WHERE node_id = $1 ORDER BY engine_id, family`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Pool{}
	for rows.Next() {
		p, err := scanPool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// livePeersOf reports whether a live peer (provisioning, active or
// revoking) holds an address of the pool.
func livePeersOf(ctx context.Context, db database.DBTX, p *Pool) (bool, error) {
	col := "pool_id"
	if p.Family == IPv6 {
		col = "pool_v6_id"
	}
	var live bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_peers WHERE `+col+` = $1 AND status IN ('provisioning', 'active', 'revoking'))`,
		p.ID).Scan(&live)
	return live, err
}

// Set creates the pool of an engine's family, or changes its prefix. The
// family is the prefix's. A prefix can only be changed while no live peer
// uses the pool, and must not overlap the node's other pools. A fleet node
// gets no per-node pool, and the pool of a node other than an awg one must
// not overlap a fleet range (ErrFleetNodePool, ErrFleetOverlap; both also
// match ErrInvalidPrefix). The caller holds the node row lock.
func Set(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, engineID string, prefix netip.Prefix, actor uuid.UUID) (*Pool, bool, error) {
	if _, err := ParsePrefix(prefix.String()); err != nil {
		return nil, false, err
	}
	if err := checkFleetPoolPrefix(ctx, tx, nodeID, prefix); err != nil {
		return nil, false, err
	}
	family := FamilyOf(prefix)
	var overlap bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ip_pools WHERE node_id = $1 AND family = $2 AND NOT (engine_id = $3) AND cidr && $4)`,
		nodeID, family, engineID, prefix).Scan(&overlap); err != nil {
		return nil, false, err
	}
	if overlap {
		return nil, false, ErrPoolOverlap
	}
	cur, err := Get(ctx, tx, nodeID, engineID, family, true)
	if errors.Is(err, ErrNoPool) {
		p, err := scanPool(tx.QueryRow(ctx, `INSERT INTO ip_pools (node_id, engine_id, family, cidr, created_by) VALUES ($1, $2, $3, $4, $5)
			RETURNING `+poolColumns, nodeID, engineID, family, prefix, actor))
		return p, true, err
	}
	if err != nil {
		return nil, false, err
	}
	if cur.Prefix == prefix {
		return cur, false, nil
	}
	live, err := livePeersOf(ctx, tx, cur)
	if err != nil {
		return nil, false, err
	}
	if live {
		return nil, false, ErrPoolInUse
	}
	p, err := scanPool(tx.QueryRow(ctx, `UPDATE ip_pools SET cidr = $2 WHERE id = $1 RETURNING `+poolColumns, cur.ID, prefix))
	return p, true, err
}

// Delete removes an engine's pool of a family, while no live peer uses it.
// An IPv4 pool that earlier peers used is kept (their history references
// it); an IPv6 pool can always be removed once no live peer uses it, which
// is how IPv6 is turned off for an engine. The caller holds the node row
// lock.
func Delete(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, engineID string, family int) (*Pool, error) {
	cur, err := Get(ctx, tx, nodeID, engineID, family, true)
	if err != nil {
		return nil, err
	}
	live, err := livePeersOf(ctx, tx, cur)
	if err != nil {
		return nil, err
	}
	if live {
		return nil, ErrPoolInUse
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sp.Rollback(ctx) }()
	if _, err := sp.Exec(ctx, `DELETE FROM ip_pools WHERE id = $1`, cur.ID); err != nil {
		var pgErr *pgconn.PgError
		// ON DELETE RESTRICT raises restrict_violation (23001); NO ACTION
		// would raise foreign_key_violation (23503).
		if errors.As(err, &pgErr) && (pgErr.Code == "23001" || pgErr.Code == "23503") {
			return nil, ErrPoolHistory
		}
		return nil, err
	}
	return cur, sp.Commit(ctx)
}

// Allocate returns the lowest free peer address of the pool (/32 or /128).
// It locks the pool row; call it in the transaction that inserts the peer.
//
// An address is taken while a live peer of the pool holds it, and for
// Quarantine after a peer anywhere on the node released it. Quarantine is
// per node and address, not per pool: a pool that was deleted and created
// again, or a prefix moved to another engine of the node, must not hand out
// an address whose old peer may still be on the engine (3x-ui enforces
// uniqueness per instance). Only addresses inside the pool's current prefix
// count, so peers from before a renumbering are ignored.
func Allocate(ctx context.Context, tx pgx.Tx, poolID uuid.UUID) (netip.Prefix, error) {
	var prefix netip.Prefix
	var nodeID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT cidr, node_id FROM ip_pools WHERE id = $1 FOR UPDATE`, poolID).Scan(&prefix, &nodeID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return netip.Prefix{}, ErrNoPool
		}
		return netip.Prefix{}, err
	}
	var addr netip.Prefix
	var err error
	if prefix.Addr().Is4() {
		// Offsets 0 (network), 1 (the node) and the last two (the probe
		// address and broadcast) are skipped.
		err = tx.QueryRow(ctx, `
			SELECT set_masklen(network($2::cidr) + g, 32)
			FROM generate_series(2::bigint, (2::bigint ^ (32 - masklen($2::cidr)))::bigint - 3) AS g
			WHERE NOT EXISTS (
				SELECT 1 FROM vpn_peers v
				WHERE v.pool_id = $1 AND v.address = set_masklen(network($2::cidr) + g, 32)
				  AND v.status IN ('provisioning', 'active', 'revoking'))
			  AND NOT EXISTS (
				SELECT 1 FROM vpn_peers v
				WHERE v.node_id = $4 AND v.address = set_masklen(network($2::cidr) + g, 32)
				  AND v.status IN ('revoked', 'failed') AND COALESCE(v.revoked_at, v.updated_at) > now() - make_interval(secs => $3))
			ORDER BY g
			LIMIT 1`, poolID, prefix, Quarantine.Seconds(), nodeID).Scan(&addr)
	} else {
		// Offsets 0 (network) and 1 (the node) are skipped. A /64 is far too
		// large to enumerate: the lowest free offset is 2 or one above a
		// used offset, so only those candidates are checked.
		maxOff := PoolSize(prefix) + 1
		err = tx.QueryRow(ctx, `
			WITH used AS (
				-- Containment first: the offset of an address outside the
				-- prefix can exceed bigint.
				SELECT v.address_v6 - network($2::cidr) AS off FROM vpn_peers v
				WHERE v.pool_v6_id = $1 AND v.address_v6 << $2::cidr
				  AND v.status IN ('provisioning', 'active', 'revoking')
				UNION
				SELECT v.address_v6 - network($2::cidr) FROM vpn_peers v
				WHERE v.node_id = $5 AND v.address_v6 << $2::cidr
				  AND v.status IN ('revoked', 'failed') AND COALESCE(v.revoked_at, v.updated_at) > now() - make_interval(secs => $3)
			), cand AS (
				SELECT 2::bigint AS off UNION SELECT off + 1 FROM used
			)
			SELECT set_masklen(network($2::cidr) + c.off, 128)
			FROM cand c
			WHERE c.off BETWEEN 2 AND $4 AND NOT EXISTS (SELECT 1 FROM used u WHERE u.off = c.off)
			ORDER BY c.off
			LIMIT 1`, poolID, prefix, Quarantine.Seconds(), maxOff, nodeID).Scan(&addr)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return netip.Prefix{}, ErrPoolExhausted
	}
	if err != nil {
		return netip.Prefix{}, err
	}
	return addr, nil
}

// Usage counts the addresses of the pool held by live peers, and those in
// quarantine: released on the node within the pool's prefix (as Allocate
// sees them).
func Usage(ctx context.Context, db database.DBTX, p *Pool) (live, quarantined int64, err error) {
	poolCol, addrCol := "pool_id", "address"
	if p.Family == IPv6 {
		poolCol, addrCol = "pool_v6_id", "address_v6"
	}
	err = db.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM vpn_peers WHERE `+poolCol+` = $1 AND status IN ('provisioning', 'active', 'revoking')),
		       (SELECT count(DISTINCT `+addrCol+`) FROM vpn_peers
		         WHERE node_id = $3 AND `+addrCol+` << $4::cidr AND status IN ('revoked', 'failed')
		           AND COALESCE(revoked_at, updated_at) > now() - make_interval(secs => $2))`,
		p.ID, Quarantine.Seconds(), p.NodeID, p.Prefix).Scan(&live, &quarantined)
	return live, quarantined, err
}
