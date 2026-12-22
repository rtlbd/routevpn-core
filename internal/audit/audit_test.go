package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

func TestValidate(t *testing.T) {
	id := uuid.New()
	good := []Event{
		User(id, "auth.login_succeeded"),
		{ActorType: ActorSystem, Action: "auth.cleanup"},
		{ActorType: ActorAnonymous, Action: "auth.login_failed"},
		User(id, "admin.user_suspended").Target("user", uuid.NewString()),
	}
	for _, e := range good {
		if err := validate(e); err != nil {
			t.Errorf("%+v: %v", e, err)
		}
	}
	bad := []Event{
		{ActorType: ActorUser, Action: "auth.login"},
		{ActorType: ActorSystem, ActorID: id, Action: "auth.login"},
		{ActorType: "robot", Action: "auth.login"},
		User(id, "Login"),
		User(id, "auth"),
		User(id, "auth.x").Target("User Type", "1"),
		{ActorType: ActorSystem, Action: "auth.x", TargetID: "1"},
	}
	for _, e := range bad {
		if err := validate(e); !errors.Is(err, ErrInvalidEvent) {
			t.Errorf("%+v should be invalid, got %v", e, err)
		}
	}
}

func TestRedactAndCanonical(t *testing.T) {
	m := redact(map[string]any{
		"email": "a@example.com", "password": "hunter2",
		"nested": map[string]any{"refresh_token": "x", "ok": 1},
	})
	if m["password"] != "[REDACTED]" || m["nested"].(map[string]any)["refresh_token"] != "[REDACTED]" || m["email"] != "a@example.com" {
		t.Fatalf("redaction wrong: %v", m)
	}
	type item struct {
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	got, err := sanitizeMetadata(map[string]any{
		"list":    []any{map[string]any{"secret": "s1", "n": 1}},
		"structs": []item{{Name: "a", Token: "t1"}},
		"typed":   []map[string]string{{"password": "p1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"s1", "t1", "p1"} {
		if strings.Contains(string(got), leak) {
			t.Fatalf("value %q survived redaction inside an array: %s", leak, got)
		}
	}
	if !strings.Contains(string(got), `"name":"a"`) || !strings.Contains(string(got), `"n":1`) {
		t.Fatalf("non-sensitive values lost: %s", got)
	}
	a, err := canonicalMetadata(map[string]any{"b": 1, "a": "x", "c": map[string]any{"z": 1.5, "y": true}})
	if err != nil {
		t.Fatal(err)
	}
	// jsonb reorders keys; canonicalisation must give the same bytes back.
	b, err := canonicalJSON([]byte(`{"c": {"y": true, "z": 1.5}, "a": "x", "b": 1}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("canonical forms differ: %s vs %s", a, b)
	}
	if _, err := canonicalJSON([]byte(`[1]`)); err == nil {
		t.Fatal("non-object metadata must be rejected")
	}
}

func withRequest(ip string) context.Context {
	ctx := reqctx.WithRequestID(context.Background(), "req-"+uuid.NewString()[:8])
	ctx = reqctx.WithCorrelationID(ctx, "corr-1")
	ctx = reqctx.WithUserAgent(ctx, "RouteVPN-Test/1.0")
	if ip != "" {
		ctx = reqctx.WithClientIP(ctx, netip.MustParseAddr(ip))
	}
	return ctx
}

func record(t *testing.T, pool *pgxpool.Pool, ctx context.Context, e Event) {
	t.Helper()
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return Record(ctx, tx, e) }); err != nil {
		t.Fatalf("record: %v", err)
	}
}

func mustVerify(t *testing.T, pool *pgxpool.Pool) VerifyResult {
	t.Helper()
	res, err := Verify(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRecordVerifyAndTamperDetection(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	actor := uuid.New()
	// Mix of IPv4, compressible IPv6, no IP, metadata with numbers and nesting.
	record(t, pool, withRequest("203.0.113.9"), User(actor, "auth.login_succeeded").With("method", "password"))
	record(t, pool, withRequest("2001:db8:0:0:1:0:0:1"), User(actor, "admin.user_suspended").
		Target("user", uuid.NewString()).With("reason", "abuse").With("count", 3).With("ratio", 0.5))
	record(t, pool, context.Background(), Event{ActorType: ActorSystem, Action: "auth.cleanup_ran",
		Metadata: map[string]any{"deleted": map[string]any{"sessions": 2, "tokens": 10}}})
	record(t, pool, withRequest("198.51.100.1"), Event{ActorType: ActorAnonymous, Action: "auth.login_failed",
		Metadata: map[string]any{"email": "x@example.com", "password": "should-not-be-stored"}})

	res := mustVerify(t, pool)
	if !res.OK() || res.Checked != 4 {
		t.Fatalf("fresh chain must verify: %+v", res)
	}

	// Secrets never reach the table.
	var meta string
	if err := pool.QueryRow(context.Background(), `SELECT metadata::text FROM audit_logs WHERE action = 'auth.login_failed'`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(meta, "should-not-be-stored") {
		t.Fatalf("password stored in audit metadata: %s", meta)
	}

	ctx := context.Background()
	// The application role can neither change rows nor disable the guard.
	for _, q := range []string{
		`UPDATE audit_logs SET metadata = '{}'`,
		`ALTER TABLE audit_logs DISABLE TRIGGER audit_logs_no_update_delete`,
	} {
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Fatalf("application role ran %q", q)
		}
	}
	// Simulate an attacker with table-owner rights who disables the guard.
	owner := dbtest.OwnerPool(t, dsn)
	if _, err := owner.Exec(ctx, `ALTER TABLE audit_logs DISABLE TRIGGER audit_logs_no_update_delete`); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, `UPDATE audit_logs SET metadata = '{"reason": "nothing"}' WHERE action = 'admin.user_suspended'`); err != nil {
		t.Fatal(err)
	}
	res = mustVerify(t, pool)
	if res.OK() || res.BrokenAt != 2 || !strings.Contains(res.Reason, "modified") {
		t.Fatalf("modification not detected: %+v", res)
	}
}

func TestDeletionIsDetected(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		record(t, pool, ctx, Event{ActorType: ActorSystem, Action: "test.event", Metadata: map[string]any{"i": i}})
	}
	owner := dbtest.OwnerPool(t, dsn)
	if _, err := owner.Exec(ctx, `ALTER TABLE audit_logs DISABLE TRIGGER audit_logs_no_update_delete`); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, `DELETE FROM audit_logs WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	res := mustVerify(t, pool)
	if res.OK() || res.BrokenAt != 3 || !strings.Contains(res.Reason, "removed") {
		t.Fatalf("deletion not detected: %+v", res)
	}
}

func TestConcurrentWritersKeepALinearChain(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := withRequest(fmt.Sprintf("10.0.0.%d", i%250+1))
			errs <- pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				return Record(ctx, tx, User(uuid.New(), "test.concurrent").With("i", i))
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if res := mustVerify(t, pool); !res.OK() || res.Checked != 40 {
		t.Fatalf("concurrent writes broke the chain: %+v", res)
	}
}

func TestRolledBackEventsLeaveNoTrace(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	record(t, pool, ctx, Event{ActorType: ActorSystem, Action: "test.kept"})
	_ = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := Record(ctx, tx, Event{ActorType: ActorSystem, Action: "test.rolled_back"}); err != nil {
			return err
		}
		return errors.New("domain failure")
	})
	record(t, pool, ctx, Event{ActorType: ActorSystem, Action: "test.after"})
	res := mustVerify(t, pool)
	if !res.OK() || res.Checked != 2 {
		t.Fatalf("rollback must not break the chain: %+v", res)
	}
}

func TestListFiltersAndPaginates(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	alice, bob := uuid.New(), uuid.New()
	target := uuid.NewString()
	for i := 0; i < 5; i++ {
		record(t, pool, withRequest("203.0.113.1"), User(alice, "auth.login_succeeded"))
	}
	record(t, pool, withRequest("203.0.113.2"), User(bob, "admin.user_suspended").Target("user", target))

	ctx := context.Background()
	page1, next, err := List(ctx, pool, Filter{ActorID: &alice, Limit: 3})
	if err != nil || len(page1) != 3 || next == 0 {
		t.Fatalf("page1: %d next=%d err=%v", len(page1), next, err)
	}
	page2, next2, err := List(ctx, pool, Filter{ActorID: &alice, Limit: 3, BeforeID: next})
	if err != nil || len(page2) != 2 || next2 != 0 {
		t.Fatalf("page2: %d next=%d err=%v", len(page2), next2, err)
	}
	if page1[0].ID <= page1[2].ID || page2[0].ID >= page1[2].ID {
		t.Fatal("entries must be newest first and pages must not overlap")
	}
	byTarget, _, err := List(ctx, pool, Filter{TargetType: "user", TargetID: target, Limit: 10})
	if err != nil || len(byTarget) != 1 || byTarget[0].ClientIP != "203.0.113.2" || byTarget[0].UserAgent != "RouteVPN-Test/1.0" {
		t.Fatalf("target filter: %+v %v", byTarget, err)
	}
	var meta map[string]any
	if err := json.Unmarshal(byTarget[0].Metadata, &meta); err != nil {
		t.Fatal(err)
	}
	if _, _, err := List(ctx, pool, Filter{Limit: 0}); err == nil {
		t.Fatal("limit 0 must be rejected")
	}
}

func TestVerifyInBatchesAndTask(t *testing.T) {
	old := verifyBatch
	verifyBatch = 3
	t.Cleanup(func() { verifyBatch = old })
	pool, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ { // 3 full batches and a partial one
		record(t, pool, ctx, Event{ActorType: ActorSystem, Action: "test.event", Metadata: map[string]any{"i": i}})
	}
	if res := mustVerify(t, pool); !res.OK() || res.Checked != 10 {
		t.Fatalf("batched verify: %+v", res)
	}
	// Exactly a multiple of the batch size: the loop ends on an empty batch.
	for i := 10; i < 12; i++ {
		record(t, pool, ctx, Event{ActorType: ActorSystem, Action: "test.event", Metadata: map[string]any{"i": i}})
	}
	if res := mustVerify(t, pool); !res.OK() || res.Checked != 12 {
		t.Fatalf("verify of 12 records: %+v", res)
	}

	reg := prometheus.NewRegistry()
	task, err := VerifyTask(pool, logger.Discard(), reg)
	if err != nil || task.Name != "audit_chain_verify" {
		t.Fatalf("task: %+v %v", task, err)
	}
	gauge := func(name string) float64 {
		t.Helper()
		mfs, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, mf := range mfs {
			if mf.GetName() == name {
				return mf.GetMetric()[0].GetGauge().GetValue()
			}
		}
		t.Fatalf("metric %s missing", name)
		return 0
	}
	if err := task.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if gauge("routevpn_audit_chain_intact") != 1 || gauge("routevpn_audit_chain_records") != 12 ||
		gauge("routevpn_audit_chain_verified_timestamp_seconds") == 0 {
		t.Fatal("gauges after an intact chain")
	}
	// A modification in a later batch is found, and the gauge drops to 0.
	owner := dbtest.OwnerPool(t, dsn)
	if _, err := owner.Exec(ctx, `ALTER TABLE audit_logs DISABLE TRIGGER audit_logs_no_update_delete`); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, `UPDATE audit_logs SET action = 'test.tampered' WHERE id = 8`); err != nil {
		t.Fatal(err)
	}
	if res := mustVerify(t, pool); res.OK() || res.BrokenAt != 8 || res.Checked != 8 {
		t.Fatalf("tampering in batch 3: %+v", res)
	}
	if err := task.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if gauge("routevpn_audit_chain_intact") != 0 {
		t.Fatal("broken chain not reported")
	}
}

// located is a request from home with the location Cloudflare reported,
// as the origin middleware resolves it.
func located(ip, country, city string) context.Context {
	ctx := withRequest(ip)
	return origin.With(ctx, origin.Origin{IP: netip.MustParseAddr(ip), Country: country, City: city})
}

// insertV1 appends a version-1 record the way the release before 00069
// wrote it (no location columns, hash_version left at its default).
func insertV1(t *testing.T, pool *pgxpool.Pool, r row) {
	t.Helper()
	ctx := context.Background()
	r.Version = 1
	prev := genesis
	if err := pool.QueryRow(ctx, `SELECT hash FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&prev); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	meta, err := sanitizeMetadata(map[string]any{"v": 1})
	if err != nil {
		t.Fatal(err)
	}
	r.Metadata = meta
	hash, err := r.hash(prev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO audit_logs (occurred_at, actor_type, action, client_ip, user_agent, metadata, prev_hash, hash)
		VALUES ($1, $2, $3, $4::inet, $5, $6::jsonb, $7, $8)`, r.OccurredAt, r.ActorType, r.Action, nullStr(r.ClientIP),
		nullStr(r.UserAgent), string(r.Metadata), prev, hash); err != nil {
		t.Fatal(err)
	}
}

// TestHashVersions (ADR-0049 §4): records written before 00069 (version 1)
// still verify, records written with AUDIT_RECORD_LOCATION on are version 2
// and cover the country and city,
// a chain mixing both verifies, and changing a version-2 location, adding
// one to a version-1 record or downgrading a record's version breaks it.
func TestHashVersions(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	insertV1(t, pool, row{OccurredAt: at, ActorType: "system", Action: "test.old_event", ClientIP: "203.0.113.4", UserAgent: "old/1"})
	insertV1(t, pool, row{OccurredAt: at.Add(time.Second), ActorType: "anonymous", Action: "test.old_event"})
	if res := mustVerify(t, pool); !res.OK() || res.Checked != 2 {
		t.Fatalf("version-1 chain: %+v", res)
	}

	actor := uuid.New()
	on := func(ctx context.Context) context.Context { return WithLocation(ctx, true) }
	record(t, pool, on(located("192.0.2.33", "BD", "Dhaka")), User(actor, "auth.login_succeeded"))
	// Through a node: the middleware dropped the location.
	record(t, pool, on(origin.With(withRequest("198.51.100.20"), origin.Origin{IP: netip.MustParseAddr("198.51.100.20"), ViaNode: true})),
		User(actor, "auth.login_succeeded"))
	record(t, pool, on(located("2001:db8::9", "BD", "ঢাকা")), User(actor, "auth.login_succeeded"))
	record(t, pool, on(context.Background()), Event{ActorType: ActorSystem, Action: "test.event"})
	if res := mustVerify(t, pool); !res.OK() || res.Checked != 6 {
		t.Fatalf("mixed chain: %+v", res)
	}

	type stored struct {
		version       int16
		country, city *string
	}
	read := func(id int) stored {
		t.Helper()
		var s stored
		if err := pool.QueryRow(ctx, `SELECT hash_version, client_country, client_city FROM audit_logs WHERE id = $1`, id).
			Scan(&s.version, &s.country, &s.city); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := read(1); s.version != 1 || s.country != nil {
		t.Fatalf("old record: %+v", s)
	}
	if s := read(3); s.version != 2 || s.country == nil || *s.country != "BD" || s.city == nil || *s.city != "Dhaka" {
		t.Fatalf("located record: %+v", s)
	}
	if s := read(4); s.version != 2 || s.country != nil || s.city != nil {
		t.Fatalf("through a node: %+v", s)
	}
	if s := read(6); s.version != 2 || s.country != nil {
		t.Fatalf("system record: %+v", s)
	}

	// List shows them.
	entries, _, err := List(ctx, pool, Filter{ActorID: &actor, Limit: 10})
	if err != nil || len(entries) != 3 {
		t.Fatalf("list: %d %v", len(entries), err)
	}
	if e := entries[0]; e.ClientCountry != "BD" || e.ClientCity != "ঢাকা" || e.ClientIP != "2001:db8::9" {
		t.Fatalf("newest entry: %q %q %q", e.ClientCountry, e.ClientCity, e.ClientIP)
	}
	if e := entries[1]; e.ClientCountry != "" || e.ClientCity != "" || e.ClientIP != "198.51.100.20" {
		t.Fatalf("entry through a node: %q %q", e.ClientCountry, e.ClientCity)
	}

	owner := dbtest.OwnerPool(t, dsn)
	if _, err := owner.Exec(ctx, `ALTER TABLE audit_logs DISABLE TRIGGER audit_logs_no_update_delete`); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		tamper, restore string
		broken          int64
	}{
		"version-2 country": {`UPDATE audit_logs SET client_country = 'IN' WHERE id = 3`, `UPDATE audit_logs SET client_country = 'BD' WHERE id = 3`, 3},
		"version-2 city":    {`UPDATE audit_logs SET client_city = 'Chittagong' WHERE id = 5`, `UPDATE audit_logs SET client_city = 'ঢাকা' WHERE id = 5`, 5},
		"location removed":  {`UPDATE audit_logs SET client_country = NULL WHERE id = 3`, `UPDATE audit_logs SET client_country = 'BD' WHERE id = 3`, 3},
		"location added":    {`UPDATE audit_logs SET client_country = 'US' WHERE id = 4`, `UPDATE audit_logs SET client_country = NULL WHERE id = 4`, 4},
		"location on a v1":  {`UPDATE audit_logs SET client_country = 'US' WHERE id = 1`, `UPDATE audit_logs SET client_country = NULL WHERE id = 1`, 1},
		"version lowered":   {`UPDATE audit_logs SET hash_version = 1 WHERE id = 6`, `UPDATE audit_logs SET hash_version = 2 WHERE id = 6`, 6},
		"version raised":    {`UPDATE audit_logs SET hash_version = 2 WHERE id = 2`, `UPDATE audit_logs SET hash_version = 1 WHERE id = 2`, 2},
		"v1 content":        {`UPDATE audit_logs SET user_agent = 'new/2' WHERE id = 1`, `UPDATE audit_logs SET user_agent = 'old/1' WHERE id = 1`, 1},
	} {
		if _, err := owner.Exec(ctx, tc.tamper); err != nil {
			t.Fatal(err)
		}
		if res := mustVerify(t, pool); res.OK() || res.BrokenAt != tc.broken || !strings.Contains(res.Reason, "modified") {
			t.Errorf("%s: %+v, want broken at %d", name, res, tc.broken)
		}
		if _, err := owner.Exec(ctx, tc.restore); err != nil {
			t.Fatal(err)
		}
		if res := mustVerify(t, pool); !res.OK() {
			t.Fatalf("%s: restoring did not mend the chain: %+v", name, res)
		}
	}
}

func TestHashVersionForms(t *testing.T) {
	r := row{OccurredAt: time.Date(2026, 12, 22, 7, 0, 0, 0, time.UTC), ActorType: "system", Action: "test.event",
		ClientIP: "192.0.2.1", Metadata: json.RawMessage(`{}`)}
	r.Version = 1
	h1, err := r.hash(genesis)
	if err != nil {
		t.Fatal(err)
	}
	// Version 1 ignores the location; version 2 covers it.
	r.ClientCountry, r.ClientCity = "BD", "Dhaka"
	if h, _ := r.hash(genesis); string(h) != string(h1) {
		t.Fatal("version 1 depends on the location")
	}
	r.Version = 2
	h2, err := r.hash(genesis)
	if err != nil || string(h2) == string(h1) {
		t.Fatalf("version 2: %v", err)
	}
	r.ClientCity = "Chittagong"
	if h, _ := r.hash(genesis); string(h) == string(h2) {
		t.Fatal("version 2 ignores the city")
	}
	r.Version = 3
	if _, err := r.hash(genesis); !errors.Is(err, errUnknownVersion) {
		t.Fatalf("unknown version: %v", err)
	}
}

// TestRecordLocationFlag (AUDIT_RECORD_LOCATION, ADR-0049 §4): off, which is
// the default, Record writes exactly the previous release's form (version 1,
// no country or city) even when the request has a location, so a release
// before 00069 still verifies the chain; on, version 2 with the location.
// Turning it off again goes back to version 1, and the chain verifies.
func TestRecordLocationFlag(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	actor := uuid.New()
	home := located("192.0.2.33", "BD", "Dhaka")

	record(t, pool, home, User(actor, "auth.login_succeeded"))                                    // no setting: off
	record(t, pool, WithLocation(home, false), User(actor, "auth.login_succeeded"))               // explicitly off
	record(t, pool, WithLocation(home, true), User(actor, "auth.login_succeeded"))                // on
	record(t, pool, WithLocation(home, false), User(actor, "auth.logout"))                        // off again
	record(t, pool, WithLocation(ctx, true), Event{ActorType: ActorSystem, Action: "test.event"}) // on, no request

	want := []struct {
		version       int16
		country, city string
	}{{1, "", ""}, {1, "", ""}, {2, "BD", "Dhaka"}, {1, "", ""}, {2, "", ""}}
	rows, err := pool.Query(ctx, `SELECT hash_version, COALESCE(client_country, ''), COALESCE(client_city, ''),
		client_country IS NULL AND client_city IS NULL FROM audit_logs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var version int16
		var country, city string
		var null bool
		if err := rows.Scan(&version, &country, &city, &null); err != nil {
			t.Fatal(err)
		}
		if i >= len(want) {
			t.Fatalf("unexpected record %d", i+1)
		}
		w := want[i]
		if version != w.version || country != w.country || city != w.city || (w.version == 1 && !null) {
			t.Errorf("record %d: version %d %q %q (null %v), want %+v", i+1, version, country, city, null, w)
		}
		i++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if i != len(want) {
		t.Fatalf("%d records, want %d", i, len(want))
	}
	if res := mustVerify(t, pool); !res.OK() || res.Checked != int64(len(want)) {
		t.Fatalf("chain: %+v", res)
	}
}
