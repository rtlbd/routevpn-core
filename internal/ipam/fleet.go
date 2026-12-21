package ipam

// Fleet addresses (ADR-0048 Phase 3, decisions 7, 15 and 19; owner
// decisions D1, D2 and D5).
//
// A device that is installed on fleet nodes has one tunnel address per
// family that is the same on every fleet node: its row in
// device_addresses, allocated from the fleet pool of the family
// (vpn_fleet_pools, migration 00050), not from a node's ip_pools row. The
// IPv4 fleet range is fixed at 10.200.0.0/16 (the Agent hard-codes it);
// the IPv6 range is the deployment's unique local /64
// (VPN_FLEET_IPV6_CIDR), stored once by EnsureFleetPools.
//
// Addresses skip the network address, the fleet engines' own address
// (offset 1), the probe address (the last IPv4 host, 10.200.255.254) and
// the IPv4 broadcast address: 65,532 usable IPv4 addresses. A device keeps
// its address across nodes, key rotations and renewals. An address is
// released into quarantine (Quarantine, 24 h) only when the device is
// revoked, or has been idle for FleetReclaimAfter, and none of its fleet
// installations is still live (in particular revoking: a node might still
// accept the old address). During quarantine no other account's device
// gets it; the same device gets it back, and another device of the same
// account may take it (security review S3: an account that replaces its
// devices reuses its own quarantined addresses instead of holding new
// ones). AllocateFleetCapped also caps the live fleet addresses per
// account.
//
// Locking order: the caller's own rows (for example the device), then the
// IPv4 fleet pool row, then the IPv6 fleet pool row, then the device's
// device_addresses rows.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// FleetIPv4 is the fixed IPv4 fleet range (the CHECK
// vpn_fleet_pools_ipv4_fixed of migration 00050).
var FleetIPv4 = netip.MustParsePrefix("10.200.0.0/16")

// FleetIPv6Bits is the size of the IPv6 fleet range: one ULA /64.
const FleetIPv6Bits = 64

// FleetReclaimAfter is how long a device may go without a handshake
// before its fleet address is reclaimed (owner decision D2).
const FleetReclaimAfter = 30 * 24 * time.Hour

// CapabilityFleetAddress is the Agent capability of a fleet node: an awg
// engine whose subnet is the IPv4 fleet range (ADR-0048 Phase 3). A node
// that reports it with the awg backend is a fleet node and has no
// per-node pools (owner decisions D1 and D11).
const CapabilityFleetAddress = "fleet_address.v1"

// engineBackendAWG mirrors provisioning.EngineBackendAWG (ipam does not
// import provisioning).
const engineBackendAWG = "awg"

// Fleet errors.
var (
	// ErrNoFleetPool: the family has no fleet pool (IPv6 before
	// VPN_FLEET_IPV6_CIDR was configured).
	ErrNoFleetPool = errors.New("ipam: no fleet pool of this family")
	// ErrFleetExhausted: every usable fleet address is live or in
	// quarantine. Returned as a *FleetExhaustedError.
	ErrFleetExhausted = errors.New("ipam: the fleet address pool is exhausted")
	// ErrNoDeviceAddress: the device holds no fleet address of the family.
	ErrNoDeviceAddress = errors.New("ipam: the device has no fleet address")
	// ErrFleetAddressLimit: the device's account already holds as many live
	// fleet addresses of the family as it may (AllocateFleetCapped).
	ErrFleetAddressLimit = errors.New("ipam: the account holds its maximum of fleet addresses")
	// ErrDeviceInactive: fleet addresses are allocated to active devices
	// only.
	ErrDeviceInactive = errors.New("ipam: the device is revoked or unknown")
	// ErrDeviceNotRevoked: ReleaseFleetAddresses releases the addresses of
	// revoked devices only.
	ErrDeviceNotRevoked = errors.New("ipam: the device is not revoked")
	// ErrFleetAddressInUse: a fleet installation of the device is still
	// live (provisioning, active or revoking), so its address may still be
	// accepted by a node.
	ErrFleetAddressInUse = errors.New("ipam: a fleet installation of the device is still live")
	// ErrFleetOverlap: a per-node pool prefix, or the automatic pool
	// supernet, overlaps a fleet range. Also matches ErrInvalidPrefix.
	ErrFleetOverlap = errors.New("ipam: the prefix overlaps a fleet range")
	// ErrFleetNodePool: a fleet node has no per-node pools. Also matches
	// ErrInvalidPrefix.
	ErrFleetNodePool = errors.New("ipam: a fleet node has no per-node pools")
	// ErrFleetRangeChanged: VPN_FLEET_IPV6_CIDR differs from the stored
	// IPv6 fleet pool, which never changes.
	ErrFleetRangeChanged = errors.New("ipam: the configured fleet range differs from the stored one")
)

