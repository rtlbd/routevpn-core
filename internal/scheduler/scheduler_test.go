package scheduler

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
	"testing/quick"

	"github.com/google/uuid"
)

func good(region string, live, max int) Candidate {
	return Candidate{NodeID: uuid.New(), EngineID: DefaultEngineID, RegionCode: region, Tiers: []string{"standard"},
		Enrolled: true, AdminState: "enabled", Health: "healthy", StreamFresh: true, HasPeerCommands: true,
		EngineAllowed: true, HasEngine: true, SubnetMatches: true, PoolSize: 253, MaxPeers: max, LivePeers: live, EngineLivePeers: live}
}

func TestEligibleCountry(t *testing.T) {
	c := good("bd-dhaka", 0, 10)
	c.CountryCode = "BD"
	for _, tc := range []struct {
		r    Request
		want bool
	}{
		{Request{Country: "BD"}, true},
		{Request{Country: "IN"}, false},
		{Request{Country: "BD", AllowedRegions: []string{"bd-dhaka"}}, true},
		{Request{Country: "BD", AllowedRegions: []string{"bd-ctg"}}, false},
	} {
		if got := Eligible(c, tc.r); got != tc.want {
			t.Errorf("Eligible(%+v) = %v, want %v", tc.r, got, tc.want)
		}
	}
}

func TestEligibleRequiresEveryCondition(t *testing.T) {
	base := good("sg", 0, 10)
	if !Eligible(base, Request{}) {
		t.Fatal("baseline not eligible")
	}
	for name, mutate := range map[string]func(*Candidate){
		"not enrolled":        func(c *Candidate) { c.Enrolled = false },
		"disabled":            func(c *Candidate) { c.AdminState = "disabled" },
		"maintenance":         func(c *Candidate) { c.AdminState = "maintenance" },
		"draining":            func(c *Candidate) { c.AdminState = "draining" },
		"decommissioned":      func(c *Candidate) { c.Decommissioned = true },
		"unhealthy":           func(c *Candidate) { c.Health = "unhealthy" },
		"unknown health":      func(c *Candidate) { c.Health = "unknown" },
		"no stream":           func(c *Candidate) { c.StreamFresh = false },
		"old agent":           func(c *Candidate) { c.HasPeerCommands = false },
		"no engine":           func(c *Candidate) { c.HasEngine = false },
		"engine not allowed":  func(c *Candidate) { c.EngineAllowed = false },
		"no pool":             func(c *Candidate) { c.PoolSize = 0 },
		"subnet mismatch":     func(c *Candidate) { c.SubnetMatches = false },
		"ipv6 mismatch":       func(c *Candidate) { c.IPv6Mismatch = true },
		"engine out of sync":  func(c *Candidate) { c.OutOfSync = true },
		"dual without v6":     func(c *Candidate) { c.DualStack = true; c.PoolSizeV6 = 0 },
		"node full":           func(c *Candidate) { c.LivePeers = 10 },
		"pool full":           func(c *Candidate) { c.PoolSize = 3; c.LivePeers = 3; c.EngineLivePeers = 3 },
		"ipv6 pool full":      func(c *Candidate) { c.DualStack = true; c.PoolSizeV6 = 2; c.LivePeers = 2; c.EngineLivePeers = 2 },
		"node full elsewhere": func(c *Candidate) { c.LivePeers = 10; c.EngineLivePeers = 0 },
		"no max peers":        func(c *Candidate) { c.MaxPeers = 0 },
	} {
		c := base
		mutate(&c)
		if Eligible(c, Request{}) {
			t.Errorf("%s: eligible", name)
		}
	}
	// A dual-stack engine with room in both pools is eligible.
	dual := base
	dual.DualStack, dual.PoolSizeV6 = true, 254
	if !Eligible(dual, Request{}) {
		t.Error("dual stack engine not eligible")
	}
	if Eligible(base, Request{AllowedRegions: []string{"de"}}) || !Eligible(base, Request{AllowedRegions: []string{"de", "sg"}}) {
		t.Error("allowed regions")
	}
	if Eligible(base, Request{Region: "de"}) || !Eligible(base, Request{Region: "sg"}) {
		t.Error("requested region")
	}
	// Tiers: the node must serve the subscription's tier; the server list
	// (no tier) sees every node.
	premium := base
	premium.Tiers = []string{"business", "premium"}
	if Eligible(premium, Request{Tier: "standard"}) || !Eligible(premium, Request{Tier: "premium"}) || !Eligible(premium, Request{}) {
		t.Error("tiers")
	}
	// A peer already on the engine keeps its slot on a full node, but not on
	// one above capacity (max_peers lowered).
	full := good("sg", 10, 10)
	if Eligible(full, Request{}) || !Eligible(full, Request{HoldsSlot: true}) {
		t.Error("full node and an existing peer")
	}
	if over := good("sg", 11, 10); Eligible(over, Request{HoldsSlot: true}) {
		t.Error("over capacity")
	}
}

