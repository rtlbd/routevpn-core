package sessions_test

import (
	"context"
	"crypto/rand"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Integration tests: they skip without ROUTEVPN_TEST_DATABASE_URL
// (make test-integration). Peers are inserted directly (the provisioning
// flow is tested in internal/vpn); every timestamp is taken relative to the
// database clock, which is what the service uses.

type fixture struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	reg   *prometheus.Registry
	svc   *sessions.Service
	addrs int
}

type node struct{ id, pool uuid.UUID }

type peer struct{ id, device, user uuid.UUID }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, ctx: context.Background(), pool: pool, reg: prometheus.NewRegistry()}
	var err error
	if f.svc, err = sessions.NewService(pool, f.reg); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) user() uuid.UUID {
	f.t.Helper()
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		f.t.Fatal(err)
	}
	return u.ID
}

func (f *fixture) node(name, cidr string) node {
	f.t.Helper()
	var n node
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
		VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled') RETURNING id`,
		name).Scan(&n.id); err != nil {
		f.t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, $2) RETURNING id`,
		n.id, netip.MustParsePrefix(cidr)).Scan(&n.pool); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// peer creates a device with a key and a peer in the given status on n.
func (f *fixture) peer(n node, user uuid.UUID, status string) peer {
	f.t.Helper()
	p := peer{user: user}
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'Phone', 'android') RETURNING id`,
		user).Scan(&p.device); err != nil {
		f.t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key) // crypto/rand.Read never fails
	var keyID uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, $2) RETURNING id`,
		p.device, key).Scan(&keyID); err != nil {
		f.t.Fatal(err)
	}
	var pfx netip.Prefix
	if err := f.pool.QueryRow(f.ctx, `SELECT cidr FROM ip_pools WHERE id = $1`, n.pool).Scan(&pfx); err != nil {
		f.t.Fatal(err)
	}
	f.addrs++
	addr := pfx.Addr()
	for range f.addrs + 1 {
		addr = addr.Next()
	}
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status,
			activated_at, revoke_requested_at, revoke_reason, revoked_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::text,
			CASE WHEN $7::text IN ('active', 'revoking', 'revoked') THEN now() END,
			CASE WHEN $7::text IN ('revoking', 'revoked') THEN now() END,
			CASE WHEN $7::text IN ('revoking', 'revoked') THEN 'admin' END,
			CASE WHEN $7::text = 'revoked' THEN now() END)
		RETURNING id`, user, p.device, keyID, n.id, n.pool, netip.PrefixFrom(addr, 32), status).Scan(&p.id); err != nil {
		f.t.Fatalf("peer %s: %v", status, err)
	}
	return p
}

