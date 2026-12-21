package nodes_test

import (
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// One-command setup of a fleet node (ADR-0048 decision 55, migration 00066).

func (f *fixture) setupFleet(name string, autoEnable bool) *nodes.SetupResult {
	f.t.Helper()
	return f.setupFleetAs(f.boss, name, autoEnable)
}

func (f *fixture) setupFleetAs(p *authctx.Principal, name string, autoEnable bool) *nodes.SetupResult {
	f.t.Helper()
	r, err := f.svc.Setup(f.ctx, p, setupFields(name), nodes.SetupOptions{Kind: nodes.SetupFleet, Supernet: supernet, AutoEnable: autoEnable})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// onlineWith enrols a node and reports a healthy Agent whose default
// engine has the given IPv4 subnet, over a fresh command stream.
func (f *fixture) onlineWith(r *nodes.SetupResult, subnet netip.Prefix) {
	f.t.Helper()
	e, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: r.Token.Token, CSR: csr(f.t, newKey(f.t)), AgentVersion: "1.2.0"})
	if err != nil {
		f.t.Fatal(err)
	}
	key := make([]byte, 32)
	key[0] = 9
	in := okBeat()
	in.Capabilities = []string{"peers.v1", "peersync.v1", ipam.CapabilityFleetAddress}
	in.Engine = &nodes.EngineReport{Kind: nodes.EngineAmneziaWG, ServerPublicKey: key, ListenPort: 443,
		IPv4Subnet: subnet.String(), Params: map[string]string{"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35"}}
	if _, err := f.svc.Heartbeat(f.ctx, f.identity(e.Cert.Cert), in); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET stream_gateway = 'gw-1', stream_seen_at = now() WHERE node_id = $1`,
		r.Node.ID); err != nil {
		f.t.Fatal(err)
	}
}

// meta is the metadata of the one audit record of action on target.
func (f *fixture) meta(action, target string) map[string]any {
	f.t.Helper()
	var raw []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT metadata FROM audit_logs WHERE action = $1 AND target_id = $2`, action, target).Scan(&raw); err != nil {
		f.t.Fatalf("%s on %s: %v", action, target, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		f.t.Fatal(err)
	}
	return m
}

