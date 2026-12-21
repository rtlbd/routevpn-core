package vpn_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// Integration tests of the service side of the fleet API (ADR-0048
// Phase 3, step 3E). They skip without ROUTEVPN_TEST_DATABASE_URL.

// TestRequestProfile: the rate limits come first (per device, then per
// account, also for made-up device IDs), a matching tag is reported as not
// modified, renewals change the tag (expires_at is part of the profile),
// and every outcome is counted.
func TestRequestProfile(t *testing.T) {
	f := newFixture(t)
	f.readyFleet("fleet-a")
	reg := prometheus.NewRegistry()
	lim := &limiting{}
	svc := vpn.NewService(f.pool, scheduler.NewSeeded(7), lim, f.usersv, vpn.DefaultClientSettings(), f.devs).
		WithFleet(vpn.FleetSettings{FleetSettings: provisioning.FleetSettings{Mode: provisioning.FleetModeAll}}, reg)
	f.prov.Fleet = provisioning.FleetSettings{Mode: provisioning.FleetModeAll}
	cust, _ := f.customer(true)
	dev := f.storedKeyDevice(cust)
	f.allocate(dev)
	count := func(outcome string) float64 { return profileRequests(t, reg, outcome) }

	p, nm, err := svc.RequestProfile(f.ctx, cust, dev, nil)
	if err != nil || nm || p.ETag == "" || len(p.AllowedIPs) != 2 || p.ExpiresAt.IsZero() {
		t.Fatalf("first: %+v %v %v", p, nm, err)
	}
	var endsAt time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT ends_at FROM subscriptions WHERE user_id = $1 AND status = 'active'`, cust.UserID).
		Scan(&endsAt); err != nil || !p.ExpiresAt.Equal(endsAt) {
		t.Fatalf("expires_at %v, ends_at %v (%v)", p.ExpiresAt, endsAt, err)
	}
	if _, nm, err := svc.RequestProfile(f.ctx, cust, dev, func(tag string) bool { return tag == p.ETag }); err != nil || !nm {
		t.Fatalf("matching tag: %v %v", nm, err)
	}
	// A renewal (the subscription ends later) changes the tag.
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days' WHERE user_id = $1 AND status = 'active'`,
		cust.UserID); err != nil {
		t.Fatal(err)
	}
	if p2, nm, err := svc.RequestProfile(f.ctx, cust, dev, func(tag string) bool { return tag == p.ETag }); err != nil || nm ||
		p2.ETag == p.ETag || !p2.ExpiresAt.After(p.ExpiresAt) {
		t.Fatalf("after renewal: %+v %v %v", p2, nm, err)
	}
	other, _ := f.customer(true)
	if _, _, err := svc.RequestProfile(f.ctx, other, dev, nil); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("another account: %v", err)
	}
	unsub, unsubDev := f.customer(false)
	if _, _, err := svc.RequestProfile(f.ctx, unsub, unsubDev, nil); !errors.Is(err, vpn.ErrProfileUnavailable) {
		t.Fatalf("no subscription: %v", err)
	}
	// The device limit: 120 an hour, three used above.
	for range 117 {
		if _, _, err := svc.RequestProfile(f.ctx, cust, dev, nil); err != nil {
			t.Fatal(err)
		}
	}
	var rl *ratelimit.ExceededError
	if _, _, err := svc.RequestProfile(f.ctx, cust, dev, nil); !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatalf("over the device limit: %v", err)
	}
	// The account ceiling (600) also bounds made-up device IDs.
	var last error
	for range 600 {
		if _, _, last = svc.RequestProfile(f.ctx, other, uuid.New(), nil); errors.As(last, &rl) {
			break
		}
	}
	if !errors.As(last, &rl) {
		t.Fatalf("no account ceiling: %v", last)
	}
	if count(vpn.ProfileOK) != 119 || count(vpn.ProfileNotModified) != 1 || count(vpn.ProfileNotFound) != 600 ||
		count(vpn.ProfileUnavailable) != 1 || count(vpn.ProfileRateLimited) != 2 || count(vpn.ProfileError) != 0 {
		t.Fatalf("outcomes: ok %v not_modified %v not_found %v unavailable %v rate_limited %v", count(vpn.ProfileOK),
			count(vpn.ProfileNotModified), count(vpn.ProfileNotFound), count(vpn.ProfileUnavailable), count(vpn.ProfileRateLimited))
	}
}

