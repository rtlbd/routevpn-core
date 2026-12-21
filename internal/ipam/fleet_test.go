package ipam_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

type fleetFixture struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	userID uuid.UUID
	nodeID uuid.UUID
}

func newFleetFixture(t *testing.T) *fleetFixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fleetFixture{t: t, ctx: context.Background(), pool: pool}
	f.row(`INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`, &f.userID, uuid.NewString()+"@example.com")
	f.nodeID = f.node("fleet-1", "awg", "{peersync.v1,fleet_address.v1}")
	return f
}

func (f *fleetFixture) row(q string, dst any, args ...any) {
	f.t.Helper()
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(dst); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fleetFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// node creates a node with a status row reporting backend (NULL when
// empty) and capabilities.
func (f *fleetFixture) node(name, backend, caps string) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	f.row(`INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 100) RETURNING id`, &id, name)
	f.exec(`INSERT INTO vpn_node_status (node_id, engine_backend, capabilities) VALUES ($1, NULLIF($2, ''), $3::text[])`, id, backend, caps)
	return id
}

func (f *fleetFixture) device() uuid.UUID {
	f.t.Helper()
	return f.deviceOf(f.userID)
}

// user creates another account.
func (f *fleetFixture) user() uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	f.row(`INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`, &id, uuid.NewString()+"@example.com")
	return id
}

func (f *fleetFixture) deviceOf(userID uuid.UUID) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	f.row(`INSERT INTO devices (user_id, name, platform) VALUES ($1, 'd', 'android') RETURNING id`, &id, userID)
	return id
}

func (f *fleetFixture) allocateCapped(deviceID uuid.UUID, maxPerUser int) (*ipam.DeviceAddress, error) {
	var a *ipam.DeviceAddress
	err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		var err error
		a, err = ipam.AllocateFleetCapped(f.ctx, tx, deviceID, ipam.IPv4, maxPerUser)
		return err
	})
	return a, err
}

