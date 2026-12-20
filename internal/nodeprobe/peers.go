package nodeprobe

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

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

// SyncPeers is implemented by a PeerStore that knows which nodes sync by
// revision (ADR-0048). On such a node the probe peer reaches the node
// through the change log, not the mailbox: the prober waits until the
// engine's result marks it installed, and leaves a replaced peer's removal
// to the log. A PeerStore without it (tests) always uses the mailbox.
type SyncPeers interface {
	NodeSyncs(ctx context.Context, nodeID uuid.UUID) (bool, error)
	Installed(ctx context.Context, id uuid.UUID) (bool, error)
}

// DBPeers is the PostgreSQL PeerStore; it implements SyncPeers.
type DBPeers struct{ Pool *pgxpool.Pool }

// NodeSyncs implements SyncPeers.
func (d DBPeers) NodeSyncs(ctx context.Context, nodeID uuid.UUID) (bool, error) {
	return provisioning.NodeSyncs(ctx, d.Pool, nodeID)
}

// Installed implements SyncPeers.
func (d DBPeers) Installed(ctx context.Context, id uuid.UUID) (bool, error) {
	return provisioning.ProbePeerInstalled(ctx, d.Pool, id)
}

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
		// On a sync node ReplaceProbePeer logged the removal.
		if synced, err := p.nodeSyncs(ctx, t.NodeID); err != nil || !synced {
			p.removePeer(context.WithoutCancel(ctx), t.NodeID, old.ID)
		}
	}
	return Peer{ID: id, Key: key}, nil
}

// nodeSyncs reports whether the node syncs by revision (false when the
// store cannot tell).
func (p *Prober) nodeSyncs(ctx context.Context, nodeID uuid.UUID) (bool, error) {
	sp, ok := p.Peers.(SyncPeers)
	if !ok {
		return false, nil
	}
	synced, err := sp.NodeSyncs(ctx, nodeID)
	if err != nil {
		return false, fmt.Errorf("read the node's sync state: %w", err)
	}
	return synced, nil
}

// installPollInterval is how often the prober checks whether a sync node
// reported the probe peer installed.
const installPollInterval = 250 * time.Millisecond

// waitInstalled waits until the node's engine reported the probe peer
// installed (an apply result through revision sync), at most
// provisioning.CommandTimeout, as long as a mailbox command may take.
func (p *Prober) waitInstalled(ctx context.Context, id uuid.UUID) error {
	sp, ok := p.Peers.(SyncPeers)
	if !ok {
		return errors.New("the probe peer store cannot tell whether the peer is installed")
	}
	ctx, cancel := context.WithTimeout(ctx, provisioning.CommandTimeout)
	defer cancel()
	tick := time.NewTicker(installPollInterval)
	defer tick.Stop()
	for {
		ok, err := sp.Installed(ctx, id)
		if err != nil {
			return fmt.Errorf("read the probe peer: %w", err)
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the node did not report the probe peer installed within %s", provisioning.CommandTimeout)
		case <-tick.C:
		}
	}
}

func samePrefix(a, b *netip.Prefix) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
