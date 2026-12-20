package vpn_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// Integration tests of the Connect fleet branch and the fleet profile
// (ADR-0048 Phase 3, step 3D). They skip without
// ROUTEVPN_TEST_DATABASE_URL.

// readyFleet is a fleet node that syncs by revision and whose Agent has
// stored a first snapshot.
func (f *fixture) readyFleet(name string) uuid.UUID {
	f.t.Helper()
	id := f.fleetNode(name)
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision, snapshot_revision, created_at) VALUES ($1, 1, 1, now() - interval '1 hour')`, id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// fleetService is a vpn service with the given fleet mode; the fixture's
// provisioner runs its jobs in the same mode.
func (f *fixture) fleetService(mode string) *vpn.Service {
	f.prov.Fleet = provisioning.FleetSettings{Mode: mode}
	return vpn.NewService(f.pool, scheduler.NewSeeded(7), allow{}, f.usersv, vpn.DefaultClientSettings(), f.devs).
		WithFleet(vpn.FleetSettings{FleetSettings: provisioning.FleetSettings{Mode: mode}}, nil)
}

func (f *fixture) liveFleet(dev uuid.UUID) map[uuid.UUID]*provisioning.Peer {
	f.t.Helper()
	list, err := provisioning.FleetPeersForDevice(f.ctx, f.pool, dev)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[uuid.UUID]*provisioning.Peer{}
	for _, p := range list {
		out[p.NodeID] = p
	}
	return out
}

func (f *fixture) fleetJobs(reason string) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'reason' = $2`,
		provisioning.KindFleetReconcileDevice, reason).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) activateFleet() {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET status = 'active', applied_generation = generation, activated_at = now()
		WHERE scope = 'fleet' AND status = 'provisioning'`); err != nil {
		f.t.Fatal(err)
	}
}

// TestConnectFleetBranch: with the mode including the account and a usable
// fleet node, Connect answers with a fleet installation (allocating the
// address, creating one installation and queueing the device job that
// installs the rest) and leaves session nodes alone; a second connect
// returns the existing installation; another region without a fleet node
// takes the session path; staff mode sends customers down the session
// path; off is the old behaviour.
func TestConnectFleetBranch(t *testing.T) {
	f := newFixture(t)
	plain := f.node("sg-1", nodeOpts{})
	fl1, fl2 := f.readyFleet("fleet-1"), f.readyFleet("fleet-2")
	waiting := f.fleetNode("fleet-3") // no sync row: never used
	svc := f.fleetService(provisioning.FleetModeAll)
	cust, dev := f.customer(true)

	peer, created, err := svc.Connect(f.ctx, cust, dev, "")
	if err != nil || !created || peer.Scope != provisioning.ScopeFleet || (peer.NodeID != fl1 && peer.NodeID != fl2) ||
		peer.Status != provisioning.PeerProvisioning || !ipam.FleetIPv4.Contains(peer.Address.Addr()) || peer.NotAfter == nil {
		t.Fatalf("fleet connect: %+v %v %v", peer, created, err)
	}
	if addr, err := ipam.DeviceFleetAddress(f.ctx, f.pool, dev, ipam.IPv4); err != nil || addr.Address != peer.Address {
		t.Fatalf("address: %+v %v", addr, err)
	}
	if f.fleetJobs(provisioning.FleetJobConnect) != 1 {
		t.Fatal("no device job queued")
	}
	var sessionRows int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM vpn_peers WHERE device_id = $1 AND scope = 'session'`, dev).Scan(&sessionRows); err != nil ||
		sessionRows != 0 {
		t.Fatalf("session rows: %d %v", sessionRows, err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	live := f.liveFleet(dev)
	if len(live) != 2 || live[fl1] == nil || live[fl2] == nil || live[waiting] != nil || live[plain] != nil {
		t.Fatalf("installations after the job: %v", live)
	}
	// Again: the existing installation, active first.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET status = 'active', applied_generation = 1, activated_at = now() WHERE id = $1`,
		live[fl2].ID); err != nil {
		t.Fatal(err)
	}
	again, created, err := svc.Connect(f.ctx, cust, dev, "sg")
	if err != nil || created || again.ID != live[fl2].ID {
		t.Fatalf("second connect: %+v %v %v", again, created, err)
	}
	// The same device always picks the same node first.
	cust2, dev2 := f.customer(true)
	first, _, err := svc.Connect(f.ctx, cust2, dev2, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET status = 'revoked', revoke_reason = 'admin', revoke_requested_at = now(),
		revoked_at = now(), generation = 2, applied_generation = 2 WHERE id = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	if second, created, err := svc.Connect(f.ctx, cust2, dev2, ""); err != nil || !created || second.NodeID != first.NodeID ||
		second.Address != first.Address {
		t.Fatalf("rendezvous: %v then %+v %v %v", first.NodeID, second, created, err)
	}
	// Another region without a fleet node: the session path.
	de := f.node("de-1", nodeOpts{region: "de", cidr: "10.67.0.0/24"})
	if p, created, err := svc.Connect(f.ctx, cust, dev, "de"); err != nil || !created || p.Scope != provisioning.ScopeSession || p.NodeID != de {
		t.Fatalf("de connect: %+v %v %v", p, created, err)
	}
	// The fleet installations are untouched by that.
	if got := f.liveFleet(dev); len(got) != 2 {
		t.Fatalf("installations after a session connect: %v", got)
	}

	// Staff mode: a customer takes the session path, staff the fleet.
	staffSvc := f.fleetService(provisioning.FleetModeStaff)
	cust3, dev3 := f.customer(true)
	if p, _, err := staffSvc.Connect(f.ctx, cust3, dev3, "sg"); err != nil || p.Scope != provisioning.ScopeSession || p.NodeID != plain {
		t.Fatalf("staff mode, customer: %+v %v", p, err)
	}
	boss := f.staff("support")
	if _, err := f.subs.Grant(f.ctx, f.boss, boss.UserID, f.planID, ""); err != nil {
		t.Fatal(err)
	}
	bossDev := f.device(boss)
	if p, _, err := staffSvc.Connect(f.ctx, boss, bossDev, ""); err != nil || p.Scope != provisioning.ScopeFleet {
		t.Fatalf("staff mode, staff: %+v %v", p, err)
	}
	// Off: the old behaviour.
	offSvc := f.fleetService(provisioning.FleetModeOff)
	cust4, dev4 := f.customer(true)
	if p, _, err := offSvc.Connect(f.ctx, cust4, dev4, "sg"); err != nil || p.Scope != provisioning.ScopeSession {
		t.Fatalf("off: %+v %v", p, err)
	}
	if _, err := ipam.DeviceFleetAddress(f.ctx, f.pool, dev4, ipam.IPv4); !errors.Is(err, ipam.ErrNoDeviceAddress) {
		t.Fatalf("off allocated an address: %v", err)
	}
}

// TestFleetProfile: the profile never allocates (security review S3): a
// device without a fleet address gets ErrProfileUnavailable until a fleet
// connect allocated one. It lists only usable nodes with an active
// installation (sorted, no node IDs, no private keys), and its ETag is
// stable while nothing changes and changes with the content; other users,
// excluded accounts and inactive devices get nothing.
func TestFleetProfile(t *testing.T) {
	f := newFixture(t)
	fl1, fl2 := f.readyFleet("fleet-b"), f.readyFleet("fleet-a")
	svc := f.fleetService(provisioning.FleetModeAll)
	cust, _ := f.customer(true)
	dev := f.storedKeyDevice(cust)

	if _, err := svc.Profile(f.ctx, cust, dev); !errors.Is(err, vpn.ErrProfileUnavailable) {
		t.Fatalf("before connect: %v", err)
	}
	if _, err := ipam.DeviceFleetAddress(f.ctx, f.pool, dev, ipam.IPv4); !errors.Is(err, ipam.ErrNoDeviceAddress) {
		t.Fatalf("the profile allocated an address: %v", err)
	}
	if f.fleetJobs(provisioning.FleetJobAddress) != 0 {
		t.Fatal("the profile queued a device job")
	}
	if p, created, err := svc.ConnectScope(f.ctx, cust, dev, "", vpn.ConnectFleet); err != nil || !created || p.Scope != provisioning.ScopeFleet {
		t.Fatalf("fleet connect: %+v %v %v", p, created, err)
	}
	p1, err := svc.Profile(f.ctx, cust, dev)
	if err != nil || len(p1.Nodes) != 0 || !strings.HasPrefix(p1.Address, "10.200.") || !strings.HasSuffix(p1.Address, "/32") ||
		p1.AddressV6 != "" || p1.MTU != 1280 || p1.PersistentKeepalive != 25 || len(p1.DNS) != 2 || len(p1.ETag) != 66 {
		t.Fatalf("first profile: %+v %v", p1, err)
	}
	if f.fleetJobs(provisioning.FleetJobConnect) != 1 {
		t.Fatal("no device job queued")
	}
	p2, err := svc.Profile(f.ctx, cust, dev)
	if err != nil || p2.ETag != p1.ETag || f.fleetJobs(provisioning.FleetJobConnect) != 1 {
		t.Fatalf("second profile: %+v %v", p2, err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if got := f.liveFleet(dev); len(got) != 2 {
		t.Fatalf("installations: %v", got)
	}
	// Provisioning installations are not in the profile yet.
	if p, _ := svc.Profile(f.ctx, cust, dev); len(p.Nodes) != 0 || p.ETag != p1.ETag {
		t.Fatalf("before activation: %+v", p)
	}
	f.activateFleet()
	p3, err := svc.Profile(f.ctx, cust, dev)
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\xab", 32)))
	if err != nil || len(p3.Nodes) != 2 || p3.ETag == p1.ETag || p3.Nodes[0].Endpoint != "fleet-a.example.net:51820" ||
		p3.Nodes[1].Endpoint != "fleet-b.example.net:51820" || p3.Nodes[0].ServerPublicKey != key || p3.Nodes[0].RegionCode != "sg" ||
		p3.Address != p1.Address {
		t.Fatalf("active profile: %+v %v", p3, err)
	}
	raw, _ := json.Marshal(p3)
	for _, leak := range []string{fl1.String(), fl2.String(), "private", "Private", "etag"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("profile JSON contains %q: %s", leak, raw)
		}
	}
	if p, _ := svc.Profile(f.ctx, cust, dev); p.ETag != p3.ETag {
		t.Fatal("ETag not stable")
	}
	// Engine parameters change the content and the tag.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_engines SET params = '{"Jc": "4"}' WHERE node_id = $1`, fl1); err != nil {
		t.Fatal(err)
	}
	p4, err := svc.Profile(f.ctx, cust, dev)
	if err != nil || p4.ETag == p3.ETag || len(p4.Nodes[1].Obfuscation) != 1 || p4.Nodes[1].Obfuscation[0].Key != "Jc" {
		t.Fatalf("params: %+v %v", p4, err)
	}
	// A node in maintenance leaves the profile (not the installation).
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET admin_state = 'maintenance' WHERE id = $1`, fl1); err != nil {
		t.Fatal(err)
	}
	if p, err := svc.Profile(f.ctx, cust, dev); err != nil || len(p.Nodes) != 1 || p.Nodes[0].Endpoint != "fleet-a.example.net:51820" {
		t.Fatalf("maintenance: %+v %v", p, err)
	}

	other, _ := f.customer(true)
	if _, err := svc.Profile(f.ctx, other, dev); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("another user's device: %v", err)
	}
	if _, err := svc.Profile(f.ctx, cust, uuid.New()); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("unknown device: %v", err)
	}
	for _, mode := range []string{provisioning.FleetModeOff, provisioning.FleetModeStaff} {
		if _, err := f.fleetService(mode).Profile(f.ctx, cust, dev); !errors.Is(err, vpn.ErrProfileUnavailable) {
			t.Fatalf("mode %s: %v", mode, err)
		}
	}
	unsub, unsubDev := f.customer(false)
	if _, err := svc.Profile(f.ctx, unsub, unsubDev); !errors.Is(err, vpn.ErrProfileUnavailable) {
		t.Fatalf("no subscription: %v", err)
	}
	if _, err := ipam.DeviceFleetAddress(f.ctx, f.pool, unsubDev, ipam.IPv4); !errors.Is(err, ipam.ErrNoDeviceAddress) {
		t.Fatalf("an ineligible device got an address: %v", err)
	}
	if err := f.devs.Revoke(f.ctx, cust, dev); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Profile(f.ctx, cust, dev); !errors.Is(err, vpn.ErrProfileUnavailable) {
		t.Fatalf("revoked device: %v", err)
	}
}

// TestFleetDecommissionRace: the periodic reconciler, device jobs and
// fleet connects create installations on a node while an operator puts it
// in maintenance and decommissions it. Nobody deadlocks (no SQLSTATE
// 40P01), and once everything has finished no live installation is left on
// the decommissioned node (Decommission locks the sync row first; later
// creators find none).
func TestFleetDecommissionRace(t *testing.T) {
	for round := range 3 {
		t.Run(fmt.Sprint(round), func(t *testing.T) {
			f := newFixture(t)
			target, keep := f.readyFleet("fleet-x"), f.readyFleet("fleet-y")
			svc := f.fleetService(provisioning.FleetModeAll)
			settings := provisioning.FleetSettings{Mode: provisioning.FleetModeAll}
			nodesSvc, err := nodes.NewService(f.pool, nodes.Options{})
			if err != nil {
				t.Fatal(err)
			}
			type acct struct {
				p   *authctx.Principal
				dev uuid.UUID
			}
			accts := make([]acct, 24)
			devs := make([]uuid.UUID, len(accts))
			for i := range accts {
				accts[i].p, accts[i].dev = f.customer(true)
				devs[i] = accts[i].dev
				if i%2 == 0 { // half hold an address already
					if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
						_, err := ipam.AllocateFleet(f.ctx, tx, devs[i], ipam.IPv4)
						return err
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			var wg sync.WaitGroup
			var mu sync.Mutex
			var errs []error
			fail := func(err error) {
				if err == nil {
					return
				}
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
			start := make(chan struct{})
			for w := range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					for range 4 {
						_, err := provisioning.ReconcileFleet(f.ctx, f.pool, settings, logger.Discard())
						fail(err)
						_, err = provisioning.ReconcileFleetDevices(f.ctx, f.pool, settings, devs[w*12:(w+1)*12])
						fail(err)
					}
				}()
			}
			for i := range accts {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					_, _, err := svc.Connect(f.ctx, accts[i].p, accts[i].dev, "")
					if errors.Is(err, vpn.ErrNoServer) {
						err = nil // no usable fleet node at that moment, no session node
					}
					fail(err)
				}()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET admin_state = 'maintenance' WHERE id = $1`, target)
				fail(err)
				_, err = nodesSvc.Decommission(f.ctx, f.boss, target, "race test")
				fail(err)
			}()
			close(start)
			wg.Wait()
			for _, err := range errs {
				var pg *pgconn.PgError
				if errors.As(err, &pg) && pg.Code == "40P01" {
					t.Fatalf("deadlock: %v", err)
				}
				t.Errorf("error: %v", err)
			}
			var live, sync int
			if err := f.pool.QueryRow(f.ctx, `SELECT
					(SELECT count(*) FROM vpn_peers WHERE node_id = $1 AND status IN ('provisioning', 'active', 'revoking')),
					(SELECT count(*) FROM vpn_node_sync WHERE node_id = $1)`, target).Scan(&live, &sync); err != nil {
				t.Fatal(err)
			}
			if live != 0 || sync != 0 {
				t.Fatalf("decommissioned node: %d live installations, %d sync rows", live, sync)
			}
			// Later runs leave it alone and fill the other node.
			if _, err := provisioning.ReconcileFleet(f.ctx, f.pool, settings, logger.Discard()); err != nil {
				t.Fatal(err)
			}
			var onKeep int
			if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM vpn_peers WHERE node_id = $1 AND status IN ('provisioning', 'active')`,
				keep).Scan(&onKeep); err != nil || onKeep != len(accts) {
				t.Fatalf("other node: %d %v", onKeep, err)
			}
		})
	}
}
