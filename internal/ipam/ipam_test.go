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
	if p.ServerAddress().String() != "10.8.0.1" || p.Size() != 5 {
		t.Fatalf("server %s size %d", p.ServerAddress(), p.Size())
	}
	// IPv6: no broadcast address, so two reserved (network, server); a /64
	// reports the allocation bound.
	p6 := &ipam.Pool{Prefix: netip.MustParsePrefix("fd00::/120")}
	if p6.ServerAddress().String() != "fd00::1" || p6.Size() != 254 {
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
	f, p := newFixture(t, "10.9.0.0/29") // peers get .2 to .6
	var peers []uuid.UUID
	for i, want := range []string{"10.9.0.2/32", "10.9.0.3/32", "10.9.0.4/32", "10.9.0.5/32", "10.9.0.6/32"} {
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
	if err != nil || live != 4+1-1 || quarantined != 1 {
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
