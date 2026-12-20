package nodes

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// Decommission retires a node for good (docs/modules/nodes.md#decommissioning).
// The row is kept: peers, sessions, the usage ledger and the audit log refer
// to it. In one transaction, under the node's row lock, it:
//
//   - marks the node decommissioned and disabled (no scheduler, probe,
//     enrolment or state change will touch it again, and the default node
//     list leaves it out);
//   - marks every live peer of the node revoked, because the node's Agent
//     will never confirm a removal again (provisioning.RetireNodePeers);
//     their devices get a peer on another node on their next connect, as
//     after any revocation;
//   - revokes the node's active certificates (reason decommissioned) and its
//     unused enrolment tokens, so the node gateway refuses the Agent from
//     its next call on (open streams are closed within 20 s);
//   - clears the node's stream marker and expires its undelivered commands,
//     so no worker waits on, or gateway sends to, the node;
//   - deletes the node's revision sync row (ADR-0048), if it has one;
//   - records the audit entry admin.node_decommissioned.
//
// Lock order: the node's revision sync row (FOR UPDATE, if it has one),
// the node's live peers in ID order, the node row, its token and
// certificate rows, peers created meanwhile, its status row, the audit
// log. The sync row comes first (ADR-0048 Phase 3D): creators of fleet
// installations hold it FOR KEY SHARE while they insert
// (provisioning.LockNodeSyncShared), so taking it first waits for them and
// makes every later one find the node gone; the peers locked next then
// include every installation they made. Nothing that holds a peer of the
// node waits for its sync row: change-row writers read it without a lock.
//
// Only a node that is not enabled (disabled, maintenance or draining) can be
// decommissioned: an operator takes it out of service first. The reason is
// required. Decommissioning a decommissioned node changes nothing and
// returns it. It needs nodes:write and nodes:enrol (it revokes the node's
// credentials).
func (s *Service) Decommission(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Node, error) {
	if !actor.Has(PermWrite) || !actor.Has(PermEnrol) {
		return nil, ErrForbidden
	}
	r, err := validReason(&reason)
	if err != nil {
		return nil, err
	}
	if r == nil {
		var fe fieldErrors
		fe.add("reason", "is required")
		return nil, fe.err()
	}
	var out *Node
	var peers provisioning.RetiredPeers
	changed := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Lock order: the sync row, the node's live peers (ID order), then
		// the node row. Connect locks a device's peer before the node row;
		// the opposite
		// order here could deadlock with it. The unlocked read first answers
		// the common refusals without taking any peer lock.
		cur, err := get(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if done, err := decommissionable(cur); done || err != nil {
			if err != nil {
				return err
			}
			out = cur
			return attachSync(ctx, tx, out)
		}
		if err := provisioning.LockNodeSync(ctx, tx, id); err != nil {
			return err
		}
		if err := provisioning.LockNodePeers(ctx, tx, id); err != nil {
			return err
		}
		// Again under the lock: the state may have changed meanwhile.
		if cur, err = get(ctx, tx, id, true); err != nil {
			return err
		}
		if done, err := decommissionable(cur); done || err != nil {
			if err != nil {
				return err
			}
			out = cur
			return attachSync(ctx, tx, out)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE vpn_nodes SET decommissioned_at = now(), decommissioned_by = $2, decommission_reason = $3,
			       admin_state = 'disabled', admin_state_reason = $3,
			       admin_state_changed_at = CASE WHEN admin_state = 'disabled' THEN admin_state_changed_at ELSE now() END,
			       auto_enable = false
			WHERE id = $1`, id, actor.UserID, *r); err != nil {
			return err
		}
		// Credentials (lock order: node row, then token and certificate rows).
		tokens, err := tx.Exec(ctx, `UPDATE vpn_node_enrolment_tokens SET revoked_at = now()
			WHERE node_id = $1 AND used_at IS NULL AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		certs, err := tx.Exec(ctx, `UPDATE vpn_node_certificates SET revoked_at = now(), revoked_reason = 'decommissioned', revoked_by = $2
			WHERE node_id = $1 AND revoked_at IS NULL`, id, actor.UserID)
		if err != nil {
			return err
		}
		// Peers (already locked, plus any created before the node lock),
		// then the status row.
		if peers, err = provisioning.RetireNodePeers(ctx, tx, id); err != nil {
			return err
		}
		commands, err := provisioning.ExpireNodeCommands(ctx, tx, id)
		if err != nil {
			return err
		}
		// A node that synced by revision stops: its pending removals were
		// just logged and will never be sent (the Agent removes every peer
		// once the gateway refuses its certificate, ADR-0048 item 7), so
		// they must not keep the change log from being pruned.
		if err := provisioning.DropNodeSync(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = NULL, stream_seen_at = NULL,
			probe_requested_at = NULL, probe_next_at = NULL WHERE node_id = $1`, id); err != nil {
			return err
		}
		if out, err = getAdmin(ctx, tx, id); err != nil {
			return err
		}
		changed = true
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_decommissioned").Target("vpn_node", id.String()).
			With("reason", *r).With("from", string(cur.AdminState)).
			With("peers_revoked", peers.Total()).With("peers_were_revoking", peers.Revoking).
			With("certificates_revoked", certs.RowsAffected()).With("tokens_revoked", tokens.RowsAffected()).
			With("commands_expired", commands))
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.events.WithLabelValues("decommissioned").Inc()
		s.log.InfoContext(ctx, "node decommissioned", slog.String("node_id", id.String()),
			slog.Int("peers_revoked", peers.Total()))
	}
	return out, nil
}

// decommissionable reports whether n is already decommissioned (done), or
// why it cannot be.
func decommissionable(n *Node) (done bool, err error) {
	switch {
	case n.DecommissionedAt != nil:
		return true, nil
	case n.AdminState == StateEnabled:
		return false, ErrStillEnabled
	}
	return false, nil
}
