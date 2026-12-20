package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/migrations"
)

// TestNodeSyncConstraintsRejectInvalidState: the database refuses sync
// state and change rows the application must never write (00048), each
// by the constraint named, and accepts the same shapes with valid values.
func TestNodeSyncConstraintsRejectInvalidState(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var nodeID, peerID string
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg-1.example.net', 51820, 100, 1000) RETURNING id, gen_random_uuid()`).
		Scan(&nodeID, &peerID); err != nil {
		t.Fatal(err)
	}
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("valid statement rejected (%s): %v", q, err)
		}
	}
	refused := func(name, constraint, q string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, q, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Errorf("%s: want %s, got %v", name, constraint, err)
		}
	}
	must(`INSERT INTO vpn_node_sync (node_id, desired_revision, sent_revision, durable_revision, snapshot_revision) VALUES ($1, 10, 9, 8, 5)`, nodeID)
	sync := func(set string) string {
		return `UPDATE vpn_node_sync SET ` + set + ` WHERE node_id = '` + nodeID + `'`
	}
	for name, c := range map[string][2]string{
		"negative desired":         {"vpn_node_sync_revisions_valid", sync("desired_revision = -1, sent_revision = 0, durable_revision = 0, snapshot_revision = 0")},
		"sent beyond desired":      {"vpn_node_sync_revisions_valid", sync("sent_revision = 11")},
		"durable beyond desired":   {"vpn_node_sync_revisions_valid", sync("durable_revision = 11")},
		"snapshot beyond desired":  {"vpn_node_sync_revisions_valid", sync("snapshot_revision = 11")},
		"snapshot id without rev":  {"vpn_node_sync_snapshot_valid", sync("snapshot_id = gen_random_uuid()")},
		"snapshot rev without id":  {"vpn_node_sync_snapshot_valid", sync("snapshot_target_revision = 3")},
		"snapshot target too high": {"vpn_node_sync_snapshot_valid", sync("snapshot_id = gen_random_uuid(), snapshot_target_revision = 11")},
		"unknown full reason":      {"vpn_node_sync_full_reason_valid", sync("last_full_reason = 'whim', last_full_at = now()")},
		"full reason without time": {"vpn_node_sync_full_consistency", sync("last_full_reason = 'admin'")},
		"full time without reason": {"vpn_node_sync_full_consistency", sync("last_full_at = now()")},
		"unknown requested reason": {"vpn_node_sync_full_requested_reason_valid", sync("full_requested_reason = 'whim', full_requested_at = now()")},
		"requested without time":   {"vpn_node_sync_full_requested_consistency", sync("full_requested_reason = 'admin'")},
		"request time, no reason":  {"vpn_node_sync_full_requested_consistency", sync("full_requested_at = now()")},
		"second sync row":          {"vpn_node_sync_pkey", `INSERT INTO vpn_node_sync (node_id) VALUES ('` + nodeID + `')`},
		"sync row of unknown node": {"vpn_node_sync_node_id_fkey", `INSERT INTO vpn_node_sync (node_id) VALUES (gen_random_uuid())`},
	} {
		refused(name, c[0], c[1])
	}
	// Both reason columns take the same seven reasons.
	for _, reason := range []string{"cursor_unknown", "cursor_pruned", "cursor_regressed", "node_mismatch", "digest_mismatch",
		"agent_request", "admin"} {
		must(sync("last_full_reason = $1, last_full_at = now()"), reason)
		must(sync("full_requested_reason = $1, full_requested_at = now()"), reason)
	}
	for _, reason := range []string{"", "Admin", "digest", "cursor_unknown "} {
		refused("last_full_reason "+reason, "vpn_node_sync_full_reason_valid", sync("last_full_reason = $1, last_full_at = now()"), reason)
		refused("full_requested_reason "+reason, "vpn_node_sync_full_requested_reason_valid",
			sync("full_requested_reason = $1, full_requested_at = now()"), reason)
	}
	must(sync("full_requested_reason = NULL, full_requested_at = NULL, store_id = gen_random_uuid()"))
	must(sync("snapshot_id = gen_random_uuid(), snapshot_target_revision = 10, last_full_reason = 'cursor_pruned', last_full_at = now()"))

	now := time.Now()
	change := `INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind, priority, revision, sealed_at) VALUES ($1, $2, $3, $4, $5, $6, $7)`
	must(change, nodeID, peerID, 1, "upsert", 0, nil, nil)
	must(change, nodeID, peerID, 2, "remove", 1, 1, now)
	for name, c := range map[string]struct {
		constraint string
		args       []any
	}{
		"unknown kind":           {"vpn_node_changes_kind_valid", []any{nodeID, peerID, 1, "move", 0, nil, nil}},
		"unknown priority":       {"vpn_node_changes_priority_valid", []any{nodeID, peerID, 1, "upsert", 2, nil, nil}},
		"generation zero":        {"vpn_node_changes_generation_positive", []any{nodeID, peerID, 0, "upsert", 0, nil, nil}},
		"revision not sealed":    {"vpn_node_changes_sealed_consistency", []any{nodeID, peerID, 1, "upsert", 0, 2, nil}},
		"sealed without rev":     {"vpn_node_changes_sealed_consistency", []any{nodeID, peerID, 1, "upsert", 0, nil, now}},
		"revision zero":          {"vpn_node_changes_sealed_consistency", []any{nodeID, peerID, 1, "upsert", 0, 0, now}},
		"revision used twice":    {"vpn_node_changes_node_revision_uq", []any{nodeID, peerID, 3, "remove", 1, 1, now}},
		"change of unknown node": {"vpn_node_changes_node_id_fkey", []any{"00000000-0000-0000-0000-000000000001", peerID, 1, "upsert", 0, nil, nil}},
	} {
		refused(name, c.constraint, change, c.args...)
	}
	// Any number of rows wait unsealed (revision NULL).
	must(change, nodeID, peerID, 3, "remove", 1, nil, nil)

	// The peer's apply failure columns (NOT VALID CHECKs, enforced on
	// writes).
	var keyID, devID, userID, poolID string
	if err := pool.QueryRow(ctx, `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ('sync@example.com', '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(repeat('07', 32), 'hex') FROM d RETURNING id, device_id),
		     p AS (INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.8.0.0/24') RETURNING id)
		SELECT k.id, d.id, d.user_id, p.id FROM d JOIN k ON k.device_id = d.id, p`, nodeID).Scan(&keyID, &devID, &userID, &poolID); err != nil {
		t.Fatal(err)
	}
	must(`INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address) VALUES ($1, $2, $3, $4, $5, '10.8.0.2/32')`,
		userID, devID, keyID, nodeID, poolID)
	refused("apply error too long", "vpn_peers_last_apply_error_length",
		`UPDATE vpn_peers SET last_apply_error = repeat('x', 501), apply_failed_at = now()`)
	refused("apply error without time", "vpn_peers_apply_failure_consistency", `UPDATE vpn_peers SET last_apply_error = 'no'`)
	refused("apply failure time without text", "vpn_peers_apply_failure_consistency", `UPDATE vpn_peers SET apply_failed_at = now()`)
	must(`UPDATE vpn_peers SET last_apply_error = repeat('x', 500), apply_failed_at = now()`)
	must(`UPDATE vpn_peers SET last_apply_error = NULL, apply_failed_at = NULL`)
}

