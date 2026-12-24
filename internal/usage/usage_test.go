package usage_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Integration tests: they skip without ROUTEVPN_TEST_DATABASE_URL
// (make test-integration). Nodes, devices and peers are inserted directly
// (the provisioning flow is tested in internal/vpn, which also covers the
// usage lock order against Connect); plans and subscriptions go through
// their services so the subscription snapshot is real.

func ptr[T any](v T) *T { return &v }

type fixture struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	reg   *prometheus.Registry
	svc   *usage.Service
	plans *plans.Service
	subs  *subscriptions.Service
	boss  *authctx.Principal
	node  node
	addrs int
}

type node struct{ id, pool uuid.UUID }

type peer struct{ id, device, user uuid.UUID }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, ctx: context.Background(), pool: pool, reg: prometheus.NewRegistry()}
	var err error
	if f.svc, err = usage.NewService(pool, logger.Discard(), f.reg); err != nil {
		t.Fatal(err)
	}
	rbac := admin.Repository{}
	usersv := users.NewService(pool, rbac, auth.Repository{}, rbac)
	f.subs = subscriptions.NewService(pool, usersv, logger.Discard(), nil)
	f.plans = plans.NewService(pool)
	boss := f.user()
	if err := rbac.GrantRole(f.ctx, pool, boss, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	perms, err := rbac.UserPermissions(f.ctx, pool, boss)
	if err != nil {
		t.Fatal(err)
	}
	f.boss = &authctx.Principal{UserID: boss, Permissions: perms}
	f.node = f.newNode("sg-1", "10.66.0.0/24")
	return f
}

func (f *fixture) user() uuid.UUID {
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

func (f *fixture) plan(code string, limit *int64) *plans.Plan {
	f.t.Helper()
	p, err := f.plans.Create(f.ctx, f.boss, code, plans.Fields{Name: ptr("Plan " + code), DurationDays: ptr(30), DeviceLimit: ptr(5),
		BandwidthLimitBytes: limit})
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

// customer returns a user with an active subscription to p.
func (f *fixture) customer(p *plans.Plan) (uuid.UUID, *subscriptions.Subscription) {
	f.t.Helper()
	u := f.user()
	sub, err := f.subs.Grant(f.ctx, f.boss, u, p.ID, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return u, sub
}

func (f *fixture) newNode(name, cidr string) node {
	f.t.Helper()
	var n node
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
		VALUES ($1, 'SG', 'Singapore', 'sg', $1 || '.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled') RETURNING id`,
		name).Scan(&n.id); err != nil {
		f.t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, $2) RETURNING id`,
		n.id, netip.MustParsePrefix(cidr)).Scan(&n.pool); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) device(user uuid.UUID) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'Phone', 'android') RETURNING id`,
		user).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// peer creates a device with a key and an active peer on n.
func (f *fixture) peer(n node, user uuid.UUID) peer {
	f.t.Helper()
	p := peer{user: user, device: f.device(user)}
	key := make([]byte, 32)
	_, _ = rand.Read(key) // crypto/rand.Read never fails
	var keyID uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, $2) RETURNING id`,
		p.device, key).Scan(&keyID); err != nil {
		f.t.Fatal(err)
	}
	var pfx netip.Prefix
	if err := f.pool.QueryRow(f.ctx, `SELECT cidr FROM ip_pools WHERE id = $1`, n.pool).Scan(&pfx); err != nil {
		f.t.Fatal(err)
	}
	f.addrs++
	addr := pfx.Addr()
	for range f.addrs + 1 {
		addr = addr.Next()
	}
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, activated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', now()) RETURNING id`,
		user, p.device, keyID, n.id, n.pool, netip.PrefixFrom(addr, 32)).Scan(&p.id); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) record(n node, samples ...usage.Sample) int {
	f.t.Helper()
	accepted, err := f.svc.Record(f.ctx, n.id, samples)
	if err != nil {
		f.t.Fatal(err)
	}
	return accepted
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) term(sub uuid.UUID) *usage.Term {
	f.t.Helper()
	t, err := usage.CurrentTerm(f.ctx, f.pool, sub)
	if err != nil || t == nil {
		f.t.Fatalf("current term: %+v %v", t, err)
	}
	return t
}

