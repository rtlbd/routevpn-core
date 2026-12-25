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

// TestVPNSessionOriginMigration: 00081 and 00082 on a database that already
// has a session, the constraints, and the way down and up again.
func TestVPNSessionOriginMigration(t *testing.T) {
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
	if _, err := m.DownTo(ctx, 80); err != nil {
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
	count := func(q string) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	must(`
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ('o@example.com', '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(repeat('ab', 32), 'hex') FROM d RETURNING id),
		     n AS (INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		           VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg-1.example.net', 51820, 100, 1000) RETURNING id),
		     i AS (INSERT INTO ip_pools (node_id, family, cidr) SELECT id, 4, '10.72.0.0/24' FROM n RETURNING id, node_id)
		INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, activated_at)
		SELECT d.user_id, d.id, k.id, i.node_id, i.id, '10.72.0.2/32', 'active', now() FROM d, k, i`)
	const insert = `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason)
		SELECT id, user_id, device_id, node_id, now(), now(), now(), 'timeout' FROM vpn_peers`
	must(insert)

	for range 2 {
		if _, err := m.Up(ctx); err != nil {
			t.Fatalf("up with data: %v", err)
		}
		if n := count(`SELECT count(*) FROM vpn_sessions WHERE first_ip IS NULL AND first_country IS NULL AND last_ip IS NULL AND last_country IS NULL`); n != 1 {
			t.Fatalf("%d of 1 existing sessions without an address", n)
		}
		if n := count(`SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN
			('vpn_sessions_ip_pair', 'vpn_sessions_first_country_valid', 'vpn_sessions_last_country_valid')`); n != 3 {
			t.Fatalf("%d of 3 constraints validated", n)
		}
		if n := count(`SELECT count(*) FROM pg_index WHERE indisvalid AND indexrelid IN ('vpn_sessions_device_origin_idx'::regclass, 'vpn_sessions_origin_ended_idx'::regclass)`); n != 2 {
			t.Fatal("the indexes are not valid")
		}
		// What the previous release writes still fits.
		must(insert)
		must(`DELETE FROM vpn_sessions WHERE id = (SELECT max(id::text)::uuid FROM vpn_sessions)`)

		for _, tc := range []struct{ constraint, set string }{
			{"vpn_sessions_ip_pair", `first_ip = '192.0.2.1'`},
			{"vpn_sessions_ip_pair", `last_ip = '192.0.2.1'`},
			{"vpn_sessions_first_country_valid", `first_country = 'BD'`},
			{"vpn_sessions_last_country_valid", `last_country = 'BD'`},
			{"vpn_sessions_first_country_valid", `first_ip = '192.0.2.1', last_ip = '192.0.2.1', first_country = 'bd'`},
			{"vpn_sessions_last_country_valid", `first_ip = '192.0.2.1', last_ip = '192.0.2.1', last_country = 'BGD'`},
		} {
			_, err := pool.Exec(ctx, `UPDATE vpn_sessions SET `+tc.set)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.ConstraintName != tc.constraint {
				t.Errorf("%s: want %s, got %v", tc.set, tc.constraint, err)
			}
		}
		must(`UPDATE vpn_sessions SET first_ip = '192.0.2.1', last_ip = '2001:db8::1', last_country = 'BD'`)

		if _, err := m.DownTo(ctx, 80); err != nil {
			t.Fatalf("down: %v", err)
		}
		if n := count(`SELECT count(*) FROM information_schema.columns WHERE table_name = 'vpn_sessions'
			AND column_name IN ('first_ip', 'first_country', 'last_ip', 'last_country')`); n != 0 {
			t.Fatalf("%d columns left after the way down", n)
		}
		if n := count(`SELECT count(*) FROM vpn_sessions`); n != 1 {
			t.Fatalf("%d sessions after the way down, want 1", n)
		}
	}
}
