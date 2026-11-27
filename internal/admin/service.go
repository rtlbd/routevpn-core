package admin

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Authorization errors.
var (
	// ErrForbidden: the actor lacks the permission for the operation.
	ErrForbidden = errors.New("admin: forbidden")
	// ErrEscalation: the operation would grant, or touch, permissions the
	// actor does not hold itself.
	ErrEscalation = errors.New("admin: you cannot grant or manage permissions you do not hold")
	// ErrSelfAction: changing one's own roles is not allowed.
	ErrSelfAction = errors.New("admin: you cannot change your own roles")
	// ErrTargetMFARequired refuses roles that carry permissions to an account
	// without two-factor authentication: a staff account must never be
	// password-only, or whoever first enrols an authenticator with its
	// password would own it.
	ErrTargetMFARequired = errors.New("admin: the user must enable two-factor authentication first")
)

// Service implements role management and assignment.
type Service struct {
	pool *pgxpool.Pool
	repo Repository
}

// NewService returns the RBAC service.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Repo exposes the repository for wiring into other modules.
func (s *Service) Repo() Repository { return s.repo }

// ListRoles returns every role.
func (s *Service) ListRoles(ctx context.Context, actor *authctx.Principal) ([]*Role, error) {
	if !actor.Has(PermRolesRead) {
		return nil, ErrForbidden
	}
	return s.repo.ListRoles(ctx, s.pool)
}

// CreateRole creates a custom role. The actor must hold every permission
// granted by the role.
func (s *Service) CreateRole(ctx context.Context, actor *authctx.Principal, name, description string, perms []authctx.Permission) (*Role, error) {
	if !actor.Has(PermRolesWrite) {
		return nil, ErrForbidden
	}
	if name == "" {
		return nil, ErrInvalidRole
	}
	if err := ValidateRole(name, description, perms); err != nil {
		return nil, err
	}
	perms = dedupe(perms)
	if !actor.HasAll(perms) {
		return nil, ErrEscalation
	}
	var out *Role
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.repo.CreateRole(ctx, tx, name, description, perms)
		if err != nil {
			return err
		}
		out = r
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.role_created").
			Target("role", r.ID.String()).With("name", name).With("permissions", perms))
	})
	return out, err
}

// UpdateRole edits a custom role. The actor must hold every permission the
// role grants both before and after the change.
func (s *Service) UpdateRole(ctx context.Context, actor *authctx.Principal, id uuid.UUID, description *string, perms []authctx.Permission, setPerms bool) (*Role, error) {
	if !actor.Has(PermRolesWrite) {
		return nil, ErrForbidden
	}
	desc := ""
	if description != nil {
		desc = *description
	}
	if err := ValidateRole("", desc, perms); err != nil {
		return nil, err
	}
	perms = dedupe(perms)
	var out *Role
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.lockRole(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.IsSystem {
			return ErrSystemRole
		}
		if !actor.HasAll(r.Permissions) || (setPerms && !actor.HasAll(perms)) {
			return ErrEscalation
		}
		out, err = s.repo.UpdateRole(ctx, tx, id, description, perms, setPerms)
		if err != nil {
			return err
		}
		e := audit.User(actor.UserID, "admin.role_updated").Target("role", id.String()).With("name", r.Name)
		if setPerms {
			e = e.With("permissions_before", r.Permissions).With("permissions_after", perms)
		}
		return audit.Record(ctx, tx, e)
	})
	return out, err
}

// DeleteRole deletes an unassigned custom role.
func (s *Service) DeleteRole(ctx context.Context, actor *authctx.Principal, id uuid.UUID) error {
	if !actor.Has(PermRolesWrite) {
		return ErrForbidden
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.lockRole(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.IsSystem {
			return ErrSystemRole
		}
		if !actor.HasAll(r.Permissions) {
			return ErrEscalation
		}
		if err := s.repo.DeleteRole(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.role_deleted").
			Target("role", id.String()).With("name", r.Name))
	})
}

func (s *Service) lockRole(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Role, error) {
	var locked uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM roles WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRoleNotFound
		}
		return nil, err
	}
	return s.repo.GetRole(ctx, tx, id)
}

// GetRole returns one role.
func (s *Service) GetRole(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Role, error) {
	if !actor.Has(PermRolesRead) {
		return nil, ErrForbidden
	}
	return s.repo.GetRole(ctx, s.pool, id)
}

// UserRoles returns a user's role names (for display).
func (s *Service) UserRoles(ctx context.Context, userID uuid.UUID) ([]string, error) {
	return s.repo.UserRoles(ctx, s.pool, userID)
}

// AssignRoles replaces a user's role set. Guards: the actor may not change
// their own roles, must hold every permission the target currently has (no
// managing someone more privileged), and every permission of the new set.
func (s *Service) AssignRoles(ctx context.Context, actor *authctx.Principal, target uuid.UUID, names []string) ([]string, error) {
	if !actor.Has(PermRolesAssign) {
		return nil, ErrForbidden
	}
	if target == actor.UserID {
		return nil, ErrSelfAction
	}
	names = uniqueNames(names)
	var out []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, target)
		if err != nil {
			return err
		}
		if u.Status == users.StatusDeleted {
			return users.ErrInvalidState
		}
		current, err := s.repo.UserPermissions(ctx, tx, target)
		if err != nil {
			return err
		}
		if !actor.HasAll(current) {
			return ErrEscalation
		}
		next, err := s.repo.PermissionsOfRoles(ctx, tx, names)
		if err != nil {
			return err
		}
		if !actor.HasAll(next) {
			return ErrEscalation
		}
		if len(next) > 0 {
			var mfa bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = $1 AND enabled_at IS NOT NULL)`,
				target).Scan(&mfa); err != nil {
				return err
			}
			if !mfa {
				return ErrTargetMFARequired
			}
		}
		before, err := s.repo.UserRoles(ctx, tx, target)
		if err != nil {
			return err
		}
		if err := s.repo.SetUserRoles(ctx, tx, target, names, &actor.UserID); err != nil {
			return err
		}
		out, err = s.repo.UserRoles(ctx, tx, target)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.roles_assigned").
			Target("user", target.String()).With("roles_before", before).With("roles_after", out))
	})
	return out, err
}
