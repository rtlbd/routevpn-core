package vpn_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// Integration tests of the fleet placement on Auto (ADR-0048 decision 56).
// They skip without ROUTEVPN_TEST_DATABASE_URL.

// fleetGeo is a fleet node in region at the given position.
func (f *fixture) fleetGeo(name, region, country string, lat, lon float64) uuid.UUID {
	f.t.Helper()
	id := f.readyFleet(name)
	f.place(id, country, lat, lon)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET region_code = $2 WHERE id = $1`, id, region); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// fleetGeoService is a vpn service in fleet mode all with its scheduler in
// mode.
func (f *fixture) fleetGeoService(mode scheduler.Mode, reg prometheus.Registerer) *vpn.Service {
	f.t.Helper()
	f.prov.Fleet = provisioning.FleetSettings{Mode: provisioning.FleetModeAll}
	return f.geoService(mode, reg).WithFleet(vpn.FleetSettings{FleetSettings: f.prov.Fleet}, nil)
}

// TestConnectFleetAutoGeo: in geo mode an Auto connect from Dhaka answers
// from the Mumbai fleet node, whichever node rendezvous prefers; a device
// that used Frankfurt last moves back (existing installation, or a new one
// when the reconciler has not made it yet); an explicit region, an unknown
// location, a request through a node's own address, legacy and shadow
// mode answer as before.
func TestConnectFleetAutoGeo(t *testing.T) {
	f := newFixture(t)
	mumbai := f.fleetGeo("fleet-in", "in", "IN", 19.08, 72.88)
	frankfurt := f.fleetGeo("fleet-de", "de", "DE", 50.11, 8.68)
	reg := prometheus.NewRegistry()
	svc := f.fleetGeoService(scheduler.ModeGeo, reg)
	near := origin.With(f.ctx, dhaka)

	// First connects: always Mumbai, created there.
	for range 6 {
		cust, dev := f.customer(true)
		peer, created, err := svc.Connect(near, cust, dev, "")
		if err != nil || !created || peer.Scope != provisioning.ScopeFleet || peer.NodeID != mumbai {
			t.Fatalf("first connect: %+v %v %v; want a new installation on Mumbai", peer, created, err)
		}
	}
	if n := counterValue(t, reg, "routevpn_scheduler_fleet_placements_total", "outcome", scheduler.FleetNearest); n != 6 {
		t.Fatalf("nearest = %v, want 6", n)
	}

	// A device whose only installation is in Frankfurt (asked for by
	// region; the reconciler has not run): Auto would move it, but a
	// connect creates a row only on first use, so Frankfurt answers and
	// the device job installs Mumbai.
	cust, dev := f.customer(true)
	de, created, err := svc.Connect(near, cust, dev, "de")
	if err != nil || !created || de.NodeID != frankfurt {
		t.Fatalf("explicit region: %+v %v %v", de, created, err)
	}
	if p, created, err := svc.Connect(near, cust, dev, ""); err != nil || created || p.ID != de.ID {
		t.Fatalf("auto, Frankfurt only: %+v %v %v; want the Frankfurt row", p, created, err)
	}
	if n := counterValue(t, reg, "routevpn_scheduler_fleet_placements_total", "outcome", scheduler.FleetMovedDistance); n != 1 {
		t.Fatalf("moved_distance = %v, want 1", n)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	live := f.liveFleet(dev)
	if len(live) != 2 || live[mumbai] == nil || live[frankfurt] == nil {
		t.Fatalf("installations: %v", live)
	}
	// Frankfurt active, Mumbai still provisioning: the active one answers.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET status = 'active', applied_generation = generation, activated_at = now()
		WHERE id = $1`, live[frankfurt].ID); err != nil {
		t.Fatal(err)
	}
	if p, created, err := svc.Connect(near, cust, dev, ""); err != nil || created || p.ID != live[frankfurt].ID {
		t.Fatalf("auto, Mumbai provisioning: %+v %v %v; want the active Frankfurt row", p, created, err)
	}
	f.activateFleet()

	// Frankfurt again by region, then Auto: the existing Mumbai row.
	if p, _, err := svc.Connect(near, cust, dev, "de"); err != nil || p.ID != live[frankfurt].ID {
		t.Fatalf("explicit region: %+v %v", p, err)
	}
	if p, created, err := svc.Connect(near, cust, dev, ""); err != nil || created || p.ID != live[mumbai].ID {
		t.Fatalf("auto, existing installations: %+v %v %v", p, created, err)
	}
	// Kept while it stays the right choice.
	if p, created, err := svc.Connect(near, cust, dev, ""); err != nil || created || p.ID != live[mumbai].ID {
		t.Fatalf("auto again: %+v %v %v", p, created, err)
	}
	if n := counterValue(t, reg, "routevpn_scheduler_fleet_placements_total", "outcome", scheduler.FleetKept); n != 1 {
		t.Fatalf("kept = %v, want 1", n)
	}

	// Back on Frankfurt by region. Through Frankfurt's own address (the
	// tunnel is up) the request has no location, so Auto uses the
	// device's last known one, Dhaka, recorded by the explicit connect
	// (ADR-0049 §7): Mumbai.
	useFrankfurt := func() {
		t.Helper()
		if p, _, err := svc.Connect(near, cust, dev, "de"); err != nil || p.ID != live[frankfurt].ID {
			t.Fatalf("explicit region: %+v %v", p, err)
		}
	}
	useFrankfurt()
	tunnel := throughNode(f.ctx, "198.51.100.20")
	if p, _, err := svc.Connect(tunnel, cust, dev, ""); err != nil || p.ID != live[mumbai].ID {
		t.Fatalf("through the node, recent location: %+v %v; want Mumbai", p, err)
	}
	// With the last location over 7 days old, without a location and
	// through the node Auto keeps the installation used last.
	useFrankfurt()
	f.ageLocation(dev)
	if p, _, err := svc.Connect(f.ctx, cust, dev, ""); err != nil || p.ID != live[frankfurt].ID {
		t.Fatalf("no location: %+v %v; want Frankfurt", p, err)
	}
	if p, _, err := svc.Connect(tunnel, cust, dev, ""); err != nil || p.ID != live[frankfurt].ID {
		t.Fatalf("through the node: %+v %v; want Frankfurt", p, err)
	}

	// Legacy mode: the installation used last, location or not.
	legacy := f.fleetGeoService(scheduler.ModeLegacy, nil)
	if p, _, err := legacy.Connect(near, cust, dev, ""); err != nil || p.ID != live[frankfurt].ID {
		t.Fatalf("legacy: %+v %v; want Frankfurt", p, err)
	}
	// Shadow mode: the same answer, and the disagreement counted.
	sreg := prometheus.NewRegistry()
	shadow := f.fleetGeoService(scheduler.ModeShadow, sreg)
	if p, _, err := shadow.Connect(near, cust, dev, ""); err != nil || p.ID != live[frankfurt].ID {
		t.Fatalf("shadow: %+v %v; want Frankfurt", p, err)
	}
	if n := counterValue(t, sreg, "routevpn_scheduler_fleet_shadow_total", "agree", "false"); n != 1 {
		t.Fatalf("shadow disagreements = %v, want 1", n)
	}
	// scope=fleet takes the same placement.
	if p, _, err := svc.ConnectScope(near, cust, dev, "", vpn.ConnectFleet); err != nil || p.ID != live[mumbai].ID {
		t.Fatalf("scope fleet: %+v %v; want Mumbai", p, err)
	}

	// A node over a hard limit: Auto moves to the other one even though
	// it is farther (the move needs another node to take the device).
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET cpu_ewma = 99, memory_ratio = 0.1, uplink_ratio_ewma = 0.1,
		load_updated_at = now() WHERE node_id = $1`, mumbai); err != nil {
		t.Fatal(err)
	}
	if p, _, err := svc.Connect(near, cust, dev, ""); err != nil || p.ID != live[frankfurt].ID {
		t.Fatalf("Mumbai over its CPU limit: %+v %v; want Frankfurt", p, err)
	}
}

// waitForLockWait waits until a session of the test database waits for a
// lock.
func (f *fixture) waitForLockWait() {
	f.t.Helper()
	for range 200 {
		var n int
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			f.t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatal("no connect waited for the peer row")
}

// TestConnectFleetAutoRevokedMeanwhile (security review M1): when the geo
// rules do not choose (no location; shadow mode), Auto answers with the
// installation used last read again under its lock, so a row a revoker
// (LeaveSync, Decommission) holds is waited for and skipped.
func TestConnectFleetAutoRevokedMeanwhile(t *testing.T) {
	for _, mode := range []scheduler.Mode{scheduler.ModeGeo, scheduler.ModeShadow} {
		t.Run(string(mode), func(t *testing.T) {
			f := newFixture(t)
			mumbai := f.fleetGeo("fleet-in", "in", "IN", 19.08, 72.88)
			frankfurt := f.fleetGeo("fleet-de", "de", "DE", 50.11, 8.68)
			svc := f.fleetGeoService(mode, prometheus.NewRegistry())
			cust, dev := f.customer(true)
			if _, _, err := svc.Connect(f.ctx, cust, dev, "de"); err != nil {
				t.Fatal(err)
			}
			if errs := f.run(); len(errs) != 0 {
				t.Fatalf("jobs: %v", errs)
			}
			f.activateFleet()
			live := f.liveFleet(dev)
			if p, _, err := svc.Connect(f.ctx, cust, dev, "de"); err != nil || p.ID != live[frankfurt].ID {
				t.Fatalf("explicit region: %+v %v", p, err)
			}

			tx, err := f.pool.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(f.ctx) }()
			if _, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_peers WHERE id = $1 FOR UPDATE`, live[frankfurt].ID); err != nil {
				t.Fatal(err)
			}
			type result struct {
				p   *provisioning.Peer
				err error
			}
			done := make(chan result, 1)
			go func() {
				p, _, err := svc.Connect(f.ctx, cust, dev, "") // no location
				done <- result{p, err}
			}()
			f.waitForLockWait()
			if _, err := tx.Exec(f.ctx, `UPDATE vpn_peers SET status = 'revoking', revoke_requested_at = now(),
				revoke_reason = 'node_drained' WHERE id = $1`, live[frankfurt].ID); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(f.ctx); err != nil {
				t.Fatal(err)
			}
			res := <-done
			if res.err != nil || res.p.ID != live[mumbai].ID {
				t.Fatalf("connect: %+v %v; want the live Mumbai row, never the revoking one", res.p, res.err)
			}
		})
	}
}

