package sessions_test

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Integration tests of where a VPN connection comes from (ADR-0058).

// countries is the test's country list.
type countries map[string]string

func (c countries) Country(a netip.Addr) string { return c[a.String()] }

const (
	home   = "203.0.113.24"
	mobile = "198.51.100.77"
	six    = "2001:db8::7"
	nobody = "192.0.2.1" // in no country
)

func newOriginFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.svc.WithCountries(countries{home: "BD", mobile: "SG", six: "DE", "192.0.2.66": "xx"})
	return f
}

func from(p peer, at time.Time, ip string) sessions.Handshake {
	h := sessions.Handshake{PeerID: p.id, At: at}
	if ip != "" {
		h.IP = netip.MustParseAddr(ip)
	}
	return h
}

func str(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// origin is the peer's only session's addresses: "first/country last/country".
func (f *fixture) origin(p peer) string {
	f.t.Helper()
	list := f.sessions(sessions.Filter{PeerID: p.id})
	if len(list) != 1 {
		f.t.Fatalf("%d sessions, want 1", len(list))
	}
	s := list[0]
	return str(s.FirstIP) + "/" + str(s.FirstCountry) + " " + str(s.LastIP) + "/" + str(s.LastCountry)
}

func TestObserveOrigin(t *testing.T) {
	f := newOriginFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	u := f.user()
	now := f.now()
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	type step struct {
		at time.Time
		ip string
	}
	for _, tc := range []struct {
		name    string
		reports [][]step
		want    string
	}{
		{"never reported", [][]step{{{ago(3), ""}}, {{ago(2), ""}}}, "-/- -/-"},
		{"one address", [][]step{{{ago(3), home}}}, "203.0.113.24/BD 203.0.113.24/BD"},
		{"IPv6", [][]step{{{ago(3), six}}}, "2001:db8::7/DE 2001:db8::7/DE"},
		{"unknown country", [][]step{{{ago(3), nobody}}}, "192.0.2.1/- 192.0.2.1/-"},
		{"a bad country is unknown", [][]step{{{ago(3), "192.0.2.66"}}}, "192.0.2.66/- 192.0.2.66/-"},
		{"another network", [][]step{{{ago(3), home}}, {{ago(2), mobile}}}, "203.0.113.24/BD 198.51.100.77/SG"},
		{"another network of no country", [][]step{{{ago(3), home}}, {{ago(2), nobody}}}, "203.0.113.24/BD 192.0.2.1/-"},
		{"there and back", [][]step{{{ago(4), home}}, {{ago(3), mobile}}, {{ago(2), home}}}, "203.0.113.24/BD 203.0.113.24/BD"},
		{"empty never replaces", [][]step{{{ago(3), home}}, {{ago(2), ""}}}, "203.0.113.24/BD 203.0.113.24/BD"},
		{"reported later", [][]step{{{ago(3), ""}}, {{ago(2), home}}, {{ago(1), mobile}}}, "203.0.113.24/BD 198.51.100.77/SG"},
		{"older never replaces", [][]step{{{ago(2), home}}, {{ago(3), mobile}}}, "203.0.113.24/BD 203.0.113.24/BD"},
		{"older fills in when there is none", [][]step{{{ago(2), ""}}, {{ago(3), mobile}}}, "198.51.100.77/SG 198.51.100.77/SG"},
		{"same handshake, moved since", [][]step{{{ago(2), home}}, {{ago(2), mobile}}}, "203.0.113.24/BD 198.51.100.77/SG"},
		{"delivered twice", [][]step{{{ago(2), home}}, {{ago(2), home}}}, "203.0.113.24/BD 203.0.113.24/BD"},
		{"repeated in a report, newest first", [][]step{{{ago(1), mobile}, {ago(2), home}}}, "198.51.100.77/SG 198.51.100.77/SG"},
		{"repeated, the newest without", [][]step{{{ago(2), home}, {ago(1), ""}}}, "203.0.113.24/BD 203.0.113.24/BD"},
		// The repeated address is older than what is stored, though the
		// report's newest handshake is not.
		{"repeated, an address older than the stored one", [][]step{{{ago(2), home}}, {{ago(3), mobile}, {ago(1), ""}}},
			"203.0.113.24/BD 203.0.113.24/BD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := f.peer(n, u, "active")
			var latest time.Time
			for _, r := range tc.reports {
				hs := make([]sessions.Handshake, len(r))
				for i, s := range r {
					hs[i] = from(p, s.at, s.ip)
					if s.at.After(latest) {
						latest = s.at
					}
				}
				f.observe(n, hs...)
			}
			if got := f.origin(p); got != tc.want {
				t.Fatalf("%s, want %s", got, tc.want)
			}
			if s := f.sessions(sessions.Filter{PeerID: p.id})[0]; !s.LastHandshakeAt.Equal(latest) {
				t.Fatalf("latest handshake %v, want %v", s.LastHandshakeAt, latest)
			}
		})
	}
}

