package nodes_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// nodeRows counts the rows of every table that refers to the node.
func (f *fixture) nodeRows(id uuid.UUID) map[string]int {
	f.t.Helper()
	out := map[string]int{}
	for _, table := range []string{"vpn_node_status", "vpn_node_enrolment_tokens", "vpn_node_certificates",
		"vpn_node_heartbeats", "vpn_node_engines", "ip_pools", "agent_commands", "vpn_managed_engines", "vpn_peers"} {
		out[table] = f.count(`SELECT count(*) FROM `+table+` WHERE node_id = $1`, id)
	}
	out["vpn_nodes"] = f.count(`SELECT count(*) FROM vpn_nodes WHERE id = $1`, id)
	return out
}

func (f *fixture) gone(id uuid.UUID) {
	f.t.Helper()
	for table, n := range f.nodeRows(id) {
		if n != 0 {
			f.t.Errorf("%s still has %d row(s) of the deleted node", table, n)
		}
	}
	if _, err := f.svc.AdminGet(f.ctx, f.boss, id); !errors.Is(err, nodes.ErrNotFound) {
		f.t.Errorf("get after delete: %v", err)
	}
}

func TestDeleteNeverEnrolledNode(t *testing.T) {
	f := newFixture(t)
	// A setup that was never run on a server: node, pool, live setup token.
	r := f.setup("abandoned", true)
	before := f.nodeRows(r.Node.ID)
	if before["ip_pools"] == 0 || before["vpn_node_enrolment_tokens"] == 0 {
		t.Fatalf("fixture: %v", before)
	}

	if err := f.svc.Delete(f.ctx, f.support, r.Node.ID); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support: %v", err)
	}
	writeOnly := &authctx.Principal{UserID: f.boss.UserID, Permissions: []authctx.Permission{nodes.PermWrite, nodes.PermRead}}
	if err := f.svc.Delete(f.ctx, writeOnly, r.Node.ID); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("without nodes:enrol: %v", err)
	}
	if err := f.svc.Delete(f.ctx, f.boss, uuid.New()); !errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}

	if err := f.svc.Delete(f.ctx, f.boss, r.Node.ID); err != nil {
		t.Fatal(err)
	}
	f.gone(r.Node.ID)
	// The setup token died with the node.
	if _, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: r.Token.Token, CSR: csr(t, newKey(t)), AgentVersion: "1.2.0"}); !errors.Is(err, nodes.ErrInvalidToken) {
		t.Fatalf("enrolment with the deleted node's token: %v", err)
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_deleted' AND target_id = $1 AND actor_id = $2
		AND metadata->>'name' = 'abandoned' AND metadata->>'enrolment_status' = 'pending'
		AND metadata->>'decommissioned' = 'false' AND metadata->>'certificates_deleted' = '0'`,
		r.Node.ID.String(), f.boss.UserID) != 1 {
		t.Error("audit entry")
	}
	if v := metric(t, f.reg, "routevpn_node_events_total", map[string]string{"event": "deleted"}); v != 1 {
		t.Errorf("deleted events = %v", v)
	}
	if err := f.svc.Delete(f.ctx, f.boss, r.Node.ID); !errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDeleteEnrolledNodeAfterDecommissioning(t *testing.T) {
	f := newFixture(t)
	// A test node: set up, enrolled, reporting, with an open stream, but no
	// customer ever connected.
	r := f.setup("test-node", false)
	f.online(r)
	before := f.nodeRows(r.Node.ID)
	if before["vpn_node_certificates"] == 0 || before["vpn_node_heartbeats"] == 0 || before["vpn_node_engines"] == 0 {
		t.Fatalf("fixture: %v", before)
	}

	if err := f.svc.Delete(f.ctx, f.boss, r.Node.ID); !errors.Is(err, nodes.ErrNotRetired) {
		t.Fatalf("enrolled node: %v", err)
	}
	if _, err := f.svc.Decommission(f.ctx, f.boss, r.Node.ID, "test node"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(f.ctx, f.boss, r.Node.ID); err != nil {
		t.Fatal(err)
	}
	f.gone(r.Node.ID)
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_deleted' AND target_id = $1
		AND metadata->>'enrolment_status' = 'enrolled' AND metadata->>'decommissioned' = 'true'
		AND metadata->>'certificates_deleted' = '1' AND (metadata->>'heartbeats_deleted')::int >= 1`, r.Node.ID.String()) != 1 {
		t.Error("audit entry")
	}
	// The node's earlier audit entries stay.
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_decommissioned' AND target_id = $1`, r.Node.ID.String()) != 1 {
		t.Error("the decommissioning was not kept in the audit log")
	}
}

func TestDeleteRefusesNodesWithCustomers(t *testing.T) {
	f := newFixture(t)
	n := f.node("served")
	f.enrol(n.ID)
	f.peerOn(n.ID, "revoked", 2)
	if _, err := f.svc.Decommission(f.ctx, f.boss, n.ID, "gone"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(f.ctx, f.boss, n.ID); !errors.Is(err, nodes.ErrHasHistory) {
		t.Fatalf("decommissioned node with a peer: %v", err)
	}
	// Even a node that never enrolled is kept once a peer refers to it.
	pending := f.node("pending")
	f.peerOn(pending.ID, "revoked", 3)
	if err := f.svc.Delete(f.ctx, f.boss, pending.ID); !errors.Is(err, nodes.ErrHasHistory) {
		t.Fatalf("pending node with a peer: %v", err)
	}
	for _, id := range []uuid.UUID{n.ID, pending.ID} {
		if f.count(`SELECT count(*) FROM vpn_nodes WHERE id = $1`, id) != 1 {
			t.Errorf("node %s was deleted", id)
		}
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_deleted'`) != 0 {
		t.Error("a refused delete was audited")
	}
}

// TestDeleteRacesEnrolment runs a delete against the enrolment of the same
// never-enrolled node: exactly one wins, and an enrolled node is never
// deleted.
func TestDeleteRacesEnrolment(t *testing.T) {
	f := newFixture(t)
	for i := range 8 {
		n := f.node("race-" + string(rune('a'+i)))
		tok := f.token(n.ID)
		var wg sync.WaitGroup
		var delErr, regErr error
		wg.Go(func() { delErr = f.svc.Delete(f.ctx, f.boss, n.ID) })
		wg.Go(func() {
			_, regErr = f.svc.Register(f.ctx, nodes.RegisterInput{Token: tok, CSR: csr(t, newKey(t)), AgentVersion: "1.2.0"})
		})
		wg.Wait()
		switch {
		case delErr == nil && errors.Is(regErr, nodes.ErrInvalidToken):
			f.gone(n.ID)
		case regErr == nil && errors.Is(delErr, nodes.ErrNotRetired):
			if f.count(`SELECT count(*) FROM vpn_node_certificates WHERE node_id = $1`, n.ID) != 1 {
				t.Errorf("round %d: enrolled node lost its certificate", i)
			}
		default:
			t.Fatalf("round %d: delete %v, enrolment %v", i, delErr, regErr)
		}
	}
}
