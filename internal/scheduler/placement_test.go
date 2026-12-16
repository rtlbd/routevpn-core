package scheduler

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/geo"
)

// The geo tests put the client at (0, 0) and nodes on the equator: a node
// at longitude d degrees is about 111.2·d km away, an estimated round trip
// of about 10 + 2.224·d ms (10°: 32 ms, 20°: 54 ms, 40°: 99 ms, 60°:
// 143 ms).
var origin = geo.Client{Known: true, Precise: true}

func at(c Candidate, lon float64) Candidate {
	c.Position, c.HasPosition = geo.Point{Lon: lon}, true
	return c
}

func loaded(c Candidate, cpu, mem, uplink float64) Candidate {
	c.HasLoad, c.CPU, c.MemoryRatio, c.UplinkRatio = true, cpu, mem, uplink
	return c
}

func newGeo(t *testing.T, mode Mode, seed uint64) (*Scheduler, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	s, err := NewWithOptions(Options{Mode: mode, Registerer: reg, Rand: seededSource(seed)})
	if err != nil {
		t.Fatal(err)
	}
	return s, reg
}

// spread picks n times and counts the chosen nodes.
func spread(t *testing.T, s *Scheduler, fleet []Candidate, r Request, n int) map[uuid.UUID]int {
	t.Helper()
	counts := map[uuid.UUID]int{}
	for range n {
		pl, err := s.Pick(fleet, r)
		if err != nil {
			t.Fatal(err)
		}
		counts[pl.NodeID]++
	}
	return counts
}

func TestParseMode(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Mode
		err  bool
	}{
		{"legacy", ModeLegacy, false},
		{"shadow", ModeShadow, false},
		{"geo", ModeGeo, false},
		{" GEO ", ModeGeo, false},
		{"Shadow", ModeShadow, false},
		{"", "", true},
		{"auto", "", true},
		{"geo2", "", true},
	} {
		got, err := ParseMode(tc.in)
		if (err != nil) != tc.err || got != tc.want {
			t.Errorf("ParseMode(%q) = %q, %v", tc.in, got, err)
		}
	}
}

