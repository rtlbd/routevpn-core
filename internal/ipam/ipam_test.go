package ipam_test

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

func TestParsePrefix(t *testing.T) {
	for _, ok := range []string{"10.8.0.0/24", "172.16.0.0/16", "192.168.10.0/29", "100.64.0.0/16",
		"fd86:ea04:1115::/64", "fd00::/120", "fd12:3456:789a:1::/64"} {
		if _, err := ipam.ParsePrefix(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "10.8.0.1/24", "10.0.0.0/8", "10.8.0.0/30", "8.8.8.0/24", "172.32.0.0/16", "100.128.0.0/16", "nope",
		// IPv6: host bits, too large or too small (gate 8: /128 leaves no
		// room), not a unique local address, IPv4-mapped, a zone.
		"fd86:ea04:1115::5/64", "fd00::/56", "fd00::/121", "fd00::/128", "2001:db8::/64", "fc00::/64",
		"::ffff:10.8.0.0/120", "fe80::/64"} {
		if _, err := ipam.ParsePrefix(bad); !errors.Is(err, ipam.ErrInvalidPrefix) {
			t.Errorf("%s accepted: %v", bad, err)
		}
	}
	p := &ipam.Pool{Prefix: netip.MustParsePrefix("10.8.0.0/29")}
	if p.ServerAddress().String() != "10.8.0.1" || p.Size() != 4 || p.ProbeAddress().String() != "10.8.0.6" {
		t.Fatalf("server %s size %d", p.ServerAddress(), p.Size())
	}
	// IPv6: no broadcast address, so three reserved (network, server,
	// probe); a /64 reports the allocation bound.
	p6 := &ipam.Pool{Prefix: netip.MustParsePrefix("fd00::/120")}
	if p6.ServerAddress().String() != "fd00::1" || p6.Size() != 253 || p6.ProbeAddress().String() != "fd00::ff" {
		t.Fatalf("v6 server %s size %d", p6.ServerAddress(), p6.Size())
	}
	if big := ipam.PoolSize(netip.MustParsePrefix("fd00::/64")); big < 1<<30 {
		t.Fatalf("/64 size %d", big)
	}
}

// fixture creates a user, a node with a pool, and a helper to insert peers.
type fixture struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	nodeID uuid.UUID
	userID uuid.UUID
}

func newFixture(t *testing.T, cidr string) (*fixture, *ipam.Pool) {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, ctx: context.Background(), pool: pool}
	must := func(q string, dst any, args ...any) {
		t.Helper()
		if err := pool.QueryRow(f.ctx, q, args...).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	must(`INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`, &f.userID, uuid.NewString()+"@example.com")
	must(`INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg.example.net', 51820, 100, 100) RETURNING id`, &f.nodeID)
	var p *ipam.Pool
	err := pgx.BeginFunc(f.ctx, pool, func(tx pgx.Tx) error {
		var err error
		p, _, err = ipam.Set(f.ctx, tx, f.nodeID, "default", netip.MustParsePrefix(cidr), f.userID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}

// allocate allocates an address and records a live peer for it.
func (f *fixture) allocate(poolID uuid.UUID) (netip.Prefix, uuid.UUID, error) {
	var addr netip.Prefix
	var peerID uuid.UUID
	err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		var err error
		if addr, err = ipam.Allocate(f.ctx, tx, poolID); err != nil {
			return err
		}
		var deviceID, keyID uuid.UUID
		if err := tx.QueryRow(f.ctx, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'd', 'linux') RETURNING id`, f.userID).Scan(&deviceID); err != nil {
			return err
		}
		if err := tx.QueryRow(f.ctx, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`, deviceID).Scan(&keyID); err != nil {
			return err
		}
		return tx.QueryRow(f.ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, f.userID, deviceID, keyID, f.nodeID, poolID, addr).Scan(&peerID)
	})
	return addr, peerID, err
}

