package devices_test

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Integration tests of the connect history (ADR-0049). They skip without
// ROUTEVPN_TEST_DATABASE_URL.

func (f *fixture) node(name string) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(context.Background(), `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port,
		max_peers, bandwidth_mbps) VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000) RETURNING id`, name).
		Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) recordConnect(c devices.Connect) {
	f.t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error { return devices.RecordConnect(ctx, tx, c) }); err != nil {
		f.t.Fatal(err)
	}
}

func TestConnectHistory(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.subscriber()
	d, err := f.register(p, "Phone")
	if err != nil {
		t.Fatal(err)
	}
	node := f.node("sg-1")
	home := origin.Origin{IP: netip.MustParseAddr("192.0.2.33"), Country: "BD", City: "Dhaka",
		Point: geo.Point{Lat: 23.8103, Lon: 90.4125}, Known: true, Precise: true}
	via := origin.Origin{IP: netip.MustParseAddr("198.51.100.20"), ViaNode: true}
	f.recordConnect(devices.Connect{DeviceID: d.ID, UserID: p.UserID, Origin: home, RequestedRegion: "sg", Scope: "session", NodeID: node})
	for range 3 {
		f.recordConnect(devices.Connect{DeviceID: d.ID, UserID: p.UserID, Origin: via, Scope: "fleet", NodeID: node})
	}

	// The device shows its last connect; the point is never read.
	got, err := f.devs.Get(ctx, p, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastIP == nil || *got.LastIP != "198.51.100.20" || got.LastViaNode == nil || !*got.LastViaNode ||
		got.LastCountry == nil || *got.LastCountry != "BD" || got.LastCity == nil || *got.LastCity != "Dhaka" || got.LastLocationAt == nil {
		t.Fatalf("device: %+v", got)
	}

	// Pages, newest first.
	page, next, err := f.devs.Connections(ctx, p, d.ID, devices.ConnectionPage{Limit: 3})
	if err != nil || len(page) != 3 || next == 0 {
		t.Fatalf("first page: %d next %d %v", len(page), next, err)
	}
	if page[0].ID <= page[1].ID || !page[0].ViaNode || page[0].Country != nil || page[0].Scope != "fleet" ||
		page[0].RequestedRegion != nil || page[0].RegionCode == nil || *page[0].RegionCode != "sg" {
		t.Fatalf("first row: %+v", page[0])
	}
	rest, next2, err := f.devs.Connections(ctx, p, d.ID, devices.ConnectionPage{Limit: 3, BeforeID: next})
	if err != nil || len(rest) != 1 || next2 != 0 {
		t.Fatalf("second page: %d next %d %v", len(rest), next2, err)
	}
	if r := rest[0]; r.ViaNode || r.ClientIP == nil || *r.ClientIP != "192.0.2.33" || *r.Country != "BD" || *r.City != "Dhaka" ||
		*r.RequestedRegion != "sg" || r.Scope != "session" || r.NodeID == nil || *r.NodeID != node || *r.NodeName != "sg-1" {
		t.Fatalf("oldest row: %+v", r)
	}
	if _, _, err := f.devs.Connections(ctx, p, d.ID, devices.ConnectionPage{Limit: 101}); !errors.Is(err, devices.ErrInvalidPage) {
		t.Fatalf("limit 101: %v", err)
	}

	// Another account's device is not found; staff need devices:read.
	other, _ := f.subscriber()
	if _, _, err := f.devs.Connections(ctx, other, d.ID, devices.ConnectionPage{Limit: 10}); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("another account: %v", err)
	}
	if _, _, err := f.devs.Connections(ctx, p, uuid.New(), devices.ConnectionPage{Limit: 10}); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("unknown device: %v", err)
	}
	if list, _, err := f.devs.AdminConnections(ctx, f.boss, d.ID, devices.ConnectionPage{Limit: 10}); err != nil || len(list) != 4 {
		t.Fatalf("admin: %d %v", len(list), err)
	}
	for _, actor := range []*authctx.Principal{other, f.staff(admin.RoleReseller), {UserID: p.UserID}} {
		if _, _, err := f.devs.AdminConnections(ctx, actor, d.ID, devices.ConnectionPage{Limit: 10}); !errors.Is(err, devices.ErrForbidden) {
			t.Fatalf("admin without devices:read: %v", err)
		}
	}
	if _, _, err := f.devs.AdminConnections(ctx, f.boss, uuid.New(), devices.ConnectionPage{Limit: 10}); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("admin, unknown device: %v", err)
	}

	// A deleted node leaves the rows with no node.
	if _, err := f.pool.Exec(ctx, `DELETE FROM vpn_nodes WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if list, _, _ := f.devs.AdminConnections(ctx, f.boss, d.ID, devices.ConnectionPage{Limit: 1}); list[0].NodeID != nil || list[0].NodeName != nil {
		t.Fatalf("deleted node: %+v", list[0])
	}

	// The history cannot be changed by the application.
	if _, err := f.pool.Exec(ctx, `UPDATE device_connections SET country = 'US'`); err == nil {
		t.Fatal("the application updated the connect history")
	}

	// Deleting the account erases the history and the device's last
	// address and location; another account's history stays.
	od, err := f.register(other, "Other")
	if err != nil {
		t.Fatal(err)
	}
	f.recordConnect(devices.Connect{DeviceID: od.ID, UserID: other.UserID, Origin: home, Scope: "session"})
	if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		return f.users.DeleteAccount(ctx, tx, p.UserID, audit.User(p.UserID, "users.self_deleted").Target("user", p.UserID.String()))
	}); err != nil {
		t.Fatal(err)
	}
	var rows, located int
	if err := f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM device_connections WHERE user_id = $1),
		(SELECT count(*) FROM devices WHERE user_id = $1 AND (last_ip IS NOT NULL OR last_via_node IS NOT NULL OR last_country IS NOT NULL
		 OR last_city IS NOT NULL OR last_lat IS NOT NULL OR last_lon IS NOT NULL OR last_location_at IS NOT NULL))`, p.UserID).
		Scan(&rows, &located); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || located != 0 {
		t.Fatalf("after deletion: %d rows, %d located devices", rows, located)
	}
	if list, _, err := f.devs.Connections(ctx, other, od.ID, devices.ConnectionPage{Limit: 10}); err != nil || len(list) != 1 {
		t.Fatalf("other account's history: %d %v", len(list), err)
	}
}