// A stored country is not changed by a later list while the address stays
// the same (ADR-0058 §4), and a service without a list stores none.
func TestObserveCountryIsKept(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	p, q := f.peer(n, f.user(), "active"), f.peer(n, f.user(), "active")
	now := f.now()
	f.observe(n, from(q, now.Add(-3*time.Minute), home))
	f.svc.WithCountries(countries{home: "BD"})
	f.observe(n, from(p, now.Add(-2*time.Minute), home))
	f.svc.WithCountries(countries{home: "IN"})
	f.observe(n, from(p, now.Add(-time.Minute), home), from(q, now, home))
	if got := f.origin(p); got != "203.0.113.24/BD 203.0.113.24/BD" {
		t.Fatal(got)
	}
	if got := f.origin(q); got != "203.0.113.24/- 203.0.113.24/-" {
		t.Fatal(got)
	}
}

// A new session starts with its own address: neither the previous
// session's, nor one that came with a handshake that session covers.
func TestNewSessionHasItsOwnOrigin(t *testing.T) {
	f := newOriginFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	p := f.peer(n, f.user(), "active")
	now := f.now()
	f.observe(n, from(p, now.Add(-3*time.Minute), home))
	if err := sessions.CloseForPeer(f.ctx, f.pool, p.id); err != nil {
		t.Fatal(err)
	}
	if f.observe(n, from(p, now.Add(-3*time.Minute), mobile), from(p, now.Add(-time.Minute), "")) != 1 {
		t.Fatal("no new session")
	}
	open := f.sessions(sessions.Filter{PeerID: p.id, OpenOnly: true})
	if len(open) != 1 || open[0].FirstIP != nil || open[0].LastIP != nil {
		t.Fatalf("the new session took a covered handshake's address: %+v", open)
	}
	f.observe(n, from(p, now, mobile))
	list := f.sessions(sessions.Filter{PeerID: p.id})
	if len(list) != 2 || str(list[0].FirstIP) != mobile || str(list[1].LastIP) != home {
		t.Fatalf("sessions: %+v", list)
	}
}

// A node reports addresses only for its own live peers.
func TestObserveOriginOfForeignPeers(t *testing.T) {
	f := newOriginFixture(t)
	a, b := f.node("sg-1", "10.66.0.0/24"), f.node("sg-2", "10.67.0.0/24")
	onB := f.peer(b, f.user(), "active")
	now := f.now()
	f.observe(b, from(onB, now.Add(-time.Minute), home))
	f.observe(a, from(onB, now, mobile))
	if got := f.origin(onB); got != "203.0.113.24/BD 203.0.113.24/BD" {
		t.Fatalf("another node changed the address: %s", got)
	}
}

