package scheduler

import (
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/geo"
)

// Fleet placement on Auto (ADR-0048 decision 56, ADR-0040 amendment).
//
// Every fleet-eligible device is installed on every usable fleet node, so
// placing a fleet device means choosing which installation a connect
// returns, not where to create a peer. Before this, a connect returned
// the installation used last (or, on the first connect, one chosen by
// rendezvous hashing), and a device stayed on its first node for good.
// In ModeGeo an Auto connect (no region asked for) with a known client
// location now chooses with ADR-0040's rules: the hard limits, the
// near band of regions, the device's node kept unless it is MoveRTT
// farther than the best region, over a limit or failing its probe while
// another node passes, and otherwise the least loaded node of the band.
// Fleet nodes have no pool and no slot share, so the load factor alone
// ranks them; ties keep the caller's (rendezvous) order, which spreads
// devices over equal nodes and keeps each device on the same one.
//
// Privacy as in placement.go: the location is used for this decision
// only, never logged, stored or put in a label.

// FleetNode is one usable fleet node (provisioning.FleetUsableNodes),
// given to PlaceFleet in the device's preference order.
type FleetNode struct {
	NodeID     uuid.UUID
	RegionCode string
}

// Fleet placement outcomes (the fleet_placements_total label).
const (
	// FleetKept: the device stays on the node it used last.
	FleetKept = "kept"
	// FleetNearest: the device had no installation in use; the best node
	// of the near band was chosen.
	FleetNearest = "nearest"
	// FleetMovedLimits, FleetMovedProbe, FleetMovedDistance: the device
	// left the node it used last for that reason (moveFrom).
	FleetMovedLimits   = "moved_limits"
	FleetMovedProbe    = "moved_probe"
	FleetMovedDistance = "moved_distance"
	// FleetNoLocation: the client's location is unknown (no Cloudflare
	// location, or the request came through one of the nodes); the
	// legacy choice stands.
	FleetNoLocation = "no_location"
	// FleetRelaxed: the hard limits excluded every usable node; the
	// legacy choice stands (load figures never make a connect fail).
	FleetRelaxed = "relaxed"
)

var fleetOutcomes = []string{FleetKept, FleetNearest, FleetMovedLimits, FleetMovedProbe, FleetMovedDistance,
	FleetNoLocation, FleetRelaxed}

// PlaceFleet orders the usable fleet nodes for an Auto connect: the node
// whose installation the connect should return first, then the others
// to fall back on (a node can leave revision sync before the connect
// creates its installation there). nodes are the usable nodes in the
// device's preference order; current is the node of the installation the
// device used last (uuid.Nil: none); cands are the candidates
// (Candidates), which carry the nodes' positions, load and probe state. A
// usable node without a candidate row counts as one of unknown position
// and load.
//
// It returns nil when the caller is to choose as before ADR-0048
// decision 56 (the installation used last, else rendezvous): always in
// ModeLegacy; in ModeShadow, after recording how the geo choice would
// differ; in ModeGeo with an unknown client location or when the limits
// exclude every node. Call it only for a connect without a region.
func (s *Scheduler) PlaceFleet(cands []Candidate, nodes []FleetNode, current uuid.UUID, client geo.Client) []uuid.UUID {
	if s.mode == ModeLegacy || len(nodes) == 0 {
		return nil
	}
	pool := fleetPool(cands, nodes)
	order, outcome := pickFleet(pool, current, client, s.limits)
	switch s.mode {
	case ModeShadow:
		s.fleetShadow(pool, current, client, order)
		return nil
	case ModeGeo:
		s.metrics.fleet.WithLabelValues(outcome).Inc()
		return order
	case ModeLegacy:
	}
	return nil
}

// fleetPool is the candidate of each usable node, in the nodes' order.
// Candidates has a row per engine; a fleet node has only its default
// engine, and the node-level figures read here are the same on every
// row, so the first row of the node serves.
func fleetPool(cands []Candidate, nodes []FleetNode) []Candidate {
	pool := make([]Candidate, len(nodes))
	for i, n := range nodes {
		c := Candidate{NodeID: n.NodeID}
		if j := slices.IndexFunc(cands, func(c Candidate) bool { return c.NodeID == n.NodeID }); j >= 0 {
			c = cands[j]
		}
		c.RegionCode = n.RegionCode
		pool[i] = c
	}
	return pool
}