func (f *fixture) revoke(peerID uuid.UUID, ago string) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET status = 'revoked', revoke_reason = 'disconnected',
		revoke_requested_at = now() - $2::interval, revoked_at = now() - $2::interval WHERE id = $1`, peerID, ago); err != nil {
		f.t.Fatal(err)
	}
}

func TestAllocateLowestFreeQuarantineAndExhaustion(t *testing.T) {
	f, p := newFixture(t, "10.9.0.0/29") // peers get .2 to .5 (.6 is the probe's)
	var peers []uuid.UUID
	for i, want := range []string{"10.9.0.2/32", "10.9.0.3/32", "10.9.0.4/32", "10.9.0.5/32"} {
		addr, id, err := f.allocate(p.ID)
		if err != nil || addr.String() != want {
			t.Fatalf("allocation %d: %s %v", i, addr, err)
		}
		peers = append(peers, id)
	}
	if _, _, err := f.allocate(p.ID); !errors.Is(err, ipam.ErrPoolExhausted) {
		t.Fatalf("exhaustion: %v", err)
	}
	// A just-released address is quarantined; one released long ago is reused.
	f.revoke(peers[0], "1 minute")
	if _, _, err := f.allocate(p.ID); !errors.Is(err, ipam.ErrPoolExhausted) {
		t.Fatalf("quarantined address reused: %v", err)
	}
	f.revoke(peers[1], "25 hours")
	if addr, _, err := f.allocate(p.ID); err != nil || addr.String() != "10.9.0.3/32" {
		t.Fatalf("after quarantine: %s %v", addr, err)
	}
	live, quarantined, err := ipam.Usage(f.ctx, f.pool, p)
	if err != nil || live != 3 || quarantined != 1 {
		t.Fatalf("usage: live %d quarantined %d %v", live, quarantined, err)
	}

	// The prefix cannot change while live peers use the pool.
	err = pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		_, _, err := ipam.Set(f.ctx, tx, f.nodeID, "default", netip.MustParsePrefix("10.10.0.0/24"), f.userID)
		return err
	})
	if !errors.Is(err, ipam.ErrPoolInUse) {
		t.Fatalf("change in use: %v", err)
	}
}

func TestConcurrentAllocationIsUnique(t *testing.T) {
	f, p := newFixture(t, "10.11.0.0/24")
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]bool{}
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			addr, _, err := f.allocate(p.ID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("allocate: %v", err)
				return
			}
			if seen[addr.String()] {
				t.Errorf("duplicate %s", addr)
			}
			seen[addr.String()] = true
		}()
	}
	wg.Wait()
	if len(seen) != 20 || !seen["10.11.0.2/32"] || !seen["10.11.0.21/32"] {
		t.Fatalf("allocated %d addresses: %v", len(seen), seen)
	}
}

func TestSetPool(t *testing.T) {
	f, p := newFixture(t, "10.12.0.0/24")
	got, err := ipam.ForNode(f.ctx, f.pool, f.nodeID, false)
	if err != nil || got.ID != p.ID || got.Prefix.String() != "10.12.0.0/24" || got.Family != 4 {
		t.Fatalf("ForNode: %+v %v", got, err)
	}
	if _, err := ipam.ForNode(f.ctx, f.pool, uuid.New(), false); !errors.Is(err, ipam.ErrNoPool) {
		t.Fatalf("missing pool: %v", err)
	}
	set := func(cidr string) (*ipam.Pool, bool, error) {
		var out *ipam.Pool
		var changed bool
		err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
			var err error
			out, changed, err = ipam.Set(f.ctx, tx, f.nodeID, "default", netip.MustParsePrefix(cidr), f.userID)
			return err
		})
		return out, changed, err
	}
	if same, changed, err := set("10.12.0.0/24"); err != nil || changed || same.ID != p.ID {
		t.Fatalf("same prefix: %v %v", changed, err)
	}
	if moved, changed, err := set("10.13.0.0/23"); err != nil || !changed || moved.ID != p.ID || moved.Prefix.String() != "10.13.0.0/23" {
		t.Fatalf("change: %+v %v %v", moved, changed, err)
	}
	if _, _, err := set("8.8.8.0/24"); !errors.Is(err, ipam.ErrInvalidPrefix) {
		t.Fatalf("public prefix: %v", err)
	}
}

// allocateV6 allocates an IPv4 and an IPv6 address and records a live
// dual-stack peer for them.
func (f *fixture) allocateV6(pool4, pool6 uuid.UUID) (netip.Prefix, uuid.UUID, error) {
	var addr6 netip.Prefix
	var peerID uuid.UUID
	err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		addr4, err := ipam.Allocate(f.ctx, tx, pool4)
		if err != nil {
			return err
		}
		if addr6, err = ipam.Allocate(f.ctx, tx, pool6); err != nil {
			return err
		}
		var deviceID, keyID uuid.UUID
		if err := tx.QueryRow(f.ctx, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'd', 'linux') RETURNING id`, f.userID).Scan(&deviceID); err != nil {
			return err
		}
		if err := tx.QueryRow(f.ctx, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`, deviceID).Scan(&keyID); err != nil {
			return err
		}
		return tx.QueryRow(f.ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, pool_v6_id, address_v6)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`, f.userID, deviceID, keyID, f.nodeID, pool4, addr4, pool6, addr6).Scan(&peerID)
	})
	return addr6, peerID, err
}

