package nodeprobe

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/netip"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// SealerFor returns the sealer of probe peer keys for the server secret
// (AUTH_TOTP_ENCRYPTION_KEY; devices.ProbeKeys).
func SealerFor(secret []byte) (*devices.KeySealer, error) {
	return devices.NewProbeKeySealer(secret)
}

// PeerStore keeps the permanent probe peers (provisioning, vpn_probe_peers).
type PeerStore interface {
	Get(ctx context.Context, nodeID uuid.UUID, engineID string) (*provisioning.ProbePeer, error)
	// Replace stores p and returns the peer it replaced, if any.
	Replace(ctx context.Context, p *provisioning.ProbePeer) (*provisioning.ProbePeer, error)
	MarkInstalled(ctx context.Context, id uuid.UUID) error
}

// DBPeers is the PostgreSQL PeerStore.
type DBPeers struct{ Pool *pgxpool.Pool }

// Get implements PeerStore.
func (d DBPeers) Get(ctx context.Context, nodeID uuid.UUID, engineID string) (*provisioning.ProbePeer, error) {
	return provisioning.GetProbePeer(ctx, d.Pool, nodeID, engineID)
}

// Replace implements PeerStore.
func (d DBPeers) Replace(ctx context.Context, p *provisioning.ProbePeer) (*provisioning.ProbePeer, error) {
	return provisioning.ReplaceProbePeer(ctx, d.Pool, p)
}

// MarkInstalled implements PeerStore.
func (d DBPeers) MarkInstalled(ctx context.Context, id uuid.UUID) error {
	return provisioning.MarkProbePeerInstalled(ctx, d.Pool, id)
}

// peerFor returns the node's probe peer for the target's engine, making one
// when the node has none, or none for its current pools (the pool changed),
// or one whose key no longer opens (AUTH_TOTP_ENCRYPTION_KEY was replaced
// without the rotation command). A replaced peer is removed from the node.
func (p *Prober) peerFor(ctx context.Context, t *nodes.ProbeTarget) (Peer, error) {
	addr := netip.PrefixFrom(ipam.ProbeAddress(t.Pool4), 32)
	var addr6 *netip.Prefix
	if t.Pool6.IsValid() {
		a := netip.PrefixFrom(ipam.ProbeAddress(t.Pool6), 128)
		addr6 = &a
	}
	cur, err := p.Peers.Get(ctx, t.NodeID, nodes.DefaultEngineID)
	if err != nil {
		return Peer{}, fmt.Errorf("read the probe peer: %w", err)
	}
	if cur != nil && cur.Address == addr && samePrefix(cur.AddressV6, addr6) {
		raw, err := p.Keys.Open(cur.ID, cur.PrivateKeySealed)
		if err == nil {
			key, err := ecdh.X25519().NewPrivateKey(raw)
			if err == nil {
				return Peer{ID: cur.ID, Key: key}, nil
			}
		}
		if p.Log != nil {
			p.Log.WarnContext(ctx, "the probe peer's key does not open; replacing the peer",
				slog.String("node_id", t.NodeID.String()), slog.String("peer_id", cur.ID.String()))
		}
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Peer{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Peer{}, err
	}
	sealed, err := p.Keys.Seal(id, key.Bytes())
	if err != nil {
		return Peer{}, err
	}
	old, err := p.Peers.Replace(ctx, &provisioning.ProbePeer{ID: id, NodeID: t.NodeID, EngineID: nodes.DefaultEngineID,
		PublicKey: key.PublicKey().Bytes(), PrivateKeySealed: sealed, Address: addr, AddressV6: addr6})
	if err != nil {
		return Peer{}, fmt.Errorf("store the probe peer: %w", err)
	}
	if old != nil {
		p.removePeer(context.WithoutCancel(ctx), t.NodeID, old.ID)
	}
	return Peer{ID: id, Key: key}, nil
}

func samePrefix(a, b *netip.Prefix) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
