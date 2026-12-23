package scheduler

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/geo"
)

// Location- and health-aware placement (ADR-0040 §5-7).
//
// Privacy: the client's location (Request.Client) is used for this one
// decision. Nothing here logs it, stores it or puts it in a metric label;
// the shadow metrics are aggregates without labels per request.

// Mode selects the placement algorithm (SCHEDULER_AUTO_MODE).
type Mode string

// Modes (ADR-0040 §7).
const (
	// ModeLegacy places as before ADR-0040: eligibility, then free share.
	ModeLegacy Mode = "legacy"
	// ModeShadow places as ModeLegacy, also computes the geo choice and
	// records only aggregates of how it differs.
	ModeShadow Mode = "shadow"
	// ModeGeo places by region distance, then node load (two stages).
	ModeGeo Mode = "geo"
)

// ParseMode parses a mode name in any case ("legacy", "shadow", "geo").
func ParseMode(s string) (Mode, error) {
	switch m := Mode(strings.ToLower(strings.TrimSpace(s))); m {
	case ModeLegacy, ModeShadow, ModeGeo:
		return m, nil
	}
	return "", fmt.Errorf("scheduler: unknown auto mode %q (want legacy, shadow or geo)", s)
}

// Limits are the geo placement's thresholds (ADR-0040 §5-6).
type Limits struct {
	// CPUMax excludes nodes whose smoothed CPU use is above it (percent).
	CPUMax float64
	// MemoryMax excludes nodes whose memory ratio is above it (0-1).
	MemoryMax float64
	// UplinkMax excludes nodes whose smoothed uplink ratio is above it
	// (0-1).
	UplinkMax float64
	// NearBand is the width of the band of regions, above the nearest
	// one's estimated round trip, that stage B considers; also the step by
	// which the band widens.
	NearBand time.Duration
	// MoveRTT is how much farther (estimated round trip) than the best
	// region a device's node's region must be before a connect moves it.
	MoveRTT time.Duration
}

// DefaultLimits returns the ADR's defaults.
func DefaultLimits() Limits {
	return Limits{CPUMax: 95, MemoryMax: 0.95, UplinkMax: 0.90, NearBand: 30 * time.Millisecond, MoveRTT: 80 * time.Millisecond}
}

// maxRTTSetting bounds NearBand and MoveRTT. The longest estimated round
// trip is about 411 ms (geo.EstimatedRTT), so larger values are mistakes.
const maxRTTSetting = time.Second

// Validate checks the limits' ranges. MoveRTT must be at least NearBand:
// otherwise a node Pick has just chosen inside the near band could be
// left again at the next connect, and every move costs two 15 s resets
// (ADR-0028).
func (l Limits) Validate() error {
	var errs []error
	if !(l.CPUMax > 0 && l.CPUMax <= 100) {
		errs = append(errs, fmt.Errorf("scheduler: CPU limit %v outside (0, 100]", l.CPUMax))
	}
	if !(l.MemoryMax > 0 && l.MemoryMax <= 1) {
		errs = append(errs, fmt.Errorf("scheduler: memory limit %v outside (0, 1]", l.MemoryMax))
	}
	if !(l.UplinkMax > 0 && l.UplinkMax <= 1) {
		errs = append(errs, fmt.Errorf("scheduler: uplink limit %v outside (0, 1]", l.UplinkMax))
	}
	if l.NearBand < time.Millisecond || l.NearBand > maxRTTSetting {
		errs = append(errs, fmt.Errorf("scheduler: near band %v outside [1ms, %v]", l.NearBand, maxRTTSetting))
	}
	if l.MoveRTT < time.Millisecond || l.MoveRTT > maxRTTSetting {
		errs = append(errs, fmt.Errorf("scheduler: move threshold %v outside [1ms, %v]", l.MoveRTT, maxRTTSetting))
	} else if l.MoveRTT < l.NearBand {
		errs = append(errs, fmt.Errorf("scheduler: move threshold %v below the near band %v", l.MoveRTT, l.NearBand))
	}
	return errors.Join(errs...)
}

