// Package scheduler chooses the node for a new VPN peer.
//
// A node is eligible only if it is enrolled, administratively enabled,
// healthy, holds an open Connect stream, advertises the peer commands, has
// reported its engine and has an address pool, serves an allowed region,
// and is below capacity. Unhealthy, disabled, maintenance and draining
// nodes are never selected. Among eligible nodes the device's previous node
// is preferred (sticky), otherwise one of the least-loaded nodes is picked
// at random so that simultaneous connects do not all land on one node.
// Capacity is re-checked under the node's row lock by Lock, inside the
// transaction that creates the peer. Design: docs/modules/scheduler.md.
package scheduler

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Capability the Agent must advertise to receive peer commands.
const CapabilityPeers = "peers.v1"

// StreamFreshness is how recently the gateway must have confirmed the
// node's Connect stream (it refreshes every 20 seconds).
const StreamFreshness = 90 * time.Second

// TopK is how many of the best-scored nodes the random pick chooses from.
const TopK = 3

// Errors.
var (
	ErrNoEligibleNode = errors.New("scheduler: no eligible node")
	ErrNotEligible    = errors.New("scheduler: the node is no longer eligible")
)

// Candidate is what the scheduler knows about a node.
type Candidate struct {
	NodeID          uuid.UUID
	RegionCode      string
	CountryCode     string
	City            string
	Enrolled        bool
	AdminState      string
	Health          string
	StreamFresh     bool
	HasPeerCommands bool
	HasEngine       bool
	// SubnetMatches reports that the pool equals the engine's subnet.
	SubnetMatches bool
	PoolSize      int64 // 0 when the node has no pool
	MaxPeers      int
	LivePeers     int
}

// Capacity is the number of peers the node can hold.
func (c Candidate) Capacity() int64 { return min(int64(c.MaxPeers), c.PoolSize) }

// Request describes the peer to place.
type Request struct {
	// AllowedRegions restricts the regions (the subscription's snapshot);
	// empty allows every region.
	AllowedRegions []string
	// Region is an optional explicit choice by the client.
	Region string
	// PreviousNode is the device's last node, preferred when eligible.
	PreviousNode uuid.UUID
	// HoldsSlot means the request is for a peer that is already live on
	// the node (it counts towards LivePeers): a full node is still
	// eligible for it.
	HoldsSlot bool
}

// Eligible reports whether c may receive a new peer for r. Every condition
// is required; this is the single place that decides it.
func Eligible(c Candidate, r Request) bool {
	switch {
	case !c.Enrolled, c.AdminState != "enabled", c.Health != "healthy", !c.StreamFresh, !c.HasPeerCommands, !c.HasEngine, !c.SubnetMatches:
		return false
	case c.PoolSize <= 0:
		return false
	case !r.HoldsSlot && int64(c.LivePeers) >= c.Capacity(), r.HoldsSlot && int64(c.LivePeers) > c.Capacity():
		return false
	case len(r.AllowedRegions) > 0 && !slices.Contains(r.AllowedRegions, c.RegionCode):
		return false
	case r.Region != "" && c.RegionCode != r.Region:
		return false
	}
	return true
}

// score is the free share of the node's capacity (higher is better).
func score(c Candidate) float64 {
	return 1 - float64(c.LivePeers)/float64(c.Capacity())
}

// Pick chooses among candidates; rnd supplies randomness (tests pass a
// seeded source). It never returns an ineligible node.
func Pick(cands []Candidate, r Request, rnd *rand.Rand) (uuid.UUID, error) {
	var ok []Candidate
	for _, c := range cands {
		if Eligible(c, r) {
			if c.NodeID == r.PreviousNode && r.PreviousNode != uuid.Nil {
				return c.NodeID, nil
			}
			ok = append(ok, c)
		}
	}
	if len(ok) == 0 {
		return uuid.Nil, ErrNoEligibleNode
	}
	sort.SliceStable(ok, func(i, j int) bool {
		si, sj := score(ok[i]), score(ok[j])
		if si != sj {
			return si > sj
		}
		return ok[i].NodeID.String() < ok[j].NodeID.String()
	})
	top := ok[:min(TopK, len(ok))]
	// Weighted by free share; a full-but-eligible node still has a tiny weight.
	var total float64
	for _, c := range top {
		total += score(c) + 1e-9
	}
	x := rnd.Float64() * total
	for _, c := range top {
		x -= score(c) + 1e-9
		if x < 0 {
			return c.NodeID, nil
		}
	}
	return top[len(top)-1].NodeID, nil
}

