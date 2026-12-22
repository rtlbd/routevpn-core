package vpn_test

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/netip"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// geoService is a Service whose scheduler is in mode.
func (f *fixture) geoService(mode scheduler.Mode, reg prometheus.Registerer) *vpn.Service {
	f.t.Helper()
	sched, err := scheduler.NewWithOptions(scheduler.Options{Mode: mode, Registerer: reg,
		Rand: rand.New(rand.NewPCG(7, 7))})
	if err != nil {
		f.t.Fatal(err)
	}
	return vpn.NewService(f.pool, sched, allow{}, f.usersv, vpn.DefaultClientSettings(), f.devs)
}

// ageLocation makes the device's last known location older than the 7
// days Auto may use it for (ADR-0049 §7).
func (f *fixture) ageLocation(dev uuid.UUID) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE devices SET last_location_at = now() - interval '8 days' WHERE id = $1`, dev); err != nil {
		f.t.Fatal(err)
	}
}

// place sets a node's country and position.
func (f *fixture) place(node uuid.UUID, country string, lat, lon float64) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET country_code = $2, latitude = $3, longitude = $4 WHERE id = $1`,
		node, country, lat, lon); err != nil {
		f.t.Fatal(err)
	}
}

// dhaka is a request from home in Dhaka, as the origin middleware resolves
// it.
var dhaka = origin.Origin{IP: netip.MustParseAddr("192.0.2.33"), Country: "BD", City: "Dhaka",
	Point: geo.Point{Lat: 23.81, Lon: 90.41}, Known: true, Precise: true}

// throughNode is a request through a node's address (the device's own
// tunnel): the middleware dropped the location.
func throughNode(ctx context.Context, ip string) context.Context {
	return origin.With(ctx, origin.Origin{IP: netip.MustParseAddr(ip), ViaNode: true})
}

