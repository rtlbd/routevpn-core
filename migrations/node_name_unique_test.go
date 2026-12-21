package migrations_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// insertNamedNode inserts a node named $1, decommissioned at $2 if not
// NULL (admin_state disabled, the default).
const insertNamedNode = `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps,
		decommissioned_at, decommission_reason)
	VALUES ($1, 'IN', 'Mumbai', 'in', $1 || '.example.net', 443, 100, 1000, $2::timestamptz,
		CASE WHEN $2::timestamptz IS NULL THEN NULL ELSE 'replaced' END) RETURNING id`

// TestNodeNameUniqueAmongActive: after 00067 and 00068 a node name is
// unique among the nodes that are not decommissioned
// (vpn_nodes_name_active_uq, valid and unique), any number of
// decommissioned nodes may share it, and the all-time index is gone.
func TestNodeNameUniqueAmongActive(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var id string
	for range 2 {
		if err := pool.QueryRow(ctx, insertNamedNode, "in-mum-1", "2026-12-01T00:00:00Z").Scan(&id); err != nil {
			t.Fatalf("decommissioned node: %v", err)
		}
	}
	if err := pool.QueryRow(ctx, insertNamedNode, "in-mum-1", nil).Scan(&id); err != nil {
		t.Fatalf("active node with a decommissioned node's name: %v", err)
	}
	if err := pool.QueryRow(ctx, insertNamedNode, "in-mum-1", nil).Scan(&id); violates(err) != "vpn_nodes_name_active_uq" {
		t.Fatalf("second active node: %v", err)
	}
	// Decommissioning frees the name for the next node.
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET decommissioned_at = now(), decommission_reason = 'replaced' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, insertNamedNode, "in-mum-1", nil).Scan(&id); err != nil {
		t.Fatalf("after the decommission: %v", err)
	}
	var valid, unique bool
	if err := pool.QueryRow(ctx, `SELECT i.indisvalid, i.indisunique FROM pg_index i
		WHERE i.indexrelid = 'vpn_nodes_name_active_uq'::regclass`).Scan(&valid, &unique); err != nil || !valid || !unique {
		t.Fatalf("vpn_nodes_name_active_uq: valid %v unique %v (%v)", valid, unique, err)
	}
	var old int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname = 'vpn_nodes_name_uq'`).Scan(&old); err != nil || old != 0 {
		t.Fatalf("vpn_nodes_name_uq still exists: %d %v", old, err)
	}
}

// TestNodeNameUniqueMigrationDown: 00068's Down refuses while two nodes
// share a name, builds vpn_nodes_name_uq again once they do not, 00067's
// Down drops the partial index, and both apply again.
func TestNodeNameUniqueMigrationDown(t *testing.T) {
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
	indexes := func() (all, active int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM pg_class WHERE relname = 'vpn_nodes_name_uq'),
			(SELECT count(*) FROM pg_class WHERE relname = 'vpn_nodes_name_active_uq')`).Scan(&all, &active); err != nil {
			t.Fatal(err)
		}
		return all, active
	}
	var oldID, id string
	if err := pool.QueryRow(ctx, insertNamedNode, "in-mum-1", "2026-12-01T00:00:00Z").Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, insertNamedNode, "in-mum-1", nil).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DownTo(ctx, 67); err == nil || !strings.Contains(err.Error(), "two or more nodes share a name") {
		t.Fatalf("down with a shared name: %v", err)
	}
	if all, active := indexes(); all != 0 || active != 1 {
		t.Fatalf("after the refused down: all-time %d active %d", all, active)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET name = 'in-mum-old' WHERE id = $1`, oldID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DownTo(ctx, 67); err != nil {
		t.Fatalf("down to 67: %v", err)
	}
	if all, active := indexes(); all != 1 || active != 1 {
		t.Fatalf("after down to 67: all-time %d active %d", all, active)
	}
	if _, err := m.DownTo(ctx, 66); err != nil {
		t.Fatalf("down to 66: %v", err)
	}
	if all, active := indexes(); all != 1 || active != 0 {
		t.Fatalf("after down to 66: all-time %d active %d", all, active)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if all, active := indexes(); all != 0 || active != 1 {
		t.Fatalf("after up again: all-time %d active %d", all, active)
	}
}
