package auth

import (
	"context"
	"net/netip"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// Integration tests of the session location (ADR-0049 §3). They skip
// without ROUTEVPN_TEST_DATABASE_URL.

// ctxAt is a request from ip with the origin the API's middleware would
// resolve: through a node when via, else the given country and city.
func ctxAt(ip, country, city string, via bool) context.Context {
	a := netip.MustParseAddr(ip)
	ctx := reqctx.WithUserAgent(reqctx.WithClientIP(context.Background(), a), "auth-test/1.0")
	if via {
		return origin.With(ctx, origin.Origin{IP: a, ViaNode: true})
	}
	return origin.With(ctx, origin.Origin{IP: a, Country: country, City: city})
}

func (e *env) session(userID, id uuid.UUID) Session {
	e.t.Helper()
	list, err := Repository{}.ListActiveSessions(context.Background(), e.pool, userID)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, s := range list {
		if s.ID == id {
			return s
		}
	}
	e.t.Fatalf("session %s not listed", id)
	return Session{}
}

// idle makes the session's last activity older than touchSession's
// five-minute throttle.
func (e *env) idle(id uuid.UUID) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), `UPDATE user_sessions SET last_seen_at = now() - interval '6 minutes' WHERE id = $1`, id); err != nil {
		e.t.Fatal(err)
	}
}

func TestSessionLocation(t *testing.T) {
	e := newEnv(t)
	uid := e.activeUser("mia@example.com")

	res, err := e.svc.Login(ctxAt("192.0.2.33", "BD", "Dhaka", false), "mia@example.com", goodPassword)
	if err != nil || res.Tokens == nil {
		t.Fatalf("login: %v", err)
	}
	pair := res.Tokens
	s := e.session(uid, pair.SessionID)
	if s.IP != "192.0.2.33" || s.Country != "BD" || s.City != "Dhaka" || s.LastIP != "192.0.2.33" || s.LastCountry != "BD" ||
		s.LastCity != "Dhaka" || s.LastLocationAt == nil {
		t.Fatalf("after sign-in: %+v", s)
	}
	signedIn := *s.LastLocationAt

	// Through a node: the address changes, the location is kept.
	e.idle(pair.SessionID)
	if _, err := e.svc.Authenticate(ctxAt("198.51.100.20", "", "", true), pair.AccessToken); err != nil {
		t.Fatal(err)
	}
	s = e.session(uid, pair.SessionID)
	if s.LastIP != "198.51.100.20" || s.LastCountry != "BD" || s.LastCity != "Dhaka" || !s.LastLocationAt.Equal(signedIn) {
		t.Fatalf("after a request through a node: %+v", s)
	}

	// Within five minutes nothing is written, wherever the request is from.
	if _, err := e.svc.Authenticate(ctxAt("203.0.113.50", "IN", "Mumbai", false), pair.AccessToken); err != nil {
		t.Fatal(err)
	}
	if s = e.session(uid, pair.SessionID); s.LastIP != "198.51.100.20" || s.LastCountry != "BD" {
		t.Fatalf("throttled touch wrote: %+v", s)
	}

	// From elsewhere, after the throttle: the latest location follows, the
	// sign-in location stays. A country without a city clears the city.
	e.idle(pair.SessionID)
	if _, err := e.svc.Authenticate(ctxAt("203.0.113.50", "IN", "", false), pair.AccessToken); err != nil {
		t.Fatal(err)
	}
	s = e.session(uid, pair.SessionID)
	if s.LastIP != "203.0.113.50" || s.LastCountry != "IN" || s.LastCity != "" || !s.LastLocationAt.After(signedIn) ||
		s.Country != "BD" || s.City != "Dhaka" || s.IP != "192.0.2.33" {
		t.Fatalf("after a request from elsewhere: %+v", s)
	}

	// A refresh records the origin the same way.
	e.idle(pair.SessionID)
	next, err := e.svc.Refresh(ctxAt("2001:db8::7", "SG", "Singapore", false), pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if s = e.session(uid, next.SessionID); s.LastIP != "2001:db8::7" || s.LastCountry != "SG" || s.LastCity != "Singapore" {
		t.Fatalf("after a refresh: %+v", s)
	}

	// A request without a known address keeps the last one.
	e.idle(pair.SessionID)
	if _, err := e.svc.Authenticate(context.Background(), pair.AccessToken); err != nil {
		t.Fatal(err)
	}
	if s = e.session(uid, pair.SessionID); s.LastIP != "2001:db8::7" || s.LastCountry != "SG" {
		t.Fatalf("after a request without an origin: %+v", s)
	}

	// A sign-in through a node records the address and no location.
	via, err := e.svc.Login(ctxAt("198.51.100.20", "", "", true), "mia@example.com", goodPassword)
	if err != nil || via.Tokens == nil {
		t.Fatalf("login through a node: %v", err)
	}
	s = e.session(uid, via.Tokens.SessionID)
	if s.IP != "198.51.100.20" || s.Country != "" || s.City != "" || s.LastIP != "198.51.100.20" || s.LastCountry != "" ||
		s.LastLocationAt != nil {
		t.Fatalf("sign-in through a node: %+v", s)
	}

	// Deleting the account erases the recorded locations and latest
	// addresses of every session, inside the deletion; the sign-in address
	// and user agent stay as before ADR-0049. Another account's stay.
	other := e.activeUser("noor@example.com")
	if res, err := e.svc.Login(ctxAt("192.0.2.40", "BD", "Sylhet", false), "noor@example.com", goodPassword); err != nil || res.Tokens == nil {
		t.Fatalf("other login: %v", err)
	}
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		return e.users.DeleteAccount(ctx, tx, uid, audit.User(uid, "users.self_deleted").Target("user", uid.String()))
	}); err != nil {
		t.Fatal(err)
	}
	var total, located, kept int
	if err := e.pool.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE country IS NOT NULL OR city IS NOT NULL OR last_ip IS NOT NULL OR last_country IS NOT NULL
			OR last_city IS NOT NULL OR last_location_at IS NOT NULL),
		count(*) FILTER (WHERE ip IS NOT NULL AND user_agent IS NOT NULL AND revoked_reason = 'account_deleted')
		FROM user_sessions WHERE user_id = $1`, uid).Scan(&total, &located, &kept); err != nil {
		t.Fatal(err)
	}
	if total < 2 || located != 0 || kept != total {
		t.Fatalf("after deletion: %d sessions, %d with a location, %d revoked with ip and user agent", total, located, kept)
	}
	var otherLocated int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM user_sessions WHERE user_id = $1 AND country = 'BD' AND last_ip IS NOT NULL`,
		other).Scan(&otherLocated); err != nil || otherLocated != 1 {
		t.Fatalf("other account's session: %d %v", otherLocated, err)
	}
}
