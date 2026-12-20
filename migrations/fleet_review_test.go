package migrations_test

import (
	"context"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestFleetReviewSchema: the migrations of the ADR-0048 Phase 3 security
// review. 00062 adds vpn_nodes.fleet_enabled, off for every node; 00063
// and 00064 leave vpn_peers_fleet_not_after_set validated (the refused
// insert is in TestFleetSchemaConstraints); 00065's vpn_fleet_health holds
// one row with a known mode and non-negative counts.
func TestFleetReviewSchema(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	r := newFleetRows(t, ctx, pool)
	exec := func(q string, args ...any) error {
		_, err := pool.Exec(ctx, q, args...)
		return err
	}

	var enabled bool
	var nullable, def string
	if err := pool.QueryRow(ctx, `SELECT n.fleet_enabled, c.is_nullable, c.column_default
		FROM vpn_nodes n, information_schema.columns c
		WHERE n.id = $1 AND c.table_name = 'vpn_nodes' AND c.column_name = 'fleet_enabled'`, r.node1).
		Scan(&enabled, &nullable, &def); err != nil || enabled || nullable != "NO" || def != "false" {
		t.Fatalf("fleet_enabled: %t, nullable %s, default %s, %v", enabled, nullable, def, err)
	}
	if exec(`UPDATE vpn_nodes SET fleet_enabled = NULL WHERE id = $1`, r.node1) == nil {
		t.Fatal("NULL fleet_enabled accepted")
	}

	var validated bool
	if err := pool.QueryRow(ctx, `SELECT convalidated FROM pg_constraint WHERE conname = 'vpn_peers_fleet_not_after_set'`).
		Scan(&validated); err != nil || !validated {
		t.Fatalf("vpn_peers_fleet_not_after_set validated %t: %v", validated, err)
	}

	if err := exec(`INSERT INTO vpn_fleet_health (mode, missing, coverage_gap, renewal_late) VALUES ('all', 3, 2, 1)`); err != nil {
		t.Fatalf("the snapshot row: %v", err)
	}
	for q, want := range map[string]string{
		`INSERT INTO vpn_fleet_health (mode, missing, coverage_gap, renewal_late) VALUES ('all', 0, 0, 0)`:        "vpn_fleet_health_pkey",
		`INSERT INTO vpn_fleet_health (id, mode, missing, coverage_gap, renewal_late) VALUES (2, 'all', 0, 0, 0)`: "vpn_fleet_health_one_row",
		`UPDATE vpn_fleet_health SET mode = 'some'`:                                                               "vpn_fleet_health_mode_valid",
		`UPDATE vpn_fleet_health SET missing = -1`:                                                                "vpn_fleet_health_counts_valid",
		`UPDATE vpn_fleet_health SET coverage_gap = -1`:                                                           "vpn_fleet_health_counts_valid",
		`UPDATE vpn_fleet_health SET renewal_late = -1`:                                                           "vpn_fleet_health_counts_valid",
	} {
		if c := violates(exec(q)); c != want {
			t.Errorf("%s: violated %q, want %q", q, c, want)
		}
	}
	// routevpn_app may not delete the row (00065 revokes DELETE).
	if err := exec(`DELETE FROM vpn_fleet_health`); err == nil {
		t.Fatal("the application deleted the snapshot")
	}
}