// TestNodeChangesSealOnce: a change row is sealed exactly once (00048,
// trigger vpn_node_changes_seal_once): revision NULL to a value with
// sealed_at, nothing else changed. The application role's column grant
// permits UPDATE of revision and sealed_at; the trigger refuses every
// other use of it, and refuses the owner too.
func TestNodeChangesSealOnce(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	owner := dbtest.OwnerPool(t, dsn)
	ctx := context.Background()
	var user string
	if err := pool.QueryRow(ctx, `SELECT current_user`).Scan(&user); err != nil || user != dbtest.AppUser {
		t.Fatalf("connected as %q: %v", user, err)
	}
	var nodeID string
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg-1.example.net', 51820, 100, 1000) RETURNING id`).Scan(&nodeID); err != nil {
		t.Fatal(err)
	}
	pending := func() int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind)
			VALUES ($1, gen_random_uuid(), 1, 'upsert') RETURNING id`, nodeID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	refusedBySeal := func(db *pgxpool.Pool, name, set string, id int64) {
		t.Helper()
		tag, err := db.Exec(ctx, `UPDATE vpn_node_changes SET `+set+` WHERE id = $1`, id)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" || !strings.Contains(pgErr.Message, "sealed once") {
			t.Errorf("%s: want the seal-once refusal, got %v (%s)", name, err, tag)
		}
	}

	sealed := pending()
	if tag, err := pool.Exec(ctx, `UPDATE vpn_node_changes SET revision = 1, sealed_at = now() WHERE id = $1`, sealed); err != nil ||
		tag.RowsAffected() != 1 {
		t.Fatalf("seal a pending row: %v %s", err, tag)
	}
	open := pending()
	for _, c := range []struct{ name, set string }{
		{"un-seal", "revision = NULL, sealed_at = NULL"},
		{"re-seal", "revision = 2, sealed_at = now()"},
		{"re-seal, keep sealed_at", "revision = 2"},
		{"move sealed_at", "sealed_at = sealed_at + interval '1 second'"},
		{"rewrite unchanged", "revision = revision, sealed_at = sealed_at"},
	} {
		refusedBySeal(pool, c.name, c.set, sealed)
	}
	for _, c := range []struct{ name, set string }{
		{"seal without sealed_at", "revision = 2"},
		{"sealed_at without revision", "sealed_at = now()"},
		{"stay pending", "revision = NULL"},
	} {
		refusedBySeal(pool, c.name, c.set, open)
	}
	// The owner bypasses the column grant, not the trigger.
	for _, c := range []struct{ name, set string }{
		{"owner un-seal", "revision = NULL, sealed_at = NULL"},
		{"owner changes kind", "kind = 'remove'"},
	} {
		refusedBySeal(owner, c.name, c.set, sealed)
	}
	refusedBySeal(owner, "owner seals and changes generation", "revision = 2, sealed_at = now(), generation = 9", open)
	refusedBySeal(owner, "owner seals and changes created_at", "revision = 2, sealed_at = now(), created_at = now() - interval '1 day'", open)

	var got []string
	if err := pool.QueryRow(ctx, `SELECT array_agg(COALESCE(revision::text, 'pending') || ':' || generation || ':' || kind ORDER BY id)
		FROM vpn_node_changes`).Scan(&got); err != nil || strings.Join(got, ",") != "1:1:upsert,pending:1:upsert" {
		t.Fatalf("rows after the attempts: %v %v", got, err)
	}
	// Deleting stays allowed (retention), sealed or pending.
	if tag, err := pool.Exec(ctx, `DELETE FROM vpn_node_changes WHERE id IN ($1, $2)`, sealed, open); err != nil || tag.RowsAffected() != 2 {
		t.Fatalf("delete: %v %s", err, tag)
	}

	// The trigger is a BEFORE UPDATE row trigger calling the function.
	var n int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM pg_trigger tg JOIN pg_proc p ON p.oid = tg.tgfoid
		WHERE tg.tgrelid = 'vpn_node_changes'::regclass AND tg.tgname = 'vpn_node_changes_seal_once'
		  AND p.proname = 'vpn_node_changes_seal_once' AND tg.tgenabled = 'O'
		  AND tg.tgtype = 1 | 2 | 16`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("seal-once trigger: %d %v", n, err)
	}
}

