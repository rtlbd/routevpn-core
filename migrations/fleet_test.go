package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// fleetRows creates a user, two devices with active keys, two nodes, a
// per-node pool on the first and returns their ids and the IPv4 fleet
// pool's.
type fleetRows struct {
	user, dev1, dev2, key1, key2, node1, node2, pool1, fleet4 string
}

func newFleetRows(t *testing.T, ctx context.Context, db *pgxpool.Pool) fleetRows {
	t.Helper()
	var r fleetRows
	row := func(dst *string, q string, args ...any) {
		t.Helper()
		if err := db.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	row(&r.user, `INSERT INTO users (email, password_hash) VALUES ('fleet@example.com', '!') RETURNING id`)
	row(&r.dev1, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'a', 'android') RETURNING id`, r.user)
	row(&r.dev2, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'b', 'android') RETURNING id`, r.user)
	row(&r.key1, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(repeat('11', 32), 'hex')) RETURNING id`, r.dev1)
	row(&r.key2, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(repeat('22', 32), 'hex')) RETURNING id`, r.dev2)
	for i, dst := range []*string{&r.node1, &r.node2} {
		row(dst, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
			VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000) RETURNING id`, []string{"fl-1", "fl-2"}[i])
	}
	row(&r.pool1, `INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.64.0.0/16') RETURNING id`, r.node1)
	row(&r.fleet4, `SELECT id FROM vpn_fleet_pools WHERE family = 4`)
	return r
}

