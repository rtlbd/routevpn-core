package nodeprobe

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// TestProbeOnFleetNode: a fleet engine has no pool; its target carries the
// fleet range (nodes.ProbeTargets), so the check passes and the probe peer
// gets 10.200.255.254. A fleet engine with an IPv6 subnet other than the
// IPv6 fleet range is refused (no /128 per peer); with the IPv6 fleet
// range the peer also gets that range's probe address.
func TestProbeOnFleetNode(t *testing.T) {
	keys, err := SealerFor(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store := &memPeers{rows: map[uuid.UUID]*provisioning.ProbePeer{}}
	p := &Prober{Commands: &recorder{}, Peers: store, Keys: keys, URL: "https://core.example.net"}
	target := &nodes.ProbeTarget{NodeID: uuid.New(), Fleet: true, Pool4: ipam.FleetIPv4,
		Engine: &nodes.Engine{IPv4Subnet: ipam.FleetIPv4}}
	if r := p.check(target); r != nil {
		t.Fatalf("fleet target refused: %+v", r)
	}
	peer, err := p.peerFor(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	row := store.rows[target.NodeID]
	if row == nil || row.ID != peer.ID || row.Address != netip.MustParsePrefix("10.200.255.254/32") || row.AddressV6 != nil {
		t.Fatalf("fleet probe peer %+v", row)
	}

	// IPv6 outside the fleet range: ProbeTargets leaves Pool6 empty.
	target.Engine.IPv6Subnet = netip.MustParsePrefix("fd12:3456:789a::/64")
	if r := p.check(target); r == nil || r.Stage != StagePrepare || !strings.Contains(r.Error, "IPv6 fleet range") {
		t.Fatalf("fleet engine with another IPv6 subnet: %+v", r)
	}
	// The IPv6 fleet range.
	target.Pool6 = target.Engine.IPv6Subnet
	if r := p.check(target); r != nil {
		t.Fatalf("fleet engine on the IPv6 fleet range: %+v", r)
	}
	if _, err := p.peerFor(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if row := store.rows[target.NodeID]; row.AddressV6 == nil || *row.AddressV6 != netip.MustParsePrefix("fd12:3456:789a:0:ffff:ffff:ffff:ffff/128") {
		t.Fatalf("dual-stack fleet probe peer %+v", row)
	}

	// The same IPv6 subnet on an ordinary engine without an IPv6 pool is
	// still allowed (unchanged).
	plain := &nodes.ProbeTarget{NodeID: uuid.New(), Pool4: netip.MustParsePrefix("10.64.0.0/16"),
		Engine: &nodes.Engine{IPv4Subnet: netip.MustParsePrefix("10.64.0.0/16"), IPv6Subnet: netip.MustParsePrefix("fd12:3456:789a::/64")}}
	if r := p.check(plain); r != nil {
		t.Fatalf("ordinary target: %+v", r)
	}
}

// TestProbeOfFleetSetup: a node set up as a fleet node (ADR-0048 decision
// 55) is probed only while its default engine is a fleet engine (on the
// IPv4 fleet range, without a pool); otherwise the check fails before the
// node is touched, so the node backs off and is never enabled or opted
// into the fleet.
func TestProbeOfFleetSetup(t *testing.T) {
	keys, err := SealerFor(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	p := &Prober{Commands: &recorder{}, Peers: &memPeers{rows: map[uuid.UUID]*provisioning.ProbePeer{}}, Keys: keys, URL: "https://core.example.net"}
	ok := &nodes.ProbeTarget{NodeID: uuid.New(), FleetSetup: true, Fleet: true, Pool4: ipam.FleetIPv4, AutoEnable: true,
		Engine: &nodes.Engine{IPv4Subnet: ipam.FleetIPv4}}
	if r := p.check(ok); r != nil {
		t.Fatalf("fleet setup on a fleet engine refused: %+v", r)
	}
	other := netip.MustParsePrefix("10.80.0.0/16")
	for name, tg := range map[string]*nodes.ProbeTarget{
		"engine elsewhere, no pool": {NodeID: uuid.New(), FleetSetup: true, AutoEnable: true, Engine: &nodes.Engine{IPv4Subnet: other}},
		"engine on its pool":        {NodeID: uuid.New(), FleetSetup: true, AutoEnable: true, Pool4: other, Engine: &nodes.Engine{IPv4Subnet: other}},
	} {
		r := p.check(tg)
		if r == nil || r.OK || r.Stage != StagePrepare || !strings.Contains(r.Error, "set up as a fleet node") ||
			!strings.Contains(r.Error, "10.80.0.0/16") || !strings.Contains(r.Error, "10.200.0.0/16") {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	// The same engine on a node not set up as a fleet node is probed as
	// before.
	plain := &nodes.ProbeTarget{NodeID: uuid.New(), Pool4: other, Engine: &nodes.Engine{IPv4Subnet: other}}
	if r := p.check(plain); r != nil {
		t.Fatalf("standard target: %+v", r)
	}
}