// deleteUser marks the account deleted in tx, in the order of
// users.Service.DeleteAccount: the user row first, then the sessions.
func (f *fixture) deleteUser(tx pgx.Tx, id uuid.UUID) {
	f.t.Helper()
	if _, err := users.GetByIDForUpdate(f.ctx, tx, id); err != nil {
		f.t.Fatal(err)
	}
	if err := sessions.EraseOrigin(f.ctx, tx, id); err != nil {
		f.t.Fatal(err)
	}
	if err := users.Anonymise(f.ctx, tx, id); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) addresses(user uuid.UUID) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM vpn_sessions WHERE user_id = $1 AND
		(first_ip IS NOT NULL OR first_country IS NOT NULL OR last_ip IS NOT NULL OR last_country IS NOT NULL)`, user).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// Deleting an account erases the addresses of its open and ended sessions,
// and only its own; handshakes of a peer not yet revoked still count, but
// bring no address back.
func TestOriginAfterAccountDeletion(t *testing.T) {
	f := newOriginFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	gone, other := f.user(), f.user()
	open, ended, silent, kept := f.peer(n, gone, "active"), f.peer(n, gone, "active"), f.peer(n, gone, "active"), f.peer(n, other, "active")
	now := f.now()
	f.observe(n, from(open, now.Add(-3*time.Minute), home), from(ended, now.Add(-3*time.Minute), home), from(kept, now.Add(-3*time.Minute), home))
	if err := sessions.CloseForPeer(f.ctx, f.pool, ended.id); err != nil {
		t.Fatal(err)
	}
	if n := f.addresses(gone); n != 2 {
		t.Fatalf("%d sessions with an address before the deletion", n)
	}
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error { f.deleteUser(tx, gone); return nil }); err != nil {
		t.Fatal(err)
	}
	if n := f.addresses(gone); n != 0 {
		t.Fatalf("%d sessions kept an address", n)
	}
	if f.addresses(other) != 1 {
		t.Fatal("another account's address was erased")
	}
	// Late handshakes: of an open session, and of a peer with none.
	if opened := f.observe(n, from(open, now, mobile), from(silent, now, mobile), from(kept, now, mobile)); opened != 1 {
		t.Fatalf("opened %d, want 1", opened)
	}
	if n := f.addresses(gone); n != 0 {
		t.Fatalf("a late handshake stored %d addresses", n)
	}
	if s := f.sessions(sessions.Filter{PeerID: open.id}); !s[0].LastHandshakeAt.Equal(now) {
		t.Fatal("the late handshake did not count")
	}
	if got := f.origin(kept); got != "203.0.113.24/BD 198.51.100.77/SG" {
		t.Fatal(got)
	}
}

// The deletion and a report of the same account at the same time: whichever
// takes the user row first, no address is left.
func TestOriginDeletionRace(t *testing.T) {
	f := newOriginFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")

	t.Run("the report waits for the deletion", func(t *testing.T) {
		p := f.peer(n, f.user(), "active")
		now := f.now()
		f.observe(n, from(p, now.Add(-time.Minute), home))
		tx, err := f.pool.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(f.ctx) }()
		f.deleteUser(tx, p.user)
		done := make(chan error, 1)
		go func() {
			_, err := f.svc.Observe(f.ctx, n.id, []sessions.Handshake{from(p, now, mobile)})
			done <- err
		}()
		f.waitForLockWaiter(t)
		if err := tx.Commit(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if n := f.addresses(p.user); n != 0 {
			t.Fatalf("%d addresses left", n)
		}
	})

	t.Run("the deletion waits for the report", func(t *testing.T) {
		p, held := f.peer(n, f.user(), "active"), f.peer(n, f.user(), "active")
		if string(p.id[:]) > string(held.id[:]) {
			p, held = held, p // the report handles p first
		}
		now := f.now()
		// The report stores p's address, then waits for the other user.
		block, err := f.pool.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = block.Rollback(f.ctx) }()
		if _, err := block.Exec(f.ctx, lockUser, held.user); err != nil {
			t.Fatal(err)
		}
		reported := make(chan error, 1)
		go func() {
			_, err := f.svc.Observe(f.ctx, n.id, []sessions.Handshake{from(p, now, home), from(held, now, home)})
			reported <- err
		}()
		f.waitForLockWaiter(t)
		deleted := make(chan error, 1)
		go func() {
			deleted <- pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
				if _, err := users.GetByIDForUpdate(f.ctx, tx, p.user); err != nil {
					return err
				}
				if err := sessions.EraseOrigin(f.ctx, tx, p.user); err != nil {
					return err
				}
				return users.Anonymise(f.ctx, tx, p.user)
			})
		}()
		select {
		case err := <-deleted:
			t.Fatalf("the deletion did not wait for the report: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if err := block.Commit(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-reported; err != nil {
			t.Fatal(err)
		}
		if err := <-deleted; err != nil {
			t.Fatal(err)
		}
		if f.addresses(p.user) != 0 || f.addresses(held.user) != 1 {
			t.Fatalf("addresses left: %d and %d", f.addresses(p.user), f.addresses(held.user))
		}
	})
}

// The sweep leaves a session another transaction holds for its next run
// instead of waiting for it while it holds others.
func TestSweepSkipsLockedSessions(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	u := f.user()
	a, b := f.peer(n, u, "active"), f.peer(n, u, "active")
	now := f.now()
	f.observe(n, from(a, now, ""), from(b, now, ""))
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_sessions SET started_at = now() - interval '1 hour', last_handshake_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_sessions WHERE peer_id = $1 FOR UPDATE`, a.id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	if closed, err := f.svc.Sweep(ctx); err != nil || closed != 1 {
		t.Fatalf("closed %d, %v", closed, err)
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if closed, err := f.svc.Sweep(ctx); err != nil || closed != 1 {
		t.Fatalf("next sweep: closed %d, %v", closed, err)
	}
}