const candidateQuery = `
	SELECT n.id, n.region_code, n.country_code, n.city, n.enrolment_status = 'enrolled', n.admin_state, s.health,
	       COALESCE(s.stream_seen_at > now() - make_interval(secs => $1), false),
	       $2 = ANY(s.capabilities),
	       e.node_id IS NOT NULL,
	       COALESCE(e.ipv4_subnet = p.cidr, false),
	       COALESCE((2::bigint ^ (32 - masklen(p.cidr)))::bigint - 3, 0),
	       n.max_peers,
	       (SELECT count(*) FROM vpn_peers v WHERE v.node_id = n.id AND v.status IN ('provisioning', 'active', 'revoking'))
	FROM vpn_nodes n
	JOIN vpn_node_status s ON s.node_id = n.id
	LEFT JOIN vpn_node_engines e ON e.node_id = n.id
	LEFT JOIN ip_pools p ON p.node_id = n.id AND p.family = 4`

func scanCandidates(rows pgx.Rows) ([]Candidate, error) {
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.NodeID, &c.RegionCode, &c.CountryCode, &c.City, &c.Enrolled, &c.AdminState, &c.Health,
			&c.StreamFresh, &c.HasPeerCommands, &c.HasEngine, &c.SubnetMatches, &c.PoolSize, &c.MaxPeers, &c.LivePeers); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Candidates loads the enrolled, enabled nodes (eligibility is decided by
// Eligible, not by this query).
func Candidates(ctx context.Context, db database.DBTX) ([]Candidate, error) {
	rows, err := db.Query(ctx, candidateQuery+` WHERE n.enrolment_status = 'enrolled' AND n.admin_state = 'enabled'`,
		StreamFreshness.Seconds(), CapabilityPeers)
	if err != nil {
		return nil, err
	}
	return scanCandidates(rows)
}

// Scheduler selects nodes. It is safe for concurrent use.
type Scheduler struct {
	mu  sync.Mutex
	rnd *rand.Rand
}

// New returns a Scheduler with a random seed.
func New() *Scheduler {
	return &Scheduler{rnd: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))} //nolint:gosec // load spreading, not security
}

// NewSeeded returns a deterministic Scheduler (tests).
func NewSeeded(seed uint64) *Scheduler {
	return &Scheduler{rnd: rand.New(rand.NewPCG(seed, seed))} //nolint:gosec // tests
}

// Pick chooses among candidates with the scheduler's random source.
func (s *Scheduler) Pick(cands []Candidate, r Request) (uuid.UUID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Pick(cands, r, s.rnd)
}

// Select chooses a node for r. The choice is advisory: Lock re-checks it in
// the transaction that creates the peer.
func (s *Scheduler) Select(ctx context.Context, db database.DBTX, r Request) (uuid.UUID, error) {
	cands, err := Candidates(ctx, db)
	if err != nil {
		return uuid.Nil, err
	}
	return s.Pick(cands, r)
}

// Lock locks the node's row (FOR NO KEY UPDATE, the nodes module's mode)
// and re-checks eligibility with fresh data, so concurrent connects cannot
// overbook it. Call it in the transaction that inserts the peer. The lock
// is taken in a savepoint: when the node is not eligible it is released
// again, so a caller that moves on to another node holds only that one.
func Lock(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, r Request) (Candidate, error) {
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
	rows, err := sp.Query(ctx, candidateQuery+` WHERE n.id = $3`, StreamFreshness.Seconds(), CapabilityPeers, nodeID)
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