// TestConnectFleetAutoKeyRotation (security review L2): after a key
// rotation whose revocation job has not run, Auto never answers with a row
// of the previous key, even where the insert for the new key conflicts
// with it.
func TestConnectFleetAutoKeyRotation(t *testing.T) {
	f := newFixture(t)
	mumbai := f.fleetGeo("fleet-in", "in", "IN", 19.08, 72.88)
	frankfurt := f.fleetGeo("fleet-de", "de", "DE", 50.11, 8.68)
	svc := f.fleetGeoService(scheduler.ModeGeo, prometheus.NewRegistry())
	berlin := origin.With(f.ctx, origin.Origin{IP: netip.MustParseAddr("192.0.2.44"), Country: "DE", City: "Berlin",
		Point: geo.Point{Lat: 52.52, Lon: 13.40}, Known: true, Precise: true})
	cust, dev := f.customer(true)

	// The previous key's row on Frankfurt only (no job run).
	old, _, err := svc.Connect(f.ctx, cust, dev, "de")
	if err != nil || old.NodeID != frankfurt {
		t.Fatalf("old key: %+v %v", old, err)
	}
	if _, err := f.devs.RotateKey(f.ctx, cust, dev, wgKey(t)); err != nil {
		t.Fatal(err)
	}
	// The new key's row on Mumbai.
	fresh, created, err := svc.Connect(f.ctx, cust, dev, "in")
	if err != nil || !created || fresh.NodeID != mumbai || fresh.DeviceKeyID == old.DeviceKeyID {
		t.Fatalf("new key: %+v %v %v", fresh, created, err)
	}
	// Auto from Berlin prefers Frankfurt, where only the old key's row is.
	p, _, err := svc.Connect(berlin, cust, dev, "")
	if err != nil || p.DeviceKeyID != fresh.DeviceKeyID || p.ID != fresh.ID {
		t.Fatalf("auto after rotation: %+v %v; want the new key's Mumbai row", p, err)
	}
}
