// Package vpn is the client-facing side of VPN access: connect (choose a
// node, allocate an address, create the peer), disconnect, the peer's
// status and client configuration, the server list and the caller's
// sessions, plus the matching admin views. Provisioning on the node happens
// asynchronously (internal/provisioning). Design:
// docs/modules/vpn-provisioning.md.
//
// Locking order: user row (FOR SHARE), subscription row (FOR UPDATE),
// device row (FOR UPDATE), node row (FOR NO KEY UPDATE, scheduler.Lock),
// pool row (FOR UPDATE, ipam.Allocate), then peer rows.
package vpn

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermPeersRead   authctx.Permission = "peers:read"
	PermPeersRevoke authctx.Permission = "peers:revoke"
	PermNodesRead   authctx.Permission = "nodes:read"
	PermNodesWrite  authctx.Permission = "nodes:write"
)

// ruleConnect bounds connect calls per account (each creates work on a node).
var ruleConnect = ratelimit.Rule{Name: "vpn.connect.user", Limit: 60, Window: time.Hour}

// Errors.
var (
	ErrSubscriptionRequired = errors.New("vpn: an active subscription is required")
	ErrDeviceNotFound       = errors.New("vpn: device not found")
	ErrDeviceRevoked        = errors.New("vpn: the device is revoked")
	ErrNoServer             = errors.New("vpn: no server is available")
	ErrRegionNotAllowed     = errors.New("vpn: the region is not included in your plan")
	ErrInvalidRegion        = errors.New("vpn: invalid region code")
	ErrPeerNotFound         = errors.New("vpn: connection not found")
	ErrForbidden            = errors.New("vpn: forbidden")
	ErrAccountInactive      = errors.New("vpn: the account is not active")
	ErrBandwidthExceeded    = errors.New("vpn: the data limit of the current subscription period is reached")
)

// Manager authorises administrative actions on a user's resources
// (implemented by *users.Service).
type Manager interface {
	CheckManage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*users.User, error)
}

// Service implements VPN access.
type Service struct {
	pool    *pgxpool.Pool
	sched   *scheduler.Scheduler
	limiter ratelimit.Hitter
	manager Manager
	client  ClientSettings
}

// NewService returns a Service.
func NewService(pool *pgxpool.Pool, sched *scheduler.Scheduler, limiter ratelimit.Hitter, manager Manager, client ClientSettings) *Service {
	return &Service{pool: pool, sched: sched, limiter: limiter, manager: manager, client: client}
}

var regionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]{1,16})?$`)

// NormalizeRegion lower-cases and validates an optional region code.
func NormalizeRegion(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s != "" && !regionPattern.MatchString(s) {
		return "", ErrInvalidRegion
	}
	return s, nil
}

// maxPlacementAttempts bounds retries when a chosen node fills up or its
// pool is exhausted between selection and locking.
const maxPlacementAttempts = 3

// Connect returns the device's connection, creating a peer if the device
// has none (or its node is no longer eligible, or another region was
// requested). created reports whether a new peer was created. The peer is
// provisioned asynchronously: it starts as "provisioning".
func (s *Service) Connect(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID, region string) (*provisioning.Peer, bool, error) {
	region, err := NormalizeRegion(region)
	if err != nil {
		return nil, false, err
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleConnect, p.UserID.String()); err != nil {
		return nil, false, err
	}
	var out *provisioning.Peer
	var created bool
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM users WHERE id = $1 FOR SHARE`, p.UserID).Scan(&status); err != nil {
			return err
		}
		if status != string(users.StatusActive) {
			return ErrAccountInactive
		}
		sub, err := subscriptions.ActiveForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if sub == nil {
			return ErrSubscriptionRequired
		}
		if region != "" && len(sub.AllowedRegions) > 0 && !contains(sub.AllowedRegions, region) {
			return ErrRegionNotAllowed
		}
		if reached, err := usage.LimitReached(ctx, tx, sub.ID); err != nil {
			return err
		} else if reached {
			return ErrBandwidthExceeded
		}
		var devStatus string
		err = tx.QueryRow(ctx, `SELECT status FROM devices WHERE id = $1 AND user_id = $2 FOR UPDATE`, deviceID, p.UserID).Scan(&devStatus)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDeviceNotFound
		}
		if err != nil {
			return err
		}
		// The key is read in its own statement, after the device lock: a
		// statement that waited for the lock would see the key rows of its
		// old snapshot (a key rotated meanwhile).
		var keyID *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM device_keys WHERE device_id = $1 AND revoked_at IS NULL`, deviceID).
			Scan(&keyID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if devStatus != "active" || keyID == nil {
			return ErrDeviceRevoked
		}
		req := scheduler.Request{AllowedRegions: sub.AllowedRegions, Region: region}

		cur, err := provisioning.LivePeerForDevice(ctx, tx, deviceID, true)
		switch {
		case errors.Is(err, provisioning.ErrPeerNotFound):
		case err != nil:
			return err
		default:
			req.PreviousNode = cur.NodeID
			if cur.DeviceKeyID == *keyID {
				keep := req
				keep.HoldsSlot = true
				if _, lerr := scheduler.Lock(ctx, tx, cur.NodeID, keep); lerr == nil {
					out = cur
					return nil
				} else if !errors.Is(lerr, scheduler.ErrNotEligible) {
					return lerr
				}
			}
			// Another region, a rotated key, or the node is no longer
			// eligible: move the device.
			reason := provisioning.RevokeMoved
			if cur.DeviceKeyID != *keyID {
				reason = provisioning.ReasonKeyRotated
			}
			if _, err := provisioning.RequestRevoke(ctx, tx, cur.ID, reason); err != nil {
				return err
			}
		}
		if req.PreviousNode == uuid.Nil {
			if err := tx.QueryRow(ctx, `SELECT node_id FROM vpn_peers WHERE device_id = $1 ORDER BY created_at DESC LIMIT 1`,
				deviceID).Scan(&req.PreviousNode); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		peer, err := s.place(ctx, tx, req, provisioning.NewPeer{UserID: p.UserID, DeviceID: deviceID, DeviceKeyID: *keyID})
		if err != nil {
			return err
		}
		out, created = peer, true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, created, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// place selects a node, locks it, allocates an address and creates the
// peer, retrying with other nodes when the choice became ineligible.
func (s *Service) place(ctx context.Context, tx pgx.Tx, req scheduler.Request, n provisioning.NewPeer) (*provisioning.Peer, error) {
	excluded := map[uuid.UUID]bool{}
	for range maxPlacementAttempts {
		cands, err := scheduler.Candidates(ctx, tx)
		if err != nil {
			return nil, err
		}
		filtered := cands[:0]
		for _, c := range cands {
			if !excluded[c.NodeID] {
				filtered = append(filtered, c)
			}
		}
		nodeID, err := s.sched.Pick(filtered, req)
		if errors.Is(err, scheduler.ErrNoEligibleNode) {
			return nil, ErrNoServer
		}
		if err != nil {
			return nil, err
		}
		peer, err := s.placeOn(ctx, tx, nodeID, req, n)
		if errors.Is(err, scheduler.ErrNotEligible) || errors.Is(err, ipam.ErrPoolExhausted) {
			excluded[nodeID] = true
			continue
		}
		return peer, err
	}
	return nil, ErrNoServer
}

// placeOn locks the node and its pool and creates the peer, in a savepoint:
// if the node cannot take the peer, rolling back releases its locks, so a
// transaction never holds a node it does not use (two connects trying
// nodes in opposite orders cannot deadlock).
func (s *Service) placeOn(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, req scheduler.Request, n provisioning.NewPeer) (*provisioning.Peer, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sp.Rollback(ctx) }()
	if _, err := scheduler.Lock(ctx, sp, nodeID, req); err != nil {
		return nil, err
	}
	pool, err := ipam.ForNode(ctx, sp, nodeID, false)
	if err != nil {
		return nil, err
	}
	addr, err := ipam.Allocate(ctx, sp, pool.ID)
	if err != nil {
		return nil, err
	}
	n.NodeID, n.PoolID, n.Address = nodeID, pool.ID, addr
	peer, err := provisioning.CreatePeer(ctx, sp, n)
	if err != nil {
		return nil, err
	}
	return peer, sp.Commit(ctx)
}

// Disconnect revokes the device's live peer. It reports false if there was
// none (disconnecting twice is not an error).
func (s *Service) Disconnect(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID) (bool, error) {
	var revoked bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, p.UserID); err != nil {
			return err
		}
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id FROM devices WHERE id = $1 FOR UPDATE`, deviceID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != p.UserID) {
			return ErrDeviceNotFound
		}
		if err != nil {
			return err
		}
		cur, err := provisioning.LivePeerForDevice(ctx, tx, deviceID, true)
		if errors.Is(err, provisioning.ErrPeerNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		revoked, err = provisioning.RequestRevoke(ctx, tx, cur.ID, provisioning.RevokeDisconnected)
		return err
	})
	return revoked, err
}

// Connection is a peer with what the client needs once it is active.
type Connection struct {
	Peer   *provisioning.Peer
	Node   NodeInfo
	Config *ClientConfig // nil until the peer is active
}