func TestLimitsValidate(t *testing.T) {
	if err := DefaultLimits().Validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	d := DefaultLimits()
	if d.CPUMax != 95 || d.MemoryMax != 0.95 || d.UplinkMax != 0.90 || d.NearBand != 30*time.Millisecond || d.MoveRTT != 80*time.Millisecond {
		t.Fatalf("defaults %+v", d)
	}
	for name, tc := range map[string]struct {
		mutate func(*Limits)
		want   string
	}{
		"cpu zero":         {func(l *Limits) { l.CPUMax = 0 }, "CPU limit"},
		"cpu above 100":    {func(l *Limits) { l.CPUMax = 101 }, "CPU limit"},
		"cpu NaN":          {func(l *Limits) { l.CPUMax = math.NaN() }, "CPU limit"},
		"memory above 1":   {func(l *Limits) { l.MemoryMax = 1.5 }, "memory limit"},
		"memory negative":  {func(l *Limits) { l.MemoryMax = -0.1 }, "memory limit"},
		"uplink zero":      {func(l *Limits) { l.UplinkMax = 0 }, "uplink limit"},
		"uplink NaN":       {func(l *Limits) { l.UplinkMax = math.NaN() }, "uplink limit"},
		"band zero":        {func(l *Limits) { l.NearBand = 0 }, "near band"},
		"band too wide":    {func(l *Limits) { l.NearBand = 2 * time.Second }, "near band"},
		"move zero":        {func(l *Limits) { l.MoveRTT = 0 }, "move threshold"},
		"move below band":  {func(l *Limits) { l.MoveRTT = 20 * time.Millisecond }, "below the near band"},
		"move too large":   {func(l *Limits) { l.MoveRTT = 5 * time.Second }, "move threshold"},
		"limits at bounds": {func(l *Limits) { l.CPUMax, l.MemoryMax, l.UplinkMax, l.MoveRTT = 100, 1, 1, 30*time.Millisecond }, ""},
	} {
		l := DefaultLimits()
		tc.mutate(&l)
		err := l.Validate()
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestNewWithOptions(t *testing.T) {
	s, err := NewWithOptions(Options{})
	if err != nil || s.Mode() != ModeLegacy || s.limits != DefaultLimits() {
		t.Fatalf("zero options: %v %v %+v", err, s.Mode(), s.limits)
	}
	if _, err := NewWithOptions(Options{Mode: "fast"}); err == nil {
		t.Error("unknown mode accepted")
	}
	if _, err := NewWithOptions(Options{Mode: ModeGeo, Limits: Limits{CPUMax: 50}}); err == nil {
		t.Error("invalid limits accepted")
	}
	custom := DefaultLimits()
	custom.NearBand = 10 * time.Millisecond
	if s, err := NewWithOptions(Options{Mode: ModeGeo, Limits: custom}); err != nil || s.limits != custom {
		t.Errorf("custom limits: %v", err)
	}
	reg := prometheus.NewRegistry()
	if _, err := NewWithOptions(Options{Mode: ModeShadow, Registerer: reg}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWithOptions(Options{Mode: ModeShadow, Registerer: reg}); err == nil {
		t.Error("registered twice")
	}
	// The series exist before the first decision.
	if n, err := testutil.GatherAndCount(reg, "routevpn_scheduler_moves_total", "routevpn_scheduler_shadow_total",
		"routevpn_scheduler_decisions_total"); err != nil || n != 4+2+1 {
		t.Errorf("initial series: %d %v", n, err)
	}
	for _, s := range []*Scheduler{New(), NewSeeded(1)} {
		if s.Mode() != ModeLegacy {
			t.Error("New/NewSeeded not legacy")
		}
	}
}

func TestLoadFactorAndLimits(t *testing.T) {
	base := good("sg", 0, 10)
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	for _, tc := range []struct {
		name   string
		c      Candidate
		factor float64
		within bool
	}{
		{"no load data", base, 1, true},
		// Values without HasLoad are ignored (the query leaves them 0).
		{"stale figures ignored", func() Candidate { c := base; c.CPU, c.MemoryRatio, c.UplinkRatio = 99, 0.99, 0.99; return c }(), 1, true},
		{"idle", loaded(base, 10, 0.2, 0.1), 1, true},
		{"cpu at knee", loaded(base, 70, 0, 0), 1, true},
		{"cpu 85", loaded(base, 85, 0, 0), 0.6, true},
		{"cpu at limit", loaded(base, 95, 0, 0), 1 - 25.0/30*0.8, true},
		{"cpu over limit", loaded(base, 95.5, 0, 0), 1 - 25.5/30*0.8, false},
		{"cpu 100 floor", loaded(base, 100, 0, 0), 0.2, false},
		{"memory 0.85", loaded(base, 0, 0.85, 0), 1, true},
		{"memory high", loaded(base, 0, 0.9, 0), 0.5, true},
		{"memory over limit", loaded(base, 0, 0.96, 0), 0.5, false},
		{"uplink 0.75", loaded(base, 0, 0, 0.75), 0.6, true},
		{"uplink at limit", loaded(base, 0, 0, 0.9), 0.2, true},
		{"uplink saturated floor", loaded(base, 0, 0, 1), 0.2, false},
		{"probe failing", func() Candidate { c := base; c.ProbeFailing = true; return c }(), 0.05, true},
		{"just booted", func() Candidate { c := base; c.JustBooted = true; return c }(), 0.5, true},
		{"everything", func() Candidate {
			c := loaded(base, 85, 0.9, 0.75)
			c.ProbeFailing, c.JustBooted = true, true
			return c
		}(), 0.6 * 0.5 * 0.6 * 0.05 * 0.5, true},
	} {
		if f := loadFactor(tc.c); !near(f, tc.factor) {
			t.Errorf("%s: factor %v, want %v", tc.name, f, tc.factor)
		}
		if w := withinLimits(tc.c, DefaultLimits()); w != tc.within {
			t.Errorf("%s: within %v", tc.name, w)
		}
		if !near(geoScore(tc.c), score(tc.c)*tc.factor) {
			t.Errorf("%s: geo score", tc.name)
		}
	}
}

func TestNodePosition(t *testing.T) {
	lat, lon := 1.29, 103.85
	if p, ok := nodePosition(&lat, &lon, "DE"); !ok || p != (geo.Point{Lat: lat, Lon: lon}) {
		t.Errorf("own position: %v %v", p, ok)
	}
	de, _ := geo.CountryCentroid("DE")
	if p, ok := nodePosition(nil, nil, "DE"); !ok || p != de {
		t.Errorf("centroid: %v %v", p, ok)
	}
	if p, ok := nodePosition(&lat, nil, "de"); !ok || p != de {
		t.Errorf("half a position: %v %v", p, ok)
	}
	bad := 200.0
	if p, ok := nodePosition(&lat, &bad, "DE"); !ok || p != de {
		t.Errorf("invalid position: %v %v", p, ok)
	}
	if _, ok := nodePosition(nil, nil, "ZZ"); ok {
		t.Error("unknown country has a position")
	}
}

// geoFleet: regions a (10°, two nodes), b (20°, inside the 30 ms band) and
// c (40°, outside it).
func geoFleet() (a1, a2, b, c Candidate) {
	return at(good("a", 0, 100), 10), at(good("a", 0, 100), 10.5), at(good("b", 0, 100), 20), at(good("c", 0, 100), 40)
}

func TestGeoPickStageA(t *testing.T) {
	a1, a2, b, c := geoFleet()
	fleet := []Candidate{c, b, a2, a1}
	s, reg := newGeo(t, ModeGeo, 1)

	// Auto with a known location: the near band (a and b) only.
	counts := spread(t, s, fleet, Request{Client: origin}, 3000)
	if counts[c.NodeID] != 0 || counts[a1.NodeID] == 0 || counts[a2.NodeID] == 0 || counts[b.NodeID] == 0 {
		t.Fatalf("near band: %v", counts)
	}
	// A narrower band leaves b out.
	narrow := DefaultLimits()
	narrow.NearBand = 10 * time.Millisecond
	sn, err := NewWithOptions(Options{Mode: ModeGeo, Limits: narrow, Rand: seededSource(2)})
	if err != nil {
		t.Fatal(err)
	}
	if counts := spread(t, sn, fleet, Request{Client: origin}, 500); counts[b.NodeID] != 0 || counts[c.NodeID] != 0 {
		t.Fatalf("narrow band: %v", counts)
	}
	// From the other side of the world (lon 40 is nearest), c wins.
	far := geo.Client{Known: true, Point: geo.Point{Lon: 45}}
	if counts := spread(t, s, fleet, Request{Client: far}, 500); counts[c.NodeID] != 500 {
		t.Fatalf("client near c: %v", counts)
	}
	// Unknown location, an invalid point or an explicit region: every
	// eligible region takes part (stage A is skipped).
	for name, r := range map[string]Request{
		"unknown":  {},
		"invalid":  {Client: geo.Client{Known: true, Point: geo.Point{Lat: 100}}},
		"no flag":  {Client: geo.Client{Point: geo.Point{Lon: 10}}},
		"region c": {Client: origin, Region: "c"},
	} {
		// Three nodes: all of them are in the top TopK.
		counts := spread(t, s, []Candidate{c, b, a1}, r, 3000)
		if counts[c.NodeID] == 0 {
			t.Errorf("%s: far region never chosen: %v", name, counts)
		}
		if name == "region c" && counts[c.NodeID] != 3000 {
			t.Errorf("region c: %v", counts)
		}
	}
	// Allowed regions apply before stage A: without a and b, c is nearest.
	if counts := spread(t, s, fleet, Request{Client: origin, AllowedRegions: []string{"c"}}, 100); counts[c.NodeID] != 100 {
		t.Fatalf("allowed regions: %v", counts)
	}
	if v := testutil.ToFloat64(s.metrics.decisions.WithLabelValues("geo")); v != 3000+500+4*3000+100 {
		t.Errorf("decisions %v", v)
	}
	if v := testutil.ToFloat64(s.metrics.relaxed); v != 0 {
		t.Errorf("relaxed %v", v)
	}
	if _, err := reg.Gather(); err != nil {
		t.Fatal(err)
	}
}

func TestGeoPickWidensTheBand(t *testing.T) {
	a1, a2, b, c := geoFleet()
	unknown := good("u", 0, 100) // no position: unknown distance
	busyA1, busyA2 := loaded(a1, 99, 0.3, 0.1), loaded(a2, 20, 0.97, 0.1)
	busyB := loaded(b, 20, 0.3, 0.95)
	s, _ := newGeo(t, ModeGeo, 3)

	// a and b are over a limit: the band widens to c, never to u.
	fleet := []Candidate{busyA1, busyA2, busyB, c, unknown}
	if counts := spread(t, s, fleet, Request{Client: origin}, 300); counts[c.NodeID] != 300 {
		t.Fatalf("widened band: %v", counts)
	}
	// c over its limit too: only the region of unknown distance is left.
	busyC := loaded(c, 96, 0, 0)
	fleet = []Candidate{busyA1, busyA2, busyB, busyC, unknown}
	if counts := spread(t, s, fleet, Request{Client: origin}, 300); counts[unknown.NodeID] != 300 {
		t.Fatalf("unknown region: %v", counts)
	}
	// A node without load data is neither excluded nor penalised: it wins
	// its region against a busy one.
	fleet = []Candidate{busyA1, a2, c}
	if counts := spread(t, s, fleet, Request{Client: origin}, 300); counts[a2.NodeID] != 300 {
		t.Fatalf("no load data: %v", counts)
	}
	// Regions of unknown distance are in the near band when no region has a
	// position at all.
	fleet = []Candidate{unknown, good("v", 0, 100)}
	if counts := spread(t, s, fleet, Request{Client: origin}, 300); len(counts) != 2 {
		t.Fatalf("no positions: %v", counts)
	}
	if v := testutil.ToFloat64(s.metrics.relaxed); v != 0 {
		t.Errorf("relaxed %v", v)
	}
}

func TestGeoPickRelaxesLimits(t *testing.T) {
	a1, _, b, _ := geoFleet()
	fleet := []Candidate{loaded(a1, 99, 0, 0), loaded(b, 0, 0.99, 0)}
	s, reg := newGeo(t, ModeGeo, 4)
	want := seededSource(4)
	for i := range 50 {
		pl, err := s.Pick(fleet, Request{Client: origin})
		if err != nil {
			t.Fatal(err)
		}
		// The legacy algorithm, with the same random draws.
		if exp, _ := Pick(fleet, Request{Client: origin}, want); pl != exp {
			t.Fatalf("pick %d: %+v, legacy %+v", i, pl, exp)
		}
	}
	if v := testutil.ToFloat64(s.metrics.relaxed); v != 50 {
		t.Errorf("relaxed %v", v)
	}
	// Nothing eligible is still an error, and not a relaxation.
	full := a1
	full.LivePeers, full.EngineLivePeers = 100, 100
	if _, err := s.Pick([]Candidate{full}, Request{Client: origin}); !errors.Is(err, ErrNoEligibleNode) {
		t.Fatalf("no eligible: %v", err)
	}
	if _, err := s.Pick(nil, Request{}); !errors.Is(err, ErrNoEligibleNode) {
		t.Fatalf("no candidates: %v", err)
	}
	if n, err := testutil.GatherAndCount(reg, "routevpn_scheduler_limits_relaxed_total"); err != nil || n != 1 {
		t.Fatalf("relaxed series: %d %v", n, err)
	}
	if v := testutil.ToFloat64(s.metrics.relaxed); v != 50 {
		t.Errorf("relaxed after errors %v", v)
	}
}

func TestGeoPickPenalties(t *testing.T) {
	healthy := at(good("a", 0, 100), 10)
	for name, mutate := range map[string]func(*Candidate){
		"probe failing": func(c *Candidate) { c.ProbeFailing = true },
		"busy cpu":      func(c *Candidate) { *c = loaded(*c, 94, 0, 0) },
		"busy uplink":   func(c *Candidate) { *c = loaded(*c, 0, 0, 0.88) },
		"memory":        func(c *Candidate) { *c = loaded(*c, 0, 0.9, 0) },
		"just booted":   func(c *Candidate) { c.JustBooted = true },
	} {
		worse := at(good("a", 0, 100), 10)
		mutate(&worse)
		s, _ := newGeo(t, ModeGeo, 5)
		counts := spread(t, s, []Candidate{worse, healthy}, Request{Client: origin}, 4000)
		// Weighted draw: the share follows the factor (at most 0.5). A
		// probe-failing node is left out while another node passes.
		if name == "probe failing" {
			if counts[worse.NodeID] != 0 {
				t.Errorf("%s: %v", name, counts)
			}
			continue
		}
		if counts[worse.NodeID] == 0 || float64(counts[worse.NodeID]) > 0.6*float64(counts[healthy.NodeID]) {
			t.Errorf("%s: %v", name, counts)
		}
	}
	// A probe-failing node still takes customers when it is the only one.
	only := at(good("a", 0, 100), 10)
	only.ProbeFailing = true
	s, _ := newGeo(t, ModeGeo, 6)
	if pl, err := s.Pick([]Candidate{only}, Request{Client: origin}); err != nil || pl.NodeID != only.NodeID {
		t.Fatalf("only node: %v %v", pl, err)
	}
}

func TestGeoPickPreviousPlacement(t *testing.T) {
	a1, a2, b, c := geoFleet()
	alt := a2
	alt.EngineID = "alt"
	fleet := []Candidate{a1, a2, alt, b, c}
	for name, tc := range map[string]struct {
		fleet []Candidate
		prev  Placement
		want  Placement // zero: anything but prev's node
	}{
		"previous engine":               {fleet, Placement{a2.NodeID, "alt"}, Placement{a2.NodeID, "alt"}},
		"previous node in band":         {fleet, Placement{b.NodeID, DefaultEngineID}, Placement{b.NodeID, DefaultEngineID}},
		"empty engine means default":    {fleet, Placement{a2.NodeID, ""}, Placement{a2.NodeID, DefaultEngineID}},
		"same node other engine":        {[]Candidate{a1, alt, b}, Placement{a2.NodeID, DefaultEngineID}, Placement{a2.NodeID, "alt"}},
		"previous just booted":          {[]Candidate{a1, func() Candidate { x := b; x.JustBooted = true; return x }()}, Placement{b.NodeID, DefaultEngineID}, Placement{b.NodeID, DefaultEngineID}},
		"previous outside band":         {fleet, Placement{c.NodeID, DefaultEngineID}, Placement{}},
		"previous over a limit":         {[]Candidate{a1, loaded(b, 99, 0, 0)}, Placement{b.NodeID, DefaultEngineID}, Placement{}},
		"previous ineligible":           {[]Candidate{a1, func() Candidate { x := b; x.Health = "unhealthy"; return x }()}, Placement{b.NodeID, DefaultEngineID}, Placement{}},
		"relaxed keeps legacy sticking": {[]Candidate{loaded(a1, 99, 0, 0), loaded(c, 99, 0, 0)}, Placement{c.NodeID, DefaultEngineID}, Placement{c.NodeID, DefaultEngineID}},
	} {
		s, _ := newGeo(t, ModeGeo, 7)
		r := Request{Client: origin, PreviousNode: tc.prev.NodeID, PreviousEngine: tc.prev.EngineID}
		for range 200 {
			pl, err := s.Pick(tc.fleet, r)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if tc.want != (Placement{}) && pl != tc.want || tc.want == (Placement{}) && pl.NodeID == tc.prev.NodeID {
				t.Fatalf("%s: %+v", name, pl)
			}
		}
	}
	// A probe-failing previous node is not preferred while another node
	// passes its probe (ShouldMove moved the device off it); when every
	// node fails, it is.
	failing := b
	failing.ProbeFailing = true
	s, _ := newGeo(t, ModeGeo, 7)
	counts := spread(t, s, []Candidate{a1, failing}, Request{Client: origin, PreviousNode: b.NodeID}, 500)
	if counts[b.NodeID] != 0 {
		t.Fatalf("probe-failing previous node: %v", counts)
	}
	failingA1 := a1
	failingA1.ProbeFailing = true
	counts = spread(t, s, []Candidate{failingA1, failing}, Request{Client: origin, PreviousNode: b.NodeID}, 200)
	if counts[b.NodeID] != 200 {
		t.Fatalf("all failing, previous node: %v", counts)
	}
}

// TestGeoPickProbeFailingRegions: stage A passes over regions whose nodes
// all fail their probe while a node elsewhere passes, and uses failing
// nodes only when no node passes. Otherwise a device would move between
// two failing nodes on every connect (each move costs two resets).
func TestGeoPickProbeFailingRegions(t *testing.T) {
	x, p, z := at(good("x", 0, 100), 10), at(good("p", 0, 100), 11), at(good("z", 0, 100), 60)
	x.ProbeFailing, p.ProbeFailing = true, true
	fleet := []Candidate{x, p, z}
	s, _ := newGeo(t, ModeGeo, 13)
	if counts := spread(t, s, fleet, Request{Client: origin}, 300); counts[z.NodeID] != 300 {
		t.Fatalf("fresh auto connect: %v", counts)
	}
	// Connect after connect, as internal/vpn does: ShouldMove, then Pick
	// without the device's own node.
	cur := Placement{x.NodeID, DefaultEngineID}
	var path []string
	for range 4 {
		move, reason := s.ShouldMove(fleet, cur, Request{Client: origin})
		if !move {
			break
		}
		var others []Candidate
		for _, c := range fleet {
			if c.NodeID != cur.NodeID {
				others = append(others, c)
			}
		}
		pl, err := s.Pick(others, Request{Client: origin, PreviousNode: cur.NodeID})
		if err != nil {
			t.Fatal(err)
		}
		path = append(path, reason)
		cur = pl
	}
	if len(path) != 1 || path[0] != MoveProbe || cur.NodeID != z.NodeID {
		t.Fatalf("moves %v, ended on z: %v", path, cur.NodeID == z.NodeID)
	}
	// Every node failing: the nearest region, and no move.
	z.ProbeFailing = true
	fleet = []Candidate{x, p, z}
	if counts := spread(t, s, fleet, Request{Client: origin}, 300); counts[z.NodeID] != 0 {
		t.Fatalf("all failing: %v", counts)
	}
	if move, reason := s.ShouldMove(fleet, Placement{x.NodeID, DefaultEngineID}, Request{Client: origin}); move {
		t.Fatalf("all failing moved: %s", reason)
	}
}

// TestGeoPickMeasuresRegionsByPlaceableNodes: a region is as near as its
// nearest node that can take the peer. A near node over a hard limit does
// not pull its region into the band when the region's other nodes are far.
func TestGeoPickMeasuresRegionsByPlaceableNodes(t *testing.T) {
	far, overNear, b := at(good("a", 0, 100), 90), loaded(at(good("a", 0, 100), 1), 99, 0, 0), at(good("b", 0, 100), 45)
	fleet := []Candidate{far, overNear, b}
	s, _ := newGeo(t, ModeGeo, 14)
	counts := spread(t, s, fleet, Request{Client: origin}, 300)
	if counts[b.NodeID] != 300 {
		t.Fatalf("band: %v", counts)
	}
	if move, reason := s.ShouldMove(fleet, Placement{b.NodeID, DefaultEngineID}, Request{Client: origin}); move {
		t.Fatalf("fresh placement moved: %s", reason)
	}
}

// TestGeoPickNeverReturnsIneligible is a property test over random fleets
// with positions, load and probe results: geo placement returns an
// eligible pair whenever one exists, ignores the limits only when no
// eligible pair is within them, uses a probe-failing node only when no
// node within them passes, and never chooses a node that ShouldMove
// would leave at the next connect.
func TestGeoPickNeverReturnsIneligible(t *testing.T) {
	regions := []string{"sg", "de", "us-east", "in"}
	prop := func(seed uint64, n uint8) bool {
		r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
		var fleet []Candidate
		for range int(n%12) + 1 {
			node := good(regions[r.IntN(4)], 0, r.IntN(10)+1)
			node.Health = []string{"healthy", "healthy", "unhealthy"}[r.IntN(3)]
			node.LivePeers = r.IntN(node.MaxPeers + 2)
			if r.IntN(4) > 0 {
				node = at(node, r.Float64()*360-180)
				node.Position.Lat = r.Float64()*180 - 90
			}
			if r.IntN(3) > 0 {
				node = loaded(node, r.Float64()*100, r.Float64(), r.Float64())
			}
			node.ProbeFailing, node.JustBooted = r.IntN(5) == 0, r.IntN(5) == 0
			for e := range r.IntN(2) + 1 {
				c := node
				c.EngineID = []string{"default", "alt"}[e]
				c.PoolSize = int64(r.IntN(10) + 1)
				c.EngineLivePeers = r.IntN(c.LivePeers + 1)
				fleet = append(fleet, c)
			}
		}
		req := Request{}
		if r.IntN(4) > 0 {
			req.Client = geo.Client{Known: true, Point: geo.Point{Lat: r.Float64()*180 - 90, Lon: r.Float64()*360 - 180}}
		}
		if r.IntN(4) == 0 {
			req.Region = regions[r.IntN(4)]
		}
		if r.IntN(2) == 0 {
			prev := fleet[r.IntN(len(fleet))]
			req.PreviousNode, req.PreviousEngine = prev.NodeID, prev.EngineID
		}
		pl, _, err := pickGeo(fleet, req, DefaultLimits(), r)
		anyEligible := slices.ContainsFunc(fleet, func(c Candidate) bool { return Eligible(c, req) })
		if err != nil {
			return !anyEligible
		}
		i := slices.IndexFunc(fleet, func(c Candidate) bool { return c.NodeID == pl.NodeID && c.EngineID == pl.EngineID })
		if i < 0 || !Eligible(fleet[i], req) {
			return false
		}
		if !withinLimits(fleet[i], DefaultLimits()) {
			return !slices.ContainsFunc(fleet, func(c Candidate) bool { return Eligible(c, req) && withinLimits(c, DefaultLimits()) })
		}
		// A probe-failing node only when no node within the limits passes.
		if fleet[i].ProbeFailing && slices.ContainsFunc(fleet, func(c Candidate) bool {
			return Eligible(c, req) && withinLimits(c, DefaultLimits()) && !c.ProbeFailing
		}) {
			return false
		}
		// The next connect, with the same fleet, never moves the device
		// (pickGeo and ShouldMove agree; every move costs two resets).
		if move, _ := shouldMove(fleet, pl, req, DefaultLimits()); move {
			return false
		}
		return true
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 3000}); err != nil {
		t.Fatal(err)
	}
}

func TestShouldMove(t *testing.T) {
	a1, a2, b, c := geoFleet()
	f1, f2 := at(good("f", 0, 100), 60), at(good("f", 0, 100), 61)
	fleet := []Candidate{a1, a2, b, c, f1, f2}
	with := func(fl []Candidate, id uuid.UUID, mutate func(*Candidate)) []Candidate {
		out := slices.Clone(fl)
		for i := range out {
			if out[i].NodeID == id {
				mutate(&out[i])
			}
		}
		return out
	}
	allBut := func(fl []Candidate, keep uuid.UUID, mutate func(*Candidate)) []Candidate {
		out := slices.Clone(fl)
		for i := range out {
			if out[i].NodeID != keep {
				mutate(&out[i])
			}
		}
		return out
	}
	busy := func(c *Candidate) { *c = loaded(*c, 99, 0, 0) }
	on := func(c Candidate) Placement { return Placement{c.NodeID, c.EngineID} }
	for _, tc := range []struct {
		name   string
		fleet  []Candidate
		cur    Placement
		r      Request
		reason string // "" = stay
	}{
		{"near node stays", fleet, on(a1), Request{Client: origin}, ""},
		{"band neighbour stays", fleet, on(b), Request{Client: origin}, ""},
		{"67 ms worse stays", fleet, on(c), Request{Client: origin}, ""},
		{"111 ms worse moves", fleet, on(f1), Request{Client: origin}, MoveDistance},
		{"far, location unknown", fleet, on(f1), Request{}, ""},
		{"far, explicit region", fleet, on(f1), Request{Client: origin, Region: "f"}, ""},
		{"far, near regions busy", allBut(fleet, f1.NodeID, func(x *Candidate) {
			if x.RegionCode == "a" || x.RegionCode == "b" {
				busy(x)
			}
		}), on(f1), Request{Client: origin}, ""},
		{"far, near regions probe failing", allBut(fleet, f1.NodeID, func(x *Candidate) {
			x.ProbeFailing = x.RegionCode == "a" || x.RegionCode == "b"
		}), on(f1), Request{Client: origin}, ""},
		{"own region has a near node", with(fleet, f2.NodeID, func(x *Candidate) { x.Position.Lon = 12 }), on(f1), Request{Client: origin}, ""},
		{"gone", fleet, Placement{uuid.New(), DefaultEngineID}, Request{Client: origin}, MoveIneligible},
		{"other engine", fleet, Placement{a1.NodeID, "alt"}, Request{Client: origin}, MoveIneligible},
		{"unhealthy", with(fleet, a1.NodeID, func(x *Candidate) { x.Health = "unhealthy" }), on(a1), Request{Client: origin}, MoveIneligible},
		{"other region asked", fleet, on(a1), Request{Client: origin, Region: "b"}, MoveIneligible},
		{"full but holds its slot", with(fleet, a1.NodeID, func(x *Candidate) { x.LivePeers, x.EngineLivePeers = 100, 100 }), on(a1), Request{Client: origin}, ""},
		{"over capacity", with(fleet, a1.NodeID, func(x *Candidate) { x.LivePeers = 101 }), on(a1), Request{Client: origin}, MoveIneligible},
		{"over cpu limit", with(fleet, a1.NodeID, busy), on(a1), Request{}, MoveLimits},
		{"over uplink limit", with(fleet, a1.NodeID, func(x *Candidate) { *x = loaded(*x, 0, 0, 0.95) }), on(a1), Request{}, MoveLimits},
		{"busy but within limits", with(fleet, a1.NodeID, func(x *Candidate) { *x = loaded(*x, 90, 0.9, 0.85) }), on(a1), Request{}, ""},
		{"probe failing", with(fleet, a1.NodeID, func(x *Candidate) { x.ProbeFailing = true }), on(a1), Request{Client: origin}, MoveProbe},
		{"over a limit, nowhere to go", allBut(fleet, uuid.Nil, busy), on(a1), Request{Client: origin}, ""},
		{"probe failing, nowhere to go", allBut(fleet, uuid.Nil, func(x *Candidate) { x.ProbeFailing = true }), on(a1), Request{Client: origin}, ""},
		{"only node", []Candidate{loaded(a1, 99, 0, 0)}, on(a1), Request{Client: origin}, ""},
		{"no positions", allBut(fleet, uuid.Nil, func(x *Candidate) { x.HasPosition = false }), on(f1), Request{Client: origin}, ""},
	} {
		s, _ := newGeo(t, ModeGeo, 8)
		move, reason := s.ShouldMove(tc.fleet, tc.cur, tc.r)
		if move != (tc.reason != "") || reason != tc.reason {
			t.Errorf("%s: %v %q, want %q", tc.name, move, reason, tc.reason)
		}
		// Deciding does not count a move; the caller counts one that
		// happened (RecordMove).
		if tc.reason != "" {
			if v := testutil.ToFloat64(s.metrics.moves.WithLabelValues(tc.reason)); v != 0 {
				t.Errorf("%s: moves_total %v before RecordMove", tc.name, v)
			}
		}
	}
	// Legacy and shadow never move a device for these reasons, and count
	// no moves.
	for _, mode := range []Mode{ModeLegacy, ModeShadow} {
		s, _ := newGeo(t, mode, 9)
		if move, reason := s.ShouldMove(fleet, Placement{uuid.New(), DefaultEngineID}, Request{Client: origin}); move || reason != "" {
			t.Errorf("%s: %v %q", mode, move, reason)
		}
		s.RecordMove(MoveIneligible)
		if v := testutil.ToFloat64(s.metrics.moves.WithLabelValues(MoveIneligible)); v != 0 {
			t.Errorf("%s: moves_total %v", mode, v)
		}
	}
}

func TestRecordMove(t *testing.T) {
	s, reg := newGeo(t, ModeGeo, 15)
	for _, reason := range []string{MoveDistance, MoveDistance, MoveProbe, "", "other"} {
		s.RecordMove(reason)
	}
	for reason, want := range map[string]float64{MoveDistance: 2, MoveProbe: 1, MoveLimits: 0, MoveIneligible: 0} {
		if v := testutil.ToFloat64(s.metrics.moves.WithLabelValues(reason)); v != want {
			t.Errorf("moves_total{%s} = %v, want %v", reason, v, want)
		}
	}
	// Unknown reasons add no series.
	if n, err := testutil.GatherAndCount(reg, "routevpn_scheduler_moves_total"); err != nil || n != 4 {
		t.Errorf("series: %d %v", n, err)
	}
}

func TestShadowModeKeepsLegacyPlacement(t *testing.T) {
	// Legacy spreads by free share over a busy near node and empty far
	// ones; geo keeps to the near region.
	near := at(good("a", 50, 100), 10)
	far1, far2 := at(good("f", 0, 100), 60), at(good("f", 0, 100), 62)
	fleet := []Candidate{near, far1, far2}
	s, reg := newGeo(t, ModeShadow, 10)
	mirror := seededSource(10)
	const n = 400
	for i := range n {
		r := Request{Client: origin}
		pl, err := s.Pick(fleet, r)
		if err != nil {
			t.Fatal(err)
		}
		// Shadow draws the legacy choice first, then the geo choice, from
		// the same source; the returned placement is the legacy one.
		want, _ := Pick(fleet, r, mirror)
		if _, _, err := pickGeo(fleet, r, DefaultLimits(), mirror); err != nil {
			t.Fatal(err)
		}
		if pl != want {
			t.Fatalf("pick %d: %+v, legacy %+v", i, pl, want)
		}
	}
	agree := testutil.ToFloat64(s.metrics.shadow.WithLabelValues("true"))
	disagree := testutil.ToFloat64(s.metrics.shadow.WithLabelValues("false"))
	if agree+disagree != n || agree == 0 || disagree == 0 {
		t.Fatalf("shadow_total agree=%v disagree=%v", agree, disagree)
	}
	if got := testutil.ToFloat64(s.metrics.decisions.WithLabelValues("shadow")); got != n {
		t.Errorf("decisions %v", got)
	}
	// Every observation is >= 0; disagreements save about 111 ms or more.
	if c := histogramCount(t, reg); c != n {
		t.Errorf("rtt saved count %d", c)
	}
	// Unknown location, an explicit region and a failed pick record
	// nothing.
	for _, r := range []Request{{}, {Client: origin, Region: "f"}} {
		if _, err := s.Pick(fleet, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Pick(nil, Request{Client: origin}); !errors.Is(err, ErrNoEligibleNode) {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(s.metrics.shadow.WithLabelValues("true")) + testutil.ToFloat64(s.metrics.shadow.WithLabelValues("false")); got != n {
		t.Errorf("shadow recorded without a location: %v", got)
	}
	// Without node positions only agreement is recorded.
	s2, reg2 := newGeo(t, ModeShadow, 11)
	plain := []Candidate{good("a", 0, 10), good("b", 0, 10)}
	if _, err := s2.Pick(plain, Request{Client: origin}); err != nil {
		t.Fatal(err)
	}
	if c := histogramCount(t, reg2); c != 0 || testutil.ToFloat64(s2.metrics.shadow.WithLabelValues("true"))+testutil.ToFloat64(s2.metrics.shadow.WithLabelValues("false")) != 1 {
		t.Errorf("no positions: histogram %d", c)
	}
	if v := testutil.ToFloat64(s.metrics.relaxed); v != 0 {
		t.Errorf("shadow counted a relaxation: %v", v)
	}
}

func histogramCount(t *testing.T, reg *prometheus.Registry) uint64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() == "routevpn_scheduler_shadow_rtt_saved_ms" {
			h := mf.GetMetric()[0].GetHistogram()
			if h.GetSampleSum() < 0 {
				t.Errorf("negative saving %v", h.GetSampleSum())
			}
			return h.GetSampleCount()
		}
	}
	t.Fatal("histogram missing")
	return 0
}

func TestLegacyModeIgnoresGeoFields(t *testing.T) {
	a1, _, _, c := geoFleet()
	busy := loaded(a1, 99, 0.99, 0.99)
	busy.ProbeFailing = true
	fleet := []Candidate{busy, c}
	s, err := NewWithOptions(Options{Mode: ModeLegacy, Rand: seededSource(12)})
	if err != nil {
		t.Fatal(err)
	}
	mirror := seededSource(12)
	for range 200 {
		r := Request{Client: origin}
		pl, err := s.Pick(fleet, r)
		if err != nil {
			t.Fatal(err)
		}
		if want, _ := Pick(fleet, r, mirror); pl != want {
			t.Fatalf("legacy mode %+v, Pick %+v", pl, want)
		}
	}
	if v := testutil.ToFloat64(s.metrics.decisions.WithLabelValues("legacy")); v != 200 {
		t.Errorf("decisions %v", v)
	}
}