func (f *fleetFixture) revokeDevice(id uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'user' WHERE id = $1`, id)
}

func (f *fleetFixture) allocate(deviceID uuid.UUID, family int) (*ipam.DeviceAddress, error) {
	return f.allocateLimited(deviceID, family, 0)
}

func (f *fleetFixture) allocateLimited(deviceID uuid.UUID, family int, limit int64) (*ipam.DeviceAddress, error) {
	var a *ipam.DeviceAddress
	err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		var err error
		a, err = ipam.AllocateFleetLimited(f.ctx, tx, deviceID, family, limit)
		return err
	})
	return a, err
}

func (f *fleetFixture) mustAllocate(deviceID uuid.UUID, want string) *ipam.DeviceAddress {
	f.t.Helper()
	a, err := f.allocate(deviceID, ipam.IPv4)
	if err != nil || a.Address.String() != want || !a.Live() {
		f.t.Fatalf("allocate for %s: %+v %v, want %s", deviceID, a, err, want)
	}
	return a
}

// installation inserts a fleet installation of the device on the
// fixture's node with the given status and returns its id.
func (f *fleetFixture) installation(deviceID uuid.UUID, addr netip.Prefix, status string) uuid.UUID {
	f.t.Helper()
	var keyID, peerID uuid.UUID
	// The device's active key, created on first use.
	f.row(`WITH k AS (
			INSERT INTO device_keys (device_id, public_key)
			SELECT $1, decode(md5(random()::text) || md5(random()::text), 'hex')
			WHERE NOT EXISTS (SELECT 1 FROM device_keys WHERE device_id = $1 AND revoked_at IS NULL)
			RETURNING id)
		SELECT id FROM k UNION ALL SELECT id FROM device_keys WHERE device_id = $1 AND revoked_at IS NULL`, &keyID, deviceID)
	f.row(`INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address, status,
			activated_at, revoke_requested_at, revoke_reason, revoked_at, not_after)
		SELECT $1, $2, $3, $4, 'fleet', (SELECT id FROM vpn_fleet_pools WHERE family = 4), $5, $6,
			CASE WHEN $6 = 'active' THEN now() END,
			CASE WHEN $6 IN ('revoking', 'revoked') THEN now() END,
			CASE WHEN $6 IN ('revoking', 'revoked') THEN 'device_revoked' END,
			CASE WHEN $6 = 'revoked' THEN now() END, now() + interval '30 days'
		RETURNING id`, &peerID, f.userID, deviceID, keyID, f.nodeID, addr, status)
	return peerID
}

func (f *fleetFixture) release(deviceID uuid.UUID) (int, error) {
	var n int
	err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		var err error
		n, err = ipam.ReleaseFleetAddresses(f.ctx, tx, deviceID)
		return err
	})
	return n, err
}

func (f *fleetFixture) reclaim(deviceID uuid.UUID) (int, error) {
	var n int
	err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		var err error
		n, err = ipam.ReclaimFleetAddresses(f.ctx, tx, deviceID, ipam.FleetReclaimAfter)
		return err
	})
	return n, err
}

func TestFleetAllocateLowestFreeIdempotentAndUnique(t *testing.T) {
	f := newFleetFixture(t)
	p, err := ipam.GetFleetPool(f.ctx, f.pool, ipam.IPv4, false)
	if err != nil || p.Prefix != ipam.FleetIPv4 || p.Usable() != 65532 || p.LastAllocatedAt != nil {
		t.Fatalf("seeded IPv4 fleet pool: %+v %v", p, err)
	}
	d1, d2, d3 := f.device(), f.device(), f.device()
	a1 := f.mustAllocate(d1, "10.200.0.2/32") // .0 network, .1 the fleet engines
	f.mustAllocate(d2, "10.200.0.3/32")
	// Idempotent: the same device keeps its address and allocation time.
	again := f.mustAllocate(d1, "10.200.0.2/32")
	if !again.AllocatedAt.Equal(a1.AllocatedAt) || again.PoolID != p.ID {
		t.Fatalf("second allocation changed the row: %+v -> %+v", a1, again)
	}
	f.mustAllocate(d3, "10.200.0.4/32")
	got, err := ipam.DeviceFleetAddress(f.ctx, f.pool, d2, ipam.IPv4)
	if err != nil || got.Address.String() != "10.200.0.3/32" {
		t.Fatalf("DeviceFleetAddress: %+v %v", got, err)
	}
	if _, err := ipam.DeviceFleetAddress(f.ctx, f.pool, f.device(), ipam.IPv4); !errors.Is(err, ipam.ErrNoDeviceAddress) {
		t.Fatalf("device without address: %v", err)
	}
	if p, err = ipam.GetFleetPool(f.ctx, f.pool, ipam.IPv4, false); err != nil || p.LastAllocatedAt == nil {
		t.Fatalf("last_allocated_at not stamped: %+v %v", p, err)
	}
	live, quarantined, err := ipam.FleetUsage(f.ctx, f.pool, p)
	if err != nil || live != 3 || quarantined != 0 {
		t.Fatalf("usage: %d live, %d quarantined, %v", live, quarantined, err)
	}

	// The database refuses a second live holder of an address.
	_, err = f.pool.Exec(f.ctx, `INSERT INTO device_addresses (device_id, family, pool_id, address) VALUES ($1, 4, $2, '10.200.0.2/32')`,
		f.device(), p.ID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "device_addresses_live_address_uq" {
		t.Fatalf("duplicate live address: %v", err)
	}

	// Revoked or unknown devices get no address; nor does an unknown family.
	revoked := f.device()
	f.revokeDevice(revoked)
	for _, id := range []uuid.UUID{revoked, uuid.New()} {
		if _, err := f.allocate(id, ipam.IPv4); !errors.Is(err, ipam.ErrDeviceInactive) {
			t.Fatalf("inactive device %s: %v", id, err)
		}
	}
	if _, err := f.allocate(d1, 5); err == nil {
		t.Fatal("family 5 accepted")
	}
	// IPv6 needs its pool first.
	if _, err := f.allocate(d1, ipam.IPv6); !errors.Is(err, ipam.ErrNoFleetPool) {
		t.Fatalf("IPv6 without a pool: %v", err)
	}
}

func TestFleetReleaseGuardAndQuarantine(t *testing.T) {
	f := newFleetFixture(t)
	d1, d2 := f.device(), f.device()
	a1 := f.mustAllocate(d1, "10.200.0.2/32")
	f.mustAllocate(d2, "10.200.0.3/32")

	// Not revoked: refused.
	if _, err := f.release(d1); !errors.Is(err, ipam.ErrDeviceNotRevoked) {
		t.Fatalf("release of an active device: %v", err)
	}
	// Revoked, but an installation is still revoking (or live): refused.
	f.revokeDevice(d1)
	peer := f.installation(d1, a1.Address, "revoking")
	if _, err := f.release(d1); !errors.Is(err, ipam.ErrFleetAddressInUse) {
		t.Fatalf("release with a revoking installation: %v", err)
	}
	f.exec(`UPDATE vpn_peers SET status = 'revoked', revoked_at = now() WHERE id = $1`, peer)
	f.installation(d1, a1.Address, "failed") // finished installations do not hold it
	if n, err := f.release(d1); err != nil || n != 1 {
		t.Fatalf("release: %d %v", n, err)
	}
	if n, err := f.release(d1); err != nil || n != 0 {
		t.Fatalf("second release: %d %v", n, err)
	}
	var released, until time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT released_at, quarantine_until FROM device_addresses WHERE device_id = $1`, d1).
		Scan(&released, &until); err != nil {
		t.Fatal(err)
	}
	if d := until.Sub(released); d != ipam.Quarantine {
		t.Fatalf("quarantine lasts %s", d)
	}
	if _, err := ipam.DeviceFleetAddress(f.ctx, f.pool, d1, ipam.IPv4); !errors.Is(err, ipam.ErrNoDeviceAddress) {
		t.Fatalf("released address still live: %v", err)
	}

	// In quarantine: another account's device skips it.
	d3 := f.deviceOf(f.user())
	f.mustAllocate(d3, "10.200.0.4/32")
	p, err := ipam.GetFleetPool(f.ctx, f.pool, ipam.IPv4, false)
	if err != nil {
		t.Fatal(err)
	}
	if live, quarantined, err := ipam.FleetUsage(f.ctx, f.pool, p); err != nil || live != 2 || quarantined != 1 {
		t.Fatalf("usage: %d live, %d quarantined, %v", live, quarantined, err)
	}
	// After the quarantine it is the lowest free address again.
	f.exec(`UPDATE device_addresses SET released_at = now() - interval '25 hours', quarantine_until = now() - interval '1 hour',
		allocated_at = now() - interval '26 hours' WHERE device_id = $1`, d1)
	d4 := f.deviceOf(f.user())
	f.mustAllocate(d4, "10.200.0.2/32")
	if live, quarantined, err := ipam.FleetUsage(f.ctx, f.pool, p); err != nil || live != 3 || quarantined != 0 {
		t.Fatalf("usage after reuse: %d live, %d quarantined, %v", live, quarantined, err)
	}
}

