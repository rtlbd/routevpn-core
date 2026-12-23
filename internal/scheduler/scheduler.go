// Package scheduler chooses the node and engine for a new VPN peer.
//
// Candidates are (node, engine) pairs (ADR-0025). A pair is eligible only
// if the node is enrolled, administratively enabled, healthy, holds an open
// Connect stream, advertises the peer commands, serves the subscription's
// tier and an allowed region, and is below max_peers; and the engine is
// reported (not withdrawn), its IPv4 pool matches its subnet, its IPv6
// pool (if any) matches its IPv6 subnet, its pools have room, and an engine
// other than "default" is only used with an Agent that advertises
// engines.v1. Unhealthy, disabled, maintenance, draining and decommissioned
// nodes are never selected, nor are fleet nodes (fleet_address.v1,
// ADR-0048 decision 39). Capacity counts session peers only: fleet
// installations never make a node look full (decision 31). Among eligible pairs the device's previous engine is preferred
// (sticky), then its previous node; otherwise one of the least-loaded
// pairs is picked at random so that simultaneous connects do not all land
// on one node. Capacity is re-checked under the node's row lock by Lock,
// inside the transaction that creates the peer.
//
// A Scheduler in ModeGeo also weighs the client's distance and the nodes'
// smoothed load and probe results (ADR-0040, placement.go); ModeShadow
// places as before and only measures what the geo choice would change.
// Design: docs/modules/scheduler.md.
package scheduler

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Capability the Agent must advertise to receive peer commands.
const CapabilityPeers = "peers.v1"

// CapabilityEngines lets an Agent receive peers for engines other than
// "default" (it honours Peer.engine_id).
const CapabilityEngines = "engines.v1"

// CapabilityEngineSettings marks an Agent whose engines the Core manages
// (ADR-0035; nodes.CapabilityEngineSettings).
const CapabilityEngineSettings = "engine_settings.v1"

// DefaultEngineID is the engine of an Agent with one engine.
const DefaultEngineID = "default"

// StreamFreshness is how recently the gateway must have confirmed the
// node's Connect stream (it refreshes every 20 seconds).
const StreamFreshness = 90 * time.Second

// LoadFreshness is how recent the smoothed load figures must be to count
// (ADR-0040 §4). A healthy node's last heartbeat is at most
// nodes.HeartbeatTimeout (45 s) old, or the worker marks it unhealthy, so
// figures older than this window are no longer being written (a heartbeat
// handled by a gateway from before ADR-0040, during a rolling deploy) and
// describe the past. The node is then treated as one without load data:
// neither excluded nor penalised.
const LoadFreshness = StreamFreshness

// BootWindow is how long after a restart a node counts as just booted
// (ADR-0040 §5: half weight, a slow start).
const BootWindow = 5 * time.Minute

// TopK is how many of the best-scored nodes the random pick chooses from.
const TopK = 3

// Errors.
var (
	ErrNoEligibleNode = errors.New("scheduler: no eligible node")
	ErrNotEligible    = errors.New("scheduler: the node is no longer eligible")
)

