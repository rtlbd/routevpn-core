package migrations_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestNodeSetupKindSchema: 00066's vpn_nodes.setup_kind is NULL for a node
// inserted without it (every node before the migration), takes standard
// and fleet, and refuses anything else by vpn_nodes_setup_kind_valid.
func TestNodeSetupKindSchema(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var id string
	var kind *string
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('de-1', 'DE', 'Frankfurt', 'eu', 'de-1.example.net', 443, 100, 1000) RETURNING id, setup_kind`).Scan(&id, &kind); err != nil {
		t.Fatal(err)
	}
	if kind != nil {
		t.Fatalf("setup_kind of a node inserted without it: %q", *kind)
	}
	for _, k := range []string{"standard", "fleet"} {
		if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET setup_kind = $2 WHERE id = $1`, id, k); err != nil {
			t.Fatalf("%s refused: %v", k, err)
		}
	}
	for _, k := range []string{"", "Fleet", "xui", "awg", "fleet "} {
		_, err := pool.Exec(ctx, `UPDATE vpn_nodes SET setup_kind = $2 WHERE id = $1`, id, k)
		if c := violates(err); c != "vpn_nodes_setup_kind_valid" {
			t.Errorf("setup_kind %q: violated %q (%v)", k, c, err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET setup_kind = NULL WHERE id = $1`, id); err != nil {
		t.Fatalf("NULL refused: %v", err)
	}
	var comment *string
	if err := pool.QueryRow(ctx, `SELECT col_description('vpn_nodes'::regclass, a.attnum) FROM pg_attribute a
		WHERE a.attrelid = 'vpn_nodes'::regclass AND a.attname = 'setup_kind'`).Scan(&comment); err != nil || comment == nil {
		t.Fatalf("no comment on setup_kind: %v", err)
	}
}

// TestNodeSetupKindMigrationDown: 00066 rolls back (the column and its
// CHECK go, with a fleet node present) and applies again.
func TestNodeSetupKindMigrationDown(t *testing.T) {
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
	count := func() (cols, checks int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM information_schema.columns WHERE table_name = 'vpn_nodes' AND column_name = 'setup_kind'),
			(SELECT count(*) FROM pg_constraint WHERE conname = 'vpn_nodes_setup_kind_valid')`).Scan(&cols, &checks); err != nil {
			t.Fatal(err)
		}
		return cols, checks
	}
	if c, k := count(); c != 1 || k != 1 {
		t.Fatalf("after up: columns %d checks %d", c, k)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps, setup_kind)
		VALUES ('de-1', 'DE', 'Frankfurt', 'eu', 'de-1.example.net', 443, 1000, 1000, 'fleet')`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DownTo(ctx, 65); err != nil {
		t.Fatalf("down: %v", err)
	}
	if c, k := count(); c != 0 || k != 0 {
		t.Fatalf("after down: columns %d checks %d", c, k)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if c, k := count(); c != 1 || k != 1 {
		t.Fatalf("after up again: columns %d checks %d", c, k)
	}
}