// Options configure NewWithOptions.
type Options struct {
	// Mode is the placement mode; empty means ModeLegacy.
	Mode Mode
	// Limits are the thresholds; the zero value means DefaultLimits.
	Limits Limits
	// Registerer receives the scheduler's metrics; nil leaves them
	// unregistered.
	Registerer prometheus.Registerer
	// Rand is the random source (tests pass a seeded one); nil means a
	// random seed. The Scheduler owns it afterwards.
	Rand *rand.Rand
}

// NewWithOptions returns a Scheduler with the given mode and limits.
func NewWithOptions(o Options) (*Scheduler, error) {
	if o.Mode == "" {
		o.Mode = ModeLegacy
	}
	switch o.Mode {
	case ModeLegacy, ModeShadow, ModeGeo:
	default:
		return nil, fmt.Errorf("scheduler: unknown auto mode %q (want legacy, shadow or geo)", o.Mode)
	}
	if o.Limits == (Limits{}) {
		o.Limits = DefaultLimits()
	}
	if err := o.Limits.Validate(); err != nil {
		return nil, err
	}
	m := newMetrics()
	if err := m.register(o.Registerer, o.Mode); err != nil {
		return nil, err
	}
	rnd := o.Rand
	if rnd == nil {
		rnd = randomSource()
	}
	return &Scheduler{rnd: rnd, mode: o.Mode, limits: o.Limits, metrics: m}, nil
}

// clientKnown reports whether the request carries a usable client
// location.
func clientKnown(c geo.Client) bool { return c.Known && geo.ValidPoint(c.Point) }

// withinLimits reports whether c passes the stage B hard limits. A node
// without (fresh) load data passes.
func withinLimits(c Candidate, l Limits) bool {
	return !c.HasLoad || (c.CPU <= l.CPUMax && c.MemoryRatio <= l.MemoryMax && c.UplinkRatio <= l.UplinkMax)
}

// Penalty factors (ADR-0040 §5 table).
const (
	cpuKnee, cpuSpan       = 70.0, 30.0
	uplinkKnee, uplinkSpan = 0.6, 0.3
	memoryHigh             = 0.85
	memoryFactor           = 0.5
	probeFactor            = 0.05
	bootFactor             = 0.5
	// penaltyFloor is the factor at the end of the CPU and uplink ramps
	// (100 % CPU, 90 % uplink). Higher limits than the defaults keep it
	// from going to zero or below.
	penaltyFloor = 0.2
)

// ramp is 1 up to knee, then falls by 0.8 over span, down to penaltyFloor.
func ramp(x, knee, span float64) float64 {
	return max(penaltyFloor, 1-max(0, x-knee)/span*0.8)
}

// loadFactor is the product of the ADR's penalty factors for c.
func loadFactor(c Candidate) float64 {
	f := 1.0
	if c.HasLoad {
		f *= ramp(c.CPU, cpuKnee, cpuSpan) * ramp(c.UplinkRatio, uplinkKnee, uplinkSpan)
		if c.MemoryRatio > memoryHigh {
			f *= memoryFactor
		}
	}
	if c.ProbeFailing {
		f *= probeFactor
	}
	if c.JustBooted {
		f *= bootFactor
	}
	return f
}

// geoScore is the stage B score: free shares times the load factors.
func geoScore(c Candidate) float64 { return score(c) * loadFactor(c) }

// nodeRTT is the estimated round trip from the client to c (c must have a
// position).
func nodeRTT(client geo.Point, c Candidate) time.Duration {
	return geo.EstimatedRTT(geo.DistanceKm(client, c.Position))
}

// regionRTTs estimates each region's round trip as that of its nearest
// positioned candidate. Regions without one are absent (unknown distance).
func regionRTTs(client geo.Point, cands []Candidate) map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, c := range cands {
		if !c.HasPosition {
			continue
		}
		rtt := nodeRTT(client, c)
		if cur, ok := out[c.RegionCode]; !ok || rtt < cur {
			out[c.RegionCode] = rtt
		}
	}
	return out
}

func bestRTT(rtts map[string]time.Duration) time.Duration {
	best := time.Duration(math.MaxInt64)
	for _, rtt := range rtts {
		best = min(best, rtt)
	}
	return best
}

