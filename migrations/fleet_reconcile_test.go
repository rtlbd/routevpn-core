package migrations_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestFleetReconcileSchema: 00059 and 00060 build valid partial indexes
// with the predicates the idle sweep and the renewal gauges use; 00061's
// reclaim mark stays off released addresses and its suspects table
// refuses impossible rows and goes with its device.
func TestFleetReconcileSchema(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	r := newFleetRows(t, ctx, pool)
	for name, want := range map[string]string{
		"vpn_peers_session_active_last_used_idx": "WHERE ((status = 'active'::text) AND (scope = 'session'::text))",
		"vpn_peers_fleet_not_after_idx":          "WHERE ((scope = 'fleet'::text) AND (status = ANY (ARRAY['provisioning'::text, 'active'::text])))",
	} {
		var valid bool
		var def string
		if err := pool.QueryRow(ctx, `SELECT i.indisvalid, pg_get_indexdef(i.indexrelid) FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = $1`, name).Scan(&valid, &def); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !valid || len(def) < len(want) || def[len(def)-len(want):] != want {
			t.Errorf("%s: valid %v, %s", name, valid, def)
		}
	}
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
	must(`INSERT INTO device_addresses (device_id, family, pool_id, address, reclaim_requested_at) VALUES ($1, 4, $2, '10.200.0.2/32', now())`,
		r.dev1, r.fleet4)
	if c := violates(exec(`UPDATE device_addresses SET released_at = now(), quarantine_until = now() + interval '1 day' WHERE device_id = $1`,
		r.dev1)); c != "device_addresses_reclaim_live" {
		t.Fatalf("released with a mark: violated %q", c)
	}
	must(`UPDATE device_addresses SET released_at = now(), quarantine_until = now() + interval '1 day', reclaim_requested_at = NULL
		WHERE device_id = $1`, r.dev1)

	ins := `INSERT INTO vpn_key_share_suspects (device_id, user_id, nodes, streak, first_seen_at, last_seen_at)
		VALUES ($1, $2, $3, $4, now() - make_interval(secs => $5), now())`
	for c, args := range map[string][]any{
		"vpn_key_share_suspects_nodes_valid":     {r.dev1, r.user, 1, 1, 0},
		"vpn_key_share_suspects_streak_positive": {r.dev1, r.user, 2, 0, 0},
		"vpn_key_share_suspects_seen_order":      {r.dev1, r.user, 2, 1, -60},
		"vpn_key_share_suspects_device_id_fkey":  {r.pool1, r.user, 2, 1, 0},
	} {
		if got := violates(exec(ins, args...)); got != c {
			t.Errorf("%s: violated %q", c, got)
		}
	}
	must(ins, r.dev2, r.user, 3, 2, 180)
	if c := violates(exec(ins, r.dev2, r.user, 2, 1, 0)); c != "vpn_key_share_suspects_pkey" {
		t.Fatalf("second row of a device: violated %q", c)
	}
	must(`DELETE FROM device_keys WHERE device_id = $1`, r.dev2)
	must(`DELETE FROM devices WHERE id = $1`, r.dev2)
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_key_share_suspects`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows after the device went: %d %v", n, err)
	}
}

// TestFleetReconcileMigrationDown: 00061, 00060 and 00059 roll back and
// apply again.
func TestFleetReconcileMigrationDown(t *testing.T) {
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
	count := func() (objs int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM pg_class WHERE relname IN ('vpn_peers_session_active_last_used_idx', 'vpn_peers_fleet_not_after_idx',
				'vpn_key_share_suspects'))
			+ (SELECT count(*) FROM information_schema.columns WHERE table_name = 'device_addresses' AND column_name = 'reclaim_requested_at')
			+ (SELECT count(*) FROM pg_constraint WHERE conname = 'device_addresses_reclaim_live')`).Scan(&objs); err != nil {
			t.Fatal(err)
		}
		return objs
	}
	if n := count(); n != 5 {
		t.Fatalf("after up: %d objects", n)
	}
	if _, err := m.DownTo(ctx, 58); err != nil {
		t.Fatalf("down: %v", err)
	}
	if n := count(); n != 0 {
		t.Fatalf("after down: %d objects", n)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if n := count(); n != 5 {
		t.Fatalf("after up again: %d objects", n)
	}
}