func TestFleetReclaimIdleAndReuseOwnAddress(t *testing.T) {
	f := newFleetFixture(t)
	idle, busy, fresh := f.device(), f.device(), f.device()
	a := f.mustAllocate(idle, "10.200.0.2/32")
	b := f.mustAllocate(busy, "10.200.0.3/32")
	f.mustAllocate(fresh, "10.200.0.4/32")
	f.exec(`UPDATE device_addresses SET allocated_at = now() - interval '40 days' WHERE device_id IN ($1, $2)`, idle, busy)
	// busy had a handshake 2 days ago (on a fleet installation).
	peer := f.installation(busy, b.Address, "active")
	f.exec(`INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
		VALUES ($1, $2, $3, $4, now() - interval '3 days', now() - interval '2 days')`, peer, f.userID, busy, f.nodeID)

	ids, err := ipam.IdleFleetAddresses(f.ctx, f.pool, ipam.FleetReclaimAfter, 10)
	if err != nil || len(ids) != 1 || ids[0] != idle {
		t.Fatalf("idle devices: %v %v (want only %s)", ids, err, idle)
	}
	if n, err := f.reclaim(busy); err != nil || n != 0 {
		t.Fatalf("reclaim of a busy device: %d %v", n, err)
	}
	// An idle device whose installation is still live is refused.
	inst := f.installation(idle, a.Address, "active")
	if _, err := f.reclaim(idle); !errors.Is(err, ipam.ErrFleetAddressInUse) {
		t.Fatalf("reclaim with a live installation: %v", err)
	}
	f.exec(`UPDATE vpn_peers SET status = 'revoked', revoke_requested_at = now(), revoke_reason = 'idle', revoked_at = now() WHERE id = $1`, inst)
	if n, err := f.reclaim(idle); err != nil || n != 1 {
		t.Fatalf("reclaim: %d %v", n, err)
	}
	if ids, err := ipam.IdleFleetAddresses(f.ctx, f.pool, ipam.FleetReclaimAfter, 10); err != nil || len(ids) != 0 {
		t.Fatalf("idle devices after the reclaim: %v %v", ids, err)
	}
	// The device comes back within the quarantine: it gets its own address
	// again (another account's device never could).
	f.mustAllocate(f.deviceOf(f.user()), "10.200.0.5/32")
	back := f.mustAllocate(idle, "10.200.0.2/32")
	if back.ReleasedAt != nil || !back.AllocatedAt.After(a.AllocatedAt) {
		t.Fatalf("returning device: %+v", back)
	}
}

