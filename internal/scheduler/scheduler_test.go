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
	return Candidate{NodeID: uuid.New(), RegionCode: region, Enrolled: true, AdminState: "enabled", Health: "healthy",
		StreamFresh: true, HasPeerCommands: true, HasEngine: true, SubnetMatches: true, PoolSize: 253, MaxPeers: max, LivePeers: live}
}

func TestEligibleRequiresEveryCondition(t *testing.T) {
	base := good("sg", 0, 10)
	if !Eligible(base, Request{}) {
		t.Fatal("baseline not eligible")
	}
	for name, mutate := range map[string]func(*Candidate){
		"not enrolled":   func(c *Candidate) { c.Enrolled = false },
		"disabled":       func(c *Candidate) { c.AdminState = "disabled" },
		"maintenance":    func(c *Candidate) { c.AdminState = "maintenance" },
		"draining":       func(c *Candidate) { c.AdminState = "draining" },
		"unhealthy":      func(c *Candidate) { c.Health = "unhealthy" },
		"unknown health": func(c *Candidate) { c.Health = "unknown" },
		"no stream":      func(c *Candidate) { c.StreamFresh = false },
		"old agent":      func(c *Candidate) { c.HasPeerCommands = false },
		"no engine":      func(c *Candidate) { c.HasEngine = false },
		"no pool":        func(c *Candidate) { c.PoolSize = 0 },
		"full":           func(c *Candidate) { c.LivePeers = 10 },
		"pool full":      func(c *Candidate) { c.PoolSize = 3; c.LivePeers = 3 },
	} {
		c := base
		mutate(&c)
		if Eligible(c, Request{}) {
			t.Errorf("%s: eligible", name)
		}
	}
	if Eligible(base, Request{AllowedRegions: []string{"de"}}) || !Eligible(base, Request{AllowedRegions: []string{"de", "sg"}}) {
		t.Error("allowed regions")
	}
	if Eligible(base, Request{Region: "de"}) || !Eligible(base, Request{Region: "sg"}) {
		t.Error("requested region")
	}
	// A peer already on the node keeps its slot on a full node, but not on
	// one above capacity (max_peers lowered).
	full := good("sg", 10, 10)
	if Eligible(full, Request{}) || !Eligible(full, Request{HoldsSlot: true}) {
		t.Error("full node and an existing peer")
	}
	if over := good("sg", 11, 10); Eligible(over, Request{HoldsSlot: true}) {
		t.Error("over capacity")
	}
}

// TestPickNeverReturnsIneligible is a property test over random fleets.
func TestPickNeverReturnsIneligible(t *testing.T) {
	regions := []string{"sg", "de", "us-east"}
	states := []string{"enabled", "disabled", "maintenance", "draining"}
	healths := []string{"healthy", "unhealthy", "unknown"}
	prop := func(seed uint64, n uint8) bool {
		r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
		var fleet []Candidate
		for range int(n%20) + 1 {
			c := Candidate{
				NodeID: uuid.New(), RegionCode: regions[r.IntN(3)], Enrolled: r.IntN(4) > 0,
				AdminState: states[r.IntN(4)], Health: healths[r.IntN(3)], StreamFresh: r.IntN(4) > 0,
				HasPeerCommands: r.IntN(4) > 0, HasEngine: r.IntN(4) > 0, SubnetMatches: r.IntN(4) > 0, PoolSize: int64(r.IntN(10)),
				MaxPeers: r.IntN(10) + 1, LivePeers: r.IntN(12),
			}
			fleet = append(fleet, c)
		}
		req := Request{}
		if r.IntN(2) == 0 {
			req.AllowedRegions = []string{regions[r.IntN(3)]}
		}
		if r.IntN(3) == 0 {
			req.Region = regions[r.IntN(3)]
		}
		if r.IntN(2) == 0 {
			req.PreviousNode = fleet[r.IntN(len(fleet))].NodeID
		}
		id, err := Pick(fleet, req, r)
		anyEligible := slices.ContainsFunc(fleet, func(c Candidate) bool { return Eligible(c, req) })
		if err != nil {
			return !anyEligible
		}
		i := slices.IndexFunc(fleet, func(c Candidate) bool { return c.NodeID == id })
		return i >= 0 && Eligible(fleet[i], req)
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 3000}); err != nil {
		t.Fatal(err)
	}
}

func TestPickPrefersPreviousNodeAndSpreadsLoad(t *testing.T) {
	a, b, c, d := good("sg", 0, 100), good("sg", 10, 100), good("sg", 20, 100), good("sg", 90, 100)
	fleet := []Candidate{d, c, b, a}
	rnd := rand.New(rand.NewPCG(1, 2))
	if id, _ := Pick(fleet, Request{PreviousNode: d.NodeID}, rnd); id != d.NodeID {
		t.Fatal("previous node not preferred")
	}
	// An ineligible previous node is ignored.
	full := d
	full.LivePeers = 100
	if id, _ := Pick([]Candidate{full, a}, Request{PreviousNode: full.NodeID}, rnd); id != a.NodeID {
		t.Fatal("ineligible previous node chosen")
	}
	counts := map[uuid.UUID]int{}
	for range 3000 {
		id, err := Pick(fleet, Request{}, rnd)
		if err != nil {
			t.Fatal(err)
		}
		counts[id]++
	}
	// Only the three least-loaded nodes are picked, the emptiest most often.
	if counts[d.NodeID] != 0 || counts[a.NodeID] <= counts[b.NodeID] || counts[b.NodeID] <= counts[c.NodeID] || counts[c.NodeID] == 0 {
		t.Fatalf("distribution: a=%d b=%d c=%d d=%d", counts[a.NodeID], counts[b.NodeID], counts[c.NodeID], counts[d.NodeID])
	}
	if _, err := Pick([]Candidate{full}, Request{}, rnd); !errors.Is(err, ErrNoEligibleNode) {
		t.Fatalf("no eligible: %v", err)
	}
}
