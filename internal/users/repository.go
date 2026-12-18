package users

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

const userColumns = `u.id, u.kind, u.email, u.email_verified_at, u.password_hash, u.status, u.metadata::text,
	u.last_login_at, u.suspended_at, COALESCE(u.suspended_reason, ''), u.deleted_at, u.created_at, u.updated_at,
	p.display_name, COALESCE(p.locale, 'en'), COALESCE(p.timezone, 'UTC')`

const userFrom = ` FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id`

func scanUser(row pgx.Row) (*User, error) {
	var u User
	var meta string
	err := row.Scan(&u.ID, &u.Kind, &u.Email, &u.EmailVerifiedAt, &u.PasswordHash, &u.Status, &meta,
		&u.LastLoginAt, &u.SuspendedAt, &u.SuspendedReason, &u.DeletedAt, &u.CreatedAt, &u.UpdatedAt,
		&u.Profile.DisplayName, &u.Profile.Locale, &u.Profile.Timezone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("users: scan: %w", err)
	}
	if err := json.Unmarshal([]byte(meta), &u.Metadata); err != nil {
		return nil, fmt.Errorf("users: decode metadata: %w", err)
	}
	return &u, nil
}

// Create inserts an account and its default profile. email must already be
// normalised; passwordHash is an Argon2id PHC string or NoPassword.
func Create(ctx context.Context, db database.DBTX, email, passwordHash string) (*User, error) {
	return insert(ctx, db, email, passwordHash, StatusPendingVerification, nil)
}

// NewAccount is an account that someone else (an administrator or a
// reseller) creates with a password (ADR-0045).
type NewAccount struct {
	// Email is normalised (NormalizeEmail).
	Email string
	// PasswordHash is an Argon2id PHC string, never NoPassword.
	PasswordHash string
	// DisplayName is validated (ValidDisplayName), or "" for none.
	DisplayName string
}

// CreateActive inserts an active account with a password and its profile.
// Its address counts as confirmed (email_verified_at = now()): the
// administrator or reseller who creates it vouches for the address
// (ADR-0045). Being confirmed, it is never claimed (internal/auth,
// claim.go).
func CreateActive(ctx context.Context, db database.DBTX, a NewAccount) (*User, error) {
	if a.PasswordHash == NoPassword || a.PasswordHash == "" {
		return nil, errors.New("users: create active account: a password is required")
	}
	var name *string
	if a.DisplayName != "" {
		name = &a.DisplayName
	}
	return insert(ctx, db, a.Email, a.PasswordHash, StatusActive, name)
}

// insert adds an account and its profile. An active account is inserted
// with its address confirmed now (users_active_requires_verified); a
// pending one without.
func insert(ctx context.Context, db database.DBTX, email, passwordHash string, status Status, displayName *string) (*User, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(ctx, `INSERT INTO users (id, email, password_hash, status, email_verified_at)
		VALUES ($1, $2, $3, $4, CASE WHEN $4 = 'active' THEN now() END)`, id, email, passwordHash, string(status))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_uq" {
			return nil, ErrEmailTaken
		}
		return nil, fmt.Errorf("users: create: %w", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO user_profiles (user_id, display_name) VALUES ($1, $2)`, id, displayName); err != nil {
		return nil, fmt.Errorf("users: create profile: %w", err)
	}
	return GetByID(ctx, db, id)
}

// CreateCard inserts a card account (ADR-0031): active, with a
// placeholder address in the reserved .invalid domain that never receives
// mail, no password, and its default profile.
func CreateCard(ctx context.Context, db database.DBTX) (*User, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, `INSERT INTO users (id, kind, email, email_verified_at, password_hash, status)
		VALUES ($1, 'card', $2, now(), '!', 'active')`, id, CardEmail(id)); err != nil {
		return nil, fmt.Errorf("users: create card account: %w", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO user_profiles (user_id) VALUES ($1)`, id); err != nil {
		return nil, fmt.Errorf("users: create profile: %w", err)
	}
	return GetByID(ctx, db, id)
}

// GetByID loads an account.
func GetByID(ctx context.Context, db database.DBTX, id uuid.UUID) (*User, error) {
	return scanUser(db.QueryRow(ctx, `SELECT `+userColumns+userFrom+` WHERE u.id = $1`, id))
}

// GetByIDForUpdate loads an account and locks its row until the end of tx.
func GetByIDForUpdate(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*User, error) {
	return scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+userFrom+` WHERE u.id = $1 FOR UPDATE OF u`, id))
}

// GetByEmail loads an account by normalised e-mail address.
func GetByEmail(ctx context.Context, db database.DBTX, email string) (*User, error) {
	return scanUser(db.QueryRow(ctx, `SELECT `+userColumns+userFrom+` WHERE u.email = $1`, email))
}