// staffDevice gives a staff account of role a subscription and a device
// that connected from home.
func (f *fixture) staffDevice(role string, from origin.Origin) (*authctx.Principal, *devices.Device) {
	f.t.Helper()
	p := f.staff(role)
	if _, err := f.subs.Grant(context.Background(), f.boss, p.UserID, f.plan.ID, ""); err != nil {
		f.t.Fatal(err)
	}
	d, err := f.register(&authctx.Principal{UserID: p.UserID}, role+" phone")
	if err != nil {
		f.t.Fatal(err)
	}
	f.recordConnect(devices.Connect{DeviceID: d.ID, UserID: p.UserID, Origin: from, Scope: "session"})
	f.tunnel(d, "203.0.113.24", "BD", "1 minute")
	return p, d
}

// tunnel records an ended VPN session of d (on a node and peer of its own)
// whose latest handshake was ago; an empty ip: none was reported.
func (f *fixture) tunnel(d *devices.Device, ip, country, ago string) {
	f.t.Helper()
	ctx := context.Background()
	node := f.node(uuid.NewString()[:8])
	var peer uuid.UUID
	if err := f.pool.QueryRow(ctx, `
		WITH pool AS (INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.70.0.0/24') RETURNING id)
		INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, activated_at,
		                       revoke_requested_at, revoke_reason, revoked_at)
		SELECT $2, $3, (SELECT id FROM device_keys WHERE device_id = $3 ORDER BY created_at LIMIT 1), $1, id, '10.70.0.2/32', 'revoked',
		       now(), now(), 'admin', now()
		FROM pool RETURNING id`, node, d.UserID, d.ID).Scan(&peer); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason,
		                          first_ip, first_country, last_ip, last_country)
		SELECT $1, $2, $3, $4, t, t, t, 'timeout', NULLIF($5, '')::inet, NULLIF($6, ''), NULLIF($5, '')::inet, NULLIF($6, '')
		FROM (SELECT now() - $7::interval AS t)`, peer, d.UserID, d.ID, node, ip, country, ago); err != nil {
		f.t.Fatal(err)
	}
}

func located(d *devices.Device) bool {
	return d.LastIP != nil && d.LastViaNode != nil && d.LastCountry != nil && d.LastCity != nil && d.LastLocationAt != nil &&
		d.VPNIP != nil && d.VPNCountry != nil && d.VPNSeenAt != nil
}

func hidden(d *devices.Device) bool {
	return d.LastIP == nil && d.LastViaNode == nil && d.LastCountry == nil && d.LastCity == nil && d.LastLocationAt == nil &&
		d.VPNIP == nil && d.VPNCountry == nil && d.VPNSeenAt == nil
}

// TestWhereaboutsFollowTheHierarchy (ADR-0049): staff with devices:read
// see where a device connected from only when they hold every permission
// its owner holds (users.Service.CheckRead), as for sessions. A more
// privileged owner's devices are listed and shown without their last
// address and location, and their connect history is not found. Staff
// always see their own.
func TestWhereaboutsFollowTheHierarchy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	home := origin.Origin{IP: netip.MustParseAddr("192.0.2.33"), Country: "BD", City: "Dhaka",
		Point: geo.Point{Lat: 23.8103, Lon: 90.4125}, Known: true, Precise: true}
	page := devices.ConnectionPage{Limit: 10}
	support := f.staff(admin.RoleSupport)
	adm, admDev := f.staffDevice(admin.RoleAdmin, home)
	_, bossDev := f.staffDevice(admin.RoleSuperadmin, home)
	cust, _ := f.subscriber()
	custDev, err := f.register(cust, "Phone")
	if err != nil {
		t.Fatal(err)
	}
	f.recordConnect(devices.Connect{DeviceID: custDev.ID, UserID: cust.UserID, Origin: home, Scope: "session"})
	f.tunnel(custDev, "203.0.113.24", "BD", "1 minute")

	for name, tc := range map[string]struct {
		actor *authctx.Principal
		dev   *devices.Device
		sees  bool
	}{
		"support, customer":      {support, custDev, true},
		"support, superadmin":    {support, bossDev, false},
		"support, admin":         {support, admDev, false},
		"admin, superadmin":      {adm, bossDev, false},
		"admin, own device":      {adm, admDev, true},
		"superadmin, admin":      {f.boss, admDev, true},
		"superadmin, superadmin": {f.boss, bossDev, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := f.devs.AdminGet(ctx, tc.actor, tc.dev.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != tc.dev.ID || got.Name != tc.dev.Name {
				t.Fatalf("get: %+v", got)
			}
			if tc.sees && !located(got) || !tc.sees && !hidden(got) {
				t.Fatalf("get: last_ip %v country %v city %v at %v, want shown %v", got.LastIP, got.LastCountry, got.LastCity, got.LastLocationAt, tc.sees)
			}
			list, err := f.devs.AdminList(ctx, tc.actor, tc.dev.UserID, "")
			if err != nil || len(list) != 1 || list[0].ID != tc.dev.ID {
				t.Fatalf("list: %d %v", len(list), err)
			}
			if tc.sees && !located(list[0]) || !tc.sees && !hidden(list[0]) {
				t.Fatalf("list: last_ip %v, want shown %v", list[0].LastIP, tc.sees)
			}
			rows, _, err := f.devs.AdminConnections(ctx, tc.actor, tc.dev.ID, page)
			switch {
			case tc.sees && (err != nil || len(rows) != 1):
				t.Fatalf("connections: %d %v", len(rows), err)
			case !tc.sees && (!errors.Is(err, devices.ErrNotFound) || rows != nil):
				t.Fatalf("connections of a more privileged owner: %d %v, want not found", len(rows), err)
			}
		})
	}
	// The owner still sees everything.
	boss := &authctx.Principal{UserID: bossDev.UserID}
	if got, err := f.devs.Get(ctx, boss, bossDev.ID); err != nil || !located(got) {
		t.Fatalf("owner: %v", err)
	}
	// Without devices:read it stays forbidden, and an unknown account is
	// not found.
	if _, err := f.devs.AdminList(ctx, cust, bossDev.UserID, ""); !errors.Is(err, devices.ErrForbidden) {
		t.Fatalf("customer: %v", err)
	}
	if _, err := f.devs.AdminList(ctx, support, uuid.New(), ""); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown account: %v", err)
	}
}

// TestConnectBeforeNodeSetLoaded: until the node addresses have loaded,
// a connect keeps its address but has no location and does not claim to
// have come through a node.
func TestConnectBeforeNodeSetLoaded(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.subscriber()
	d, err := f.register(p, "Phone")
	if err != nil {
		t.Fatal(err)
	}
	h := http.Header{"Cf-Ipcountry": {"BD"}, "Cf-Ipcity": {"Dhaka"}, "Cf-Iplatitude": {"23.81"}, "Cf-Iplongitude": {"90.41"}}
	from := origin.Resolve(netip.MustParseAddr("192.0.2.33"), h, nil)
	f.recordConnect(devices.Connect{DeviceID: d.ID, UserID: p.UserID, Origin: from, Scope: "session"})

	got, err := f.devs.Get(ctx, p, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastIP == nil || *got.LastIP != "192.0.2.33" || got.LastViaNode == nil || *got.LastViaNode ||
		got.LastCountry != nil || got.LastCity != nil || got.LastLocationAt != nil {
		t.Fatalf("device: ip %v via %v country %v city %v at %v", got.LastIP, got.LastViaNode, got.LastCountry, got.LastCity, got.LastLocationAt)
	}
	var lat, lon *float64
	if err := f.pool.QueryRow(ctx, `SELECT last_lat, last_lon FROM devices WHERE id = $1`, d.ID).Scan(&lat, &lon); err != nil || lat != nil || lon != nil {
		t.Fatalf("point: %v %v %v", lat, lon, err)
	}
	rows, _, err := f.devs.Connections(ctx, p, d.ID, devices.ConnectionPage{Limit: 10})
	if err != nil || len(rows) != 1 {
		t.Fatalf("history: %d %v", len(rows), err)
	}
	if r := rows[0]; r.ViaNode || r.ClientIP == nil || *r.ClientIP != "192.0.2.33" || r.Country != nil || r.City != nil {
		t.Fatalf("row: %+v", r)
	}
}

// TestDeviceVPNOrigin (ADR-0058): a device shows the address of its latest
// session that has one, in every view its owner gets; nobody else's; staff
// who may revoke devices but not read them get none; and deleting the
// account erases it.
func TestDeviceVPNOrigin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.subscriber()
	d, err := f.register(p, "Phone")
	if err != nil {
		t.Fatal(err)
	}
	if d.VPNIP != nil || d.VPNCountry != nil || d.VPNSeenAt != nil {
		t.Fatalf("a new device has an address: %v", d.VPNIP)
	}
	other, _ := f.subscriber()
	od, err := f.register(other, "Other")
	if err != nil {
		t.Fatal(err)
	}
	f.tunnel(d, "198.51.100.77", "SG", "3 days")
	f.tunnel(d, "2001:db8::7", "", "2 hours")
	f.tunnel(d, "", "", "1 minute") // the latest session has no address
	f.tunnel(od, "203.0.113.24", "BD", "1 second")
	check := func(what string, d *devices.Device, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if d.VPNIP == nil || *d.VPNIP != "2001:db8::7" || d.VPNCountry != nil || d.VPNSeenAt == nil {
			t.Errorf("%s: %v %v %v", what, d.VPNIP, d.VPNCountry, d.VPNSeenAt)
		}
	}
	got, err := f.devs.Get(ctx, p, d.ID)
	check("get", got, err)
	list, err := f.devs.List(ctx, p, "")
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	check("list", list[0], nil)
	name := "Tablet"
	got, err = f.devs.Update(ctx, p, d.ID, devices.Patch{Name: &name})
	check("rename", got, err)
	got, err = f.devs.RotateKey(ctx, p, d.ID, newKey(t))
	check("new key", got, err)
	if _, err := f.devs.Get(ctx, other, d.ID); !errors.Is(err, devices.ErrNotFound) {
		t.Fatalf("another customer: %v", err)
	}

	revoker := &authctx.Principal{UserID: f.boss.UserID, Permissions: []authctx.Permission{devices.PermRevoke}}
	if got, err := f.devs.AdminRevoke(ctx, revoker, d.ID); err != nil || !hidden(got) || got.Status != devices.StatusRevoked {
		t.Fatalf("revoked without devices:read: %+v %v", got, err)
	}
	got, err = f.devs.AdminRevoke(ctx, f.boss, d.ID)
	check("revoked with devices:read", got, err)

	if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		return f.users.DeleteAccount(ctx, tx, p.UserID, audit.User(p.UserID, "users.self_deleted").Target("user", p.UserID.String()))
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.devs.AdminGet(ctx, f.boss, d.ID); err != nil || !hidden(got) {
		t.Fatalf("after deletion: %+v %v", got, err)
	}
	var left int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_sessions WHERE user_id = $1 AND (first_ip IS NOT NULL OR last_ip IS NOT NULL
		OR first_country IS NOT NULL OR last_country IS NOT NULL)`, p.UserID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d sessions kept their address, %v", left, err)
	}
	if got, err := f.devs.Get(ctx, other, od.ID); err != nil || got.VPNIP == nil {
		t.Fatalf("another account's address: %+v %v", got, err)
	}
}