// TestFleetQuarantineSameAccount (security review S3): an address in
// quarantine goes back to a device of the account that released it (the
// lowest first), never to another account's device; once reused it is
// live again and no longer counted as quarantined.
func TestFleetQuarantineSameAccount(t *testing.T) {
	f := newFleetFixture(t)
	old1, old2, keep := f.device(), f.device(), f.device()
	f.mustAllocate(old1, "10.200.0.2/32")
	f.mustAllocate(old2, "10.200.0.3/32")
	f.mustAllocate(keep, "10.200.0.4/32")
	for _, d := range []uuid.UUID{old2, old1} {
		f.revokeDevice(d)
		if n, err := f.release(d); err != nil || n != 1 {
			t.Fatalf("release: %d %v", n, err)
		}
	}
	f.mustAllocate(f.deviceOf(f.user()), "10.200.0.5/32")
	f.mustAllocate(f.device(), "10.200.0.2/32")
	f.mustAllocate(f.device(), "10.200.0.3/32")
	f.mustAllocate(f.device(), "10.200.0.6/32")
	p, err := ipam.GetFleetPool(f.ctx, f.pool, ipam.IPv4, false)
	if err != nil {
		t.Fatal(err)
	}
	if live, quarantined, err := ipam.FleetUsage(f.ctx, f.pool, p); err != nil || live != 5 || quarantined != 0 {
		t.Fatalf("usage: %d live, %d quarantined, %v", live, quarantined, err)
	}
	// A quarantine another account also holds on the address is not
	// reused: the address went to it before (an older release).
	other := f.user()
	od := f.deviceOf(other)
	f.mustAllocate(od, "10.200.0.7/32")
	f.revokeDevice(od)
	if _, err := f.release(od); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO device_addresses (device_id, family, pool_id, address, allocated_at, released_at, quarantine_until)
		VALUES ($1, 4, $2, '10.200.0.7/32', now() - interval '2 hours', now() - interval '1 hour', now() + interval '23 hours')`,
		f.revokedDevice(), p.ID)
	f.mustAllocate(f.device(), "10.200.0.8/32")
}

// revokedDevice is a revoked device of the fixture's account.
func (f *fleetFixture) revokedDevice() uuid.UUID {
	f.t.Helper()
	d := f.device()
	f.revokeDevice(d)
	return d
}

// TestFleetAddressCap (security review S3): an account holds at most
// maxPerUser live addresses; a device that holds one keeps it (and a
// reclaim mark ends) at the cap; released addresses do not count; zero
// means no cap; and concurrent allocations of one account cannot pass it
// together (the count is taken under the pool lock).
func TestFleetAddressCap(t *testing.T) {
	f := newFleetFixture(t)
	d1, d2, d3 := f.device(), f.device(), f.device()
	for _, d := range []uuid.UUID{d1, d2} {
		if _, err := f.allocateCapped(d, 2); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.allocateCapped(d3, 2); !errors.Is(err, ipam.ErrFleetAddressLimit) {
		t.Fatalf("over the cap: %v", err)
	}
	if a, err := f.allocateCapped(d1, 2); err != nil || a.Address.String() != "10.200.0.2/32" {
		t.Fatalf("a holder at the cap: %+v %v", a, err)
	}
	f.exec(`UPDATE device_addresses SET reclaim_requested_at = now() WHERE device_id = $1`, d2)
	if a, err := f.allocateCapped(d2, 2); err != nil || a.ReclaimRequestedAt != nil {
		t.Fatalf("reclaim mark at the cap: %+v %v", a, err)
	}
	// Another account is not affected.
	if _, err := f.allocateCapped(f.deviceOf(f.user()), 2); err != nil {
		t.Fatalf("another account: %v", err)
	}
	// A revoked device still holding its address counts; once released, not.
	f.revokeDevice(d1)
	if _, err := f.allocateCapped(d3, 2); !errors.Is(err, ipam.ErrFleetAddressLimit) {
		t.Fatalf("unreleased address of a revoked device: %v", err)
	}
	if _, err := f.release(d1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.allocateCapped(d3, 2); err != nil {
		t.Fatalf("after the release: %v", err)
	}
	if _, err := f.allocateCapped(f.device(), 0); err != nil {
		t.Fatalf("no cap: %v", err)
	}

	// Concurrency: six devices of a fresh account, cap 3.
	u := f.user()
	devs := make([]uuid.UUID, 6)
	for i := range devs {
		devs[i] = f.deviceOf(u)
	}
	errs := make(chan error, len(devs))
	start := make(chan struct{})
	for _, d := range devs {
		go func() {
			<-start
			_, err := f.allocateCapped(d, 3)
			errs <- err
		}()
	}
	close(start)
	var ok, limited int
	for range devs {
		switch err := <-errs; {
		case err == nil:
			ok++
		case errors.Is(err, ipam.ErrFleetAddressLimit):
			limited++
		default:
			t.Fatal(err)
		}
	}
	var live int
	f.row(`SELECT count(*) FROM device_addresses a JOIN devices d ON d.id = a.device_id WHERE d.user_id = $1 AND a.released_at IS NULL`,
		&live, u)
	if ok != 3 || limited != 3 || live != 3 {
		t.Fatalf("concurrent: %d allocated, %d limited, %d live", ok, limited, live)
	}
}

func TestFleetExhaustion(t *testing.T) {
	f := newFleetFixture(t)
	for i, want := range []string{"10.200.0.2/32", "10.200.0.3/32", "10.200.0.4/32"} {
		if a, err := f.allocateLimited(f.device(), ipam.IPv4, 3); err != nil || a.Address.String() != want {
			t.Fatalf("allocation %d: %+v %v", i, a, err)
		}
	}
	_, err := f.allocateLimited(f.device(), ipam.IPv4, 3)
	var ex *ipam.FleetExhaustedError
	if !errors.Is(err, ipam.ErrFleetExhausted) || !errors.As(err, &ex) || ex.Usable != 3 || ex.Family != ipam.IPv4 ||
		ex.Prefix != ipam.FleetIPv4 {
		t.Fatalf("exhaustion: %v (%+v)", err, ex)
	}

	// The real bounds: fill offsets 2 … 65532 in SQL, then the last usable
	// address is 10.200.255.253; the probe (.255.254) and broadcast
	// (.255.255) are never handed out.
	f.exec(`WITH d AS (
			INSERT INTO devices (user_id, name, platform) SELECT $1, 'bulk', 'linux' FROM generate_series(1, 65531 - 3) RETURNING id
		), n AS (SELECT id, row_number() OVER (ORDER BY id) + 4 AS off FROM d)
		INSERT INTO device_addresses (device_id, family, pool_id, address)
		SELECT n.id, 4, (SELECT id FROM vpn_fleet_pools WHERE family = 4), set_masklen('10.200.0.0'::inet + n.off, 32) FROM n`, f.userID)
	f.mustAllocate(f.device(), "10.200.255.253/32")
	_, err = f.allocate(f.device(), ipam.IPv4)
	if !errors.As(err, &ex) || ex.Usable != 65532 {
		t.Fatalf("full pool: %v", err)
	}
}

func TestFleetConcurrentAllocations(t *testing.T) {
	f := newFleetFixture(t)
	d1, d2 := f.device(), f.device()

	// Transaction A holds the pool lock; B, for another device, waits for
	// it and then takes the next address.
	txA, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = txA.Rollback(f.ctx) }()
	a, err := ipam.AllocateFleet(f.ctx, txA, d1, ipam.IPv4)
	if err != nil || a.Address.String() != "10.200.0.2/32" {
		t.Fatalf("A: %+v %v", a, err)
	}
	type result struct {
		a   *ipam.DeviceAddress
		err error
	}
	done := make(chan result, 2)
	go func() {
		b, err := f.allocate(d2, ipam.IPv4)
		done <- result{b, err}
	}()
	// The same device at once in a third transaction: waits too and then
	// finds A's row.
	go func() {
		b, err := f.allocate(d1, ipam.IPv4)
		done <- result{b, err}
	}()
	waitForLockWaiters(t, f, 2)
	if err := txA.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for range 2 {
		r := <-done
		if r.err != nil {
			t.Fatalf("waiting allocation: %v", r.err)
		}
		got[r.a.DeviceID.String()+" "+r.a.Address.String()]++
	}
	if got[d2.String()+" 10.200.0.3/32"] != 1 || got[d1.String()+" 10.200.0.2/32"] != 1 {
		t.Fatalf("concurrent allocations: %v", got)
	}
	var rows int
	f.row(`SELECT count(*) FROM device_addresses`, &rows)
	if rows != 2 {
		t.Fatalf("%d address rows", rows)
	}
}

// waitForLockWaiters polls until n other sessions wait for a lock.
func waitForLockWaiters(t *testing.T, f *fleetFixture, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		f.row(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`, &waiting)
		if waiting >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d sessions wait for the pool lock", waiting)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFleetIPv6Pool(t *testing.T) {
	f := newFleetFixture(t)
	ula := netip.MustParsePrefix("fd12:3456:789a::/64")
	// Unset: nothing stored, nothing to check.
	if err := ipam.EnsureFleetPools(f.ctx, f.pool, netip.Prefix{}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"fd12:3456:789a::/48", "2001:db8::/64", "fd12:3456:789a:0:1::/64", "10.200.0.0/16"} {
		if err := ipam.EnsureFleetPools(f.ctx, f.pool, netip.MustParsePrefix(bad)); !errors.Is(err, ipam.ErrInvalidPrefix) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	for range 2 { // idempotent
		if err := ipam.EnsureFleetPools(f.ctx, f.pool, ula); err != nil {
			t.Fatal(err)
		}
	}
	if err := ipam.EnsureFleetPools(f.ctx, f.pool, netip.MustParsePrefix("fd99::/64")); !errors.Is(err, ipam.ErrFleetRangeChanged) {
		t.Fatalf("changed range: %v", err)
	}
	pools, err := ipam.FleetPools(f.ctx, f.pool)
	if err != nil || len(pools) != 2 || pools[0].Family != 4 || pools[1].Prefix != ula {
		t.Fatalf("pools: %v %v", pools, err)
	}
	d := f.device()
	for _, want := range []string{"fd12:3456:789a::2/128"} {
		if a, err := f.allocate(d, ipam.IPv6); err != nil || a.Address.String() != want || a.Family != ipam.IPv6 {
			t.Fatalf("IPv6: %+v %v", a, err)
		}
	}
	if a, err := f.allocate(f.device(), ipam.IPv6); err != nil || a.Address.String() != "fd12:3456:789a::3/128" {
		t.Fatalf("second IPv6: %+v %v", a, err)
	}
	// Both families of one device are independent rows.
	if a, err := f.allocate(d, ipam.IPv4); err != nil || a.Address.String() != "10.200.0.2/32" {
		t.Fatalf("IPv4 of the same device: %+v %v", a, err)
	}
}