// Candidate is what the scheduler knows about one engine of a node.
type Candidate struct {
	NodeID      uuid.UUID
	EngineID    string
	RegionCode  string
	CountryCode string
	City        string
	Tiers       []string
	Enrolled    bool
	AdminState  string
	// Decommissioned nodes are retired for good (they are also disabled; a
	// database CHECK guarantees it).
	Decommissioned  bool
	Health          string
	StreamFresh     bool
	HasPeerCommands bool
	// EngineAllowed: the engine is "default", or the Agent advertises
	// engines.v1 (an older Agent would put the peer on its one inbound).
	EngineAllowed bool
	// HasEngine: the engine is reported (not withdrawn).
	HasEngine bool
	// SubnetMatches reports that the IPv4 pool equals the engine's subnet.
	SubnetMatches bool
	// DualStack: the engine has an IPv6 pool equal to its IPv6 subnet;
	// peers then get an IPv6 address too.
	DualStack bool
	// IPv6Mismatch: an IPv6 pool exists but the engine reports another (or
	// no) IPv6 subnet. 3x-ui would replace every address of a peer whose
	// IPv6 address lies outside its subnet, so the engine is not used.
	IPv6Mismatch bool
	// OutOfSync: the Core manages the engine (ADR-0035) and it does not
	// run the Core's server key and settings yet. Clients would get a
	// configuration the engine is about to drop.
	OutOfSync  bool
	PoolSize   int64 // IPv4; 0 when the engine has no pool
	PoolSizeV6 int64 // 0 unless DualStack
	MaxPeers   int
	// LivePeers counts the node's live session peers over all its engines
	// (fleet installations do not count: ADR-0048 decision 31).
	LivePeers int
	// EngineLivePeers counts those on this engine (they hold its pools).
	EngineLivePeers int
	// FleetNode: the node reports fleet_address.v1 (ADR-0048 Phase 3). A
	// fleet node serves only fleet installations and its probe peer
	// (decision 39), so it never receives a session peer.
	FleetNode bool

	// The fields below feed only the geo placement (ADR-0040); Eligible
	// and Lock do not read them.

	// Position is the node's position (vpn_nodes.latitude/longitude),
	// else the centroid of its country. HasPosition is false when neither
	// is known; the node's region then has an unknown distance.
	Position    geo.Point
	HasPosition bool
	// HasLoad: the node's smoothed load figures were written within
	// LoadFreshness. Without them CPU, MemoryRatio and UplinkRatio are 0
	// and the node is neither excluded nor penalised for load.
	HasLoad bool
	// CPU is the smoothed CPU use in percent (0-100).
	CPU float64
	// MemoryRatio is the memory in use (0-1) of the latest heartbeat; 0
	// when the Agent reports no total.
	MemoryRatio float64
	// UplinkRatio is the smoothed share of the node's bandwidth in use
	// (0-1).
	UplinkRatio float64
	// ProbeFailing: the node's last routine probe failed (ADR-0039). It
	// stays true until a probe passes.
	ProbeFailing bool
	// JustBooted: the node started less than BootWindow ago.
	JustBooted bool
}

// poolCapacity is the number of peers the engine's pools can hold.
func (c Candidate) poolCapacity() int64 {
	if c.DualStack {
		return min(c.PoolSize, c.PoolSizeV6)
	}
	return c.PoolSize
}

// Capacity is the number of peers the engine can hold, bounded by the
// node's max_peers.
func (c Candidate) Capacity() int64 { return min(int64(c.MaxPeers), c.poolCapacity()) }

// Request describes the peer to place.
type Request struct {
	// AllowedRegions restricts the regions (the subscription's snapshot);
	// empty allows every region.
	AllowedRegions []string
	// Region is an optional explicit choice by the client.
	Region string
	// Country is an optional ISO 3166-1 alpha-2 code (upper case): any
	// node in that country, chosen as for auto. Never set with Region.
	Country string
	// Tier is the subscription's tier; the node must serve it. Empty (the
	// server list, which shows what exists) matches every node.
	Tier string
	// PreviousNode and PreviousEngine are the device's last placement,
	// preferred when eligible.
	PreviousNode   uuid.UUID
	PreviousEngine string
	// HoldsSlot means the request is for a peer that is already live on
	// the node (it counts towards LivePeers): a full node is still
	// eligible for it.
	HoldsSlot bool
	// Client is the approximate location of the client (ADR-0040), used
	// only by the geo placement and only when Region is empty. It must
	// never be logged or stored (package geo).
	Client geo.Client
}

// Eligible reports whether c may receive a new peer for r. Every condition
// is required; this is the single place that decides it.
func Eligible(c Candidate, r Request) bool {
	switch {
	case !c.Enrolled, c.AdminState != "enabled", c.Decommissioned, c.Health != "healthy", !c.StreamFresh, !c.HasPeerCommands:
		return false
	case !c.EngineAllowed, !c.HasEngine, !c.SubnetMatches, c.IPv6Mismatch, c.OutOfSync, c.FleetNode:
		return false
	case c.PoolSize <= 0, c.DualStack && c.PoolSizeV6 <= 0, c.MaxPeers <= 0:
		return false
	// A peer already live on this engine counts in both totals.
	case !r.HoldsSlot && (c.LivePeers >= c.MaxPeers || int64(c.EngineLivePeers) >= c.poolCapacity()),
		r.HoldsSlot && (c.LivePeers > c.MaxPeers || int64(c.EngineLivePeers) > c.poolCapacity()):
		return false
	case r.Tier != "" && !slices.Contains(c.Tiers, r.Tier):
		return false
	case len(r.AllowedRegions) > 0 && !slices.Contains(r.AllowedRegions, c.RegionCode):
		return false
	case r.Region != "" && c.RegionCode != r.Region:
		return false
	case r.Country != "" && c.CountryCode != r.Country:
		return false
	}
	return true
}