// lastMeta is the metadata of the latest audit record of action on target.
func (f *fixture) lastMeta(action, target string) map[string]any {
	f.t.Helper()
	var raw []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT metadata FROM audit_logs WHERE action = $1 AND target_id = $2 ORDER BY id DESC LIMIT 1`,
		action, target).Scan(&raw); err != nil {
		f.t.Fatalf("%s on %s: %v", action, target, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		f.t.Fatal(err)
	}
	return m
}

func fieldsOf(err error) []string {
	var ve *users.ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	var out []string
	for _, fe := range ve.Fields {
		out = append(out, fe.Field)
	}
	return out
}

// TestFleetSetup: nodes:write and nodes:enrol create a fleet node with no
// pool and setup_kind fleet, audited with the kind; max_peers, port 51820
// and an unknown kind are refused; IPAM gives it no pool; a new setup
// command needs no pool and checks readiness before the old token stops,
// and also nodes:write while the automatic fleet opt-in is pending; the
// install target carries the fleet range.
func TestFleetSetup(t *testing.T) {
	f := newFixture(t)
	enrolOnly := &authctx.Principal{UserID: f.boss.UserID, Permissions: []authctx.Permission{nodes.PermRead, nodes.PermEnrol}}
	writeOnly := &authctx.Principal{UserID: f.boss.UserID, Permissions: []authctx.Permission{nodes.PermRead, nodes.PermWrite}}
	for name, p := range map[string]*authctx.Principal{"support": f.support, "nodes:enrol without nodes:write": enrolOnly,
		"nodes:write without nodes:enrol": writeOnly} {
		if _, err := f.svc.Setup(f.ctx, p, setupFields("x"), nodes.SetupOptions{Kind: nodes.SetupFleet}); !errors.Is(err, nodes.ErrForbidden) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	withPeers := setupFields("fl-x")
	withPeers.MaxPeers = ptr(500)
	port := setupFields("std-51820")
	port.VPNPort = ptr(51820)
	for name, c := range map[string]struct {
		f    nodes.Fields
		kind nodes.SetupKind
		want []string
	}{
		"max_peers":    {withPeers, nodes.SetupFleet, []string{"max_peers"}},
		"port 51820":   {port, nodes.SetupFleet, []string{"vpn_port"}},
		"unknown kind": {setupFields("x"), "mesh", []string{"kind"}},
	} {
		if _, err := f.svc.Setup(f.ctx, f.boss, c.f, nodes.SetupOptions{Kind: c.kind}); !slices.Equal(fieldsOf(err), c.want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if n := f.count(`SELECT count(*) FROM vpn_nodes`); n != 0 {
		t.Fatalf("%d nodes after refused setups", n)
	}
	// Port 51820 and max_peers are still fine for a standard setup.
	if _, err := f.svc.Setup(f.ctx, f.boss, port, nodes.SetupOptions{Supernet: supernet}); err != nil {
		t.Fatalf("standard on 51820: %v", err)
	}

	a := f.setupFleet("de-fleet-1", true)
	n := a.Node
	if a.Pool != nil || a.Subnet() != ipam.FleetIPv4 || n.SetupKind == nil || *n.SetupKind != nodes.SetupFleet || !n.IsFleetSetup() ||
		n.MaxPeers != nodes.DefaultMaxPeers || n.VPNPort != nodes.DefaultVPNPort || !n.AutoEnable || n.FleetEnabled ||
		n.AdminState != nodes.StateDisabled || a.Token == nil {
		t.Fatalf("fleet setup: %+v pool %v", n, a.Pool)
	}
	if c := f.count(`SELECT count(*) FROM ip_pools WHERE node_id = $1`, n.ID); c != 0 {
		t.Fatalf("the fleet node has %d pools", c)
	}
	m := f.meta("admin.node_created", n.ID.String())
	if m["kind"] != "fleet" || m["setup"] != true || m["auto_enable"] != true || m["ipv4_pool"] != nil {
		t.Fatalf("audit: %v", m)
	}
	if _, has := m["ipv4_pool"]; has {
		t.Fatalf("audit names a pool: %v", m)
	}
	std := f.setup("de-std-1", true)
	if std.Node.SetupKind == nil || *std.Node.SetupKind != nodes.SetupStandard || std.Node.IsFleetSetup() || std.Subnet() != std.Pool.Prefix {
		t.Fatalf("standard setup: %+v", std.Node)
	}
	if m := f.meta("admin.node_created", std.Node.ID.String()); m["kind"] != "standard" || m["ipv4_pool"] != std.Pool.Prefix.String() {
		t.Fatalf("standard audit: %v", m)
	}
	if plain := f.node("plain"); plain.SetupKind != nil {
		t.Fatalf("created node has a kind: %v", *plain.SetupKind)
	}

	// IPAM: no pool for the fleet node.
	if err := pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error {
		_, _, err := ipam.Set(f.ctx, tx, n.ID, nodes.DefaultEngineID, netip.MustParsePrefix("10.90.0.0/16"), f.boss.UserID)
		return err
	}); !errors.Is(err, ipam.ErrFleetNodePool) {
		t.Fatalf("pool for a fleet node: %v", err)
	}

	// The install target.
	tg, err := f.svc.InstallTarget(f.ctx, a.Token.Token)
	if err != nil || tg.Kind != nodes.SetupFleet || tg.Subnet != ipam.FleetIPv4 || tg.NodeID != n.ID || tg.VPNPort != 443 {
		t.Fatalf("install target: %+v %v", tg, err)
	}

	// A new setup command: nodes:enrol; readiness first (the old token
	// keeps working when it fails); no pool needed.
	if _, err := f.svc.SetupToken(f.ctx, f.support, n.ID, nil); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support: %v", err)
	}
	unready := errors.New("no AmneziaWG files")
	var asked []nodes.SetupKind
	ready := func(err error) func(nodes.SetupKind) error {
		return func(k nodes.SetupKind) error { asked = append(asked, k); return err }
	}
	if _, err := f.svc.SetupToken(f.ctx, f.boss, n.ID, ready(unready)); !errors.Is(err, unready) {
		t.Fatalf("not ready: %v", err)
	}
	if _, err := f.svc.InstallTarget(f.ctx, a.Token.Token); err != nil {
		t.Fatalf("the old token stopped after a refused command: %v", err)
	}
	// While the next successful probe would opt the node into the fleet, a
	// new token (setup command or plain enrolment token) also needs
	// nodes:write, as the setup did (T71); the old token keeps working.
	if _, err := f.svc.SetupToken(f.ctx, enrolOnly, n.ID, ready(nil)); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("enrol-only setup command while the opt-in is pending: %v", err)
	}
	if _, err := f.svc.IssueEnrolmentToken(f.ctx, enrolOnly, n.ID); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("enrol-only token while the opt-in is pending: %v", err)
	}
	if _, err := f.svc.InstallTarget(f.ctx, a.Token.Token); err != nil {
		t.Fatalf("the old token stopped after a forbidden command: %v", err)
	}
	again, err := f.svc.SetupToken(f.ctx, f.boss, n.ID, ready(nil))
	if err != nil || again.Pool != nil || again.Subnet() != ipam.FleetIPv4 || again.Token.Token == a.Token.Token {
		t.Fatalf("setup token: %+v %v", again, err)
	}
	if _, err := f.svc.InstallTarget(f.ctx, a.Token.Token); !errors.Is(err, nodes.ErrInvalidSetupToken) {
		t.Fatalf("old token: %v", err)
	}
	if m := f.lastMeta("admin.node_enrolment_token_issued", n.ID.String()); m["kind"] != "fleet" || m["fleet_opt_in_pending"] != true {
		t.Fatalf("token audit while the opt-in is pending: %v", m)
	}
	// Once an operator cancelled the automatic enable, nodes:enrol is enough.
	if _, err := f.svc.SetFleetEnabled(f.ctx, f.boss, n.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetupToken(f.ctx, enrolOnly, n.ID, ready(nil)); err != nil {
		t.Fatalf("enrol-only setup command after the cancel: %v", err)
	}
	if m := f.lastMeta("admin.node_enrolment_token_issued", n.ID.String()); m["kind"] != "fleet" || m["fleet_opt_in_pending"] != nil {
		t.Fatalf("token audit after the cancel: %v", m)
	}
	if _, err := f.svc.SetupToken(f.ctx, f.boss, std.Node.ID, ready(nil)); err != nil {
		t.Fatal(err)
	}
	// A node without a pool and not set up as fleet: still 409 material.
	plain := f.node("plain-2")
	if _, err := f.svc.SetupToken(f.ctx, f.boss, plain.ID, ready(nil)); !errors.Is(err, ipam.ErrNoPool) {
		t.Fatalf("plain node: %v", err)
	}
	if !slices.Equal(asked, []nodes.SetupKind{nodes.SetupFleet, nodes.SetupFleet, nodes.SetupFleet, nodes.SetupStandard, nodes.SetupStandard}) {
		t.Fatalf("readiness asked for %v", asked)
	}
}

// TestFleetSetupAutoEnable: the probe that enables a fleet setup also opts
// it into the fleet, in one update, audited as the system with the
// creating administrator as requested_by (also once that account has lost
// its roles); a standard setup never gets fleet_enabled; a fleet setup
// whose engine is not on the fleet range, or without auto_enable, is not
// enabled; SetAdminState and SetFleetEnabled cancel the pending opt-in.
func TestFleetSetupAutoEnable(t *testing.T) {
	f := newFixture(t)
	creator := staff(t, f.pool, "admin")
	a := f.setupFleetAs(creator, "fl-1", true)
	std := f.setup("de-1", true)
	wrong := f.setupFleet("fl-wrong", true)
	manual := f.setupFleet("fl-manual", false)
	f.onlineWith(a, ipam.FleetIPv4)
	f.online(std)
	f.onlineWith(wrong, netip.MustParsePrefix("10.80.0.0/16"))
	f.onlineWith(manual, ipam.FleetIPv4)
	// The creator is removed from the staff before the probe: the opt-in
	// still happens, and names them.
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM user_roles WHERE user_id = $1`, creator.UserID); err != nil {
		t.Fatal(err)
	}

	ts := f.targets()
	if tg := ts[a.Node.ID]; tg == nil || !tg.FleetSetup || !tg.Fleet || tg.Pool4 != ipam.FleetIPv4 || !tg.AutoEnable {
		t.Fatalf("fleet target: %+v", tg)
	}
	if tg := ts[std.Node.ID]; tg == nil || tg.FleetSetup || tg.Fleet {
		t.Fatalf("standard target: %+v", tg)
	}
	if tg := ts[wrong.Node.ID]; tg == nil || !tg.FleetSetup || tg.Fleet {
		t.Fatalf("wrong engine target: %+v", tg)
	}
	if ts[manual.Node.ID] != nil {
		t.Fatal("a node without auto_enable is due")
	}

	ok := nodes.ProbeOutcome{StartedAt: time.Now(), OK: true, Stage: "done", Duration: time.Second}
	enabled, err := f.svc.RecordProbe(f.ctx, a.Node.ID, ok)
	if err != nil || !enabled {
		t.Fatalf("fleet probe: %v %v", enabled, err)
	}
	n, err := f.svc.AdminGet(f.ctx, f.boss, a.Node.ID)
	if err != nil || n.AdminState != nodes.StateEnabled || n.AutoEnable || !n.FleetEnabled {
		t.Fatalf("after the probe: %+v %v", n, err)
	}
	if m := f.meta("system.node_auto_enabled", a.Node.ID.String()); m["fleet_enabled"] != true || m["probe_ms"] != float64(1000) {
		t.Fatalf("auto-enable audit: %v", m)
	}
	m := f.meta("system.node_fleet_auto_enabled", a.Node.ID.String())
	if m["requested_by"] != creator.UserID.String() || m["from"] != false || m["to"] != true {
		t.Fatalf("fleet audit: %v", m)
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'system.node_fleet_auto_enabled' AND actor_type = 'system' AND actor_id IS NULL`) != 1 {
		t.Fatal("the fleet opt-in is not audited as the system")
	}
	if metric(t, f.reg, "routevpn_node_events_total", map[string]string{"event": "fleet_auto_enabled"}) != 1 {
		t.Fatal("fleet_auto_enabled metric")
	}
	// A second success changes nothing.
	if enabled, err := f.svc.RecordProbe(f.ctx, a.Node.ID, ok); err != nil || enabled {
		t.Fatalf("second success: %v %v", enabled, err)
	}

	// Standard: enabled, never in the fleet.
	if enabled, err := f.svc.RecordProbe(f.ctx, std.Node.ID, ok); err != nil || !enabled {
		t.Fatalf("standard probe: %v %v", enabled, err)
	}
	if n, _ := f.svc.AdminGet(f.ctx, f.boss, std.Node.ID); n.AdminState != nodes.StateEnabled || n.FleetEnabled {
		t.Fatalf("standard after the probe: %+v", n)
	}
	if m := f.meta("system.node_auto_enabled", std.Node.ID.String()); m["fleet_enabled"] != nil {
		t.Fatalf("standard audit: %v", m)
	}

	// A fleet setup whose engine is not on the fleet range: a (stray)
	// success does not enable it.
	if enabled, err := f.svc.RecordProbe(f.ctx, wrong.Node.ID, ok); err != nil || enabled {
		t.Fatalf("wrong engine: %v %v", enabled, err)
	}
	if n, _ := f.svc.AdminGet(f.ctx, f.boss, wrong.Node.ID); n.AdminState != nodes.StateDisabled || n.FleetEnabled || !n.AutoEnable {
		t.Fatalf("wrong engine after the probe: %+v", n)
	}
	// Without auto_enable: nothing.
	if enabled, err := f.svc.RecordProbe(f.ctx, manual.Node.ID, ok); err != nil || enabled {
		t.Fatalf("manual: %v %v", enabled, err)
	}
	if n, _ := f.svc.AdminGet(f.ctx, f.boss, manual.Node.ID); n.AdminState != nodes.StateDisabled || n.FleetEnabled {
		t.Fatalf("manual after the probe: %+v", n)
	}
	if c := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'system.node_fleet_auto_enabled'`); c != 1 {
		t.Fatalf("%d fleet opt-ins", c)
	}
}

