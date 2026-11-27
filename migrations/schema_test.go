package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/routetechnologies/routevpn-core/internal/platform/database/dbtest"
)

// TestIdentityConstraintsRejectInvalidState proves that the database itself
// refuses states the application must never create, independent of Go code.
func TestIdentityConstraintsRejectInvalidState(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()

	const hash = `$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g`
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (email, password_hash) VALUES ('ok@example.com', $1) RETURNING id`, hash,
	).Scan(&userID); err != nil {
		t.Fatalf("valid user rejected: %v", err)
	}
	var sessionID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO user_sessions (user_id, expires_at) VALUES ($1, now() + interval '1 day') RETURNING id`, userID,
	).Scan(&sessionID); err != nil {
		t.Fatalf("valid session rejected: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO refresh_tokens (session_id, token_hash, expires_at) VALUES ($1, decode(repeat('aa', 32), 'hex'), now() + interval '1 day')`,
		sessionID); err != nil {
		t.Fatalf("valid refresh token rejected: %v", err)
	}

	bad := map[string]string{
		"upper-case email":            `INSERT INTO users (email, password_hash) VALUES ('Mixed@Example.com', '!')`,
		"duplicate email":             `INSERT INTO users (email, password_hash) VALUES ('ok@example.com', '!')`,
		"plaintext password":          `INSERT INTO users (email, password_hash) VALUES ('p@example.com', 'hunter2hunter2')`,
		"active but unverified":       `INSERT INTO users (email, password_hash, status) VALUES ('a@example.com', '!', 'active')`,
		"pending but verified":        `INSERT INTO users (email, password_hash, email_verified_at) VALUES ('b@example.com', '!', now())`,
		"suspended without timestamp": `INSERT INTO users (email, password_hash, status) VALUES ('c@example.com', '!', 'suspended')`,
		"unknown status":              `INSERT INTO users (email, password_hash, status) VALUES ('d@example.com', '!', 'banned')`,
		"metadata not an object":      `INSERT INTO users (email, password_hash, metadata) VALUES ('e@example.com', '!', '[]')`,
		"second unused refresh token for a session": `INSERT INTO refresh_tokens (session_id, token_hash, expires_at)
			VALUES ('` + sessionID + `', decode(repeat('bb', 32), 'hex'), now() + interval '1 day')`,
		"refresh token hash wrong length": `INSERT INTO refresh_tokens (session_id, token_hash, expires_at, used_at)
			VALUES ('` + sessionID + `', decode('abcd', 'hex'), now() + interval '1 day', now())`,
		"revoked session without reason": `UPDATE user_sessions SET revoked_at = now() WHERE id = '` + sessionID + `'`,
		"unknown revocation reason":      `UPDATE user_sessions SET revoked_at = now(), revoked_reason = 'because' WHERE id = '` + sessionID + `'`,
		"bad locale":                     `INSERT INTO user_profiles (user_id, locale) VALUES ('` + userID + `', 'not a locale')`,
		"bad reset purpose": `INSERT INTO password_reset_tokens (user_id, purpose, token_hash, expires_at)
			VALUES ('` + userID + `', 'magic', decode(repeat('cc', 32), 'hex'), now() + interval '1 hour')`,
		"mfa challenge attempts out of range": `INSERT INTO mfa_challenges (user_id, token_hash, expires_at, attempts)
			VALUES ('` + userID + `', decode(repeat('dd', 32), 'hex'), now() + interval '5 minutes', 11)`,
		"role name format":            `INSERT INTO roles (name) VALUES ('Has Spaces')`,
		"role permission must exist":  `INSERT INTO role_permissions (role_id, permission) SELECT id, 'nope:nope' FROM roles WHERE name = 'customer'`,
		"audit user actor without id": `INSERT INTO audit_logs (occurred_at, actor_type, action, prev_hash, hash) VALUES (now(), 'user', 'auth.login', decode(repeat('00', 32), 'hex'), decode(repeat('01', 32), 'hex'))`,
		"audit action format":         `INSERT INTO audit_logs (occurred_at, actor_type, action, prev_hash, hash) VALUES (now(), 'system', 'Login', decode(repeat('00', 32), 'hex'), decode(repeat('02', 32), 'hex'))`,
	}
	for name, q := range bad {
		_, err := pool.Exec(ctx, q)
		// Require an integrity-constraint violation (SQLSTATE class 23), so a
		// typo in the statement cannot masquerade as a passing check.
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !strings.HasPrefix(pgErr.Code, "23") {
			t.Errorf("%s: want an integrity-constraint violation, got %v", name, err)
		}
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO audit_logs (occurred_at, actor_type, action, prev_hash, hash)
		VALUES (now(), 'system', 'test.event', decode(repeat('00', 32), 'hex'), decode(repeat('01', 32), 'hex'))`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, q := range []string{
		`UPDATE audit_logs SET action = 'test.tampered'`,
		`DELETE FROM audit_logs`,
		`TRUNCATE audit_logs`,
	} {
		_, err := pool.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" || !strings.Contains(pgErr.Message, "append-only") {
			t.Errorf("%q: want append-only rejection, got %v", q, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}

func TestSystemRolesSeeded(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	rows, err := pool.Query(ctx, `
		SELECT r.name, count(rp.permission)
		FROM roles r LEFT JOIN role_permissions rp ON rp.role_id = r.id
		WHERE r.is_system GROUP BY r.name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			t.Fatal(err)
		}
		got[name] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var total int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM permissions`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"superadmin": total, "admin": total - 1, "support": 3, "reseller": 0, "customer": 0}
	for name, n := range want {
		if got[name] != n {
			t.Errorf("role %s has %d permissions, want %d", name, got[name], n)
		}
	}
}
