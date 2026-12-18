package migrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestPasskeysMigration: after 00044 a passkey holds its constraints, a
// credential belongs to one account, removing a passkey leaves the sessions
// it started running without it, deleting the account removes its passkeys,
// the new templates are accepted, and rolling back removes everything (the
// previous release's schema comes back).
func TestPasskeysMigration(t *testing.T) {
	ctx := context.Background()
	dsn := dbtest.NewDatabase(t)
	m, err := database.NewMigratorFromURL(dsn, migrations.FS, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	refused := func(constraint, q string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, q, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Errorf("%s: want %s, got %v", q, constraint, err)
		}
	}

	var userID, other, passkey, session string
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('pk@example.com', '!') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('pk2@example.com', '!') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	const insert = `INSERT INTO user_passkeys (user_id, credential_id, public_key, name, transports, backup_eligible, backup_state, attestation_format, aaguid)
		VALUES ($1, $2, decode(repeat('ab', 77), 'hex'), $3, $4, $5, $6, $7, $8) RETURNING id`
	cred := func(b byte, n int) []byte {
		out := make([]byte, n)
		for i := range out {
			out[i] = b
		}
		return out
	}
	if err := pool.QueryRow(ctx, insert, userID, cred(1, 32), "iPhone", []string{"internal", "hybrid"}, true, true, "none", cred(0, 16)).
		Scan(&passkey); err != nil {
		t.Fatalf("valid passkey refused: %v", err)
	}

	refused("user_passkeys_credential_id_uq", insert, other, cred(1, 32), "Copy", []string{}, false, false, nil, nil)
	refused("user_passkeys_credential_id_length", insert, userID, cred(2, 15), "Short", []string{}, false, false, nil, nil)
	refused("user_passkeys_credential_id_length", insert, userID, cred(2, 1024), "Long", []string{}, false, false, nil, nil)
	refused("user_passkeys_name_length", insert, userID, cred(3, 32), "", []string{}, false, false, nil, nil)
	refused("user_passkeys_name_length", insert, userID, cred(3, 32), "12345678901234567890123456789012345678901234567890123456789012345",
		[]string{}, false, false, nil, nil)
	refused("user_passkeys_name_length", insert, userID, cred(3, 32), "line\nbreak", []string{}, false, false, nil, nil)
	refused("user_passkeys_transports_valid", insert, userID, cred(3, 32), "X", []string{"carrier-pigeon"}, false, false, nil, nil)
	refused("user_passkeys_backup_consistency", insert, userID, cred(3, 32), "X", []string{}, false, true, nil, nil)
	refused("user_passkeys_attestation_format_valid", insert, userID, cred(3, 32), "X", []string{}, false, false, "Not A Format", nil)
	refused("user_passkeys_aaguid_length", insert, userID, cred(3, 32), "X", []string{}, false, false, nil, cred(0, 15))
	refused("user_passkeys_sign_count_range", `UPDATE user_passkeys SET sign_count = -1 WHERE id = $1`, passkey)
	refused("user_passkeys_sign_count_range", `UPDATE user_passkeys SET sign_count = 4294967296 WHERE id = $1`, passkey)
	refused("user_passkeys_public_key_length", `UPDATE user_passkeys SET public_key = '\x00' WHERE id = $1`, passkey)
	refused("user_passkeys_last_used_after_creation", `UPDATE user_passkeys SET last_used_at = created_at - interval '1 day' WHERE id = $1`, passkey)
	refused("user_passkeys_user_fk", insert, "00000000-0000-0000-0000-000000000001", cred(4, 32), "X", []string{}, false, false, nil, nil)
	// A name of 64 characters that are not ASCII fits.
	must(`UPDATE user_passkeys SET name = repeat('পাস', 21) || 'ক' WHERE id = $1`, passkey)

	// A session started with the passkey loses it when the passkey goes.
	if err := pool.QueryRow(ctx, `INSERT INTO user_sessions (user_id, expires_at, passkey_id) VALUES ($1, now() + interval '1 day', $2) RETURNING id`,
		userID, passkey).Scan(&session); err != nil {
		t.Fatal(err)
	}
	refused("user_sessions_passkey_fk", `INSERT INTO user_sessions (user_id, expires_at, passkey_id) VALUES ($1, now() + interval '1 day', $1)`, userID)
	must(`DELETE FROM user_passkeys WHERE id = $1`, passkey)
	var stillThere bool
	var linked *string
	if err := pool.QueryRow(ctx, `SELECT revoked_at IS NULL, passkey_id::text FROM user_sessions WHERE id = $1`, session).Scan(&stillThere, &linked); err != nil {
		t.Fatal(err)
	}
	if !stillThere || linked != nil {
		t.Fatalf("session after the passkey was removed: active %t, passkey %v", stillThere, linked)
	}

	// Deleting the account (a hard delete; the service anonymises and
	// deletes the passkeys itself) removes its passkeys.
	must(insert[:len(insert)-len(" RETURNING id")], other, cred(5, 32), "Key", []string{"usb"}, false, false, nil, nil)
	must(`DELETE FROM users WHERE id = $1`, other)
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM user_passkeys WHERE user_id = $1`, other).Scan(&n); err != nil || n != 0 {
		t.Fatalf("passkeys of a deleted account: %d, %v", n, err)
	}

	// The notices.
	must(`INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'passkey_added', 'a', '{}')`, userID)
	must(`INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'passkey_removed', 'b', '{}')`, userID)
	refused("notifications_template_valid", `INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'passkey_renamed', 'c', '{}')`, userID)

	// Rolling back to 00043 drops the table, the column and the notices of
	// the new templates; going up again works.
	must(insert[:len(insert)-len(" RETURNING id")], userID, cred(6, 32), "Key", []string{}, false, false, nil, nil)
	if _, err := m.DownTo(ctx, 43); err != nil {
		t.Fatalf("down to 00043: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('user_passkeys') IS NOT NULL OR EXISTS (
		SELECT 1 FROM information_schema.columns WHERE table_name = 'user_sessions' AND column_name = 'passkey_id')`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("down left user_passkeys or user_sessions.passkey_id behind")
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE template LIKE 'passkey%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("passkey notices after down: %d, %v", n, err)
	}
	refused("notifications_template_valid", `INSERT INTO notifications (user_id, template, dedup_key, data) VALUES ($1, 'passkey_added', 'd', '{}')`, userID)
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
