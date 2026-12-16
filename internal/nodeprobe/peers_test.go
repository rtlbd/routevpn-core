package nodeprobe

import (
	"bytes"
	"context"
	"net/netip"
	"sync"
	"testing"

	"github.com/google/uuid"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// memPeers is an in-memory PeerStore.
type memPeers struct {
	mu        sync.Mutex
	rows      map[uuid.UUID]*provisioning.ProbePeer // by node
	installed []uuid.UUID
}

func (m *memPeers) Get(_ context.Context, nodeID uuid.UUID, engineID string) (*provisioning.ProbePeer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.rows[nodeID]
	if p == nil || p.EngineID != engineID {
		return nil, nil
	}
	c := *p
	return &c, nil
}

func (m *memPeers) Replace(_ context.Context, p *provisioning.ProbePeer) (*provisioning.ProbePeer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.rows[p.NodeID]
	c := *p
	m.rows[p.NodeID] = &c
	return old, nil
}

func (m *memPeers) MarkInstalled(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.installed = append(m.installed, id)
	return nil
}

// recorder answers every command with OK and records the revocations.
type recorder struct {
	mu      sync.Mutex
	revoked []string
}

func (r *recorder) Execute(_ context.Context, _ uuid.UUID, _ string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := msg.GetCommand().(*agentv1.ConnectResponse_RevokePeer); ok {
		r.revoked = append(r.revoked, c.RevokePeer.GetPeerId())
	}
	return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_OK}, nil
}

func TestPeerForKeepsOnePeerPerNode(t *testing.T) {
	ctx := t.Context()
	keys, err := SealerFor(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store := &memPeers{rows: map[uuid.UUID]*provisioning.ProbePeer{}}
	cmds := &recorder{}
	p := &Prober{Commands: cmds, Peers: store, Keys: keys}
	target := &nodes.ProbeTarget{NodeID: uuid.New(), Pool4: netip.MustParsePrefix("10.64.0.0/16")}

	first, err := p.peerFor(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	row := store.rows[target.NodeID]
	if row == nil || row.ID != first.ID || row.Address != netip.MustParsePrefix("10.64.255.254/32") || row.AddressV6 != nil ||
		!bytes.Equal(row.PublicKey, first.Key.PublicKey().Bytes()) || row.EngineID != nodes.DefaultEngineID {
		t.Fatalf("stored peer %+v for %v", row, first.ID)
	}
	if bytes.Contains(row.PrivateKeySealed, first.Key.Bytes()) {
		t.Fatal("the private key is stored in clear")
	}

	// The same node again: the same peer and key, nothing replaced.
	again, err := p.peerFor(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || !bytes.Equal(again.Key.Bytes(), first.Key.Bytes()) || len(cmds.revoked) != 0 {
		t.Fatalf("second call: %v (first %v), revoked %v", again.ID, first.ID, cmds.revoked)
	}

	// The pool changed (now dual stack): a new peer for the new addresses;
	// the old one is removed from the node.
	target.Pool6 = netip.MustParsePrefix("fd00:64::/64")
	moved, err := p.peerFor(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	row = store.rows[target.NodeID]
	if moved.ID == first.ID || row.ID != moved.ID || row.AddressV6 == nil ||
		*row.AddressV6 != netip.MustParsePrefix("fd00:64::ffff:ffff:ffff:ffff/128") {
		t.Fatalf("after the pool change: %+v", row)
	}
	if len(cmds.revoked) != 1 || cmds.revoked[0] != first.ID.String() {
		t.Fatalf("the replaced peer was not removed: %v", cmds.revoked)
	}

	// A key that no longer opens (the server secret was replaced without
	// the rotation command): replaced too.
	other, err := SealerFor(bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	p.Keys = other
	fresh, err := p.peerFor(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == moved.ID || len(cmds.revoked) != 2 {
		t.Fatalf("an unreadable key was not replaced: %v, revoked %v", fresh.ID, cmds.revoked)
	}
}
