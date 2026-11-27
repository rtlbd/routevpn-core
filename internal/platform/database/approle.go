package database

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

// AppGroupRole is the NOLOGIN role that holds the application's privileges
// (migration 00020, ADR-0022). Application login roles are its members.
const AppGroupRole = "routevpn_app"

var roleName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// ValidRoleName reports whether name is an acceptable login role name:
// lower-case letters, digits and underscores, at most 63 bytes.
func ValidRoleName(name string) bool { return roleName.MatchString(name) }

// MinAppPasswordLength bounds the application role's password.
const MinAppPasswordLength = 16

// ErrUnsafeAppRole refuses to turn a privileged or the migrating role into
// the application role.
var ErrUnsafeAppRole = errors.New("database: refusing to use a superuser, a role with CREATEROLE/CREATEDB/replication rights, or the migrating role as the application role")

// EnsureAppLogin creates the login role user, or updates its password, and
// makes it a member of AppGroupRole. The password is sent as a SCRAM-SHA-256
// verifier computed here, so the plaintext never reaches the server or its
// logs. It runs in one transaction on db (usually the migrator's connection).
func EnsureAppLogin(ctx context.Context, db *pgx.Conn, user, password string) error {
	if !ValidRoleName(user) || user == AppGroupRole {
		return fmt.Errorf("database: invalid application role name %q", user)
	}
	if len(password) < MinAppPasswordLength {
		return fmt.Errorf("database: the application role password must be at least %d characters", MinAppPasswordLength)
	}
	verifier, err := scramVerifier(password)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var current string
		if err := tx.QueryRow(ctx, `SELECT current_user`).Scan(&current); err != nil {
			return err
		}
		if current == user {
			return ErrUnsafeAppRole
		}
		var exists, privileged bool
		err := tx.QueryRow(ctx, `SELECT true, rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls
			FROM pg_roles WHERE rolname = $1`, user).Scan(&exists, &privileged)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if privileged {
			return ErrUnsafeAppRole
		}
		ident := pgx.Identifier{user}.Sanitize()
		// The verifier contains only [A-Za-z0-9+/=$:-] characters, so quoting
		// it as a literal is safe; DDL cannot take bind parameters.
		lit := "'" + verifier + "'"
		if !exists {
			if _, err := tx.Exec(ctx, `CREATE ROLE `+ident+` LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD `+lit); err != nil {
				return fmt.Errorf("database: create application role: %w", err)
			}
		} else if _, err := tx.Exec(ctx, `ALTER ROLE `+ident+` LOGIN INHERIT PASSWORD `+lit); err != nil {
			return fmt.Errorf("database: update application role: %w", err)
		}
		if _, err := tx.Exec(ctx, `GRANT `+AppGroupRole+` TO `+ident); err != nil {
			return fmt.Errorf("database: grant %s: %w", AppGroupRole, err)
		}
		return nil
	})
}

// scramIterations matches PostgreSQL's default scram_iterations.
const scramIterations = 4096

// scramVerifier returns the SCRAM-SHA-256 verifier PostgreSQL stores for a
// password (RFC 5802, RFC 7677): SCRAM-SHA-256$<iter>:<salt>$<StoredKey>:<ServerKey>.
// The password is used as is: PostgreSQL applies SASLprep, which leaves
// ASCII passwords (such as generated hex strings) unchanged.
func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	clientKey := mac(salted, "Client Key")
	stored := sha256.Sum256(clientKey)
	serverKey := mac(salted, "Server Key")
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", scramIterations, b64(salt), b64(stored[:]), b64(serverKey)), nil
}

// RoleCheck describes the role a process is connected as.
type RoleCheck struct {
	User string
	// Privileged is true for a superuser or a role that owns schema objects
	// or can create roles or databases: such a role is not least-privilege.
	Privileged bool
}

// CheckRole reports whether the current role is privileged.
func CheckRole(ctx context.Context, db DBTX) (RoleCheck, error) {
	var rc RoleCheck
	err := db.QueryRow(ctx, `
		SELECT current_user,
		       r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolbypassrls
		       OR EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		                  WHERE n.nspname = 'public' AND pg_has_role(current_user, c.relowner, 'USAGE'))
		FROM pg_roles r WHERE r.rolname = current_user`).Scan(&rc.User, &rc.Privileged)
	return rc, err
}
