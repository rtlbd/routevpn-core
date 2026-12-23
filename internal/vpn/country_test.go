package vpn_test

import (
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// Integration tests of a country connect (POST /api/v1/vpn/connect
// country_code): any node in the country, chosen as for auto. They skip
// without ROUTEVPN_TEST_DATABASE_URL.

func TestNormalizeCountry(t *testing.T) {
	for in, want := range map[string]string{"": "", " bd ": "BD", "In": "IN"} {
		if got, err := vpn.NormalizeCountry(in); err != nil || got != want {
			t.Errorf("NormalizeCountry(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"b", "bgd", "b1", "bd-dhaka", "auto"} {
		if _, err := vpn.NormalizeCountry(in); !errors.Is(err, vpn.ErrInvalidCountry) {
			t.Errorf("NormalizeCountry(%q): %v; want ErrInvalidCountry", in, err)
		}
	}
}

// TestConnectCountry: a session connect by country lands on one of that
// country's nodes, keeps its peer while the node stays eligible, moves to
// the other country's node when asked for it, and follows the plan's
// regions.
func TestConnectCountry(t *testing.T) {
	f := newFixture(t)
	dhaka := f.node("bd-1", nodeOpts{region: "bd-dhaka", country: "BD", cidr: "10.66.0.0/24"})
	ctg := f.node("bd-2", nodeOpts{region: "bd-ctg", country: "BD", cidr: "10.66.0.0/24"})
	mumbai := f.node("in-1", nodeOpts{region: "in-mumbai", country: "IN", cidr: "10.66.0.0/24"})
	cust, dev := f.customer(true)
	to := func(country string) (*provisioning.Peer, bool, error) {
		return f.svc.ConnectTo(f.ctx, cust, dev, vpn.Target{Country: country}, vpn.ConnectAuto)
	}

	bd, created, err := to("bd")
	if err != nil || !created || (bd.NodeID != dhaka && bd.NodeID != ctg) {
		t.Fatalf("country bd: %+v %v %v; want a new peer on a BD node", bd, created, err)
	}
	if p, created, err := to("BD"); err != nil || created || p.ID != bd.ID {
		t.Fatalf("country BD again: %+v %v %v; want the same peer", p, created, err)
	}
	in, created, err := to("IN")
	if err != nil || !created || in.NodeID != mumbai {
		t.Fatalf("country IN: %+v %v %v; want a new peer on Mumbai", in, created, err)
	}
	if got := f.peer(bd.ID); got.Status != provisioning.PeerRevoking && got.Status != provisioning.PeerRevoked {
		t.Fatalf("the BD peer after moving: %s", got.Status)
	}
	// A region of the country is still served as a region.
	if p, _, err := f.svc.ConnectTo(f.ctx, cust, dev, vpn.Target{Region: "bd-ctg"}, vpn.ConnectAuto); err != nil || p.NodeID != ctg {
		t.Fatalf("region bd-ctg: %+v %v", p, err)
	}

	if _, _, err := to("FR"); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("a country without servers: %v", err)
	}
	if _, _, err := to("BGD"); !errors.Is(err, vpn.ErrInvalidCountry) {
		t.Fatalf("invalid country: %v", err)
	}
	if _, _, err := f.svc.ConnectTo(f.ctx, cust, dev, vpn.Target{Region: "bd-ctg", Country: "BD"}, vpn.ConnectAuto); !errors.Is(err, vpn.ErrRegionAndCountry) {
		t.Fatalf("region and country: %v", err)
	}
	// "auto" is no region: a country with it is a country connect.
	if p, _, err := f.svc.ConnectTo(f.ctx, cust, dev, vpn.Target{Region: "auto", Country: "IN"}, vpn.ConnectAuto); err != nil || p.NodeID != mumbai {
		t.Fatalf("auto and a country: %+v %v", p, err)
	}

	// The plan allows bd-ctg only: BD is in it (Chittagong only), IN is not.
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET allowed_regions = '{bd-ctg}' WHERE user_id = $1`, cust.UserID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := to("IN"); !errors.Is(err, vpn.ErrRegionNotAllowed) {
		t.Fatalf("a country outside the plan: %v", err)
	}
	if p, _, err := to("BD"); err != nil || p.NodeID != ctg {
		t.Fatalf("a country partly in the plan: %+v %v; want Chittagong", p, err)
	}
	// No server in the country at all: no server, not forbidden.
	if _, _, err := to("FR"); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("a country without servers, restricted plan: %v", err)
	}
}

// TestConnectFleetCountry: a fleet connect by country answers from the
// country's fleet node, even when the location points elsewhere, and in
// legacy mode too.
func TestConnectFleetCountry(t *testing.T) {
	f := newFixture(t)
	mumbai := f.fleetGeo("fleet-in", "in", "IN", 19.08, 72.88)
	frankfurt := f.fleetGeo("fleet-de", "de", "DE", 50.11, 8.68)
	for _, mode := range []scheduler.Mode{scheduler.ModeGeo, scheduler.ModeLegacy} {
		svc := f.fleetGeoService(mode, prometheus.NewRegistry())
		near := origin.With(f.ctx, dhaka)
		cust, dev := f.customer(true)
		p, created, err := svc.ConnectTo(near, cust, dev, vpn.Target{Country: "DE"}, vpn.ConnectAuto)
		if err != nil || !created || p.Scope != provisioning.ScopeFleet || p.NodeID != frankfurt {
			t.Fatalf("%s: country DE from Dhaka: %+v %v %v; want Frankfurt", mode, p, created, err)
		}
		if p, _, err := svc.ConnectTo(near, cust, dev, vpn.Target{Country: "in"}, vpn.ConnectAuto); err != nil || p.NodeID != mumbai {
			t.Fatalf("%s: country IN: %+v %v; want Mumbai", mode, p, err)
		}
		if p, _, err := svc.ConnectTo(near, cust, dev, vpn.Target{Country: "FR"}, vpn.ConnectFleet); !errors.Is(err, vpn.ErrNoServer) {
			t.Fatalf("%s: fleet only, country without servers: %+v %v", mode, p, err)
		}
	}
}