func TestFleetOverlapChecks(t *testing.T) {
	f := newFleetFixture(t)
	super := ipam.DefaultAutoSupernet
	if err := ipam.CheckFleetOverlap(f.ctx, f.pool, super); err != nil {
		t.Fatalf("default supernet: %v", err)
	}
	if err := ipam.CheckFleetOverlap(f.ctx, f.pool, netip.MustParsePrefix("10.192.0.0/10")); !errors.Is(err, ipam.ErrFleetOverlap) {
		t.Fatalf("supernet over the fleet range: %v", err)
	}
	set := func(node uuid.UUID, cidr string) error {
		return pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
			_, _, err := ipam.Set(f.ctx, tx, node, "default", netip.MustParsePrefix(cidr), f.userID)
			return err
		})
	}
	xui := f.node("xui-1", "", "{}") // no backend reported: 3x-ui
	awg := f.node("awg-1", "awg", "{peersync.v1}")
	var fresh uuid.UUID // a node without a status row yet
	f.row(`INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('new-1', 'SG', 'Singapore', 'sg', 'new-1.example.net', 51820, 100, 100) RETURNING id`, &fresh)
	for name, node := range map[string]uuid.UUID{"3x-ui node": xui, "node without status": fresh} {
		err := set(node, "10.200.4.0/24")
		if !errors.Is(err, ipam.ErrFleetOverlap) || !errors.Is(err, ipam.ErrInvalidPrefix) || !strings.Contains(err.Error(), "10.200.0.0/16") {
			t.Fatalf("%s: %v", name, err)
		}
		if err := set(node, "10.64.0.0/16"); err != nil {
			t.Fatalf("%s outside the fleet range: %v", name, err)
		}
	}
	// An awg (session) node's engine subnet lies inside the fleet range.
	if err := set(awg, "10.200.0.0/16"); err != nil {
		t.Fatalf("awg node: %v", err)
	}
	// A fleet node gets no per-node pool at all.
	if err := set(f.nodeID, "10.65.0.0/16"); !errors.Is(err, ipam.ErrFleetNodePool) || !errors.Is(err, ipam.ErrInvalidPrefix) {
		t.Fatalf("fleet node: %v", err)
	}
	// The automatic choice refuses a supernet over the fleet range.
	if _, err := ipam.AutoPrefix(f.ctx, f.pool, netip.MustParsePrefix("10.192.0.0/10"), ipam.AutoPrefixBits); !errors.Is(err, ipam.ErrFleetOverlap) {
		t.Fatalf("AutoPrefix: %v", err)
	}
	if p, err := ipam.AutoPrefix(f.ctx, f.pool, super, ipam.AutoPrefixBits); err != nil || p.String() != "10.65.0.0/16" {
		t.Fatalf("AutoPrefix default: %s %v", p, err)
	}

	// Start-up: the awg pool is ignored; a 3x-ui pool inside the fleet range
	// (from before this check, written directly) stops the start.
	if err := ipam.CheckFleetOverlap(f.ctx, f.pool, super); err != nil {
		t.Fatalf("with an awg pool: %v", err)
	}
	f.exec(`UPDATE ip_pools SET cidr = '10.200.9.0/24' WHERE node_id = $1`, xui)
	err := ipam.CheckFleetOverlap(f.ctx, f.pool, super)
	if !errors.Is(err, ipam.ErrFleetOverlap) || !strings.Contains(err.Error(), `"xui-1"`) || !strings.Contains(err.Error(), "10.200.9.0/24") {
		t.Fatalf("3x-ui pool in the fleet range: %v", err)
	}
	// A decommissioned node's pool no longer counts.
	f.exec(`UPDATE vpn_nodes SET admin_state = 'disabled', auto_enable = false, decommissioned_at = now(), decommission_reason = 'gone' WHERE id = $1`, xui)
	if err := ipam.CheckFleetOverlap(f.ctx, f.pool, super); err != nil {
		t.Fatalf("decommissioned node: %v", err)
	}
	// The IPv6 fleet range is checked the same way.
	ula := netip.MustParsePrefix("fd12:3456:789a::/64")
	if err := ipam.EnsureFleetPools(f.ctx, f.pool, ula); err != nil {
		t.Fatal(err)
	}
	if err := set(fresh, "fd12:3456:789a::/80"); !errors.Is(err, ipam.ErrFleetOverlap) {
		t.Fatalf("IPv6 pool in the fleet range: %v", err)
	}
	if err := set(fresh, "fd12:3456:789b::/64"); err != nil {
		t.Fatalf("IPv6 pool outside the fleet range: %v", err)
	}
}

