package scheduler

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/geo"
)

// fleetCand is a fleet node's candidate at longitude lon (see origin): a
// fleet node is never Eligible for a session peer, which PlaceFleet must
// not care about.
func fleetCand(region string, lon float64) Candidate {
	c := at(good(region, 0, 1000), lon)
	c.FleetNode = true
	return c
}

func fleetNodes(cands ...Candidate) []FleetNode {
	out := make([]FleetNode, len(cands))
	for i, c := range cands {
		out[i] = FleetNode{NodeID: c.NodeID, RegionCode: c.RegionCode}
	}
	return out
}

func ids(cands ...Candidate) []uuid.UUID {
	out := make([]uuid.UUID, len(cands))
	for i, c := range cands {
		out[i] = c.NodeID
	}
	return out
}

func fleetCount(t *testing.T, s *Scheduler, outcome string) float64 {
	t.Helper()
	return testutil.ToFloat64(s.metrics.fleet.WithLabelValues(outcome))
}

func TestPlaceFleetLegacyAndUnknownLocation(t *testing.T) {
	near, far := fleetCand("in", 10), fleetCand("de", 60)
	cands := []Candidate{near, far}
	nodes := fleetNodes(far, near)

	legacy, _ := newGeo(t, ModeLegacy, 1)
	if got := legacy.PlaceFleet(cands, nodes, uuid.Nil, origin); got != nil {
		t.Fatalf("legacy: %v, want nil", got)
	}
	s, _ := newGeo(t, ModeGeo, 1)
	for name, c := range map[string]geo.Client{
		"unknown":       {},
		"invalid point": {Known: true, Point: geo.Point{Lat: 200}},
	} {
		if got := s.PlaceFleet(cands, nodes, far.NodeID, c); got != nil {
			t.Fatalf("%s: %v, want nil", name, got)
		}
	}
	if n := fleetCount(t, s, FleetNoLocation); n != 2 {
		t.Fatalf("no_location = %v, want 2", n)
	}
	if got := s.PlaceFleet(cands, nil, uuid.Nil, origin); got != nil {
		t.Fatalf("no nodes: %v", got)
	}
}

func TestPlaceFleetNearest(t *testing.T) {
	a, b, c := fleetCand("a", 10), fleetCand("b", 20), fleetCand("c", 40) // 32, 54, 99 ms
	s, _ := newGeo(t, ModeGeo, 1)

	// The band is a and b (within 30 ms of a); equal load keeps the
	// preference order, so the device's preferred band node comes first
	// and c, outside the band, last.
	got := s.PlaceFleet([]Candidate{a, b, c}, fleetNodes(c, b, a), uuid.Nil, origin)
	if want := ids(b, a, c); !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	got = s.PlaceFleet([]Candidate{a, b, c}, fleetNodes(c, a, b), uuid.Nil, origin)
	if want := ids(a, b, c); !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if n := fleetCount(t, s, FleetNearest); n != 2 {
		t.Fatalf("nearest = %v, want 2", n)
	}

	// The fleet flag does not matter: fleet nodes are never Eligible for
	// a session peer.
	if Eligible(a, Request{}) {
		t.Fatal("a fleet node is eligible for a session peer")
	}
}

