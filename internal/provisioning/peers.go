package provisioning

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// PeerStatus is the state of a peer (docs/architecture/control-plane.md).
type PeerStatus string

// Peer statuses.
const (
	PeerProvisioning PeerStatus = "provisioning"
	PeerActive       PeerStatus = "active"
	PeerRevoking     PeerStatus = "revoking"
	PeerRevoked      PeerStatus = "revoked"
	PeerFailed       PeerStatus = "failed"
)

// Live reports whether a peer of this status counts as present on its node
// (it holds its address and the node's capacity).
func (s PeerStatus) Live() bool {
	return s == PeerProvisioning || s == PeerActive || s == PeerRevoking
}

// Peer revocation reasons, beyond the outbox reasons (device_revoked,
// key_rotated, subscription_suspended, subscription_ended,
// account_suspended, account_deleted).
const (
	// RevokeDisconnected is kept for peers revoked before ADR-0028: a
	// disconnect no longer removes the peer.
	RevokeDisconnected = "disconnected"
	RevokeMoved        = "moved"
	RevokeAdmin        = "admin"
	// RevokeIdle: neither a connect nor a handshake for the idle TTL, on a
	// node that could have reported one (vpn_idle_peer_sweep).
	RevokeIdle = "idle"
	// RevokeNodeDrained: a fleet installation whose node left the fleet
	// (drained or disabled; ADR-0048 Phase 3, migration 00051).
	RevokeNodeDrained = "node_drained"
	// RevokeFleetDisabled: a fleet installation removed because fleet mode
	// was turned off (VPN_FLEET_MODE=off, the rollback; migration 00051).
	RevokeFleetDisabled = "fleet_disabled"
)

// Peer scopes (vpn_peers.scope, migration 00051).
const (
	// ScopeSession is today's peer: at most one live per device, with an
	// address from the node's pool.
	ScopeSession = "session"
	// ScopeFleet is a fleet installation: one per device, fleet node and
	// engine, with the device's fleet address (ADR-0048 Phase 3).
	ScopeFleet = "fleet"
)

// Job kinds handled by this package.
const (
	KindProvisionPeer = "vpn.provision_peer"
	KindRevokePeer    = "vpn.revoke_peer"
)

// ErrPeerNotFound is returned for an unknown peer.
var ErrPeerNotFound = errors.New("provisioning: peer not found")

// Peer is one device key configured on one node.
type Peer struct {
	ID          uuid.UUID
	UserID      uuid.UUID
	DeviceID    uuid.UUID
	DeviceKeyID uuid.UUID
	NodeID      uuid.UUID
	// EngineID is the node's engine the peer lives on ("default" for an
	// Agent with one engine).
	EngineID string
	// Scope is ScopeSession (one live peer per device, per-node pool) or
	// ScopeFleet (one installation per device, fleet node and engine,
	// with the device's fleet address; ADR-0048 Phase 3).
	Scope string
	// PoolID is the per-node IPv4 pool of a session peer; nil for a fleet
	// installation, whose address comes from FleetPoolID.
	PoolID  *uuid.UUID
	Address netip.Prefix
	// PoolV6ID and AddressV6 are set on a dual-stack engine. PoolV6ID is
	// nil for a finished peer whose IPv6 pool was removed since, and for a
	// fleet installation (FleetPoolV6ID instead).
	PoolV6ID  *uuid.UUID
	AddressV6 *netip.Prefix
	// FleetPoolID and FleetPoolV6ID are the fleet pools of a fleet
	// installation's addresses (vpn_fleet_pools); nil for session peers.
	FleetPoolID   *uuid.UUID
	FleetPoolV6ID *uuid.UUID
	// NotAfter is when the node stops accepting the peer on its own
	// (Peer.not_after; for fleet installations the subscription's
	// ends_at). Nil: no local expiry.
	NotAfter          *time.Time
	Status            PeerStatus
	Generation        int64
	AppliedGeneration int64
	RevokeReason      *string
	LastError         *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ActivatedAt       *time.Time
	RevokeRequestedAt *time.Time
	RevokedAt         *time.Time
	// PublicKey is the client's public key (from device_keys).
	PublicKey []byte
}

const peerColumns = `p.id, p.user_id, p.device_id, p.device_key_id, p.node_id, p.engine_id, p.scope, p.pool_id, p.address,
	p.pool_v6_id, p.address_v6, p.fleet_pool_id, p.fleet_pool_v6_id, p.not_after, p.status,
	p.generation, p.applied_generation, p.revoke_reason, p.last_error, p.created_at, p.updated_at,
	p.activated_at, p.revoke_requested_at, p.revoked_at, k.public_key`

