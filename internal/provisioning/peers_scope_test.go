package provisioning

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestPeerScopeColumns: peers are read with their scope, fleet pools and
// not_after (migration 00051). A session peer reads exactly as before, with
// its per-node pool; a fleet installation, which has no per-node pool,
// reads with a nil PoolID instead of failing the scan.
func TestPeerScopeColumns(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, false)
	in := newPeerInput(t, pool, node, 2)
	var session *Peer
	inTx(t, pool, func(tx pgx.Tx) (err error) {
		session, err = CreatePeer(ctx, tx, in)
		return err
	})
	if session.Scope != ScopeSession || session.PoolID == nil || *session.PoolID != in.PoolID || session.FleetPoolID != nil ||
		session.FleetPoolV6ID != nil || session.NotAfter != nil || session.Address != in.Address {
		t.Fatalf("session peer: %+v", session)
	}

	// A fleet installation of another device on the same node.
	fleetIn := newPeerInput(t, pool, node, 3)
	notAfter := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Microsecond)
	var fleetID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address, not_after)
		VALUES ($1, $2, $3, $4, 'fleet', (SELECT id FROM vpn_fleet_pools WHERE family = 4), '10.200.0.2/32', $5) RETURNING id`,
		fleetIn.UserID, fleetIn.DeviceID, fleetIn.DeviceKeyID, node, notAfter).Scan(&fleetID); err != nil {
		t.Fatal(err)
	}
	fleet, err := GetPeer(ctx, pool, fleetID, false)
	if err != nil {
		t.Fatal(err)
	}
	if fleet.Scope != ScopeFleet || fleet.PoolID != nil || fleet.FleetPoolID == nil || fleet.FleetPoolV6ID != nil ||
		fleet.NotAfter == nil || !fleet.NotAfter.Equal(notAfter) || fleet.Address.String() != "10.200.0.2/32" {
		t.Fatalf("fleet peer: %+v", fleet)
	}
	// Lists scan both kinds.
	peers, err := ListPeers(ctx, pool, PeerFilter{NodeID: node, LiveOnly: true})
	if err != nil || len(peers) != 2 {
		t.Fatalf("ListPeers: %d %v", len(peers), err)
	}
}