// TestPickNeverReturnsIneligible is a property test over random fleets of
// nodes with one or more engines.
func TestPickNeverReturnsIneligible(t *testing.T) {
	regions := []string{"sg", "de", "us-east"}
	states := []string{"enabled", "disabled", "maintenance", "draining"}
	healths := []string{"healthy", "unhealthy", "unknown"}
	tiers := []string{"standard", "premium"}
	prop := func(seed uint64, n uint8) bool {
		r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
		var fleet []Candidate
		for range int(n%12) + 1 {
			node := Candidate{
				NodeID: uuid.New(), RegionCode: regions[r.IntN(3)], Tiers: []string{tiers[r.IntN(2)]}, Enrolled: r.IntN(4) > 0,
				AdminState: states[r.IntN(4)], Health: healths[r.IntN(3)], StreamFresh: r.IntN(4) > 0,
				HasPeerCommands: r.IntN(4) > 0, MaxPeers: r.IntN(10) + 1, LivePeers: r.IntN(12),
			}
			for e := range r.IntN(3) + 1 {
				c := node
				c.EngineID = []string{"default", "alt", "eu2"}[e]
				c.EngineAllowed, c.HasEngine, c.SubnetMatches = r.IntN(4) > 0, r.IntN(4) > 0, r.IntN(4) > 0
				c.IPv6Mismatch, c.DualStack = r.IntN(5) == 0, r.IntN(2) == 0
				c.PoolSize, c.PoolSizeV6 = int64(r.IntN(10)), int64(r.IntN(10))
				c.EngineLivePeers = r.IntN(c.LivePeers + 1)
				fleet = append(fleet, c)
			}
		}
		req := Request{}
		if r.IntN(2) == 0 {
			req.AllowedRegions = []string{regions[r.IntN(3)]}
		}
		if r.IntN(3) == 0 {
			req.Region = regions[r.IntN(3)]
		}
		if r.IntN(2) == 0 {
			req.Tier = tiers[r.IntN(2)]
		}
		if r.IntN(2) == 0 {
			prev := fleet[r.IntN(len(fleet))]
			req.PreviousNode, req.PreviousEngine = prev.NodeID, prev.EngineID
		}
		pl, err := Pick(fleet, req, r)
		anyEligible := slices.ContainsFunc(fleet, func(c Candidate) bool { return Eligible(c, req) })
		if err != nil {
			return !anyEligible
		}
		i := slices.IndexFunc(fleet, func(c Candidate) bool { return c.NodeID == pl.NodeID && c.EngineID == pl.EngineID })
		return i >= 0 && Eligible(fleet[i], req)
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 3000}); err != nil {
		t.Fatal(err)
	}
}