func (f *fixture) now() time.Time {
	f.t.Helper()
	var now time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT now()`).Scan(&now); err != nil {
		f.t.Fatal(err)
	}
	return now
}

func (f *fixture) observe(n node, hs ...sessions.Handshake) int {
	f.t.Helper()
	opened, err := f.svc.Observe(f.ctx, n.id, hs)
	if err != nil {
		f.t.Fatal(err)
	}
	return opened
}

func (f *fixture) sessions(filter sessions.Filter) []*sessions.Session {
	f.t.Helper()
	list, err := sessions.List(f.ctx, f.pool, filter)
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

// metric returns the value of a counter or gauge, optionally selected by
// its reason label (0 if the series does not exist).
func (f *fixture) metric(name, reason string) float64 {
	f.t.Helper()
	mfs, err := f.reg.Gather()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			match := reason == ""
			for _, l := range m.GetLabel() {
				if l.GetName() == "reason" && l.GetValue() == reason {
					match = true
				}
			}
			if !match {
				continue
			}
			if m.GetCounter() != nil {
				return m.GetCounter().GetValue()
			}
			return m.GetGauge().GetValue()
		}
	}
	return 0
}

// The acceptance windows: up to Timeout in the past and MaxFutureSkew in
// the future; the latest handshake of a peer in a report wins; malformed
// entries are dropped without failing the report.
func TestObserveTimingWindows(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	u := f.user()
	recent, stale, skewed, future, twice := f.peer(n, u, "active"), f.peer(n, u, "active"), f.peer(n, u, "active"),
		f.peer(n, u, "active"), f.peer(n, u, "active")
	now := f.now()
	opened := f.observe(n,
		sessions.Handshake{PeerID: recent.id, At: now.Add(-9 * time.Minute)},
		sessions.Handshake{PeerID: stale.id, At: now.Add(-11 * time.Minute)},
		sessions.Handshake{PeerID: skewed.id, At: now.Add(90 * time.Second)},
		sessions.Handshake{PeerID: future.id, At: now.Add(3 * time.Minute)},
		sessions.Handshake{PeerID: twice.id, At: now.Add(-2 * time.Minute)},
		sessions.Handshake{PeerID: twice.id, At: now.Add(-time.Minute)},
		sessions.Handshake{PeerID: uuid.Nil, At: now},
		sessions.Handshake{PeerID: recent.id},
	)
	if opened != 3 {
		t.Fatalf("opened %d, want 3", opened)
	}
	for _, tc := range []struct {
		name string
		p    peer
		at   *time.Time
	}{
		{"9 minutes old", recent, new(now.Add(-9 * time.Minute))},
		{"11 minutes old", stale, nil},
		{"90 s ahead", skewed, new(now.Add(90 * time.Second))},
		{"3 minutes ahead", future, nil},
		{"latest of two", twice, new(now.Add(-time.Minute))},
	} {
		list := f.sessions(sessions.Filter{PeerID: tc.p.id})
		switch {
		case tc.at == nil && len(list) != 0:
			t.Errorf("%s: session opened: %+v", tc.name, list[0])
		case tc.at != nil && len(list) != 1:
			t.Errorf("%s: %d sessions", tc.name, len(list))
		case tc.at != nil:
			s := list[0]
			if !s.StartedAt.Equal(*tc.at) || !s.LastHandshakeAt.Equal(*tc.at) || s.EndedAt != nil ||
				s.UserID != u || s.DeviceID != tc.p.device || s.NodeID != n.id {
				t.Errorf("%s: %+v", tc.name, s)
			}
		}
	}
	for reason, want := range map[string]float64{"invalid": 2, "stale": 1, "future": 1, "foreign_peer": 0} {
		if got := f.metric("routevpn_vpn_handshakes_ignored_total", reason); got != want {
			t.Errorf("ignored{%s} = %v, want %v", reason, got, want)
		}
	}
	if got := f.metric("routevpn_vpn_sessions_opened_total", ""); got != 3 {
		t.Errorf("opened_total = %v", got)
	}
}

// An open session's last handshake only moves forward; reports never open
// a second session for the same peer.
func TestObserveKeepsLatestHandshake(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	p := f.peer(n, f.user(), "active")
	now := f.now()
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: now.Add(-time.Minute)}) != 1 {
		t.Fatal("not opened")
	}
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: now.Add(-5 * time.Minute)}) != 0 {
		t.Fatal("an older handshake opened a session")
	}
	if s := f.sessions(sessions.Filter{PeerID: p.id}); len(s) != 1 || !s[0].LastHandshakeAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("older handshake moved the session back: %+v", s[0])
	}
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: now}) != 0 {
		t.Fatal("a newer handshake opened a second session")
	}
	s := f.sessions(sessions.Filter{PeerID: p.id})
	if len(s) != 1 || !s[0].LastHandshakeAt.Equal(now) || !s[0].StartedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("session: %+v", s)
	}
}

// Only live (provisioning or active) peers of the reporting node count.
func TestObserveTrustsOnlyLivePeersOfTheNode(t *testing.T) {
	f := newFixture(t)
	a, b := f.node("sg-1", "10.66.0.0/24"), f.node("sg-2", "10.67.0.0/24")
	u := f.user()
	provisioning, revoking, revoked, onB := f.peer(a, u, "provisioning"), f.peer(a, u, "revoking"), f.peer(a, u, "revoked"),
		f.peer(b, u, "active")
	now := f.now()
	if n := f.observe(a,
		sessions.Handshake{PeerID: provisioning.id, At: now},
		sessions.Handshake{PeerID: revoking.id, At: now},
		sessions.Handshake{PeerID: revoked.id, At: now},
		sessions.Handshake{PeerID: onB.id, At: now},
		sessions.Handshake{PeerID: uuid.New(), At: now},
	); n != 1 {
		t.Fatalf("opened %d, want 1 (the provisioning peer)", n)
	}
	if got := f.metric("routevpn_vpn_handshakes_ignored_total", "foreign_peer"); got != 4 {
		t.Fatalf("foreign_peer = %v", got)
	}
	for _, p := range []peer{revoking, revoked, onB} {
		if s := f.sessions(sessions.Filter{PeerID: p.id}); len(s) != 0 {
			t.Fatalf("untrusted handshake opened %+v", s[0])
		}
	}
	// Node A's report did not touch the device of B's peer either.
	var seen *time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT last_seen_at FROM devices WHERE id = $1`, onB.device).Scan(&seen); err != nil || seen != nil {
		t.Fatalf("foreign device last seen: %v %v", seen, err)
	}
	if n := f.observe(b, sessions.Handshake{PeerID: onB.id, At: now}); n != 1 {
		t.Fatalf("own node: opened %d", n)
	}
}