func TestPlaceFleetLoadAndLimits(t *testing.T) {
	a1, a2 := fleetCand("a", 10), fleetCand("a", 10.5)
	far := fleetCand("c", 40)
	s, _ := newGeo(t, ModeGeo, 1)
	nodes := func(cs ...Candidate) []FleetNode { return fleetNodes(cs...) }

	// Within the band the higher load factor wins over the preference.
	busy := loaded(a1, 85, 0.2, 0.1) // factor 0.6
	got := s.PlaceFleet([]Candidate{busy, a2, far}, nodes(busy, a2, far), uuid.Nil, origin)
	if want := ids(a2, busy, far); !slices.Equal(got, want) {
		t.Fatalf("load: %v, want %v", got, want)
	}
	// Over a hard limit: out of the band, so after it.
	over := loaded(a1, 99, 0.2, 0.1)
	got = s.PlaceFleet([]Candidate{over, a2, far}, nodes(over, a2, far), uuid.Nil, origin)
	if got[0] != a2.NodeID {
		t.Fatalf("limits: %v, want a2 first", got)
	}
	// Failing its probe while another passes: out of the band too, and
	// the band is measured from the placeable nodes (far is then alone).
	failing := a1
	failing.ProbeFailing = true
	got = s.PlaceFleet([]Candidate{failing, far}, nodes(failing, far), uuid.Nil, origin)
	if want := ids(far, failing); !slices.Equal(got, want) {
		t.Fatalf("probe: %v, want %v", got, want)
	}
	// Every node over a limit: relaxed, the legacy choice stands.
	if got := s.PlaceFleet([]Candidate{over}, nodes(over), uuid.Nil, origin); got != nil {
		t.Fatalf("relaxed: %v", got)
	}
	if n := fleetCount(t, s, FleetRelaxed); n != 1 {
		t.Fatalf("relaxed = %v, want 1", n)
	}
}

func TestPlaceFleetCurrentNode(t *testing.T) {
	a1, a2, b := fleetCand("a", 10), fleetCand("a", 10.5), fleetCand("b", 20)
	mid := fleetCand("m", 40) // 99 ms: 67 ms above a, within MoveRTT
	far := fleetCand("f", 60) // 143 ms: 111 ms above a
	all := []Candidate{a1, a2, b, mid, far}
	s, _ := newGeo(t, ModeGeo, 1)

	for _, tc := range []struct {
		name    string
		cands   []Candidate
		current Candidate
		first   uuid.UUID
		outcome string
	}{
		{"kept in band", all, b, b.NodeID, FleetKept},
		{"kept outside band within MoveRTT", all, mid, mid.NodeID, FleetKept},
		{"moved for distance", all, far, a1.NodeID, FleetMovedDistance},
		{"moved for limits", replaceCand(all, loaded(a1, 99, 0, 0)), a1, a2.NodeID, FleetMovedLimits},
		{"moved for probe", replaceCand(all, probeFailing(a1)), a1, a2.NodeID, FleetMovedProbe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := fleetCount(t, s, tc.outcome)
			got := s.PlaceFleet(tc.cands, fleetNodes(tc.cands...), tc.current.NodeID, origin)
			if len(got) != len(tc.cands) || got[0] != tc.first {
				t.Fatalf("order %v, want %v first", got, tc.first)
			}
			switch tc.outcome {
			case FleetMovedDistance:
				// After the band (a1, a2, b), before mid outside it.
				if want := ids(a1, a2, b, far, mid); !slices.Equal(got, want) {
					t.Fatalf("distance move: %v, want the band, then its node, then the rest %v", got, want)
				}
			case FleetMovedLimits, FleetMovedProbe:
				if got[len(got)-1] != tc.current.NodeID {
					t.Fatalf("a device that moves off an unsound node falls back on it last: %v", got)
				}
			}
			if fleetCount(t, s, tc.outcome) != before+1 {
				t.Fatalf("%s not counted", tc.outcome)
			}
		})
	}

	// Over a limit but no other node could take it: kept (moveFrom), and
	// the band is empty only when every node is over a limit.
	only := loaded(a1, 99, 0, 0)
	if got := s.PlaceFleet([]Candidate{only}, fleetNodes(only), only.NodeID, origin); got != nil {
		t.Fatalf("only node over its limit: %v, want relaxed (nil)", got)
	}
	// A current node that is not usable any more is ignored.
	gone := uuid.New()
	got := s.PlaceFleet(all, fleetNodes(all...), gone, origin)
	if slices.Contains(got, gone) || got[0] != a1.NodeID {
		t.Fatalf("unusable current: %v", got)
	}
}