// FleetExhaustedError reports an exhausted fleet pool. It matches
// ErrFleetExhausted.
type FleetExhaustedError struct {
	Family int
	Prefix netip.Prefix
	// Usable is the number of addresses the pool can hand out.
	Usable int64
}

func (e *FleetExhaustedError) Error() string {
	return fmt.Sprintf("ipam: the fleet address pool %s is exhausted (%d usable addresses, live or quarantined)", e.Prefix, e.Usable)
}

// Is makes errors.Is(err, ErrFleetExhausted) true.
func (e *FleetExhaustedError) Is(target error) bool { return target == ErrFleetExhausted }

// prefixError is an invalid per-node pool prefix for a fleet reason: it
// matches ErrInvalidPrefix (so the API answers it as a validation error
// with msg) and its kind.
type prefixError struct {
	kind error
	msg  string
}

func (e *prefixError) Error() string { return ErrInvalidPrefix.Error() + ": " + e.msg }

func (e *prefixError) Is(target error) bool { return target == ErrInvalidPrefix || target == e.kind }

// FleetPool is the fleet pool of one family.
type FleetPool struct {
	ID              uuid.UUID
	Family          int
	Prefix          netip.Prefix
	CreatedAt       time.Time
	LastAllocatedAt *time.Time
}

// Usable is the number of addresses the pool can hand out (PoolSize).
func (p *FleetPool) Usable() int64 { return PoolSize(p.Prefix) }

const fleetPoolColumns = `id, family, cidr, created_at, last_allocated_at`

func scanFleetPool(row pgx.Row) (*FleetPool, error) {
	var p FleetPool
	var fam int16
	if err := row.Scan(&p.ID, &fam, &p.Prefix, &p.CreatedAt, &p.LastAllocatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoFleetPool
		}
		return nil, err
	}
	p.Family = int(fam)
	return &p, nil
}

