package vpn_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

func (f *fixture) usage() *usage.Service {
	f.t.Helper()
	u, err := usage.NewService(f.pool, logger.Discard(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return u
}

// sums returns the ledger, daily and current-term totals of a user.
func (f *fixture) sums(user uuid.UUID) (ledger, daily, term int64) {
	f.t.Helper()
	if err := f.pool.QueryRow(f.ctx, `SELECT
		(SELECT COALESCE(sum(rx_bytes + tx_bytes), 0) FROM usage_ledger WHERE user_id = $1),
		(SELECT COALESCE(sum(rx_bytes + tx_bytes), 0) FROM usage_daily WHERE user_id = $1),
		(SELECT COALESCE(sum(t.bytes), 0) FROM usage_terms t JOIN subscriptions s ON s.id = t.subscription_id WHERE s.user_id = $1)`, user).
		Scan(&ledger, &daily, &term); err != nil {
		f.t.Fatal(err)
	}
	return
}

func TestUsageDeltas(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	other := f.node("de-1", nodeOpts{region: "de", cidr: "10.67.0.0/24"})
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "sg")
	if err != nil {
		t.Fatal(err)
	}
	f.run()
	u := f.usage()
	rec := func(node uuid.UUID, s ...usage.Sample) int {
		t.Helper()
		n, err := u.Record(f.ctx, node, s)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	sm := func(rx, tx, epoch, seq uint64) usage.Sample {
		return usage.Sample{PeerID: peer.ID, RxBytes: rx, TxBytes: tx, Epoch: epoch, Sequence: seq}
	}
	// Each step: the sample, whether it is accepted, and the running total.
	steps := []struct {
		name     string
		node     uuid.UUID
		samples  []usage.Sample
		accepted int
		total    int64
	}{
		{"first sample counts from zero", nodeID, []usage.Sample{sm(100, 200, 1, 1)}, 1, 300},
		{"redelivered report", nodeID, []usage.Sample{sm(100, 200, 1, 1)}, 0, 300},
		{"growth", nodeID, []usage.Sample{sm(150, 260, 1, 2)}, 1, 410},
		{"rx reset within the epoch counts the new value", nodeID, []usage.Sample{sm(10, 300, 1, 3)}, 1, 460},
		{"new epoch counts the new value", nodeID, []usage.Sample{sm(5, 5, 2, 1)}, 1, 470},
		{"old epoch is stale", nodeID, []usage.Sample{sm(9999, 9999, 1, 99)}, 0, 470},
		{"only the latest of a batch counts", nodeID, []usage.Sample{sm(50, 5, 2, 3), sm(20, 5, 2, 2)}, 1, 515},
		{"another node cannot report the peer", other, []usage.Sample{sm(1e6, 1e6, 3, 1)}, 0, 515},
		{"values beyond int64 are invalid", nodeID, []usage.Sample{sm(math.MaxUint64, 0, 2, 4)}, 0, 515},
		{"values beyond MaxCounter are invalid", nodeID, []usage.Sample{sm(usage.MaxCounter+1, 0, 2, 4)}, 0, 515},
		{"no change", nodeID, []usage.Sample{sm(50, 5, 2, 4)}, 1, 515},
	}
	for _, s := range steps {
		if n := rec(s.node, s.samples...); n != s.accepted {
			t.Fatalf("%s: accepted %d, want %d", s.name, n, s.accepted)
		}
		ledger, daily, term := f.sums(cust.UserID)
		if ledger != s.total || daily != s.total || term != s.total {
			t.Fatalf("%s: ledger=%d daily=%d term=%d, want %d", s.name, ledger, daily, term, s.total)
		}
	}
	var resets int
	_ = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM usage_ledger WHERE reset`).Scan(&resets)
	if resets != 1 {
		t.Fatalf("reset rows: %d", resets)
	}
	if _, err := u.Record(f.ctx, nodeID, make([]usage.Sample, usage.MaxBatch+1)); !errors.Is(err, usage.ErrBatchTooLarge) {
		t.Fatalf("oversized report: %v", err)
	}
	// The ledger is append-only.
	if _, err := f.pool.Exec(f.ctx, `UPDATE usage_ledger SET rx_bytes = 0`); err == nil {
		t.Fatal("ledger updated")
	}
	sum, err := u.Own(f.ctx, cust, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil || sum.Term == nil || sum.Term.Bytes != 515 || len(sum.Daily) != 1 || sum.Daily[0].DeviceID != dev {
		t.Fatalf("summary: %+v %v", sum, err)
	}
	if _, err := u.AdminForUser(f.ctx, &authctx.Principal{UserID: uuid.New()}, cust.UserID, time.Now(), time.Now()); !errors.Is(err, usage.ErrForbidden) {
		t.Fatalf("admin without permission: %v", err)
	}
}

func TestBandwidthLimitEnforced(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	limited, err := f.plans.Create(f.ctx, f.boss, "capped", plans.Fields{Name: ptr("Capped"), DurationDays: ptr(30), DeviceLimit: ptr(3),
		BandwidthLimitBytes: ptr(int64(1000))})
	if err != nil {
		t.Fatal(err)
	}
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	_ = users.MarkEmailVerified(f.ctx, f.pool, u.ID)
	cust := &authctx.Principal{UserID: u.ID}
	sub, err := f.subs.Grant(f.ctx, f.boss, u.ID, limited.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	dev := f.device(cust)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		t.Fatal(err)
	}
	f.run()
	us := f.usage()
	if _, err := us.Record(f.ctx, nodeID, []usage.Sample{{PeerID: peer.ID, RxBytes: 300, TxBytes: 300, Epoch: 1, Sequence: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev, ""); err != nil {
		t.Fatalf("below the limit: %v", err)
	}
	// Crossing the limit revokes the user's peers and notifies once.
	if _, err := us.Record(f.ctx, nodeID, []usage.Sample{{PeerID: peer.ID, RxBytes: 600, TxBytes: 500, Epoch: 1, Sequence: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := us.Record(f.ctx, nodeID, []usage.Sample{{PeerID: peer.ID, RxBytes: 700, TxBytes: 500, Epoch: 1, Sequence: 3}}); err != nil {
		t.Fatal(err)
	}
	var jobs, notes int
	_ = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'reason' = 'bandwidth_exceeded'`, provisioning.KindRevokePeers).Scan(&jobs)
	_ = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'bandwidth_limit_reached'`, u.ID).Scan(&notes)
	if jobs != 1 || notes != 1 {
		t.Fatalf("revocation jobs=%d notifications=%d", jobs, notes)
	}
	f.run()
	if got := f.peer(peer.ID); got.Status != provisioning.PeerRevoked || *got.RevokeReason != provisioning.ReasonBandwidthExceeded {
		t.Fatalf("peer: %+v", got)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev, ""); !errors.Is(err, vpn.ErrBandwidthExceeded) {
		t.Fatalf("connect over the limit: %v", err)
	}
	term, _ := usage.CurrentTerm(f.ctx, f.pool, sub.ID)
	if term.Term != 0 || term.Bytes != 1200 || term.ExceededAt == nil || !term.EndsAt.Equal(sub.StartsAt.Add(30*24*time.Hour)) {
		t.Fatalf("term: %+v", term)
	}
	// The next term starts fresh.
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET starts_at = starts_at - interval '30 days' WHERE id = $1`, sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Connect(f.ctx, cust, dev, ""); err != nil {
		t.Fatalf("connect in the next term: %v", err)
	}
	if term, _ := usage.CurrentTerm(f.ctx, f.pool, sub.ID); term.Term != 1 || term.Bytes != 0 || term.ExceededAt != nil {
		t.Fatalf("next term: %+v", term)
	}
}

func TestUsageEdgeCases(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	u := f.usage()
	connected := func() (*authctx.Principal, uuid.UUID) {
		t.Helper()
		cust, dev := f.customer(true)
		peer, _, err := f.svc.Connect(f.ctx, cust, dev, "sg")
		if err != nil {
			t.Fatal(err)
		}
		f.run()
		return cust, peer.ID
	}
	termBytes := func(user uuid.UUID) (daily, term int64) {
		t.Helper()
		if err := f.pool.QueryRow(f.ctx, `SELECT
			(SELECT COALESCE(max(GREATEST(rx_bytes, tx_bytes)), 0) FROM usage_daily WHERE user_id = $1),
			(SELECT COALESCE(max(t.bytes), 0) FROM usage_terms t JOIN subscriptions s ON s.id = t.subscription_id WHERE s.user_id = $1)`, user).
			Scan(&daily, &term); err != nil {
			t.Fatal(err)
		}
		return
	}

	// Huge counters saturate instead of failing the report; values above
	// MaxCounter are invalid and do not affect other peers in the batch.
	cust, peer := connected()
	_, other := connected()
	big := uint64(usage.MaxCounter)
	for epoch := uint64(1); epoch <= 3; epoch++ {
		n, err := u.Record(f.ctx, nodeID, []usage.Sample{
			{PeerID: peer, RxBytes: big, TxBytes: big, Epoch: epoch, Sequence: 1},
			{PeerID: other, RxBytes: big + 1, TxBytes: 1, Epoch: epoch, Sequence: 1},
		})
		if err != nil || n != 1 {
			t.Fatalf("epoch %d: accepted %d, %v", epoch, n, err)
		}
	}
	if daily, term := termBytes(cust.UserID); daily != math.MaxInt64 || term != math.MaxInt64 {
		t.Fatalf("saturation: daily=%d term=%d", daily, term)
	}

	// Concurrent first reports for a peer never both count as the first:
	// whatever the order, the total is the later counter value.
	for range 5 {
		c, p := connected()
		errs := make(chan error, 2)
		for _, s := range []usage.Sample{{PeerID: p, RxBytes: 100, Epoch: 1, Sequence: 1}, {PeerID: p, RxBytes: 150, Epoch: 1, Sequence: 2}} {
			go func() {
				_, err := u.Record(f.ctx, nodeID, []usage.Sample{s})
				errs <- err
			}()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		if ledger, _, _ := f.sums(c.UserID); ledger != 150 {
			t.Fatalf("concurrent first reports counted %d, want 150", ledger)
		}
	}

	// A report waits for a transaction holding the subscription FOR
	// UPDATE, as vpn.Connect does while it checks the limit.
	c, p := connected()
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `SELECT 1 FROM subscriptions WHERE user_id = $1 AND status = 'active' FOR UPDATE`, c.UserID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := u.Record(f.ctx, nodeID, []usage.Sample{{PeerID: p, RxBytes: 10, Epoch: 1, Sequence: 1}})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("report did not wait for the subscription lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// A subscription that starts after the report's transaction began
	// (term index below zero) is clamped to term 0.
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET starts_at = now() + interval '1 hour' WHERE user_id = $1 AND status = 'active'`, c.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Record(f.ctx, nodeID, []usage.Sample{{PeerID: p, RxBytes: 20, Epoch: 1, Sequence: 2}}); err != nil {
		t.Fatalf("future start: %v", err)
	}
}

// Usage reports and connects for the same user take their locks in the
// same order (user, subscription, device), so they never deadlock.
func TestUsageAndConnectDoNotDeadlock(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	u := f.usage()
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "sg")
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	errs := make(chan error, 1000)
	go func() {
		defer close(errs)
		for seq := uint64(1); ; seq++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := u.Record(f.ctx, nodeID, []usage.Sample{{PeerID: peer.ID, RxBytes: seq * 10, Epoch: 1, Sequence: seq}}); err != nil {
				errs <- err
			}
		}
	}()
	for range 40 {
		if _, err := f.svc.Disconnect(f.ctx, cust, dev); err != nil {
			t.Error(err)
		}
		if _, _, err := f.svc.Connect(f.ctx, cust, dev, "sg"); err != nil {
			t.Error(err)
		}
	}
	close(stop)
	for err := range errs {
		t.Errorf("usage report: %v", err)
	}
}

const (
	lockUser   = `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`
	lockSub    = `SELECT 1 FROM subscriptions WHERE user_id = $1 AND status = 'active' FOR UPDATE`
	lockDevice = `SELECT 1 FROM devices WHERE id = $1 FOR UPDATE`
	lockPeer   = `SELECT 1 FROM vpn_peers WHERE id = $1 FOR UPDATE`
)

// A usage report never deadlocks with transactions that lock a user's rows
// in the global order user → subscription → device → peer (Connect,
// Disconnect, administrative revocation). Each case holds the first lock,
// lets the report start, then takes the later locks.
func TestUsageLockOrderAgainstOtherTransactions(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	u := f.usage()
	for _, tc := range []struct {
		name  string
		prior bool // record a first sample before the race (not the first sample then)
		first string
		then  []string
	}{
		{"disconnect: device then peer", true, lockDevice, []string{lockPeer}},
		{"admin revoke: user then peer", false, lockUser, []string{lockPeer}},
		{"connect: subscription, device, peer", false, lockSub, []string{lockDevice, lockPeer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cust, dev := f.customer(true)
			peer, _, err := f.svc.Connect(f.ctx, cust, dev, "sg")
			if err != nil {
				t.Fatal(err)
			}
			f.run()
			seq := uint64(1)
			if tc.prior {
				if _, err := u.Record(f.ctx, nodeID, []usage.Sample{{PeerID: peer.ID, RxBytes: 10, Epoch: 1, Sequence: seq}}); err != nil {
					t.Fatal(err)
				}
				seq++
			}
			tx, err := f.pool.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			ids := map[string]uuid.UUID{lockUser: cust.UserID, lockSub: cust.UserID, lockDevice: dev, lockPeer: peer.ID}
			if _, err := tx.Exec(f.ctx, tc.first, ids[tc.first]); err != nil {
				_ = tx.Rollback(f.ctx)
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := u.Record(f.ctx, nodeID, []usage.Sample{{PeerID: peer.ID, RxBytes: 100, Epoch: 1, Sequence: seq}})
				done <- err
			}()
			time.Sleep(300 * time.Millisecond) // the report runs until it waits on our lock
			var txErr error
			for _, q := range tc.then {
				if _, txErr = tx.Exec(f.ctx, q, ids[q]); txErr != nil {
					break
				}
			}
			if txErr == nil {
				txErr = tx.Commit(f.ctx)
			} else {
				_ = tx.Rollback(f.ctx)
			}
			if err := <-done; err != nil || txErr != nil {
				t.Fatalf("report: %v; other transaction: %v", err, txErr)
			}
		})
	}
}
