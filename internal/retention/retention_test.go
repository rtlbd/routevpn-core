package retention_test

import (
	"context"
	"crypto/rand"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/retention"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Integration tests: they skip without ROUTEVPN_TEST_DATABASE_URL
// (make test-integration). The rules' basic behaviour and the usage-ledger
// guard are covered by TestDataRetention in internal/vpn; these tests pin
// the window boundaries at the configured minimums and the tables that
// are never pruned.

// minimum is the shortest retention the configuration accepts
// (internal/platform/config: 90 days for the usage ledger, 1 for the
// System page's samples and the node change log, 7 for the rest).
var minimum = config.RetentionConfig{UsageLedgerDays: 90, NotificationsDays: 7, PaymentEventsDays: 7, VPNSessionsDays: 7, PeerEventsDays: 7,
	NodeChangesDays: 1, SystemSamplesDays: 1, DeviceConnectionsDays: 7}

func ptr[T any](v T) *T { return &v }

type fixture struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	owner *pgxpool.Pool
	user  uuid.UUID
	sub   uuid.UUID
	node  uuid.UUID
	dev   uuid.UUID
	peer  uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, url := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, ctx: context.Background(), pool: pool, owner: dbtest.OwnerPool(t, url)}
	rbac := admin.Repository{}
	boss := f.newUser()
	if err := rbac.GrantRole(f.ctx, pool, boss, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	perms, err := rbac.UserPermissions(f.ctx, pool, boss)
	if err != nil {
		t.Fatal(err)
	}
	actor := &authctx.Principal{UserID: boss, Permissions: perms}
	plan, err := plans.NewService(pool).Create(f.ctx, actor, "monthly", plans.Fields{Name: ptr("Monthly"), DurationDays: ptr(30), DeviceLimit: ptr(3)})
	if err != nil {
		t.Fatal(err)
	}
	f.user = f.newUser()
	sub, err := subscriptions.NewService(pool, users.NewService(pool, rbac, auth.Repository{}, rbac), logger.Discard(), nil).
		Grant(f.ctx, actor, f.user, plan.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	f.sub = sub.ID

	f.exec(`INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
		VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg-1.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled')`)
	f.scan(&f.node, `SELECT id FROM vpn_nodes WHERE name = 'sg-1'`)
	var poolID uuid.UUID
	f.scan(&poolID, `INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, $2) RETURNING id`, f.node, netip.MustParsePrefix("10.66.0.0/24"))
	f.scan(&f.dev, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'Phone', 'android') RETURNING id`, f.user)
	key := make([]byte, 32)
	_, _ = rand.Read(key) // crypto/rand.Read never fails
	var keyID uuid.UUID
	f.scan(&keyID, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, $2) RETURNING id`, f.dev, key)
	f.scan(&f.peer, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, activated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', now()) RETURNING id`,
		f.user, f.dev, keyID, f.node, poolID, netip.MustParsePrefix("10.66.0.2/32"))
	return f
}

func (f *fixture) newUser() uuid.UUID {
	f.t.Helper()
	u, err := users.Create(f.ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(f.ctx, f.pool, u.ID); err != nil {
		f.t.Fatal(err)
	}
	return u.ID
}

// exec and scan use the owner: fixtures back-date rows in tables the
// application role may only append to.
func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.owner.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) scan(dst any, q string, args ...any) {
	f.t.Helper()
	if err := f.owner.QueryRow(f.ctx, q, args...).Scan(dst); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	f.scan(&n, q, args...)
	return n
}