// A handshake already covered by a closed session (a redelivered report
// after a revocation) does not open a new one; a later handshake does.
func TestClosedSessionIsNotReopenedByOldHandshakes(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	p := f.peer(n, f.user(), "active")
	now := f.now()
	at := now.Add(-2 * time.Minute)
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: at}) != 1 {
		t.Fatal("not opened")
	}
	if err := sessions.CloseForPeer(f.ctx, f.pool, p.id); err != nil {
		t.Fatal(err)
	}
	for _, old := range []time.Time{at, at.Add(-30 * time.Second)} {
		if f.observe(n, sessions.Handshake{PeerID: p.id, At: old}) != 0 {
			t.Fatalf("handshake at %v reopened the session", old)
		}
	}
	if open := f.sessions(sessions.Filter{PeerID: p.id, OpenOnly: true}); len(open) != 0 {
		t.Fatalf("open: %+v", open)
	}
	if got := f.metric("routevpn_vpn_handshakes_ignored_total", "stale"); got != 2 {
		t.Fatalf("stale = %v", got)
	}
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: f.now()}) != 1 {
		t.Fatal("a new handshake opened no session")
	}
	if all := f.sessions(sessions.Filter{PeerID: p.id}); len(all) != 2 {
		t.Fatalf("sessions: %d", len(all))
	}
}

