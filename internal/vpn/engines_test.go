package vpn_test

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// engine adds (or replaces) an engine of a node with its pools: v6 is
// optional for both the engine report and the pool (pool6 may differ from
// the reported subnet to simulate a mismatch).
func (f *fixture) engine(nodeID uuid.UUID, id string, port int, v4, v6, pool6 string) []byte {
	f.t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	var sub6 *string
	if v6 != "" {
		sub6 = &v6
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_engines (node_id, engine_id, kind, server_public_key, listen_port, ipv4_subnet, ipv6_subnet, params)
		VALUES ($1, $2, 'amneziawg', $3, $4, $5, $6, '{"Jc": "4"}')
		ON CONFLICT (node_id, engine_id) DO UPDATE SET server_public_key = EXCLUDED.server_public_key, listen_port = EXCLUDED.listen_port,
		    ipv4_subnet = EXCLUDED.ipv4_subnet, ipv6_subnet = EXCLUDED.ipv6_subnet, withdrawn_at = NULL`,
		nodeID, id, key, port, v4, sub6); err != nil {
		f.t.Fatal(err)
	}
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		if _, _, err := ipam.Set(f.ctx, tx, nodeID, id, netip.MustParsePrefix(v4), f.boss.UserID); err != nil {
			return err
		}
		if pool6 != "" {
			_, _, err := ipam.Set(f.ctx, tx, nodeID, id, netip.MustParsePrefix(pool6), f.boss.UserID)
			return err
		}
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
	return key
}

func (f *fixture) capabilities(nodeID uuid.UUID, caps ...string) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET capabilities = $2 WHERE node_id = $1`, nodeID, caps); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) activeConnection(cust *authctx.Principal, dev uuid.UUID) (*provisioning.Peer, *vpn.Connection) {
	f.t.Helper()
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "")
	if err != nil {
		f.t.Fatal(err)
	}
	if errs := f.run(); len(errs) != 0 {
		f.t.Fatal(errs)
	}
	conn, err := f.svc.GetConnection(f.ctx, cust, peer.ID)
	if err != nil || conn.Config == nil {
		f.t.Fatalf("connection: %+v %v", conn, err)
	}
	return f.peer(peer.ID), conn
}