// FleetPools returns the fleet pools, IPv4 first.
func FleetPools(ctx context.Context, db database.DBTX) ([]*FleetPool, error) {
	rows, err := db.Query(ctx, `SELECT `+fleetPoolColumns+` FROM vpn_fleet_pools ORDER BY family`)
	if err != nil {
		return nil, fmt.Errorf("ipam: read fleet pools: %w", err)
	}
	defer rows.Close()
	out := []*FleetPool{}
	for rows.Next() {
		p, err := scanFleetPool(rows)
		if err != nil {
			return nil, fmt.Errorf("ipam: read fleet pools: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetFleetPool returns the fleet pool of a family (forUpdate locks it).
// The lock is FOR NO KEY UPDATE: it serialises allocations of the family
// but does not block the foreign-key check (FOR KEY SHARE) of a fleet
// installation being inserted with the pool's ID (ADR-0048 Phase 3D), so
// the fleet reconciler's inserts never wait for an allocation.
func GetFleetPool(ctx context.Context, db database.DBTX, family int, forUpdate bool) (*FleetPool, error) {
	q := `SELECT ` + fleetPoolColumns + ` FROM vpn_fleet_pools WHERE family = $1`
	if forUpdate {
		q += ` FOR NO KEY UPDATE`
	}
	return scanFleetPool(db.QueryRow(ctx, q, family))
}

// ValidFleetIPv6 checks an IPv6 fleet range: a unique local /64 (RFC 4193)
// written as its network address.
func ValidFleetIPv6(p netip.Prefix) error {
	if !p.IsValid() || !p.Addr().Is6() || p.Addr().Is4In6() || p.Addr().Zone() != "" {
		return fmt.Errorf("%w: the IPv6 fleet range must be an IPv6 prefix", ErrInvalidPrefix)
	}
	if p.Bits() != FleetIPv6Bits || p != p.Masked() {
		return fmt.Errorf("%w: the IPv6 fleet range must be a /64 written as its network address (%s)", ErrInvalidPrefix, p.Masked())
	}
	if !ula.Contains(p.Addr()) {
		return fmt.Errorf("%w: the IPv6 fleet range must be inside fd00::/8 (unique local addresses)", ErrInvalidPrefix)
	}
	return nil
}

// EnsureFleetPools makes the stored fleet pools match the configuration:
// the IPv4 pool is seeded by migration 00050; the IPv6 pool is inserted
// once from v6 (VPN_FLEET_IPV6_CIDR) when it is valid and none is stored.
// A stored IPv6 pool that differs from v6 is refused (ErrFleetRangeChanged):
// addresses nodes hold come from it, and changing it is an operator
// action. An unset v6 leaves a stored IPv6 pool in place (IPv6 addresses
// are then not allocated). Safe to run concurrently.
func EnsureFleetPools(ctx context.Context, db database.DBTX, v6 netip.Prefix) error {
	if _, err := GetFleetPool(ctx, db, IPv4, false); err != nil {
		if errors.Is(err, ErrNoFleetPool) {
			return fmt.Errorf("ipam: the IPv4 fleet pool is missing (migration 00050): %w", err)
		}
		return fmt.Errorf("ipam: read the IPv4 fleet pool: %w", err)
	}
	if !v6.IsValid() {
		return nil
	}
	if err := ValidFleetIPv6(v6); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `INSERT INTO vpn_fleet_pools (family, cidr) VALUES (6, $1) ON CONFLICT (family) DO NOTHING`, v6); err != nil {
		return fmt.Errorf("ipam: store the IPv6 fleet pool: %w", err)
	}
	cur, err := GetFleetPool(ctx, db, IPv6, false)
	if err != nil {
		return fmt.Errorf("ipam: read the IPv6 fleet pool: %w", err)
	}
	if cur.Prefix != v6 {
		return fmt.Errorf("%w: VPN_FLEET_IPV6_CIDR is %s, the stored IPv6 fleet range is %s", ErrFleetRangeChanged, v6, cur.Prefix)
	}
	return nil
}

// CheckFleetOverlap is the start-up check of owner decision D1: no fleet
// range may overlap the automatic pool supernet (NODE_SETUP_POOL_SUPERNET)
// or a per-node pool of a 3x-ui (session) node. Pools of awg nodes are
// ignored: awg engine subnets lie inside the IPv4 fleet range by design,
// and pools that earlier peers used cannot be deleted. Pools of
// decommissioned nodes are ignored too (they never get a peer again).
// The error names the conflicting pools (at most five).
func CheckFleetOverlap(ctx context.Context, db database.DBTX, supernet netip.Prefix) error {
	pools, err := FleetPools(ctx, db)
	if err != nil {
		return err
	}
	if len(pools) == 0 {
		return fmt.Errorf("ipam: the IPv4 fleet pool is missing (migration 00050): %w", ErrNoFleetPool)
	}
	for _, p := range pools {
		if supernet.IsValid() && supernet.Overlaps(p.Prefix) {
			return fmt.Errorf("%w: NODE_SETUP_POOL_SUPERNET %s overlaps the fleet range %s", ErrFleetOverlap, supernet, p.Prefix)
		}
	}
	rows, err := db.Query(ctx, `
		SELECT n.name, p.engine_id, p.cidr, f.cidr
		FROM ip_pools p
		JOIN vpn_fleet_pools f ON f.cidr && p.cidr
		JOIN vpn_nodes n ON n.id = p.node_id
		LEFT JOIN vpn_node_status s ON s.node_id = p.node_id
		WHERE n.decommissioned_at IS NULL AND s.engine_backend IS DISTINCT FROM $1
		ORDER BY n.name, p.engine_id, p.family
		LIMIT 5`, engineBackendAWG)
	if err != nil {
		return fmt.Errorf("ipam: check fleet overlap: %w", err)
	}
	defer rows.Close()
	var conflicts []string
	for rows.Next() {
		var name, engine string
		var cidr, fleet netip.Prefix
		if err := rows.Scan(&name, &engine, &cidr, &fleet); err != nil {
			return fmt.Errorf("ipam: check fleet overlap: %w", err)
		}
		conflicts = append(conflicts, fmt.Sprintf("node %q engine %q pool %s overlaps %s", name, engine, cidr, fleet))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("ipam: check fleet overlap: %w", err)
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("%w: %s (renumber these pools first)", ErrFleetOverlap, strings.Join(conflicts, "; "))
	}
	return nil
}

// checkFleetPoolPrefix enforces D1 when a per-node pool is created or
// changed: a fleet node (one set up as a fleet node, one that reports
// fleet_address.v1, or one that still holds a live fleet installation)
// gets no per-node pool at all, and a pool of any other node except an awg
// one must not overlap a fleet range.
func checkFleetPoolPrefix(ctx context.Context, db database.DBTX, nodeID uuid.UUID, prefix netip.Prefix) error {
	var awg, fleetSetup, fleetNode, fleetRows bool
	var fleet *netip.Prefix
	if err := db.QueryRow(ctx, `
		SELECT COALESCE(s.engine_backend = $2, false),
		       -- vpn_nodes.setup_kind (00066): the one-command setup
		       -- installed the node's engine on the fleet range, before
		       -- its Agent has reported anything.
		       COALESCE((SELECT v.setup_kind = 'fleet' FROM vpn_nodes v WHERE v.id = n.id), false),
		       COALESCE(s.engine_backend = $2 AND $3 = ANY(s.capabilities), false),
		       -- vpn_peers_node_live_idx: a node that holds a live fleet
		       -- installation is a fleet node whatever its last heartbeat
		       -- says (the capability can be gone for the hysteresis, or
		       -- the installations are still being removed).
		       EXISTS (SELECT 1 FROM vpn_peers v WHERE v.node_id = n.id AND v.status IN ('provisioning', 'active', 'revoking')
		               AND v.scope = 'fleet'),
		       (SELECT f.cidr FROM vpn_fleet_pools f WHERE f.cidr && $4::cidr ORDER BY f.family LIMIT 1)
		FROM (SELECT $1::uuid AS id) n LEFT JOIN vpn_node_status s ON s.node_id = n.id`,
		nodeID, engineBackendAWG, CapabilityFleetAddress, prefix).Scan(&awg, &fleetSetup, &fleetNode, &fleetRows, &fleet); err != nil {
		return fmt.Errorf("ipam: check fleet ranges: %w", err)
	}
	if fleetSetup {
		return &prefixError{kind: ErrFleetNodePool, msg: "the node was set up as a fleet node (setup_kind fleet); fleet nodes have no per-node pools"}
	}
	if fleetNode {
		return &prefixError{kind: ErrFleetNodePool, msg: "the node is a fleet node (" + CapabilityFleetAddress + "); fleet nodes have no per-node pools"}
	}
	if fleetRows {
		return &prefixError{kind: ErrFleetNodePool, msg: "the node holds fleet installations; fleet nodes have no per-node pools"}
	}
	if fleet != nil && !awg {
		return &prefixError{kind: ErrFleetOverlap, msg: fmt.Sprintf("%s overlaps the fleet range %s, which only fleet nodes use", prefix, *fleet)}
	}
	return nil
}

// DeviceAddress is a device's fleet address of one family.
type DeviceAddress struct {
	DeviceID    uuid.UUID
	Family      int
	PoolID      uuid.UUID
	Address     netip.Prefix
	AllocatedAt time.Time
	// ReleasedAt and QuarantineUntil are set for a released address.
	ReleasedAt      *time.Time
	QuarantineUntil *time.Time
	// ReclaimRequestedAt is set while the reclaim sweep removes the
	// installations of a live address unused for FleetReclaimAfter
	// (migration 00061); no installation is created meanwhile.
	ReclaimRequestedAt *time.Time
}

// Live reports whether the device holds the address.
func (a *DeviceAddress) Live() bool { return a.ReleasedAt == nil }

const deviceAddressColumns = `device_id, family, pool_id, address, allocated_at, released_at, quarantine_until, reclaim_requested_at`

func scanDeviceAddress(row pgx.Row) (*DeviceAddress, error) {
	var a DeviceAddress
	var fam int16
	if err := row.Scan(&a.DeviceID, &fam, &a.PoolID, &a.Address, &a.AllocatedAt, &a.ReleasedAt, &a.QuarantineUntil, &a.ReclaimRequestedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoDeviceAddress
		}
		return nil, err
	}
	a.Family = int(fam)
	return &a, nil
}

// DeviceFleetAddress returns the device's live fleet address of a family
// (ErrNoDeviceAddress if it holds none).
func DeviceFleetAddress(ctx context.Context, db database.DBTX, deviceID uuid.UUID, family int) (*DeviceAddress, error) {
	return scanDeviceAddress(db.QueryRow(ctx, `SELECT `+deviceAddressColumns+` FROM device_addresses
		WHERE device_id = $1 AND family = $2 AND released_at IS NULL`, deviceID, family))
}

// AllocateFleet returns the device's fleet address of a family, allocating
// one if it holds none (idempotent; called lazily on the device's first
// profile or connect, owner decision D2). Call it in the transaction that
// uses the address. It locks the family's fleet pool row, so allocations
// are serialised per family.
//
// A device whose address was released gets the same address back if no
// other device holds it and it is not in another device's quarantine;
// otherwise, and for a new device, the lowest address that is neither live
// nor in quarantine. Only active devices get an address
// (ErrDeviceInactive). An exhausted pool returns a *FleetExhaustedError;
// a family without a pool ErrNoFleetPool.
func AllocateFleet(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, family int) (*DeviceAddress, error) {
	return allocateFleet(ctx, tx, deviceID, family, 0, 0)
}

// AllocateFleetCapped is AllocateFleet with a cap: a device that holds no
// live address of the family gets one only while its account holds fewer
// than maxPerUser live addresses of the family (devices of any status;
// ErrFleetAddressLimit otherwise). maxPerUser <= 0 means no cap. The count
// is taken under the family's pool lock, so concurrent allocations of one
// account cannot pass the cap together.
func AllocateFleetCapped(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, family, maxPerUser int) (*DeviceAddress, error) {
	return allocateFleet(ctx, tx, deviceID, family, 0, maxPerUser)
}

// allocateFleet is AllocateFleet; a positive limit narrows the usable
// offsets to 2..limit+1 (tests exhaust the pool cheaply with it), a
// positive maxPerUser caps the account's live addresses.
func allocateFleet(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, family int, limit int64, maxPerUser int) (*DeviceAddress, error) {
	if family != IPv4 && family != IPv6 {
		return nil, fmt.Errorf("ipam: unknown address family %d", family)
	}
	pool, err := GetFleetPool(ctx, tx, family, true)
	if err != nil {
		return nil, err
	}
	var userID uuid.UUID
	err = tx.QueryRow(ctx, `SELECT user_id FROM devices WHERE id = $1 AND status = 'active'`, deviceID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDeviceInactive
	}
	if err != nil {
		return nil, fmt.Errorf("ipam: read device: %w", err)
	}
	cur, err := scanDeviceAddress(tx.QueryRow(ctx, `SELECT `+deviceAddressColumns+` FROM device_addresses
		WHERE device_id = $1 AND family = $2 FOR UPDATE`, deviceID, family))
	switch {
	case err == nil && cur.Live() && cur.ReclaimRequestedAt != nil:
		// In use again (a profile request or a connect): the reclaim
		// sweep stops, and the fleet reconciler installs the device
		// again.
		return scanDeviceAddress(tx.QueryRow(ctx, `UPDATE device_addresses SET reclaim_requested_at = NULL
			WHERE device_id = $1 AND family = $2 RETURNING `+deviceAddressColumns, deviceID, family))
	case err == nil && cur.Live():
		return cur, nil
	case err != nil && !errors.Is(err, ErrNoDeviceAddress):
		return nil, fmt.Errorf("ipam: read device address: %w", err)
	}
	if maxPerUser > 0 {
		var held int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_addresses a JOIN devices d ON d.id = a.device_id
			WHERE d.user_id = $1 AND a.family = $2 AND a.released_at IS NULL`, userID, family).Scan(&held); err != nil {
			return nil, fmt.Errorf("ipam: count the account's fleet addresses: %w", err)
		}
		if held >= maxPerUser {
			return nil, ErrFleetAddressLimit
		}
	}
	maxOff := PoolSize(pool.Prefix) + 1
	if limit > 0 && limit+1 < maxOff {
		maxOff = limit + 1
	}
	var addr netip.Prefix
	reuse := false
	if cur != nil && cur.PoolID == pool.ID {
		// The device's own released address, if it is still a usable
		// address of the pool and nobody else holds it, and no other
		// account's device has it in quarantine.
		if err := tx.QueryRow(ctx, `SELECT CASE WHEN $1::inet << $3::cidr
				THEN ($1::inet - network($3::cidr)) BETWEEN 2 AND $4 AND NOT EXISTS (
					SELECT 1 FROM device_addresses d JOIN devices o ON o.id = d.device_id
					WHERE d.address = $1 AND d.device_id <> $2
					  AND (d.released_at IS NULL OR (d.quarantine_until > now() AND o.user_id <> $5)))
				ELSE false END`,
			cur.Address, deviceID, pool.Prefix, maxOff, userID).Scan(&reuse); err != nil {
			return nil, fmt.Errorf("ipam: check released address: %w", err)
		}
		addr = cur.Address
	}
	if !reuse {
		// An address another device of the same account released less than
		// Quarantine ago (lowest first), if no device holds it and no other
		// account's device has it in quarantine.
		err := tx.QueryRow(ctx, `
			SELECT q.address FROM device_addresses q JOIN devices qd ON qd.id = q.device_id
			WHERE q.pool_id = $1 AND qd.user_id = $2 AND q.device_id <> $3
			  AND q.released_at IS NOT NULL AND q.quarantine_until > now()
			  AND q.address << $4::cidr AND (q.address - network($4::cidr)) BETWEEN 2 AND $5
			  AND NOT EXISTS (SELECT 1 FROM device_addresses o JOIN devices od ON od.id = o.device_id
			                  WHERE o.address = q.address
			                    AND (o.released_at IS NULL OR (o.quarantine_until > now() AND od.user_id <> $2)))
			ORDER BY q.address LIMIT 1`, pool.ID, userID, deviceID, pool.Prefix, maxOff).Scan(&addr)
		switch {
		case err == nil:
			reuse = true
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, fmt.Errorf("ipam: reuse the account's quarantined address: %w", err)
		}
	}
	if !reuse {
		err := tx.QueryRow(ctx, `
			WITH taken AS (
				-- Containment first: the offset of an address outside the
				-- prefix can exceed bigint.
				SELECT d.address - network($1::cidr) AS off FROM device_addresses d
				WHERE d.address << $1::cidr AND (d.released_at IS NULL OR d.quarantine_until > now())
			), cand AS (
				SELECT 2::bigint AS off UNION SELECT off + 1 FROM taken
			)
			SELECT set_masklen(network($1::cidr) + c.off, CASE family($1::cidr) WHEN 4 THEN 32 ELSE 128 END)
			FROM cand c
			WHERE c.off BETWEEN 2 AND $2 AND NOT EXISTS (SELECT 1 FROM taken t WHERE t.off = c.off)
			ORDER BY c.off
			LIMIT 1`, pool.Prefix, maxOff).Scan(&addr)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &FleetExhaustedError{Family: family, Prefix: pool.Prefix, Usable: maxOff - 1}
		}
		if err != nil {
			return nil, fmt.Errorf("ipam: allocate fleet address: %w", err)
		}
	}
	out, err := scanDeviceAddress(tx.QueryRow(ctx, `
		INSERT INTO device_addresses (device_id, family, pool_id, address) VALUES ($1, $2, $3, $4)
		ON CONFLICT (device_id, family) DO UPDATE
		   SET pool_id = EXCLUDED.pool_id, address = EXCLUDED.address, allocated_at = now(),
		       released_at = NULL, quarantine_until = NULL, reclaim_requested_at = NULL
		RETURNING `+deviceAddressColumns, deviceID, family, pool.ID, addr))
	if err != nil {
		return nil, fmt.Errorf("ipam: store fleet address: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE vpn_fleet_pools SET last_allocated_at = now() WHERE id = $1`, pool.ID); err != nil {
		return nil, fmt.Errorf("ipam: stamp fleet pool: %w", err)
	}
	return out, nil
}

// liveFleetInstallation reports whether the device has a fleet
// installation that a node may still accept.
const liveFleetInstallation = `EXISTS (SELECT 1 FROM vpn_peers p WHERE p.device_id = $1 AND p.scope = 'fleet'
	AND p.status IN ('provisioning', 'active', 'revoking'))`

// release moves the device's live fleet addresses into quarantine.
func release(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID) (int, error) {
	tag, err := tx.Exec(ctx, `UPDATE device_addresses SET released_at = now(), quarantine_until = now() + make_interval(secs => $2),
		reclaim_requested_at = NULL
		WHERE device_id = $1 AND released_at IS NULL`, deviceID, Quarantine.Seconds())
	if err != nil {
		return 0, fmt.Errorf("ipam: release fleet addresses: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// ReleaseFleetAddresses releases the fleet addresses of a revoked device
// into quarantine and reports how many it released (0 if it held none).
// It refuses while the device is not revoked (ErrDeviceNotRevoked) or any
// of its fleet installations is still live, in particular revoking
// (ErrFleetAddressInUse): a node may still accept the address until its
// removal is confirmed. Call it in a transaction; it locks the device's
// address rows.
func ReleaseFleetAddresses(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID) (int, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM device_addresses WHERE device_id = $1 FOR UPDATE`, deviceID); err != nil {
		return 0, fmt.Errorf("ipam: lock device addresses: %w", err)
	}
	var revoked, inUse bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1 AND status = 'revoked'), `+liveFleetInstallation,
		deviceID).Scan(&revoked, &inUse); err != nil {
		return 0, fmt.Errorf("ipam: check device: %w", err)
	}
	if !revoked {
		return 0, ErrDeviceNotRevoked
	}
	if inUse {
		return 0, ErrFleetAddressInUse
	}
	return release(ctx, tx, deviceID)
}

// idleDevice is the condition that device_addresses row d's device has
// shown no sign of use for the interval in seconds given by parameter
// $<param>: its newest handshake on any node, or its allocation if newer
// (or if it never had one).
func idleDevice(param int) string {
	return fmt.Sprintf(`GREATEST(d.allocated_at, (SELECT max(s.last_handshake_at) FROM vpn_sessions s WHERE s.device_id = d.device_id))
	< now() - make_interval(secs => $%d)`, param)
}

// IdleFleetAddresses lists devices (oldest allocation first, at most
// limit) that hold a fleet address and have had no handshake on any node
// for idle (FleetReclaimAfter), counting from the allocation for a device
// that never had one, and are not marked for reclaim yet. The reclaim
// sweep (provisioning, Phase 3D) marks them (RequestFleetReclaim), revokes
// their fleet installations, then calls ReclaimFleetAddresses.
func IdleFleetAddresses(ctx context.Context, db database.DBTX, idle time.Duration, limit int) ([]uuid.UUID, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := db.Query(ctx, `
		SELECT d.device_id FROM device_addresses d
		WHERE d.released_at IS NULL AND d.reclaim_requested_at IS NULL AND d.allocated_at < now() - make_interval(secs => $1)
		  AND `+idleDevice(1)+`
		GROUP BY d.device_id ORDER BY min(d.allocated_at), d.device_id LIMIT $2`, idle.Seconds(), limit)
	if err != nil {
		return nil, fmt.Errorf("ipam: list idle fleet addresses: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("ipam: list idle fleet addresses: %w", err)
	}
	return ids, nil
}

// ReclaimFleetAddresses releases an idle device's fleet addresses into
// quarantine (owner decision D2) and reports how many it released: 0 when
// the device is no longer idle (a handshake since) or holds none. Like
// ReleaseFleetAddresses it refuses while a fleet installation of the
// device is still live (ErrFleetAddressInUse). Call it in a transaction;
// it locks the device's address rows.
func ReclaimFleetAddresses(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, idle time.Duration) (int, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM device_addresses WHERE device_id = $1 FOR UPDATE`, deviceID); err != nil {
		return 0, fmt.Errorf("ipam: lock device addresses: %w", err)
	}
	var stillIdle, inUse bool
	if err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM device_addresses d WHERE d.device_id = $1 AND d.released_at IS NULL AND `+idleDevice(2)+`),
			`+liveFleetInstallation, deviceID, idle.Seconds()).Scan(&stillIdle, &inUse); err != nil {
		return 0, fmt.Errorf("ipam: check idle device: %w", err)
	}
	if !stillIdle {
		return 0, nil
	}
	if inUse {
		return 0, ErrFleetAddressInUse
	}
	return release(ctx, tx, deviceID)
}

// RequestFleetReclaim marks the device's live fleet addresses as being
// reclaimed (migration 00061), in tx, if the device is still idle for
// idle, and reports whether it did. While marked, the fleet reconciler
// installs nothing for the device, so its installations can be removed
// and the address released (ReclaimFleetAddresses) without being created
// again in between. It locks the device's address rows.
func RequestFleetReclaim(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, idle time.Duration) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE device_addresses d SET reclaim_requested_at = now()
		WHERE d.device_id = $1 AND d.released_at IS NULL AND d.reclaim_requested_at IS NULL AND `+idleDevice(2),
		deviceID, idle.Seconds())
	if err != nil {
		return false, fmt.Errorf("ipam: request fleet reclaim: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// CancelFleetReclaim clears the reclaim mark of a device that is no longer
// idle (a handshake since), in tx, and reports whether it did.
func CancelFleetReclaim(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, idle time.Duration) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE device_addresses d SET reclaim_requested_at = NULL
		WHERE d.device_id = $1 AND d.released_at IS NULL AND d.reclaim_requested_at IS NOT NULL AND NOT (`+idleDevice(2)+`)`,
		deviceID, idle.Seconds())
	if err != nil {
		return false, fmt.Errorf("ipam: cancel fleet reclaim: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ReclaimingFleetAddresses lists devices (oldest mark first, at most
// limit) whose live fleet address is marked for reclaim.
func ReclaimingFleetAddresses(ctx context.Context, db database.DBTX, limit int) ([]uuid.UUID, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := db.Query(ctx, `SELECT device_id FROM device_addresses WHERE released_at IS NULL AND reclaim_requested_at IS NOT NULL
		GROUP BY device_id ORDER BY min(reclaim_requested_at), device_id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("ipam: list reclaiming fleet addresses: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("ipam: list reclaiming fleet addresses: %w", err)
	}
	return ids, nil
}

// RevokedDeviceFleetAddresses lists revoked devices (at most limit) that
// still hold a live fleet address, for ReleaseFleetAddresses.
func RevokedDeviceFleetAddresses(ctx context.Context, db database.DBTX, limit int) ([]uuid.UUID, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := db.Query(ctx, `SELECT DISTINCT a.device_id FROM device_addresses a JOIN devices d ON d.id = a.device_id
		WHERE a.released_at IS NULL AND d.status = 'revoked' ORDER BY a.device_id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("ipam: list revoked devices' fleet addresses: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("ipam: list revoked devices' fleet addresses: %w", err)
	}
	return ids, nil
}

// FleetUsage counts the pool's live addresses and those in quarantine.
func FleetUsage(ctx context.Context, db database.DBTX, p *FleetPool) (live, quarantined int64, err error) {
	err = db.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM device_addresses WHERE pool_id = $1 AND released_at IS NULL),
			(SELECT count(DISTINCT q.address) FROM device_addresses q
			  WHERE q.pool_id = $1 AND q.released_at IS NOT NULL AND q.quarantine_until > now()
			    AND NOT EXISTS (SELECT 1 FROM device_addresses l WHERE l.address = q.address AND l.released_at IS NULL))`,
		p.ID).Scan(&live, &quarantined)
	if err != nil {
		return 0, 0, fmt.Errorf("ipam: fleet usage: %w", err)
	}
	return live, quarantined, nil
}