// TestFleetRowsBlockNodePool: a node that still holds a live fleet
// installation gets no per-node pool even after it stopped reporting
// fleet_address.v1 (step 3C leftover); once the installation is gone it
// can.
func TestFleetRowsBlockNodePool(t *testing.T) {
	f := newFleetFixture(t)
	dev := f.device()
	a := f.mustAllocate(dev, "10.200.0.2/32")
	inst := f.installation(dev, a.Address, "active")
	f.exec(`UPDATE vpn_node_status SET capabilities = '{peersync.v1}' WHERE node_id = $1`, f.nodeID)
	set := func() error {
		return pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
			_, _, err := ipam.Set(f.ctx, tx, f.nodeID, "default", netip.MustParsePrefix("10.65.0.0/16"), f.userID)
			return err
		})
	}
	if err := set(); !errors.Is(err, ipam.ErrFleetNodePool) || !strings.Contains(err.Error(), "holds fleet installations") {
		t.Fatalf("with a live installation: %v", err)
	}
	f.exec(`UPDATE vpn_peers SET status = 'revoked', revoke_requested_at = now(), revoke_reason = 'node_drained', revoked_at = now()
		WHERE id = $1`, inst)
	if err := set(); err != nil {
		t.Fatalf("after the removal: %v", err)
	}
}

