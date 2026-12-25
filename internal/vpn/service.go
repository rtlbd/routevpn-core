// Package vpn is the client-facing side of VPN access: connect (choose a
// node, allocate an address, create the peer), disconnect, the peer's
// status and client configuration, the server list and the caller's
// sessions, plus the matching admin views. Provisioning on the node happens
// asynchronously (internal/provisioning). Design:
// docs/modules/vpn-provisioning.md.
//
// Locking order in Connect: user row (FOR SHARE), subscription row (FOR
// UPDATE), device row (FOR UPDATE), the device's live session peer row (FOR
// UPDATE, provisioning.LiveSessionPeerForDevice), node row (FOR NO KEY UPDATE,
// scheduler.Lock), pool row (FOR UPDATE, ipam.Allocate), then the new peer
// row. The fleet branch (fleetconnect.go) takes, after the device row, the
// chosen fleet installation (FOR UPDATE), the IPv4 fleet pool row (FOR NO
// KEY UPDATE) and the device's address row (ipam.AllocateFleet), then one
// node's sync row (FOR KEY SHARE, provisioning.CreateFleetPeer). Anything that locks both a node and its peers takes the peers first
// (provisioning.LockNodePeers) so it cannot deadlock against Connect.
// Connect holds at most one node lock at a time: a device that keeps its
// node locks it with scheduler.Lock; one that moves releases it first (a
// failed Lock rolls back its savepoint) or never takes it (in geo mode
// moveIfWorse decides from unlocked candidates before Lock), and place
// then locks only the node it tries. No DNS is waited for: the request's
// origin, including whether it came through a node, is resolved by the
// API's middleware from an address set loaded in the background
// (internal/origin, ADR-0049).
package vpn

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/origin"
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

// Connect calls are limited per device, with a ceiling per account (each
// call can create work on a node). Every device of an account has its own
// 60 an hour, the limit a whole account had before, so no device gets more
// than it did and one busy device no longer uses up its siblings'
// allowance. The account ceiling of 240 an hour (four devices at their
// limit) keeps one account bounded whatever its device limit (up to 100).
// Device IDs come from the client and are looked up only after the limits
// are checked, so the ceiling also bounds calls with made-up IDs. Both
// fail closed.
var (
	ruleConnectDevice = ratelimit.Rule{Name: "vpn.connect.device", Limit: 60, Window: time.Hour}
	ruleConnectUser   = ratelimit.Rule{Name: "vpn.connect.user", Limit: 240, Window: time.Hour}
)

// Errors.
var (
	ErrSubscriptionRequired = errors.New("vpn: an active subscription is required")
	ErrDeviceNotFound       = errors.New("vpn: device not found")
	ErrDeviceRevoked        = errors.New("vpn: the device is revoked")
	ErrNoServer             = errors.New("vpn: no server is available")
	ErrRegionNotAllowed     = errors.New("vpn: the region is not included in your plan")
	ErrInvalidRegion        = errors.New("vpn: invalid region code")
	ErrInvalidCountry       = errors.New("vpn: invalid country code")
	ErrRegionAndCountry     = errors.New("vpn: a connect names a region or a country, not both")
	ErrPeerNotFound         = errors.New("vpn: connection not found")
	ErrForbidden            = errors.New("vpn: forbidden")
	ErrAccountInactive      = errors.New("vpn: the account is not active")
	ErrBandwidthExceeded    = errors.New("vpn: the data limit of the current subscription period is reached")
	// ErrNotConnected: the device has no active connection, so it has no
	// configuration yet (connect first, or wait until it is active).
	ErrNotConnected = errors.New("vpn: the device has no active connection")
	// ErrKeyNotStored: the device generated its own key, so the Core cannot
	// include the private key; a new Core-generated key is needed.
	ErrKeyNotStored = errors.New("vpn: the device holds its own private key; create a new configuration")
)

// KeyStore returns the private key the Core holds for an active device key
// (implemented by *devices.Service). stored is false for a key the device
// generated itself.
type KeyStore interface {
	PrivateKey(ctx context.Context, db database.DBTX, deviceKeyID uuid.UUID) (private string, stored bool, err error)
}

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
	keys    KeyStore
	// fleet are the fleet settings (WithFleet; off by default).
	fleet  FleetSettings
	fleetM *fleetMetrics
}

// NewService returns a Service. keys may be nil: DeviceConfig then reports
// every key as not stored.
func NewService(pool *pgxpool.Pool, sched *scheduler.Scheduler, limiter ratelimit.Hitter, manager Manager, client ClientSettings, keys KeyStore) *Service {
	return &Service{pool: pool, sched: sched, limiter: limiter, manager: manager, client: client, keys: keys,
		fleetM: newFleetMetrics()}
}

var regionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]{1,16})?$`)

// RegionAuto is the region code an app sends to let the Core choose
// (ADR-0040 §1). It means the same as an empty or absent region_code.
const RegionAuto = "auto"

// NormalizeRegion lower-cases and validates an optional region code. ""
// means "auto": the Core chooses. "auto" in any case (RegionAuto) is
// mapped to "". No region is called "auto": region codes start with a
// two-letter country code.
func NormalizeRegion(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == RegionAuto {
		return "", nil
	}
	if s != "" && !regionPattern.MatchString(s) {
		return "", ErrInvalidRegion
	}
	return s, nil
}

var countryPattern = regexp.MustCompile(`^[A-Z]{2}$`)

// NormalizeCountry upper-cases and validates an optional ISO 3166-1
// alpha-2 country code; "" means none.
func NormalizeCountry(s string) (string, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s != "" && !countryPattern.MatchString(s) {
		return "", ErrInvalidCountry
	}
	return s, nil
}

// Target is what a connect asks for: a region, a country, or neither
// (auto). A country means any server in it (POST /api/v1/vpn/connect
// country_code): the Core chooses among the country's nodes as it does
// for auto, with the client's location in shadow and geo mode, so the
// device gets the best server of that country.
type Target struct {
	// Region is a region code ("sg", "us-east"); "" or "auto" for auto.
	Region string
	// Country is an ISO 3166-1 alpha-2 code, any case. Not with Region.
	Country string
}

// maxPlacementAttempts bounds retries when a chosen node fills up or its
// pool is exhausted between selection and locking.
const maxPlacementAttempts = 3

// Connect returns the device's connection, creating a peer if the device
// has none (or its node is no longer eligible, or another region was
// requested, or the scheduler moves it: ADR-0040 §6). created reports
// whether a new peer was created. The peer is provisioned asynchronously:
// it starts as "provisioning".
//
// For an auto request (region "", "auto" or absent) a scheduler in shadow
// or geo mode also uses the client's approximate location: the request's
// origin (origin.From(ctx), resolved by the API's middleware), or, when it
// has none (the device calls through its tunnel), the device's last known
// location (ADR-0049 §7). A successful connect records the origin on the
// device and in its connect history (ADR-0049 §3); the location is never
// logged.
func (s *Service) Connect(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID, region string) (*provisioning.Peer, bool, error) {
	return s.ConnectScope(ctx, p, deviceID, region, ConnectAuto)
}

// Kinds of connection a connect may ask for (POST /api/v1/vpn/connect
// "scope", ADR-0048 Phase 3).
const (
	// ConnectAuto: the device's fleet installation when the fleet can
	// serve the request, else a session peer.
	ConnectAuto = ""
	// ConnectSession: a session peer; the fleet is not used.
	ConnectSession = provisioning.ScopeSession
	// ConnectFleet: a fleet installation only; ErrNoServer when the fleet
	// cannot serve the request (no usable fleet node, the address pool is
	// exhausted, or the mode does not include the account).
	ConnectFleet = provisioning.ScopeFleet
)

// ErrInvalidScope: a connect asked for an unknown scope.
var ErrInvalidScope = errors.New("vpn: unknown connection scope")

// ConnectScope is Connect for the given kind of connection (ConnectAuto,
// ConnectSession or ConnectFleet).
func (s *Service) ConnectScope(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID, region, scope string) (*provisioning.Peer, bool, error) {
	return s.ConnectTo(ctx, p, deviceID, Target{Region: region}, scope)
}

// ConnectTo is ConnectScope for a Target: a region, a country or auto. A
// country connect keeps the device's live peer while its node is in the
// country and still eligible, as a region connect does for the region.
func (s *Service) ConnectTo(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID, t Target, scope string) (*provisioning.Peer, bool, error) {
	switch scope {
	case ConnectAuto, ConnectSession, ConnectFleet:
	default:
		return nil, false, ErrInvalidScope
	}
	region, err := NormalizeRegion(t.Region)
	if err != nil {
		return nil, false, err
	}
	country, err := NormalizeCountry(t.Country)
	if err != nil {
		return nil, false, err
	}
	if region != "" && country != "" {
		return nil, false, ErrRegionAndCountry
	}
	if err := s.enforceConnectLimits(ctx, p.UserID, deviceID); err != nil {
		return nil, false, err
	}
	// The origin was resolved before any transaction (internal/origin):
	// nothing here waits for DNS. Legacy mode ignores the location.
	from := origin.From(ctx)
	useLocation := region == "" && s.sched.Mode() != scheduler.ModeLegacy
	var client geo.Client
	if useLocation {
		client = from.Placement()
	}
	var out *provisioning.Peer
	var created bool
	// moveReason is set when the connect moves the device off its live
	// peer; the move is counted only once the transaction has committed.
	var moveReason string
	connect := func(tx pgx.Tx) error {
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
		if country != "" && len(sub.AllowedRegions) > 0 {
			if allowed, err := countryAllowed(ctx, tx, country, sub.AllowedRegions); err != nil {
				return err
			} else if !allowed {
				return ErrRegionNotAllowed
			}
		}
		if reached, err := usage.LimitReached(ctx, tx, sub.ID); err != nil {
			return err
		} else if reached {
			return ErrBandwidthExceeded
		}
		// The device's last known location is read with the lock: it
		// stands in for a request without one (ADR-0049 §7).
		var devStatus string
		var lastCountry *string
		var lastLat, lastLon *float64
		var lastFresh bool
		err = tx.QueryRow(ctx, `SELECT status, last_country, last_lat, last_lon,
				COALESCE(last_location_at > now() - make_interval(secs => $3::float8), false)
			FROM devices WHERE id = $1 AND user_id = $2 FOR UPDATE`, deviceID, p.UserID, lastLocationMaxAge.Seconds()).
			Scan(&devStatus, &lastCountry, &lastLat, &lastLon, &lastFresh)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDeviceNotFound
		}
		if err != nil {
			return err
		}
		if useLocation && !client.Known {
			client = lastLocation(lastCountry, lastLat, lastLon, lastFresh)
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
		// The fleet first (ADR-0048 Phase 3): with the mode on and a
		// usable fleet node, the device's fleet installation answers.
		if scope != ConnectSession && s.fleet.On() {
			peer, made, ok, err := s.connectFleet(ctx, tx, p.UserID, deviceID, *keyID, sub, region, country, client)
			if err != nil {
				return err
			}
			if ok {
				out, created = peer, made
				return nil
			}
		}
		if scope == ConnectFleet {
			return ErrNoServer
		}
		req := scheduler.Request{AllowedRegions: sub.AllowedRegions, Region: region, Country: country, Tier: sub.Tier, Client: client}
		newPeer := provisioning.NewPeer{UserID: p.UserID, DeviceID: deviceID, DeviceKeyID: *keyID}

		// The session peer only: fleet installations (ADR-0048 Phase 3)
		// are not placed by the scheduler and are never moved or revoked
		// by a connect.
		cur, err := provisioning.LiveSessionPeerForDevice(ctx, tx, deviceID, true)
		switch {
		case errors.Is(err, provisioning.ErrPeerNotFound):
		case err != nil:
			return err
		default:
			req.PreviousNode, req.PreviousEngine = cur.NodeID, cur.EngineID
			if cur.DeviceKeyID == *keyID && s.sched.Mode() == scheduler.ModeGeo {
				peer, reason, err := s.moveIfWorse(ctx, tx, cur, req, newPeer)
				if err != nil {
					return err
				}
				if reason != "" {
					out, created, moveReason = peer, true, reason
					return nil
				}
			}
			if cur.DeviceKeyID == *keyID {
				keep := req
				keep.HoldsSlot = true
				if _, lerr := scheduler.Lock(ctx, tx, scheduler.Placement{NodeID: cur.NodeID, EngineID: cur.EngineID}, keep); lerr == nil {
					// In use again: the idle sweep must not take it.
					if err := provisioning.TouchPeer(ctx, tx, cur.ID); err != nil {
						return err
					}
					out = cur
					return nil
				} else if !errors.Is(lerr, scheduler.ErrNotEligible) {
					return lerr
				}
				moveReason = scheduler.MoveIneligible
			}
			// Another region, a rotated key, the node is no longer
			// eligible, or the scheduler moves the device (ADR-0040 §6):
			// move it.
			reason := provisioning.RevokeMoved
			if cur.DeviceKeyID != *keyID {
				reason = provisioning.ReasonKeyRotated
			}
			if _, err := provisioning.RequestRevoke(ctx, tx, cur.ID, reason); err != nil {
				return err
			}
		}
		if req.PreviousNode == uuid.Nil {
			if err := tx.QueryRow(ctx, `SELECT node_id, engine_id FROM vpn_peers WHERE device_id = $1 AND scope = 'session'
				ORDER BY created_at DESC LIMIT 1`,
				deviceID).Scan(&req.PreviousNode, &req.PreviousEngine); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		peer, err := s.place(ctx, tx, req, newPeer, uuid.Nil)
		if err != nil {
			return err
		}
		out, created = peer, true
		return nil
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := connect(tx); err != nil {
			return err
		}
		// Every success exit, session or fleet, under the device lock
		// taken in connect. A failed connect records nothing.
		return devices.RecordConnect(ctx, tx, devices.Connect{DeviceID: deviceID, UserID: p.UserID, Origin: from,
			RequestedRegion: region, Scope: out.Scope, NodeID: out.NodeID})
	})
	if err != nil {
		return nil, false, err
	}
	if moveReason != "" {
		s.sched.RecordMove(moveReason)
	}
	return out, created, nil
}

// lastLocationMaxAge is how old a device's last known location may be to
// stand in for a connect without one (ADR-0049 §7).
const lastLocationMaxAge = 7 * 24 * time.Hour

// lastLocation is a device's last known location for placement, from its
// stored columns: the rounded point, else the country's centroid, else
// unknown; unknown too unless it was recorded within lastLocationMaxAge
// (fresh).
func lastLocation(country *string, lat, lon *float64, fresh bool) geo.Client {
	if !fresh {
		return geo.Client{}
	}
	cc := ""
	if country != nil {
		cc = *country
	}
	if lat != nil && lon != nil {
		if p := (geo.Point{Lat: *lat, Lon: *lon}); geo.ValidPoint(p) {
			return geo.Client{Country: cc, Point: p, Known: true, Precise: true}
		}
	}
	if p, ok := geo.CountryCentroid(cc); ok {
		return geo.Client{Country: cc, Point: p, Known: true}
	}
	return geo.Client{}
}

// countryAllowed reports whether a plan restricted to allowed includes a
// region with a node in country. A country with no node at all counts as
// allowed: the placement then answers ErrNoServer, as for an empty region.
func countryAllowed(ctx context.Context, tx pgx.Tx, country string, allowed []string) (bool, error) {
	var exists, inPlan bool
	err := tx.QueryRow(ctx, `SELECT count(*) > 0, COALESCE(bool_or(region_code = ANY($2)), false)
		FROM vpn_nodes WHERE country_code = $1 AND decommissioned_at IS NULL`, country, allowed).Scan(&exists, &inPlan)
	if err != nil {
		return false, fmt.Errorf("vpn: read the regions of a country: %w", err)
	}
	return !exists || inPlan, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// moveIfWorse moves the device off its live peer cur when the scheduler
// finds its node clearly worse (Scheduler.ShouldMove, ADR-0040 §6): it
// revokes cur (moved) and places a new peer on another node, and returns
// the reason. It runs before cur's node is locked, so a moving connect
// never holds two node locks, and in a savepoint: if no other node can
// take the peer after all (it filled up meanwhile), the revocation is
// rolled back, the reason is "" and the caller keeps cur. A move never
// puts the device back on its own node, which would only cost two
// session resets (ADR-0028).
//
// An ineligible placement is left to the caller: ineligibility can be the
// engine's alone (withdrawn, out of sync), and the caller's Lock, revoke
// and place then prefer another engine of the same node, as in legacy
// mode, rather than a node elsewhere and a distance move back later.
func (s *Service) moveIfWorse(ctx context.Context, tx pgx.Tx, cur *provisioning.Peer, req scheduler.Request, n provisioning.NewPeer) (*provisioning.Peer, string, error) {
	cands, err := scheduler.Candidates(ctx, tx)
	if err != nil {
		return nil, "", err
	}
	move, reason := s.sched.ShouldMove(cands, scheduler.Placement{NodeID: cur.NodeID, EngineID: cur.EngineID}, req)
	if !move || reason == scheduler.MoveIneligible {
		return nil, "", nil
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = sp.Rollback(ctx) }()
	if _, err := provisioning.RequestRevoke(ctx, sp, cur.ID, provisioning.RevokeMoved); err != nil {
		return nil, "", err
	}
	peer, err := s.place(ctx, sp, req, n, cur.NodeID)
	if errors.Is(err, ErrNoServer) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return peer, reason, sp.Commit(ctx)
}

// place selects a node and engine, locks the node, allocates addresses and
// creates the peer, retrying with other placements when the choice became
// ineligible. It never uses the node avoid (uuid.Nil: none).
func (s *Service) place(ctx context.Context, tx pgx.Tx, req scheduler.Request, n provisioning.NewPeer, avoid uuid.UUID) (*provisioning.Peer, error) {
	excluded := map[scheduler.Placement]bool{}
	for range maxPlacementAttempts {
		cands, err := scheduler.Candidates(ctx, tx)
		if err != nil {
			return nil, err
		}
		filtered := cands[:0]
		for _, c := range cands {
			if c.NodeID != avoid && !excluded[scheduler.Placement{NodeID: c.NodeID, EngineID: c.EngineID}] {
				filtered = append(filtered, c)
			}
		}
		pl, err := s.sched.Pick(filtered, req)
		if errors.Is(err, scheduler.ErrNoEligibleNode) {
			return nil, ErrNoServer
		}
		if err != nil {
			return nil, err
		}
		peer, err := s.placeOn(ctx, tx, pl, req, n)
		if errors.Is(err, scheduler.ErrNotEligible) || errors.Is(err, ipam.ErrPoolExhausted) {
			excluded[pl] = true
			continue
		}
		return peer, err
	}
	return nil, ErrNoServer
}

// placeOn locks the node and the engine's pools and creates the peer, in a
// savepoint: if the engine cannot take the peer, rolling back releases its
// locks, so a transaction never holds a node it does not use (two connects
// trying nodes in opposite orders cannot deadlock). On a dual-stack engine
// the peer gets an IPv4 and an IPv6 address; the IPv4 pool is locked
// before the IPv6 pool (the ipam locking order).
func (s *Service) placeOn(ctx context.Context, tx pgx.Tx, pl scheduler.Placement, req scheduler.Request, n provisioning.NewPeer) (*provisioning.Peer, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sp.Rollback(ctx) }()
	cand, err := scheduler.Lock(ctx, sp, pl, req)
	if err != nil {
		return nil, err
	}
	pool, err := ipam.Get(ctx, sp, pl.NodeID, pl.EngineID, ipam.IPv4, false)
	if err != nil {
		return nil, err
	}
	addr, err := ipam.Allocate(ctx, sp, pool.ID)
	if err != nil {
		return nil, err
	}
	n.NodeID, n.EngineID, n.PoolID, n.Address = pl.NodeID, pl.EngineID, pool.ID, addr
	if cand.DualStack {
		pool6, err := ipam.Get(ctx, sp, pl.NodeID, pl.EngineID, ipam.IPv6, false)
		if err != nil {
			return nil, err
		}
		addr6, err := ipam.Allocate(ctx, sp, pool6.ID)
		if err != nil {
			return nil, err
		}
		n.PoolV6ID, n.AddressV6 = &pool6.ID, &addr6
	}
	peer, err := provisioning.CreatePeer(ctx, sp, n)
	if err != nil {
		return nil, err
	}
	return peer, sp.Commit(ctx)
}

// enforceConnectLimits applies ruleConnectDevice, then ruleConnectUser.
// The device is checked first, so a device over its limit does not use the
// account's allowance. The device key includes the account, so a device ID
// from another account cannot use up this account's allowance, or the
// reverse. A refusal by either is *ratelimit.ExceededError (429
// rate_limited with Retry-After); an unavailable limiter is
// ratelimit.ErrUnavailable (503).
func (s *Service) enforceConnectLimits(ctx context.Context, userID, deviceID uuid.UUID) error {
	if err := ratelimit.Enforce(ctx, s.limiter, ruleConnectDevice, userID.String()+":"+deviceID.String()); err != nil {
		return fmt.Errorf("vpn: connect limit per device: %w", err)
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleConnectUser, userID.String()); err != nil {
		return fmt.Errorf("vpn: connect limit per account: %w", err)
	}
	return nil
}

// Disconnect ends the device's use of its peer without removing it from the
// node (ADR-0028): every peer change on a 3x-ui inbound resets the sessions
// of all its clients, so the peer stays for the next connect, and the idle
// peer sweep removes it once it has been unused for VPN_PEER_IDLE_TTL.
// Revoking the device (or any loss of entitlement) still removes it at
// once. It reports whether the device has a live session peer or a live
// fleet installation (ADR-0048 Phase 3; a disconnect leaves those in place
// too); disconnecting twice is not an error.
func (s *Service) Disconnect(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID) (bool, error) {
	var live bool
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
		_, err = provisioning.LiveSessionPeerForDevice(ctx, tx, deviceID, false)
		if err == nil {
			live = true
			return nil
		}
		if !errors.Is(err, provisioning.ErrPeerNotFound) {
			return err
		}
		_, err = provisioning.RecentFleetPeerForDevice(ctx, tx, deviceID, false)
		if errors.Is(err, provisioning.ErrPeerNotFound) {
			return nil
		}
		live = err == nil
		return err
	})
	return live, err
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
	eng, err := loadEngine(ctx, s.pool, peer.NodeID, peer.EngineID)
	if err != nil {
		return nil, err
	}
	// The default engine keeps the node's configured public port (which may
	// be NAT-mapped); other engines are reached on their own listen port.
	if peer.EngineID != nodes.DefaultEngineID {
		port = eng.ListenPort
	}
	cfg, err := s.client.Build(peer, host, port, eng)
	if err != nil {
		return nil, err
	}
	c.Config = cfg
	return c, nil
}

// DeviceConfig is a device's complete configuration file, private key
// included (ADR-0034).
type DeviceConfig struct {
	Connection *Connection
	// Text is the AmneziaWG / wg-quick file with the PrivateKey line.
	Text string
}

// DeviceConfig returns the complete configuration of one of the caller's
// devices: its active connection's configuration with the private key the
// Core holds for the device's key. The connection is the device's session
// peer when it is active, else its most recently used active fleet
// installation (ADR-0048 decision 36). Another user's device is reported
// as not found. Each disclosure is audited.
func (s *Service) DeviceConfig(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID) (*DeviceConfig, error) {
	var owner uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM devices WHERE id = $1`, deviceID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != p.UserID) {
		return nil, ErrDeviceNotFound
	}
	if err != nil {
		return nil, err
	}
	peer, err := activeConnectionOf(ctx, s.pool, deviceID)
	if errors.Is(err, provisioning.ErrPeerNotFound) {
		return nil, ErrNotConnected
	}
	if err != nil {
		return nil, err
	}
	if s.keys == nil {
		return nil, ErrKeyNotStored
	}
	private, stored, err := s.keys.PrivateKey(ctx, s.pool, peer.DeviceKeyID)
	if err != nil {
		return nil, err
	}
	if !stored {
		return nil, ErrKeyNotStored
	}
	c, err := s.connection(ctx, peer)
	if err != nil {
		return nil, err
	}
	if c.Config == nil {
		return nil, ErrNotConnected
	}
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Record(ctx, tx, audit.User(p.UserID, "devices.config_viewed").Target("device", deviceID.String()).
			With("connection_id", peer.ID.String()).With("key_id", peer.DeviceKeyID.String()))
	}); err != nil {
		return nil, err
	}
	return &DeviceConfig{Connection: c, Text: WithPrivateKey(c.Config.Text, private)}, nil
}

