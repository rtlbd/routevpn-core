package vpn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

// Fleet installations on the client side (ADR-0048 Phase 3, step 3D).
//
// With VPN_FLEET_MODE on and the account included (all, or staff), a
// connect is answered from the fleet when a usable fleet node (enabled,
// healthy, with a first snapshot, serving the plan's tier and allowed
// regions, in the requested region if one was asked for) exists: it
// returns the device's installation there (active ones first, then the
// most recently used), touching its idle clock, or, when the device has
// none on a usable node, creates one: the device's fleet address is
// allocated if it holds none (decision 30), and the installation is made
// on one usable node chosen by rendezvous hashing of the device and node
// IDs (stable per device, spread over the nodes), then a
// vpn.fleet_reconcile_device job installs the device everywhere else. A
// device's session peer is left alone (the idle sweep removes it), so the
// switch costs no session reset on a 3x-ui node. Without a usable fleet
// node, or with the fleet address pool exhausted, the connect takes the
// session path as before; fleet nodes are never offered to the scheduler
// (decision 39). The HTTP contract is unchanged.

// FleetSettings are the vpn service's fleet settings.
type FleetSettings struct {
	provisioning.FleetSettings
	// IPv6 includes the device's IPv6 fleet address in profiles. Off until
	// the Debian 13 nodes verify the engine's IPv6 path (decision 33);
	// fleet nodes with an IPv6 subnet are not eligible meanwhile.
	IPv6 bool
}

// fleetMetrics are the API's fleet metrics.
type fleetMetrics struct {
	exhausted *prometheus.CounterVec // family
	profiles  *prometheus.CounterVec // outcome
}

func newFleetMetrics() *fleetMetrics {
	m := &fleetMetrics{exhausted: prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_address_exhausted_total",
		Help: "Fleet address allocations refused because every usable address of the family is live or in quarantine.",
	}, []string{"family"}),
		profiles: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_profile_requests_total",
			Help: "Network profile requests (GET /api/v1/devices/{deviceID}/network) by outcome (ok, not_modified, not_found: " +
				"no such device of the caller, unavailable: the device has no fleet profile now, rate_limited, fleet_full, error).",
		}, []string{"outcome"})}
	m.exhausted.WithLabelValues("4")
	m.exhausted.WithLabelValues("6")
	for _, o := range profileOutcomes {
		m.profiles.WithLabelValues(o)
	}
	return m
}

// WithFleet sets the fleet settings (VPN_FLEET_MODE; off unless called)
// and registers the fleet metrics with reg (nil: not registered), and
// returns s. Call it before s is used.
func (s *Service) WithFleet(f FleetSettings, reg prometheus.Registerer) *Service {
	s.fleet = f
	if reg != nil {
		reg.MustRegister(s.fleetM.exhausted, s.fleetM.profiles)
	}
	return s
}

// fleetAddress returns the device's live IPv4 fleet address, allocating
// one (or ending a pending reclaim) in tx when it holds none; it reports
// whether it allocated.
func (s *Service) fleetAddress(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID) (*ipam.DeviceAddress, bool, error) {
	a, err := ipam.DeviceFleetAddress(ctx, tx, deviceID, ipam.IPv4)
	if err == nil && a.ReclaimRequestedAt == nil {
		return a, false, nil
	}
	if err != nil && !errors.Is(err, ipam.ErrNoDeviceAddress) {
		return nil, false, err
	}
	a, err = ipam.AllocateFleet(ctx, tx, deviceID, ipam.IPv4)
	if errors.Is(err, ipam.ErrFleetExhausted) {
		s.fleetM.exhausted.WithLabelValues("4").Inc()
	}
	if err != nil {
		return nil, false, err
	}
	return a, true, nil
}

// connectFleet is Connect's fleet branch, in Connect's transaction (the
// account, subscription and device are locked and checked). ok is false
// when the device is to take the session path.
func (s *Service) connectFleet(ctx context.Context, tx pgx.Tx, userID, deviceID, keyID uuid.UUID, sub *subscriptions.Subscription,
	region string,
) (peer *provisioning.Peer, created, ok bool, err error) {
	if in, err := provisioning.FleetIncludes(ctx, tx, s.fleet.FleetSettings, userID); err != nil || !in {
		return nil, false, false, err
	}
	usable, err := provisioning.FleetUsableNodes(ctx, tx, sub.Tier, sub.AllowedRegions, region)
	if err != nil || len(usable) == 0 {
		return nil, false, false, err
	}
	ids := make([]uuid.UUID, len(usable))
	for i, n := range usable {
		ids[i] = n.NodeID
	}
	cur, err := provisioning.RecentFleetPeerOn(ctx, tx, deviceID, keyID, ids, true)
	switch {
	case err == nil:
		// In use again: the reclaim of its address stops too.
		if _, _, err := s.fleetAddress(ctx, tx, deviceID); err != nil && !errors.Is(err, ipam.ErrFleetExhausted) {
			return nil, false, false, err
		}
		if err := provisioning.TouchPeer(ctx, tx, cur.ID); err != nil {
			return nil, false, false, err
		}
		return cur, false, true, nil
	case !errors.Is(err, provisioning.ErrPeerNotFound):
		return nil, false, false, err
	}
	addr, _, err := s.fleetAddress(ctx, tx, deviceID)
	if errors.Is(err, ipam.ErrFleetExhausted) {
		return nil, false, false, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	for _, nodeID := range rendezvous(deviceID, ids) {
		peer, err := provisioning.CreateFleetPeer(ctx, tx, provisioning.NewFleetPeer{UserID: userID, DeviceID: deviceID,
			DeviceKeyID: keyID, NodeID: nodeID, PoolID: addr.PoolID, Address: addr.Address, NotAfter: sub.EndsAt})
		if errors.Is(err, provisioning.ErrPeerNotFound) {
			continue // the node left revision sync meanwhile
		}
		if err != nil {
			return nil, false, false, err
		}
		if err := provisioning.EnqueueFleetReconcile(ctx, tx, provisioning.FleetReconcile{DeviceID: &deviceID,
			Reason: provisioning.FleetJobConnect}); err != nil {
			return nil, false, false, err
		}
		return peer, true, true, nil
	}
	return nil, false, false, nil
}

// rendezvous orders the nodes by highest random weight for the device
// (SHA-256 of device and node ID): stable per device, spread over nodes.
func rendezvous(deviceID uuid.UUID, nodes []uuid.UUID) []uuid.UUID {
	type scored struct {
		id    uuid.UUID
		score [32]byte
	}
	list := make([]scored, len(nodes))
	for i, n := range nodes {
		list[i] = scored{n, sha256.Sum256(append(deviceID[:], n[:]...))}
	}
	slices.SortFunc(list, func(a, b scored) int { return -bytes.Compare(a.score[:], b.score[:]) })
	out := make([]uuid.UUID, len(list))
	for i, s := range list {
		out[i] = s.id
	}
	return out
}
