package migrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestAutoPlacementConstraints: migration 00041 keeps a node's position a
// pair in range and its load figures in range and consistent.
func TestAutoPlacementConstraints(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var nodeID string
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps,
		latitude, longitude)
		VALUES ('bd-1', 'BD', 'Dhaka', 'bd', 'bd-1.example.net', 51820, 100, 1000, 23.8103, 90.4125) RETURNING id`).Scan(&nodeID); err != nil {
		t.Fatalf("valid position rejected: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_status (node_id) VALUES ($1)`, nodeID); err != nil {
		t.Fatal(err)
	}
	// In this order: the checks below start from a node with no load at all
	// (a map's random order left the load figures set now and then, and a
	// statement that should break a check then satisfied it).
	for _, c := range []struct{ name, q string }{
		{"no position", `UPDATE vpn_nodes SET latitude = NULL, longitude = NULL WHERE id = $1`},
		{"bounds", `UPDATE vpn_nodes SET latitude = -90, longitude = 180 WHERE id = $1`},
		{"load figures", `UPDATE vpn_node_status SET cpu_ewma = 100, memory_ratio = 1, uplink_ratio_ewma = 0, load_updated_at = now(), booted_at = now() WHERE node_id = $1`},
		{"no memory", `UPDATE vpn_node_status SET memory_ratio = NULL WHERE node_id = $1`},
		{"no load at all", `UPDATE vpn_node_status SET cpu_ewma = NULL, uplink_ratio_ewma = NULL, load_updated_at = NULL, booted_at = NULL WHERE node_id = $1`},
	} {
		if _, err := pool.Exec(ctx, c.q, nodeID); err != nil {
			t.Fatalf("%s rejected: %v", c.name, err)
		}
	}
	bad := map[string]string{
		"latitude without longitude": `UPDATE vpn_nodes SET latitude = 1, longitude = NULL WHERE id = $1`,
		"longitude without latitude": `UPDATE vpn_nodes SET latitude = NULL, longitude = 1 WHERE id = $1`,
		"latitude out of range":      `UPDATE vpn_nodes SET latitude = 90.5, longitude = 0 WHERE id = $1`,
		"longitude out of range":     `UPDATE vpn_nodes SET latitude = 0, longitude = -180.5 WHERE id = $1`,
		"latitude NaN":               `UPDATE vpn_nodes SET latitude = 'NaN', longitude = 0 WHERE id = $1`,
		"cpu out of range":           `UPDATE vpn_node_status SET cpu_ewma = 100.5, uplink_ratio_ewma = 0, load_updated_at = now() WHERE node_id = $1`,
		"negative cpu":               `UPDATE vpn_node_status SET cpu_ewma = -1, uplink_ratio_ewma = 0, load_updated_at = now() WHERE node_id = $1`,
		"memory out of range":        `UPDATE vpn_node_status SET memory_ratio = 1.01 WHERE node_id = $1`,
		"uplink out of range":        `UPDATE vpn_node_status SET cpu_ewma = 0, uplink_ratio_ewma = 1.5, load_updated_at = now() WHERE node_id = $1`,
		"means without time":         `UPDATE vpn_node_status SET cpu_ewma = 1, uplink_ratio_ewma = 0 WHERE node_id = $1`,
		"time without means":         `UPDATE vpn_node_status SET load_updated_at = now() WHERE node_id = $1`,
		"one mean only":              `UPDATE vpn_node_status SET cpu_ewma = 1, load_updated_at = now() WHERE node_id = $1`,
	}
	for name, q := range bad {
		_, err := pool.Exec(ctx, q, nodeID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Errorf("%s: want a check violation, got %v", name, err)
		}
	}
}