func TestDualStackEnginesAndTiers(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("dual-1", nodeOpts{cidr: "10.70.0.0/24"})
	// The default engine becomes dual stack; a second engine "alt" on
	// another port, with its own subnets and key.
	defKey := f.engine(nodeID, "default", 51820, "10.70.0.0/24", "fd70::/120", "fd70::/120")
	altKey := f.engine(nodeID, "alt", 51821, "10.71.0.0/24", "fd71::/120", "fd71::/120")

	// Without engines.v1 every peer stays on the default engine (an older
	// Agent would put it on its one inbound regardless of engine_id).
	cust, dev := f.customer(true)
	peer, conn := f.activeConnection(cust, dev)
	if peer.EngineID != "default" || peer.AddressV6 == nil || !netip.MustParsePrefix("fd70::/120").Contains(peer.AddressV6.Addr()) {
		t.Fatalf("default engine peer: %s %v", peer.EngineID, peer.AddressV6)
	}
	// Network (::0) and server (::1) are never allocated: the first peer gets ::2.
	if peer.AddressV6.String() != "fd70::2/128" || peer.Address.String() != "10.70.0.2/32" {
		t.Fatalf("addresses %s %s", peer.Address, peer.AddressV6)
	}
	sent := f.agent.lastSent(peer.ID)
	if sent == nil || sent.GetEngineId() != "" || strings.Join(sent.GetAllowedIps(), ",") != "10.70.0.2/32,fd70::2/128" {
		t.Fatalf("command: %+v", sent)
	}
	if conn.Config.Address != "10.70.0.2/32, fd70::2/128" || !strings.Contains(conn.Config.Text, "Address = 10.70.0.2/32, fd70::2/128\n") ||
		!strings.HasSuffix(conn.Config.Endpoint, ":51820") || !strings.Contains(conn.Config.Text, "AllowedIPs = 0.0.0.0/0, ::/0") {
		t.Fatalf("config: %+v", conn.Config)
	}
	_ = defKey

	// With engines.v1 the "alt" engine is used (the default engine is
	// withdrawn for this step, so the choice is not left to the weighted
	// random pick); its peers carry the engine ID, its addresses, its key
	// and its own listen port.
	f.capabilities(nodeID, "peers.v1", "engines.v1")
	withdraw := func(id string, w bool) {
		t.Helper()
		if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_engines SET withdrawn_at = CASE WHEN $3 THEN now() END WHERE node_id = $1 AND engine_id = $2`,
			nodeID, id, w); err != nil {
			t.Fatal(err)
		}
	}
	withdraw("default", true)
	cust2, dev2 := f.customer(true)
	peer2, conn2 := f.activeConnection(cust2, dev2)
	withdraw("default", false)
	if peer2.EngineID != "alt" || peer2.Address.String() != "10.71.0.2/32" || peer2.AddressV6 == nil || peer2.AddressV6.String() != "fd71::2/128" {
		t.Fatalf("alt peer: %s %s %v", peer2.EngineID, peer2.Address, peer2.AddressV6)
	}
	if sent := f.agent.lastSent(peer2.ID); sent.GetEngineId() != "alt" || len(sent.GetAllowedIps()) != 2 {
		t.Fatalf("alt command: %+v", sent)
	}
	if !strings.HasSuffix(conn2.Config.Endpoint, ":51821") || conn2.Config.ServerPublicKey != b64(altKey) {
		t.Fatalf("alt config: %+v", conn2.Config)
	}
	// Reconnecting keeps the device on its engine (sticky).
	again, created, err := f.svc.Connect(f.ctx, cust2, dev2, "")
	if err != nil || created || again.ID != peer2.ID {
		t.Fatalf("sticky: %v %v", created, err)
	}

	// A reconcile of the node carries both engines' peers with their engines.
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		return provisioning.EnqueueReconcileNode(f.ctx, tx, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin})
	}); err != nil {
		t.Fatal(err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if f.agent.lastSent(peer.ID).GetEngineId() != "" || f.agent.lastSent(peer2.ID).GetEngineId() != "alt" {
		t.Fatal("reconcile engine IDs")
	}
	// An Agent that loses engines.v1 (downgraded) has one engine: the
	// reconcile leaves the other engine's peers out, so the Agent removes
	// them instead of putting them on its only engine.
	f.capabilities(nodeID, "peers.v1")
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		return provisioning.EnqueueReconcileNode(f.ctx, tx, provisioning.ReconcileNode{NodeID: nodeID, Reason: provisioning.ReconcileNodeAdmin})
	}); err != nil {
		t.Fatal(err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if !f.agent.has(nodeID, peer.ID) || f.agent.has(nodeID, peer2.ID) {
		t.Fatalf("reconcile for a single-engine Agent: default peer %v, alt peer %v", f.agent.has(nodeID, peer.ID), f.agent.has(nodeID, peer2.ID))
	}
	f.capabilities(nodeID, "peers.v1", "engines.v1")

	// An IPv6 pool the engine does not report (here: another subnet) makes
	// the engine ineligible: 3x-ui would replace every address of the peer.
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(f.ctx, `UPDATE vpn_node_engines SET ipv6_subnet = 'fd72::/120' WHERE node_id = $1 AND engine_id = 'alt'`, nodeID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cust3, dev3 := f.customer(true)
	peer3, _, err := f.svc.Connect(f.ctx, cust3, dev3, "")
	if err != nil || peer3.EngineID != "default" {
		t.Fatalf("mismatched alt engine used: %v %v", peer3, err)
	}
	// The existing alt peer is moved off the mismatched engine on its next
	// connect.
	moved, created, err := f.svc.Connect(f.ctx, cust2, dev2, "")
	if err != nil || !created || moved.EngineID != "default" {
		t.Fatalf("move off a mismatched engine: %v %v %v", moved, created, err)
	}

	// An engine-less IPv6 pool removed again: IPv4 only from then on.
	if err := f.svc.AdminDeleteEnginePool(f.ctx, f.boss, nodeID, "default", ipam.IPv6); !errors.Is(err, ipam.ErrPoolInUse) {
		t.Fatalf("delete an IPv6 pool in use: %v", err)
	}

	// Tiers: a premium plan is placed only on nodes serving "premium".
	// (The subscription carries a snapshot of its plan's tier.)
	pc, pdev := f.customer(true)
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET tier = 'premium' WHERE user_id = $1`, pc.UserID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Connect(f.ctx, pc, pdev, ""); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("premium on a standard node: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET tiers = '{premium,standard}' WHERE id = $1`, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Connect(f.ctx, pc, pdev, ""); err != nil {
		t.Fatalf("premium on a premium node: %v", err)
	}

	// A withdrawn engine gets no new peers.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_engines SET withdrawn_at = now() WHERE node_id = $1`, nodeID); err != nil {
		t.Fatal(err)
	}
	c4, d4 := f.customer(true)
	if _, _, err := f.svc.Connect(f.ctx, c4, d4, ""); !errors.Is(err, vpn.ErrNoServer) {
		t.Fatalf("withdrawn engines used: %v", err)
	}
}

