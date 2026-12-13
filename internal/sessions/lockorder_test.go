package sessions_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/sessions"
)

const (
	lockUser   = `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`
	lockDevice = `SELECT 1 FROM devices WHERE id = $1 FOR UPDATE`
	lockPeer   = `SELECT 1 FROM vpn_peers WHERE id = $1 FOR UPDATE`
)

// waitForLockWaiter returns once a session of this test's database waits
// for a lock (at most three seconds). It fails t, the test it runs in (a
// subtest's own t, not the fixture's parent test).
func (f *fixture) waitForLockWaiter(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the report never waited for a lock")
}

// A handshake report never deadlocks with transactions that lock a
// customer's rows in the global order user → device → peer (Connect, device
// revocation, administrative revocation). Opening a session locks the user
// and the device through the session row's foreign keys; the report takes
// those locks before the peer's, not after. Each case holds the first lock,
// lets the report run until it waits for it, then takes the peer lock: with
// the peer locked first by the report, the database ends one of the two
// with "deadlock detected".
func TestObserveLockOrderAgainstOtherTransactions(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	for _, tc := range []struct {
		name  string
		first string
		// before is reported in the same batch for a peer with a smaller
		// ID, so the report already holds another customer's locks.
		before bool
	}{
		{"connect, device revocation: device then peer", lockDevice, false},
		{"administrative revocation: user then peer", lockUser, false},
		{"second peer of a report: device then peer", lockDevice, true},
		{"second peer of a report: user then peer", lockUser, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := f.peer(n, f.user(), "active")
			now := f.now()
			report := []sessions.Handshake{{PeerID: p.id, At: now}}
			if tc.before {
				other := f.peer(n, f.user(), "active")
				// Peers are handled in ID order: make the held one come second.
				if string(other.id[:]) > string(p.id[:]) {
					p, other = other, p
				}
				report = []sessions.Handshake{{PeerID: other.id, At: now}, {PeerID: p.id, At: now}}
			}
			tx, err := f.pool.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(f.ctx) }()
			ids := map[string]uuid.UUID{lockUser: p.user, lockDevice: p.device}
			if _, err := tx.Exec(f.ctx, tc.first, ids[tc.first]); err != nil {
				t.Fatal(err)
			}
			type result struct {
				opened int
				err    error
			}
			done := make(chan result, 1)
			go func() {
				opened, err := f.svc.Observe(f.ctx, n.id, report)
				done <- result{opened, err}
			}()
			f.waitForLockWaiter(t)
			_, txErr := tx.Exec(f.ctx, lockPeer, p.id)
			if txErr == nil {
				txErr = tx.Commit(f.ctx)
			}
			res := <-done
			if res.err != nil || txErr != nil {
				t.Fatalf("report: %v; other transaction: %v", res.err, txErr)
			}
			if res.opened != len(report) {
				t.Fatalf("opened %d sessions, want %d", res.opened, len(report))
			}
			if s := f.sessions(sessions.Filter{PeerID: p.id, OpenOnly: true}); len(s) != 1 || s[0].DeviceID != p.device || s[0].UserID != p.user {
				t.Fatalf("session of the peer: %+v", s)
			}
		})
	}
}

// A report for a peer that is revoked while the report waits for the
// customer's locks opens no session: the peer is checked again under its
// own lock.
func TestObserveSeesARevocationItWaitedFor(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	p := f.peer(n, f.user(), "active")
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, lockDevice, p.device); err != nil {
		t.Fatal(err)
	}
	type result struct {
		opened int
		err    error
	}
	done := make(chan result, 1)
	now := f.now()
	go func() {
		opened, err := f.svc.Observe(f.ctx, n.id, []sessions.Handshake{{PeerID: p.id, At: now}})
		done <- result{opened, err}
	}()
	f.waitForLockWaiter(t)
	if _, err := tx.Exec(f.ctx, `UPDATE vpn_peers SET status = 'revoking', revoke_requested_at = now(), revoke_reason = 'device_revoked'
		WHERE id = $1`, p.id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.err != nil || res.opened != 0 {
		t.Fatalf("opened %d, err %v", res.opened, res.err)
	}
	if s := f.sessions(sessions.Filter{PeerID: p.id}); len(s) != 0 {
		t.Fatalf("a session was opened for a revoked peer: %+v", s[0])
	}
	if got := f.metric("routevpn_vpn_handshakes_ignored_total", "foreign_peer"); got != 1 {
		t.Fatalf("ignored{foreign_peer} = %v, want 1", got)
	}
}