// TestProfileNeverAllocates (security review S3): the profile reads only.
// Without a fleet address, or with its address marked for reclaim, the
// device gets ErrProfileUnavailable and nothing changes; only a fleet
// connect allocates the address or ends the mark.
func TestProfileNeverAllocates(t *testing.T) {
	f := newFixture(t)
	f.readyFleet("fleet-a")
	svc := f.fleetService(provisioning.FleetModeAll)
	cust, _ := f.customer(true)
	dev := f.storedKeyDevice(cust)
	addresses := func() (live, marked int) {
		t.Helper()
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*), count(*) FILTER (WHERE reclaim_requested_at IS NOT NULL)
			FROM device_addresses WHERE device_id = $1 AND released_at IS NULL`, dev).Scan(&live, &marked); err != nil {
			t.Fatal(err)
		}
		return live, marked
	}
	for range 3 {
		if _, _, err := svc.RequestProfile(f.ctx, cust, dev, nil); !errors.Is(err, vpn.ErrProfileUnavailable) {
			t.Fatalf("without an address: %v", err)
		}
	}
	if live, _ := addresses(); live != 0 {
		t.Fatalf("the profile allocated %d addresses", live)
	}
	if _, _, err := svc.ConnectScope(f.ctx, cust, dev, "", vpn.ConnectFleet); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.RequestProfile(f.ctx, cust, dev, nil); err != nil {
		t.Fatalf("after connect: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE device_addresses SET reclaim_requested_at = now()
		WHERE device_id = $1 AND released_at IS NULL`, dev); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.RequestProfile(f.ctx, cust, dev, nil); !errors.Is(err, vpn.ErrProfileUnavailable) {
		t.Fatalf("marked for reclaim: %v", err)
	}
	if live, marked := addresses(); live != 1 || marked != 1 {
		t.Fatalf("the profile changed the mark: live %d marked %d", live, marked)
	}
	if _, _, err := svc.ConnectScope(f.ctx, cust, dev, "", vpn.ConnectFleet); err != nil {
		t.Fatal(err)
	}
	if live, marked := addresses(); live != 1 || marked != 0 {
		t.Fatalf("connect kept the mark: live %d marked %d", live, marked)
	}
	if _, _, err := svc.RequestProfile(f.ctx, cust, dev, nil); err != nil {
		t.Fatalf("after the second connect: %v", err)
	}
}

// profileRequests reads routevpn_vpn_fleet_profile_requests_total{outcome}.
func profileRequests(t *testing.T, reg *prometheus.Registry, outcome string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range families {
		if mf.GetName() != "routevpn_vpn_fleet_profile_requests_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "outcome" && l.GetValue() == outcome {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatalf("no series for outcome %q", outcome)
	return 0
}

// TestConnectScope: scope session never uses the fleet, scope fleet never
// takes the session path (ErrNoServer without a usable fleet node or for
// an account the mode excludes), and an unknown scope is refused.
func TestConnectScope(t *testing.T) {
	f := newFixture(t)
	plain := f.node("sg-1", nodeOpts{})
	fl := f.readyFleet("fleet-1")
	svc := f.fleetService(provisioning.FleetModeAll)
	cust, dev := f.customer(true)

	if _, _, err := svc.ConnectScope(f.ctx, cust, dev, "", "bogus"); !errors.Is(err, vpn.ErrInvalidScope) {
		t.Fatalf("bogus scope: %v", err)
	}
	p, created, err := svc.ConnectScope(f.ctx, cust, dev, "sg", vpn.ConnectSession)
	if err != nil || !created || p.Scope != provisioning.ScopeSession || p.NodeID != plain {
		t.Fatalf("session scope: %+v %v %v", p, created, err)
	}
	p, created, err = svc.ConnectScope(f.ctx, cust, dev, "sg", vpn.ConnectFleet)
	if err != nil || !created || p.Scope != provisioning.ScopeFleet || p.NodeID != fl {
		t.Fatalf("fleet scope: %+v %v %v", p, created, err)
	}
	// The session peer is left in place by the fleet connect.
	if live, err := provisioning.LiveSessionPeerForDevice(f.ctx, f.pool, dev, false); err != nil || live.NodeID != plain {
		t.Fatalf("session peer: %+v %v", live, err)
	}
	// No fleet node in the region: no session fallback.
	f.node("de-1", nodeOpts{region: "de", cidr: "10.67.0.0/24"})
	if _, _, err := svc.ConnectScope(f.ctx, cust, dev, "de", vpn.ConnectFleet); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("fleet scope without a fleet node: %v", err)
	}
	// Staff mode, a customer: the fleet scope is refused like a missing node.
	cust2, dev2 := f.customer(true)
	if _, _, err := f.fleetService(provisioning.FleetModeStaff).ConnectScope(f.ctx, cust2, dev2, "", vpn.ConnectFleet); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("staff mode, customer: %v", err)
	}
	if _, _, err := f.fleetService(provisioning.FleetModeOff).ConnectScope(f.ctx, cust2, dev2, "", vpn.ConnectFleet); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("mode off: %v", err)
	}
}

