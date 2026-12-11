package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestNodeDecommissionConstraints: migration 00033 keeps a decommissioned
// node disabled and its record complete, and accepts the new revocation
// reasons.
func TestNodeDecommissionConstraints(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var nodeID string
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps,
		enrolment_status, enrolled_at, admin_state)
		VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg-1.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled') RETURNING id`).Scan(&nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_certificates (node_id, serial, fingerprint, spki_fingerprint, issuer, not_before, not_after, issued_via)
		VALUES ($1, 'ab12', decode(repeat('01', 32), 'hex'), decode(repeat('02', 32), 'hex'), 'CN=issuing', now(), now() + interval '30 days', 'enrolment')`,
		nodeID); err != nil {
		t.Fatal(err)
	}
	bad := map[string]string{
		"decommissioned while enabled":   `UPDATE vpn_nodes SET decommissioned_at = now(), decommission_reason = 'gone' WHERE id = $1`,
		"decommissioned without reason":  `UPDATE vpn_nodes SET admin_state = 'disabled', decommissioned_at = now() WHERE id = $1`,
		"reason without decommissioning": `UPDATE vpn_nodes SET admin_state = 'disabled', decommission_reason = 'gone' WHERE id = $1`,
		"empty reason":                   `UPDATE vpn_nodes SET admin_state = 'disabled', decommissioned_at = now(), decommission_reason = '' WHERE id = $1`,
		"decommissioned with auto-enable": `UPDATE vpn_nodes SET admin_state = 'disabled', auto_enable = true, decommissioned_at = now(),
			decommission_reason = 'gone' WHERE id = $1`,
		"unknown certificate reason": `UPDATE vpn_node_certificates SET revoked_at = now(), revoked_reason = 'retired' WHERE node_id = $1`,
	}
	for name, q := range bad {
		_, err := pool.Exec(ctx, q, nodeID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !strings.HasPrefix(pgErr.Code, "23") {
			t.Errorf("%s: want an integrity-constraint violation, got %v", name, err)
		}
	}
	for name, q := range map[string]string{
		"decommission": `UPDATE vpn_nodes SET admin_state = 'disabled', decommissioned_at = now(), decommission_reason = 'gone' WHERE id = $1`,
		"certificate":  `UPDATE vpn_node_certificates SET revoked_at = now(), revoked_reason = 'decommissioned' WHERE node_id = $1`,
	} {
		if _, err := pool.Exec(ctx, q, nodeID); err != nil {
			t.Fatalf("%s rejected: %v", name, err)
		}
	}
	// Once decommissioned, never enabled again (also against older binaries).
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET admin_state = 'enabled' WHERE id = $1`, nodeID); err == nil {
		t.Error("a decommissioned node was enabled")
	}
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) LIKE '%node_decommissioned%' FROM pg_constraint
		WHERE conname = 'vpn_peers_revoke_reason_valid'`).Scan(&ok); err != nil || !ok {
		t.Errorf("vpn_peers_revoke_reason_valid does not accept node_decommissioned: %v", err)
	}
}
