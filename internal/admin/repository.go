package admin

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/routetechnologies/routevpn-core/internal/platform/authctx"
	"github.com/routetechnologies/routevpn-core/internal/platform/database"
	"github.com/routetechnologies/routevpn-core/internal/users"
)

// Role is a named set of permissions.
type Role struct {
	ID          uuid.UUID
	Name        string
	Description string
	IsSystem    bool
	Permissions []authctx.Permission
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Errors.
var (
	ErrRoleNotFound      = errors.New("admin: role not found")
	ErrRoleExists        = errors.New("admin: a role with this name already exists")
	ErrSystemRole        = errors.New("admin: system roles cannot be modified or deleted")
	ErrRoleInUse         = errors.New("admin: role is still assigned to users")
	ErrUnknownPermission = errors.New("admin: unknown permission")
	ErrUnknownRole       = errors.New("admin: unknown role")
	ErrInvalidRole       = errors.New("admin: invalid role definition")
)

var roleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,49}$`)

// Repository implements RBAC persistence. It satisfies
// users.PermissionSource and users.RoleRemover.
type Repository struct{}

const roleSelect = `
	SELECT r.id, r.name, r.description, r.is_system, r.created_at, r.updated_at,
	       COALESCE(array_agg(rp.permission ORDER BY rp.permission) FILTER (WHERE rp.permission IS NOT NULL), '{}')
	FROM roles r LEFT JOIN role_permissions rp ON rp.role_id = r.id`

func scanRole(row pgx.Row) (*Role, error) {
	var r Role
	var perms []string
	if err := row.Scan(&r.ID, &r.Name, &r.Description, &r.IsSystem, &r.CreatedAt, &r.UpdatedAt, &perms); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRoleNotFound
		}
		return nil, fmt.Errorf("admin: scan role: %w", err)
	}
	for _, p := range perms {
		r.Permissions = append(r.Permissions, authctx.Permission(p))
	}
	return &r, nil
}

// ListRoles returns every role, system roles first.
func (Repository) ListRoles(ctx context.Context, db database.DBTX) ([]*Role, error) {
	rows, err := db.Query(ctx, roleSelect+` GROUP BY r.id ORDER BY r.is_system DESC, r.name`)
	if err != nil {
		return nil, fmt.Errorf("admin: list roles: %w", err)
	}
	defer rows.Close()
	var out []*Role
	for rows.Next() {
		r, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRole loads a role by ID.
func (Repository) GetRole(ctx context.Context, db database.DBTX, id uuid.UUID) (*Role, error) {
	return scanRole(db.QueryRow(ctx, roleSelect+` WHERE r.id = $1 GROUP BY r.id`, id))
}

// ValidateRole checks a role name, description and permission set.
func ValidateRole(name, description string, perms []authctx.Permission) error {
	if name != "" && !roleNamePattern.MatchString(name) {
		return invalidRole("name", "must be 2-50 characters: lowercase letters, digits, '_' or '-', starting with a letter")
	}
	if utf8.RuneCountInString(description) > 200 || strings.IndexFunc(description, unicode.IsControl) >= 0 {
		return invalidRole("description", "must be at most 200 characters without control characters")
	}
	for _, p := range perms {
		if !Known(p) {
			return fmt.Errorf("%w: %q", ErrUnknownPermission, p)
		}
	}
	return nil
}

// invalidRole reports a field-level problem; it matches both ErrInvalidRole
// (errors.Is) and *users.ValidationError (errors.As).
func invalidRole(field, reason string) error {
	return fmt.Errorf("%w: %w", ErrInvalidRole, &users.ValidationError{Fields: []users.FieldError{{Field: field, Reason: reason}}})
}

// uniqueNames sorts and de-duplicates names and never returns nil: pgx
// encodes a nil slice as SQL NULL, and "x = ANY(NULL)" is NULL rather than
// false, which would silently turn "remove all" into "remove nothing".
func uniqueNames(names []string) []string {
	out := slices.Compact(slices.Sorted(slices.Values(names)))
	if out == nil {
		out = []string{}
	}
	return out
}

func dedupe(perms []authctx.Permission) []authctx.Permission {
	out := slices.Clone(perms)
	slices.Sort(out)
	return slices.Compact(out)
}

// CreateRole inserts a custom (non-system) role.
func (Repository) CreateRole(ctx context.Context, tx pgx.Tx, name, description string, perms []authctx.Permission) (*Role, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO roles (id, name, description) VALUES ($1, $2, $3)`, id, name, description); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrRoleExists
		}
		return nil, fmt.Errorf("admin: create role: %w", err)
	}
	if err := setRolePermissions(ctx, tx, id, perms); err != nil {
		return nil, err
	}
	return Repository{}.GetRole(ctx, tx, id)
}

