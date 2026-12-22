package nodes_test

import (
	"errors"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/nodes"
)

// TestNameReuseAfterDecommission: a node customers used cannot be
// deleted, only decommissioned, and keeps its name; a name is unique among
// the nodes that are not decommissioned (migrations 00067, 00068), so a
// new node takes a decommissioned node's name by POST /admin/nodes, by the
// one-command setup or by a rename, while two active nodes never share
// one (ErrNameTaken).
func TestNameReuseAfterDecommission(t *testing.T) {
	f := newFixture(t)
	old := f.node("in-mum-1")
	f.peerOn(old.ID, "revoked", 2)
	if _, err := f.svc.Decommission(f.ctx, f.boss, old.ID, "replaced"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(f.ctx, f.boss, old.ID); !errors.Is(err, nodes.ErrHasHistory) {
		t.Fatalf("delete a used node: %v", err)
	}

	// POST /admin/nodes with the name; the decommissioned node keeps it.
	again := f.node("in-mum-1")
	if again.ID == old.ID {
		t.Fatal("the same node came back")
	}
	if n, err := f.svc.AdminGet(f.ctx, f.boss, old.ID); err != nil || n.Name != "in-mum-1" || n.DecommissionedAt == nil {
		t.Fatalf("decommissioned node: %+v %v", n, err)
	}
	// Two active nodes never share a name.
	if _, err := f.svc.Create(f.ctx, f.boss, fields("in-mum-1")); !errors.Is(err, nodes.ErrNameTaken) {
		t.Fatalf("second active node: %v", err)
	}
	other := f.node("in-del-1")
	if _, err := f.svc.Update(f.ctx, f.boss, other.ID, nodes.Fields{Name: ptr("in-mum-1")}); !errors.Is(err, nodes.ErrNameTaken) {
		t.Fatalf("rename onto an active node: %v", err)
	}
	if _, err := f.svc.Setup(f.ctx, f.boss, setupFields("in-mum-1"), nodes.SetupOptions{Supernet: supernet}); !errors.Is(err, nodes.ErrNameTaken) {
		t.Fatalf("setup onto an active node: %v", err)
	}

	// The one-command setup and a rename take a decommissioned node's name.
	if _, err := f.svc.Decommission(f.ctx, f.boss, again.ID, "replaced again"); err != nil {
		t.Fatal(err)
	}
	if r := f.setup("in-mum-1", false); r.Node.Name != "in-mum-1" || r.Node.ID == again.ID {
		t.Fatalf("setup: %+v", r.Node)
	}
	gone := f.node("sg-9")
	f.peerOn(gone.ID, "revoked", 3)
	if _, err := f.svc.Decommission(f.ctx, f.boss, gone.ID, "replaced"); err != nil {
		t.Fatal(err)
	}
	if up, err := f.svc.Update(f.ctx, f.boss, other.ID, nodes.Fields{Name: ptr("sg-9")}); err != nil || up.Name != "sg-9" {
		t.Fatalf("rename onto a decommissioned node's name: %+v %v", up, err)
	}
	var n int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM vpn_nodes WHERE name = 'in-mum-1'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("%d nodes named in-mum-1: %v", n, err)
	}
}