// TestFleetSchemaConstraints: migrations 00050-00056 refuse states the
// application must never write, each by the constraint named, and accept
// the shapes of session rows and fleet installations.
func TestFleetSchemaConstraints(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	r := newFleetRows(t, ctx, pool)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("valid statement rejected (%s): %v", q, err)
		}
	}
	refused := func(name string, constraints []string, q string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, q, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !strings.HasPrefix(pgErr.Code, "23") {
			t.Errorf("%s: want an integrity-constraint violation, got %v", name, err)
			return
		}
		for _, c := range constraints {
			if pgErr.ConstraintName == c {
				return
			}
		}
		t.Errorf("%s: violated %q, want one of %v", name, pgErr.ConstraintName, constraints)
	}
	one := func(c string) []string { return []string{c} }

	// The fleet pools.
	var pools int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_fleet_pools WHERE family = 4 AND cidr = '10.200.0.0/16'`).Scan(&pools); err != nil || pools != 1 {
		t.Fatalf("seeded IPv4 fleet pool: %d %v", pools, err)
	}
	refused("second IPv4 pool", one("vpn_fleet_pools_family_uq"), `INSERT INTO vpn_fleet_pools (family, cidr) VALUES (4, '10.200.0.0/16')`)
	refused("other IPv4 range", one("vpn_fleet_pools_ipv4_fixed"), `INSERT INTO vpn_fleet_pools (family, cidr) VALUES (4, '10.201.0.0/16')`)
	refused("global IPv6 range", one("vpn_fleet_pools_ipv6_ula"), `INSERT INTO vpn_fleet_pools (family, cidr) VALUES (6, '2001:db8::/64')`)
	refused("IPv6 /48", one("vpn_fleet_pools_ipv6_ula"), `INSERT INTO vpn_fleet_pools (family, cidr) VALUES (6, 'fd12:3456:789a::/48')`)
	refused("family mismatch", one("vpn_fleet_pools_family_matches"), `INSERT INTO vpn_fleet_pools (family, cidr) VALUES (6, '10.200.0.0/16')`)
	refused("family 5", []string{"vpn_fleet_pools_family_valid", "vpn_fleet_pools_family_matches"},
		`INSERT INTO vpn_fleet_pools (family, cidr) VALUES (5, 'fd12:3456:789a::/64')`)
	var fleet6 string
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_fleet_pools (family, cidr) VALUES (6, 'fd12:3456:789a::/64') RETURNING id`).Scan(&fleet6); err != nil {
		t.Fatalf("IPv6 fleet pool: %v", err)
	}

	// Device addresses.
	// da inserts a device address; cols and vals add columns (", a, b" and
	// ", x, y").
	da := func(dev, family, poolID, addr, cols, vals string) string {
		return `INSERT INTO device_addresses (device_id, family, pool_id, address` + cols + `) VALUES ('` + dev + `', ` +
			family + `, '` + poolID + `', '` + addr + `'` + vals + `)`
	}
	must(da(r.dev1, "4", r.fleet4, "10.200.0.2/32", "", ""))
	must(da(r.dev1, "6", fleet6, "fd12:3456:789a::2/128", "", ""))
	refused("second row of a family", one("device_addresses_pkey"), da(r.dev1, "4", r.fleet4, "10.200.0.3/32", "", ""))
	refused("live address twice", one("device_addresses_live_address_uq"), da(r.dev2, "4", r.fleet4, "10.200.0.2/32", "", ""))
	refused("network not host", one("device_addresses_address_host"), da(r.dev2, "4", r.fleet4, "10.200.0.0/24", "", ""))
	refused("family mismatch", one("device_addresses_address_host"), da(r.dev2, "6", fleet6, "10.200.0.3/32", "", ""))
	refused("released without quarantine", one("device_addresses_release_consistency"),
		da(r.dev2, "4", r.fleet4, "10.200.0.3/32", ", released_at", ", now()"))
	refused("quarantine before release", one("device_addresses_release_consistency"),
		da(r.dev2, "4", r.fleet4, "10.200.0.3/32", ", released_at, quarantine_until", ", now(), now() - interval '1 hour'"))
	refused("released before allocated", one("device_addresses_release_order"),
		da(r.dev2, "4", r.fleet4, "10.200.0.3/32", ", allocated_at, released_at, quarantine_until", ", now(), now() - interval '1 hour', now()"))
	refused("unknown pool", one("device_addresses_pool_id_fkey"), da(r.dev2, "4", r.dev2, "10.200.0.3/32", "", ""))
	// A released address in quarantine does not block another live holder
	// in the schema (the allocator skips it).
	must(da(r.dev2, "4", r.fleet4, "10.200.0.2/32", ", released_at, quarantine_until", ", now(), now() + interval '1 day'"))

	// vpn_peers: a session row needs its per-node pool, a fleet row the
	// fleet pool and nothing per-node.
	peer := func(scope, dev, key, node, poolID, fleetID, fleet6ID, addr6, status string) string {
		null := func(s string) string {
			if s == "" {
				return "NULL"
			}
			return "'" + s + "'"
		}
		notAfter := "NULL"
		if scope == "fleet" {
			notAfter = "now() + interval '30 days'"
		}
		return `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, pool_id, fleet_pool_id, fleet_pool_v6_id, address, address_v6,
			status, activated_at, not_after) VALUES ('` + r.user + `', '` + dev + `', '` + key + `', '` + node + `', '` + scope + `', ` + null(poolID) + `, ` +
			null(fleetID) + `, ` + null(fleet6ID) + `, '10.200.0.2/32', ` + null(addr6) + `, '` + status + `', now(), ` + notAfter + `)`
	}
	pools2 := []string{"vpn_peers_scope_pools_valid"}
	refused("session without pool", pools2, peer("session", r.dev1, r.key1, r.node1, "", "", "", "", "active"))
	refused("session with fleet pool", pools2, peer("session", r.dev1, r.key1, r.node1, r.pool1, r.fleet4, "", "", "active"))
	refused("fleet with node pool", pools2, peer("fleet", r.dev1, r.key1, r.node1, r.pool1, r.fleet4, "", "", "active"))
	refused("fleet without fleet pool", pools2, peer("fleet", r.dev1, r.key1, r.node1, "", "", "", "", "active"))
	refused("fleet v6 pool without address", pools2, peer("fleet", r.dev1, r.key1, r.node1, "", r.fleet4, fleet6, "", "active"))
	refused("unknown scope", []string{"vpn_peers_scope_pools_valid", "vpn_peers_scope_valid"},
		peer("cluster", r.dev1, r.key1, r.node1, r.pool1, "", "", "", "active"))
	refused("live fleet v6 address without pool", one("vpn_peers_live_v6_has_any_pool"),
		peer("fleet", r.dev1, r.key1, r.node1, "", r.fleet4, "", "fd12:3456:789a::2/128", "active"))
	// Every fleet row has a not_after (00063/00064, security review L3).
	refused("fleet without not_after", one("vpn_peers_fleet_not_after_set"),
		strings.Replace(peer("fleet", r.dev1, r.key1, r.node1, "", r.fleet4, "", "", "active"), "now() + interval '30 days'", "NULL", 1))
	refused("unknown fleet pool", one("vpn_peers_fleet_pool_id_fkey"), peer("fleet", r.dev1, r.key1, r.node1, "", r.dev1, "", "", "active"))
	refused("unknown fleet v6 pool", one("vpn_peers_fleet_pool_v6_id_fkey"),
		peer("fleet", r.dev1, r.key1, r.node1, "", r.fleet4, r.dev1, "fd12:3456:789a::2/128", "active"))

	// One live session row per device, one live fleet row per device, node
	// and engine; a device may have both kinds at once, and fleet rows on
	// several nodes.
	must(peer("session", r.dev1, r.key1, r.node1, r.pool1, "", "", "", "active"))
	refused("second live session row", one("vpn_peers_one_live_session_per_device_uq"),
		strings.Replace(peer("session", r.dev1, r.key1, r.node1, r.pool1, "", "", "", "provisioning"), "10.200.0.2/32", "10.64.0.9/32", 1))
	must(peer("fleet", r.dev1, r.key1, r.node1, "", r.fleet4, fleet6, "fd12:3456:789a::2/128", "active"))
	must(peer("fleet", r.dev1, r.key1, r.node2, "", r.fleet4, "", "", "provisioning"))
	refused("second live fleet row on a node", one("vpn_peers_one_live_per_device_node_engine_uq"),
		peer("fleet", r.dev1, r.key1, r.node2, "", r.fleet4, "", "", "active"))
	must(`UPDATE vpn_peers SET not_after = now() + interval '30 days' WHERE scope = 'fleet'`)
	var defaulted string
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address)
		VALUES ($1, $2, $3, $4, $5, '10.64.0.2/32') RETURNING scope`, r.user, r.dev2, r.key2, r.node1, r.pool1).Scan(&defaulted); err != nil ||
		defaulted != "session" {
		t.Fatalf("an insert without scope (the previous release): %q %v", defaulted, err)
	}

	// The new reasons and event.
	for _, reason := range []string{"node_drained", "fleet_disabled"} {
		must(`UPDATE vpn_peers SET status = 'revoking', revoke_requested_at = now(), revoke_reason = $1
			WHERE scope = 'fleet' AND node_id = $2`, reason, r.node2)
	}
	refused("unknown reason", one("vpn_peers_revoke_reason_valid"),
		`UPDATE vpn_peers SET revoke_reason = 'whim' WHERE scope = 'fleet' AND node_id = $1`, r.node2)
	must(`INSERT INTO vpn_peer_events (peer_id, event, to_status, generation) SELECT id, 'renewed', status, generation FROM vpn_peers WHERE scope = 'fleet'`)
	refused("unknown event", one("vpn_peer_events_event_valid"),
		`INSERT INTO vpn_peer_events (peer_id, event, to_status, generation) SELECT id, 'extended', status, generation FROM vpn_peers LIMIT 1`)

	// The old index is gone, its replacements are valid, and 00056
	// validated every constraint of 00051.
	var oldIdx bool
	var validIdx, validated int
	if err := pool.QueryRow(ctx, `SELECT to_regclass('vpn_peers_one_live_per_device_uq') IS NOT NULL,
		(SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE i.indisvalid AND i.indisready AND c.relname IN
			('vpn_peers_one_live_session_per_device_uq', 'vpn_peers_one_live_per_device_node_engine_uq', 'vpn_peers_session_live_idx')),
		(SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN ('vpn_peers_fleet_pool_id_fkey', 'vpn_peers_fleet_pool_v6_id_fkey',
			'vpn_peers_scope_valid', 'vpn_peers_scope_pools_valid', 'vpn_peers_live_v6_has_any_pool', 'vpn_peers_revoke_reason_valid',
			'vpn_peer_events_event_valid'))`).Scan(&oldIdx, &validIdx, &validated); err != nil || oldIdx || validIdx != 3 || validated != 7 {
		t.Fatalf("old index present %t, %d valid new indexes, %d validated constraints, %v", oldIdx, validIdx, validated, err)
	}
	var oldCheck bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'vpn_peers_live_v6_has_pool')`).Scan(&oldCheck); err != nil || oldCheck {
		t.Fatalf("vpn_peers_live_v6_has_pool still exists: %v", err)
	}
}