// TestAdminFleetViews: the node fleet state and the overview need
// nodes:read; with the mode off only nodes that hold live installations
// are reported.
func TestAdminFleetViews(t *testing.T) {
	f := newFixture(t)
	plain := f.node("sg-1", nodeOpts{})
	fl := f.readyFleet("fleet-1")
	svc := f.fleetService(provisioning.FleetModeAll)
	cust, _ := f.customer(true)
	dev := f.storedKeyDevice(cust)
	peer := f.install(fl, dev)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET last_apply_error = 'x', apply_failed_at = now() WHERE id = $1`, peer.ID); err != nil {
		t.Fatal(err)
	}
	reader := &authctx.Principal{UserID: uuid.New(), Permissions: []authctx.Permission{vpn.PermNodesRead}}
	if _, err := svc.AdminNodeFleet(f.ctx, cust, []uuid.UUID{fl}); !errors.Is(err, vpn.ErrForbidden) {
		t.Fatalf("customer: %v", err)
	}
	if _, err := svc.AdminFleet(f.ctx, cust); !errors.Is(err, vpn.ErrForbidden) {
		t.Fatalf("customer overview: %v", err)
	}
	got, err := svc.AdminNodeFleet(f.ctx, reader, []uuid.UUID{fl, plain})
	if err != nil || len(got) != 2 || !got[fl].Eligible || got[fl].Active != 1 || got[fl].Failed != 1 ||
		got[plain].Eligible || got[plain].Reason != provisioning.FleetNotEnabled {
		t.Fatalf("node fleet: %+v %v", got, err)
	}
	off := f.fleetService(provisioning.FleetModeOff)
	if got, err := off.AdminNodeFleet(f.ctx, reader, []uuid.UUID{fl, plain}); err != nil || len(got) != 1 || got[fl].Active != 1 {
		t.Fatalf("mode off: %+v %v", got, err)
	}
	o, err := svc.AdminFleet(f.ctx, reader)
	if err != nil || o.Mode != provisioning.FleetModeAll || len(o.Pools) != 1 || o.Pools[0].Family != 4 || o.Pools[0].Live != 1 ||
		o.Pools[0].Capacity != 65532 || o.EligibleNodes != 1 || o.Installations[provisioning.PeerActive] != 1 {
		t.Fatalf("overview: %+v %v", o, err)
	}
}

// TestAdminFleetSnapshot (security review B2): the overview's coverage
// counts come from the worker's vpn_fleet_health snapshot, never from a
// count on request. Before the first run, from another mode or older than
// FleetHealthStale they are unknown (nil), with the measurement time when
// there is one; with the mode off they are zero.
func TestAdminFleetSnapshot(t *testing.T) {
	f := newFixture(t)
	f.readyFleet("fleet-1")
	svc := f.fleetService(provisioning.FleetModeAll)
	reader := &authctx.Principal{UserID: uuid.New(), Permissions: []authctx.Permission{vpn.PermNodesRead}}
	overview := func(s *vpn.Service) *vpn.FleetOverview {
		t.Helper()
		o, err := s.AdminFleet(f.ctx, reader)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	if o := overview(svc); o.Missing != nil || o.CoverageGap != nil || o.CoverageMeasuredAt != nil {
		t.Fatalf("before a snapshot: %+v", o)
	}
	store := func(mode string, missing, gap int64) {
		t.Helper()
		if err := provisioning.StoreFleetHealth(f.ctx, f.pool, provisioning.FleetSettings{Mode: mode},
			provisioning.FleetHealth{Missing: missing, CoverageGap: gap}); err != nil {
			t.Fatal(err)
		}
	}
	store(provisioning.FleetModeAll, 5, 3)
	if o := overview(svc); o.Missing == nil || *o.Missing != 5 || o.CoverageGap == nil || *o.CoverageGap != 3 || o.CoverageMeasuredAt == nil {
		t.Fatalf("fresh snapshot: %+v", o)
	}
	// Measured under another mode: not this mode's coverage.
	store(provisioning.FleetModeStaff, 1, 1)
	if o := overview(svc); o.Missing != nil || o.CoverageGap != nil || o.CoverageMeasuredAt == nil {
		t.Fatalf("snapshot of another mode: %+v", o)
	}
	if o := overview(f.fleetService(provisioning.FleetModeStaff)); o.Missing == nil || *o.Missing != 1 {
		t.Fatalf("snapshot of the staff mode: %+v", o)
	}
	// Stale.
	store(provisioning.FleetModeAll, 5, 3)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_fleet_health SET measured_at = now() - make_interval(secs => $1)`,
		vpn.FleetHealthStale.Seconds()+60); err != nil {
		t.Fatal(err)
	}
	if o := overview(svc); o.Missing != nil || o.CoverageGap != nil || o.CoverageMeasuredAt == nil {
		t.Fatalf("stale snapshot: %+v", o)
	}
	if o := overview(f.fleetService(provisioning.FleetModeOff)); o.Missing == nil || *o.Missing != 0 || *o.CoverageGap != 0 {
		t.Fatalf("mode off: %+v", o)
	}
}

