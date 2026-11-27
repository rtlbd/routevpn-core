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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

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
