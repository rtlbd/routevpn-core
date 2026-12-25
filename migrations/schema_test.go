package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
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
	pool, _ := dbtest.NewMigratedOwnerPool(t) // the triggers bind even the owner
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
	want := map[string]int{"superadmin": total, "admin": total - 2, "support": 14, "reseller": 0, "customer": 0}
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

// TestNodeConstraintsRejectInvalidState covers the Phase 4 node tables.
func TestNodeConstraintsRejectInvalidState(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var nodeID, certID string
	must := func(q string, dst *string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatalf("valid row rejected (%s): %v", q, err)
		}
	}
	insertNode := `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg-1.example.net', 51820, 100, 1000) RETURNING id`
	must(insertNode, &nodeID)
	must(`INSERT INTO vpn_node_status (node_id) VALUES ($1) RETURNING node_id`, &nodeID, nodeID)
	must(`INSERT INTO vpn_node_certificates (node_id, serial, fingerprint, spki_fingerprint, issuer, not_before, not_after, issued_via)
		VALUES ($1, 'ab12', decode(repeat('01', 32), 'hex'), decode(repeat('02', 32), 'hex'), 'CN=issuing', now(), now() + interval '30 days', 'enrolment')
		RETURNING id`, &certID, nodeID)
	var tokenID string
	must(`INSERT INTO vpn_node_enrolment_tokens (node_id, token_hash, expires_at) VALUES ($1, decode(repeat('03', 32), 'hex'), now() + interval '1 hour') RETURNING id`, &tokenID, nodeID)

	n := func(col, val string) string {
		return `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps, ` + col + `)
			VALUES ('x-` + strings.ReplaceAll(col, "_", "-") + `', 'SG', 'Singapore', 'sg', 'h.example.net', 51820, 100, 1000, ` + val + `)`
	}
	hb := func(cols, vals string) string {
		return `INSERT INTO vpn_node_heartbeats (node_id, engine_status, cpu_percent, memory_used_bytes, memory_total_bytes, rx_bytes_per_sec,
			tx_bytes_per_sec, active_peers, uptime_seconds` + cols + `) VALUES ('` + nodeID + `', 'ok', 1, 1, 2, 0, 0, 0, 0` + vals + `)`
	}
	bad := map[string]string{
		"duplicate name":            insertNode,
		"name format":               `UPDATE vpn_nodes SET name = 'SG 1' WHERE id = '` + nodeID + `'`,
		"country format":            `UPDATE vpn_nodes SET country_code = 'sg' WHERE id = '` + nodeID + `'`,
		"region format":             `UPDATE vpn_nodes SET region_code = 'Asia' WHERE id = '` + nodeID + `'`,
		"host format":               `UPDATE vpn_nodes SET public_host = 'h o s t' WHERE id = '` + nodeID + `'`,
		"port range":                `UPDATE vpn_nodes SET vpn_port = 70000 WHERE id = '` + nodeID + `'`,
		"max peers range":           `UPDATE vpn_nodes SET max_peers = 0 WHERE id = '` + nodeID + `'`,
		"unknown admin state":       n("admin_state", "'paused'"),
		"enabled before enrolment":  n("admin_state", "'enabled'"),
		"enrolled without time":     n("enrolment_status", "'enrolled'"),
		"empty state reason":        n("admin_state_reason", "''"),
		"unhealthy without reason":  `UPDATE vpn_node_status SET health = 'unhealthy' WHERE node_id = '` + nodeID + `'`,
		"healthy with reason":       `UPDATE vpn_node_status SET health = 'healthy', health_reason = 'engine_down' WHERE node_id = '` + nodeID + `'`,
		"unknown health reason":     `UPDATE vpn_node_status SET health = 'unhealthy', health_reason = 'tired' WHERE node_id = '` + nodeID + `'`,
		"negative recovery count":   `UPDATE vpn_node_status SET consecutive_ok = -1 WHERE node_id = '` + nodeID + `'`,
		"agent version format":      `UPDATE vpn_node_status SET agent_version = 'v1' WHERE node_id = '` + nodeID + `'`,
		"engine backend length":     `UPDATE vpn_node_status SET engine_backend = repeat('a', 201) WHERE node_id = '` + nodeID + `'`,
		"awg version length":        `UPDATE vpn_node_status SET awg_version = repeat('1', 201) WHERE node_id = '` + nodeID + `'`,
		"second live token":         `INSERT INTO vpn_node_enrolment_tokens (node_id, token_hash, expires_at) VALUES ('` + nodeID + `', decode(repeat('04', 32), 'hex'), now() + interval '1 hour')`,
		"token hash length":         `UPDATE vpn_node_enrolment_tokens SET token_hash = decode('00', 'hex') WHERE id = '` + tokenID + `'`,
		"token used and revoked":    `UPDATE vpn_node_enrolment_tokens SET used_at = now(), revoked_at = now() WHERE id = '` + tokenID + `'`,
		"token expiry before issue": `UPDATE vpn_node_enrolment_tokens SET expires_at = created_at - interval '1 second' WHERE id = '` + tokenID + `'`,
		"reused key":                `INSERT INTO vpn_node_certificates (node_id, serial, fingerprint, spki_fingerprint, issuer, not_before, not_after, issued_via) VALUES ('` + nodeID + `', 'cd34', decode(repeat('05', 32), 'hex'), decode(repeat('02', 32), 'hex'), 'CN=issuing', now(), now() + interval '1 day', 'renewal')`,
		"duplicate fingerprint":     `INSERT INTO vpn_node_certificates (node_id, serial, fingerprint, spki_fingerprint, issuer, not_before, not_after, issued_via) VALUES ('` + nodeID + `', 'cd35', decode(repeat('01', 32), 'hex'), decode(repeat('06', 32), 'hex'), 'CN=issuing', now(), now() + interval '1 day', 'renewal')`,
		"serial format":             `UPDATE vpn_node_certificates SET serial = 'XYZ' WHERE id = '` + certID + `'`,
		"validity inverted":         `UPDATE vpn_node_certificates SET not_after = not_before WHERE id = '` + certID + `'`,
		"revoked without reason":    `UPDATE vpn_node_certificates SET revoked_at = now() WHERE id = '` + certID + `'`,
		"unknown revoke reason":     `UPDATE vpn_node_certificates SET revoked_at = now(), revoked_reason = 'whim' WHERE id = '` + certID + `'`,
		"unknown issuance":          `UPDATE vpn_node_certificates SET issued_via = 'magic' WHERE id = '` + certID + `'`,
		"heartbeat engine status":   strings.Replace(hb("", ""), "'ok'", "'fine'", 1),
		"heartbeat cpu":             strings.Replace(hb("", ""), "'ok', 1,", "'ok', 101,", 1),
		"heartbeat memory":          strings.Replace(hb("", ""), "1, 1, 2,", "1, 3, 2,", 1),
		"heartbeat empty message":   hb(", engine_message", ", ''"),
	}
	for name, q := range bad {
		_, err := pool.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !strings.HasPrefix(pgErr.Code, "23") {
			t.Errorf("%s: want an integrity-constraint violation, got %v", name, err)
		}
	}
	// The same statement shapes with valid values are accepted, so each case
	// above fails on the rule it names.
	for name, q := range map[string]string{
		"heartbeat":      hb("", ""),
		"engine backend": `UPDATE vpn_node_status SET engine_backend = repeat('a', 200), awg_version = repeat('1', 200) WHERE node_id = '` + nodeID + `'`,
		"admin state":    n("admin_state", "'maintenance'"),
		"state reason":   strings.Replace(n("admin_state_reason", "'kernel upgrade'"), "x-admin-state-reason", "x-reason", 1),
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("valid %s rejected: %v", name, err)
		}
	}
}