// TestNodeChangesPeerGenerationIndex: the Phase 2B mailbox fallback looks
// change rows up by (peer_id, generation).
func TestNodeChangesPeerGenerationIndex(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	var def string
	if err := pool.QueryRow(context.Background(), `SELECT indexdef FROM pg_indexes
		WHERE tablename = 'vpn_node_changes' AND indexname = 'vpn_node_changes_peer_generation_idx'`).Scan(&def); err != nil ||
		!strings.HasSuffix(def, "USING btree (peer_id, generation)") {
		t.Fatalf("vpn_node_changes_peer_generation_idx: %q %v", def, err)
	}
}

// TestNodeSyncMigrationDown: rolling 00048 back drops the tables, the
// seal-once function and the peer columns and keeps the peers.
func TestNodeSyncMigrationDown(t *testing.T) {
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
	if _, err := m.DownTo(ctx, 47); err != nil {
		t.Fatal(err)
	}
	var tables, cols, funcs int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pg_class WHERE relname IN ('vpn_node_sync', 'vpn_node_changes', 'vpn_node_changes_peer_generation_idx')),
		(SELECT count(*) FROM information_schema.columns WHERE table_name = 'vpn_peers' AND column_name IN ('last_apply_error', 'apply_failed_at')),
		(SELECT count(*) FROM pg_proc WHERE proname = 'vpn_node_changes_seal_once')`).
		Scan(&tables, &cols, &funcs); err != nil || tables != 0 || cols != 0 || funcs != 0 {
		t.Fatalf("after rollback: %d tables/indexes, %d columns, %d functions, %v", tables, cols, funcs, err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pg_class WHERE relname IN ('vpn_node_sync', 'vpn_node_changes', 'vpn_node_changes_peer_generation_idx')),
		(SELECT count(*) FROM pg_trigger WHERE tgname = 'vpn_node_changes_seal_once')`).Scan(&tables, &funcs); err != nil || tables != 3 || funcs != 1 {
		t.Fatalf("after up again: %d tables/indexes, %d triggers, %v", tables, funcs, err)
	}
}