// TestFleetReclaimMark: the reclaim mark (migration 00061) is set only on
// an idle live address, hides it from IdleFleetAddresses, is cleared by a
// handshake (CancelFleetReclaim), by AllocateFleet and by a release, and
// can never stay on a released address.
func TestFleetReclaimMark(t *testing.T) {
	f := newFleetFixture(t)
	idle, fresh := f.device(), f.device()
	f.mustAllocate(idle, "10.200.0.2/32")
	f.mustAllocate(fresh, "10.200.0.3/32")
	f.exec(`UPDATE device_addresses SET allocated_at = now() - interval '40 days' WHERE device_id = $1`, idle)
	mark := func(dev uuid.UUID) (ok bool) {
		f.t.Helper()
		if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) (err error) {
			ok, err = ipam.RequestFleetReclaim(f.ctx, tx, dev, ipam.FleetReclaimAfter)
			return err
		}); err != nil {
			f.t.Fatal(err)
		}
		return ok
	}
	if mark(fresh) || !mark(idle) || mark(idle) {
		t.Fatal("marks: want only the idle device, once")
	}
	if ids, err := ipam.IdleFleetAddresses(f.ctx, f.pool, ipam.FleetReclaimAfter, 10); err != nil || len(ids) != 0 {
		t.Fatalf("a marked address is listed as idle: %v %v", ids, err)
	}
	if ids, err := ipam.ReclaimingFleetAddresses(f.ctx, f.pool, 10); err != nil || len(ids) != 1 || ids[0] != idle {
		t.Fatalf("reclaiming: %v %v", ids, err)
	}
	// Allocation clears it and keeps the address.
	if a, err := f.allocate(idle, ipam.IPv4); err != nil || a.ReclaimRequestedAt != nil || a.Address.String() != "10.200.0.2/32" {
		t.Fatalf("allocate a marked address: %+v %v", a, err)
	}
	if !mark(idle) {
		t.Fatal("mark again")
	}
	// A handshake clears it.
	peer := f.installation(idle, netip.MustParsePrefix("10.200.0.2/32"), "active")
	f.exec(`INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
		VALUES ($1, $2, $3, $4, now(), now())`, peer, f.userID, idle, f.nodeID)
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		ok, err := ipam.CancelFleetReclaim(f.ctx, tx, idle, ipam.FleetReclaimAfter)
		if err == nil && !ok {
			err = errors.New("not cancelled")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A release clears it; a released address cannot carry one.
	f.exec(`UPDATE device_addresses SET reclaim_requested_at = now() WHERE device_id = $1`, fresh)
	f.revokeDevice(fresh)
	if n, err := f.release(fresh); err != nil || n != 1 {
		t.Fatalf("release: %d %v", n, err)
	}
	var marked bool
	f.row(`SELECT reclaim_requested_at IS NOT NULL FROM device_addresses WHERE device_id = $1`, &marked, fresh)
	if marked {
		t.Fatal("a released address kept its mark")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE device_addresses SET reclaim_requested_at = now() WHERE device_id = $1`, fresh); err == nil ||
		!strings.Contains(err.Error(), "device_addresses_reclaim_live") {
		t.Fatalf("mark on a released address: %v", err)
	}
}

// TestFleetSetupBlocksNodePool: a node the one-command setup installed as
// a fleet node (vpn_nodes.setup_kind fleet, migration 00066) gets no
// per-node pool, before its Agent has reported anything; a standard setup
// and a node without a kind can get one.
func TestFleetSetupBlocksNodePool(t *testing.T) {
	f := newFleetFixture(t)
	set := func(node uuid.UUID, cidr string) error {
		return pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
			_, _, err := ipam.Set(f.ctx, tx, node, "default", netip.MustParsePrefix(cidr), f.userID)
			return err
		})
	}
	nodes := map[string]uuid.UUID{}
	for i, kind := range []string{"fleet", "standard", ""} {
		var id uuid.UUID
		f.row(`INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps, setup_kind)
			VALUES ($1, 'DE', 'Frankfurt', 'eu', $1 || '.example.net', 443, 1000, 1000, NULLIF($2, '')) RETURNING id`, &id,
			fmt.Sprintf("kind-%d", i), kind)
		nodes[kind] = id
	}
	for _, cidr := range []string{"10.66.0.0/16", "fd00:66::/64"} {
		err := set(nodes["fleet"], cidr)
		if !errors.Is(err, ipam.ErrFleetNodePool) || !errors.Is(err, ipam.ErrInvalidPrefix) || !strings.Contains(err.Error(), "set up as a fleet node") {
			t.Fatalf("fleet setup, %s: %v", cidr, err)
		}
	}
	if err := set(nodes["standard"], "10.66.0.0/16"); err != nil {
		t.Fatalf("standard setup: %v", err)
	}
	if err := set(nodes[""], "10.67.0.0/16"); err != nil {
		t.Fatalf("node without a kind: %v", err)
	}
	var pools int
	f.row(`SELECT count(*) FROM ip_pools WHERE node_id = $1`, &pools, nodes["fleet"])
	if pools != 0 {
		t.Fatalf("the fleet node has %d pools", pools)
	}
}
