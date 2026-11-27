package provisioning

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// Queue is the job queue for provisioning work. No worker consumes it until
// Phase 5 adds the handlers; jobs wait there durably (WORKER_QUEUES defaults
// to "default", and a worker never claims a kind it has no handler for).
const Queue = "provisioning"

// KindRevokePeers removes the VPN peers of a user, a device or a device key
// from every node.
const KindRevokePeers = "vpn.revoke_peers"

// Revocation reasons.
const (
	ReasonDeviceRevoked         = "device_revoked"
	ReasonKeyRotated            = "key_rotated"
	ReasonSubscriptionSuspended = "subscription_suspended"
	ReasonSubscriptionEnded     = "subscription_ended"
	ReasonAccountSuspended      = "account_suspended"
	ReasonAccountDeleted        = "account_deleted"
	// ReasonBandwidthExceeded: the subscription term reached its limit.
	ReasonBandwidthExceeded = "bandwidth_exceeded"
)

var validReasons = map[string]bool{
	ReasonDeviceRevoked: true, ReasonKeyRotated: true, ReasonSubscriptionSuspended: true,
	ReasonSubscriptionEnded: true, ReasonAccountSuspended: true, ReasonAccountDeleted: true,
	ReasonBandwidthExceeded: true,
}

// RevokePeers is the payload of a vpn.revoke_peers job. Exactly one target
// is set. The Phase 5 handler revokes every peer of the target; it must be a
// no-op for targets without peers (everything enqueued before Phase 5).
type RevokePeers struct {
	UserID      *uuid.UUID `json:"user_id,omitempty"`
	DeviceID    *uuid.UUID `json:"device_id,omitempty"`
	DeviceKeyID *uuid.UUID `json:"device_key_id,omitempty"`
	Reason      string     `json:"reason"`
	// RequestedAt orders revocations against later provisioning (Phase 5
	// compares it with peer creation times).
	RequestedAt time.Time `json:"requested_at"`
}

// ErrInvalidRevocation reports a malformed outbox request (revocation or
// reconciliation).
var ErrInvalidRevocation = errors.New("provisioning: invalid revocation request")

func (r RevokePeers) validate() error {
	n := 0
	for _, id := range []*uuid.UUID{r.UserID, r.DeviceID, r.DeviceKeyID} {
		if id != nil {
			if *id == uuid.Nil {
				return fmt.Errorf("%w: nil target id", ErrInvalidRevocation)
			}
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%w: exactly one target is required", ErrInvalidRevocation)
	}
	if !validReasons[r.Reason] {
		return fmt.Errorf("%w: unknown reason %q", ErrInvalidRevocation, r.Reason)
	}
	return nil
}

// EnqueueRevokePeers adds a revocation job in db's transaction, so the job
// exists if and only if the change that requires it commits.
func EnqueueRevokePeers(ctx context.Context, db database.DBTX, r RevokePeers) error {
	if err := r.validate(); err != nil {
		return err
	}
	if r.RequestedAt.IsZero() {
		// The database clock: the handler compares it with peers'
		// created_at, which is database time too.
		if err := db.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&r.RequestedAt); err != nil {
			return err
		}
	}
	r.RequestedAt = r.RequestedAt.UTC().Truncate(time.Microsecond)
	_, err := queue.Enqueue(ctx, db, queue.EnqueueParams{
		Kind:        KindRevokePeers,
		Queue:       Queue,
		Payload:     r,
		Priority:    50, // revocation beats provisioning
		MaxAttempts: 100,
		Timeout:     2 * time.Minute,
	})
	return err
}

// KindReconcileNode compares the peers configured on a node with the
// database and repairs drift in both directions (Phase 5 handler).
const KindReconcileNode = "vpn.reconcile_node"

// Reconciliation reasons.
const (
	ReconcileNodeRecovered       = "node_recovered"
	ReconcileNodeReEnrolled      = "node_re_enrolled"
	ReconcileNodePeriodic        = "periodic"
	ReconcileNodeEngineRestarted = "engine_restarted"
	ReconcileNodePeerDrift       = "peer_drift"
	ReconcileNodeAdmin           = "admin"
	// ReconcileNodeSuperseded follows a reconciliation whose snapshot
	// changed while the Agent applied it.
	ReconcileNodeSuperseded = "snapshot_superseded"
	// ReconcileNodeAgentConnected runs whenever an Agent opens its stream.
	ReconcileNodeAgentConnected = "agent_connected"
)

var validReconcileReasons = map[string]bool{
	ReconcileNodeRecovered: true, ReconcileNodeReEnrolled: true, ReconcileNodePeriodic: true,
	ReconcileNodeEngineRestarted: true, ReconcileNodePeerDrift: true, ReconcileNodeAdmin: true,
	ReconcileNodeSuperseded: true, ReconcileNodeAgentConnected: true,
}

// ReconcileNode is the payload of a vpn.reconcile_node job.
type ReconcileNode struct {
	NodeID      uuid.UUID `json:"node_id"`
	Reason      string    `json:"reason"`
	RequestedAt time.Time `json:"requested_at"`
}

// EnqueueReconcileNode adds a reconciliation job in db's transaction. Jobs
// for the same node and reason requested at the same instant are
// deduplicated.
func EnqueueReconcileNode(ctx context.Context, db database.DBTX, r ReconcileNode) error {
	return enqueueReconcileNode(ctx, db, r, time.Time{})
}

// EnqueueReconcileNodeDebounced queues a reconciliation at the end of the
// current window (database clock, like the queue's run_at). Requests in one
// window share one job, and that job runs after all of them, so no request
// is lost to deduplication.
func EnqueueReconcileNodeDebounced(ctx context.Context, db database.DBTX, nodeID uuid.UUID, reason string, window time.Duration) error {
	var now time.Time
	if err := db.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	at := now.UTC().Truncate(window).Add(window)
	return enqueueReconcileNode(ctx, db, ReconcileNode{NodeID: nodeID, Reason: reason, RequestedAt: at}, at)
}

func enqueueReconcileNode(ctx context.Context, db database.DBTX, r ReconcileNode, runAt time.Time) error {
	if r.NodeID == uuid.Nil {
		return fmt.Errorf("%w: nil node id", ErrInvalidRevocation)
	}
	if !validReconcileReasons[r.Reason] {
		return fmt.Errorf("%w: unknown reconcile reason %q", ErrInvalidRevocation, r.Reason)
	}
	if r.RequestedAt.IsZero() {
		r.RequestedAt = time.Now().UTC()
	}
	r.RequestedAt = r.RequestedAt.UTC().Truncate(time.Microsecond)
	_, err := queue.Enqueue(ctx, db, queue.EnqueueParams{
		Kind:           KindReconcileNode,
		Queue:          Queue,
		Payload:        r,
		Priority:       20,
		MaxAttempts:    50,
		Timeout:        5 * time.Minute,
		RunAt:          runAt,
		IdempotencyKey: fmt.Sprintf("%s:%s:%d", r.NodeID, r.Reason, r.RequestedAt.UnixMicro()),
	})
	return err
}