func TestBusinessLedgersAreAppendOnly(t *testing.T) {
	pool, _ := dbtest.NewMigratedOwnerPool(t) // the triggers bind even the owner
	ctx := context.Background()
	var userID, planID, invID, payID, resID uuid.UUID
	must := func(q string, dst *uuid.UUID, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must(`INSERT INTO users (email, password_hash, status, email_verified_at) VALUES ('ledger@example.com', '!', 'active', now()) RETURNING id`, &userID)
	must(`INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('ledger', 'Ledger', 30, 1) RETURNING id`, &planID)
	must(`INSERT INTO invoices (user_id, currency, total_minor) VALUES ($1, 'BDT', 100) RETURNING id`, &invID, userID)
	if _, err := pool.Exec(ctx, `INSERT INTO invoice_lines (invoice_id, kind, plan_id, description, quantity, unit_minor, amount_minor, duration_days)
		VALUES ($1, 'plan', $2, 'Ledger', 1, 100, 100, 30)`, invID, planID); err != nil {
		t.Fatal(err)
	}
	must(`INSERT INTO payments (invoice_id, user_id, provider, amount_minor, currency) VALUES ($1, $2, 'manual', 100, 'BDT') RETURNING id`, &payID, invID, userID)
	if _, err := pool.Exec(ctx, `INSERT INTO transactions (user_id, invoice_id, payment_id, kind, amount_minor, currency, description)
		VALUES ($1, $2, $3, 'payment', 100, 'BDT', 'Payment')`, userID, invID, payID); err != nil {
		t.Fatal(err)
	}
	must(`INSERT INTO resellers (user_id, name, currency, balance_minor) VALUES ($1, 'R', 'BDT', 100) RETURNING id`, &resID, userID)
	if _, err := pool.Exec(ctx, `INSERT INTO reseller_transactions (reseller_id, kind, amount_minor, balance_after, currency, description)
		VALUES ($1, 'credit', 100, 100, 'BDT', 'Credit')`, resID); err != nil {
		t.Fatal(err)
	}
	for table, set := range map[string]string{"transactions": "description = 'x'", "invoice_lines": "description = 'x'",
		"reseller_transactions": "description = 'x'", "usage_ledger": "reset = NOT reset"} {
		for _, q := range []string{
			`UPDATE ` + table + ` SET ` + set,
			`DELETE FROM ` + table,
			`TRUNCATE ` + table + ` CASCADE`,
		} {
			_, err := pool.Exec(ctx, q)
			var pgErr *pgconn.PgError
			if table == "usage_ledger" && !strings.HasPrefix(q, "TRUNCATE") {
				continue // no rows to fire the row triggers; checked in the catalogue below
			}
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" || !strings.Contains(pgErr.Message, "append-only") {
				t.Errorf("%q: want append-only rejection, got %v", q, err)
			}
		}
		// Row triggers for UPDATE and DELETE call ledger_reject_change(), or
		// for the usage ledger usage_ledger_guard() (retention, 00021).
		guard := "ledger_reject_change"
		if table == "usage_ledger" {
			guard = "usage_ledger_guard"
		}
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger tg JOIN pg_proc p ON p.oid = tg.tgfoid
			WHERE tg.tgrelid = $1::regclass AND p.proname = $2
			  AND tg.tgtype & 1 = 1 AND tg.tgtype & 8 = 8 AND tg.tgtype & 16 = 16`, table, guard).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: row UPDATE/DELETE trigger count %d %v", table, n, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM transactions) + (SELECT count(*) FROM invoice_lines) + (SELECT count(*) FROM reseller_transactions)`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("ledger rows after the attempts: %d %v", n, err)
	}
}