// pickFleet is PlaceFleet's choice over pool (in preference order). order
// is nil for FleetNoLocation and FleetRelaxed.
func pickFleet(pool []Candidate, current uuid.UUID, client geo.Client, l Limits) (order []uuid.UUID, outcome string) {
	if !clientKnown(client) {
		return nil, FleetNoLocation
	}
	r := Request{Client: client}
	band := nearBand(pool, r, l)
	if len(band) == 0 {
		return nil, FleetRelaxed
	}
	cur := slices.IndexFunc(pool, func(c Candidate) bool { return current != uuid.Nil && c.NodeID == current })
	if cur < 0 {
		inBand, rest := rankFleet(pool, band, uuid.Nil)
		return append(inBand, rest...), FleetNearest
	}
	var targets []Candidate
	for i, c := range pool {
		if i != cur && withinLimits(c, l) && !c.ProbeFailing {
			targets = append(targets, c)
		}
	}
	move, reason := moveFrom(pool[cur], targets, r, l)
	inBand, rest := rankFleet(pool, band, current)
	switch {
	case !move:
		return slices.Concat([]uuid.UUID{current}, inBand, rest), FleetKept
	case reason == MoveDistance:
		// The device's node is still sound: when no node of the band can
		// answer (the connect creates no row beside existing ones), it
		// answers before a node outside the band, which may be farther.
		return slices.Concat(inBand, []uuid.UUID{current}, rest), "moved_" + reason
	}
	// Over a limit or failing its probe: its node only after every other.
	return slices.Concat(inBand, rest, []uuid.UUID{current}), "moved_" + reason
}

// rankFleet orders pool's nodes except skip (uuid.Nil: none): those of
// the band by load factor (highest first), and the rest; ties, and the
// rest, keep pool's (preference) order.
func rankFleet(pool, band []Candidate, skip uuid.UUID) (inBand, rest []uuid.UUID) {
	type ranked struct {
		id     uuid.UUID
		inBand bool
		factor float64
	}
	list := make([]ranked, 0, len(pool))
	for _, c := range pool {
		if c.NodeID == skip {
			continue
		}
		inBand := slices.ContainsFunc(band, func(b Candidate) bool { return b.NodeID == c.NodeID })
		list = append(list, ranked{c.NodeID, inBand, loadFactor(c)})
	}
	slices.SortStableFunc(list, func(a, b ranked) int {
		switch {
		case a.inBand != b.inBand:
			if a.inBand {
				return -1
			}
			return 1
		case !a.inBand:
			return 0
		case a.factor > b.factor:
			return -1
		case a.factor < b.factor:
			return 1
		}
		return 0
	})
	for _, x := range list {
		if x.inBand {
			inBand = append(inBand, x.id)
		} else {
			rest = append(rest, x.id)
		}
	}
	return inBand, rest
}

// fleetShadow records how the geo choice order[0] would differ from the
// legacy one (the node used last, else the first by preference): whether
// it is in the same region, and the estimated round trip it would save.
// Nothing is recorded when the geo rules would not choose (no location,
// limits relaxed).
func (s *Scheduler) fleetShadow(pool []Candidate, current uuid.UUID, client geo.Client, order []uuid.UUID) {
	if len(order) == 0 {
		return
	}
	legacy := pool[0]
	if i := slices.IndexFunc(pool, func(c Candidate) bool { return current != uuid.Nil && c.NodeID == current }); i >= 0 {
		legacy = pool[i]
	}
	chosen := pool[slices.IndexFunc(pool, func(c Candidate) bool { return c.NodeID == order[0] })]
	s.metrics.fleetShadow.WithLabelValues(strconv.FormatBool(legacy.RegionCode == chosen.RegionCode)).Inc()
	if legacy.HasPosition && chosen.HasPosition {
		saved := max(0, nodeRTT(client.Point, legacy)-nodeRTT(client.Point, chosen))
		s.metrics.fleetRTTSaved.Observe(float64(saved) / float64(time.Millisecond))
	}
}