// activeConnectionOf returns the device's active session peer, else its
// most recently used active fleet installation (ErrPeerNotFound if it has
// neither).
func activeConnectionOf(ctx context.Context, db database.DBTX, deviceID uuid.UUID) (*provisioning.Peer, error) {
	peer, err := provisioning.LiveSessionPeerForDevice(ctx, db, deviceID, false)
	if err == nil && peer.Status == provisioning.PeerActive {
		return peer, nil
	}
	if err != nil && !errors.Is(err, provisioning.ErrPeerNotFound) {
		return nil, err
	}
	return provisioning.RecentFleetPeerForDevice(ctx, db, deviceID, true)
}

// ListConnections returns the caller's peers (live ones unless all): its
// session peers, and for each device only its most recently used fleet
// installation, not one per fleet node (ADR-0048 decision 36).
func (s *Service) ListConnections(ctx context.Context, p *authctx.Principal, all bool) ([]*provisioning.Peer, error) {
	return provisioning.ListConnections(ctx, s.pool, p.UserID, !all, 100)
}

// Server is a region offered to clients.
type Server struct {
	RegionCode  string
	CountryCode string
	Cities      []string
	// Load is low, medium or high (share of the session nodes' capacity
	// in use; fleet nodes add neither use nor capacity, ADR-0048 decision
	// 31, so a region served only by fleet nodes is low).
	Load string
	// Allowed reports whether the caller's plan includes the region.
	Allowed bool
}

