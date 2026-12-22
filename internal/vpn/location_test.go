package vpn_test

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// Integration tests of ADR-0049 on the connect path: what a connect
// records on the device and in its history, and Auto's fallback to the
// device's last known location. They skip without
// ROUTEVPN_TEST_DATABASE_URL.

// deviceLast is a device's last connect columns.
type deviceLast struct {
	IP, Country, City *string
	ViaNode           *bool
	Lat, Lon          *float64
	LocationAt        *time.Time
}

func (f *fixture) deviceLast(dev uuid.UUID) deviceLast {
	f.t.Helper()
	var d deviceLast
	if err := f.pool.QueryRow(f.ctx, `SELECT host(last_ip), last_via_node, last_country, last_city, last_lat, last_lon, last_location_at
		FROM devices WHERE id = $1`, dev).Scan(&d.IP, &d.ViaNode, &d.Country, &d.City, &d.Lat, &d.Lon, &d.LocationAt); err != nil {
		f.t.Fatal(err)
	}
	return d
}

// connectRow is one device_connections row.
type connectRow struct {
	IP, Country, City, Requested, Region *string
	ViaNode                              bool
	Scope                                string
	Node                                 *uuid.UUID
}

func (f *fixture) connectRows(dev uuid.UUID) []connectRow {
	f.t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT host(client_ip), country, city, requested_region, region_code, via_node, scope, node_id
		FROM device_connections WHERE device_id = $1 ORDER BY id`, dev)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []connectRow
	for rows.Next() {
		var c connectRow
		if err := rows.Scan(&c.IP, &c.Country, &c.City, &c.Requested, &c.Region, &c.ViaNode, &c.Scope, &c.Node); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// TestConnectRecordsOrigin: every successful connect records the address
// and whether it came through a node on the device and in its history;
// the location only when the request had one, the point only from the
// latitude and longitude headers, rounded to 0.1 degree. A failed connect
// records nothing.
func TestConnectRecordsOrigin(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{region: "sg"})
	cust, dev := f.customer(true)
	if d := f.deviceLast(dev); d.IP != nil || d.ViaNode != nil || d.LocationAt != nil {
		t.Fatalf("a new device has a last connect: %+v", d)
	}

	// From home, with a full location, asking for sg.
	if _, _, err := f.svc.Connect(origin.With(f.ctx, dhaka), cust, dev, "SG"); err != nil {
		t.Fatal(err)
	}
	d := f.deviceLast(dev)
	if str(d.IP) != "192.0.2.33" || d.ViaNode == nil || *d.ViaNode || str(d.Country) != "BD" || str(d.City) != "Dhaka" ||
		d.Lat == nil || *d.Lat != 23.8 || d.Lon == nil || *d.Lon != 90.4 || d.LocationAt == nil {
		t.Fatalf("after a located connect: ip %s country %s city %s lat %v lon %v at %v", str(d.IP), str(d.Country), str(d.City), d.Lat, d.Lon, d.LocationAt)
	}
	located := *d.LocationAt
	rows := f.connectRows(dev)
	if len(rows) != 1 {
		t.Fatalf("rows: %d", len(rows))
	}
	if r := rows[0]; str(r.IP) != "192.0.2.33" || r.ViaNode || str(r.Country) != "BD" || str(r.City) != "Dhaka" ||
		str(r.Requested) != "sg" || str(r.Region) != "sg" || r.Scope != provisioning.ScopeSession || r.Node == nil || *r.Node != sg {
		t.Fatalf("first row: %+v", r)
	}

	// Through a node, Auto: the address and via_node change, the
	// location stays as it was.
	if _, _, err := f.svc.Connect(throughNode(f.ctx, "198.51.100.20"), cust, dev, "auto"); err != nil {
		t.Fatal(err)
	}
	d = f.deviceLast(dev)
	if str(d.IP) != "198.51.100.20" || !*d.ViaNode || str(d.Country) != "BD" || str(d.City) != "Dhaka" ||
		*d.Lat != 23.8 || d.LocationAt == nil || !d.LocationAt.Equal(located) {
		t.Fatalf("after a connect through a node: ip %s via %v country %s at %v", str(d.IP), *d.ViaNode, str(d.Country), d.LocationAt)
	}
	if r := f.connectRows(dev)[1]; str(r.IP) != "198.51.100.20" || !r.ViaNode || r.Country != nil || r.City != nil ||
		r.Requested != nil || str(r.Region) != "sg" {
		t.Fatalf("row through a node: %+v", r)
	}

	// A country only: the point is cleared, never a centroid.
	us := origin.Origin{IP: netip.MustParseAddr("2001:db8::5"), Country: "US", Known: true}
	us.Point, _ = geo.CountryCentroid("US")
	if _, _, err := f.svc.Connect(origin.With(f.ctx, us), cust, dev, ""); err != nil {
		t.Fatal(err)
	}
	d = f.deviceLast(dev)
	if str(d.IP) != "2001:db8::5" || *d.ViaNode || str(d.Country) != "US" || d.City != nil || d.Lat != nil || d.Lon != nil ||
		!d.LocationAt.After(located) {
		t.Fatalf("after a country-only connect: ip %s country %s city %s lat %v", str(d.IP), str(d.Country), str(d.City), d.Lat)
	}

	// Failed connects record nothing.
	before := len(f.connectRows(dev))
	if _, _, err := f.svc.Connect(origin.With(f.ctx, dhaka), cust, dev, "de"); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("region without servers: %v", err)
	}
	other, _ := f.customer(true)
	if _, _, err := f.svc.Connect(origin.With(f.ctx, dhaka), other, dev, ""); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("another user's device: %v", err)
	}
	if n := len(f.connectRows(dev)); n != before {
		t.Fatalf("a failed connect was recorded: %d rows, want %d", n, before)
	}
	if d := f.deviceLast(dev); str(d.Country) != "US" || str(d.IP) != "2001:db8::5" {
		t.Fatalf("a failed connect changed the device: %s %s", str(d.Country), str(d.IP))
	}

	// No origin at all (not through the API's middleware): the address
	// is unknown, nothing is invented.
	if _, _, err := f.svc.Connect(f.ctx, cust, dev, ""); err != nil {
		t.Fatal(err)
	}
	if d := f.deviceLast(dev); d.IP != nil || *d.ViaNode || str(d.Country) != "US" {
		t.Fatalf("after a connect without an origin: ip %s country %s", str(d.IP), str(d.Country))
	}
	if r := f.connectRows(dev); r[len(r)-1].IP != nil || r[len(r)-1].Country != nil {
		t.Fatalf("row without an origin: %+v", r[len(r)-1])
	}
}

// TestFleetConnectRecordsOrigin: a fleet answer is recorded with its scope
// and node.
func TestFleetConnectRecordsOrigin(t *testing.T) {
	f := newFixture(t)
	fleet := f.fleetGeo("fleet-in", "in", "IN", 19.08, 72.88)
	svc := f.fleetGeoService(scheduler.ModeGeo, nil)
	cust, dev := f.customer(true)
	peer, _, err := svc.ConnectScope(origin.With(f.ctx, dhaka), cust, dev, "", vpn.ConnectFleet)
	if err != nil || peer.Scope != provisioning.ScopeFleet {
		t.Fatalf("fleet connect: %+v %v", peer, err)
	}
	rows := f.connectRows(dev)
	if len(rows) != 1 || rows[0].Scope != provisioning.ScopeFleet || rows[0].Node == nil || *rows[0].Node != fleet ||
		str(rows[0].Region) != "in" || rows[0].Requested != nil || str(rows[0].Country) != "BD" {
		t.Fatalf("fleet rows: %+v", rows)
	}
	if d := f.deviceLast(dev); str(d.City) != "Dhaka" || d.Lat == nil {
		t.Fatal("fleet connect did not record the device's location")
	}
	// Reusing the installation is a connect too.
	if _, created, err := svc.ConnectScope(throughNode(f.ctx, "198.51.100.10"), cust, dev, "", vpn.ConnectFleet); err != nil || created {
		t.Fatalf("again: %v %v", created, err)
	}
	if rows := f.connectRows(dev); len(rows) != 2 || !rows[1].ViaNode || rows[1].Scope != provisioning.ScopeFleet {
		t.Fatalf("fleet rows: %+v", rows)
	}
}

// TestConnectAutoUsesLastLocation (ADR-0049 §7): an Auto connect without a
// location of its own (through a node, or none) is placed by the device's
// last known point, else its last country's centroid, when recorded within
// 7 days; an older one is not used, and an explicit region is unaffected.
func TestConnectAutoUsesLastLocation(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{region: "sg", cidr: "10.66.0.0/24"})
	f.place(sg, "SG", 1.35, 103.82)
	us := f.node("us-1", nodeOpts{region: "us-east", cidr: "10.67.0.0/24"})
	f.place(us, "US", 39.04, -77.49)
	svc := f.geoService(scheduler.ModeGeo, nil)
	tunnel := throughNode(f.ctx, "198.51.100.20")
	cust, dev := f.customer(true)

	// Dhaka recorded by an explicit connect to the US.
	onUS, _, err := svc.Connect(origin.With(f.ctx, dhaka), cust, dev, "us-east")
	if err != nil || onUS.NodeID != us {
		t.Fatalf("explicit: %v %v", onUS, err)
	}
	// An explicit region through the tunnel stays where it is asked.
	if p, created, err := svc.Connect(tunnel, cust, dev, "us-east"); err != nil || created || p.ID != onUS.ID {
		t.Fatalf("explicit through the tunnel: %v %v %v", p, created, err)
	}
	// Auto through the tunnel: the last point (Dhaka) moves it to sg.
	onSG, created, err := svc.Connect(tunnel, cust, dev, "auto")
	if err != nil || !created || onSG.NodeID != sg {
		t.Fatalf("auto from the last point: %v %v %v; want sg", onSG, created, err)
	}

	// Only a country, the US: its centroid moves it back to us-east.
	if _, err := f.pool.Exec(f.ctx, `UPDATE devices SET last_country = 'US', last_city = NULL, last_lat = NULL, last_lon = NULL,
		last_location_at = now() - interval '6 days' WHERE id = $1`, dev); err != nil {
		t.Fatal(err)
	}
	back, created, err := svc.Connect(tunnel, cust, dev, "")
	if err != nil || !created || back.NodeID != us {
		t.Fatalf("auto from the last country: %v %v %v; want us-east", back, created, err)
	}

	// Last location over 7 days old: unknown, so the peer is kept even
	// though the stored point is near sg.
	if _, err := f.pool.Exec(f.ctx, `UPDATE devices SET last_country = 'BD', last_lat = 23.8, last_lon = 90.4 WHERE id = $1`, dev); err != nil {
		t.Fatal(err)
	}
	f.ageLocation(dev)
	if p, created, err := svc.Connect(tunnel, cust, dev, ""); err != nil || created || p.ID != back.ID {
		t.Fatalf("stale last location: %v %v %v; want the US peer kept", p, created, err)
	}
	if p, created, err := svc.Connect(f.ctx, cust, dev, ""); err != nil || created || p.ID != back.ID {
		t.Fatalf("stale last location, no origin: %v %v %v; want the US peer kept", p, created, err)
	}

	// The request's own location wins over the stored one.
	if _, err := f.pool.Exec(f.ctx, `UPDATE devices SET last_location_at = now() WHERE id = $1`, dev); err != nil {
		t.Fatal(err)
	}
	ny := origin.Origin{IP: netip.MustParseAddr("192.0.2.90"), Country: "US", Point: geo.Point{Lat: 40.71, Lon: -74.01}, Known: true, Precise: true}
	if p, created, err := svc.Connect(origin.With(f.ctx, ny), cust, dev, ""); err != nil || created || p.ID != back.ID {
		t.Fatalf("own location: %v %v %v; want the US peer kept", p, created, err)
	}
}