func TestPlaceFleetNodesWithoutCandidateRow(t *testing.T) {
	a := fleetCand("a", 10)
	bare := FleetNode{NodeID: uuid.New(), RegionCode: "x"}
	s, _ := newGeo(t, ModeGeo, 1)

	// A node of unknown position is outside the band while another has a
	// position, but is still offered as a fallback.
	got := s.PlaceFleet([]Candidate{a}, []FleetNode{bare, {NodeID: a.NodeID, RegionCode: "a"}}, uuid.Nil, origin)
	if want := []uuid.UUID{a.NodeID, bare.NodeID}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	// With no position anywhere, every placeable node is in the band.
	got = s.PlaceFleet(nil, []FleetNode{bare}, uuid.Nil, origin)
	if want := []uuid.UUID{bare.NodeID}; !slices.Equal(got, want) {
		t.Fatalf("no positions: %v", got)
	}
}

func TestPlaceFleetOrderIsPermutation(t *testing.T) {
	var cands []Candidate
	for i := range 12 {
		c := fleetCand(string(rune('a'+i%4)), float64(5+i*7))
		switch i % 5 {
		case 1:
			c = loaded(c, 90, 0.9, 0.7)
		case 2:
			c = loaded(c, 99, 0, 0)
		case 3:
			c.ProbeFailing = true
		}
		cands = append(cands, c)
	}
	s, _ := newGeo(t, ModeGeo, 1)
	nodes := fleetNodes(cands...)
	for _, cur := range append(ids(cands...), uuid.Nil) {
		got := s.PlaceFleet(cands, nodes, cur, origin)
		if got == nil {
			t.Fatal("nil order")
		}
		sorted := slices.Clone(got)
		slices.SortFunc(sorted, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		want := ids(cands...)
		slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		if !slices.Equal(sorted, want) {
			t.Fatalf("current %v: order %v is not a permutation of the nodes", cur, got)
		}
	}
}

func TestPlaceFleetShadow(t *testing.T) {
	near, far := fleetCand("in", 10), fleetCand("de", 60)
	s, reg := newGeo(t, ModeShadow, 1)
	cands := []Candidate{near, far}

	// Legacy keeps the device on far; geo would choose near.
	if got := s.PlaceFleet(cands, fleetNodes(far, near), far.NodeID, origin); got != nil {
		t.Fatalf("shadow changed the choice: %v", got)
	}
	// Legacy's first connect takes the first by preference (near); geo agrees.
	if got := s.PlaceFleet(cands, fleetNodes(near, far), uuid.Nil, origin); got != nil {
		t.Fatalf("shadow changed the choice: %v", got)
	}
	// Unknown location: nothing recorded.
	s.PlaceFleet(cands, fleetNodes(far, near), far.NodeID, geo.Client{})

	if a, d := testutil.ToFloat64(s.metrics.fleetShadow.WithLabelValues("true")),
		testutil.ToFloat64(s.metrics.fleetShadow.WithLabelValues("false")); a != 1 || d != 1 {
		t.Fatalf("agree %v, disagree %v; want 1, 1", a, d)
	}
	if n := testutil.CollectAndCount(s.metrics.fleetRTTSaved); n != 1 {
		t.Fatalf("rtt histogram series %d", n)
	}
	for _, o := range fleetOutcomes {
		if fleetCount(t, s, o) != 0 {
			t.Fatalf("shadow counted placement outcome %s", o)
		}
	}
	// The series exist from the start (registered and initialised).
	if n, err := testutil.GatherAndCount(reg, "routevpn_scheduler_fleet_placements_total",
		"routevpn_scheduler_fleet_shadow_total", "routevpn_scheduler_fleet_shadow_rtt_saved_ms"); err != nil ||
		n != len(fleetOutcomes)+2+1 {
		t.Fatalf("gathered %d series (%v)", n, err)
	}
}

func replaceCand(cands []Candidate, c Candidate) []Candidate {
	out := slices.Clone(cands)
	for i := range out {
		if out[i].NodeID == c.NodeID {
			out[i] = c
		}
	}
	return out
}

func probeFailing(c Candidate) Candidate {
	c.ProbeFailing = true
	return c
}
