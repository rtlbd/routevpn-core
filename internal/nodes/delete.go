package nodes

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// Delete removes a node that no customer ever used
// (docs/modules/nodes.md#deleting-an-unused-node). Nodes are otherwise never
// deleted: Decommission retires them and keeps the row.
//
// A node can be deleted when
//
//   - it never completed enrolment (no Agent ever held a certificate for
//     it), or it is decommissioned (its certificates and tokens are revoked,
//     so its Agent is refused); an enrolled node is decommissioned first
//     (ErrNotRetired); and
//   - it never had a peer, a session or a usage record (ErrHasHistory): those
//     belong to customers, billing and the audit trail, and their foreign
//     keys refuse the delete in any case.
//
// What goes with the row (ON DELETE CASCADE): its status, heartbeats,
// enrolment tokens, certificates, engines, IP pools, managed engine settings
// and Agent commands. The audit entry admin.node_deleted keeps its name,
// host, region and how many certificates went with it; earlier audit
// entries keep the node's ID.
//
// It runs in one transaction under the node's row lock (FOR UPDATE, which
// also waits for an enrolment, a heartbeat or a peer insert in flight and
// then blocks them), so the checks hold when the row is deleted. It needs
// nodes:write and nodes:enrol, like Decommission.
func (s *Service) Delete(ctx context.Context, actor *authctx.Principal, id uuid.UUID) error {
	if !actor.Has(PermWrite) || !actor.Has(PermEnrol) {
		return ErrForbidden
	}
	var name string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT true FROM vpn_nodes WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		n, err := get(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if n.DecommissionedAt == nil && n.EnrolmentStatus != EnrolmentPending {
			return ErrNotRetired
		}
		var history bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_peers WHERE node_id = $1)
			OR EXISTS (SELECT 1 FROM vpn_sessions WHERE node_id = $1)
			OR EXISTS (SELECT 1 FROM usage_ledger WHERE node_id = $1)`, id).Scan(&history); err != nil {
			return err
		}
		if history {
			return ErrHasHistory
		}
		var certs, heartbeats int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM vpn_node_certificates WHERE node_id = $1),
			(SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1)`, id).Scan(&certs, &heartbeats); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM vpn_nodes WHERE id = $1`, id); err != nil {
			// A row the checks above did not foresee still refers to the
			// node: refuse rather than fail.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return ErrHasHistory
			}
			return err
		}
		name = n.Name
		rec := audit.User(actor.UserID, "admin.node_deleted").Target("vpn_node", id.String()).
			With("name", n.Name).With("public_host", n.PublicHost).With("region_code", n.RegionCode).
			With("enrolment_status", string(n.EnrolmentStatus)).With("decommissioned", n.DecommissionedAt != nil).
			With("certificates_deleted", certs).With("heartbeats_deleted", heartbeats)
		return audit.Record(ctx, tx, rec)
	})
	if err != nil {
		return err
	}
	s.events.WithLabelValues("deleted").Inc()
	s.log.InfoContext(ctx, "node deleted", slog.String("node_id", id.String()), slog.String("name", name))
	return nil
}
