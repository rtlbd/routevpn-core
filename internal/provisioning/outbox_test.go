package provisioning

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

func TestRevokePeersValidation(t *testing.T) {
	u, d := uuid.New(), uuid.New()
	nilID := uuid.Nil
	for name, r := range map[string]RevokePeers{
		"no target":      {Reason: ReasonDeviceRevoked},
		"two targets":    {UserID: &u, DeviceID: &d, Reason: ReasonDeviceRevoked},
		"nil uuid":       {UserID: &nilID, Reason: ReasonDeviceRevoked},
		"unknown reason": {UserID: &u, Reason: "because"},
	} {
		if err := EnqueueRevokePeers(context.Background(), nil, r); !errors.Is(err, ErrInvalidRevocation) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRevokePeersIsTransactional(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	u := uuid.New()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnqueueRevokePeers(ctx, tx, RevokePeers{UserID: &u, Reason: ReasonAccountSuspended}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&n)
	if n != 0 {
		t.Fatal("rolled-back revocation left a job")
	}
	if err := EnqueueRevokePeers(ctx, pool, RevokePeers{UserID: &u, Reason: ReasonAccountSuspended}); err != nil {
		t.Fatal(err)
	}
	var queue, kind string
	var priority int
	if err := pool.QueryRow(ctx, `SELECT queue, kind, priority FROM jobs WHERE payload->>'user_id' = $1`, u.String()).Scan(&queue, &kind, &priority); err != nil {
		t.Fatal(err)
	}
	if queue != Queue || kind != KindRevokePeers || priority != 50 {
		t.Fatalf("job %s %s %d", queue, kind, priority)
	}
}
