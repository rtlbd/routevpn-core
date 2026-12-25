package vpn_test

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// Where VPN connections come from, as staff and customers see it
// (ADR-0058 §6). They skip without ROUTEVPN_TEST_DATABASE_URL.

// session gives the account a device named "Phone" with an open session
// from 203.0.113.24 (BD) now and 198.51.100.77 (SG) at its start.
func (f *fixture) session(user uuid.UUID) (device uuid.UUID) {
	f.t.Helper()
	var node uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000) RETURNING id`, uuid.NewString()[:8]).Scan(&node); err != nil {
		f.t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'Phone', 'android') RETURNING id`, user).
		Scan(&device); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `
		WITH pool AS (INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.71.0.0/24') RETURNING id),
		     key AS (INSERT INTO device_keys (device_id, public_key) VALUES ($3, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id),
		     peer AS (INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, activated_at)
		              SELECT $2, $3, key.id, $1, pool.id, '10.71.0.2/32', 'active', now() FROM pool, key RETURNING id)
		INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, first_ip, first_country, last_ip, last_country)
		SELECT id, $2, $3, $1, now(), now(), '198.51.100.77', 'SG', '203.0.113.24', 'BD' FROM peer`, node, user, device); err != nil {
		f.t.Fatal(err)
	}
	return device
}

func shown(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

func TestAdminSessionsVisibility(t *testing.T) {
	f := newFixture(t)
	cust, _ := f.customer(false)
	support, adm := f.staff(admin.RoleSupport), f.staff(admin.RoleAdmin)
	for _, p := range []*authctx.Principal{cust, support, adm, f.boss} {
		f.session(p.UserID)
	}
	email := map[uuid.UUID]string{}
	for _, p := range []*authctx.Principal{cust, support, adm, f.boss} {
		u, err := users.GetByID(f.ctx, f.pool, p.UserID)
		if err != nil {
			t.Fatal(err)
		}
		email[p.UserID] = u.Email
	}
	// as is p with only these permissions.
	as := func(p *authctx.Principal, perms ...authctx.Permission) *authctx.Principal {
		return &authctx.Principal{UserID: p.UserID, Permissions: perms}
	}
	const all, none = "203.0.113.24/BD 198.51.100.77/SG", "-/- -/-"
	origin := func(s *sessions.AdminSession) string {
		return shown(s.LastIP) + "/" + shown(s.LastCountry) + " " + shown(s.FirstIP) + "/" + shown(s.FirstCountry)
	}
	for _, tc := range []struct {
		name          string
		actor         *authctx.Principal
		emails, names bool
		// sees are the accounts whose addresses are shown.
		sees []*authctx.Principal
	}{
		{"superadmin", f.boss, true, true, []*authctx.Principal{cust, support, adm, f.boss}},
		{"admin", adm, true, true, []*authctx.Principal{cust, support, adm}},
		{"support", support, true, true, []*authctx.Principal{cust, support}},
		{"without users:read", as(support, vpn.PermPeersRead, devices.PermRead), false, true, []*authctx.Principal{cust, support}},
		{"without devices:read", as(support, vpn.PermPeersRead, users.PermUsersRead), true, false, nil},
		{"peers:read only", as(f.boss, vpn.PermPeersRead), false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list, err := f.svc.AdminSessions(f.ctx, tc.actor, sessions.Filter{})
			if err != nil || len(list) != 4 {
				t.Fatalf("%d sessions, %v", len(list), err)
			}
			for _, s := range list {
				want := none
				for _, p := range tc.sees {
					if p.UserID == s.UserID {
						want = all
					}
				}
				if got := origin(s); got != want {
					t.Errorf("%s: %s, want %s", email[s.UserID], got, want)
				}
				if s.UserKind != sessions.UserKindEmail || (s.UserEmail != nil) != tc.emails || tc.emails && *s.UserEmail != email[s.UserID] {
					t.Errorf("account: %s %s", s.UserKind, shown(s.UserEmail))
				}
				if (s.DeviceName != nil) != tc.names || tc.names && *s.DeviceName != "Phone" {
					t.Errorf("device name: %s", shown(s.DeviceName))
				}
			}
		})
	}

	// The e-mail filter needs users:read, the list peers:read.
	byEmail := sessions.Filter{Email: email[cust.UserID][:12]}
	if list, err := f.svc.AdminSessions(f.ctx, support, byEmail); err != nil || len(list) != 1 || list[0].UserID != cust.UserID {
		t.Fatalf("by e-mail: %d %v", len(list), err)
	}
	for _, actor := range []*authctx.Principal{as(support, vpn.PermPeersRead, devices.PermRead), cust, f.staff(admin.RoleReseller)} {
		if list, err := f.svc.AdminSessions(f.ctx, actor, byEmail); !errors.Is(err, vpn.ErrForbidden) || list != nil {
			t.Fatalf("by e-mail without users:read: %d %v", len(list), err)
		}
	}
	for _, actor := range []*authctx.Principal{cust, f.staff(admin.RoleReseller), as(f.boss, users.PermUsersRead, devices.PermRead)} {
		if _, err := f.svc.AdminSessions(f.ctx, actor, sessions.Filter{}); !errors.Is(err, vpn.ErrForbidden) {
			t.Fatalf("without peers:read: %v", err)
		}
	}
	// A customer sees their own, whole.
	own, err := f.svc.Sessions(f.ctx, cust)
	if err != nil || len(own) != 1 || own[0].UserID != cust.UserID || shown(own[0].LastIP) != "203.0.113.24" || shown(own[0].FirstCountry) != "SG" {
		t.Fatalf("own sessions: %+v %v", own, err)
	}
}

