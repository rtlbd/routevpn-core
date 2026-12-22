package users

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Permissions used by this module. The catalogue is internal/admin; these
// constants must match it (enforced by a test in internal/admin).
const (
	PermUsersRead    authctx.Permission = "users:read"
	PermUsersWrite   authctx.Permission = "users:write"
	PermUsersSuspend authctx.Permission = "users:suspend"
	PermUsersDelete  authctx.Permission = "users:delete"
)

// Authorization errors.
var (
	// ErrForbidden: the actor lacks a required permission, or the target
	// holds permissions the actor does not (privilege hierarchy).
	ErrForbidden = errors.New("users: forbidden")
	// ErrSelfAction: administrative actions on one's own account are not
	// allowed (prevents self-escalation and accidental lock-out).
	ErrSelfAction = errors.New("users: administrative action on your own account")
)

// PermissionSource returns the effective permissions of a user
// (implemented by internal/admin).
type PermissionSource interface {
	UserPermissions(ctx context.Context, db database.DBTX, userID uuid.UUID) ([]authctx.Permission, error)
}

// AccountRevoker ends a user's sessions and removes credentials
// (implemented by internal/auth).
type AccountRevoker interface {
	RevokeAllSessions(ctx context.Context, db database.DBTX, userID uuid.UUID, reason string) (int64, error)
	PurgeCredentials(ctx context.Context, db database.DBTX, userID uuid.UUID) error
	// PurgePasskeys deletes the account's passkeys and reports how many.
	PurgePasskeys(ctx context.Context, db database.DBTX, userID uuid.UUID) (int64, error)
	// ForgetSessionLocations erases where the account's sessions were
	// signed in and last seen from (ADR-0049).
	ForgetSessionLocations(ctx context.Context, db database.DBTX, userID uuid.UUID) error
}

// RoleRemover removes every role of a user (implemented by internal/admin).
type RoleRemover interface {
	RemoveAllRoles(ctx context.Context, db database.DBTX, userID uuid.UUID) error
}

// LifecycleHook lets other modules react to account suspension and deletion
// inside the same transaction (for example revoking VPN access). Hooks must
// not commit or roll back the transaction.
type LifecycleHook interface {
	AccountSuspended(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error
	AccountDeleted(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error
}

// Service implements profile and administrative user operations.
type Service struct {
	pool    *pgxpool.Pool
	perms   PermissionSource
	revoker AccountRevoker
	roles   RoleRemover
	hooks   []LifecycleHook
}

// AddLifecycleHook registers h. Call it during wiring, before serving
// requests; it is not safe for concurrent use with operations.
func (s *Service) AddLifecycleHook(h LifecycleHook) { s.hooks = append(s.hooks, h) }

// NewService wires the users service.
func NewService(pool *pgxpool.Pool, perms PermissionSource, revoker AccountRevoker, roles RoleRemover) *Service {
	return &Service{pool: pool, perms: perms, revoker: revoker, roles: roles}
}

// Get loads one account.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*User, error) {
	return GetByID(ctx, s.pool, id)
}

// UpdateOwnProfile applies a profile patch to the caller's own account.
func (s *Service) UpdateOwnProfile(ctx context.Context, p *authctx.Principal, patch ProfilePatch) (*User, error) {
	if err := patch.Validate(); err != nil {
		return nil, err
	}
	var out *User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if u.Status == StatusDeleted || u.Status == StatusSuspended {
			return ErrInvalidState
		}
		if !patch.Empty() {
			if err := UpdateProfile(ctx, tx, u.ID, patch); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, audit.User(p.UserID, "users.profile_updated").
				Target("user", u.ID.String()).With("fields", patch.fields())); err != nil {
				return err
			}
		}
		out, err = GetByID(ctx, tx, u.ID)
		return err
	})
	return out, err
}

func (p ProfilePatch) fields() []string {
	var f []string
	if p.DisplayName != nil || p.ClearDisplayName {
		f = append(f, "display_name")
	}
	if p.Locale != nil {
		f = append(f, "locale")
	}
	if p.Timezone != nil {
		f = append(f, "timezone")
	}
	return f
}

// Search lists accounts for administrators.
func (s *Service) Search(ctx context.Context, actor *authctx.Principal, f SearchFilter) ([]*User, *Cursor, error) {
	if !actor.Has(PermUsersRead) {
		return nil, nil, ErrForbidden
	}
	return Search(ctx, s.pool, f)
}

// AdminGet loads one account for administrators.
func (s *Service) AdminGet(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*User, error) {
	if !actor.Has(PermUsersRead) {
		return nil, ErrForbidden
	}
	return GetByID(ctx, s.pool, id)
}

// CheckManage enforces, for an administrative action on another account:
// the required permission, no self-administration, and the privilege
// hierarchy (the actor must hold every permission the target holds). It
// locks the target row and must run inside the operation's transaction.
// Other modules use it for actions on a user's resources (subscriptions,
// devices).
func (s *Service) CheckManage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*User, error) {
	if !actor.Has(perm) {
		return nil, ErrForbidden
	}
	if target == actor.UserID {
		return nil, ErrSelfAction
	}
	u, err := GetByIDForUpdate(ctx, tx, target)
	if err != nil {
		return nil, err
	}
	targetPerms, err := s.perms.UserPermissions(ctx, tx, target)
	if err != nil {
		return nil, err
	}
	if !actor.HasAll(targetPerms) {
		return nil, ErrForbidden
	}
	return u, nil
}