// TestFleetMigrationDown: rolling 00050-00056 back refuses while fleet
// installations, the new reasons or renewed events exist, and otherwise
// restores the previous schema (pool_id NOT NULL, the one-live-per-device
// index, the old v6 CHECK) and can be applied again.
func TestFleetMigrationDown(t *testing.T) {
	ctx := context.Background()
	dsn := dbtest.NewDatabase(t)
	m, err := database.NewMigratorFromURL(dsn, migrations.FS, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	r := newFleetRows(t, ctx, pool)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO device_addresses (device_id, family, pool_id, address) VALUES ($1, 4, $2, '10.200.0.2/32')`, r.dev1, r.fleet4)
	exec(`INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address, not_after)
		VALUES ($1, $2, $3, $4, 'fleet', $5, '10.200.0.2/32', now() + interval '30 days')`, r.user, r.dev1, r.key1, r.node1, r.fleet4)
	exec(`INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, revoke_requested_at, revoke_reason, revoked_at)
		VALUES ($1, $2, $3, $4, $5, '10.64.0.2/32', 'revoked', now(), 'fleet_disabled', now())`, r.user, r.dev2, r.key2, r.node1, r.pool1)

	// 00065 to 00063 roll back; 00062 refuses while a node is opted in to
	// the fleet, 00061 while an address is marked for reclaim.
	exec(`UPDATE vpn_nodes SET fleet_enabled = true WHERE id = $1`, r.node1)
	if _, err := m.DownTo(ctx, 49); err == nil || !strings.Contains(err.Error(), "migration 00062 down") {
		t.Fatalf("down with an opted-in node: %v", err)
	}
	exec(`UPDATE vpn_nodes SET fleet_enabled = false`)
	exec(`UPDATE device_addresses SET reclaim_requested_at = now()`)
	if _, err := m.DownTo(ctx, 49); err == nil || !strings.Contains(err.Error(), "migration 00061 down") {
		t.Fatalf("down with a reclaim mark: %v", err)
	}
	exec(`UPDATE device_addresses SET reclaim_requested_at = NULL`)
	// 00061 to 00056 roll back; 00055 refuses while a fleet row exists.
	if _, err := m.DownTo(ctx, 49); err == nil || !strings.Contains(err.Error(), "migration 00055 down") {
		t.Fatalf("down with a fleet row: %v", err)
	}
	exec(`DELETE FROM vpn_peer_events`)
	exec(`DELETE FROM vpn_node_changes`)
	exec(`DELETE FROM vpn_peers WHERE scope = 'fleet'`)
	// 00055 to 00052 roll back; 00051 refuses the session row revoked as
	// fleet_disabled.
	if _, err := m.DownTo(ctx, 49); err == nil || !strings.Contains(err.Error(), "migration 00051 down") {
		t.Fatalf("down with a fleet_disabled reason: %v", err)
	}
	exec(`UPDATE vpn_peers SET revoke_reason = 'admin' WHERE revoke_reason = 'fleet_disabled'`)
	// 00050 refuses while a device holds a fleet address.
	if _, err := m.DownTo(ctx, 49); err == nil || !strings.Contains(err.Error(), "migration 00050 down") {
		t.Fatalf("down with a fleet address: %v", err)
	}
	exec(`DELETE FROM device_addresses`)
	if _, err := m.DownTo(ctx, 49); err != nil {
		t.Fatalf("down: %v", err)
	}
	var tables, cols, oldIdx, newIdx, oldCheck int
	var poolNullable string
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pg_class WHERE relname IN ('vpn_fleet_pools', 'device_addresses')),
		(SELECT count(*) FROM information_schema.columns WHERE table_name = 'vpn_peers'
			AND column_name IN ('scope', 'fleet_pool_id', 'fleet_pool_v6_id', 'not_after')),
		(SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE i.indisvalid AND c.relname = 'vpn_peers_one_live_per_device_uq'),
		(SELECT count(*) FROM pg_class WHERE relname IN ('vpn_peers_one_live_session_per_device_uq',
			'vpn_peers_one_live_per_device_node_engine_uq', 'vpn_peers_session_live_idx')),
		(SELECT count(*) FROM pg_constraint WHERE conname = 'vpn_peers_live_v6_has_pool'),
		(SELECT is_nullable FROM information_schema.columns WHERE table_name = 'vpn_peers' AND column_name = 'pool_id')`).
		Scan(&tables, &cols, &oldIdx, &newIdx, &oldCheck, &poolNullable); err != nil {
		t.Fatal(err)
	}
	if tables != 0 || cols != 0 || oldIdx != 1 || newIdx != 0 || oldCheck != 1 || poolNullable != "NO" {
		t.Fatalf("after rollback: tables %d, columns %d, old index %d, new indexes %d, old check %d, pool_id nullable %s",
			tables, cols, oldIdx, newIdx, oldCheck, poolNullable)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	var scope string
	if err := pool.QueryRow(ctx, `SELECT scope FROM vpn_peers WHERE device_id = $1`, r.dev2).Scan(&scope); err != nil || scope != "session" {
		t.Fatalf("after up again: %q %v", scope, err)
	}
}
