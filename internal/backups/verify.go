package backups

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Test restores (migration 00046). The runner restores a logical dump into
// a scratch database, routevpn_verify, beside the database: it checks the
// file, compares the row counts with the dump's metadata, migrates the copy,
// verifies its audit chain and drops it (scripts/restore.sh --verify). The
// database, the services and the dashboard are not touched. It needs the
// same permission and confirmation as a restore: the whole database is
// decrypted on the host.

// VerifyRequest asks for a test restore of one dump. Password and Code
// re-confirm the caller.
type VerifyRequest struct {
	Source        string
	DestinationID *uuid.UUID
	Dump          string
	Password      string
	Code          string
	// AgeIdentity opens an encrypted dump; used once and wiped.
	AgeIdentity string
}

// checkVerify validates a request (not the caller's credentials) and
// returns the parameters to store.
func checkVerify(req *VerifyRequest) (Params, error) {
	var fields []users.FieldError
	bad := func(f, r string) { fields = append(fields, users.FieldError{Field: f, Reason: r}) }
	p := Params{Dump: req.Dump, Source: req.Source}
	if !dumpRe.MatchString(req.Dump) {
		bad("dump", "a dump name, routevpn-YYYYMMDDTHHMMSSZ")
	}
	switch req.Source {
	case SourceLocal:
		if req.DestinationID != nil {
			bad("destination_id", "not used with source local")
		}
	case SourceDestination:
		if req.DestinationID == nil {
			bad("destination_id", "required with source destination")
		}
		p.DestinationID = req.DestinationID
	default:
		bad("source", "must be local or destination")
	}
	req.AgeIdentity = strings.TrimSpace(req.AgeIdentity)
	if req.AgeIdentity != "" && !identityRe.MatchString(req.AgeIdentity) {
		bad("age_identity", "an age identity, AGE-SECRET-KEY-1... or AGE-SECRET-KEY-PQ-1...")
	}
	if req.Source == SourceDestination && req.AgeIdentity == "" {
		bad("age_identity", "required: off-host copies are encrypted")
	}
	if len(fields) > 0 {
		return p, &users.ValidationError{Fields: fields}
	}
	return p, nil
}

// StartVerify queues a test restore (backups:restore) after re-checking
// the caller's password and authenticator code.
func (m *Manager) StartVerify(ctx context.Context, actor *authctx.Principal, req VerifyRequest) (*Operation, error) {
	if !actor.Has(PermRestore) {
		return nil, ErrForbidden
	}
	p, err := checkVerify(&req)
	if err != nil {
		return nil, err
	}
	identity := req.AgeIdentity != ""
	// Everything that can be checked is checked before the authenticator
	// code is consumed, and again where the operation is queued.
	check := func(tx pgx.Tx) error {
		if err := requireRunner(ctx, tx, m.now()); err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM backup_operations
			WHERE kind = 'verify_logical' AND status IN ('queued', 'running'))`).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrVerifyPending
		}
		if p.DestinationID != nil {
			if _, err := getDestination(ctx, tx, *p.DestinationID, false); errors.Is(err, ErrNotFound) {
				return invalid("destination_id", "no such destination")
			} else if err != nil {
				return err
			}
			return nil
		}
		return checkLocal(ctx, tx, KindRestoreLogical, &p, identity)
	}
	if err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, check); err != nil {
		return nil, err
	}
	if err := m.stepUp.ConfirmStaffAction(ctx, actor, req.Password, req.Code); err != nil {
		return nil, err
	}
	id := uuid.New()
	var sealed []byte
	if identity {
		if sealed, err = m.box.seal(operationSecrets, id, []byte(req.AgeIdentity)); err != nil {
			return nil, err
		}
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := check(tx); err != nil {
			return err
		}
		if err := insertOperation(ctx, tx, id, KindVerifyLogical, p, nil, sealed, actor.UserID); err != nil {
			return err
		}
		e := audit.User(actor.UserID, "backups.verify_requested").Target("backup_operation", id.String()).
			With("source", p.Source).With("dump", p.Dump).With("identity_given", sealed != nil)
		if p.DestinationID != nil {
			e = e.With("destination_id", p.DestinationID.String())
		}
		return audit.Record(ctx, tx, e)
	})
	clear(sealed)
	if err != nil {
		return nil, err
	}
	m.log.InfoContext(ctx, "test restore requested", slog.String("operation_id", id.String()))
	return m.GetOperation(ctx, actor, id)
}

// lastVerified returns the newest test restore that succeeded, or nil.
func lastVerified(ctx context.Context, db database.DBTX) (*Operation, error) {
	o, err := scanOperation(db.QueryRow(ctx, `SELECT `+operationColumns+`
		FROM backup_operations o LEFT JOIN users u ON u.id = o.requested_by
		WHERE o.kind = 'verify_logical' AND o.status = 'succeeded'
		ORDER BY o.finished_at DESC, o.id DESC LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backups: last test restore: %w", err)
	}
	return &o, nil
}