func (f *fixture) run(cfg config.RetentionConfig) map[string]int64 {
	f.t.Helper()
	svc, err := retention.New(f.pool, cfg, logger.Discard(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	out, err := svc.Run(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// With the shortest windows the configuration allows, rows a day inside
// the window stay and rows a day outside go; rows still in use (pending
// notifications, unprocessed events, open sessions) stay at any age.
func TestRetentionWindowBoundaries(t *testing.T) {
	f := newFixture(t)
	// Usage ledger (90 days): 89 days stays, 91 goes.
	for i, age := range []int{89, 91} {
		f.exec(`INSERT INTO usage_ledger (peer_id, user_id, device_id, node_id, epoch, sequence, rx_bytes, tx_bytes, recorded_at)
			VALUES ($1, $2, $3, $4, 0, $5, 1, 1, now() - make_interval(days => $6))`, f.peer, f.user, f.dev, f.node, i+1, age)
	}
	// Notifications (7 days): every finished status goes after the window;
	// pending ones stay.
	for _, n := range []struct {
		key, status string
		age         int
	}{
		{"sent-6", "sent", 6}, {"sent-8", "sent", 8}, {"failed-8", "failed", 8}, {"skipped-8", "skipped", 8}, {"pending-30", "pending", 30},
	} {
		f.exec(`INSERT INTO notifications (user_id, template, dedup_key, status, sent_at, created_at)
			VALUES ($1, 'payment_receipt', $2, $3::text, CASE WHEN $3::text = 'sent' THEN now() END, now() - make_interval(days => $4))`,
			f.user, n.key, n.status, n.age)
	}
	// Payment events (7 days, by processing time).
	f.exec(`INSERT INTO payment_events (provider, provider_event_id, type, provider_ref, received_at, processed_at, outcome) VALUES
		('testpay', 'e-6', 'payment.succeeded', 'r', now() - interval '6 days', now() - interval '6 days', 'succeeded'),
		('testpay', 'e-8', 'payment.failed', 'r', now() - interval '8 days', now() - interval '8 days', 'failed'),
		('testpay', 'e-unprocessed', 'payment.succeeded', 'r', now() - interval '30 days', NULL, NULL)`)
	// Sessions (7 days, by end time): ended 6 and 8 days ago, and one open
	// since 30 days ago (silent, but not yet swept).
	f.exec(`INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason) VALUES
		($1, $2, $3, $4, now() - interval '9 days', now() - interval '9 days', now() - interval '6 days', 'timeout'),
		($1, $2, $3, $4, now() - interval '10 days', now() - interval '10 days', now() - interval '8 days', 'peer_revoked'),
		($1, $2, $3, $4, now() - interval '30 days', now() - interval '30 days', NULL, NULL)`, f.peer, f.user, f.dev, f.node)
	// Peer events (7 days).
	f.exec(`INSERT INTO vpn_peer_events (peer_id, event, to_status, generation, created_at) VALUES
		($1, 'requested', 'provisioning', 1, now() - interval '6 days'),
		($1, 'activated', 'active', 1, now() - interval '8 days')`, f.peer)
	// Node changes (1 day) of a node without a sync row: 23 hours stays,
	// 25 goes.
	for _, age := range []string{"23 hours", "25 hours"} {
		f.exec(`INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind, created_at)
			VALUES ($1, $2, 1, 'upsert', now() - $3::interval)`, f.node, f.peer, age)
	}
	// The Core server's samples (1 day): 23 hours stays, 25 goes.
	for _, age := range []string{"23 hours", "25 hours"} {
		f.exec(`INSERT INTO core_host_samples (sampled_at, cpu_percent, load_1m, load_5m, load_15m, memory_used_bytes,
			memory_total_bytes, swap_used_bytes, swap_total_bytes)
			VALUES (date_bin('1 minute', now() - $1::interval, timestamptz '2000-01-01 00:00:00+00'), 1, 0, 0, 0, 1, 2, 0, 0)`, age)
	}

	out := f.run(minimum)
	want := map[string]int64{"usage_ledger": 1, "notifications": 3, "payment_events": 1, "vpn_sessions": 1, "vpn_peer_events": 1,
		"vpn_node_changes": 1, "core_host_samples": 1}
	for table, n := range want {
		if out[table] != n {
			t.Errorf("%s: deleted %d, want %d (all: %v)", table, out[table], n, out)
		}
	}
	for q, n := range map[string]int{
		`SELECT count(*) FROM usage_ledger WHERE recorded_at > now() - interval '90 days'`:                 1,
		`SELECT count(*) FROM notifications WHERE dedup_key IN ('sent-6', 'pending-30')`:                   2,
		`SELECT count(*) FROM notifications`:                                                               2,
		`SELECT count(*) FROM payment_events WHERE provider_event_id IN ('e-6', 'e-unprocessed')`:          2,
		`SELECT count(*) FROM payment_events`:                                                              2,
		`SELECT count(*) FROM vpn_sessions WHERE ended_at IS NULL OR ended_at > now() - interval '7 days'`: 2,
		`SELECT count(*) FROM vpn_sessions`:                                                                2,
		`SELECT count(*) FROM vpn_peer_events WHERE event = 'requested'`:                                   1,
		`SELECT count(*) FROM vpn_peer_events`:                                                             1,
		`SELECT count(*) FROM vpn_node_changes WHERE created_at > now() - interval '1 day'`:                1,
		`SELECT count(*) FROM vpn_node_changes`:                                                            1,
		`SELECT count(*) FROM core_host_samples WHERE sampled_at > now() - interval '1 day'`:               1,
		`SELECT count(*) FROM core_host_samples`:                                                           1,
	} {
		if got := f.count(q); got != n {
			t.Errorf("%s = %d, want %d", q, got, n)
		}
	}
	// Nothing is left to delete, and every table is reported.
	again := f.run(minimum)
	if len(again) != 10 {
		t.Fatalf("second run: %v", again)
	}
	for table, n := range again {
		if n != 0 {
			t.Errorf("second run deleted %d from %s", n, table)
		}
	}
}

// Ancient rows in the tables that are never pruned survive a run with the
// shortest windows, while an ancient usage-ledger row in the same run is
// pruned (so the run did work).
func TestRetentionNeverPrunesProtectedTables(t *testing.T) {
	f := newFixture(t)
	const ancient = `now() - interval '1000 days'`

	// Money: an invoice with its line, a payment, and payment and refund
	// ledger rows, all 1000 days old.
	var inv, pay uuid.UUID
	f.scan(&inv, `INSERT INTO invoices (user_id, status, currency, total_minor, created_at, updated_at, paid_at, refunded_at)
		VALUES ($1, 'refunded', 'BDT', 30000, `+ancient+`, `+ancient+`, `+ancient+`, `+ancient+`) RETURNING id`, f.user)
	f.exec(`INSERT INTO invoice_lines (invoice_id, kind, plan_id, description, quantity, unit_minor, amount_minor, duration_days)
		SELECT $1, 'plan', plan_id, 'Monthly, 30 days', 1, 30000, 30000, 30 FROM subscriptions WHERE id = $2`, inv, f.sub)
	f.scan(&pay, `INSERT INTO payments (invoice_id, user_id, provider, amount_minor, currency, status, received_minor, received_currency,
			refunded_minor, created_at, updated_at, succeeded_at)
		VALUES ($1, $2, 'manual', 30000, 'BDT', 'refunded', 30000, 'BDT', 30000, `+ancient+`, `+ancient+`, `+ancient+`) RETURNING id`, inv, f.user)
	f.exec(`INSERT INTO transactions (user_id, invoice_id, payment_id, kind, amount_minor, currency, description, created_at) VALUES
		($1, $2, $3, 'payment', 30000, 'BDT', 'payment', `+ancient+`),
		($1, $2, $3, 'refund', -30000, 'BDT', 'refund', `+ancient+`)`, f.user, inv, pay)
	// History and audit.
	f.exec(`INSERT INTO subscription_history (subscription_id, event, from_status, to_status, ends_at_after, actor_type, occurred_at)
		VALUES ($1, 'extended', 'active', 'active', now(), 'system', `+ancient+`)`, f.sub)
	prev, hash := make([]byte, 32), make([]byte, 32)
	_, _ = rand.Read(prev) // crypto/rand.Read never fails
	_, _ = rand.Read(hash)
	f.exec(`INSERT INTO audit_logs (occurred_at, actor_type, action, prev_hash, hash) VALUES (`+ancient+`, 'system', 'test.ancient_entry', $1, $2)`,
		prev, hash)
	// Usage totals and counters.
	f.exec(`INSERT INTO usage_daily (user_id, device_id, day, rx_bytes, tx_bytes) VALUES ($1, $2, (`+ancient+`)::date, 1, 1)`, f.user, f.dev)
	f.exec(`INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes, updated_at) VALUES ($1, 0, 2, NULL, `+ancient+`)`, f.sub)
	f.exec(`INSERT INTO usage_counters (peer_id, epoch, sequence, rx_bytes, tx_bytes, reported_at) VALUES ($1, 0, 1, 1, 1, `+ancient+`)`, f.peer)
	// The control: an ancient ledger row that must go.
	f.exec(`INSERT INTO usage_ledger (peer_id, user_id, device_id, node_id, epoch, sequence, rx_bytes, tx_bytes, recorded_at)
		VALUES ($1, $2, $3, $4, 0, 1, 1, 1, `+ancient+`)`, f.peer, f.user, f.dev, f.node)

	protected := []string{"invoices", "invoice_lines", "payments", "transactions", "subscriptions", "subscription_history",
		"audit_logs", "usage_daily", "usage_terms", "usage_counters", "vpn_peers", "devices", "users"}
	before := map[string]int{}
	for _, table := range protected {
		before[table] = f.count(`SELECT count(*) FROM ` + table)
		if before[table] == 0 {
			t.Fatalf("fixture left %s empty", table)
		}
	}

	if out := f.run(minimum); out["usage_ledger"] != 1 {
		t.Fatalf("the ancient ledger row was not pruned: %v", out)
	}
	for _, table := range protected {
		if n := f.count(`SELECT count(*) FROM ` + table); n != before[table] {
			t.Errorf("%s: %d rows, had %d", table, n, before[table])
		}
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'test.ancient_entry'`); n != 1 {
		t.Errorf("ancient audit entry: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM transactions WHERE created_at < now() - interval '999 days'`); n != 2 {
		t.Errorf("ancient ledger rows: %d", n)
	}
}

// TestNodeChangesRetentionGuard: the node change log is pruned by age
// except what a node needs (ADR-0048 decisions 8 and 27). A node in
// contact within the window keeps every change it has not durably stored;
// a node away longer, or one that stored them, loses its old sealed
// changes (it gets a full snapshot when it returns); a pending change of a
// sync node is never pruned (it has no revision, so its loss could not be
// noticed); a node without a sync row loses old rows of any kind.
func TestNodeChangesRetentionGuard(t *testing.T) {
	f := newFixture(t)
	node := func(name, heartbeat string) uuid.UUID {
		var id uuid.UUID
		f.scan(&id, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
			VALUES ($1, 'SG', 'Singapore', 'sg', 'h.example.net', 51820, 100, 1000) RETURNING id`, name)
		f.exec(`INSERT INTO vpn_node_status (node_id, last_heartbeat_at) VALUES ($1, now() - $2::interval)`, id, heartbeat)
		return id
	}
	// rows inserts one change per revision (0 = pending), aged days.
	rows := func(nodeID uuid.UUID, days int, revisions ...int) {
		for _, rev := range revisions {
			var r *int
			if rev > 0 {
				r = ptr(rev)
			}
			f.exec(`INSERT INTO vpn_node_changes (node_id, revision, peer_id, generation, kind, created_at, sealed_at)
				VALUES ($1, $2, $3, 1, 'remove', now() - make_interval(days => $4),
				        CASE WHEN $2::bigint IS NOT NULL THEN now() - make_interval(days => $4) END)`, nodeID, r, f.peer, days)
		}
	}
	active := node("active-1", "1 day")   // in contact within the window
	away := node("away-1", "8 days")      // last contact before the window
	never := node("never-1", "0 seconds") // heartbeat erased below (a re-enrolment)
	f.exec(`UPDATE vpn_node_status SET last_heartbeat_at = NULL WHERE node_id = $1`, never)
	plain := node("plain-1", "1 hour") // no sync row: the mailbox path
	f.exec(`INSERT INTO vpn_node_sync (node_id, desired_revision, durable_revision) VALUES ($1, 4, 2), ($2, 2, 0), ($3, 1, 0)`,
		active, away, never)

	rows(active, 8, 1, 2, 3, 4, 0) // 1, 2 stored; 3, 4 not yet; one pending
	rows(active, 1, 0)             // inside the window
	rows(away, 8, 1, 2, 0)
	rows(never, 8, 1, 0)
	rows(plain, 8, 0, 0)
	rows(plain, 1, 0)

	out := f.run(config.RetentionConfig{NodeChangesDays: 7})
	if len(out) != 1 || out["vpn_node_changes"] != 2+2+1+2 {
		t.Fatalf("deleted %v, want 7 node changes", out)
	}
	left := func(nodeID uuid.UUID) []string {
		t.Helper()
		var got []string
		f.scan(&got, `SELECT COALESCE(array_agg(COALESCE(revision::text, 'pending') ORDER BY id), '{}') FROM vpn_node_changes WHERE node_id = $1`, nodeID)
		return got
	}
	for _, c := range []struct {
		name string
		node uuid.UUID
		want []string
	}{
		{"active node: unstored and pending kept, stored pruned", active, []string{"3", "4", "pending", "pending"}},
		{"node away: sealed pruned, pending kept", away, []string{"pending"}},
		{"node never seen: sealed pruned, pending kept", never, []string{"pending"}},
		{"node without sync row: old rows pruned", plain, []string{"pending"}},
	} {
		if got := left(c.node); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: left %v, want %v", c.name, got, c.want)
		}
	}
	// Once the node has stored them, they go too; nothing else changes.
	f.exec(`UPDATE vpn_node_sync SET durable_revision = 4 WHERE node_id = $1`, active)
	if out := f.run(config.RetentionConfig{NodeChangesDays: 7}); out["vpn_node_changes"] != 2 {
		t.Fatalf("after the receipt: %v", out)
	}
	if got := left(active); strings.Join(got, ",") != "pending,pending" {
		t.Errorf("active node after the receipt: %v", got)
	}
}

// TestNodeChangesRetentionCap: a sealed change older than four windows is
// pruned whatever its node, so a node that heartbeats but never stores
// cannot grow the log without bound (it gets a cursor_pruned snapshot);
// sealed changes younger than that stay, and pending changes of a sync
// node stay at any age (ADR-0048).
func TestNodeChangesRetentionCap(t *testing.T) {
	f := newFixture(t)
	var node uuid.UUID
	f.scan(&node, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('stuck-1', 'SG', 'Singapore', 'sg', 'h.example.net', 51820, 100, 1000) RETURNING id`)
	// In contact a minute ago, never stored anything.
	f.exec(`INSERT INTO vpn_node_status (node_id, last_heartbeat_at) VALUES ($1, now() - interval '1 minute')`, node)
	f.exec(`INSERT INTO vpn_node_sync (node_id, desired_revision, durable_revision) VALUES ($1, 4, 0)`, node)
	// Window 7 days, cap 28 days. Revisions 1-4 sealed, aged 8 days, 27
	// days 23 hours, 28 days 1 hour and 100 days; two pending rows aged 29
	// and 100 days.
	for _, c := range []struct {
		rev *int
		age string
	}{
		{ptr(4), "8 days"}, {ptr(3), "27 days 23 hours"}, {ptr(2), "28 days 1 hour"}, {ptr(1), "100 days"},
		{nil, "29 days"}, {nil, "100 days"},
	} {
		f.exec(`INSERT INTO vpn_node_changes (node_id, revision, peer_id, generation, kind, created_at, sealed_at)
			VALUES ($1, $2, $3, 1, 'remove', now() - $4::interval, CASE WHEN $2::bigint IS NOT NULL THEN now() - $4::interval END)`,
			node, c.rev, f.peer, c.age)
	}
	out := f.run(config.RetentionConfig{NodeChangesDays: 7})
	if len(out) != 1 || out["vpn_node_changes"] != 2 {
		t.Fatalf("deleted %v, want 2 node changes", out)
	}
	var left []string
	f.scan(&left, `SELECT COALESCE(array_agg(COALESCE(revision::text, 'pending') ORDER BY created_at DESC), '{}')
		FROM vpn_node_changes WHERE node_id = $1`, node)
	if got := strings.Join(left, ","); got != "4,3,pending,pending" {
		t.Errorf("left %s, want 4,3,pending,pending (sealed within four windows, every pending row)", got)
	}
	// Nothing more goes on the next run.
	if out := f.run(config.RetentionConfig{NodeChangesDays: 7}); out["vpn_node_changes"] != 0 {
		t.Fatalf("second run: %v", out)
	}
}

// TestDeviceConnectionsRetention (ADR-0049 §6): connect history rows older
// than the window go; a device's last location older than it is cleared,
// and its last address with it unless a connect within the window set it;
// a device that only ever connected through a node loses its last address
// with its last row; everything within the window stays.
func TestDeviceConnectionsRetention(t *testing.T) {
	f := newFixture(t)
	device := func() uuid.UUID {
		var id uuid.UUID
		f.scan(&id, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'Phone', 'android') RETURNING id`, f.user)
		return id
	}
	last := func(dev uuid.UUID, ip string, via bool, locatedDays int) {
		f.exec(`UPDATE devices SET last_ip = $2::inet, last_via_node = $3,
			last_country = CASE WHEN $4 > 0 THEN 'BD' END, last_city = CASE WHEN $4 > 0 THEN 'Dhaka' END,
			last_lat = CASE WHEN $4 > 0 THEN 23.8 END, last_lon = CASE WHEN $4 > 0 THEN 90.4 END,
			last_location_at = CASE WHEN $4 > 0 THEN now() - make_interval(days => $4) END
			WHERE id = $1`, dev, ip, via, locatedDays)
	}
	connect := func(dev uuid.UUID, ip string, via bool, days int) {
		f.exec(`INSERT INTO device_connections (device_id, user_id, connected_at, client_ip, via_node, country, city, scope, node_id, region_code)
			VALUES ($1, $2, now() - make_interval(days => $3), $4::inet, $5, CASE WHEN NOT $5 THEN 'BD' END,
			        CASE WHEN NOT $5 THEN 'Dhaka' END, 'session', $6, 'sg')`, dev, f.user, days, ip, via, f.node)
	}
	stale := f.dev // located and connected 8 days ago
	last(stale, "192.0.2.1", false, 8)
	connect(stale, "192.0.2.1", false, 8)
	tunnel := device() // located 10 days ago, through the node yesterday
	last(tunnel, "198.51.100.20", true, 10)
	connect(tunnel, "192.0.2.2", false, 10)
	connect(tunnel, "198.51.100.20", true, 1)
	viaOnly := device() // only ever through the node, 8 days ago
	last(viaOnly, "198.51.100.20", true, 0)
	connect(viaOnly, "198.51.100.20", true, 8)
	fresh := device() // located and connected 6 days ago
	last(fresh, "192.0.2.4", false, 6)
	connect(fresh, "192.0.2.4", false, 6)

	out := f.run(minimum)
	if out["device_connections"] != 3 || out["devices"] != 2 {
		t.Fatalf("deleted %v; want 3 connect rows and 2 devices' locations", out)
	}
	type lastRow struct {
		ip, country, city *string
		via               *bool
		lat               *float64
		at                *string
	}
	read := func(dev uuid.UUID) lastRow {
		var r lastRow
		if err := f.owner.QueryRow(f.ctx, `SELECT host(last_ip), last_country, last_city, last_via_node, last_lat, last_location_at::text
			FROM devices WHERE id = $1`, dev).Scan(&r.ip, &r.country, &r.city, &r.via, &r.lat, &r.at); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := read(stale); r.ip != nil || r.via != nil || r.country != nil || r.city != nil || r.lat != nil || r.at != nil {
		t.Errorf("stale device kept data: %+v", r)
	}
	if r := read(tunnel); r.ip == nil || *r.ip != "198.51.100.20" || r.via == nil || !*r.via || r.country != nil || r.lat != nil || r.at != nil {
		t.Errorf("device connected through the node yesterday: %+v", r)
	}
	if r := read(viaOnly); r.ip != nil || r.via != nil {
		t.Errorf("device only through the node kept its address: %+v", r)
	}
	if r := read(fresh); r.ip == nil || r.country == nil || *r.country != "BD" || r.city == nil || r.lat == nil || r.at == nil {
		t.Errorf("fresh device lost data: %+v", r)
	}
	for dev, n := range map[uuid.UUID]int{stale: 0, tunnel: 1, viaOnly: 0, fresh: 1} {
		if got := f.count(`SELECT count(*) FROM device_connections WHERE device_id = $1`, dev); got != n {
			t.Errorf("device %s: %d rows, want %d", dev, got, n)
		}
	}
	if again := f.run(minimum); again["device_connections"] != 0 || again["devices"] != 0 {
		t.Fatalf("second run: %v", again)
	}
}

// Where VPN connections came from (ADR-0058 §7): an ended session loses its
// addresses after the window and stays itself, also when sessions are kept
// forever; open and recent ones keep theirs; what an earlier release left on
// a deleted account's sessions goes whatever its age.
func TestSessionAddressesRetention(t *testing.T) {
	f := newFixture(t)
	session := func(user uuid.UUID, startedDays int, endedDays *int) uuid.UUID {
		var id uuid.UUID
		f.scan(&id, `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason,
				first_ip, first_country, last_ip, last_country)
			VALUES ($1, $2, $3, $4, now() - make_interval(days => $5), now() - make_interval(days => COALESCE($6::int, 0)),
				now() - make_interval(days => $6::int), CASE WHEN $6::int IS NOT NULL THEN 'timeout' END,
				'198.51.100.7', 'BD', '203.0.113.9', NULL) RETURNING id`, f.peer, user, f.dev, f.node, startedDays, endedDays)
		return id
	}
	gone := f.newUser()
	old := session(f.user, 9, ptr(8))
	recent := session(f.user, 9, ptr(6))
	open := session(f.user, 30, nil)
	orphaned := session(gone, 3, ptr(2))
	f.exec(`UPDATE users SET status = 'deleted', deleted_at = now() WHERE id = $1`, gone)

	cfg := minimum
	cfg.VPNSessionsDays = 0 // sessions are kept forever
	if out := f.run(cfg); out["vpn_session_addresses"] != 2 || out["vpn_sessions"] != 0 {
		t.Fatalf("cleared: %v", out)
	}
	for id, want := range map[uuid.UUID]int{old: 0, orphaned: 0, recent: 1, open: 1} {
		if got := f.count(`SELECT count(*) FROM vpn_sessions WHERE id = $1 AND first_ip IS NOT NULL AND first_country = 'BD' AND last_ip IS NOT NULL`, id); got != want {
			t.Errorf("session %s: addresses kept %d, want %d", id, got, want)
		}
		if n := f.count(`SELECT count(*) FROM vpn_sessions WHERE id = $1 AND (first_ip IS NOT NULL OR num_nulls(first_country, last_ip, last_country) = 3)`, id); n != 1 {
			t.Errorf("session %s is gone or half cleared", id)
		}
	}
	if again := f.run(cfg); again["vpn_session_addresses"] != 0 {
		t.Fatalf("second run: %v", again)
	}
}

// Neither rule over vpn_sessions waits for a session another transaction
// holds (an account's deletion erases addresses in peer order, the rules
// work in order of age): the others are done, the held one is left as it is
// for the next run.
func TestSessionRulesSkipLockedSessions(t *testing.T) {
	for name, tc := range map[string]struct {
		sessionsDays int
		table        string
	}{
		"addresses": {0, "vpn_session_addresses"},
		"sessions":  {7, "vpn_sessions"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.exec(`INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason, first_ip, last_ip)
				SELECT $1, $2, $3, $4, t, t, t, 'timeout', '198.51.100.7', '198.51.100.7'
				FROM (SELECT now() - make_interval(days => d) AS t FROM generate_series(8, 10) d)`, f.peer, f.user, f.dev, f.node)
			cfg := minimum
			cfg.VPNSessionsDays = tc.sessionsDays
			tx, err := f.owner.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(f.ctx) }()
			// The middle one, so that rows before and after it are done.
			if tag, err := tx.Exec(f.ctx, `SELECT 1 FROM vpn_sessions WHERE ended_at < now() - interval '8 days 12 hours'
				AND ended_at > now() - interval '9 days 12 hours' FOR UPDATE`); err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("held %d sessions, %v", tag.RowsAffected(), err)
			}
			// A rule that waits fails here instead of hanging the test.
			parent := f.ctx
			ctx, cancel := context.WithTimeout(parent, 15*time.Second)
			defer cancel()
			f.ctx = ctx
			if out := f.run(cfg); out[tc.table] != 2 {
				t.Fatalf("with one of 3 sessions held: %v", out)
			}
			if n := f.count(`SELECT count(*) FROM vpn_sessions WHERE first_ip IS NOT NULL`); n != 1 {
				t.Fatalf("%d sessions with an address, want the held one", n)
			}
			f.ctx = parent
			if err := tx.Rollback(f.ctx); err != nil {
				t.Fatal(err)
			}
			if out := f.run(cfg); out[tc.table] != 1 {
				t.Fatalf("the next run: %v", out)
			}
		})
	}
}