// TestConnectGeoAuto runs ADR-0040 through Connect: auto ("auto", any case,
// or empty) places a client on the nearest region, a connect moves a
// device off a distant or failing node, and a client calling from a node's
// address (through its own tunnel) has no location.
func TestConnectGeoAuto(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{region: "sg", cidr: "10.66.0.0/24"})
	f.place(sg, "SG", 1.35, 103.82)
	us := f.node("us-1", nodeOpts{region: "us-east", cidr: "10.67.0.0/24"})
	f.place(us, "US", 39.04, -77.49)
	reg := prometheus.NewRegistry()
	svc := f.geoService(scheduler.ModeGeo, reg)
	near := origin.With(f.ctx, dhaka)

	// Auto lands in the nearest region every time (no random draw across
	// regions), whichever way the app says auto.
	for _, region := range []string{"auto", "AUTO", " Auto ", ""} {
		cust, dev := f.customer(true)
		peer, created, err := svc.Connect(near, cust, dev, region)
		if err != nil || !created || peer.NodeID != sg {
			t.Fatalf("region %q: node %v created %v err %v; want sg", region, peer, created, err)
		}
	}

	cust, dev := f.customer(true)
	// An explicit region is honoured even when it is far.
	onUS, _, err := svc.Connect(near, cust, dev, "us-east")
	if err != nil || onUS.NodeID != us {
		t.Fatalf("explicit region: %v %v", onUS, err)
	}
	// Explicit again: kept.
	if again, created, err := svc.Connect(near, cust, dev, "us-east"); err != nil || created || again.ID != onUS.ID {
		t.Fatalf("explicit again: %v %v %v", again, created, err)
	}
	// The explicit connects recorded Dhaka on the device (ADR-0049); once
	// that is more than 7 days old, Auto without a location keeps the
	// peer (today's sticky placement).
	f.ageLocation(dev)
	if again, created, err := svc.Connect(f.ctx, cust, dev, "auto"); err != nil || created || again.ID != onUS.ID {
		t.Fatalf("no location: %v %v %v", again, created, err)
	}
	// Auto through the US node's own address (the device calls through
	// its tunnel, Cloudflare saw the node): no location, kept.
	viaNode := throughNode(f.ctx, "198.51.100.20")
	if again, created, err := svc.Connect(viaNode, cust, dev, "auto"); err != nil || created || again.ID != onUS.ID {
		t.Fatalf("via node: %v %v %v", again, created, err)
	}
	// Auto from Dhaka: us-east is far more than 80 ms beyond sg, so the
	// device moves and the old connection is revoked as moved.
	fromHome := near
	moved, created, err := svc.Connect(fromHome, cust, dev, "auto")
	if err != nil || !created || moved.NodeID != sg {
		t.Fatalf("distance move: %v %v %v", moved, created, err)
	}
	if old := f.peer(onUS.ID); old.Status != provisioning.PeerRevoking || old.RevokeReason == nil || *old.RevokeReason != provisioning.RevokeMoved {
		t.Fatalf("old peer: %s %v", old.Status, old.RevokeReason)
	}
	// Now near: the next connect keeps it.
	if again, created, err := svc.Connect(fromHome, cust, dev, "auto"); err != nil || created || again.ID != moved.ID {
		t.Fatalf("after the move: %v %v %v", again, created, err)
	}

	// A failing probe moves the device to a healthy node, here in the same
	// region.
	sg2 := f.node("sg-2", nodeOpts{region: "sg", cidr: "10.68.0.0/24"})
	f.place(sg2, "SG", 1.29, 103.85)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET last_probe_at = now(), last_probe_ok = false,
		last_probe_stage = 'handshake', last_probe_error = 'no handshake', last_probe_ms = 5000 WHERE node_id = $1`, sg); err != nil {
		t.Fatal(err)
	}
	healed, created, err := svc.Connect(fromHome, cust, dev, "auto")
	if err != nil || !created || healed.NodeID != sg2 {
		t.Fatalf("probe move: %v %v %v", healed, created, err)
	}

	for reason, want := range map[string]float64{"distance": 1, "probe": 1, "limits": 0} {
		if got := counterValue(t, reg, "routevpn_scheduler_moves_total", "reason", reason); got != want {
			t.Errorf("moves_total{reason=%q} = %v, want %v", reason, got, want)
		}
	}
}

// Shadow mode places exactly as legacy and never moves a device.
func TestConnectShadowNeverMoves(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{region: "sg", cidr: "10.66.0.0/24"})
	f.place(sg, "SG", 1.35, 103.82)
	us := f.node("us-1", nodeOpts{region: "us-east", cidr: "10.67.0.0/24"})
	f.place(us, "US", 39.04, -77.49)
	svc := f.geoService(scheduler.ModeShadow, nil)
	near := origin.With(f.ctx, dhaka)

	cust, dev := f.customer(true)
	onUS, _, err := svc.Connect(near, cust, dev, "us-east")
	if err != nil || onUS.NodeID != us {
		t.Fatalf("explicit region: %v %v", onUS, err)
	}
	if again, created, err := svc.Connect(near, cust, dev, "auto"); err != nil || created || again.ID != onUS.ID {
		t.Fatalf("shadow moved the device: %v %v %v", again, created, err)
	}
	if _, _, err := svc.Connect(near, cust, dev, "automatic"); !errors.Is(err, vpn.ErrInvalidRegion) {
		t.Fatalf("automatic: %v", err)
	}
}

// counterValue returns the value of a gathered counter's series with one
// label.
func counterValue(t *testing.T, reg *prometheus.Registry, name, label, value string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == label && l.GetValue() == value {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatalf("%s{%s=%q} not found", name, label, value)
	return 0
}

// A move that finds no other node after all (the target's pool turns out to
// be exhausted) keeps the device's peer instead of moving it back onto its
// own node or failing the connect.
func TestConnectGeoMoveFallsBack(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{region: "sg", cidr: "10.66.0.0/24"})
	f.place(sg, "SG", 1.35, 103.82)
	// Four addresses, all of which end up quarantined: eligible (no live
	// peer), but Allocate finds no free address.
	my := f.node("my-1", nodeOpts{region: "my", cidr: "10.69.0.0/29"})
	f.place(my, "MY", 3.14, 101.69)
	reg := prometheus.NewRegistry()
	svc := f.geoService(scheduler.ModeGeo, reg)
	near := origin.With(f.ctx, dhaka)

	f.agent.reject.Store(true)
	for range 4 {
		cust, dev := f.customer(true)
		if p, _, err := svc.Connect(f.ctx, cust, dev, "my"); err != nil || p.NodeID != my {
			t.Fatalf("filling my-1: %v %v", p, err)
		}
	}
	f.run()
	f.agent.reject.Store(false)

	cust, dev := f.customer(true)
	onSG, _, err := svc.Connect(near, cust, dev, "sg")
	if err != nil || onSG.NodeID != sg {
		t.Fatalf("explicit region: %v %v", onSG, err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET last_probe_at = now(), last_probe_ok = false,
		last_probe_stage = 'handshake', last_probe_error = 'no handshake', last_probe_ms = 5000 WHERE node_id = $1`, sg); err != nil {
		t.Fatal(err)
	}
	again, created, err := svc.Connect(near, cust, dev, "auto")
	if err != nil || created || again.ID != onSG.ID {
		t.Fatalf("fallback: %v created %v err %v; want the existing peer", again, created, err)
	}
	if p := f.peer(onSG.ID); p.Status == provisioning.PeerRevoking || p.RevokeReason != nil {
		t.Fatalf("the kept peer was revoked: %s", p.Status)
	}
	var live int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM vpn_peers WHERE device_id = $1`, dev).Scan(&live); err != nil || live != 1 {
		t.Fatalf("peers of the device: %d %v", live, err)
	}
	// The move was rolled back, so it is not counted.
	if got := counterValue(t, reg, "routevpn_scheduler_moves_total", "reason", "probe"); got != 0 {
		t.Errorf("moves_total{reason=\"probe\"} = %v after a rolled-back move", got)
	}
}

// In geo mode, as in legacy mode, a device whose engine is no longer
// eligible moves to another engine of the same node when that one can take
// it, not to a node elsewhere (and back with a distance move later).
func TestConnectGeoIneligibleEngineKeepsNode(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{region: "sg", cidr: "10.66.0.0/24"})
	f.place(sg, "SG", 1.35, 103.82)
	f.engine(sg, "e2", 51821, "10.75.0.0/24", "", "")
	f.capabilities(sg, "peers.v1", "engines.v1")
	us := f.node("us-1", nodeOpts{region: "us-east", cidr: "10.67.0.0/24"})
	f.place(us, "US", 39.04, -77.49)
	reg := prometheus.NewRegistry()
	svc := f.geoService(scheduler.ModeGeo, reg)
	near := origin.With(f.ctx, dhaka)
	withdraw := func(id string, w bool) {
		t.Helper()
		if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_engines SET withdrawn_at = CASE WHEN $3 THEN now() END WHERE node_id = $1 AND engine_id = $2`,
			sg, id, w); err != nil {
			t.Fatal(err)
		}
	}

	withdraw("e2", true)
	cust, dev := f.customer(true)
	first, _, err := svc.Connect(near, cust, dev, "auto")
	if err != nil || first.NodeID != sg || first.EngineID != scheduler.DefaultEngineID {
		t.Fatalf("first connect: %v %v", first, err)
	}
	withdraw("e2", false)
	withdraw(scheduler.DefaultEngineID, true)
	second, created, err := svc.Connect(near, cust, dev, "auto")
	if err != nil || !created || second.NodeID != sg || second.EngineID != "e2" {
		t.Fatalf("engine withdrawn: %+v created %v err %v; want sg-1/e2", second, created, err)
	}
	if old := f.peer(first.ID); old.Status != provisioning.PeerRevoking {
		t.Fatalf("old peer: %s", old.Status)
	}
	if got := counterValue(t, reg, "routevpn_scheduler_moves_total", "reason", "ineligible"); got != 1 {
		t.Errorf("moves_total{reason=\"ineligible\"} = %v, want 1", got)
	}
}
