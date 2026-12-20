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