const peerFrom = ` FROM vpn_peers p JOIN device_keys k ON k.id = p.device_key_id`

// scanPeer scans a row selected with peerColumns and peerFrom.
func scanPeer(row pgx.Row) (*Peer, error) {
	var p Peer
	err := row.Scan(&p.ID, &p.UserID, &p.DeviceID, &p.DeviceKeyID, &p.NodeID, &p.EngineID, &p.Scope, &p.PoolID, &p.Address,
		&p.PoolV6ID, &p.AddressV6, &p.FleetPoolID, &p.FleetPoolV6ID, &p.NotAfter, &p.Status,
		&p.Generation, &p.AppliedGeneration, &p.RevokeReason, &p.LastError, &p.CreatedAt, &p.UpdatedAt,
		&p.ActivatedAt, &p.RevokeRequestedAt, &p.RevokedAt, &p.PublicKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPeerNotFound
	}
	return &p, err
}

// GetPeer reads a peer; forUpdate locks its row.
func GetPeer(ctx context.Context, db database.DBTX, id uuid.UUID, forUpdate bool) (*Peer, error) {
	q := `SELECT ` + peerColumns + peerFrom + ` WHERE p.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF p`
	}
	return scanPeer(db.QueryRow(ctx, q, id))
}

// LivePeerForDevice returns the device's provisioning or active peer.
func LivePeerForDevice(ctx context.Context, db database.DBTX, deviceID uuid.UUID, forUpdate bool) (*Peer, error) {
	q := `SELECT ` + peerColumns + peerFrom + ` WHERE p.device_id = $1 AND p.status IN ('provisioning', 'active')`
	if forUpdate {
		q += ` FOR UPDATE OF p`
	}
	return scanPeer(db.QueryRow(ctx, q, deviceID))
}

// PeerFilter narrows ListPeers. Zero values match everything.
type PeerFilter struct {
	UserID   uuid.UUID
	DeviceID uuid.UUID
	NodeID   uuid.UUID
	LiveOnly bool
	Limit    int
}

// MaxPeersListed bounds ListPeers.
const MaxPeersListed = 500

