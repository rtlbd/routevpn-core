package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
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
	want := map[string]int{"superadmin": total, "admin": total - 1, "support": 7, "reseller": 0, "customer": 0}
	for name, n := range want {
		if got[name] != n {
			t.Errorf("role %s has %d permissions, want %d", name, got[name], n)
		}
	}
}

// TestEntitlementConstraintsRejectInvalidState covers the Phase 3 tables:
// plans, subscriptions, devices, device keys and idempotency records.
func TestEntitlementConstraintsRejectInvalidState(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var userID, planID, subID, deviceID string
	must := func(q string, dst *string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatalf("valid row rejected (%s): %v", q, err)
		}
	}
	must(`INSERT INTO users (email, password_hash) VALUES ('ent@example.com', '!') RETURNING id`, &userID)
	must(`INSERT INTO plans (code, name, duration_days, device_limit, allowed_regions) VALUES ('basic', 'Basic', 30, 3, '{sg,us-east}') RETURNING id`, &planID)
	must(`INSERT INTO subscriptions (id, user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit, tier, allowed_regions, starts_at, ends_at)
		VALUES (gen_random_uuid(), $1, $2, 'active', 'admin', 'basic', 'Basic', 30, 3, 'standard', '{}', now(), now() + interval '30 days') RETURNING id`, &subID, userID, planID)
	must(`INSERT INTO devices (id, user_id, name, platform) VALUES (gen_random_uuid(), $1, 'Phone', 'android') RETURNING id`, &deviceID, userID)
	var keyID string
	must(`INSERT INTO device_keys (id, device_id, public_key) VALUES (gen_random_uuid(), $1, decode(repeat('11', 32), 'hex')) RETURNING id`, &keyID, deviceID)

	bad := map[string]string{
		"plan code format":           `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('Basic Plan', 'x', 30, 1)`,
		"duplicate plan code":        `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('basic', 'x', 30, 1)`,
		"plan device limit zero":     `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('p2', 'x', 30, 0)`,
		"plan duration zero":         `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('p3', 'x', 0, 1)`,
		"plan bandwidth zero":        `INSERT INTO plans (code, name, duration_days, device_limit, bandwidth_limit_bytes) VALUES ('p4', 'x', 30, 1, 0)`,
		"plan bad region":            `INSERT INTO plans (code, name, duration_days, device_limit, allowed_regions) VALUES ('p5', 'x', 30, 1, '{"US East"}')`,
		"plan null region":           `INSERT INTO plans (code, name, duration_days, device_limit, allowed_regions) VALUES ('p6', 'x', 30, 1, '{NULL}')`,
		"plan archived without time": `INSERT INTO plans (code, name, duration_days, device_limit, status) VALUES ('p7', 'x', 30, 1, 'archived')`,
		"price currency format":      `INSERT INTO plan_prices (plan_id, currency, amount_minor) VALUES ('` + planID + `', 'usd', 100)`,
		"negative price":             `INSERT INTO plan_prices (plan_id, currency, amount_minor) VALUES ('` + planID + `', 'USD', -1)`,
		"second current subscription": `INSERT INTO subscriptions (id, user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit, tier, allowed_regions, starts_at, ends_at)
			VALUES (gen_random_uuid(), '` + userID + `', '` + planID + `', 'suspended', 'admin', 'basic', 'Basic', 30, 3, 'standard', '{}', now(), now() + interval '30 days')`,
		"subscription unknown source": `INSERT INTO subscriptions (id, user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit, tier, allowed_regions, starts_at, ends_at)
			VALUES (gen_random_uuid(), '` + userID + `', '` + planID + `', 'expired', 'client', 'basic', 'Basic', 30, 3, 'standard', '{}', now(), now() + interval '1 day')`,
		"subscription ends before start": `INSERT INTO subscriptions (id, user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit, tier, allowed_regions, starts_at, ends_at, ended_at, end_reason)
			VALUES (gen_random_uuid(), '` + userID + `', '` + planID + `', 'expired', 'admin', 'basic', 'Basic', 30, 3, 'standard', '{}', now(), now() - interval '1 day', now(), 'expired')`,
		"expired without ended_at":         `UPDATE subscriptions SET status = 'expired' WHERE id = '` + subID + `'`,
		"suspended without reason":         `UPDATE subscriptions SET status = 'suspended', suspended_at = now() WHERE id = '` + subID + `'`,
		"unknown end reason":               `UPDATE subscriptions SET status = 'cancelled', ended_at = now(), end_reason = 'because' WHERE id = '` + subID + `'`,
		"expired with cancel reason":       `UPDATE subscriptions SET status = 'expired', ended_at = now(), end_reason = 'cancelled' WHERE id = '` + subID + `'`,
		"cancelled with expiry reason":     `UPDATE subscriptions SET status = 'cancelled', ended_at = now(), end_reason = 'expired' WHERE id = '` + subID + `'`,
		"snapshot plan code format":        `UPDATE subscriptions SET plan_code = 'Not A Code' WHERE id = '` + subID + `'`,
		"snapshot empty plan name":         `UPDATE subscriptions SET plan_name = '' WHERE id = '` + subID + `'`,
		"snapshot tier format":             `UPDATE subscriptions SET tier = 'Gold Tier' WHERE id = '` + subID + `'`,
		"plan duplicate region":            `INSERT INTO plans (code, name, duration_days, device_limit, allowed_regions) VALUES ('p8', 'x', 30, 1, '{sg,sg}')`,
		"device revoked_by while active":   `UPDATE devices SET revoked_by = '` + userID + `' WHERE id = '` + deviceID + `'`,
		"plan delete while referenced":     `DELETE FROM plans WHERE id = '` + planID + `'`,
		"history unknown event":            `INSERT INTO subscription_history (subscription_id, event, to_status, ends_at_after, actor_type) VALUES ('` + subID + `', 'teleported', 'active', now(), 'system')`,
		"history user actor without id":    `INSERT INTO subscription_history (subscription_id, event, to_status, ends_at_after, actor_type) VALUES ('` + subID + `', 'activated', 'active', now(), 'user')`,
		"device unknown platform":          `INSERT INTO devices (id, user_id, name, platform) VALUES (gen_random_uuid(), '` + userID + `', 'x', 'toaster')`,
		"device empty name":                `INSERT INTO devices (id, user_id, name, platform) VALUES (gen_random_uuid(), '` + userID + `', '', 'ios')`,
		"device revoked without reason":    `UPDATE devices SET status = 'revoked', revoked_at = now() WHERE id = '` + deviceID + `'`,
		"device bad app version":           `UPDATE devices SET app_version = '1.0 beta; DROP' WHERE id = '` + deviceID + `'`,
		"key wrong length":                 `INSERT INTO device_keys (id, device_id, public_key) VALUES (gen_random_uuid(), '` + deviceID + `', decode('abcd', 'hex'))`,
		"second active key for a device":   `INSERT INTO device_keys (id, device_id, public_key) VALUES (gen_random_uuid(), '` + deviceID + `', decode(repeat('22', 32), 'hex'))`,
		"public key reuse":                 `INSERT INTO device_keys (id, device_id, public_key, revoked_at, revoked_reason) VALUES (gen_random_uuid(), '` + deviceID + `', decode(repeat('11', 32), 'hex'), now(), 'rotated')`,
		"key revoked without reason":       `UPDATE device_keys SET revoked_at = now() WHERE id = '` + keyID + `'`,
		"idempotency key too short":        `INSERT INTO idempotency_keys (principal_id, method, path, key, request_hash, expires_at) VALUES ('` + userID + `', 'POST', '/x', 'short', decode(repeat('00', 32), 'hex'), now() + interval '1 day')`,
		"idempotency stores 5xx":           `INSERT INTO idempotency_keys (principal_id, method, path, key, request_hash, status, response_status, response_headers, response_body, completed_at, expires_at) VALUES ('` + userID + `', 'POST', '/x', 'key-12345678', decode(repeat('00', 32), 'hex'), 'completed', 503, '{}', '', now(), now() + interval '1 day')`,
		"idempotency completed incomplete": `INSERT INTO idempotency_keys (principal_id, method, path, key, request_hash, status, expires_at) VALUES ('` + userID + `', 'POST', '/x', 'key-87654321', decode(repeat('00', 32), 'hex'), 'completed', now() + interval '1 day')`,
	}
	for name, q := range bad {
		_, err := pool.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !strings.HasPrefix(pgErr.Code, "23") {
			t.Errorf("%s: want an integrity-constraint violation, got %v", name, err)
		}
	}

	// Subscription history is append-only.
	if _, err := pool.Exec(ctx, `INSERT INTO subscription_history (subscription_id, event, to_status, ends_at_after, actor_type) VALUES ($1, 'activated', 'active', now(), 'system')`, subID); err != nil {
		t.Fatalf("valid history row rejected: %v", err)
	}
	for _, q := range []string{`UPDATE subscription_history SET reason = 'x'`, `DELETE FROM subscription_history`, `TRUNCATE subscription_history`} {
		_, err := pool.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%q: want append-only rejection, got %v", q, err)
		}
	}
}