// placeable returns the eligible candidates a new peer should go to: those
// within the hard limits and, while any of them passes its probe, only
// those that do. ADR-0040 §5 gives a probe failure a heavy penalty
// instead of a hard limit ("the same effect while healthy nodes exist,
// and still places customers when none do"); excluding it here makes that
// exact across regions and matches ShouldMove, which moves a device off a
// probe-failing node only onto one that passes. Otherwise stage A could
// stop at a region whose only node fails its probe, and a device would
// move between two failing nodes on every connect. It returns nil when no
// eligible candidate is within the limits.
func placeable(eligible []Candidate, l Limits) []Candidate {
	var within, passing []Candidate
	for _, c := range eligible {
		if !withinLimits(c, l) {
			continue
		}
		within = append(within, c)
		if !c.ProbeFailing {
			passing = append(passing, c)
		}
	}
	if len(passing) > 0 {
		return passing
	}
	return within
}

// nearBand returns the candidates stage B sees (stage A): the placeable
// ones in the regions whose estimated round trip is within NearBand of the
// nearest region's. Each region is measured by its nearest placeable node,
// not by a node that cannot receive the peer, so the band starts at the
// nearest region where a node passes the limits: the ADR's widening in
// steps of NearBand, done at once. ShouldMove measures regions the same
// way, so a node chosen here is never MoveRTT (>= NearBand) worse at the
// next connect. With no usable client location, or an explicit region,
// every eligible region takes part. Regions of unknown distance join only
// when no placeable node has a position. It returns nil when no eligible
// candidate is within the limits.
func nearBand(eligible []Candidate, r Request, l Limits) []Candidate {
	pool := placeable(eligible, l)
	if len(pool) == 0 || r.Region != "" || !clientKnown(r.Client) {
		return pool
	}
	rtts := regionRTTs(r.Client.Point, pool)
	if len(rtts) == 0 {
		return pool
	}
	limit := bestRTT(rtts) + l.NearBand
	var out []Candidate
	for _, c := range pool {
		if rtt, ok := rtts[c.RegionCode]; ok && rtt <= limit {
			out = append(out, c)
		}
	}
	return out
}

// pickGeo is the ADR-0040 placement. relaxed reports that the hard limits
// excluded every eligible candidate and the legacy algorithm placed the
// peer instead: load figures never make a connect fail.
func pickGeo(cands []Candidate, r Request, l Limits, rnd *rand.Rand) (pl Placement, relaxed bool, err error) {
	var eligible []Candidate
	for _, c := range cands {
		if Eligible(c, r) {
			eligible = append(eligible, c)
		}
	}
	if len(eligible) == 0 {
		return Placement{}, false, ErrNoEligibleNode
	}
	band := nearBand(eligible, r, l)
	if len(band) == 0 {
		pl, err := Pick(eligible, r, rnd)
		return pl, true, err
	}
	// The previous placement is kept when it is in the band (placeable,
	// so not probe-failing while another node passes its probe).
	pl, err = choose(band, r, rnd, geoScore)
	return pl, false, err
}

// Reasons ShouldMove returns (the moves_total label).
const (
	MoveIneligible = "ineligible"
	MoveLimits     = "limits"
	MoveProbe      = "probe"
	MoveDistance   = "distance"
)

// ShouldMove reports whether a connect should move a device off its live
// placement current (ADR-0040 §6), and why: the node is no longer
// eligible for the peer it holds, is over a hard limit, fails its probe,
// or (auto with a known client location) its region's estimated round
// trip is more than MoveRTT above the best region's. Except for
// ineligibility, a device moves only when another node could take it
// (eligible, within the limits and not failing its probe), so that a
// move is never just two resets back onto the same node. The best region
// is taken over those nodes, the device's own region over them and the
// device's node; the near band (nearBand) measures regions the same way.
// It is always false in ModeLegacy and ModeShadow. Call it only on a
// connect, never for background migration. It only decides: the caller
// counts a move that happened with RecordMove.
func (s *Scheduler) ShouldMove(cands []Candidate, current Placement, r Request) (move bool, reason string) {
	if s.mode != ModeGeo {
		return false, ""
	}
	return shouldMove(cands, current, r, s.limits)
}

