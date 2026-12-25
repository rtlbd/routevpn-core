package retention

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

func allDays() config.RetentionConfig {
	return config.RetentionConfig{UsageLedgerDays: 400, NotificationsDays: 90, PaymentEventsDays: 30, VPNSessionsDays: 180, PeerEventsDays: 180,
		NodeChangesDays: 7, SystemSamplesDays: 30, DeviceConnectionsDays: 180}
}

// Tables the package documents as never pruned (ADR-0023): the audit log,
// subscription history, the money and wallet ledgers, invoices and
// payments, and the usage totals. No rule may name them, and the usage
// ledger may only be pruned through prune_usage_ledger (migration 00021).
func TestRulesNeverTouchProtectedTables(t *testing.T) {
	s, err := New(nil, allDays(), logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	protected := []string{"audit_logs", "subscription_history", "transactions", "reseller_transactions", "invoices",
		"invoice_lines", "payments", "usage_daily", "usage_terms", "usage_counters", "subscriptions"}
	seen := map[string]bool{}
	for _, r := range s.rules {
		if seen[r.table] {
			t.Errorf("table %s has two rules", r.table)
		}
		seen[r.table] = true
		for _, p := range protected {
			if r.table == p || regexp.MustCompile(`\b`+p+`\b`).MatchString(r.query) {
				t.Errorf("rule %s touches protected table %s: %s", r.table, p, r.query)
			}
		}
		// Every rule is bounded by the cutoff ($1) and the batch size ($2).
		if !strings.Contains(r.query, "$1") || !strings.Contains(r.query, "$2") {
			t.Errorf("rule %s is not bounded by cutoff and batch: %s", r.table, r.query)
		}
		if r.table == "usage_ledger" {
			if !r.counted || r.query != `SELECT prune_usage_ledger($1, $2)` {
				t.Errorf("the usage ledger must be pruned only by prune_usage_ledger: %+v", r)
			}
			continue
		}
		// ADR-0049: a device's last address and location are cleared, the
		// device row stays; the connect history's rule also clears the
		// last address its deleted rows set.
		if r.table == "devices" {
			if r.counted || !strings.HasPrefix(r.query, "UPDATE devices d SET ") || strings.Contains(r.query, "DELETE") ||
				!strings.Contains(r.query, "WHERE last_location_at < $1 ORDER BY last_location_at LIMIT $2") ||
				!strings.Contains(r.query, "AND d.last_location_at < $1") {
				t.Errorf("rule devices: %s", r.query)
			}
			continue
		}
		if r.table == "device_connections" {
			if !r.counted || !strings.Contains(r.query, "DELETE FROM device_connections WHERE id IN (SELECT id FROM device_connections") ||
				!strings.Contains(r.query, "LIMIT $2") || !strings.Contains(r.query, "UPDATE devices d SET last_ip = NULL, last_via_node = NULL") ||
				!strings.Contains(r.query, "c.connected_at >= $1") {
				t.Errorf("rule device_connections: %s", r.query)
			}
			continue
		}
		// ADR-0058: the addresses of VPN sessions are cleared, the rows stay.
		if r.table == "vpn_session_addresses" {
			if !r.counted || strings.Contains(r.query, "DELETE") || !strings.Contains(r.query, "ended_at < $1") {
				t.Errorf("rule vpn_session_addresses: %s", r.query)
			}
			continue
		}
		if r.counted || !strings.HasPrefix(r.query, "DELETE FROM "+r.table+" ") || !strings.Contains(r.query, "LIMIT $2") {
			t.Errorf("rule %s: %s", r.table, r.query)
		}
	}
	for _, want := range []string{"usage_ledger", "notifications", "payment_events", "vpn_sessions", "vpn_peer_events", "vpn_node_changes",
		"core_host_samples", "devices", "device_connections", "vpn_session_addresses"} {
		if !seen[want] {
			t.Errorf("no rule for %s", want)
		}
	}
	// The rules that must keep live rows say so in their filter.
	for table, guard := range map[string]string{
		"notifications":  "status <> 'pending'",
		"payment_events": "processed_at IS NOT NULL",
		"vpn_sessions":   "ended_at IS NOT NULL",
		// A node in contact keeps what it has not stored; pending rows
		// of a sync node are never pruned (ADR-0048).
		"vpn_node_changes": "c.revision > s.durable_revision AND ns.last_heartbeat_at >= $1",
	} {
		for _, r := range s.rules {
			if r.table == table && !strings.Contains(r.query, guard) {
				t.Errorf("rule %s lost its guard %q", table, guard)
			}
		}
	}
	for _, r := range s.rules {
		if r.table == "vpn_node_changes" && !strings.Contains(r.query, "NOT EXISTS (SELECT 1 FROM vpn_node_sync s") ||
			r.table == "vpn_node_changes" && !strings.Contains(r.query, "c.revision IS NULL") {
			t.Errorf("rule vpn_node_changes lost its sync-node guard: %s", r.query)
		}
		// The hard cap prunes sealed rows only, at four windows
		// (ADR-0048); pending rows of a sync node have no cap.
		if r.table == "vpn_node_changes" &&
			!strings.Contains(r.query, "(c.revision IS NOT NULL AND c.created_at < $1::timestamptz - 3 * (now() - $1::timestamptz))") {
			t.Errorf("rule vpn_node_changes lost its sealed-only cap: %s", r.query)
		}
	}
	// The batch stays within prune_usage_ledger's max_rows (1..100000).
	if Batch < 1 || Batch > 100_000 {
		t.Fatalf("Batch %d outside prune_usage_ledger's range", Batch)
	}
}

// Each configured window feeds its own rule; 0 disables it.
func TestWindowsComeFromConfig(t *testing.T) {
	cfg := config.RetentionConfig{UsageLedgerDays: 91, NotificationsDays: 7, PaymentEventsDays: 8, VPNSessionsDays: 9, PeerEventsDays: 0,
		NodeChangesDays: 2, SystemSamplesDays: 10, DeviceConnectionsDays: 11}
	s, err := New(nil, cfg, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"usage_ledger": 91, "notifications": 7, "payment_events": 8, "vpn_sessions": 9, "vpn_peer_events": 0,
		"vpn_node_changes": 2, "core_host_samples": 10, "devices": 11, "device_connections": 11,
		"vpn_session_addresses": 11}
	for _, r := range s.rules {
		if r.days != want[r.table] {
			t.Errorf("%s: %d days, want %d", r.table, r.days, want[r.table])
		}
	}
}

// With every rule disabled the run does not touch the database (the pool
// is nil here) and reports nothing.
func TestRunWithEveryRuleDisabled(t *testing.T) {
	s, err := New(nil, config.RetentionConfig{}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Run(context.Background())
	if err != nil || len(out) != 0 {
		t.Fatalf("Run = %v, %v", out, err)
	}
	task := s.Task()
	if task.Name != "data_retention" || task.Interval != time.Hour {
		t.Fatalf("task: %+v", task)
	}
	if err := task.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// The deleted-rows counter is exported for every table from the start, so
// an alert on it never sees a missing series.
func TestMetricsPreinitialised(t *testing.T) {
	reg := prometheus.NewRegistry()
	if _, err := New(nil, allDays(), logger.Discard(), reg); err != nil {
		t.Fatal(err)
	}
	if _, err := New(nil, allDays(), logger.Discard(), reg); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string]float64{}
	for _, mf := range mfs {
		if mf.GetName() != "routevpn_retention_deleted_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "table" {
					tables[l.GetValue()] = m.GetCounter().GetValue()
				}
			}
		}
	}
	if len(tables) != 10 {
		t.Fatalf("series: %v", tables)
	}
	for table, v := range tables {
		if v != 0 {
			t.Errorf("%s starts at %v", table, v)
		}
	}
}
