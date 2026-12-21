package subscriptions_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

// TestRenewalsQueueFleetReconciliation: Extend and Fulfil (new term and
// extension) queue vpn.fleet_reconcile_device for the user, reason
// renewed, in their transaction (ADR-0048 decision 37); Grant does not
// (the periodic reconciler installs a new subscription's devices).
func TestRenewalsQueueFleetReconciliation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	jobs := func(user uuid.UUID) int {
		t.Helper()
		var n int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'user_id' = $2
			AND payload->>'reason' = 'renewed'`, provisioning.KindFleetReconcileDevice, user.String()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	u := f.customer()
	s, err := f.subs.Grant(ctx, f.boss, u, f.plan.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if jobs(u) != 0 {
		t.Fatal("a grant queued a renewal")
	}
	if _, err := f.subs.Extend(ctx, f.boss, s.ID, 3, ""); err != nil {
		t.Fatal(err)
	}
	if jobs(u) != 1 {
		t.Fatal("extend queued no renewal")
	}

	buyer := f.customer()
	fulfil := func() {
		t.Helper()
		if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
			_, err := f.subs.Fulfil(ctx, tx, subscriptions.FulfilRequest{UserID: buyer, PlanID: f.plan.ID, Source: subscriptions.SourceCard})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	fulfil()
	if jobs(buyer) != 1 {
		t.Fatal("a new term queued no reconciliation")
	}
	fulfil() // an extension
	if jobs(buyer) != 2 {
		t.Fatal("an extension queued no renewal")
	}
}