// NodeInfo is the client-safe view of a peer's node.
type NodeInfo struct {
	ID          uuid.UUID
	RegionCode  string
	CountryCode string
	City        string
}

// GetConnection returns one of the caller's peers, with the client
// configuration when it is active.
func (s *Service) GetConnection(ctx context.Context, p *authctx.Principal, peerID uuid.UUID) (*Connection, error) {
	peer, err := provisioning.GetPeer(ctx, s.pool, peerID, false)
	if errors.Is(err, provisioning.ErrPeerNotFound) || (err == nil && peer.UserID != p.UserID) {
		return nil, ErrPeerNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.connection(ctx, peer)
}

func (s *Service) connection(ctx context.Context, peer *provisioning.Peer) (*Connection, error) {
	c := &Connection{Peer: peer}
	var host string
	var port int
	if err := s.pool.QueryRow(ctx, `SELECT id, region_code, country_code, city, public_host, vpn_port FROM vpn_nodes WHERE id = $1`,
		peer.NodeID).Scan(&c.Node.ID, &c.Node.RegionCode, &c.Node.CountryCode, &c.Node.City, &host, &port); err != nil {
		return nil, err
	}
	if peer.Status != provisioning.PeerActive {
		return c, nil
	}
	eng, err := loadEngine(ctx, s.pool, peer.NodeID)
	if err != nil {
		return nil, err
	}
	cfg, err := s.client.Build(peer, host, port, eng)
	if err != nil {
		return nil, err
	}
	c.Config = cfg
	return c, nil
}

// ListConnections returns the caller's peers (live ones unless all).
func (s *Service) ListConnections(ctx context.Context, p *authctx.Principal, all bool) ([]*provisioning.Peer, error) {
	return provisioning.ListPeers(ctx, s.pool, provisioning.PeerFilter{UserID: p.UserID, LiveOnly: !all, Limit: 100})
}

// Server is a region offered to clients.
type Server struct {
	RegionCode  string
	CountryCode string
	Cities      []string
	// Load is low, medium or high (share of capacity in use).
	Load string
	// Allowed reports whether the caller's plan includes the region.
	Allowed bool
}

// Servers lists the regions that currently have an eligible node. No
// addresses or node identities are revealed.
func (s *Service) Servers(ctx context.Context, p *authctx.Principal) ([]Server, error) {
	cands, err := scheduler.Candidates(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	var allowed []string
	hasSub := true
	err = s.pool.QueryRow(ctx, `SELECT allowed_regions FROM subscriptions
		WHERE user_id = $1 AND status = 'active' AND ends_at > now()`, p.UserID).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) {
		hasSub, err = false, nil
	}
	if err != nil {
		return nil, err
	}
	type agg struct {
		s              Server
		used, capacity int64
	}
	byRegion := map[string]*agg{}
	var order []string
	for _, c := range cands {
		if !scheduler.Eligible(c, scheduler.Request{}) {
			continue
		}
		a, ok := byRegion[c.RegionCode]
		if !ok {
			a = &agg{s: Server{RegionCode: c.RegionCode, CountryCode: c.CountryCode,
				Allowed: hasSub && (len(allowed) == 0 || contains(allowed, c.RegionCode))}}
			byRegion[c.RegionCode] = a
			order = append(order, c.RegionCode)
		}
		if !contains(a.s.Cities, c.City) {
			a.s.Cities = append(a.s.Cities, c.City)
		}
		a.used += int64(c.LivePeers)
		a.capacity += c.Capacity()
	}
	sortStrings(order)
	out := make([]Server, 0, len(order))
	for _, r := range order {
		a := byRegion[r]
		share := float64(a.used) / float64(a.capacity)
		switch {
		case share < 0.5:
			a.s.Load = "low"
		case share < 0.8:
			a.s.Load = "medium"
		default:
			a.s.Load = "high"
		}
		sortStrings(a.s.Cities)
		out = append(out, a.s)
	}
	return out, nil
}

func sortStrings(xs []string) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

// Sessions returns the caller's recent VPN sessions.
func (s *Service) Sessions(ctx context.Context, p *authctx.Principal) ([]*sessions.Session, error) {
	return sessions.List(ctx, s.pool, sessions.Filter{UserID: p.UserID, Limit: 50})
}

// --- admin ----------------------------------------------------------------------

// AdminPeers lists peers (peers:read).
func (s *Service) AdminPeers(ctx context.Context, actor *authctx.Principal, f provisioning.PeerFilter) ([]*provisioning.Peer, error) {
	if !actor.Has(PermPeersRead) {
		return nil, ErrForbidden
	}
	return provisioning.ListPeers(ctx, s.pool, f)
}

// AdminPeer returns a peer with its history (peers:read).
func (s *Service) AdminPeer(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*provisioning.Peer, []provisioning.PeerEvent, error) {
	if !actor.Has(PermPeersRead) {
		return nil, nil, ErrForbidden
	}
	peer, err := provisioning.GetPeer(ctx, s.pool, id, false)
	if errors.Is(err, provisioning.ErrPeerNotFound) {
		return nil, nil, ErrPeerNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	events, err := provisioning.PeerEvents(ctx, s.pool, id)
	return peer, events, err
}

// AdminRevoke revokes a peer (peers:revoke, privilege hierarchy over its
// owner). Revoking a peer that is not live changes nothing.
func (s *Service) AdminRevoke(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*provisioning.Peer, error) {
	if !actor.Has(PermPeersRevoke) {
		return nil, ErrForbidden
	}
	var out *provisioning.Peer
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		peer, err := provisioning.GetPeer(ctx, tx, id, false)
		if errors.Is(err, provisioning.ErrPeerNotFound) {
			return ErrPeerNotFound
		}
		if err != nil {
			return err
		}
		if _, err := s.manager.CheckManage(ctx, tx, actor, peer.UserID, PermPeersRevoke); err != nil {
			return err
		}
		revoked, err := provisioning.RequestRevoke(ctx, tx, id, provisioning.RevokeAdmin)
		if err != nil {
			return err
		}
		if out, err = provisioning.GetPeer(ctx, tx, id, false); err != nil {
			return err
		}
		if !revoked {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.peer_revoked").Target("vpn_peer", id.String()).
			With("user_id", peer.UserID.String()).With("node_id", peer.NodeID.String()))
	})
	return out, err
}