// The session list resolves the privilege hierarchy of a whole page in a
// query of its own (accountsAbove), the device views ask
// users.Service.CheckRead per account. Whoever reads whomever, both must
// show an address or both hide it (ADR-0058 §6).
func TestSessionsAndDevicesHideTheSameOrigins(t *testing.T) {
	f := newFixture(t)
	cust, _ := f.customer(false)
	owners := map[string]*authctx.Principal{"customer": cust, "support": f.staff(admin.RoleSupport), "reseller": f.staff(admin.RoleReseller),
		"admin": f.staff(admin.RoleAdmin), "superadmin": f.boss}
	device := map[string]uuid.UUID{}
	for name, p := range owners {
		device[name] = f.session(p.UserID)
	}
	actors := map[string]*authctx.Principal{"support": owners["support"], "admin": owners["admin"], "superadmin": f.boss,
		// Holds what the views need, but nothing of what other staff hold.
		"two permissions": {UserID: f.staff(admin.RoleCustomer).UserID, Permissions: []authctx.Permission{vpn.PermPeersRead, devices.PermRead}}}
	shownTo, hiddenFrom := 0, 0
	for who, actor := range actors {
		list, err := f.svc.AdminSessions(f.ctx, actor, sessions.Filter{})
		if err != nil || len(list) != len(owners) {
			t.Fatalf("%s: %d sessions, %v", who, len(list), err)
		}
		visible := map[uuid.UUID]bool{}
		for _, s := range list {
			visible[s.DeviceID] = s.LastIP != nil
			if (s.FirstIP != nil) != visible[s.DeviceID] || (s.LastCountry != nil) != visible[s.DeviceID] || (s.FirstCountry != nil) != visible[s.DeviceID] {
				t.Errorf("%s: a session half hidden: %+v", who, s.Session)
			}
		}
		for whose, id := range device {
			d, err := f.devs.AdminGet(f.ctx, actor, id)
			if err != nil {
				t.Fatal(err)
			}
			if (d.VPNIP != nil) != visible[id] {
				t.Errorf("%s reads %s: device shows it %t, session shows it %t", who, whose, d.VPNIP != nil, visible[id])
			}
			if visible[id] {
				shownTo++
			} else {
				hiddenFrom++
			}
		}
	}
	if shownTo < 5 || hiddenFrom < 5 {
		t.Fatalf("%d shown, %d hidden: the test compares too little", shownTo, hiddenFrom)
	}
}

type everywhere string

func (c everywhere) Country(netip.Addr) string { return string(c) }

// Deleting an account through the users service, with its lifecycle hooks:
// the peer stays on its node until the revocation job runs, and a handshake
// it reports meanwhile brings no address back.
func TestLateHandshakeAfterAccountDeletion(t *testing.T) {
	f := newFixture(t)
	cust, _ := f.customer(false)
	device := f.session(cust.UserID)
	svc, err := sessions.NewService(f.pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.WithCountries(everywhere("BD"))
	before := f.sessionsOf(cust.UserID)[0]
	if before.LastIP == nil {
		t.Fatal("no address to erase")
	}
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		return f.usersv.DeleteAccount(f.ctx, tx, cust.UserID, audit.User(cust.UserID, "users.self_deleted").Target("user", cust.UserID.String()))
	}); err != nil {
		t.Fatal(err)
	}
	at := before.LastHandshakeAt.Add(time.Second)
	if _, err := svc.Observe(f.ctx, before.NodeID, []sessions.Handshake{{PeerID: before.PeerID, At: at, IP: netip.MustParseAddr("192.0.2.9")}}); err != nil {
		t.Fatal(err)
	}
	after := f.sessionsOf(cust.UserID)[0]
	if !after.LastHandshakeAt.Equal(at) {
		t.Fatal("the late handshake did not count")
	}
	if after.FirstIP != nil || after.FirstCountry != nil || after.LastIP != nil || after.LastCountry != nil {
		t.Fatalf("a deleted account has the address %s", shown(after.LastIP))
	}
	if d, err := f.devs.AdminGet(f.ctx, f.boss, device); err != nil || d.VPNIP != nil || d.VPNSeenAt != nil {
		t.Fatalf("device: %+v %v", d, err)
	}
	list, err := f.svc.AdminSessions(f.ctx, f.boss, sessions.Filter{UserID: cust.UserID})
	if err != nil || len(list) != 1 || list[0].UserKind != sessions.UserKindDeleted || list[0].UserEmail != nil {
		t.Fatalf("a deleted account's session: %+v %v", list, err)
	}
}

func (f *fixture) sessionsOf(user uuid.UUID) []*sessions.Session {
	f.t.Helper()
	list, err := sessions.List(f.ctx, f.pool, sessions.Filter{UserID: user})
	if err != nil || len(list) == 0 {
		f.t.Fatalf("%d sessions, %v", len(list), err)
	}
	return list
}
