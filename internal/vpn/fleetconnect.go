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

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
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
// allocated if it holds none (decisions 30 and 51: a connect is the only
// place an address is allocated; at most the account's cap,
// FleetSettings.MaxAddressesPerUser, reusing an address the account's own
// devices left in quarantine first), and the installation is made
// on one usable node chosen by rendezvous hashing of the device and node
// IDs (stable per device, spread over the nodes), then a
// vpn.fleet_reconcile_device job installs the device everywhere else. A
// device's session peer is left alone (the idle sweep removes it), so the
// switch costs no session reset on a 3x-ui node. Without a usable fleet
// node, with the fleet address pool exhausted, or with the account at its
// address cap, the connect takes the session path as before; fleet nodes are never offered to the scheduler
// (decision 39). The HTTP contract is unchanged.
//
// Auto in geo mode (SCHEDULER_AUTO_MODE=geo, decision 56): a connect
// without a region and with a known client location answers with the
// installation on the first node of scheduler.PlaceFleet's order (the
// node used last unless ADR-0040's rules move the device, else the least
// loaded node of the near band) that holds an active one, else a
// provisioning one; it creates a row only on first use. Shadow mode
// answers as before and records how geo would differ.

// FleetSettings are the vpn service's fleet settings.
type FleetSettings struct {
	provisioning.FleetSettings
	// IPv6 includes the device's IPv6 fleet address in profiles. Off until
	// the Debian 13 nodes verify the engine's IPv6 path (decision 33);
	// fleet nodes with an IPv6 subnet are not eligible meanwhile.
	IPv6 bool
	// MaxAddressesPerUser caps the live fleet addresses of one account
	// (VPN_FLEET_ADDRESSES_PER_USER); 0: the subscription's device limit.
	MaxAddressesPerUser int
}

// addressCap is the account's cap of live fleet addresses under sub.
func (f FleetSettings) addressCap(sub *subscriptions.Subscription) int {
	if f.MaxAddressesPerUser > 0 {
		return f.MaxAddressesPerUser
	}
	return sub.DeviceLimit
}

// fleetMetrics are the API's fleet metrics.
type fleetMetrics struct {
	exhausted *prometheus.CounterVec // family
	limited   prometheus.Counter
	profiles  *prometheus.CounterVec // outcome
}

func newFleetMetrics() *fleetMetrics {
	m := &fleetMetrics{exhausted: prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_address_exhausted_total",
		Help: "Fleet address allocations refused because every usable address of the family is live or in quarantine.",
	}, []string{"family"}),
		limited: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_address_limited_total",
			Help: "Fleet address allocations refused because the account holds its maximum of live fleet addresses " +
				"(VPN_FLEET_ADDRESSES_PER_USER, else the plan's device limit); the connect took the session path.",
		}),
		profiles: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "vpn", Name: "fleet_profile_requests_total",
			Help: "Network profile requests (GET /api/v1/devices/{deviceID}/network) by outcome (ok, not_modified, not_found: " +
				"no such device of the caller, unavailable: the device has no fleet profile now, including no fleet address yet, rate_limited, error).",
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
		reg.MustRegister(s.fleetM.exhausted, s.fleetM.limited, s.fleetM.profiles)
	}
	return s
}

// fleetAddress returns the device's live IPv4 fleet address, allocating
// one (or ending a pending reclaim) in tx when it holds none, within the
// account's cap under sub; it reports whether it allocated.
func (s *Service) fleetAddress(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, sub *subscriptions.Subscription,
) (*ipam.DeviceAddress, bool, error) {
	a, err := ipam.DeviceFleetAddress(ctx, tx, deviceID, ipam.IPv4)
	if err == nil && a.ReclaimRequestedAt == nil {
		return a, false, nil
	}
	if err != nil && !errors.Is(err, ipam.ErrNoDeviceAddress) {
		return nil, false, err
	}
	a, err = ipam.AllocateFleetCapped(ctx, tx, deviceID, ipam.IPv4, s.fleet.addressCap(sub))
	switch {
	case errors.Is(err, ipam.ErrFleetExhausted):
		s.fleetM.exhausted.WithLabelValues("4").Inc()
	case errors.Is(err, ipam.ErrFleetAddressLimit):
		s.fleetM.limited.Inc()
	}
	if err != nil {
		return nil, false, err
	}
	return a, true, nil
}