// CloseForPeer ends only the peer's open session, never before its last
// handshake (a node clock ahead of the database), and is idempotent.
func TestCloseForPeer(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	u := f.user()
	ahead, behind, other := f.peer(n, u, "active"), f.peer(n, u, "active"), f.peer(n, u, "active")
	now := f.now()
	f.observe(n,
		sessions.Handshake{PeerID: ahead.id, At: now.Add(90 * time.Second)},
		sessions.Handshake{PeerID: behind.id, At: now.Add(-time.Minute)},
		sessions.Handshake{PeerID: other.id, At: now})
	for _, p := range []peer{ahead, behind} {
		if err := sessions.CloseForPeer(f.ctx, f.pool, p.id); err != nil {
			t.Fatal(err)
		}
	}
	after := f.now()
	a := f.sessions(sessions.Filter{PeerID: ahead.id})[0]
	if a.EndedAt == nil || !a.EndedAt.Equal(a.LastHandshakeAt) || *a.EndReason != sessions.EndPeerRevoked {
		t.Fatalf("ahead: %+v", a)
	}
	b := f.sessions(sessions.Filter{PeerID: behind.id})[0]
	if b.EndedAt == nil || b.EndedAt.Before(now) || b.EndedAt.After(after) || *b.EndReason != sessions.EndPeerRevoked {
		t.Fatalf("behind: ended %v, want between %v and %v", b.EndedAt, now, after)
	}
	if o := f.sessions(sessions.Filter{PeerID: other.id}); o[0].EndedAt != nil {
		t.Fatalf("another peer's session closed: %+v", o[0])
	}
	// Again, and for a peer without sessions: nothing changes.
	if err := sessions.CloseForPeer(f.ctx, f.pool, behind.id); err != nil {
		t.Fatal(err)
	}
	if err := sessions.CloseForPeer(f.ctx, f.pool, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if b2 := f.sessions(sessions.Filter{PeerID: behind.id})[0]; !b2.EndedAt.Equal(*b.EndedAt) {
		t.Fatalf("closed session changed: %v → %v", b.EndedAt, b2.EndedAt)
	}
}

// The sweep closes sessions silent for more than Timeout, at their last
// handshake, and leaves everything else alone; the gauge counts what is
// still open.
func TestSweepTimeoutBoundary(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	u := f.user()
	// ended nil: still open.
	insert := func(p peer, last string, ended, reason *string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason)
			VALUES ($1, $2, $3, $4, now() - interval '2 days', now() - $5::interval, now() - $6::interval, $7) RETURNING id`,
			p.id, p.user, p.device, n.id, last, ended, reason).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	revoked := sessions.EndPeerRevoked
	inside := f.peer(n, u, "active")
	outside := f.peer(n, u, "active")
	fresh := f.peer(n, u, "active")
	closed := f.peer(n, u, "active")
	insideID := insert(inside, "9 minutes 50 seconds", nil, nil)
	outsideID := insert(outside, "10 minutes 10 seconds", nil, nil)
	insert(fresh, "0 seconds", nil, nil)
	day := "1 day"
	closedID := insert(closed, day, &day, &revoked)

	closedN, err := f.svc.Sweep(f.ctx)
	if err != nil || closedN != 1 {
		t.Fatalf("sweep: %d %v", closedN, err)
	}
	byID := map[uuid.UUID]*sessions.Session{}
	for _, s := range f.sessions(sessions.Filter{}) {
		byID[s.ID] = s
	}
	if s := byID[outsideID]; s.EndedAt == nil || !s.EndedAt.Equal(s.LastHandshakeAt) || *s.EndReason != sessions.EndTimeout {
		t.Fatalf("silent for 10m10s: %+v", s)
	}
	if s := byID[insideID]; s.EndedAt != nil || s.StatusAt(f.now()) != sessions.StatusIdle {
		t.Fatalf("silent for 9m50s: %+v", s)
	}
	if s := byID[closedID]; *s.EndReason != sessions.EndPeerRevoked {
		t.Fatalf("closed session rewritten: %+v", s)
	}
	if got := f.metric("routevpn_vpn_sessions_open", ""); got != 2 {
		t.Fatalf("open gauge = %v, want 2", got)
	}
	if again, err := f.svc.Sweep(f.ctx); err != nil || again != 0 {
		t.Fatalf("second sweep: %d %v", again, err)
	}
	// The periodic task runs the same sweep.
	if err := f.svc.SweepTask().Run(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// A report never moves a device's last-seen time backwards.
func TestDeviceLastSeenNeverMovesBackwards(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	u := f.user()
	seenLater, neverSeen := f.peer(n, u, "active"), f.peer(n, u, "active")
	var later time.Time
	if err := f.pool.QueryRow(f.ctx, `UPDATE devices SET last_seen_at = now() WHERE id = $1 RETURNING last_seen_at`, seenLater.device).
		Scan(&later); err != nil {
		t.Fatal(err)
	}
	at := later.Add(-time.Minute)
	f.observe(n, sessions.Handshake{PeerID: seenLater.id, At: at}, sessions.Handshake{PeerID: neverSeen.id, At: at})
	for _, tc := range []struct {
		p    peer
		want time.Time
	}{{seenLater, later}, {neverSeen, at}} {
		var got *time.Time
		if err := f.pool.QueryRow(f.ctx, `SELECT last_seen_at FROM devices WHERE id = $1`, tc.p.device).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got == nil || !got.Equal(tc.want) {
			t.Errorf("device %s: last seen %v, want %v", tc.p.device, got, tc.want)
		}
	}
}

func TestListFilters(t *testing.T) {
	f := newFixture(t)
	a, b := f.node("sg-1", "10.66.0.0/24"), f.node("sg-2", "10.67.0.0/24")
	u1, u2 := f.user(), f.user()
	pA1, pB1, pA2 := f.peer(a, u1, "active"), f.peer(b, u1, "active"), f.peer(a, u2, "active")
	insert := func(p peer, n node, started string, ended bool) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason)
			VALUES ($1, $2, $3, $4, now() - $5::interval, now() - $5::interval,
				CASE WHEN $6 THEN now() - $5::interval END, CASE WHEN $6 THEN 'timeout' END) RETURNING id`,
			p.id, p.user, p.device, n.id, started, ended).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	oldA1 := insert(pA1, a, "3 hours", true)
	openA1 := insert(pA1, a, "1 hour", false)
	openB1 := insert(pB1, b, "2 hours", false)
	openA2 := insert(pA2, a, "30 minutes", false)

	ids := func(list []*sessions.Session) string {
		out := ""
		for _, s := range list {
			out += s.ID.String()[:8] + " "
		}
		return out
	}
	want := func(list ...uuid.UUID) string {
		out := ""
		for _, id := range list {
			out += id.String()[:8] + " "
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		filter sessions.Filter
		want   string
	}{
		{"all, newest first", sessions.Filter{}, want(openA2, openA1, openB1, oldA1)},
		{"user", sessions.Filter{UserID: u1}, want(openA1, openB1, oldA1)},
		{"node", sessions.Filter{NodeID: a.id}, want(openA2, openA1, oldA1)},
		{"device", sessions.Filter{DeviceID: pB1.device}, want(openB1)},
		{"peer", sessions.Filter{PeerID: pA1.id}, want(openA1, oldA1)},
		{"peer, open only", sessions.Filter{PeerID: pA1.id, OpenOnly: true}, want(openA1)},
		{"user and node", sessions.Filter{UserID: u1, NodeID: b.id}, want(openB1)},
		{"limit", sessions.Filter{Limit: 2}, want(openA2, openA1)},
		{"limit above the maximum", sessions.Filter{Limit: sessions.MaxListed + 1}, want(openA2, openA1, openB1, oldA1)},
		{"unknown user", sessions.Filter{UserID: uuid.New()}, ""},
	} {
		list := f.sessions(tc.filter)
		if got := ids(list); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
		if list == nil {
			t.Errorf("%s: nil list", tc.name)
		}
	}
}