// score combines the free share of the node and of the engine's pools
// (higher is better): equally loaded nodes still prefer their emptier
// engine, and a nearly full pool weighs as much as a nearly full node.
func score(c Candidate) float64 {
	return (1 - float64(c.LivePeers)/float64(c.MaxPeers)) * (1 - float64(c.EngineLivePeers)/float64(c.poolCapacity()))
}

// Placement is a chosen node and engine.
type Placement struct {
	NodeID   uuid.UUID
	EngineID string
}

// Pick chooses among candidates with the algorithm from before ADR-0040
// (ModeLegacy); rnd supplies randomness (tests pass a seeded source). It
// never returns an ineligible pair.
func Pick(cands []Candidate, r Request, rnd *rand.Rand) (Placement, error) {
	var ok []Candidate
	for _, c := range cands {
		if Eligible(c, r) {
			ok = append(ok, c)
		}
	}
	return choose(ok, r, rnd, score)
}

// choose places among ok, all of which may receive the peer: the device's
// previous engine, else the best-scored other engine of its previous node,
// else one of the TopK best-scored candidates drawn by weight.
func choose(ok []Candidate, r Request, rnd *rand.Rand, scoreOf func(Candidate) float64) (Placement, error) {
	prevEngine := r.PreviousEngine
	if prevEngine == "" {
		prevEngine = DefaultEngineID
	}
	if r.PreviousNode != uuid.Nil {
		var sameNode *Candidate
		for i, c := range ok {
			if c.NodeID != r.PreviousNode {
				continue
			}
			if c.EngineID == prevEngine {
				return Placement{c.NodeID, c.EngineID}, nil
			}
			if sameNode == nil || scoreOf(c) > scoreOf(*sameNode) {
				sameNode = &ok[i]
			}
		}
		if sameNode != nil {
			return Placement{sameNode.NodeID, sameNode.EngineID}, nil
		}
	}
	if len(ok) == 0 {
		return Placement{}, ErrNoEligibleNode
	}
	ok = slices.Clone(ok)
	sort.SliceStable(ok, func(i, j int) bool {
		si, sj := scoreOf(ok[i]), scoreOf(ok[j])
		if si != sj {
			return si > sj
		}
		if ok[i].NodeID != ok[j].NodeID {
			return ok[i].NodeID.String() < ok[j].NodeID.String()
		}
		return ok[i].EngineID < ok[j].EngineID
	})
	top := ok[:min(TopK, len(ok))]
	// Weighted by score; a full-but-eligible node still has a tiny weight.
	var total float64
	for _, c := range top {
		total += scoreOf(c) + 1e-9
	}
	x := rnd.Float64() * total
	for _, c := range top {
		x -= scoreOf(c) + 1e-9
		if x < 0 {
			return Placement{c.NodeID, c.EngineID}, nil
		}
	}
	last := top[len(top)-1]
	return Placement{last.NodeID, last.EngineID}, nil
}