// AdminSessions lists sessions (peers:read).
func (s *Service) AdminSessions(ctx context.Context, actor *authctx.Principal, f sessions.Filter) ([]*sessions.Session, error) {
	if !actor.Has(PermPeersRead) {
		return nil, ErrForbidden
	}
	return sessions.List(ctx, s.pool, f)
}

// AdminReconcile queues a reconciliation of a node (nodes:write).
func (s *Service) AdminReconcile(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) error {
	if !actor.Has(PermNodesWrite) {
		return ErrForbidden
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT true FROM vpn_nodes WHERE id = $1 FOR NO KEY UPDATE`, nodeID).Scan(&exists); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNodeNotFound
			}
			return err
		}
		if err := provisioning.EnqueueReconcileNode(ctx, tx, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_reconcile_requested").Target("vpn_node", nodeID.String()))
	})
}

// ErrNodeNotFound is returned for an unknown node.
var ErrNodeNotFound = errors.New("vpn: node not found")

// PoolView is a node's address pool with its usage.
type PoolView struct {
	Pool        *ipam.Pool
	Live        int64
	Quarantined int64
}

// AdminPool returns a node's address pool (nodes:read).
func (s *Service) AdminPool(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) (*PoolView, error) {
	if !actor.Has(PermNodesRead) {
		return nil, ErrForbidden
	}
	if err := s.nodeExists(ctx, s.pool, nodeID, false); err != nil {
		return nil, err
	}
	p, err := ipam.ForNode(ctx, s.pool, nodeID, false)
	if err != nil {
		return nil, err
	}
	live, q, err := ipam.Usage(ctx, s.pool, p.ID)
	if err != nil {
		return nil, err
	}
	return &PoolView{Pool: p, Live: live, Quarantined: q}, nil
}

// AdminSetPool creates or changes a node's address pool (nodes:write). The
// prefix must match the tunnel subnet configured in the node's engine; the
// first host is the node's own tunnel address.
func (s *Service) AdminSetPool(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID, cidr string) (*PoolView, error) {
	if !actor.Has(PermNodesWrite) {
		return nil, ErrForbidden
	}
	prefix, err := ipam.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil {
		return nil, err
	}
	var out *PoolView
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.nodeExists(ctx, tx, nodeID, true); err != nil {
			return err
		}
		p, changed, err := ipam.Set(ctx, tx, nodeID, prefix, actor.UserID)
		if err != nil {
			return err
		}
		live, q, err := ipam.Usage(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		out = &PoolView{Pool: p, Live: live, Quarantined: q}
		if !changed {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_ip_pool_set").Target("vpn_node", nodeID.String()).
			With("cidr", prefix.String()))
	})
	return out, err
}

func (s *Service) nodeExists(ctx context.Context, db database.DBTX, nodeID uuid.UUID, lock bool) error {
	q := `SELECT true FROM vpn_nodes WHERE id = $1`
	if lock {
		q += ` FOR NO KEY UPDATE`
	}
	var ok bool
	err := db.QueryRow(ctx, q, nodeID).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNodeNotFound
	}
	return err
}