// TestFleetSetupOperatorCancels: an operator's explicit choice before the
// probe wins: enabling by hand, or saying "not in the fleet" (even though
// fleet_enabled is already false), cancels the pending enable and opt-in,
// audited; a standard node's pending enable is not touched by the fleet
// setting.
func TestFleetSetupOperatorCancels(t *testing.T) {
	f := newFixture(t)
	byState := f.setupFleet("fl-state", true)
	byFleet := f.setupFleet("fl-fleet", true)
	std := f.setup("de-1", true)
	for _, r := range []*nodes.SetupResult{byState, byFleet} {
		f.onlineWith(r, ipam.FleetIPv4)
	}
	f.online(std)

	n, err := f.svc.SetAdminState(f.ctx, f.boss, byState.Node.ID, nodes.StateEnabled, nil)
	if err != nil || n.AutoEnable || n.FleetEnabled || n.AdminState != nodes.StateEnabled {
		t.Fatalf("enable by hand: %+v %v", n, err)
	}
	if m := f.meta("admin.node_state_changed", byState.Node.ID.String()); m["auto_enable_cancelled"] != true {
		t.Fatalf("state audit: %v", m)
	}

	n, err = f.svc.SetFleetEnabled(f.ctx, f.boss, byFleet.Node.ID, false)
	if err != nil || n.AutoEnable || n.FleetEnabled || n.AdminState != nodes.StateDisabled {
		t.Fatalf("not in the fleet: %+v %v", n, err)
	}
	if m := f.meta("admin.node_fleet_changed", byFleet.Node.ID.String()); m["auto_enable_cancelled"] != true || m["from"] != false || m["to"] != false {
		t.Fatalf("fleet audit: %v", m)
	}
	// A repeat changes and audits nothing.
	if _, err := f.svc.SetFleetEnabled(f.ctx, f.boss, byFleet.Node.ID, false); err != nil {
		t.Fatal(err)
	}
	if c := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_fleet_changed' AND target_id = $1`, byFleet.Node.ID.String()); c != 1 {
		t.Fatalf("%d fleet audits", c)
	}

	ok := nodes.ProbeOutcome{StartedAt: time.Now(), OK: true, Stage: "done"}
	for _, r := range []*nodes.SetupResult{byState, byFleet} {
		if enabled, err := f.svc.RecordProbe(f.ctx, r.Node.ID, ok); err != nil || enabled {
			t.Fatalf("%s: %v %v", r.Node.Name, enabled, err)
		}
		if n, _ := f.svc.AdminGet(f.ctx, f.boss, r.Node.ID); n.FleetEnabled {
			t.Fatalf("%s opted in after the operator's choice", r.Node.Name)
		}
	}
	if c := f.count(`SELECT count(*) FROM audit_logs WHERE action LIKE 'system.node_%_enabled'`); c != 0 {
		t.Fatalf("%d automatic audits", c)
	}

	// Standard: the fleet setting leaves the pending enable alone.
	n, err = f.svc.SetFleetEnabled(f.ctx, f.boss, std.Node.ID, true)
	if err != nil || !n.AutoEnable || !n.FleetEnabled {
		t.Fatalf("standard: %+v %v", n, err)
	}
	if m := f.meta("admin.node_fleet_changed", std.Node.ID.String()); m["auto_enable_cancelled"] != nil {
		t.Fatalf("standard audit: %v", m)
	}
}
