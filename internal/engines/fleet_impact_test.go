package engines

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
)

// TestImpactCountsFleetDevicesOnce: a device with fleet installations on
// several managed engines counts as one affected connection (its profile
// changes once, ADR-0048 decision 35); every engine counts; its owner is
// one affected user, and is notified.
func TestImpactCountsFleetDevicesOnce(t *testing.T) {
	f := newFixture(t, true)
	f.engine("default", "10.70.0.0/24")
	f.peerOn("default") // one session peer
	var user, dev, key uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($1) || md5($1), 'hex') FROM d RETURNING id, device_id)
		SELECT d.user_id, d.id, k.id FROM d JOIN k ON k.device_id = d.id`, uuid.NewString()+"@example.com").Scan(&user, &dev, &key); err != nil {
		t.Fatal(err)
	}
	var addr *ipam.DeviceAddress
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) (err error) {
		addr, err = ipam.AllocateFleet(f.ctx, tx, dev, ipam.IPv4)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fleet-1", "fleet-2", "fleet-3"} {
		var node uuid.UUID
		if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
			bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
			VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled') RETURNING id`, name).
			Scan(&node); err != nil {
			t.Fatal(err)
		}
		f.exec(`INSERT INTO vpn_node_status (node_id, health, capabilities) VALUES ($1, 'healthy', '{peers.v1,engine_settings.v1}')`, node)
		f.exec(`INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
			VALUES ($1, 'amneziawg', decode(repeat('ab', 32), 'hex'), 51820, '10.200.0.0/16', '{"Jc":"3"}')`, node)
		f.exec(`INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address, status, activated_at, not_after)
			VALUES ($1, $2, $3, $4, 'fleet', $5, $6, 'active', now(), now() + interval '30 days')`, user, dev, key, node, addr.PoolID, addr.Address)
	}
	var imp *Impact
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) (err error) {
		imp, err = impact(f.ctx, tx, nil, []nodes.EngineParam{{Key: "Jc", Value: "5"}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if imp.Engines != 4 || imp.Peers != 2 || imp.Users != 2 {
		t.Fatalf("impact: %+v", imp)
	}
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		return notifyAffected(f.ctx, tx, []nodes.EngineParam{{Key: "Jc", Value: "5"}}, 7)
	}); err != nil {
		t.Fatal(err)
	}
	var notified int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM notifications WHERE user_id = $1`, user).Scan(&notified); err != nil || notified != 1 {
		t.Fatalf("fleet owner notified %d times: %v", notified, err)
	}
}