// connectFleet is Connect's fleet branch, in Connect's transaction (the
// account, subscription and device are locked and checked). ok is false
// when the device is to take the session path. client is the placement
// location: the request's, else the device's last known one (ADR-0049
// §7); unknown in legacy mode or with a region. A country keeps only the
// usable nodes in it, and the connect is then chosen as an Auto one. An Auto
// connect in geo mode chooses the installation by distance and load
// (scheduler.PlaceFleet, ADR-0048 decision 56); otherwise, and when
// PlaceFleet does not choose, the installation used last answers and a
// first one goes to the rendezvous node.
func (s *Service) connectFleet(ctx context.Context, tx pgx.Tx, userID, deviceID, keyID uuid.UUID, sub *subscriptions.Subscription,
	region, country string, client geo.Client,
) (peer *provisioning.Peer, created, ok bool, err error) {
	if in, err := provisioning.FleetIncludes(ctx, tx, s.fleet.FleetSettings, userID); err != nil || !in {
		return nil, false, false, err
	}
	usable, err := provisioning.FleetUsableNodes(ctx, tx, sub.Tier, sub.AllowedRegions, region)
	if err != nil {
		return nil, false, false, err
	}
	if country != "" {
		usable = slices.DeleteFunc(usable, func(n provisioning.FleetConnectNode) bool { return n.CountryCode != country })
	}
	if len(usable) == 0 {
		return nil, false, false, nil
	}
	ids := make([]uuid.UUID, len(usable))
	for i, n := range usable {
		ids[i] = n.NodeID
	}
	// An Auto connect outside legacy mode may answer with another of the
	// device's installations, so it reads the last used one without a
	// lock and locks only the row it returns (connectFleetOn): a connect
	// never holds two peer rows, whose order could deadlock with a
	// removal that locks them in ID order (decision 42).
	auto := region == "" && s.sched.Mode() != scheduler.ModeLegacy
	cur, err := provisioning.RecentFleetPeerOn(ctx, tx, deviceID, keyID, ids, !auto)
	if errors.Is(err, provisioning.ErrPeerNotFound) {
		cur = nil
	} else if err != nil {
		return nil, false, false, err
	}
	order := rendezvous(deviceID, ids)
	if auto {
		placed, err := s.placeFleet(ctx, tx, usable, order, cur, client)
		if err != nil {
			return nil, false, false, err
		}
		if placed != nil {
			return s.connectFleetOn(ctx, tx, userID, deviceID, keyID, sub, placed, cur != nil)
		}
		if cur != nil {
			// As before decision 56: the installation used last, read
			// again under its lock, which waits for and skips a row a
			// revoker (LeaveSync, Decommission) holds. No peer row is
			// held here.
			if cur, err = provisioning.RecentFleetPeerOn(ctx, tx, deviceID, keyID, ids, true); errors.Is(err, provisioning.ErrPeerNotFound) {
				cur = nil
			} else if err != nil {
				return nil, false, false, err
			}
		}
	}
	if cur != nil {
		return s.reuseFleetPeer(ctx, tx, deviceID, sub, cur)
	}
	return s.connectFleetOn(ctx, tx, userID, deviceID, keyID, sub, order, false)
}

// placeFleet asks the scheduler for the order of the usable nodes (in
// rendezvous order, the device's preference) for an Auto connect; nil:
// choose as before (legacy, shadow, unknown location, limits relaxed).
func (s *Service) placeFleet(ctx context.Context, tx pgx.Tx, usable []provisioning.FleetConnectNode, order []uuid.UUID,
	cur *provisioning.Peer, client geo.Client,
) ([]uuid.UUID, error) {
	var cands []scheduler.Candidate
	if client.Known { // without a location PlaceFleet only counts no_location
		var err error
		if cands, err = scheduler.Candidates(ctx, tx); err != nil {
			return nil, err
		}
	}
	regions := make(map[uuid.UUID]string, len(usable))
	for _, n := range usable {
		regions[n.NodeID] = n.RegionCode
	}
	nodes := make([]scheduler.FleetNode, len(order))
	for i, id := range order {
		nodes[i] = scheduler.FleetNode{NodeID: id, RegionCode: regions[id]}
	}
	current := uuid.Nil
	if cur != nil {
		current = cur.NodeID
	}
	return s.sched.PlaceFleet(cands, nodes, current, client), nil
}

