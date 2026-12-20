package vpn

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Fleet profile errors.
var (
	// ErrProfileUnavailable: the device has no fleet profile now (the mode
	// is off or excludes the account, the account, subscription or device
	// is not active, the data limit is reached, or the device has no key).
	// The HTTP layer (step 3E) answers 404, so nothing about the fleet
	// leaks to an account it excludes.
	ErrProfileUnavailable = errors.New("vpn: the device has no fleet profile")
	// ErrFleetFull: no fleet address is free (every usable address is
	// live or in quarantine).
	ErrFleetFull = errors.New("vpn: no fleet address is available")
)

// Profile is a device's fleet profile: everything a client needs, except
// its private key, to reach any fleet node it is installed on with one
// interface address (ADR-0048 Phase 3). It never holds a private key or a
// node ID.
type Profile struct {
	// Address is the device's IPv4 fleet address ("10.200.0.2/32").
	Address string `json:"address"`
	// AddressV6 is its IPv6 fleet address; empty until IPv6 fleet
	// installations are enabled (decision 33).
	AddressV6           string   `json:"address_v6,omitempty"`
	DNS                 []string `json:"dns"`
	MTU                 int      `json:"mtu"`
	PersistentKeepalive int      `json:"persistent_keepalive"`
	// Nodes are the usable fleet nodes the device is installed on now,
	// sorted by region, country, city and endpoint. Empty right after the
	// first request: the installations follow within seconds.
	Nodes []ProfileNode `json:"nodes"`
	// ETag is a strong entity tag of the content above (quoted hex):
	// equal profiles have equal tags.
	ETag string `json:"-"`
}

// ProfileNode is one fleet node of a profile.
type ProfileNode struct {
	RegionCode      string              `json:"region_code"`
	CountryCode     string              `json:"country_code"`
	City            string              `json:"city"`
	Endpoint        string              `json:"endpoint"`
	ServerPublicKey string              `json:"server_public_key"`
	Obfuscation     []nodes.EngineParam `json:"obfuscation"`
}

// fleetUser is what the profile needs of the caller's account.
type fleetUser struct {
	keyID  uuid.UUID
	tier   string
	region []string
}

// Profile returns the fleet profile of one of the caller's devices
// (ErrDeviceNotFound for another user's device, ErrProfileUnavailable when
// the device may not use the fleet now). A device without a fleet address
// gets one (decision 30: addresses are allocated lazily, on the first
// profile request or connect) and a vpn.fleet_reconcile_device job installs
// it on the fleet nodes; a device whose address the reclaim sweep marked
// keeps it and is installed again. Requests that change nothing take no
// lock and write nothing.
func (s *Service) Profile(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID) (*Profile, error) {
	u, err := s.fleetEligible(ctx, s.pool, p.UserID, deviceID)
	if err != nil {
		return nil, err
	}
	addr, err := ipam.DeviceFleetAddress(ctx, s.pool, deviceID, ipam.IPv4)
	switch {
	case err == nil && addr.ReclaimRequestedAt == nil:
	case err == nil, errors.Is(err, ipam.ErrNoDeviceAddress):
		if u, addr, err = s.allocateForProfile(ctx, p.UserID, deviceID); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	return s.buildProfile(ctx, s.pool, deviceID, u, addr)
}

// allocateForProfile allocates (or keeps) the device's fleet address and
// queues the device's installation, in Connect's lock order: user, then
// subscription, then device, then the fleet pool and address rows. It
// checks the eligibility again under those locks.
func (s *Service) allocateForProfile(ctx context.Context, userID, deviceID uuid.UUID) (fleetUser, *ipam.DeviceAddress, error) {
	var u fleetUser
	var addr *ipam.DeviceAddress
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM users WHERE id = $1 FOR SHARE`, userID).Scan(&status); err != nil {
			return err
		}
		if status != string(users.StatusActive) {
			return ErrProfileUnavailable
		}
		if _, err := subscriptions.ActiveForUpdate(ctx, tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM devices WHERE id = $1 AND user_id = $2 FOR UPDATE`, deviceID, userID); err != nil {
			return err
		}
		var err error
		if u, err = s.fleetEligible(ctx, tx, userID, deviceID); err != nil {
			return err
		}
		allocated := false
		if addr, allocated, err = s.fleetAddress(ctx, tx, deviceID); err != nil {
			if errors.Is(err, ipam.ErrFleetExhausted) {
				return ErrFleetFull
			}
			return err
		}
		if !allocated {
			return nil
		}
		return provisioning.EnqueueFleetReconcile(ctx, tx, provisioning.FleetReconcile{DeviceID: &deviceID,
			Reason: provisioning.FleetJobAddress})
	})
	return u, addr, err
}

