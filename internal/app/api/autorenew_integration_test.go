package api

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

// TestAutoRenewHTTPFlow: a customer turns automatic renewal on and off for
// themselves only, staff see it, and the renewal shows in the ledger
// (ADR-0055).
func TestAutoRenewHTTPFlow(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	_, other, _ := s.signUp("other")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 30, "device_limit": 2,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	s.expect(plan, 201, "")
	planID := plan.data()["id"].(string)
	const mine = "/api/v1/wallet/auto-renew"
	theirs := "/api/v1/admin/users/" + custID + "/wallet/auto-renew"
	on := map[string]any{"enabled": true, "plan_id": planID, "amount_minor": 30000, "duration_days": 30}
	want := func(r response, fields map[string]any) {
		t.Helper()
		s.expect(r, 200, "")
		if got := keysOf(r.data()); got != "agreed_days,agreed_minor,amount_minor,changes_plan,currency,duration_days,enabled,ends_at,excess_devices,missing_minor,pending_minor,plan_id,plan_name,renews_at,status" {
			t.Fatalf("it shows %s", got)
		}
		for k, v := range fields {
			if r.data()[k] != v {
				t.Fatalf("%s is %v, want %v: %s", k, r.data()[k], v, r.raw)
			}
		}
	}

	// Who may ask.
	s.expect(s.do("GET", mine, "", nil), 401, "unauthenticated")
	s.expect(s.do("PUT", mine, "", on), 401, "unauthenticated")
	s.expect(s.do("GET", theirs, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", theirs, cust, nil), 403, "")
	s.expect(s.do("GET", theirs, other, nil), 403, "")
	s.expect(s.do("GET", "/api/v1/admin/users/"+uuid.NewString()+"/wallet/auto-renew", support, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/admin/users/x/wallet/auto-renew", support, nil), 400, "invalid_request")
	s.expect(s.do("PUT", theirs, boss, on), 405, "")

	// Nothing to renew yet.
	want(s.do("GET", mine, cust, nil), map[string]any{"enabled": false, "status": "unavailable", "plan_id": nil, "plan_name": nil, "duration_days": nil,
		"amount_minor": nil, "agreed_minor": nil, "agreed_days": nil, "missing_minor": 0.0, "pending_minor": 0.0, "currency": "BDT", "renews_at": nil, "ends_at": nil})
	s.expect(s.do("PUT", mine, cust, on), 409, "conflict")

	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]any{"user_id": custID, "plan_id": planID}), 201, "")
	want(s.do("GET", mine, cust, nil), map[string]any{"enabled": false, "status": "off", "plan_id": planID, "plan_name": "Month", "duration_days": 30.0,
		"amount_minor": 30000.0, "agreed_minor": nil, "agreed_days": nil, "missing_minor": 30000.0})
	sub := s.do("GET", "/api/v1/subscriptions/current", cust, nil)
	s.expect(sub, 200, "")
	want(s.do("GET", mine, cust, nil), map[string]any{"ends_at": sub.data()["ends_at"]})

	// The body is strict in both directions.
	for field, body := range map[string]map[string]any{
		"enabled":       {"plan_id": planID, "amount_minor": 30000, "duration_days": 30},
		"plan_id":       {"enabled": true, "amount_minor": 30000, "duration_days": 30},
		"amount_minor":  {"enabled": true, "plan_id": planID, "duration_days": 30},
		"duration_days": {"enabled": true, "plan_id": planID, "amount_minor": 30000},
	} {
		s.expectFields(s.do("PUT", mine, cust, body), field)
	}
	s.expectFields(s.do("PUT", mine, cust, map[string]any{"enabled": true, "plan_id": "month", "amount_minor": 0, "duration_days": 0}), "plan_id", "amount_minor", "duration_days")
	s.expectFields(s.do("PUT", mine, cust, map[string]any{"enabled": true, "plan_id": 7, "amount_minor": "30000", "duration_days": "30"}), "plan_id", "amount_minor", "duration_days")
	s.expectFields(s.do("PUT", mine, cust, map[string]any{"enabled": false, "plan_id": planID, "amount_minor": 30000, "duration_days": 30}), "plan_id", "amount_minor", "duration_days")
	s.expectFields(s.do("PUT", mine, cust, map[string]any{"enabled": false, "plan_id": nil}), "plan_id")
	s.expect(s.do("PUT", mine, cust, map[string]any{"enabled": false, "user_id": custID}), 422, "validation_failed")
	s.expect(s.do("PUT", mine, cust, map[string]any{"enabled": true, "plan_id": planID, "amount_minor": 29000, "duration_days": 30}), 409, "price_changed")
	s.expect(s.do("PUT", mine, cust, map[string]any{"enabled": true, "plan_id": uuid.NewString(), "amount_minor": 30000, "duration_days": 30}), 409, "conflict")
	s.expect(s.do("PUT", mine, cust, map[string]any{"enabled": true, "plan_id": planID, "amount_minor": 30000, "duration_days": 31}), 409, "price_changed")
	want(s.do("GET", mine, cust, nil), map[string]any{"enabled": false})

	want(s.do("PUT", mine, cust, on), map[string]any{"enabled": true, "status": "needs_money", "agreed_minor": 30000.0, "agreed_days": 30.0, "missing_minor": 30000.0})
	want(s.do("GET", theirs, support, nil), map[string]any{"enabled": true, "status": "needs_money", "plan_id": planID})
	want(s.do("GET", mine, other, nil), map[string]any{"enabled": false, "status": "unavailable", "plan_id": nil})

	s.expect(s.do("POST", "/api/v1/admin/users/"+custID+"/wallet/topups", boss, map[string]any{"method": "cash", "amount_minor": 50000, "reference": "R-0001"}), 201, "")
	want(s.do("GET", mine, cust, nil), map[string]any{"status": "scheduled", "missing_minor": 0.0})

	// The worker renews it on the last day. A purchase from a page read
	// before that buys nothing.
	buy := func(end any) response {
		return s.do("POST", "/api/v1/wallet/purchases", cust, map[string]any{"plan_id": planID, "amount_minor": 30000, "expected_ends_at": end})
	}
	for _, bad := range []any{nil, "tomorrow", 7} {
		s.expectFields(buy(bad), "expected_ends_at")
	}
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `UPDATE subscriptions SET ends_at = now() + interval '1 hour', starts_at = now() - interval '29 days' WHERE user_id = $1`, custID); err != nil {
		t.Fatal(err)
	}
	seen := s.do("GET", mine, cust, nil).data()["ends_at"]
	worker, err := payments.NewService(s.pool, nil, subscriptions.NewService(s.pool, nil, logger.Discard(), nil), nil, wallet.Ledger{}, nil, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := worker.RenewDue(ctx); err != nil || n != 1 {
		t.Fatalf("renewed %d: %v", n, err)
	}
	s.expect(buy(seen), 409, "conflict")
	// The end as it is read now is accepted: only the money is missing.
	s.expect(buy(s.do("GET", "/api/v1/subscriptions/current", cust, nil).data()["ends_at"]), 409, "insufficient_balance")
	for _, path := range []string{"/api/v1/wallet/transactions", "/api/v1/admin/users/" + custID + "/wallet/transactions"} {
		token := cust
		if path != "/api/v1/wallet/transactions" {
			token = support
		}
		r := s.do("GET", path, token, nil)
		s.expect(r, 200, "")
		rows := r.body["data"].([]any)
		first, second := rows[0].(map[string]any), rows[1].(map[string]any)
		if len(rows) != 2 || first["kind"] != "purchase" || first["automatic"] != true || first["plan_name"] != "Month" || second["automatic"] != false {
			t.Fatalf("%s: %s", path, r.raw)
		}
	}
	want(s.do("GET", mine, cust, nil), map[string]any{"status": "needs_money", "missing_minor": 10000.0})

	// Off, twice, with nothing but the switch.
	for range 2 {
		want(s.do("PUT", mine, cust, map[string]any{"enabled": false}), map[string]any{"enabled": false, "status": "off", "agreed_minor": 30000.0})
	}
}

// TestPlanChangeHTTPFlow: quotes, a change now, one at the next term and its
// withdrawal, for the caller only (ADR-0056).
func TestPlanChangeHTTPFlow(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	_, cust, _ := s.signUp("cust")
	_, other, _ := s.signUp("other")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)
	plan := func(code string, price int) string {
		r := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": code, "name": code, "duration_days": 30, "device_limit": 2,
			"prices": []map[string]any{{"currency": "BDT", "amount_minor": price}}})
		s.expect(r, 201, "")
		return r.data()["id"].(string)
	}
	basic, pro, small := plan("basic", 30000), plan("pro", 70000), plan("small", 20000)
	const path = "/api/v1/wallet/plan-changes"
	quotes := func(token string) map[string]map[string]any {
		t.Helper()
		r := s.do("GET", path, token, nil)
		s.expect(r, 200, "")
		out := map[string]map[string]any{}
		for _, q := range r.body["data"].([]any) {
			q := q.(map[string]any)
			if got := keysOf(q); got != "amount_minor,currency,days_left,duration_days,ends_at,excess_devices,extra_bytes,plan_id,price_minor,renews_at,scheduled,starts" {
				t.Fatalf("it shows %s", got)
			}
			out[q["plan_id"].(string)] = q
		}
		return out
	}
	body := func(q map[string]any) map[string]any {
		return map[string]any{"plan_id": q["plan_id"], "starts": q["starts"], "amount_minor": q["amount_minor"], "price_minor": q["price_minor"],
			"duration_days": q["duration_days"], "expected_ends_at": q["ends_at"], "renews": q["renews_at"] != nil, "extra_bytes": q["extra_bytes"]}
	}
	for _, m := range []string{"GET", "POST", "DELETE"} {
		s.expect(s.do(m, path, "", map[string]any{}), 401, "unauthenticated")
	}
	s.expectFields(s.do("POST", path, cust, map[string]any{"starts": "later", "amount_minor": -1, "price_minor": 0, "duration_days": 0}),
		"plan_id", "starts", "amount_minor", "price_minor", "duration_days", "expected_ends_at", "renews", "extra_bytes")
	s.expect(s.do("POST", path, cust, map[string]any{"user_id": custID}), 422, "validation_failed")
	if q := quotes(cust); len(q) != 0 {
		t.Fatalf("without a subscription: %v", q)
	}

	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]any{"user_id": custID, "plan_id": basic}), 201, "")
	q := quotes(cust)
	if len(q) != 2 || q[pro]["starts"] != "now" || q[pro]["amount_minor"] != 40000.0 || q[pro]["renews_at"] != nil || q[small]["starts"] != "next_term" {
		t.Fatalf("quotes: %v", q)
	}
	s.expect(s.do("POST", path, cust, body(q[pro])), 409, "insufficient_balance")
	s.expect(s.do("POST", path, other, body(q[pro])), 409, "conflict")
	wrong := body(q[pro])
	wrong["amount_minor"] = 100
	s.expect(s.do("POST", path, cust, wrong), 409, "price_changed")

	r := s.do("POST", path, cust, body(q[small]))
	s.expect(r, 201, "")
	if next := r.data()["auto_renew"].(map[string]any); r.data()["purchase"] != nil || next["changes_plan"] != true || next["plan_name"] != "small" || next["enabled"] != true {
		t.Fatalf("scheduled: %s", r.raw)
	}
	if !quotes(cust)[small]["scheduled"].(bool) {
		t.Fatal("not shown as scheduled")
	}
	s.expect(s.do("DELETE", path, other, nil), 200, "") // has none; touches nobody else's
	if !quotes(cust)[small]["scheduled"].(bool) {
		t.Fatal("another customer withdrew it")
	}
	if r := s.do("DELETE", path, cust, nil); r.data()["changes_plan"] != false || r.data()["enabled"] != false {
		t.Fatalf("withdrawn: %s", r.raw)
	}

	s.expect(s.do("POST", "/api/v1/admin/users/"+custID+"/wallet/topups", boss, map[string]any{"method": "cash", "amount_minor": 90000, "reference": "R-0002"}), 201, "")
	key := map[string]string{"Idempotency-Key": uuid.NewString()}
	first := s.doH("POST", path, cust, body(q[pro]), key)
	s.expect(first, 201, "")
	again := s.doH("POST", path, cust, body(q[pro]), key)
	s.expect(again, 201, "")
	bought := first.data()["purchase"].(map[string]any)
	if bought["balance_minor"] != 50000.0 || bought["subscription"].(map[string]any)["plan"].(map[string]any)["id"] != pro {
		t.Fatalf("bought: %s", first.raw)
	}
	if b := s.do("GET", "/api/v1/wallet", cust, nil).data()["balance_minor"]; b != 50000.0 {
		t.Fatalf("balance %v after the same request twice", b)
	}
}