func TestPickPrefersPreviousPlacementAndSpreadsLoad(t *testing.T) {
	a, b, c, d := good("sg", 0, 100), good("sg", 10, 100), good("sg", 20, 100), good("sg", 90, 100)
	fleet := []Candidate{d, c, b, a}
	rnd := rand.New(rand.NewPCG(1, 2))
	if pl, _ := Pick(fleet, Request{PreviousNode: d.NodeID}, rnd); pl.NodeID != d.NodeID || pl.EngineID != DefaultEngineID {
		t.Fatal("previous node not preferred")
	}
	// An ineligible previous node is ignored.
	full := d
	full.LivePeers, full.EngineLivePeers = 100, 100
	if pl, _ := Pick([]Candidate{full, a}, Request{PreviousNode: full.NodeID}, rnd); pl.NodeID != a.NodeID {
		t.Fatal("ineligible previous node chosen")
	}
	counts := map[uuid.UUID]int{}
	for range 3000 {
		pl, err := Pick(fleet, Request{}, rnd)
		if err != nil {
			t.Fatal(err)
		}
		counts[pl.NodeID]++
	}
	// Only the three least-loaded nodes are picked, the emptiest most often.
	if counts[d.NodeID] != 0 || counts[a.NodeID] <= counts[b.NodeID] || counts[b.NodeID] <= counts[c.NodeID] || counts[c.NodeID] == 0 {
		t.Fatalf("distribution: a=%d b=%d c=%d d=%d", counts[a.NodeID], counts[b.NodeID], counts[c.NodeID], counts[d.NodeID])
	}
	if _, err := Pick([]Candidate{full}, Request{}, rnd); !errors.Is(err, ErrNoEligibleNode) {
		t.Fatalf("no eligible: %v", err)
	}
}

func TestPickWithSeveralEngines(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 4))
	node := good("sg", 30, 100)
	def := node
	def.EngineLivePeers = 20
	alt := node
	alt.EngineID, alt.EngineLivePeers = "alt", 10
	other := good("sg", 0, 100)
	fleet := []Candidate{def, alt, other}

	// The previous engine wins; if it is gone, another engine of the same
	// node beats an emptier node.
	if pl, _ := Pick(fleet, Request{PreviousNode: node.NodeID, PreviousEngine: "alt"}, rnd); pl != (Placement{node.NodeID, "alt"}) {
		t.Fatalf("previous engine: %+v", pl)
	}
	altGone := alt
	altGone.HasEngine = false
	if pl, _ := Pick([]Candidate{def, altGone, other}, Request{PreviousNode: node.NodeID, PreviousEngine: "alt"}, rnd); pl != (Placement{node.NodeID, DefaultEngineID}) {
		t.Fatalf("same node other engine: %+v", pl)
	}
	// An empty previous engine means "default" (peers from before engines).
	if pl, _ := Pick(fleet, Request{PreviousNode: node.NodeID}, rnd); pl != (Placement{node.NodeID, DefaultEngineID}) {
		t.Fatalf("legacy previous engine: %+v", pl)
	}
	// The score multiplies node and engine room: the node is 30 % used, so
	// the empty node scores best; on that node "alt" (fewer peers) beats
	// "default".
	counts := map[Placement]int{}
	for range 2000 {
		pl, err := Pick(fleet, Request{}, rnd)
		if err != nil {
			t.Fatal(err)
		}
		counts[pl]++
	}
	if counts[Placement{other.NodeID, DefaultEngineID}] <= counts[Placement{node.NodeID, "alt"}] ||
		counts[Placement{node.NodeID, "alt"}] <= counts[Placement{node.NodeID, DefaultEngineID}] {
		t.Fatalf("distribution %v", counts)
	}
	// A node's max_peers is shared by all its engines.
	fullNode := []Candidate{def, alt}
	for i := range fullNode {
		fullNode[i].LivePeers = 100
	}
	if _, err := Pick(fullNode, Request{}, rnd); !errors.Is(err, ErrNoEligibleNode) {
		t.Fatalf("full node with two engines: %v", err)
	}
}