// TestFleetConnectAddressCap (security review S3): a fleet connect
// allocates the device's address only while the account holds fewer live
// fleet addresses than its cap (the plan's device limit unless
// VPN_FLEET_ADDRESSES_PER_USER sets one). Over it, an automatic connect
// takes the session path and a fleet-scoped one finds no server; the
// refusal is counted. A device that already holds an address keeps it.
func TestFleetConnectAddressCap(t *testing.T) {
	f := newFixture(t)
	plain := f.node("sg-1", nodeOpts{})
	f.readyFleet("fleet-1")
	f.prov.Fleet = provisioning.FleetSettings{Mode: provisioning.FleetModeAll}
	service := func(maxPerUser int, reg prometheus.Registerer) *vpn.Service {
		return vpn.NewService(f.pool, scheduler.NewSeeded(7), allow{}, f.usersv, vpn.DefaultClientSettings(), f.devs).
			WithFleet(vpn.FleetSettings{FleetSettings: provisioning.FleetSettings{Mode: provisioning.FleetModeAll},
				MaxAddressesPerUser: maxPerUser}, reg)
	}
	reg := prometheus.NewRegistry()
	svc := service(0, reg)
	cust, dev1 := f.customer(true)
	dev2 := f.device(cust)
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET device_limit = 1 WHERE user_id = $1`, cust.UserID); err != nil {
		t.Fatal(err)
	}
	if p, _, err := svc.ConnectScope(f.ctx, cust, dev1, "", vpn.ConnectFleet); err != nil || p.Scope != provisioning.ScopeFleet {
		t.Fatalf("first device: %+v %v", p, err)
	}
	if p, _, err := svc.ConnectScope(f.ctx, cust, dev2, "", vpn.ConnectAuto); err != nil || p.Scope != provisioning.ScopeSession ||
		p.NodeID != plain {
		t.Fatalf("over the plan's cap, automatic: %+v %v", p, err)
	}
	if _, _, err := svc.ConnectScope(f.ctx, cust, dev2, "", vpn.ConnectFleet); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("over the plan's cap, fleet scope: %v", err)
	}
	if _, err := ipam.DeviceFleetAddress(f.ctx, f.pool, dev2, ipam.IPv4); !errors.Is(err, ipam.ErrNoDeviceAddress) {
		t.Fatalf("an address over the cap: %v", err)
	}
	if p, _, err := svc.ConnectScope(f.ctx, cust, dev1, "", vpn.ConnectFleet); err != nil || p.Scope != provisioning.ScopeFleet {
		t.Fatalf("the holder at the cap: %+v %v", p, err)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var limited float64
	for _, mf := range families {
		if mf.GetName() == "routevpn_vpn_fleet_address_limited_total" {
			limited = mf.GetMetric()[0].GetCounter().GetValue()
		}
	}
	if limited != 2 {
		t.Fatalf("limited counted %v, want 2", limited)
	}
	// The configured cap replaces the plan's.
	if p, _, err := service(2, nil).ConnectScope(f.ctx, cust, dev2, "", vpn.ConnectFleet); err != nil || p.Scope != provisioning.ScopeFleet {
		t.Fatalf("configured cap: %+v %v", p, err)
	}
}