// appendOnly lists the tables the application may only read and append to.
var appendOnly = map[string]bool{
	"audit_logs": true, "subscription_history": true, "transactions": true,
	"invoice_lines": true, "reseller_transactions": true, "usage_ledger": true,
	"reseller_card_orders": true, "customer_wallet_transactions": true,
}

// readOnly lists the tables the application may only read: the schema
// version, the backup catalogue the backup scripts write (00022) and the
// backup runner's state (00043).
var readOnly = map[string]bool{"goose_db_version": true, "backup_runs": true, "backup_runner_state": true}

// updateOnly lists the tables the application may read and update but
// never insert into or delete from: the seeded rows of app_info (00037),
// backup_settings (00043), app_pages (00075) and wallet_settings (00076).
var updateOnly = map[string]bool{"app_info": true, "app_pages": true, "backup_settings": true, "wallet_settings": true}

// noDelete lists the tables the application may read, insert into and
// update but never delete from: the backup operations queue (00043), whose
// rows are the record of every backup and restore started from the
// dashboard, and the devices' fleet addresses (00050), kept for the
// device's lifetime and re-used.
var noDelete = map[string]bool{"backup_operations": true, "device_addresses": true, "vpn_fleet_health": true}

// noUpdate lists the tables the application may read, insert into and
// delete from (retention, account deletion) but never update: the connect
// history (00069, ADR-0049).
var noUpdate = map[string]bool{"device_connections": true}