// CheckRead is the read-only form of CheckManage, for views that show
// what is recorded about another account's whereabouts (its devices'
// addresses, locations and connect history, ADR-0049): the required
// permission and the privilege hierarchy (the actor must hold every
// permission the target holds). It takes no lock and runs on any db.
// Reading your own account is allowed. ErrForbidden: the actor lacks perm
// or the target is more privileged; ErrNotFound: no such account.
func (s *Service) CheckRead(ctx context.Context, db database.DBTX, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*User, error) {
	if !actor.Has(perm) {
		return nil, ErrForbidden
	}
	u, err := GetByID(ctx, db, target)
	if err != nil {
		return nil, err
	}
	if target == actor.UserID {
		return u, nil
	}
	targetPerms, err := s.perms.UserPermissions(ctx, db, target)
	if err != nil {
		return nil, err
	}
	if !actor.HasAll(targetPerms) {
		return nil, ErrForbidden
	}
	return u, nil
}

// AdminUpdate edits another account's profile and/or metadata.
func (s *Service) AdminUpdate(ctx context.Context, actor *authctx.Principal, id uuid.UUID, patch ProfilePatch, metadata map[string]any) (*User, error) {
	if err := patch.Validate(); err != nil {
		return nil, err
	}
	if metadata != nil {
		if err := ValidateMetadata(metadata); err != nil {
			return nil, err
		}
	}
	var out *User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := s.CheckManage(ctx, tx, actor, id, PermUsersWrite)
		if err != nil {
			return err
		}
		if u.Status == StatusDeleted {
			return ErrInvalidState
		}
		fields := patch.fields()
		if err := UpdateProfile(ctx, tx, id, patch); err != nil {
			return err
		}
		if metadata != nil {
			if err := SetMetadata(ctx, tx, id, metadata); err != nil {
				return err
			}
			fields = append(fields, "metadata")
		}
		if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.user_updated").
			Target("user", id.String()).With("fields", fields)); err != nil {
			return err
		}
		out, err = GetByID(ctx, tx, id)
		return err
	})
	return out, err
}

// Suspend suspends an account and revokes all of its sessions.
func (s *Service) Suspend(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*User, error) {
	reason, err := ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *User
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.CheckManage(ctx, tx, actor, id, PermUsersSuspend); err != nil {
			return err
		}
		if err := Suspend(ctx, tx, id, reason); err != nil {
			return err
		}
		for _, h := range s.hooks {
			if err := h.AccountSuspended(ctx, tx, id); err != nil {
				return err
			}
		}
		n, err := s.revoker.RevokeAllSessions(ctx, tx, id, "account_suspended")
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.user_suspended").
			Target("user", id.String()).With("reason", reason).With("sessions_revoked", n)); err != nil {
			return err
		}
		out, err = GetByID(ctx, tx, id)
		return err
	})
	return out, err
}

// Reactivate lifts a suspension.
func (s *Service) Reactivate(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*User, error) {
	var out *User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.CheckManage(ctx, tx, actor, id, PermUsersSuspend); err != nil {
			return err
		}
		if err := Reactivate(ctx, tx, id); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.user_reactivated").Target("user", id.String())); err != nil {
			return err
		}
		var err error
		out, err = GetByID(ctx, tx, id)
		return err
	})
	return out, err
}

// AdminDelete anonymises another account.
func (s *Service) AdminDelete(ctx context.Context, actor *authctx.Principal, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.CheckManage(ctx, tx, actor, id, PermUsersDelete); err != nil {
			return err
		}
		return s.DeleteAccount(ctx, tx, id, audit.User(actor.UserID, "admin.user_deleted").Target("user", id.String()))
	})
}

// DeleteAccount anonymises an account inside tx: sessions revoked and
// their recorded locations erased, credentials (passkeys too) and roles
// removed, personal data erased, event audited. The
// caller is responsible for authorization (e.g. password confirmation for
// self-deletion).
func (s *Service) DeleteAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, event audit.Event) error {
	if _, err := GetByIDForUpdate(ctx, tx, id); err != nil {
		return err
	}
	n, err := s.revoker.RevokeAllSessions(ctx, tx, id, "account_deleted")
	if err != nil {
		return err
	}
	if err := s.revoker.ForgetSessionLocations(ctx, tx, id); err != nil {
		return err
	}
	if err := s.revoker.PurgeCredentials(ctx, tx, id); err != nil {
		return err
	}
	passkeys, err := s.revoker.PurgePasskeys(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := s.roles.RemoveAllRoles(ctx, tx, id); err != nil {
		return err
	}
	for _, h := range s.hooks {
		if err := h.AccountDeleted(ctx, tx, id); err != nil {
			return err
		}
	}
	if err := Anonymise(ctx, tx, id); err != nil {
		return err
	}
	// Recorded last with the deletion itself: audit.Record holds the audit
	// chain lock until tx ends.
	if passkeys > 0 {
		e := audit.Event{ActorType: event.ActorType, ActorID: event.ActorID, Action: "auth.passkeys_removed"}.
			Target("user", id.String()).With("reason", "account_deleted").With("count", passkeys)
		if err := audit.Record(ctx, tx, e); err != nil {
			return fmt.Errorf("users: audit passkey removal: %w", err)
		}
	}
	if err := audit.Record(ctx, tx, event.With("sessions_revoked", n)); err != nil {
		return fmt.Errorf("users: audit deletion: %w", err)
	}
	return nil
}