// AdminList names the account and the device, and its e-mail filter takes
// the text literally.
func TestAdminList(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	account := func(email string) uuid.UUID {
		t.Helper()
		u, err := users.Create(f.ctx, f.pool, email, "!")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	plain, under, percent, slash, gone := account("anna.b@example.com"), account("a_b@example.com"), account("a%b@example.com"),
		account(`a\b@example.com`), account("gone@example.com")
	var card uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO users (kind, email, password_hash, status, email_verified_at) VALUES ('card', 'a1@card.invalid', '!', 'active', now()) RETURNING id`).
		Scan(&card); err != nil {
		t.Fatal(err)
	}
	now := f.now()
	names := map[uuid.UUID]string{}
	for u, name := range map[uuid.UUID]string{plain: "plain", under: "under", percent: "percent", slash: "slash", gone: "gone", card: "card"} {
		names[u] = name
		f.observe(n, from(f.peer(n, u, "active"), now, home))
	}
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error { f.deleteUser(tx, gone); return nil }); err != nil {
		t.Fatal(err)
	}
	list := func(filter sessions.Filter) map[string]*sessions.AdminSession {
		t.Helper()
		got, err := sessions.AdminList(f.ctx, f.pool, filter)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*sessions.AdminSession{}
		for _, s := range got {
			out[names[s.UserID]] = s
		}
		return out
	}
	all := list(sessions.Filter{})
	if len(all) != 6 {
		t.Fatalf("%d sessions, want 6", len(all))
	}
	for name, want := range map[string]string{"plain": "email anna.b@example.com", "gone": "deleted -", "card": "card -"} {
		if s := all[name]; s.UserKind+" "+str(s.UserEmail) != want || str(s.DeviceName) != "Phone" {
			t.Errorf("%s: %s %s %s", name, s.UserKind, str(s.UserEmail), str(s.DeviceName))
		}
	}
	for filter, want := range map[string][]string{
		"example.com": {"plain", "under", "percent", "slash"},
		"ANNA":        {"plain"},
		"a_b":         {"under"},
		"a%b":         {"percent"},
		`a\b`:         {"slash"},
		"%":           {"percent"},
		"_":           {"under"},
		"invalid":     {}, // card and deleted accounts' placeholders
		"deleted-":    {},
		"gone@":       {},
		"nobody":      {},
	} {
		got := list(sessions.Filter{Email: filter})
		if len(got) != len(want) {
			t.Errorf("email %q: %d sessions, want %v", filter, len(got), want)
		}
		for _, name := range want {
			if got[name] == nil {
				t.Errorf("email %q: %s is missing", filter, name)
			}
		}
	}
	if got := list(sessions.Filter{Email: "example.com", UserID: under}); len(got) != 1 || got["under"] == nil {
		t.Errorf("e-mail and user: %v", got)
	}
	if got := list(sessions.Filter{Limit: 2}); len(got) != 2 {
		t.Errorf("limit 2: %d", len(got))
	}
}

// Neither the sessions metrics nor their labels carry an address or country.
func TestOriginIsNotInMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	if _, err := sessions.NewService(nil, reg); err != nil {
		t.Fatal(err)
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() != "reason" {
					t.Errorf("%s has the label %s", mf.GetName(), l.GetName())
				}
			}
		}
	}
}