const candidateQuery = `
	SELECT n.id, e.engine_id, n.region_code, n.country_code, n.city, n.tiers, n.enrolment_status = 'enrolled', n.admin_state,
	       n.decommissioned_at IS NOT NULL, s.health,
	       COALESCE(s.stream_seen_at > now() - make_interval(secs => $1), false),
	       $2 = ANY(s.capabilities),
	       e.engine_id = 'default' OR $3 = ANY(s.capabilities),
	       e.withdrawn_at IS NULL,
	       COALESCE(e.ipv4_subnet = p4.cidr, false),
	       p6.id IS NOT NULL AND e.ipv6_subnet IS NOT NULL AND e.ipv6_subnet = p6.cidr,
	       p6.id IS NOT NULL AND (e.ipv6_subnet IS NULL OR e.ipv6_subnet <> p6.cidr),
	       p4.cidr, p6.cidr,
	       n.max_peers,
	       -- Session peers only, read from vpn_peers_session_live_idx (the
	       -- predicate matches the partial index exactly): fleet
	       -- installations do not count against max_peers (ADR-0048
	       -- decision 31), and a fleet node holds up to 65,532 of them.
	       (SELECT count(*) FROM vpn_peers v WHERE v.node_id = n.id
	                                          AND v.scope = 'session' AND v.status IN ('provisioning', 'active', 'revoking')),
	       (SELECT count(*) FROM vpn_peers v WHERE v.node_id = n.id AND v.engine_id = e.engine_id
	                                          AND v.scope = 'session' AND v.status IN ('provisioning', 'active', 'revoking')),
	       COALESCE($7 = ANY(s.capabilities), false),
	       -- Mirrors engines.EngineStatus.inSync (ADR-0035).
	       COALESCE($4 = ANY(s.capabilities) AND EXISTS (
	           SELECT 1 FROM vpn_managed_engines m LEFT JOIN vpn_engine_settings st ON st.name = 'default'
	           WHERE m.node_id = n.id AND m.engine_id = e.engine_id AND m.public_key IS NOT NULL
	             AND (m.public_key <> e.server_public_key
	                  OR (st.name IS NOT NULL AND (st.params <> e.params OR m.applied_generation <> st.generation)))), false),
	       -- ADR-0040: position, smoothed load (fresh only), probe, restart.
	       n.latitude, n.longitude,
	       COALESCE(s.load_updated_at > now() - make_interval(secs => $5), false),
	       s.cpu_ewma, s.memory_ratio, s.uplink_ratio_ewma,
	       s.last_probe_at IS NOT NULL AND s.last_probe_ok IS FALSE,
	       COALESCE(s.booted_at > now() - make_interval(secs => $6), false)
	FROM vpn_nodes n
	JOIN vpn_node_status s ON s.node_id = n.id
	JOIN vpn_node_engines e ON e.node_id = n.id
	LEFT JOIN ip_pools p4 ON p4.node_id = n.id AND p4.engine_id = e.engine_id AND p4.family = 4
	LEFT JOIN ip_pools p6 ON p6.node_id = n.id AND p6.engine_id = e.engine_id AND p6.family = 6`

func scanCandidates(rows pgx.Rows) ([]Candidate, error) {
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var p4, p6 *netip.Prefix
		var lat, lon, cpu, mem, uplink *float64
		if err := rows.Scan(&c.NodeID, &c.EngineID, &c.RegionCode, &c.CountryCode, &c.City, &c.Tiers, &c.Enrolled, &c.AdminState, &c.Decommissioned, &c.Health,
			&c.StreamFresh, &c.HasPeerCommands, &c.EngineAllowed, &c.HasEngine, &c.SubnetMatches, &c.DualStack, &c.IPv6Mismatch,
			&p4, &p6, &c.MaxPeers, &c.LivePeers, &c.EngineLivePeers, &c.FleetNode, &c.OutOfSync,
			&lat, &lon, &c.HasLoad, &cpu, &mem, &uplink, &c.ProbeFailing, &c.JustBooted); err != nil {
			return nil, err
		}
		c.Position, c.HasPosition = nodePosition(lat, lon, c.CountryCode)
		if c.HasLoad {
			c.CPU, c.MemoryRatio, c.UplinkRatio = deref(cpu), deref(mem), deref(uplink)
		}
		if p4 != nil {
			c.PoolSize = ipam.PoolSize(*p4)
		}
		if p6 != nil && c.DualStack {
			c.PoolSizeV6 = ipam.PoolSize(*p6)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// nodePosition is the node's own position when both coordinates are set
// and valid (the database checks them), else its country's centroid.
func nodePosition(lat, lon *float64, country string) (geo.Point, bool) {
	if lat != nil && lon != nil {
		if p := (geo.Point{Lat: *lat, Lon: *lon}); geo.ValidPoint(p) {
			return p, true
		}
	}
	return geo.CountryCentroid(country)
}

func deref(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}

// queryArgs are the candidate query's parameters $1-$7.
func queryArgs() []any {
	return []any{StreamFreshness.Seconds(), CapabilityPeers, CapabilityEngines, CapabilityEngineSettings,
		LoadFreshness.Seconds(), BootWindow.Seconds(), ipam.CapabilityFleetAddress}
}

// Candidates loads the enrolled, enabled nodes (eligibility is decided by
// Eligible, not by this query).
func Candidates(ctx context.Context, db database.DBTX) ([]Candidate, error) {
	// Withdrawn engines are never eligible; leaving them out keeps the query
	// proportional to the engines nodes actually report.
	rows, err := db.Query(ctx, candidateQuery+` WHERE n.enrolment_status = 'enrolled' AND n.admin_state = 'enabled'
		AND n.decommissioned_at IS NULL AND e.withdrawn_at IS NULL`, queryArgs()...)
	if err != nil {
		return nil, err
	}
	return scanCandidates(rows)
}

// Scheduler selects nodes. It is safe for concurrent use.
type Scheduler struct {
	mu  sync.Mutex
	rnd *rand.Rand // guarded by mu
	// mode, limits and metrics never change after construction.
	mode    Mode
	limits  Limits
	metrics *metrics
}

// New returns a Scheduler in ModeLegacy with a random seed. Its metrics are
// not registered.
func New() *Scheduler {
	return &Scheduler{rnd: randomSource(), mode: ModeLegacy, limits: DefaultLimits(), metrics: newMetrics()}
}

// NewSeeded returns a deterministic Scheduler in ModeLegacy (tests).
func NewSeeded(seed uint64) *Scheduler {
	return &Scheduler{rnd: seededSource(seed), mode: ModeLegacy, limits: DefaultLimits(), metrics: newMetrics()}
}

func randomSource() *rand.Rand {
	return rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())) //nolint:gosec // load spreading, not security
}