func setRolePermissions(ctx context.Context, tx pgx.Tx, roleID uuid.UUID, perms []authctx.Permission) error {
	if _, err := tx.Exec(ctx, `DELETE FROM role_permissions WHERE role_id = $1`, roleID); err != nil {
		return fmt.Errorf("admin: clear role permissions: %w", err)
	}
	names := make([]string, 0, len(perms))
	for _, p := range dedupe(perms) {
		names = append(names, string(p))
	}
	if len(names) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO role_permissions (role_id, permission) SELECT $1, unnest($2::text[])`, roleID, names); err != nil {
		return fmt.Errorf("admin: set role permissions: %w", err)
	}
	return nil
}

// UpdateRole changes a custom role's description and/or permissions.
func (Repository) UpdateRole(ctx context.Context, tx pgx.Tx, id uuid.UUID, description *string, perms []authctx.Permission, setPerms bool) (*Role, error) {
	if description != nil {
		if _, err := tx.Exec(ctx, `UPDATE roles SET description = $2 WHERE id = $1`, id, *description); err != nil {
			return nil, fmt.Errorf("admin: update role: %w", err)
		}
	}
	if setPerms {
		if err := setRolePermissions(ctx, tx, id, perms); err != nil {
			return nil, err
		}
	}
	return Repository{}.GetRole(ctx, tx, id)
}

// DeleteRole removes a custom role that is not assigned to anyone.
func (Repository) DeleteRole(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM roles WHERE id = $1 AND NOT is_system`, id)
	if err != nil {
		var pgErr *pgconn.PgError
		// user_roles.role_id is ON DELETE RESTRICT, which reports
		// restrict_violation (23001); 23503 is accepted too in case the
		// constraint is ever changed to NO ACTION.
		if errors.As(err, &pgErr) && (pgErr.Code == "23001" || pgErr.Code == "23503") {
			return ErrRoleInUse
		}
		return fmt.Errorf("admin: delete role: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrRoleNotFound
	}
	return nil
}

// UserRoles returns the names of a user's roles, sorted.
func (Repository) UserRoles(ctx context.Context, db database.DBTX, userID uuid.UUID) ([]string, error) {
	rows, err := db.Query(ctx, `
		SELECT r.name FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		WHERE ur.user_id = $1 ORDER BY r.name`, userID)
	if err != nil {
		return nil, fmt.Errorf("admin: user roles: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// UserPermissions returns the union of a user's role permissions, sorted.
func (Repository) UserPermissions(ctx context.Context, db database.DBTX, userID uuid.UUID) ([]authctx.Permission, error) {
	rows, err := db.Query(ctx, `
		SELECT DISTINCT rp.permission FROM user_roles ur JOIN role_permissions rp ON rp.role_id = ur.role_id
		WHERE ur.user_id = $1 ORDER BY rp.permission`, userID)
	if err != nil {
		return nil, fmt.Errorf("admin: user permissions: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[authctx.Permission])
}

// PermissionsOfRoles returns the union of the named roles' permissions and
// ErrUnknownRole if any name does not exist.
func (Repository) PermissionsOfRoles(ctx context.Context, db database.DBTX, names []string) ([]authctx.Permission, error) {
	names = uniqueNames(names)
	var found int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM roles WHERE name = ANY($1::text[])`, names).Scan(&found); err != nil {
		return nil, fmt.Errorf("admin: resolve roles: %w", err)
	}
	if found != len(names) {
		return nil, ErrUnknownRole
	}
	rows, err := db.Query(ctx, `
		SELECT DISTINCT rp.permission FROM roles r JOIN role_permissions rp ON rp.role_id = r.id
		WHERE r.name = ANY($1::text[]) ORDER BY rp.permission`, names)
	if err != nil {
		return nil, fmt.Errorf("admin: role permissions: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[authctx.Permission])
}

// SetUserRoles makes the user's role set exactly names.
func (Repository) SetUserRoles(ctx context.Context, tx pgx.Tx, userID uuid.UUID, names []string, grantedBy *uuid.UUID) error {
	names = uniqueNames(names)
	if _, err := tx.Exec(ctx, `
		DELETE FROM user_roles ur USING roles r
		WHERE ur.role_id = r.id AND ur.user_id = $1 AND NOT (r.name = ANY($2::text[]))`, userID, names); err != nil {
		return fmt.Errorf("admin: remove roles: %w", err)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO user_roles (user_id, role_id, granted_by)
		SELECT $1, r.id, $3 FROM roles r WHERE r.name = ANY($2::text[])
		ON CONFLICT (user_id, role_id) DO NOTHING`, userID, names, grantedBy)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return fmt.Errorf("admin: user not found: %w", err)
		}
		return fmt.Errorf("admin: add roles: %w", err)
	}
	return nil
}

// RemoveAllRoles deletes every role assignment of a user.
func (Repository) RemoveAllRoles(ctx context.Context, db database.DBTX, userID uuid.UUID) error {
	if _, err := db.Exec(ctx, `DELETE FROM user_roles WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("admin: remove all roles: %w", err)
	}
	return nil
}

// GrantRole adds one role by name (used at registration and by the CLI).
func (Repository) GrantRole(ctx context.Context, db database.DBTX, userID uuid.UUID, role string, grantedBy *uuid.UUID) error {
	tag, err := db.Exec(ctx, `
		INSERT INTO user_roles (user_id, role_id, granted_by)
		SELECT $1, id, $3 FROM roles WHERE name = $2
		ON CONFLICT (user_id, role_id) DO NOTHING`, userID, role, grantedBy)
	if err != nil {
		return fmt.Errorf("admin: grant role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM roles WHERE name = $1)`, role).Scan(&exists); err != nil {
			return fmt.Errorf("admin: grant role: %w", err)
		}
		if !exists {
			return ErrUnknownRole
		}
	}
	return nil
}
