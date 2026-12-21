package nodes_test

import (
	"bytes"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// fleetPeriod reads the node's fleet capability period (migration 00057).
func (f *fixture) fleetPeriod(id uuid.UUID) (since, lost *time.Time) {
	f.t.Helper()
	if err := f.pool.QueryRow(f.ctx, `SELECT fleet_capable_since, fleet_capable_lost_at FROM vpn_node_status WHERE node_id = $1`,
		id).Scan(&since, &lost); err != nil {
		f.t.Fatal(err)
	}
	return since, lost
}

// TestHeartbeatTracksFleetCapability: the heartbeat records when
// fleet_address.v1 was first reported and when it stopped; a return within
// the hysteresis keeps the period, a later return starts a new one
// (provisioning.FleetNodeStates applies the 10 minutes).
func TestHeartbeatTracksFleetCapability(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	beat := func(fleet bool) {
		t.Helper()
		in := okBeat()
		in.Capabilities = []string{"peers.v1", "peersync.v1"}
		if fleet {
			in.Capabilities = append(in.Capabilities, ipam.CapabilityFleetAddress)
		}
		if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
			t.Fatal(err)
		}
	}
	beat(false)
	if since, lost := f.fleetPeriod(n.ID); since != nil || lost != nil {
		t.Fatalf("never reported: %v %v", since, lost)
	}
	beat(true)
	since, lost := f.fleetPeriod(n.ID)
	if since == nil || lost != nil {
		t.Fatalf("reported: %v %v", since, lost)
	}
	first := *since
	beat(true)
	if s, l := f.fleetPeriod(n.ID); s == nil || !s.Equal(first) || l != nil {
		t.Fatalf("still reported: %v %v", s, l)
	}
	beat(false)
	s, l := f.fleetPeriod(n.ID)
	if s == nil || !s.Equal(first) || l == nil {
		t.Fatalf("lost: %v %v", s, l)
	}
	lostAt := *l
	beat(false)
	if s, l := f.fleetPeriod(n.ID); !s.Equal(first) || l == nil || !l.Equal(lostAt) {
		t.Fatalf("still lost: %v %v", s, l)
	}
	// Back within the hysteresis: the same period.
	beat(true)
	if s, l := f.fleetPeriod(n.ID); s == nil || !s.Equal(first) || l != nil {
		t.Fatalf("back within the hysteresis: %v %v", s, l)
	}
	// Lost for longer than the hysteresis, then back: a new period.
	beat(false)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET fleet_capable_lost_at = now() - make_interval(secs => $2)
		WHERE node_id = $1`, n.ID, (provisioning.FleetCapabilityHysteresis + time.Minute).Seconds()); err != nil {
		t.Fatal(err)
	}
	states, err := provisioning.FleetNodeStates(f.ctx, f.pool, n.ID)
	if err != nil || len(states) != 1 || states[0].CapabilityHeld {
		t.Fatalf("after the hysteresis: %+v %v", states, err)
	}
	beat(true)
	if s, l := f.fleetPeriod(n.ID); s == nil || !s.After(first) || l != nil {
		t.Fatalf("a new period: %v %v (first %v)", s, l, first)
	}
	if got := f.count(`SELECT count(*) FROM vpn_node_status WHERE node_id = $1 AND $2 = ANY(capabilities)`, n.ID,
		ipam.CapabilityFleetAddress); got != 1 {
		t.Fatal("the capability is not stored")
	}
}

// TestProbeTargetOnFleetNode: a fleet engine has no pool; its probe target
// carries the fleet range, so the probe peer gets 10.200.255.254, and the
// node shows the probe peer as installed once it holds it.
func TestProbeTargetOnFleetNode(t *testing.T) {
	f := newFixture(t)
	n := f.node("fl-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	in := okBeat()
	in.Capabilities = []string{"peers.v1", "peersync.v1", ipam.CapabilityFleetAddress}
	key := make([]byte, 32)
	key[0] = 9
	in.Engine = &nodes.EngineReport{Kind: nodes.EngineAmneziaWG, ServerPublicKey: key, ListenPort: 51820,
		IPv4Subnet: ipam.FleetIPv4.String(), Params: map[string]string{"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35"}}
	if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET probe_requested_at = now() WHERE node_id = $1`, n.ID); err != nil {
		t.Fatal(err)
	}
	tg := f.targets()[n.ID]
	if tg == nil || !tg.Fleet || tg.Pool4 != ipam.FleetIPv4 || tg.Pool6.IsValid() || tg.Engine == nil || tg.ProbeAddressTaken {
		t.Fatalf("fleet probe target: %+v", tg)
	}
	if got := ipam.ProbeAddress(tg.Pool4); got.String() != "10.200.255.254" {
		t.Fatalf("probe address %s", got)
	}
	got, err := f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if err != nil || got.Status.Probe.PeerInstalled {
		t.Fatalf("before the probe peer: %v %v", got.Status.Probe.PeerInstalled, err)
	}
	pp := &provisioning.ProbePeer{ID: uuid.Must(uuid.NewV7()), NodeID: n.ID,
		EngineID: nodes.DefaultEngineID, PublicKey: bytes.Repeat([]byte{3}, 32), PrivateKeySealed: bytes.Repeat([]byte{1}, 60),
		Address: netip.PrefixFrom(ipam.ProbeAddress(tg.Pool4), 32)}
	if _, err := provisioning.ReplaceProbePeer(f.ctx, f.pool, pp); err != nil {
		t.Fatal(err)
	}
	if err := provisioning.MarkProbePeerInstalled(f.ctx, f.pool, pp.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.AdminGet(f.ctx, f.boss, n.ID); err != nil || !got.Status.Probe.PeerInstalled {
		t.Fatalf("with the probe peer: %v %v", got.Status.Probe.PeerInstalled, err)
	}

	// An ordinary node keeps its pool target.
	r := f.setup("de-1", true)
	f.online(r)
	if tg := f.targets()[r.Node.ID]; tg == nil || tg.Fleet || tg.Pool4 != r.Pool.Prefix {
		t.Fatalf("pool probe target: %+v", tg)
	}
}

