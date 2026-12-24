package provisioning

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestRevokeUnserved: after a plan change only the user's session peers on
// nodes outside the plan's tier and regions go.
func TestRevokeUnserved(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if tag, err := pool.Exec(ctx, q, args...); err != nil || tag.RowsAffected() == 0 {
			t.Fatalf("%s: %v, %d rows", q, err, tag.RowsAffected())
		}
	}
	in, out := statusNode(t, pool, reporting), statusNode(t, pool, reporting)
	exec(`UPDATE vpn_nodes SET tiers = '{standard}' WHERE id = $1`, in)
	exec(`UPDATE vpn_nodes SET tiers = '{premium}' WHERE id = $1`, out)
	served, unserved, other := peerOn(t, pool, in, PeerActive, 2, 0), peerOn(t, pool, out, PeerActive, 2, 0), peerOn(t, pool, out, PeerActive, 3, 0)
	c := newFleetCustomer(t, pool, false, false) // a subscription to the standard tier
	for _, id := range []uuid.UUID{served, unserved} {
		exec(`WITH d AS (UPDATE devices SET user_id = $2 WHERE id = (SELECT device_id FROM vpn_peers WHERE id = $1) RETURNING id)
			UPDATE vpn_peers SET user_id = $2 WHERE id = $1 AND EXISTS (SELECT 1 FROM d)`, id, c.user)
	}
	revoke := func(want map[uuid.UUID]PeerStatus) {
		t.Helper()
		inTx(t, pool, func(tx pgx.Tx) error { return RevokeUnserved(ctx, tx, c.user) })
		for id, status := range want {
			if got := peerStatus(t, pool, id); got != status {
				t.Fatalf("peer %s is %s, want %s", id, got, status)
			}
		}
	}
	revoke(map[uuid.UUID]PeerStatus{served: PeerActive, unserved: PeerRevoking, other: PeerActive})
	exec(`UPDATE subscriptions SET allowed_regions = '{zz}' WHERE id = $1`, c.sub)
	revoke(map[uuid.UUID]PeerStatus{served: PeerRevoking, other: PeerActive})
}