func (f *fixture) limitReached(sub uuid.UUID) bool {
	f.t.Helper()
	ok, err := usage.LimitReached(f.ctx, f.pool, sub)
	if err != nil {
		f.t.Fatal(err)
	}
	return ok
}

func (f *fixture) revokeJobs(user uuid.UUID) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'reason' = $2 AND payload->>'user_id' = $3`,
		provisioning.KindRevokePeers, provisioning.ReasonBandwidthExceeded, user.String())
}

// metric returns a counter's value, selected by one label (0 if absent).
func (f *fixture) metric(name, label, value string) float64 {
	f.t.Helper()
	mfs, err := f.reg.Gather()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			match := label == ""
			for _, l := range m.GetLabel() {
				if l.GetName() == label && l.GetValue() == value {
					match = true
				}
			}
			if match {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

type ledgerRow struct {
	epoch, seq, rx, tx int64
	reset              bool
}

func (f *fixture) ledger(p peer) []ledgerRow {
	f.t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT epoch, sequence, rx_bytes, tx_bytes, reset FROM usage_ledger WHERE peer_id = $1 ORDER BY id`, p.id)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []ledgerRow
	for rows.Next() {
		var r ledgerRow
		if err := rows.Scan(&r.epoch, &r.seq, &r.rx, &r.tx, &r.reset); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// Each direction is accounted on its own: a counter that goes down within
// an epoch counts its new value (flagged reset) while the other keeps its
// delta; a new epoch counts the new values and is not a reset; zero deltas
// advance the counters without a ledger row; nothing is counted twice.
func TestRecordDeltasPerDirection(t *testing.T) {
	f := newFixture(t)
	user, sub := f.customer(f.plan("unlimited", nil))
	p := f.peer(f.node, user)
	sm := func(rx, tx, epoch, seq uint64) usage.Sample {
		return usage.Sample{PeerID: p.id, RxBytes: rx, TxBytes: tx, Epoch: epoch, Sequence: seq}
	}
	for _, step := range []struct {
		name     string
		sample   usage.Sample
		accepted int
	}{
		{"first sample", sm(100, 100, 1, 1), 1},
		{"tx went down", sm(150, 40, 1, 2), 1},
		{"rx went down", sm(10, 50, 1, 3), 1},
		{"both went down", sm(5, 3, 1, 4), 1},
		{"new epoch", sm(7, 9, 2, 1), 1},
		{"no traffic", sm(7, 9, 2, 2), 1},
		{"redelivered", sm(7, 9, 2, 2), 0},
		{"older sequence", sm(1000, 1000, 2, 1), 0},
		{"older epoch", sm(1000, 1000, 1, 99), 0},
		{"epoch 0 after epoch 2", sm(1000, 1000, 0, 1000), 0},
	} {
		if n := f.record(f.node, step.sample); n != step.accepted {
			t.Fatalf("%s: accepted %d, want %d", step.name, n, step.accepted)
		}
	}
	want := []ledgerRow{
		{1, 1, 100, 100, false},
		{1, 2, 50, 40, true},
		{1, 3, 10, 10, true},
		{1, 4, 5, 3, true},
		{2, 1, 7, 9, false},
	}
	got := f.ledger(p)
	if len(got) != len(want) {
		t.Fatalf("ledger: %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ledger row %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	// The counters remember the last accepted report, including the zero-delta one.
	var epoch, seq int64
	if err := f.pool.QueryRow(f.ctx, `SELECT epoch, sequence FROM usage_counters WHERE peer_id = $1`, p.id).Scan(&epoch, &seq); err != nil ||
		epoch != 2 || seq != 2 {
		t.Fatalf("counters: %d/%d %v", epoch, seq, err)
	}
	var rx, tx int64
	if err := f.pool.QueryRow(f.ctx, `SELECT sum(rx_bytes), sum(tx_bytes) FROM usage_daily WHERE user_id = $1`, user).Scan(&rx, &tx); err != nil ||
		rx != 172 || tx != 162 {
		t.Fatalf("daily: rx=%d tx=%d %v", rx, tx, err)
	}
	if term := f.term(sub.ID); term.Bytes != 334 || term.Term != 0 || term.LimitBytes != nil {
		t.Fatalf("term: %+v", term)
	}
	if n := f.count(`SELECT count(*) FROM usage_ledger WHERE subscription_id = $1 AND node_id = $2 AND device_id = $3`,
		sub.ID, f.node.id, p.device); n != len(want) {
		t.Fatalf("ledger rows attributed to the subscription, node and device: %d", n)
	}
	for reason, n := range map[string]float64{"duplicate": 2, "stale": 2} {
		if got := f.metric("routevpn_usage_samples_ignored_total", "reason", reason); got != n {
			t.Errorf("ignored{%s} = %v, want %v", reason, got, n)
		}
	}
	if rxm, txm := f.metric("routevpn_usage_bytes_total", "direction", "rx"), f.metric("routevpn_usage_bytes_total", "direction", "tx"); rxm != 172 || txm != 162 {
		t.Errorf("bytes_total rx=%v tx=%v", rxm, txm)
	}
}

// Traffic of a user without a current subscription is still accounted
// (ledger and daily totals) but belongs to no term.
func TestRecordWithoutSubscription(t *testing.T) {
	f := newFixture(t)
	user := f.user()
	p := f.peer(f.node, user)
	if n := f.record(f.node, usage.Sample{PeerID: p.id, RxBytes: 10, TxBytes: 20, Epoch: 1, Sequence: 1}); n != 1 {
		t.Fatalf("accepted %d", n)
	}
	if n := f.count(`SELECT count(*) FROM usage_ledger WHERE peer_id = $1 AND subscription_id IS NULL`, p.id); n != 1 {
		t.Fatalf("ledger rows without a subscription: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM usage_terms`); n != 0 {
		t.Fatalf("usage_terms rows: %d", n)
	}
	sum, err := usage.ForUser(f.ctx, f.pool, user, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil || sum.Term != nil || len(sum.Daily) != 1 || sum.Daily[0].RxBytes != 10 || sum.Daily[0].TxBytes != 20 {
		t.Fatalf("summary: %+v %v", sum, err)
	}
}

// Another node's report, or a report for an unknown peer, changes nothing;
// in particular it does not set the peer's counter baseline, so the real
// node's first report still counts in full.
func TestRecordIgnoresForeignReportsWithoutTouchingCounters(t *testing.T) {
	f := newFixture(t)
	other := f.newNode("sg-2", "10.67.0.0/24")
	user, _ := f.customer(f.plan("unlimited", nil))
	p := f.peer(f.node, user)
	if n := f.record(other,
		usage.Sample{PeerID: p.id, RxBytes: 1 << 40, TxBytes: 1 << 40, Epoch: 9, Sequence: 9},
		usage.Sample{PeerID: uuid.New(), RxBytes: 1, Epoch: 1, Sequence: 1},
	); n != 0 {
		t.Fatalf("foreign report accepted %d", n)
	}
	for _, q := range []string{`SELECT count(*) FROM usage_counters`, `SELECT count(*) FROM usage_ledger`, `SELECT count(*) FROM usage_daily`} {
		if n := f.count(q); n != 0 {
			t.Fatalf("%s: %d", q, n)
		}
	}
	// Invalid samples are dropped; the valid one in the same batch counts.
	if n := f.record(f.node,
		usage.Sample{PeerID: uuid.Nil, RxBytes: 5, Epoch: 1, Sequence: 1},
		usage.Sample{PeerID: p.id, RxBytes: usage.MaxCounter + 1, Epoch: 1, Sequence: 2},
		usage.Sample{PeerID: p.id, RxBytes: 1, Epoch: 1 << 63, Sequence: 1},
		usage.Sample{PeerID: p.id, RxBytes: 1, Epoch: 1, Sequence: 1 << 63},
		usage.Sample{PeerID: p.id, RxBytes: 300, TxBytes: 200, Epoch: 1, Sequence: 1},
	); n != 1 {
		t.Fatalf("accepted %d, want 1", n)
	}
	if rows := f.ledger(p); len(rows) != 1 || rows[0] != (ledgerRow{1, 1, 300, 200, false}) {
		t.Fatalf("ledger: %+v", rows)
	}
	for reason, n := range map[string]float64{"foreign_peer": 2, "invalid": 4} {
		if got := f.metric("routevpn_usage_samples_ignored_total", "reason", reason); got != n {
			t.Errorf("ignored{%s} = %v, want %v", reason, got, n)
		}
	}
}

// The limit is reached when the term's total equals it (not only when it
// is exceeded); the revocation, notification and audit entry happen once
// per term however much traffic follows.
func TestBandwidthLimitBoundary(t *testing.T) {
	f := newFixture(t)
	plan := f.plan("capped", ptr(int64(1000)))
	user, sub := f.customer(plan)
	p := f.peer(f.node, user)
	sm := func(rx, tx, seq uint64) usage.Sample {
		return usage.Sample{PeerID: p.id, RxBytes: rx, TxBytes: tx, Epoch: 1, Sequence: seq}
	}

	f.record(f.node, sm(500, 499, 1))
	if term := f.term(sub.ID); term.Bytes != 999 || term.ExceededAt != nil || f.limitReached(sub.ID) || f.revokeJobs(user) != 0 {
		t.Fatalf("one byte below the limit: %+v", term)
	}

	f.record(f.node, sm(501, 499, 2))
	term := f.term(sub.ID)
	if term.Bytes != 1000 || term.ExceededAt == nil || term.LimitBytes == nil || *term.LimitBytes != 1000 || !f.limitReached(sub.ID) {
		t.Fatalf("at the limit: %+v", term)
	}

	f.record(f.node, sm(1001, 499, 3))
	if after := f.term(sub.ID); after.Bytes != 1500 || !after.ExceededAt.Equal(*term.ExceededAt) {
		t.Fatalf("after the limit: %+v", after)
	}
	if n := f.revokeJobs(user); n != 1 {
		t.Fatalf("revocation jobs: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'bandwidth_limit_reached'`, user); n != 1 {
		t.Fatalf("notifications: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'usage.limit_reached'`); n != 1 {
		t.Fatalf("audit entries: %d", n)
	}
	var planName, endsAt string
	if err := f.pool.QueryRow(f.ctx, `SELECT data->>'plan_name', data->>'term_ends_at' FROM notifications
		WHERE user_id = $1 AND template = 'bandwidth_limit_reached'`, user).Scan(&planName, &endsAt); err != nil {
		t.Fatalf("notification: %v", err)
	}
	if planName != plan.Name || endsAt != term.EndsAt.UTC().Format(time.RFC3339) {
		t.Fatalf("notification data: %q %q, want %q %q", planName, endsAt, plan.Name, term.EndsAt.UTC().Format(time.RFC3339))
	}
	var bytes, limit, termNo int64
	if err := f.pool.QueryRow(f.ctx, `SELECT (metadata->>'bytes')::bigint, (metadata->>'limit_bytes')::bigint, (metadata->>'term')::bigint
		FROM audit_logs WHERE action = 'usage.limit_reached' AND actor_type = 'system' AND target_id = $1`, sub.ID.String()).
		Scan(&bytes, &limit, &termNo); err != nil {
		t.Fatalf("audit entry: %v", err)
	}
	if bytes != 1000 || limit != 1000 || termNo != 0 {
		t.Fatalf("audit metadata: bytes=%d limit=%d term=%d", bytes, limit, termNo)
	}
	if got := f.metric("routevpn_usage_limits_reached_total", "", ""); got != 1 {
		t.Fatalf("limits_reached_total = %v", got)
	}
}

// All of a user's peers count against one term: a report whose peers are
// each below the limit but together reach it revokes once, and the daily
// totals stay per device.
func TestLimitCountsEveryPeerOfTheUser(t *testing.T) {
	f := newFixture(t)
	user, sub := f.customer(f.plan("capped", ptr(int64(1000))))
	phone, laptop := f.peer(f.node, user), f.peer(f.node, user)
	if n := f.record(f.node,
		usage.Sample{PeerID: phone.id, RxBytes: 600, Epoch: 1, Sequence: 1},
		usage.Sample{PeerID: laptop.id, TxBytes: 600, Epoch: 1, Sequence: 1},
	); n != 2 {
		t.Fatalf("accepted %d", n)
	}
	if term := f.term(sub.ID); term.Bytes != 1200 || term.ExceededAt == nil {
		t.Fatalf("term: %+v", term)
	}
	if n := f.count(`SELECT count(*) FROM usage_terms WHERE subscription_id = $1`, sub.ID); n != 1 {
		t.Fatalf("usage_terms rows: %d", n)
	}
	if n := f.revokeJobs(user); n != 1 {
		t.Fatalf("revocation jobs: %d", n)
	}
	for _, tc := range []struct {
		dev    uuid.UUID
		rx, tx int64
	}{{phone.device, 600, 0}, {laptop.device, 0, 600}} {
		var rx, tx int64
		if err := f.pool.QueryRow(f.ctx, `SELECT rx_bytes, tx_bytes FROM usage_daily WHERE user_id = $1 AND device_id = $2`, user, tc.dev).
			Scan(&rx, &tx); err != nil || rx != tc.rx || tx != tc.tx {
			t.Fatalf("daily for %s: %d/%d %v", tc.dev, rx, tx, err)
		}
	}
}

// Another user's traffic never counts against this user's term.
func TestTermsAreIsolatedPerUser(t *testing.T) {
	f := newFixture(t)
	plan := f.plan("capped", ptr(int64(1000)))
	a, subA := f.customer(plan)
	b, subB := f.customer(plan)
	pa, pb := f.peer(f.node, a), f.peer(f.node, b)
	f.record(f.node,
		usage.Sample{PeerID: pa.id, RxBytes: 900, Epoch: 1, Sequence: 1},
		usage.Sample{PeerID: pb.id, RxBytes: 900, Epoch: 1, Sequence: 1})
	for _, sub := range []uuid.UUID{subA.ID, subB.ID} {
		if term := f.term(sub); term.Bytes != 900 || term.ExceededAt != nil {
			t.Fatalf("term of %s: %+v", sub, term)
		}
	}
	if f.revokeJobs(a)+f.revokeJobs(b) != 0 {
		t.Fatal("a revocation was requested below the limits")
	}
}

func TestUnlimitedPlanNeverReachesALimit(t *testing.T) {
	f := newFixture(t)
	user, sub := f.customer(f.plan("unlimited", nil))
	p := f.peer(f.node, user)
	f.record(f.node, usage.Sample{PeerID: p.id, RxBytes: usage.MaxCounter, TxBytes: usage.MaxCounter, Epoch: 1, Sequence: 1})
	if term := f.term(sub.ID); term.LimitBytes != nil || term.ExceededAt != nil || term.Bytes != 2*usage.MaxCounter || f.limitReached(sub.ID) {
		t.Fatalf("term: %+v", term)
	}
	if n := f.revokeJobs(user); n != 0 {
		t.Fatalf("revocation jobs: %d", n)
	}
}

// Terms are consecutive windows of duration_days from starts_at; traffic
// counts against the current one only.
func TestCurrentTermWindows(t *testing.T) {
	f := newFixture(t)
	user, sub := f.customer(f.plan("monthly", ptr(int64(10_000))))
	p := f.peer(f.node, user)
	var starts time.Time
	if err := f.pool.QueryRow(f.ctx, `UPDATE subscriptions SET starts_at = starts_at - interval '65 days' WHERE id = $1 RETURNING starts_at`,
		sub.ID).Scan(&starts); err != nil {
		t.Fatal(err)
	}
	// Term 1 used 9999 bytes; it does not count in term 2.
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes) VALUES ($1, 1, 9999, 10000)`, sub.ID); err != nil {
		t.Fatal(err)
	}
	term := f.term(sub.ID)
	if term.Term != 2 || term.Bytes != 0 || term.ExceededAt != nil ||
		!term.StartsAt.Equal(starts.Add(60*24*time.Hour)) || !term.EndsAt.Equal(starts.Add(90*24*time.Hour)) {
		t.Fatalf("term: %+v (starts_at %v)", term, starts)
	}
	f.record(f.node, usage.Sample{PeerID: p.id, RxBytes: 100, Epoch: 1, Sequence: 1})
	var t1, t2 int64
	if err := f.pool.QueryRow(f.ctx, `SELECT
		(SELECT bytes FROM usage_terms WHERE subscription_id = $1 AND term = 1),
		(SELECT bytes FROM usage_terms WHERE subscription_id = $1 AND term = 2)`, sub.ID).Scan(&t1, &t2); err != nil || t1 != 9999 || t2 != 100 {
		t.Fatalf("terms: 1=%d 2=%d %v", t1, t2, err)
	}
	if f.limitReached(sub.ID) {
		t.Fatal("the previous term's usage reached the current term's limit")
	}
	// Unknown subscriptions have no term and no limit.
	if term, err := usage.CurrentTerm(f.ctx, f.pool, uuid.New()); term != nil || err != nil {
		t.Fatalf("unknown subscription: %+v %v", term, err)
	}
	if ok, err := usage.LimitReached(f.ctx, f.pool, uuid.New()); ok || err != nil {
		t.Fatalf("unknown subscription limit: %v %v", ok, err)
	}
}

// A plan change (ADR-0056) starts a new term, numbered after the ones before,
// that ends with the subscription at the latest.
func TestTermsAfterAPlanChange(t *testing.T) {
	f := newFixture(t)
	user, sub := f.customer(f.plan("monthly", ptr(int64(1000))))
	p := f.peer(f.node, user)
	var from, ends time.Time
	if err := f.pool.QueryRow(f.ctx, `UPDATE subscriptions SET starts_at = now() - interval '65 days', ends_at = now() + interval '40 days',
		terms_from = now() - interval '35 days', terms_base = 2 WHERE id = $1 RETURNING terms_from, ends_at`, sub.ID).Scan(&from, &ends); err != nil {
		t.Fatal(err)
	}
	term := f.term(sub.ID)
	if term.Term != 3 || !term.StartsAt.Equal(from.AddDate(0, 0, 30)) || !term.EndsAt.Equal(from.AddDate(0, 0, 60)) {
		t.Fatalf("term: %+v", term)
	}
	f.record(f.node, usage.Sample{PeerID: p.id, RxBytes: 1000, Epoch: 1, Sequence: 1})
	if n := f.count(`SELECT count(*) FROM usage_terms WHERE subscription_id = $1 AND term = 3 AND bytes = 1000`, sub.ID); n != 1 || !f.limitReached(sub.ID) {
		t.Fatalf("counted against another term (%d)", n)
	}
	if n := f.revokeJobs(user); n != 1 {
		t.Fatalf("revocation jobs: %d", n)
	}
	// The days before the first full term have data of their own.
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET terms_from = now() + interval '10 days', terms_base = 5, terms_first_bytes = 700 WHERE id = $1`, sub.ID); err != nil {
		t.Fatal(err)
	}
	if term := f.term(sub.ID); term.Term != 4 || *term.LimitBytes != 700 || !term.EndsAt.Before(time.Now().Add(241*time.Hour)) {
		t.Fatalf("before the first full term: %+v", term)
	}
	f.record(f.node, usage.Sample{PeerID: p.id, RxBytes: 1700, Epoch: 1, Sequence: 2})
	if n := f.count(`SELECT count(*) FROM usage_terms WHERE subscription_id = $1 AND term = 4 AND bytes = 700 AND limit_bytes = 700 AND exceeded_at IS NOT NULL`, sub.ID); n != 1 || !f.limitReached(sub.ID) {
		t.Fatalf("the limit of the days before the first full term does not hold (%d)", n)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET ends_at = now() + interval '3 days' WHERE id = $1`, sub.ID); err != nil {
		t.Fatal(err)
	}
	if term := f.term(sub.ID); term.EndsAt.After(time.Now().Add(73 * time.Hour)) {
		t.Fatalf("the term outlives the subscription: %+v", term)
	}
}

// Daily listings are inclusive UTC date ranges of the user's own rows.
func TestDailyRangeAndSummaries(t *testing.T) {
	f := newFixture(t)
	user, sub := f.customer(f.plan("monthly", nil))
	other := f.user()
	dev, otherDev := f.device(user), f.device(other)
	day := func(d int) time.Time { return time.Date(2026, 6, 15+d, 12, 0, 0, 0, time.UTC) }
	insert := func(u, d uuid.UUID, on time.Time, rx int64) {
		t.Helper()
		if _, err := f.pool.Exec(f.ctx, `INSERT INTO usage_daily (user_id, device_id, day, rx_bytes, tx_bytes) VALUES ($1, $2, $3::date, $4, 1)`,
			u, d, on, rx); err != nil {
			t.Fatal(err)
		}
	}
	for d := -2; d <= 1; d++ {
		insert(user, dev, day(d), int64(100+d))
	}
	insert(other, otherDev, day(0), 5)

	got, err := usage.Daily(f.ctx, f.pool, user, day(-1), day(0))
	if err != nil || len(got) != 2 || got[0].Day.Format(time.DateOnly) != "2026-06-14" || got[1].Day.Format(time.DateOnly) != "2026-06-15" ||
		got[0].RxBytes != 99 || got[1].RxBytes != 100 || got[1].DeviceID != dev {
		t.Fatalf("daily: %+v %v", got, err)
	}
	if got, err := usage.Daily(f.ctx, f.pool, user, day(0), day(-1)); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("reversed range: %+v %v", got, err)
	}

	from, to := day(-5), day(5)
	own, err := f.svc.Own(f.ctx, &authctx.Principal{UserID: user}, from, to)
	if err != nil || own.Term == nil || own.Term.SubscriptionID != sub.ID || len(own.Daily) != 4 {
		t.Fatalf("own: %+v %v", own, err)
	}
	reader := &authctx.Principal{UserID: uuid.New(), Permissions: []authctx.Permission{usage.PermRead}}
	adm, err := f.svc.AdminForUser(f.ctx, reader, user, from, to)
	if err != nil || adm.Term == nil || len(adm.Daily) != 4 {
		t.Fatalf("admin: %+v %v", adm, err)
	}
	if _, err := f.svc.AdminForUser(f.ctx, &authctx.Principal{UserID: user}, other, from, to); !errors.Is(err, usage.ErrForbidden) {
		t.Fatalf("customer reading another user's usage: %v", err)
	}
	theirs, err := f.svc.Own(f.ctx, &authctx.Principal{UserID: other}, from, to)
	if err != nil || theirs.Term != nil || len(theirs.Daily) != 1 || theirs.Daily[0].DeviceID != otherDev {
		t.Fatalf("other user: %+v %v", theirs, err)
	}
}