// TestSetFleetEnabled (security review S1): only nodes:write opts a node in
// or out of the fleet; a change is audited with both values, a repeat
// changes and audits nothing, unknown and decommissioned nodes are
// refused, and the fleet eligibility reads the flag (the not_enabled
// reason and its place in the order are in provisioning's
// TestFleetNodeEligibility).
func TestSetFleetEnabled(t *testing.T) {
	f := newFixture(t)
	n := f.node("fl-1")
	if n.FleetEnabled {
		t.Fatal("a new node is opted in")
	}
	readOnly := &authctx.Principal{UserID: f.boss.UserID, Permissions: []authctx.Permission{nodes.PermRead}}
	for name, p := range map[string]*authctx.Principal{"support": f.support, "nodes:read only": readOnly, "nobody": {UserID: uuid.New()}} {
		if _, err := f.svc.SetFleetEnabled(f.ctx, p, n.ID, true); !errors.Is(err, nodes.ErrForbidden) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.SetFleetEnabled(f.ctx, f.boss, uuid.New(), true); !errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	audits := func() int {
		return f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_fleet_changed' AND target_id = $1`, n.ID.String())
	}
	if audits() != 0 {
		t.Fatal("a refused change was audited")
	}
	got, err := f.svc.SetFleetEnabled(f.ctx, f.boss, n.ID, true)
	if err != nil || !got.FleetEnabled || got.ID != n.ID {
		t.Fatalf("enable: %+v %v", got, err)
	}
	if again, err := f.svc.SetFleetEnabled(f.ctx, f.boss, n.ID, true); err != nil || !again.FleetEnabled || audits() != 1 {
		t.Fatalf("repeat: %+v %v, %d audit rows", again, err, audits())
	}
	var meta []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT metadata FROM audit_logs WHERE action = 'admin.node_fleet_changed' AND target_id = $1`,
		n.ID.String()).Scan(&meta); err != nil || !bytes.Contains(meta, []byte(`"from": false`)) || !bytes.Contains(meta, []byte(`"to": true`)) {
		t.Fatalf("audit metadata %s: %v", meta, err)
	}
	if states, err := provisioning.FleetNodeStates(f.ctx, f.pool, n.ID); err != nil || len(states) != 1 || !states[0].FleetEnabled {
		t.Fatalf("opted in: %+v %v", states, err)
	}
	if got, err := f.svc.AdminGet(f.ctx, f.support, n.ID); err != nil || !got.FleetEnabled {
		t.Fatalf("read back: %+v %v", got, err)
	}
	if got, err := f.svc.SetFleetEnabled(f.ctx, f.boss, n.ID, false); err != nil || got.FleetEnabled || audits() != 2 {
		t.Fatalf("disable: %+v %v", got, err)
	}
	if states, err := provisioning.FleetNodeStates(f.ctx, f.pool, n.ID); err != nil || len(states) != 1 || states[0].FleetEnabled {
		t.Fatalf("opted out: %+v %v", states, err)
	}
	// Decommissioned: refused.
	if _, err := f.svc.Decommission(f.ctx, f.boss, n.ID, "gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetFleetEnabled(f.ctx, f.boss, n.ID, true); !errors.Is(err, nodes.ErrDecommissioned) {
		t.Fatalf("decommissioned: %v", err)
	}
	if audits() != 2 {
		t.Fatal("a refused change was audited")
	}
}