// ListPeers returns peers, newest first.
func ListPeers(ctx context.Context, db database.DBTX, f PeerFilter) ([]*Peer, error) {
	if f.Limit <= 0 || f.Limit > MaxPeersListed {
		f.Limit = MaxPeersListed
	}
	rows, err := db.Query(ctx, `SELECT `+peerColumns+peerFrom+`
		WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR p.user_id = $1)
		  AND ($2 = '00000000-0000-0000-0000-000000000000'::uuid OR p.device_id = $2)
		  AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR p.node_id = $3)
		  AND (NOT $4 OR p.status IN ('provisioning', 'active', 'revoking'))
		ORDER BY p.created_at DESC, p.id DESC LIMIT $5`, f.UserID, f.DeviceID, f.NodeID, f.LiveOnly, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Peer{}
	for rows.Next() {
		p, err := scanPeer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PeerEvent is one entry of a peer's history.
type PeerEvent struct {
	Event      string
	FromStatus *string
	ToStatus   string
	Generation int64
	Detail     *string
	CreatedAt  time.Time
}

// PeerEvents returns a peer's history, oldest first (at most 200 entries).
func PeerEvents(ctx context.Context, db database.DBTX, peerID uuid.UUID) ([]PeerEvent, error) {
	rows, err := db.Query(ctx, `SELECT event, from_status, to_status, generation, detail, created_at
		FROM vpn_peer_events WHERE peer_id = $1 ORDER BY id LIMIT 200`, peerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PeerEvent{}
	for rows.Next() {
		var e PeerEvent
		if err := rows.Scan(&e.Event, &e.FromStatus, &e.ToStatus, &e.Generation, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func recordEvent(ctx context.Context, db database.DBTX, peerID uuid.UUID, event string, from *PeerStatus, to PeerStatus, gen int64, detail string) error {
	var fromS, det *string
	if from != nil {
		s := string(*from)
		fromS = &s
	}
	if detail != "" {
		detail = truncateUTF8(detail, maxDetail)
		det = &detail
	}
	_, err := db.Exec(ctx, `INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation, detail)
		VALUES ($1, $2, $3, $4, $5, $6)`, peerID, event, fromS, string(to), gen, det)
	return err
}

func peerJobKey(peerID uuid.UUID, gen int64) string {
	return fmt.Sprintf("peer:%s:gen:%d", peerID, gen)
}

type peerJob struct {
	PeerID     uuid.UUID `json:"peer_id"`
	Generation int64     `json:"generation"`
}

// EnqueueProvisionPeer queues the EnsurePeer job for a peer generation.
func EnqueueProvisionPeer(ctx context.Context, db database.DBTX, peerID uuid.UUID, gen int64) error {
	_, err := queue.Enqueue(ctx, db, queue.EnqueueParams{
		Kind: KindProvisionPeer, Queue: Queue, Payload: peerJob{peerID, gen},
		Priority: 40, MaxAttempts: 30, Timeout: 2 * time.Minute, IdempotencyKey: peerJobKey(peerID, gen),
	})
	return err
}

// EnqueueRevokePeer queues the RevokePeer job for a peer generation.
func EnqueueRevokePeer(ctx context.Context, db database.DBTX, peerID uuid.UUID, gen int64) error {
	_, err := queue.Enqueue(ctx, db, queue.EnqueueParams{
		Kind: KindRevokePeer, Queue: Queue, Payload: peerJob{peerID, gen},
		Priority: 50, MaxAttempts: 100, Timeout: 2 * time.Minute, IdempotencyKey: peerJobKey(peerID, gen),
	})
	return err
}

// NewPeer describes a peer to create.
type NewPeer struct {
	UserID      uuid.UUID
	DeviceID    uuid.UUID
	DeviceKeyID uuid.UUID
	NodeID      uuid.UUID
	// EngineID defaults to "default".
	EngineID string
	PoolID   uuid.UUID
	Address  netip.Prefix
	// PoolV6ID and AddressV6 are set together on a dual-stack engine.
	PoolV6ID  *uuid.UUID
	AddressV6 *netip.Prefix
}

// AllowedIPs are the peer's tunnel addresses in the order the Agent
// applies them: IPv4, then IPv6 (gate 8: 3x-ui keeps the order).
func (p *Peer) AllowedIPs() []string {
	out := []string{p.Address.String()}
	if p.AddressV6 != nil {
		out = append(out, p.AddressV6.String())
	}
	return out
}

// CreatePeer inserts a peer in state provisioning and queues its
// provisioning, in tx. On a node that syncs by revision it also records the
// upsert in the change log (changes.go). The caller has locked the node
// (scheduler.Lock) and allocated the address (ipam.Allocate) in the same
// transaction.
func CreatePeer(ctx context.Context, tx pgx.Tx, n NewPeer) (*Peer, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	if n.EngineID == "" {
		n.EngineID = "default"
	}
	if (n.PoolV6ID == nil) != (n.AddressV6 == nil) {
		return nil, errors.New("provisioning: an IPv6 address needs its pool")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vpn_peers (id, user_id, device_id, device_key_id, node_id, engine_id, pool_id, address, pool_v6_id, address_v6)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, n.UserID, n.DeviceID, n.DeviceKeyID, n.NodeID, n.EngineID, n.PoolID, n.Address, n.PoolV6ID, n.AddressV6); err != nil {
		return nil, err
	}
	if err := recordEvent(ctx, tx, id, "requested", nil, PeerProvisioning, 1, ""); err != nil {
		return nil, err
	}
	if err := EnqueueProvisionPeer(ctx, tx, id, 1); err != nil {
		return nil, err
	}
	if err := writeChange(ctx, tx, n.NodeID, id, 1, ChangeUpsert, PriorityNormal); err != nil {
		return nil, err
	}
	return GetPeer(ctx, tx, id, false)
}

// RequestRevoke moves a provisioning or active peer to revoking with a new
// generation and queues its removal, in tx. On a node that syncs by
// revision it also records the removal in the change log, with the
// priority of the reason (RevokePriority). It reports false, and changes
// nothing, if the peer was not live (already revoking, revoked or failed).
func RequestRevoke(ctx context.Context, tx pgx.Tx, peerID uuid.UUID, reason string) (bool, error) {
	var from PeerStatus
	var gen int64
	var nodeID uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE vpn_peers p SET status = 'revoking', generation = p.generation + 1, revoke_requested_at = now(), revoke_reason = $2
		FROM (SELECT id, status FROM vpn_peers WHERE id = $1 FOR UPDATE) old
		WHERE p.id = old.id AND old.status IN ('provisioning', 'active')
		RETURNING old.status, p.generation, p.node_id`, peerID, reason).Scan(&from, &gen, &nodeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := recordEvent(ctx, tx, peerID, "revoke_requested", &from, PeerRevoking, gen, reason); err != nil {
		return false, err
	}
	if err := writeChange(ctx, tx, nodeID, peerID, gen, ChangeRemove, RevokePriority(reason)); err != nil {
		return false, err
	}
	return true, EnqueueRevokePeer(ctx, tx, peerID, gen)
}

// maxDetail bounds stored error and event details (database CHECKs).
const maxDetail = 500

// truncateUTF8 cuts s to at most n bytes without splitting a character.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