func (f *fixture) set(engineID, cidr string) (*ipam.Pool, error) {
	var p *ipam.Pool
	err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		var err error
		p, _, err = ipam.Set(f.ctx, tx, f.nodeID, engineID, netip.MustParsePrefix(cidr), f.userID)
		return err
	})
	return p, err
}

func (f *fixture) del(engineID string, family int) error {
	return pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		_, err := ipam.Delete(f.ctx, tx, f.nodeID, engineID, family)
		return err
	})
}

func TestIPv6PoolsEnginesOverlapAndDeletion(t *testing.T) {
	f, p4 := newFixture(t, "10.20.0.0/24")
	p6, err := f.set("default", "fd20::/120")
	if err != nil || p6.Family != ipam.IPv6 || p6.EngineID != "default" {
		t.Fatalf("v6 pool: %+v %v", p6, err)
	}
	// Lowest free, skipping ::0 (network) and ::1 (server); a gap is reused.
	var ids []uuid.UUID
	for i, want := range []string{"fd20::2/128", "fd20::3/128", "fd20::4/128"} {
		addr, id, err := f.allocateV6(p4.ID, p6.ID)
		if err != nil || addr.String() != want {
			t.Fatalf("v6 allocation %d: %s %v", i, addr, err)
		}
		ids = append(ids, id)
	}
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM vpn_peers WHERE id = $1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if addr, _, err := f.allocateV6(p4.ID, p6.ID); err != nil || addr.String() != "fd20::3/128" {
		t.Fatalf("gap reuse: %s %v", addr, err)
	}
	// Quarantine: a revoked address stays unavailable for a day.
	f.revoke(ids[0], "1 hour")
	if addr, _, err := f.allocateV6(p4.ID, p6.ID); err != nil || addr.String() != "fd20::5/128" {
		t.Fatalf("quarantined address reused: %s %v", addr, err)
	}
	if live, q, err := ipam.Usage(f.ctx, f.pool, p6); err != nil || live != 3 || q != 1 { // ::3 (reused), ::4, ::5 live; ::2 quarantined
		t.Fatalf("v6 usage live %d quarantined %d %v", live, q, err)
	}
	// Exhaustion of a /120 (254 peer addresses): fill the rest directly.
	if _, err := f.pool.Exec(f.ctx, `
		INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, pool_v6_id, address_v6, status)
		SELECT p.user_id, p.device_id, p.device_key_id, p.node_id, p.pool_id, p.address, p.pool_v6_id,
		       set_masklen('fd20::'::inet + g, 128), 'failed'
		FROM vpn_peers p, generate_series(6, 255) g WHERE p.id = $1`, ids[2]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.allocateV6(p4.ID, p6.ID); !errors.Is(err, ipam.ErrPoolExhausted) {
		t.Fatalf("v6 exhaustion: %v", err)
	}

	// Pools of one node never overlap, across engines and families.
	if _, err := f.set("alt", "10.20.0.0/25"); !errors.Is(err, ipam.ErrPoolOverlap) {
		t.Fatalf("v4 overlap across engines: %v", err)
	}
	if _, err := f.set("alt", "fd20::/120"); !errors.Is(err, ipam.ErrPoolOverlap) {
		t.Fatalf("v6 overlap across engines: %v", err)
	}
	alt, err := f.set("alt", "10.21.0.0/24")
	if err != nil || alt.EngineID != "alt" {
		t.Fatalf("second engine pool: %+v %v", alt, err)
	}
	if list, err := ipam.List(f.ctx, f.pool, f.nodeID); err != nil || len(list) != 3 {
		t.Fatalf("list: %v %v", list, err)
	}

	// Deletion: refused while live peers use the pool; an IPv4 pool that
	// earlier peers used is kept; an unused one goes.
	if err := f.del("default", ipam.IPv6); !errors.Is(err, ipam.ErrPoolInUse) {
		t.Fatalf("delete a live v6 pool: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET status = 'revoked', revoke_reason = 'disconnected', revoke_requested_at = now(), revoked_at = now()
		WHERE pool_id = $1 AND status IN ('provisioning', 'active')`, p4.ID); err != nil {
		t.Fatal(err)
	}
	// The finished peers keep their IPv6 addresses as history; the pool
	// reference is cleared.
	if err := f.del("default", ipam.IPv6); err != nil {
		t.Fatalf("delete an unused v6 pool: %v", err)
	}
	var kept, refs int
	_ = f.pool.QueryRow(f.ctx, `SELECT count(address_v6), count(pool_v6_id) FROM vpn_peers WHERE pool_id = $1`, p4.ID).Scan(&kept, &refs)
	if kept == 0 || refs != 0 {
		t.Fatalf("history after deleting the v6 pool: %d addresses, %d references", kept, refs)
	}
	if err := f.del("default", ipam.IPv4); !errors.Is(err, ipam.ErrPoolHistory) {
		t.Fatalf("delete a v4 pool with history: %v", err)
	}
	if err := f.del("alt", ipam.IPv4); err != nil {
		t.Fatalf("delete an unused v4 pool: %v", err)
	}
	if err := f.del("alt", ipam.IPv4); !errors.Is(err, ipam.ErrNoPool) {
		t.Fatalf("delete twice: %v", err)
	}
}

// TestLiveIPv6AddressNeedsItsPool: the database refuses to clear the IPv6
// pool of a live peer, whatever the application does.
func TestLiveIPv6AddressNeedsItsPool(t *testing.T) {
	f, p4 := newFixture(t, "10.22.0.0/24")
	p6, err := f.set("default", "fd22::/120")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.allocateV6(p4.ID, p6.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM ip_pools WHERE id = $1`, p6.ID); err == nil {
		t.Fatal("deleted the IPv6 pool of a live peer")
	}
}

// TestQuarantineSpansThePoolsOfANode: a released address stays quarantined
// on its node even when its prefix moves to another engine or its pool is
// deleted and created again (the old peer may still be on the engine), and
// renumbering a pool far away does not break allocation (offsets of
// addresses outside the prefix used to overflow).
func TestQuarantineSpansThePoolsOfANode(t *testing.T) {
	f, p4 := newFixture(t, "10.60.0.0/24")
	addr, id, err := f.allocate(p4.ID)
	if err != nil || addr.String() != "10.60.0.2/32" {
		t.Fatalf("first: %v %v", addr, err)
	}
	f.revoke(id, "1 minute")

	// The prefix moves from the default engine to "alt".
	if _, err := f.set("default", "10.61.0.0/24"); err != nil {
		t.Fatalf("renumber: %v", err)
	}
	alt, err := f.set("alt", "10.60.0.0/24")
	if err != nil {
		t.Fatalf("alt pool: %v", err)
	}
	if addr, _, err := f.allocate(alt.ID); err != nil || addr.String() != "10.60.0.3/32" {
		t.Fatalf("quarantined address handed to another engine's pool: %v %v", addr, err)
	}

	// An IPv6 pool deleted and created again (a new pool id).
	p6, err := f.set("default", "fd60::/120")
	if err != nil {
		t.Fatal(err)
	}
	addr6, id6, err := f.allocateV6(p4.ID, p6.ID)
	if err != nil || addr6.String() != "fd60::2/128" {
		t.Fatalf("v6 first: %v %v", addr6, err)
	}
	f.revoke(id6, "1 minute")
	if err := f.del("default", ipam.IPv6); err != nil {
		t.Fatalf("delete v6: %v", err)
	}
	p6b, err := f.set("default", "fd60::/120")
	if err != nil || p6b.ID == p6.ID {
		t.Fatalf("recreate v6: %+v %v", p6b, err)
	}
	addr6, id6, err = f.allocateV6(p4.ID, p6b.ID)
	if err != nil || addr6.String() != "fd60::3/128" {
		t.Fatalf("quarantined IPv6 address handed out by a recreated pool: %v %v", addr6, err)
	}
	if live, q, err := ipam.Usage(f.ctx, f.pool, p6b); err != nil || live != 1 || q != 1 {
		t.Fatalf("usage of the recreated pool: live %d quarantined %d %v", live, q, err)
	}

	// Renumbered far away (2^64 and more from the old addresses): the old,
	// quarantined addresses are outside the new prefix and do not count.
	f.revoke(id6, "1 minute")
	far, err := f.set("default", "fd70::/64")
	if err != nil || far.ID != p6b.ID {
		t.Fatalf("renumber v6: %+v %v", far, err)
	}
	if addr6, _, err := f.allocateV6(p4.ID, far.ID); err != nil || addr6.String() != "fd70::2/128" {
		t.Fatalf("allocation after renumbering: %v %v", addr6, err)
	}
}
