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
)

var validReasons = map[string]bool{
	ReasonDeviceRevoked: true, ReasonKeyRotated: true, ReasonSubscriptionSuspended: true,
	ReasonSubscriptionEnded: true, ReasonAccountSuspended: true, ReasonAccountDeleted: true,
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
	if r.RequestedAt.IsZero() {
		r.RequestedAt = time.Now().UTC().Truncate(time.Microsecond)
	}
	if err := r.validate(); err != nil {
		return err
	}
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
	ReconcileNodeRecovered  = "node_recovered"
	ReconcileNodeReEnrolled = "node_re_enrolled"
)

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
	if r.NodeID == uuid.Nil {
		return fmt.Errorf("%w: nil node id", ErrInvalidRevocation)
	}
	if r.Reason != ReconcileNodeRecovered && r.Reason != ReconcileNodeReEnrolled {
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
		IdempotencyKey: fmt.Sprintf("%s:%s:%d", r.NodeID, r.Reason, r.RequestedAt.UnixMicro()),
	})
	return err
}