// sealedColumns lists the tables the application may read, insert into and
// delete from, and update only in the named columns (no table-level
// UPDATE): the node change log (00048), whose rows are fixed once written
// except for the sealer's revision and sealed_at.
var sealedColumns = map[string][]string{"vpn_node_changes": {"revision", "sealed_at"}}

// fixedColumns are the columns of the sealedColumns tables the application
// may never update.
var fixedColumns = map[string][]string{"vpn_node_changes": {"id", "node_id", "peer_id", "generation", "kind", "priority", "created_at"}}

// insertColumns lists the tables the application may read and insert into,
// never delete from, and update only in the named columns: the fleet pools
// (00050), whose range is fixed; last_allocated_at is updatable so the
// allocator can lock the row (SELECT ... FOR UPDATE needs a column UPDATE
// grant); the reseller API keys (00073), which can only be used and
// revoked; the customer wallets and their top-ups (00076); and the automatic
// renewals (00077), which are turned off, not removed.
var insertColumns = map[string][]string{"vpn_fleet_pools": {"last_allocated_at"},
	"reseller_api_keys": {"last_used_at", "last_used_ip", "revoked_at", "revoked_by"},
	"customer_wallets":  {"balance_minor"},
	"wallet_topups":     {"status", "reject_reason", "decided_by", "decided_at"},
	"wallet_auto_renewals": {"enabled", "subscription_id", "plan_id", "agreed_minor", "currency", "agreed_days",
		"next_plan_id", "next_minor", "next_days"}}

// insertFixedColumns are the columns of the insertColumns tables the
// application may never update.
var insertFixedColumns = map[string][]string{"vpn_fleet_pools": {"id", "family", "cidr", "created_at"},
	"reseller_api_keys":    {"id", "reseller_id", "name", "key_hash", "key_hint", "scopes", "daily_limit_minor", "allowed_ips", "created_at"},
	"customer_wallets":     {"user_id", "currency", "created_at", "updated_at"},
	"wallet_topups":        {"id", "user_id", "method", "reference", "amount_minor", "currency", "recorded_by", "created_at"},
	"wallet_auto_renewals": {"user_id", "created_at", "updated_at"}}