// RecordMove counts a move that a connect has made
// (routevpn_scheduler_moves_total{reason}), once it is committed: a move
// that was rolled back because no other node could take the peer is not
// one. It counts only in ModeGeo and only the reasons ShouldMove returns
// (anything else is ignored, so the label set stays fixed).
func (s *Scheduler) RecordMove(reason string) {
	if s.mode != ModeGeo {
		return
	}
	switch reason {
	case MoveIneligible, MoveLimits, MoveProbe, MoveDistance:
		s.metrics.moves.WithLabelValues(reason).Inc()
	}
}

func shouldMove(cands []Candidate, current Placement, r Request, l Limits) (bool, string) {
	keep, fresh := r, r
	keep.HoldsSlot, fresh.HoldsSlot = true, false
	var cur *Candidate
	for i, c := range cands {
		if c.NodeID == current.NodeID && c.EngineID == current.EngineID {
			cur = &cands[i]
			break
		}
	}
	if cur == nil || !Eligible(*cur, keep) {
		return true, MoveIneligible
	}
	var targets []Candidate
	for _, c := range cands {
		if c.NodeID != cur.NodeID && Eligible(c, fresh) && withinLimits(c, l) && !c.ProbeFailing {
			targets = append(targets, c)
		}
	}
	return moveFrom(*cur, targets, r, l)
}

// moveFrom is shouldMove once the device's node cur is known to still be
// eligible: targets are the other nodes that could take the device
// (eligible, within the limits and passing their probe). The fleet
// placement (PlaceFleet) decides with it too, so a fleet device and a
// session device move for the same reasons.
func moveFrom(cur Candidate, targets []Candidate, r Request, l Limits) (bool, string) {
	switch {
	case len(targets) == 0:
		return false, ""
	case !withinLimits(cur, l):
		return true, MoveLimits
	case cur.ProbeFailing:
		return true, MoveProbe
	case r.Region != "" || !clientKnown(r.Client):
		return false, ""
	}
	best := regionRTTs(r.Client.Point, targets)
	if len(best) == 0 {
		return false, ""
	}
	own := []Candidate{cur}
	for _, c := range targets {
		if c.RegionCode == cur.RegionCode {
			own = append(own, c)
		}
	}
	ownRTT, ok := regionRTTs(r.Client.Point, own)[cur.RegionCode]
	if ok && ownRTT-bestRTT(best) > l.MoveRTT {
		return true, MoveDistance
	}
	return false, ""
}

// shadow records how the geo choice would differ from the legacy
// placement pl, for an auto request (no region, no country) with a known
// client location:
// whether it lands in the same region, and the estimated round trip it
// would save. Within a region both algorithms draw at random among the
// best nodes, so agreement is counted per region; node-level agreement
// would mostly measure the draw. The geo choice consumes the scheduler's
// random source but never changes pl, and does not count towards
// limits_relaxed_total (nothing was relaxed for a real placement).
func (s *Scheduler) shadow(cands []Candidate, r Request, pl Placement) {
	if r.Region != "" || r.Country != "" || !clientKnown(r.Client) {
		return
	}
	alt, _, err := pickGeo(cands, r, s.limits, s.rnd)
	if err != nil {
		return
	}
	legacy, okL := find(cands, pl)
	chosen, okG := find(cands, alt)
	if !okL || !okG {
		return
	}
	s.metrics.shadow.WithLabelValues(strconv.FormatBool(legacy.RegionCode == chosen.RegionCode)).Inc()
	if legacy.HasPosition && chosen.HasPosition {
		saved := max(0, nodeRTT(r.Client.Point, legacy)-nodeRTT(r.Client.Point, chosen))
		s.metrics.rttSaved.Observe(float64(saved) / float64(time.Millisecond))
	}
}

func find(cands []Candidate, pl Placement) (Candidate, bool) {
	for _, c := range cands {
		if c.NodeID == pl.NodeID && c.EngineID == pl.EngineID {
			return c, true
		}
	}
	return Candidate{}, false
}