func seededSource(seed uint64) *rand.Rand {
	return rand.New(rand.NewPCG(seed, seed)) //nolint:gosec // tests
}

// Mode returns the scheduler's placement mode.
func (s *Scheduler) Mode() Mode { return s.mode }

// Pick chooses among candidates with the scheduler's mode and random
// source: ModeLegacy is the package function Pick; ModeShadow returns the
// same choice and records how the geo choice would differ; ModeGeo places
// by distance and load (ADR-0040 §5). It never returns an ineligible pair.
func (s *Scheduler) Pick(cands []Candidate, r Request) (Placement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metrics.decisions.WithLabelValues(string(s.mode)).Inc()
	switch s.mode {
	case ModeGeo:
		pl, relaxed, err := pickGeo(cands, r, s.limits, s.rnd)
		if relaxed {
			s.metrics.relaxed.Inc()
		}
		return pl, err
	case ModeShadow:
		pl, err := Pick(cands, r, s.rnd)
		if err == nil {
			s.shadow(cands, r, pl)
		}
		return pl, err
	case ModeLegacy:
	}
	return Pick(cands, r, s.rnd)
}

// Select chooses a node and engine for r. The choice is advisory: Lock
// re-checks it in the transaction that creates the peer.
func (s *Scheduler) Select(ctx context.Context, db database.DBTX, r Request) (Placement, error) {
	cands, err := Candidates(ctx, db)
	if err != nil {
		return Placement{}, err
	}
	return s.Pick(cands, r)
}

// Lock locks the node's row (FOR NO KEY UPDATE, the nodes module's mode)
// and re-checks the placement's eligibility with fresh data, so concurrent
// connects cannot overbook the node or the engine's pools. Call it in the transaction that inserts the peer. The lock
// is taken in a savepoint: when the node is not eligible it is released
// again, so a caller that moves on to another node holds only that one.
func Lock(ctx context.Context, tx pgx.Tx, pl Placement, r Request) (Candidate, error) {
	nodeID := pl.NodeID
	sp, err := tx.Begin(ctx)
	if err != nil {
		return Candidate{}, err
	}
	defer func() { _ = sp.Rollback(ctx) }()
	var locked bool
	if err := sp.QueryRow(ctx, `SELECT true FROM vpn_nodes WHERE id = $1 FOR NO KEY UPDATE`, nodeID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Candidate{}, ErrNotEligible
		}
		return Candidate{}, err
	}
	rows, err := sp.Query(ctx, candidateQuery+` WHERE n.id = $8 AND e.engine_id = $9`, append(queryArgs(), nodeID, pl.EngineID)...)
	if err != nil {
		return Candidate{}, err
	}
	cands, err := scanCandidates(rows)
	if err != nil {
		return Candidate{}, err
	}
	if len(cands) != 1 || !Eligible(cands[0], r) {
		return Candidate{}, ErrNotEligible
	}
	return cands[0], sp.Commit(ctx)
}
