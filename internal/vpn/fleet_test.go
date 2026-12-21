package vpn_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// fleetNode creates a fleet node: enrolled and enabled, fleet_address.v1
// reported, one engine on the IPv4 fleet range and no pool.
func (f *fixture) fleetNode(name string) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state, fleet_enabled)
		VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled', true) RETURNING id`,
		name).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_status (node_id, health, stream_gateway, stream_seen_at, capabilities,
		last_heartbeat_at, engine_backend, fleet_capable_since)
		VALUES ($1, 'healthy', 'gw-test', now(), ARRAY['peers.v1', 'peersync.v1', $2], now(), 'awg', now())`,
		id, ipam.CapabilityFleetAddress); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
		VALUES ($1, 'amneziawg', decode(repeat('ab', 32), 'hex'), 51820, '10.200.0.0/16', '{}')`, id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// storedKeyDevice registers a device whose key the Core generates and
// keeps (ADR-0034), so DeviceConfig can show its configuration.
func (f *fixture) storedKeyDevice(p *authctx.Principal) uuid.UUID {
	f.t.Helper()
	d, err := f.devs.Register(f.ctx, p, devices.Input{Name: "Laptop", Platform: devices.PlatformAndroid})
	if err != nil {
		f.t.Fatal(err)
	}
	return d.ID
}

// allocate gives the device a fleet address, as a fleet connect does.
func (f *fixture) allocate(device uuid.UUID) {
	f.t.Helper()
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		_, err := ipam.AllocateFleet(f.ctx, tx, device, ipam.IPv4)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

// install inserts an active fleet installation of the device on the node
// with the device's fleet address (Phase 3D creates these).
func (f *fixture) install(node, device uuid.UUID) *provisioning.Peer {
	f.t.Helper()
	var id uuid.UUID
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		addr, err := ipam.AllocateFleet(f.ctx, tx, device, ipam.IPv4)
		if err != nil {
			return err
		}
		return tx.QueryRow(f.ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address,
			status, generation, applied_generation, activated_at, not_after)
			SELECT d.user_id, d.id, k.id, $2, 'fleet', $3, $4, 'active', 1, 1, now(), now() + interval '30 days'
			FROM devices d JOIN device_keys k ON k.device_id = d.id AND k.revoked_at IS NULL WHERE d.id = $1
			RETURNING id`, device, node, addr.PoolID, addr.Address).Scan(&id)
	}); err != nil {
		f.t.Fatal(err)
	}
	return f.peer(id)
}

// TestConnectionsWithFleetInstallations: a device's fleet installations
// do not stand in for its session peer (Connect creates one, on an
// ordinary node, never on a fleet node); the connection list shows one
// installation per device, the most recently used; DeviceConfig shows the
// active session peer, else that installation; Disconnect reports a
// device with an installation as connected and changes nothing.
func TestConnectionsWithFleetInstallations(t *testing.T) {
	f := newFixture(t)
	f1, f2 := f.fleetNode("fleet-1"), f.fleetNode("fleet-2")
	cust, _ := f.customer(true)
	dev := f.storedKeyDevice(cust)

	if _, err := f.svc.DeviceConfig(f.ctx, cust, dev); !errors.Is(err, vpn.ErrNotConnected) {
		t.Fatalf("config without a connection: %v", err)
	}
	i1 := f.install(f1, dev)
	i2 := f.install(f2, dev)
	if i1.Address != i2.Address || !ipam.FleetIPv4.Contains(i1.Address.Addr()) {
		t.Fatalf("fleet addresses %v %v", i1.Address, i2.Address)
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
		VALUES ($1, $2, $3, $4, now(), now())`, i2.ID, i2.UserID, dev, f2); err != nil {
		t.Fatal(err)
	}

	list, err := f.svc.ListConnections(f.ctx, cust, false)
	if err != nil || len(list) != 1 || list[0].ID != i2.ID {
		t.Fatalf("connections: %v %v", list, err)
	}
	cfg, err := f.svc.DeviceConfig(f.ctx, cust, dev)
	if err != nil || cfg.Connection.Peer.ID != i2.ID || cfg.Connection.Node.ID != f2 ||
		cfg.Connection.Config.Endpoint != "fleet-2.example.net:51820" || !strings.Contains(cfg.Text, "PrivateKey = ") ||
		!strings.Contains(cfg.Text, "Address = "+i2.Address.String()) {
		t.Fatalf("fleet config: %+v %v", cfg, err)
	}
	other, _ := f.customer(true)
	if _, err := f.svc.DeviceConfig(f.ctx, other, dev); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("another user's device config: %v", err)
	}
	if ok, err := f.svc.Disconnect(f.ctx, cust, dev); err != nil || !ok {
		t.Fatalf("disconnect with installations: %v %v", ok, err)
	}
	if _, err := f.svc.Disconnect(f.ctx, other, dev); !errors.Is(err, vpn.ErrDeviceNotFound) {
		t.Fatalf("disconnect another user's device: %v", err)
	}
	for _, p := range []*provisioning.Peer{i1, i2} {
		if got := f.peer(p.ID); got.Status != provisioning.PeerActive || got.Generation != 1 {
			t.Fatalf("an installation changed: %+v", got)
		}
	}

	// Connect places a session peer on an ordinary node (fleet nodes are
	// not candidates) even though the device has installations.
	if _, _, err := f.svc.Connect(f.ctx, cust, dev, ""); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("connect with fleet nodes only: %v", err)
	}
	plain := f.node("sg-1", nodeOpts{})
	peer, created, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil || !created || peer.Scope != provisioning.ScopeSession || peer.NodeID != plain {
		t.Fatalf("connect: %+v %v %v", peer, created, err)
	}
	// Before activation the configuration is still the installation's.
	if cfg, err := f.svc.DeviceConfig(f.ctx, cust, dev); err != nil || cfg.Connection.Peer.ID != i2.ID {
		t.Fatalf("config while the session peer provisions: %v", err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if cfg, err := f.svc.DeviceConfig(f.ctx, cust, dev); err != nil || cfg.Connection.Peer.ID != peer.ID ||
		cfg.Connection.Config.Endpoint != "sg-1.example.net:51820" {
		t.Fatalf("config with an active session peer: %v", err)
	}
	if again, created, err := f.svc.Connect(f.ctx, cust, dev, ""); err != nil || created || again.ID != peer.ID {
		t.Fatalf("second connect: %+v %v %v", again, created, err)
	}
	if list, err := f.svc.ListConnections(f.ctx, cust, false); err != nil || len(list) != 2 {
		t.Fatalf("connections with a session peer: %d %v", len(list), err)
	}

	// The idle sweep revokes the session peer, never the installations.
	f.ageUse(peer.ID, 2*time.Hour)
	f.ageUse(i1.ID, 48*time.Hour)
	if n, err := provisioning.SweepIdlePeers(f.ctx, f.pool, time.Hour); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if f.peer(i1.ID).Status != provisioning.PeerActive || f.peer(peer.ID).Status != provisioning.PeerRevoking {
		t.Fatal("the sweep chose the wrong rows")
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatalf("jobs: %v", errs)
	}
	if cfg, err := f.svc.DeviceConfig(f.ctx, cust, dev); err != nil || cfg.Connection.Peer.ID != i2.ID {
		t.Fatalf("config after the session peer went: %v", err)
	}
}