// reuseFleetPeer returns the device's installation p, in use again: its
// idle clock is touched and a reclaim of its address stops.
func (s *Service) reuseFleetPeer(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, sub *subscriptions.Subscription,
	p *provisioning.Peer,
) (*provisioning.Peer, bool, bool, error) {
	if _, _, err := s.fleetAddress(ctx, tx, deviceID, sub); err != nil && !errors.Is(err, ipam.ErrFleetExhausted) &&
		!errors.Is(err, ipam.ErrFleetAddressLimit) {
		return nil, false, false, err
	}
	if err := provisioning.TouchPeer(ctx, tx, p.ID); err != nil {
		return nil, false, false, err
	}
	return p, false, true, nil
}

// connectFleetOn answers with one of the device's installations on the
// nodes of order, or a new one. When the device has installations (has),
// an active one answers, on the first node of order that holds one, else
// a provisioning one, in the same order; nothing is created then (the
// device job installs what is missing, so a connect creates a row only on
// first use, as decision 54 assumes). Without (or when every one went
// meanwhile), it creates one on the first node of order that can take it
// and queues the vpn.fleet_reconcile_device job that installs the device
// everywhere else. The installations are read without a lock, and only
// the row returned is locked and checked again: a connect never holds two
// peer rows. ok is false when nothing can answer (every node left
// revision sync meanwhile, or the device's fleet address cannot be
// allocated): the session path.
func (s *Service) connectFleetOn(ctx context.Context, tx pgx.Tx, userID, deviceID, keyID uuid.UUID,
	sub *subscriptions.Subscription, order []uuid.UUID, has bool,
) (*provisioning.Peer, bool, bool, error) {
	if has {
		live, err := provisioning.FleetPeersForDevice(ctx, tx, deviceID)
		if err != nil {
			return nil, false, false, err
		}
		byNode := make(map[uuid.UUID]*provisioning.Peer, len(live))
		for _, p := range live {
			if p.DeviceKeyID == keyID && p.EngineID == provisioning.DefaultEngineID {
				byNode[p.NodeID] = p
			}
		}
		for _, status := range []provisioning.PeerStatus{provisioning.PeerActive, provisioning.PeerProvisioning} {
			for _, nodeID := range order {
				if p := byNode[nodeID]; p == nil || p.Status != status {
					continue
				}
				p, err := provisioning.RecentFleetPeerOn(ctx, tx, deviceID, keyID, []uuid.UUID{nodeID}, true)
				if errors.Is(err, provisioning.ErrPeerNotFound) {
					continue // revoked meanwhile
				}
				if err != nil {
					return nil, false, false, err
				}
				return s.reuseFleetPeer(ctx, tx, deviceID, sub, p)
			}
		}
	}
	addr, _, err := s.fleetAddress(ctx, tx, deviceID, sub)
	if errors.Is(err, ipam.ErrFleetExhausted) || errors.Is(err, ipam.ErrFleetAddressLimit) {
		return nil, false, false, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	for _, nodeID := range order {
		peer, err := provisioning.CreateFleetPeer(ctx, tx, provisioning.NewFleetPeer{UserID: userID, DeviceID: deviceID,
			DeviceKeyID: keyID, NodeID: nodeID, PoolID: addr.PoolID, Address: addr.Address, NotAfter: sub.EndsAt})
		if errors.Is(err, provisioning.ErrPeerNotFound) {
			continue // the node left revision sync meanwhile
		}
		if err != nil {
			return nil, false, false, err
		}
		if peer.DeviceKeyID != keyID {
			// The node still holds a row of the device's previous key
			// (a key rotation's revocation job has not run yet): the
			// insert did nothing and that row must not answer.
			continue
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