// Servers lists the regions that currently have an eligible session node
// and, when VPN_FLEET_MODE includes the caller and it has an active
// subscription, the regions of the fleet nodes a fleet connect could use
// for it (fleetServers): one entry per region, sorted by code, with the
// cities of both kinds of node. Allowed is the plan's region list for
// both kinds. No addresses or node identities are revealed.
func (s *Service) Servers(ctx context.Context, p *authctx.Principal) ([]Server, error) {
	cands, err := scheduler.Candidates(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	var allowed []string
	var tier string
	hasSub := true
	err = s.pool.QueryRow(ctx, `SELECT allowed_regions, tier FROM subscriptions
		WHERE user_id = $1 AND status = 'active' AND ends_at > now()`, p.UserID).Scan(&allowed, &tier)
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
	// Candidates are per engine; a node counts once: its live peers, and
	// the smaller of max_peers and its eligible engines' pool room.
	type nodeAgg struct {
		c         scheduler.Candidate
		poolRoom  int64
		maxPeers  int64
		livePeers int64
	}
	byNode := map[uuid.UUID]*nodeAgg{}
	var nodeOrder []uuid.UUID
	for _, c := range cands {
		if !scheduler.Eligible(c, scheduler.Request{}) {
			continue
		}
		n, ok := byNode[c.NodeID]
		if !ok {
			n = &nodeAgg{c: c, maxPeers: int64(c.MaxPeers), livePeers: int64(c.LivePeers)}
			byNode[c.NodeID] = n
			nodeOrder = append(nodeOrder, c.NodeID)
		}
		n.poolRoom += c.Capacity() - int64(c.EngineLivePeers)
	}
	for _, id := range nodeOrder {
		n := byNode[id]
		c := n.c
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
		a.used += n.livePeers
		a.capacity += min(n.maxPeers, n.livePeers+n.poolRoom)
	}
	var fleet []provisioning.FleetConnectNode
	if hasSub {
		if fleet, err = s.fleetServers(ctx, p.UserID, tier); err != nil {
			return nil, err
		}
	}
	for _, n := range fleet {
		a, ok := byRegion[n.RegionCode]
		if !ok {
			a = &agg{s: Server{RegionCode: n.RegionCode, CountryCode: n.CountryCode,
				Allowed: len(allowed) == 0 || contains(allowed, n.RegionCode)}}
			byRegion[n.RegionCode] = a
			order = append(order, n.RegionCode)
		}
		if !contains(a.s.Cities, n.City) {
			a.s.Cities = append(a.s.Cities, n.City)
		}
	}
	sortStrings(order)
	out := make([]Server, 0, len(order))
	for _, r := range order {
		a := byRegion[r]
		share := 0.0 // no session capacity: only fleet nodes
		if a.capacity > 0 {
			share = float64(a.used) / float64(a.capacity)
		}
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

// fleetServers returns the fleet nodes a fleet connect could use for the
// account on its plan's tier, in every region (Servers flags the plan's
// regions as it does for session nodes): none when VPN_FLEET_MODE excludes
// the account (FleetIncludes, as connect and profile decide), else
// provisioning.FleetUsableNodes. Off costs no query.
func (s *Service) fleetServers(ctx context.Context, userID uuid.UUID, tier string) ([]provisioning.FleetConnectNode, error) {
	in, err := provisioning.FleetIncludes(ctx, s.pool, s.fleet.FleetSettings, userID)
	if err != nil || !in {
		return nil, err
	}
	return provisioning.FleetUsableNodes(ctx, s.pool, tier, nil, "")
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

// AdminSessions lists sessions with their accounts and devices (peers:read).
// Filtering by e-mail address needs users:read (ErrForbidden). What the
// actor may not see is nil: the e-mail address without users:read, the
// device's name without devices:read, and where the device connected from
// without devices:read or when the account holds a permission the actor
// lacks (ADR-0058 §6). The actor's own sessions are not hidden for that
// second reason.
func (s *Service) AdminSessions(ctx context.Context, actor *authctx.Principal, f sessions.Filter) ([]*sessions.AdminSession, error) {
	if !actor.Has(PermPeersRead) || f.Email != "" && !actor.Has(users.PermUsersRead) {
		return nil, ErrForbidden
	}
	list, err := sessions.AdminList(ctx, s.pool, f)
	if err != nil {
		return nil, err
	}
	readsDevices := actor.Has(devices.PermRead)
	var above map[uuid.UUID]bool
	if readsDevices {
		if above, err = s.accountsAbove(ctx, actor, list); err != nil {
			return nil, err
		}
	}
	for _, x := range list {
		if !actor.Has(users.PermUsersRead) {
			x.UserEmail = nil
		}
		if !readsDevices {
			x.DeviceName = nil
		}
		if !readsDevices || above[x.UserID] {
			x.HideOrigin()
		}
	}
	return list, nil
}

// accountsAbove returns the accounts in list, other than the actor's own,
// that hold a permission the actor lacks: the privilege hierarchy of
// users.Service.CheckRead, for a whole page in one query.
func (s *Service) accountsAbove(ctx context.Context, actor *authctx.Principal, list []*sessions.AdminSession) (map[uuid.UUID]bool, error) {
	seen := map[uuid.UUID]bool{actor.UserID: true}
	var ids []uuid.UUID
	for _, x := range list {
		// An address to hide is the only reason to ask.
		if x.LastIP != nil && !seen[x.UserID] {
			seen[x.UserID] = true
			ids = append(ids, x.UserID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	held := make([]string, len(actor.Permissions))
	for i, p := range actor.Permissions {
		held[i] = string(p)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ur.user_id FROM user_roles ur JOIN role_permissions rp ON rp.role_id = ur.role_id
		WHERE ur.user_id = ANY($1) AND NOT (rp.permission = ANY($2::text[]))`, ids, held)
	if err != nil {
		return nil, fmt.Errorf("vpn: accounts above the reader: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("vpn: accounts above the reader: %w", err)
	}
	above := make(map[uuid.UUID]bool, len(found))
	for _, id := range found {
		above[id] = true
	}
	return above, nil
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

// PoolView is an engine's address pool with its usage.
type PoolView struct {
	Pool        *ipam.Pool
	Live        int64
	Quarantined int64
}

func poolView(ctx context.Context, db database.DBTX, p *ipam.Pool) (*PoolView, error) {
	live, q, err := ipam.Usage(ctx, db, p)
	if err != nil {
		return nil, err
	}
	return &PoolView{Pool: p, Live: live, Quarantined: q}, nil
}

// AdminPool returns the IPv4 pool of a node's "default" engine (nodes:read).
func (s *Service) AdminPool(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) (*PoolView, error) {
	return s.AdminEnginePool(ctx, actor, nodeID, nodes.DefaultEngineID, ipam.IPv4)
}

// AdminEnginePool returns one pool of a node's engine (nodes:read).
func (s *Service) AdminEnginePool(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID, engineID string, family int) (*PoolView, error) {
	if !actor.Has(PermNodesRead) {
		return nil, ErrForbidden
	}
	if err := s.nodeExists(ctx, s.pool, nodeID, false); err != nil {
		return nil, err
	}
	p, err := ipam.Get(ctx, s.pool, nodeID, engineID, family, false)
	if err != nil {
		return nil, err
	}
	return poolView(ctx, s.pool, p)
}

// AdminPools lists a node's pools with their usage (nodes:read).
func (s *Service) AdminPools(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) ([]*PoolView, error) {
	if !actor.Has(PermNodesRead) {
		return nil, ErrForbidden
	}
	if err := s.nodeExists(ctx, s.pool, nodeID, false); err != nil {
		return nil, err
	}
	pools, err := ipam.List(ctx, s.pool, nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]*PoolView, 0, len(pools))
	for _, p := range pools {
		v, err := poolView(ctx, s.pool, p)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// AdminSetPool creates or changes the IPv4 pool of a node's "default"
// engine (nodes:write).
func (s *Service) AdminSetPool(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID, cidr string) (*PoolView, error) {
	return s.AdminSetEnginePool(ctx, actor, nodeID, nodes.DefaultEngineID, ipam.IPv4, cidr)
}

// AdminSetEnginePool creates or changes one pool of a node's engine
// (nodes:write). The prefix must be of the given family, must match the
// tunnel subnet the engine reports (or peers are not placed on it), must
// not overlap the node's other pools, and can only change while no live
// peer uses the pool. The first host is the engine's own tunnel address.
func (s *Service) AdminSetEnginePool(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID, engineID string, family int, cidr string) (*PoolView, error) {
	if !actor.Has(PermNodesWrite) {
		return nil, ErrForbidden
	}
	if !nodes.ValidEngineID(engineID) {
		return nil, fmt.Errorf("%w: invalid engine ID", ipam.ErrInvalidPrefix)
	}
	prefix, err := ipam.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil {
		return nil, err
	}
	if ipam.FamilyOf(prefix) != family {
		return nil, fmt.Errorf("%w: an IPv%d prefix is required here", ipam.ErrInvalidPrefix, family)
	}
	var out *PoolView
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.nodeExists(ctx, tx, nodeID, true); err != nil {
			return err
		}
		p, changed, err := ipam.Set(ctx, tx, nodeID, engineID, prefix, actor.UserID)
		if err != nil {
			return err
		}
		if out, err = poolView(ctx, tx, p); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_ip_pool_set").Target("vpn_node", nodeID.String()).
			With("engine_id", engineID).With("family", family).With("cidr", prefix.String()))
	})
	return out, err
}

// AdminDeleteEnginePool removes one pool of a node's engine (nodes:write),
// while no live peer uses it. Removing the IPv6 pool turns IPv6 off for the
// engine; an IPv4 pool that earlier peers used cannot be removed.
func (s *Service) AdminDeleteEnginePool(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID, engineID string, family int) error {
	if !actor.Has(PermNodesWrite) {
		return ErrForbidden
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.nodeExists(ctx, tx, nodeID, true); err != nil {
			return err
		}
		p, err := ipam.Delete(ctx, tx, nodeID, engineID, family)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_ip_pool_deleted").Target("vpn_node", nodeID.String()).
			With("engine_id", engineID).With("family", family).With("cidr", p.Prefix.String()))
	})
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