func TestIPv6AllocationIsUniqueUnderConcurrencyAndQuarantined(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("dual-2", nodeOpts{cidr: "10.72.0.0/24"})
	f.engine(nodeID, "default", 51820, "10.72.0.0/24", "fd73::/120", "fd73::/120")
	const n = 24
	type res struct {
		peer *provisioning.Peer
		err  error
	}
	out := make(chan res, n)
	var custs []*authctx.Principal
	var devs []uuid.UUID
	for range n {
		c, d := f.customer(true)
		custs, devs = append(custs, c), append(devs, d)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			p, _, err := f.svc.Connect(f.ctx, custs[i], devs[i], "")
			out <- res{p, err}
		}()
	}
	close(start)
	wg.Wait()
	close(out)
	seen4, seen6 := map[string]bool{}, map[string]bool{}
	var first *provisioning.Peer
	for r := range out {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.peer.AddressV6 == nil || seen6[r.peer.AddressV6.String()] || seen4[r.peer.Address.String()] {
			t.Fatalf("duplicate or missing address: %s %v", r.peer.Address, r.peer.AddressV6)
		}
		seen4[r.peer.Address.String()], seen6[r.peer.AddressV6.String()] = true, true
		if first == nil || r.peer.AddressV6.Addr().Less(first.AddressV6.Addr()) {
			first = r.peer
		}
	}
	// Lowest free first: exactly ::2 … ::(n+1), no gaps.
	a := netip.MustParseAddr("fd73::").Next()
	for range n {
		a = a.Next()
		if !seen6[netip.PrefixFrom(a, 128).String()] {
			t.Fatalf("%s not allocated (got %v)", a, seen6)
		}
	}
	// A released IPv6 address is quarantined, like IPv4.
	if errs := f.run(); len(errs) != 0 {
		t.Fatal(errs)
	}
	var owner int
	for i := range custs {
		if p, err := provisioning.LivePeerForDevice(f.ctx, f.pool, devs[i], false); err == nil && p.ID == first.ID {
			owner = i
		}
	}
	if ok, err := f.svc.Disconnect(f.ctx, custs[owner], devs[owner]); err != nil || !ok {
		t.Fatalf("disconnect: %v %v", ok, err)
	}
	if errs := f.run(); len(errs) != 0 {
		t.Fatal(errs)
	}
	c, d := f.customer(true)
	p, _, err := f.svc.Connect(f.ctx, c, d, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.AddressV6.String() == first.AddressV6.String() || p.AddressV6.String() != "fd73::1a/128" {
		t.Fatalf("quarantine: reused %s (released %s)", p.AddressV6, first.AddressV6)
	}
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
