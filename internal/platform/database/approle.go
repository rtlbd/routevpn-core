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
var ErrUnsafeAppRole = errors.New("database: refusing to use a superuser, a role with CREATEROLE/CREATEDB/replication rights or server file access, a role that owns objects or belongs to other roles, or the migrating role as the application role")

// privilegedRoleSQL is true when the role %[1]s (an oid expression) has, or
// can obtain through role membership, rights beyond what the application
// needs: role attributes, or the built-in roles that read or write server
// files, run server programs, or read or write every table.
const privilegedRoleSQL = `EXISTS (SELECT 1 FROM pg_roles p WHERE pg_has_role(%[1]s, p.oid, 'MEMBER')
	AND (p.rolsuper OR p.rolcreaterole OR p.rolcreatedb OR p.rolreplication OR p.rolbypassrls
	     OR p.rolname IN ('pg_read_server_files', 'pg_write_server_files', 'pg_execute_server_program',
	                      'pg_read_all_data', 'pg_write_all_data')))`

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
	// The verifier is computed without SASLprep, which leaves printable
	// ASCII unchanged; other characters would yield a password that libpq
	// clients cannot use.
	for i := 0; i < len(password); i++ {
		if password[i] < 0x21 || password[i] > 0x7e {
			return errors.New("database: the application role password must be printable ASCII without spaces")
		}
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
		// An existing role is taken over only if it is plainly an
		// application role: not privileged, owning nothing in this database,
		// and a member of no role but the group role.
		var exists, privileged bool
		err := tx.QueryRow(ctx, `SELECT true, `+fmt.Sprintf(privilegedRoleSQL, "r.oid")+`
			OR EXISTS (SELECT 1 FROM pg_class WHERE relowner = r.oid)
			OR EXISTS (SELECT 1 FROM pg_namespace WHERE nspowner = r.oid)
			OR EXISTS (SELECT 1 FROM pg_proc WHERE proowner = r.oid)
			OR EXISTS (SELECT 1 FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid
			           WHERE m.member = r.oid AND g.rolname <> $2)
			FROM pg_roles r WHERE r.rolname = $1`, user, AppGroupRole).Scan(&exists, &privileged)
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

// TablesWithoutAppAccess lists the tables in the public schema that
// AppGroupRole cannot read. Migration 00020 sets default privileges for the
// role that runs migrations; tables created later by another role get no
// grants, and the services would fail on them.
func TablesWithoutAppAccess(ctx context.Context, db DBTX) ([]string, error) {
	rows, err := db.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
		  AND NOT has_table_privilege($1, c.oid, 'SELECT') ORDER BY 1`, AppGroupRole)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// scramIterations matches PostgreSQL's default scram_iterations.
const scramIterations = 4096

// scramVerifier returns the SCRAM-SHA-256 verifier PostgreSQL stores for a
// password (RFC 5802, RFC 7677): SCRAM-SHA-256$<iter>:<salt>$<StoredKey>:<ServerKey>.
// The password is used as is: PostgreSQL applies SASLprep, which leaves
// printable ASCII passwords (such as generated hex strings, the only kind
// EnsureAppLogin accepts) unchanged.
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
	// Privileged is true for a role that has, or can obtain through role
	// membership, superuser, CREATEROLE, CREATEDB, replication or BYPASSRLS
	// rights, server file or program access, or access to every table; or
	// that owns schema objects. Such a role is not least-privilege.
	Privileged bool
}

// CheckRole reports whether the current role is privileged.
func CheckRole(ctx context.Context, db DBTX) (RoleCheck, error) {
	var rc RoleCheck
	err := db.QueryRow(ctx, `
		SELECT current_user,
		       `+fmt.Sprintf(privilegedRoleSQL, "r.oid")+`
		       OR EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		                  WHERE n.nspname = 'public' AND pg_has_role(current_user, c.relowner, 'USAGE'))
		FROM pg_roles r WHERE r.rolname = current_user`).Scan(&rc.User, &rc.Privileged)
	return rc, err
}