func expectOne(tag pgconn.CommandTag, err error, op string) error {
	if err != nil {
		return fmt.Errorf("users: %s: %w", op, err)
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// SetPasswordHash replaces the password hash of a non-deleted account.
func SetPasswordHash(ctx context.Context, db database.DBTX, id uuid.UUID, hash string) error {
	tag, err := db.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1 AND status <> 'deleted'`, id, hash)
	return expectOne(tag, err, "set password")
}

// MarkEmailVerified records verification; a pending account becomes active.
// It is idempotent for already-verified accounts and returns ErrInvalidState
// for deleted ones.
func MarkEmailVerified(ctx context.Context, db database.DBTX, id uuid.UUID) error {
	tag, err := db.Exec(ctx, `
		UPDATE users
		SET email_verified_at = COALESCE(email_verified_at, now()),
		    status = CASE WHEN status = 'pending_verification' THEN 'active' ELSE status END
		WHERE id = $1 AND status <> 'deleted'`, id)
	if err != nil {
		return fmt.Errorf("users: verify e-mail: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidState
	}
	return nil
}

// TouchLogin records a successful login.
func TouchLogin(ctx context.Context, db database.DBTX, id uuid.UUID) error {
	tag, err := db.Exec(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, id)
	return expectOne(tag, err, "touch login")
}

// UpdateProfile applies a validated patch.
func UpdateProfile(ctx context.Context, db database.DBTX, id uuid.UUID, p ProfilePatch) error {
	var sets []string
	args := []any{id}
	set := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	switch {
	case p.ClearDisplayName:
		sets = append(sets, "display_name = NULL")
	case p.DisplayName != nil:
		set("display_name", *p.DisplayName)
	}
	if p.Locale != nil {
		set("locale", *p.Locale)
	}
	if p.Timezone != nil {
		set("timezone", *p.Timezone)
	}
	if len(sets) == 0 {
		return nil
	}
	tag, err := db.Exec(ctx, `UPDATE user_profiles SET `+strings.Join(sets, ", ")+` WHERE user_id = $1`, args...)
	return expectOne(tag, err, "update profile")
}

// SetMetadata replaces the admin metadata object.
func SetMetadata(ctx context.Context, db database.DBTX, id uuid.UUID, m map[string]any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tag, err := db.Exec(ctx, `UPDATE users SET metadata = $2::jsonb WHERE id = $1 AND status <> 'deleted'`, id, string(b))
	return expectOne(tag, err, "set metadata")
}

// Suspend moves a pending or active account to suspended.
func Suspend(ctx context.Context, db database.DBTX, id uuid.UUID, reason string) error {
	tag, err := db.Exec(ctx, `
		UPDATE users SET status = 'suspended', suspended_at = now(), suspended_reason = $2
		WHERE id = $1 AND status IN ('pending_verification', 'active')`, id, reason)
	if err != nil {
		return fmt.Errorf("users: suspend: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidState
	}
	return nil
}

// Reactivate returns a suspended account to active (if its e-mail is
// verified) or pending_verification.
func Reactivate(ctx context.Context, db database.DBTX, id uuid.UUID) error {
	tag, err := db.Exec(ctx, `
		UPDATE users
		SET status = CASE WHEN email_verified_at IS NULL THEN 'pending_verification' ELSE 'active' END,
		    suspended_at = NULL, suspended_reason = NULL
		WHERE id = $1 AND status = 'suspended'`, id)
	if err != nil {
		return fmt.Errorf("users: reactivate: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidState
	}
	return nil
}

// Anonymise deletes an account's personal data and marks it deleted. The
// row is kept so audit records and foreign keys stay meaningful.
func Anonymise(ctx context.Context, db database.DBTX, id uuid.UUID) error {
	tag, err := db.Exec(ctx, `
		UPDATE users
		SET status = 'deleted', deleted_at = now(), email = $2, password_hash = '!', metadata = '{}'::jsonb,
		    suspended_at = NULL, suspended_reason = NULL
		WHERE id = $1 AND status <> 'deleted'`, id, anonymisedEmail(id))
	if err != nil {
		return fmt.Errorf("users: anonymise: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidState
	}
	if _, err := db.Exec(ctx, `UPDATE user_profiles SET display_name = NULL, locale = 'en', timezone = 'UTC' WHERE user_id = $1`, id); err != nil {
		return fmt.Errorf("users: anonymise profile: %w", err)
	}
	return nil
}

// SearchFilter selects accounts for administrators, newest first.
type SearchFilter struct {
	EmailPrefix   string
	Status        Status
	CreatedAfter  *time.Time
	CreatedBefore *time.Time
	After         *Cursor
	Limit         int
}

// Cursor is the position after which the next page starts.
type Cursor struct {
	CreatedAt time.Time `json:"t"`
	ID        uuid.UUID `json:"id"`
}

// Search returns one page of accounts and the cursor of the next page.
func Search(ctx context.Context, db database.DBTX, f SearchFilter) ([]*User, *Cursor, error) {
	if f.Limit < 1 || f.Limit > 100 {
		return nil, nil, errors.New("users: limit must be 1-100")
	}
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.EmailPrefix != "" {
		add(`u.email LIKE $%d ESCAPE '\'`, escapeLike(strings.ToLower(f.EmailPrefix))+"%")
	}
	if f.Status != "" {
		add("u.status = $%d", string(f.Status))
	}
	if f.CreatedAfter != nil {
		add("u.created_at >= $%d", *f.CreatedAfter)
	}
	if f.CreatedBefore != nil {
		add("u.created_at < $%d", *f.CreatedBefore)
	}
	if f.After != nil {
		args = append(args, f.After.CreatedAt, f.After.ID)
		where = append(where, fmt.Sprintf("(u.created_at, u.id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	q := `SELECT ` + userColumns + userFrom
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, f.Limit+1)
	q += fmt.Sprintf(" ORDER BY u.created_at DESC, u.id DESC LIMIT $%d", len(args))
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("users: search: %w", err)
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("users: search rows: %w", err)
	}
	var next *Cursor
	if len(out) > f.Limit {
		out = out[:f.Limit]
		last := out[len(out)-1]
		next = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return out, next, nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
