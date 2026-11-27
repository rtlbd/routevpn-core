package vpn_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/retention"
	"github.com/rtlbd/routevpn-core/internal/usage"
)

// TestDataRetention exercises every prune rule against old and recent rows,
// the usage-ledger guard, and batching (here, with the VPN fixture because
// the ledger, sessions and peer events need real peers).
func TestDataRetention(t *testing.T) {
	f := newFixture(t)
	nodeID := f.node("sg-1", nodeOpts{})
	cust, dev := f.customer(true)
	peer, _, err := f.svc.Connect(f.ctx, cust, dev, "sg")
	if err != nil {
		t.Fatal(err)
	}
	f.run()
	if _, err := f.usage().Record(f.ctx, nodeID, []usage.Sample{{PeerID: peer.ID, RxBytes: 100, TxBytes: 50, Epoch: 1, Sequence: 1}}); err != nil {
		t.Fatal(err)
	}
	owner := dbtest.OwnerPool(t, f.pool.Config().ConnString())
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.Exec(f.ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := owner.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Usage ledger: rows 500 and 100 days old, plus today's real sample.
	for i, age := range []int{500, 100} {
		exec(`INSERT INTO usage_ledger (peer_id, user_id, device_id, node_id, epoch, sequence, rx_bytes, tx_bytes, recorded_at)
			VALUES ($1, $2, $3, $4, 0, $5, 1, 1, now() - make_interval(days => $6))`, peer.ID, cust.UserID, dev, nodeID, i+1, age)
	}
	// Notifications: an old sent one, an old pending one, a recent sent one;
	// and 12 000 old sent ones to exercise batching.
	for _, n := range []struct {
		key, status string
		age         int
	}{{"old-sent", "sent", 100}, {"old-pending", "pending", 100}, {"new-sent", "sent", 10}} {
		exec(`INSERT INTO notifications (user_id, template, dedup_key, status, sent_at, created_at)
			VALUES ($1, 'payment_receipt', $2, $3, CASE WHEN $3 = 'sent' THEN now() END, now() - make_interval(days => $4))`,
			cust.UserID, n.key, n.status, n.age)
	}
	exec(`INSERT INTO notifications (user_id, template, dedup_key, status, sent_at, created_at)
		SELECT $1, 'voucher_redeemed', 'bulk-' || g, 'sent', now(), now() - interval '200 days' FROM generate_series(1, 12000) g`, cust.UserID)
	// Payment events: old processed, old unprocessed, recent processed.
	exec(`INSERT INTO payment_events (provider, provider_event_id, type, provider_ref, received_at, processed_at, outcome) VALUES
		('testpay', 'e-old', 'payment.succeeded', 'r', now() - interval '60 days', now() - interval '60 days', 'succeeded'),
		('testpay', 'e-pending', 'payment.succeeded', 'r', now() - interval '60 days', NULL, NULL),
		('testpay', 'e-new', 'payment.succeeded', 'r', now(), now(), 'succeeded')`)
	// Sessions: old ended, old still open, recent ended.
	exec(`INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason) VALUES
		($1, $2, $3, $4, now() - interval '300 days', now() - interval '300 days', now() - interval '299 days', 'timeout'),
		($1, $2, $3, $4, now() - interval '1 day', now() - interval '1 day', now(), 'timeout')`, peer.ID, cust.UserID, dev, nodeID)
	exec(`INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
		VALUES ($1, $2, $3, $4, now() - interval '300 days', now())`, peer.ID, cust.UserID, dev, nodeID)
	// Peer events: one 200 days old (the fixture already wrote recent ones).
	recentEvents := count(`SELECT count(*) FROM vpn_peer_events`)
	exec(`INSERT INTO vpn_peer_events (peer_id, event, to_status, generation, created_at)
		VALUES ($1, 'reconciled', 'active', 1, now() - interval '200 days')`, peer.ID)
	totals := count(`SELECT (SELECT count(*) FROM usage_daily) + (SELECT count(*) FROM usage_terms)`)

	// Disabled (0 days) rules delete nothing.
	off, err := retention.New(f.pool, config.RetentionConfig{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := off.Run(f.ctx); err != nil || len(out) != 0 {
		t.Fatalf("disabled run: %v %v", out, err)
	}

	svc, err := retention.New(f.pool, config.RetentionConfig{UsageLedgerDays: 400, NotificationsDays: 90, PaymentEventsDays: 30,
		VPNSessionsDays: 180, PeerEventsDays: 180}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.Run(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"usage_ledger": 1, "notifications": 12001, "payment_events": 1, "vpn_sessions": 1, "vpn_peer_events": 1}
	for table, n := range want {
		if out[table] != n {
			t.Errorf("%s: deleted %d, want %d (all: %v)", table, out[table], n, out)
		}
	}
	if n := count(`SELECT count(*) FROM usage_ledger`); n != 2 {
		t.Errorf("usage ledger rows left: %d", n)
	}
	if n := count(`SELECT count(*) FROM notifications WHERE dedup_key IN ('old-pending', 'new-sent')`); n != 2 {
		t.Errorf("kept notifications: %d", n)
	}
	if n := count(`SELECT count(*) FROM payment_events`); n != 2 {
		t.Errorf("payment events left: %d", n)
	}
	if n := count(`SELECT count(*) FROM vpn_sessions`); n != 2 {
		t.Errorf("sessions left: %d", n)
	}
	if n := count(`SELECT count(*) FROM vpn_peer_events`); n != recentEvents {
		t.Errorf("peer events left: %d, want %d", n, recentEvents)
	}
	if n := count(`SELECT (SELECT count(*) FROM usage_daily) + (SELECT count(*) FROM usage_terms)`); n != totals {
		t.Errorf("usage totals changed: %d, want %d", n, totals)
	}
	// A second run finds nothing.
	if out, err := svc.Run(f.ctx); err != nil || len(out) != 5 || out["notifications"] != 0 {
		t.Fatalf("second run: %v %v", out, err)
	}

	// The guard: the application role cannot delete ledger rows directly,
	// even old ones, nor prune inside the 90-day floor; the owner cannot
	// delete them without the prune function either.
	exec(`INSERT INTO usage_ledger (peer_id, user_id, device_id, node_id, epoch, sequence, rx_bytes, tx_bytes, recorded_at)
		VALUES ($1, $2, $3, $4, 0, 9, 1, 1, now() - interval '1000 days')`, peer.ID, cust.UserID, dev, nodeID)
	var pgErr *pgconn.PgError
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM usage_ledger WHERE recorded_at < now() - interval '900 days'`); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Errorf("application role DELETE: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `SELECT prune_usage_ledger(now() - interval '89 days', 10)`); !errors.As(err, &pgErr) || pgErr.Code != "22023" {
		t.Errorf("prune inside 90 days: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `SELECT prune_usage_ledger(now() - interval '400 days', 0)`); !errors.As(err, &pgErr) || pgErr.Code != "22023" {
		t.Errorf("prune with max_rows 0: %v", err)
	}
	if _, err := owner.Exec(f.ctx, `DELETE FROM usage_ledger WHERE recorded_at < now() - interval '900 days'`); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Errorf("owner DELETE without the prune function: %v", err)
	}
	// A recent row stays even through the function's own path: the trigger
	// checks the row's age, not only the setting.
	conn, err := owner.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `SET routevpn.usage_ledger_prune = 'on'`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `DELETE FROM usage_ledger WHERE recorded_at > now() - interval '1 day'`); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Errorf("recent row deleted with the setting on: %v", err)
	}
	if _, err := conn.Exec(f.ctx, `RESET routevpn.usage_ledger_prune`); err != nil {
		t.Fatal(err)
	}
	conn.Release()
	if n, err := svc.Run(f.ctx); err != nil || n["usage_ledger"] != 1 {
		t.Fatalf("prune of the 1000-day row: %v %v", n, err)
	}
}