// TestAppRolePrivileges pins the application role's privileges on every
// table (ADR-0022). A new append-only table must be added to appendOnly and
// have UPDATE and DELETE revoked in its migration; likewise readOnly,
// updateOnly, noDelete and sealedColumns.
func TestAppRolePrivileges(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	owner := dbtest.OwnerPool(t, dsn)
	ctx := context.Background()

	rows, err := owner.Query(ctx, `SELECT c.relname,
		has_table_privilege('routevpn_app', c.oid, 'SELECT'), has_table_privilege('routevpn_app', c.oid, 'INSERT'),
		has_table_privilege('routevpn_app', c.oid, 'UPDATE'), has_table_privilege('routevpn_app', c.oid, 'DELETE'),
		has_table_privilege('routevpn_app', c.oid, 'TRUNCATE'), has_table_privilege('routevpn_app', c.oid, 'REFERENCES'),
		has_table_privilege('routevpn_app', c.oid, 'TRIGGER')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for rows.Next() {
		var name string
		var sel, ins, upd, del, trunc, refs, trig bool
		if err := rows.Scan(&name, &sel, &ins, &upd, &del, &trunc, &refs, &trig); err != nil {
			t.Fatal(err)
		}
		seen++
		want := [4]bool{true, true, true, true}
		switch {
		case readOnly[name]:
			want = [4]bool{true, false, false, false}
		case appendOnly[name]:
			want = [4]bool{true, true, false, false}
		case updateOnly[name]:
			want = [4]bool{true, false, true, false}
		case noDelete[name]:
			want = [4]bool{true, true, true, false}
		case noUpdate[name]:
			want = [4]bool{true, true, false, true}
		case sealedColumns[name] != nil:
			want = [4]bool{true, true, false, true}
		case insertColumns[name] != nil:
			want = [4]bool{true, true, false, false}
		}
		if got := [4]bool{sel, ins, upd, del}; got != want || trunc || refs || trig {
			t.Errorf("%s: SELECT/INSERT/UPDATE/DELETE = %v (want %v), TRUNCATE %t, REFERENCES %t, TRIGGER %t",
				name, got, want, trunc, refs, trig)
		}
	}
	rows.Close()
	if seen < 50 {
		t.Fatalf("only %d tables checked", seen)
	}
	for table, cols := range insertColumns {
		for _, col := range cols {
			var upd bool
			if err := owner.QueryRow(ctx, `SELECT has_column_privilege('routevpn_app', $1, $2, 'UPDATE')`, table, col).Scan(&upd); err != nil || !upd {
				t.Errorf("%s.%s: UPDATE %t, want granted (%v)", table, col, upd, err)
			}
		}
		for _, col := range insertFixedColumns[table] {
			var upd bool
			if err := owner.QueryRow(ctx, `SELECT has_column_privilege('routevpn_app', $1, $2, 'UPDATE')`, table, col).Scan(&upd); err != nil || upd {
				t.Errorf("%s.%s: UPDATE %t, want refused (%v)", table, col, upd, err)
			}
		}
		var n int
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1`,
			table).Scan(&n); err != nil || n != len(cols)+len(insertFixedColumns[table]) {
			t.Errorf("%s: %d columns, the lists name %d (%v)", table, n, len(cols)+len(insertFixedColumns[table]), err)
		}
	}
	for table, cols := range sealedColumns {
		for _, col := range cols {
			var upd bool
			if err := owner.QueryRow(ctx, `SELECT has_column_privilege('routevpn_app', $1, $2, 'UPDATE')`, table, col).Scan(&upd); err != nil || !upd {
				t.Errorf("%s.%s: UPDATE %t, want granted (%v)", table, col, upd, err)
			}
		}
		for _, col := range fixedColumns[table] {
			var upd bool
			if err := owner.QueryRow(ctx, `SELECT has_column_privilege('routevpn_app', $1, $2, 'UPDATE')`, table, col).Scan(&upd); err != nil || upd {
				t.Errorf("%s.%s: UPDATE %t, want refused (%v)", table, col, upd, err)
			}
		}
		// Every column is in one of the two lists.
		var n int
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1`,
			table).Scan(&n); err != nil || n != len(cols)+len(fixedColumns[table]) {
			t.Errorf("%s: %d columns, the lists name %d (%v)", table, n, len(cols)+len(fixedColumns[table]), err)
		}
	}
	for name := range appendOnly {
		var exists bool
		if err := owner.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil || !exists {
			t.Fatalf("append-only table %s missing: %v", name, err)
		}
	}

	// What the application role is refused, whatever the triggers say.
	var user string
	if err := pool.QueryRow(ctx, `SELECT current_user`).Scan(&user); err != nil || user != dbtest.AppUser {
		t.Fatalf("connected as %q: %v", user, err)
	}
	for _, q := range []string{
		`CREATE TABLE intruder (id int)`,
		`ALTER TABLE users ADD COLUMN intruder int`,
		`DROP TABLE jobs`,
		`TRUNCATE jobs`,
		`ALTER TABLE audit_logs DISABLE TRIGGER audit_logs_no_update_delete`,
		`UPDATE audit_logs SET action = 'x'`,
		`DELETE FROM usage_ledger`,
		`DELETE FROM goose_db_version`,
		`UPDATE vpn_node_changes SET generation = generation + 1`,
		`UPDATE vpn_node_changes SET kind = 'upsert', revision = NULL`,
		`UPDATE vpn_fleet_pools SET cidr = '10.201.0.0/16'`,
		`DELETE FROM vpn_fleet_pools`,
		`DELETE FROM device_addresses`,
		`INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes) VALUES ('logical', 'forged', now(), now(), 0)`,
		`CREATE FUNCTION intruder() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE ROLE intruder`,
		`CREATE TEMP TABLE intruder (id int)`,
	} {
		_, err := pool.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%q: want insufficient_privilege, got %v", q, err)
		}
	}
	// Without grant options a GRANT only warns ("no privileges were
	// granted"): check that it had no effect.
	if _, err := pool.Exec(ctx, `GRANT SELECT ON users TO PUBLIC`); err != nil {
		t.Logf("grant refused: %v", err)
	}
	var public bool
	if err := owner.QueryRow(ctx, `SELECT has_table_privilege('public', 'users', 'SELECT')`).Scan(&public); err != nil || public {
		t.Fatalf("the application role granted access to PUBLIC: %v %v", public, err)
	}
	// Ordinary work is allowed.
	if _, err := pool.Exec(ctx, `INSERT INTO audit_logs (occurred_at, actor_type, action, prev_hash, hash)
		VALUES (now(), 'system', 'test.event', decode(repeat('00', 32), 'hex'), decode(repeat('01', 32), 'hex'))`); err != nil {
		t.Fatalf("append to the audit log: %v", err)
	}
	if _, err := pool.Exec(ctx, `SELECT max(version_id) FROM goose_db_version`); err != nil {
		t.Fatalf("read the schema version: %v", err)
	}
	// The change log's column grant lets the sealer seal a pending row;
	// the same grant would permit un-sealing it, which the seal-once
	// trigger refuses (00048; TestNodeChangesSealOnce covers the rest).
	var changeID int64
	if err := pool.QueryRow(ctx, `WITH n AS (INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
			VALUES ('priv-1', 'SG', 'Singapore', 'sg', 'priv-1.example.net', 51820, 100, 1000) RETURNING id)
		INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind) SELECT id, gen_random_uuid(), 1, 'upsert' FROM n RETURNING id`).
		Scan(&changeID); err != nil {
		t.Fatalf("write a node change: %v", err)
	}
	if tag, err := pool.Exec(ctx, `UPDATE vpn_node_changes SET revision = 1, sealed_at = now() WHERE id = $1`, changeID); err != nil ||
		tag.RowsAffected() != 1 {
		t.Fatalf("seal a node change: %v %s", err, tag)
	}
	_, err = pool.Exec(ctx, `UPDATE vpn_node_changes SET revision = NULL, sealed_at = NULL WHERE id = $1`, changeID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" || !strings.Contains(pgErr.Message, "sealed once") {
		t.Fatalf("un-seal a node change: want the seal-once refusal, got %v", err)
	}
}

// TestPruneUsageLedgerCannotBeHijacked: prune_usage_ledger runs with the
// owner's rights, so nothing the caller controls may change what it touches.
// PostgreSQL searches the caller's temporary schema first unless search_path
// lists pg_temp explicitly; a temporary "usage_ledger" with a trigger would
// then run the caller's code as the owner (found in the Phase 7 review).
// The application role cannot create temporary tables at all; this test
// grants it that right to prove the function is safe on its own.
func TestPruneUsageLedgerCannotBeHijacked(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	owner := dbtest.OwnerPool(t, dsn)
	ctx := context.Background()

	var temp bool
	if err := pool.QueryRow(ctx, `SELECT has_database_privilege(current_user, current_database(), 'TEMPORARY')`).Scan(&temp); err != nil || temp {
		t.Fatalf("the application role may create temporary tables: %v %v", temp, err)
	}
	var db string
	if err := owner.QueryRow(ctx, `SELECT current_database()`).Scan(&db); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, `GRANT TEMPORARY ON DATABASE `+pgxIdent(db)+` TO `+dbtest.AppUser); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(ctx) // temporary objects live in one session
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, q := range []string{
		`CREATE TEMP TABLE usage_ledger (id bigint, recorded_at timestamptz)`,
		`INSERT INTO pg_temp.usage_ledger VALUES (1, now() - interval '200 days')`,
		`CREATE FUNCTION pg_temp.hijack() RETURNS trigger LANGUAGE plpgsql AS
			'BEGIN RAISE EXCEPTION ''hijacked: running as %'', current_user; END'`,
		`CREATE TRIGGER hijack BEFORE DELETE ON pg_temp.usage_ledger FOR EACH ROW EXECUTE FUNCTION pg_temp.hijack()`,
	} {
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var n int64
	if err := conn.QueryRow(ctx, `SELECT prune_usage_ledger(now() - interval '100 days', 10)`).Scan(&n); err != nil {
		t.Fatalf("prune ran the caller's code: %v", err)
	}
	var left int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_temp.usage_ledger`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("the temporary table was touched: %d %v", left, err)
	}
	var cfg []string
	if err := owner.QueryRow(ctx, `SELECT proconfig FROM pg_proc WHERE proname = 'prune_usage_ledger'`).Scan(&cfg); err != nil ||
		len(cfg) != 1 || !strings.HasSuffix(cfg[0], ", pg_temp") {
		t.Fatalf("search_path of prune_usage_ledger: %v %v", cfg, err)
	}
}

func pgxIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