// fleetEligible checks, with plain reads, that the caller's device may use
// the fleet now: the account is active and included by the mode, its
// subscription is active with data left, and the device is active with a
// key.
func (s *Service) fleetEligible(ctx context.Context, db database.DBTX, userID, deviceID uuid.UUID) (fleetUser, error) {
	var u fleetUser
	var userActive, devActive bool
	var keyID *uuid.UUID
	err := db.QueryRow(ctx, `SELECT u.status = 'active', d.status = 'active',
			(SELECT k.id FROM device_keys k WHERE k.device_id = d.id AND k.revoked_at IS NULL)
		FROM devices d JOIN users u ON u.id = d.user_id WHERE d.id = $1 AND d.user_id = $2`, deviceID, userID).
		Scan(&userActive, &devActive, &keyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrDeviceNotFound
	}
	if err != nil {
		return u, err
	}
	if !userActive || !devActive || keyID == nil {
		return u, ErrProfileUnavailable
	}
	if !s.fleet.On() {
		return u, ErrProfileUnavailable
	}
	in, err := provisioning.FleetIncludes(ctx, db, s.fleet.FleetSettings, userID)
	if err != nil {
		return u, err
	}
	if !in {
		return u, ErrProfileUnavailable
	}
	var subID uuid.UUID
	err = db.QueryRow(ctx, `SELECT s.id, s.tier, s.allowed_regions FROM subscriptions s
		WHERE s.user_id = $1 AND s.status = 'active' AND s.ends_at > now()`, userID).Scan(&subID, &u.tier, &u.region)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrProfileUnavailable
	}
	if err != nil {
		return u, err
	}
	if reached, err := usage.LimitReached(ctx, db, subID); err != nil {
		return u, err
	} else if reached {
		return u, ErrProfileUnavailable
	}
	u.keyID = *keyID
	return u, nil
}

// buildProfile renders the profile: the usable fleet nodes (enabled,
// healthy, with a first snapshot, serving the plan's tier and regions) on
// which the device's current key has an active installation.
func (s *Service) buildProfile(ctx context.Context, db database.DBTX, deviceID uuid.UUID, u fleetUser, addr *ipam.DeviceAddress) (*Profile, error) {
	out := &Profile{Address: addr.Address.String(), MTU: s.client.MTU, PersistentKeepalive: s.client.PersistentKeepalive,
		DNS: []string{}, Nodes: []ProfileNode{}}
	for _, d := range s.client.DNS {
		out.DNS = append(out.DNS, d.String())
	}
	usable, err := provisioning.FleetUsableNodes(ctx, db, u.tier, u.region, "")
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(usable))
	for i, n := range usable {
		ids[i] = n.NodeID
	}
	rows, err := db.Query(ctx, `SELECT n.id, n.region_code, n.country_code, n.city, n.public_host, n.vpn_port
		FROM vpn_peers p JOIN vpn_nodes n ON n.id = p.node_id
		WHERE p.device_id = $1 AND p.device_key_id = $2 AND p.scope = 'fleet' AND p.status = 'active'
		  AND p.engine_id = $3 AND p.node_id = ANY($4)`, deviceID, u.keyID, nodes.DefaultEngineID, ids)
	if err != nil {
		return nil, fmt.Errorf("vpn: read fleet installations: %w", err)
	}
	type nodeRow struct {
		id                  uuid.UUID
		region, country, cy string
		host                string
		port                int
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (nodeRow, error) {
		var n nodeRow
		err := r.Scan(&n.id, &n.region, &n.country, &n.cy, &n.host, &n.port)
		return n, err
	})
	if err != nil {
		return nil, fmt.Errorf("vpn: read fleet installations: %w", err)
	}
	for _, n := range list {
		eng, err := nodes.GetEngine(ctx, db, n.id, nodes.DefaultEngineID)
		if err != nil {
			return nil, err
		}
		if eng == nil || len(eng.ServerPublicKey) != 32 {
			continue // not reported yet
		}
		params := slices.Clone(eng.Params)
		if params == nil {
			params = []nodes.EngineParam{}
		}
		// The default engine keeps the node's configured public port
		// (which may be NAT-mapped), as in a session configuration.
		out.Nodes = append(out.Nodes, ProfileNode{RegionCode: n.region, CountryCode: n.country, City: n.cy,
			Endpoint:        net.JoinHostPort(n.host, strconv.Itoa(n.port)),
			ServerPublicKey: base64.StdEncoding.EncodeToString(eng.ServerPublicKey), Obfuscation: params})
	}
	slices.SortFunc(out.Nodes, func(a, b ProfileNode) int {
		return cmp.Or(cmp.Compare(a.RegionCode, b.RegionCode), cmp.Compare(a.CountryCode, b.CountryCode),
			cmp.Compare(a.City, b.City), cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.ServerPublicKey, b.ServerPublicKey))
	})
	tag, err := profileETag(out)
	if err != nil {
		return nil, err
	}
	out.ETag = tag
	return out, nil
}

// profileETag is the strong entity tag of a profile: the quoted hex
// SHA-256 of its canonical JSON (fixed field order, sorted nodes).
func profileETag(p *Profile) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("vpn: encode profile: %w", err)
	}
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:]) + `"`, nil
}
