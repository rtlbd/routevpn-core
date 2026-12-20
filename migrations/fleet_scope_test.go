package migrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// violates reports the constraint an integrity violation named ("" if err
// is not one).
func violates(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && len(pgErr.Code) == 5 && pgErr.Code[:2] == "23" {
		return pgErr.ConstraintName
	}
	return ""
}

// TestFleetScopeSchema: 00057's capability period refuses a loss without
// a start; 00058's index is valid and unique and refuses a second
// provisioning or active fleet row with one address on one engine of one
// node, while a revoking row leaves the address to a new installation
// (a key rotation), another node or engine may hold the same address, and
// session rows are not covered.
func TestFleetScopeSchema(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	r := newFleetRows(t, ctx, pool)
	exec := func(q string, args ...any) error {
		_, err := pool.Exec(ctx, q, args...)
		return err
	}
	must := func(q string, args ...any) {
		t.Helper()
		if err := exec(q, args...); err != nil {
			t.Fatalf("valid statement rejected (%s): %v", q, err)
		}
	}

	// 00057.
	must(`INSERT INTO vpn_node_status (node_id) VALUES ($1)`, r.node1)
	if c := violates(exec(`UPDATE vpn_node_status SET fleet_capable_lost_at = now() WHERE node_id = $1`, r.node1)); c != "vpn_node_status_fleet_capability_valid" {
		t.Fatalf("a loss without a start: violated %q", c)
	}
	must(`UPDATE vpn_node_status SET fleet_capable_since = now(), fleet_capable_lost_at = now() WHERE node_id = $1`, r.node1)
	must(`UPDATE vpn_node_status SET fleet_capable_lost_at = NULL WHERE node_id = $1`, r.node1)

	// 00058.
	var valid, unique bool
	var def string
	if err := pool.QueryRow(ctx, `SELECT i.indisvalid, i.indisunique, pg_get_indexdef(i.indexrelid) FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'vpn_peers_fleet_live_address_uq'`).Scan(&valid, &unique, &def); err != nil {
		t.Fatal(err)
	}
	if !valid || !unique {
		t.Fatalf("index valid %v unique %v: %s", valid, unique, def)
	}
	must(`INSERT INTO device_addresses (device_id, family, pool_id, address) VALUES ($1, 4, $2, '10.200.0.2/32')`, r.dev1, r.fleet4)
	fleet := `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, engine_id, scope, fleet_pool_id, address, status,
		generation, applied_generation, revoke_reason, revoke_requested_at, not_after)
		VALUES ($1, $2, $3, $4, $5, 'fleet', $6, $7, $8, $9, $10, $11, $12, now() + interval '30 days')`
	// The first installation on node1.
	must(fleet, r.user, r.dev1, r.key1, r.node1, "default", r.fleet4, "10.200.0.2/32", "provisioning", 1, 0, nil, nil)
	// A second device's row with the same address on the same engine:
	// refused (the device-address guard of 00050 does not see it, as
	// IPAM is bypassed here).
	if c := violates(exec(fleet, r.user, r.dev2, r.key2, r.node1, "default", r.fleet4, "10.200.0.2/32", "provisioning", 1, 0, nil, nil)); c != "vpn_peers_fleet_live_address_uq" {
		t.Fatalf("a duplicate address: violated %q", c)
	}
	// The same address on another node: allowed.
	must(fleet, r.user, r.dev1, r.key1, r.node2, "default", r.fleet4, "10.200.0.2/32", "provisioning", 1, 0, nil, nil)
	// A key rotation: the old row revoking, the new one with the same
	// address.
	must(`UPDATE vpn_peers SET status = 'revoking', generation = 2, revoke_reason = 'device_revoked', revoke_requested_at = now()
		WHERE node_id = $1 AND scope = 'fleet'`, r.node1)
	if err := exec(`UPDATE device_keys SET revoked_at = now(), revoked_reason = 'rotated' WHERE id = $1`, r.key1); err != nil {
		t.Fatal(err)
	}
	var key3 string
	if err := pool.QueryRow(ctx, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(repeat('33', 32), 'hex')) RETURNING id`,
		r.dev1).Scan(&key3); err != nil {
		t.Fatal(err)
	}
	must(fleet, r.user, r.dev1, key3, r.node1, "default", r.fleet4, "10.200.0.2/32", "provisioning", 1, 0, nil, nil)
	// Session rows are not covered (their pool guard is 00013's).
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peers WHERE node_id = $1 AND address = '10.200.0.2/32'`, r.node1).Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows at the address on node1: %d %v", n, err)
	}
}

// TestFleetScopeMigrationDown: 00058 and 00057 roll back (the index and
// the columns go) and apply again.
func TestFleetScopeMigrationDown(t *testing.T) {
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
	count := func() (idx, cols, checks int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM pg_class WHERE relname = 'vpn_peers_fleet_live_address_uq'),
			(SELECT count(*) FROM information_schema.columns WHERE table_name = 'vpn_node_status'
				AND column_name IN ('fleet_capable_since', 'fleet_capable_lost_at')),
			(SELECT count(*) FROM pg_constraint WHERE conname = 'vpn_node_status_fleet_capability_valid')`).Scan(&idx, &cols, &checks); err != nil {
			t.Fatal(err)
		}
		return idx, cols, checks
	}
	if i, c, k := count(); i != 1 || c != 2 || k != 1 {
		t.Fatalf("after up: index %d columns %d checks %d", i, c, k)
	}
	if _, err := m.DownTo(ctx, 56); err != nil {
		t.Fatalf("down: %v", err)
	}
	if i, c, k := count(); i != 0 || c != 0 || k != 0 {
		t.Fatalf("after down: index %d columns %d checks %d", i, c, k)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if i, c, k := count(); i != 1 || c != 2 || k != 1 {
		t.Fatalf("after up again: index %d columns %d checks %d", i, c, k)
	}
}
