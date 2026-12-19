package api

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func TestBusinessHTTPFlow(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	checker, _ := s.staffWithMFA("checker", admin.RoleAdmin)
	maker, _ := s.staffWithMFA("maker", admin.RoleAdmin)
	_, cust, _ := s.signUp("cust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)

	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 30, "device_limit": 2,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	s.expect(plan, 201, "")
	planID := plan.data()["id"].(string)

	// No payment provider is configured: checkout is unavailable, and the
	// webhook endpoint knows no provider.
	r := s.do("POST", "/api/v1/payments", cust, map[string]string{"plan_id": planID, "currency": "BDT"})
	s.expect(r, 503, "payment_provider_unavailable")
	if r.header.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	s.expect(s.do("POST", "/api/v1/payments", cust, map[string]string{"plan_id": "x", "currency": "bdt"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/payments/webhooks/stripe", "", map[string]string{"id": "evt"}), 404, "not_found")

	// Manual payment by an administrator.
	body := map[string]string{"user_id": custID, "plan_id": planID, "currency": "BDT", "reference": "bank-123", "note": "branch office"}
	s.expect(s.do("POST", "/api/v1/admin/payments", support, body), 403, "forbidden")
	idem := map[string]string{"Idempotency-Key": "pay-" + uuid.NewString()}
	r = s.doH("POST", "/api/v1/admin/payments", boss, body, idem)
	s.expect(r, 201, "")
	payID := r.data()["id"].(string)
	if r.data()["status"] != "succeeded" || r.data()["provider"] != "manual" || r.data()["received_minor"].(float64) != 30000 {
		t.Fatalf("manual payment: %v", r.data())
	}
	if again := s.doH("POST", "/api/v1/admin/payments", boss, body, idem); again.code != 201 || again.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d", again.code)
	}
	s.expect(s.doH("POST", "/api/v1/admin/payments", boss, body, map[string]string{"Idempotency-Key": "pay-" + uuid.NewString()}), 409, "conflict")
	cur := s.do("GET", "/api/v1/subscriptions/current", cust, nil)
	if cur.data()["status"] != "active" {
		t.Fatalf("subscription after payment: %v", cur.raw)
	}
	// The customer sees invoice, payment and ledger; support can read.
	invs := s.do("GET", "/api/v1/invoices", cust, nil)
	s.expect(invs, 200, "")
	list := invs.body["data"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["status"] != "paid" {
		t.Fatalf("invoices: %v", invs.raw)
	}
	if p := s.do("GET", "/api/v1/payments/"+payID, cust, nil); p.code != 200 || strings.Contains(p.raw, "bank-123") {
		t.Fatalf("customer payment view (no admin fields): %d %s", p.code, p.raw)
	}
	_, other, _ := s.signUp("other")
	s.expect(s.do("GET", "/api/v1/payments/"+payID, other, nil), 404, "not_found")
	if tx := s.do("GET", "/api/v1/transactions", cust, nil); len(tx.body["data"].([]any)) != 1 {
		t.Fatalf("transactions: %s", tx.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/payments/"+payID, support, nil), 200, "")
	for _, st := range []string{"pending", "succeeded", "failed", "review", "refunded", "returned"} {
		s.expect(s.do("GET", "/api/v1/admin/payments?status="+st, support, nil), 200, "")
	}
	s.expect(s.do("GET", "/api/v1/admin/payments?status=paid", support, nil), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/admin/payments/"+payID+"/refund", support, map[string]any{"amount_minor": 1, "reason": "x"}), 403, "forbidden")
	r = s.do("POST", "/api/v1/admin/payments/"+payID+"/refund", boss, map[string]any{"amount_minor": 5000, "reason": "goodwill"})
	s.expect(r, 200, "")
	if r.data()["refunded_minor"].(float64) != 5000 || r.data()["status"] != "succeeded" {
		t.Fatalf("refund: %v", r.data())
	}
	s.expect(s.do("POST", "/api/v1/admin/payments/"+payID+"/refund", boss, map[string]any{"amount_minor": 30000, "reason": "too much"}), 422, "validation_failed")

	// Scratch cards: the card manager.
	// An administrator's staff batch waits for a second one.
	r = s.do("POST", "/api/v1/admin/card-batches", maker, map[string]any{"name": "Counter", "plan_id": planID, "count": 2})
	s.expect(r, 201, "")
	numbers := r.data()["numbers"].([]any)
	batch := r.data()["batch"].(map[string]any)
	batchID := batch["id"].(string)
	if len(numbers) != 2 || len(numbers[0].(string)) != 12 || batch["status"] != "pending" || batch["approved_at"] != nil ||
		r.data()["transaction"] != nil {
		t.Fatalf("batch: %v", r.data())
	}
	// A staff batch's cards work once another administrator approves it.
	s.expect(s.do("POST", "/api/v1/cards/redeem", other, map[string]string{"code": numbers[0].(string)}), 422, "invalid_card")
	if st := s.do("GET", "/api/v1/admin/card-stats", support, nil); st.code != 200 || st.data()["pending"].(float64) != 2 {
		t.Fatalf("stats while pending: %s", st.raw)
	}
	// The dashboard's "Awaiting approval" filters, for batches and for cards.
	if l := s.do("GET", "/api/v1/admin/card-batches?status=pending", support, nil); l.code != 200 ||
		len(l.body["data"].([]any)) != 1 || l.body["data"].([]any)[0].(map[string]any)["id"] != batchID {
		t.Fatalf("pending batches: %s", l.raw)
	}
	if c := s.do("GET", "/api/v1/admin/cards?batch_id="+batchID+"&status=pending", support, nil); c.code != 200 || len(c.body["data"].([]any)) != 2 {
		t.Fatalf("pending cards: %s", c.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/suspend", boss, map[string]string{"reason": "x"}), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/approve", support, map[string]string{"reason": "x"}), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/approve", maker, map[string]string{"reason": "mine"}), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/approve", checker, map[string]string{}), 422, "validation_failed")
	r = s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/approve", checker, map[string]string{"reason": "counted"})
	s.expect(r, 200, "")
	if r.data()["status"] != "active" || r.data()["approved_at"] == nil || r.data()["approved_by"] == nil ||
		r.data()["counts"].(map[string]any)["not_active"].(float64) != 2 {
		t.Fatalf("approved batch: %v", r.data())
	}
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/approve", checker, map[string]string{"reason": "again"}), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/admin/card-batches", support, map[string]any{"name": "x", "plan_id": planID, "count": 1}), 403, "forbidden")
	if b := s.do("GET", "/api/v1/admin/card-batches/"+batchID, support, nil); b.code != 200 || strings.Contains(b.raw, numbers[0].(string)) {
		t.Fatalf("batch view shows numbers: %s", b.raw)
	}
	r = s.do("POST", "/api/v1/cards/redeem", other, map[string]string{"code": numbers[0].(string)})
	s.expect(r, 200, "")
	if r.data()["created"] != true || r.data()["subscription"].(map[string]any)["status"] != "active" {
		t.Fatalf("redeem: %v", r.data())
	}
	s.expect(s.do("POST", "/api/v1/cards/redeem", other, map[string]string{"code": numbers[0].(string)}), 422, "invalid_card")
	s.expect(s.do("POST", "/api/v1/cards/redeem", other, map[string]string{"code": "AAAAA-AAAAA"}), 422, "invalid_card")
	if st := s.do("GET", "/api/v1/admin/card-stats", support, nil); st.code != 200 || st.data()["cards"].(float64) != 2 ||
		st.data()["active"].(float64) != 1 || st.data()["not_active"].(float64) != 1 {
		t.Fatalf("stats: %s", st.raw)
	}
	if c := s.do("GET", "/api/v1/admin/cards?batch_id="+batchID+"&status=active", support, nil); c.code != 200 || len(c.body["data"].([]any)) != 1 {
		t.Fatalf("cards: %s", c.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/cards?status=sold", support, nil), 422, "validation_failed")
	// The unused card can be exported again (cards:write); the redeemed one never.
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/export", support, nil), 403, "forbidden")
	if e := s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/export", boss, nil); e.code != 200 ||
		len(e.data()["cards"].([]any)) != 1 || e.data()["cards"].([]any)[0].(map[string]any)["number"] != numbers[1] ||
		e.data()["cards"].([]any)[0].(map[string]any)["serial"].(float64) != 2 {
		t.Fatalf("export: %s", e.raw)
	}
	if c := s.do("GET", "/api/v1/admin/cards?batch_id="+batchID+"&serial=2", support, nil); c.code != 200 ||
		len(c.body["data"].([]any)) != 1 || c.body["data"].([]any)[0].(map[string]any)["status"] != "not_active" {
		t.Fatalf("cards by serial: %s", c.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/cards?serial=0", support, nil), 422, "validation_failed")

	// One card (ADR-0041): show its number, suspend and reactivate it.
	cardID := func(serial string) string {
		c := s.do("GET", "/api/v1/admin/cards?batch_id="+batchID+"&serial="+serial, support, nil)
		s.expect(c, 200, "")
		return c.body["data"].([]any)[0].(map[string]any)["id"].(string)
	}
	used, unused := cardID("1"), cardID("2")
	reveal := "/api/v1/admin/cards/" + unused + "/reveal"
	s.expect(s.do("POST", reveal, "", map[string]string{"reason": "x"}), 401, "unauthenticated")
	s.expect(s.do("POST", reveal, support, map[string]string{"reason": "x"}), 403, "forbidden")
	// The reason is optional (ADR-0041, amended); unknown fields are not.
	s.expect(s.do("POST", reveal, checker, map[string]string{"why": "x"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/admin/cards/"+uuid.NewString()+"/reveal", checker, map[string]string{"reason": "x"}), 404, "not_found")
	rv := s.do("POST", reveal, checker, map[string]string{"reason": "customer lost the card"})
	s.expect(rv, 200, "")
	if rv.data()["number"] != numbers[1] || rv.header.Get("Cache-Control") != "no-store" ||
		rv.data()["card"].(map[string]any)["reveal_count"].(float64) != 1 {
		t.Fatalf("reveal: %s %v", rv.raw, rv.header)
	}
	// An active card's number too.
	if rv = s.do("POST", "/api/v1/admin/cards/"+used+"/reveal", boss, map[string]string{"reason": "support call"}); rv.code != 200 ||
		rv.data()["number"] != numbers[0] || rv.data()["card"].(map[string]any)["status"] != "active" {
		t.Fatalf("reveal active: %s", rv.raw)
	}
	suspend := "/api/v1/admin/cards/" + unused + "/suspend"
	s.expect(s.do("POST", suspend, "", map[string]string{"reason": "x"}), 401, "unauthenticated")
	s.expect(s.do("POST", suspend, support, map[string]string{"reason": "x"}), 403, "forbidden")
	s.expect(s.do("POST", suspend, checker, map[string]string{}), 422, "validation_failed")
	if c := s.do("POST", suspend, checker, map[string]string{"reason": "stolen"}); c.code != 200 || c.data()["status"] != "suspended" ||
		c.data()["suspend_reason"] != "stolen" {
		t.Fatalf("suspend card: %s", c.raw)
	}
	s.expect(s.do("POST", suspend, checker, map[string]string{"reason": "again"}), 409, "conflict")
	_, third, _ := s.signUp("third")
	s.expect(s.do("POST", "/api/v1/cards/redeem", third, map[string]string{"code": numbers[1].(string)}), 422, "invalid_card")
	s.expect(s.do("POST", "/api/v1/admin/cards/"+unused+"/reactivate", support, map[string]string{"reason": "x"}), 403, "forbidden")
	if c := s.do("POST", "/api/v1/admin/cards/"+unused+"/reactivate", checker, map[string]string{"reason": "found"}); c.code != 200 ||
		c.data()["status"] != "not_active" {
		t.Fatalf("reactivate card: %s", c.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/cards/"+unused+"/reactivate", checker, map[string]string{"reason": "again"}), 409, "conflict")

	// A superadmin's staff batch is approved when it is made.
	r = s.do("POST", "/api/v1/admin/card-batches", boss, map[string]any{"name": "Instant", "plan_id": planID, "count": 1})
	s.expect(r, 201, "")
	if b := r.data()["batch"].(map[string]any); b["status"] != "active" || b["self_approved"] != true {
		t.Fatalf("superadmin batch: %v", b)
	}
	// The card account it makes is named by its card in the users list.
	act := s.do("POST", "/api/v1/cards/activate", "", map[string]any{"code": r.data()["numbers"].([]any)[0],
		"device": map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)}})
	s.expect(act, 201, "")
	cardAccount := s.do("GET", "/api/v1/profile", accessOf(act), nil).data()["id"].(string)
	if u := s.do("GET", "/api/v1/admin/users/"+cardAccount, support, nil); u.code != 200 || u.data()["kind"] != "card" ||
		u.data()["card"].(map[string]any)["serial"].(float64) != 1 || u.data()["card"].(map[string]any)["batch_name"] != "Instant" {
		t.Fatalf("card account view: %s", u.raw)
	}
	if u := s.do("GET", "/api/v1/admin/users/"+custID, support, nil); u.code != 200 || u.data()["kind"] != "email" || u.data()["card"] != nil {
		t.Fatalf("e-mail account view: %s", u.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/suspend", boss, map[string]string{"reason": "check"}), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/suspend", boss, map[string]string{"reason": "check"}), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/reactivate", boss, map[string]string{"reason": "ok"}), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+batchID+"/remove", boss, map[string]string{"reason": "misprint"}), 200, "")
	if l := s.do("GET", "/api/v1/admin/card-batches", support, nil); l.code != 200 || len(l.body["data"].([]any)) != 1 ||
		l.body["data"].([]any)[0].(map[string]any)["name"] != "Instant" {
		t.Fatalf("removed batch listed: %s", l.raw)
	}

	// Resellers: account, wallet, plan, customers, sales, cards.
	resellerAccess, resellerID := s.staffWithMFA("partner", admin.RoleCustomer)
	_, plainAccess, _ := s.signUp("plain")
	// Not a reseller: forbidden, with or without two-factor authentication
	// (optional for resellers, ADR-0046).
	s.expect(s.do("GET", "/api/v1/reseller/account", plainAccess, nil), 403, "forbidden")
	s.expect(s.do("GET", "/api/v1/reseller/account", resellerAccess, nil), 403, "forbidden")
	// Nor can a reseller show or suspend any card through the admin API.
	s.expect(s.do("POST", "/api/v1/admin/cards/"+unused+"/reveal", resellerAccess, map[string]string{"reason": "x"}), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/cards/"+unused+"/suspend", resellerAccess, map[string]string{"reason": "x"}), 403, "forbidden")
	r = s.doH("POST", "/api/v1/admin/resellers", boss, map[string]string{"user_id": resellerID, "name": "Partner", "currency": "BDT"},
		map[string]string{"Idempotency-Key": "rs-" + uuid.NewString()})
	s.expect(r, 201, "")
	rid := r.data()["id"].(string)
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+rid+"/plans/"+planID, boss, map[string]any{"wholesale_minor": 20000, "retail_minor": 30000}), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/resellers/"+rid+"/credit", boss, map[string]any{"amount_minor": 30000, "reason": "deposit"}), 201, "")
	me := s.do("GET", "/api/v1/reseller/account", resellerAccess, nil)
	if me.code != 200 || me.data()["balance_minor"].(float64) != 30000 {
		t.Fatalf("reseller account: %d %s", me.code, me.raw)
	}
	r = s.do("POST", "/api/v1/reseller/customers", resellerAccess, map[string]string{"email": s.email("rcust")})
	s.expect(r, 201, "")
	rcust := r.data()["user_id"].(string)
	s.expect(s.do("POST", "/api/v1/reseller/customers", resellerAccess, map[string]string{"email": s.email("cust")}), 409, "conflict")
	// The invited customer accepts the invitation (marked verified here).
	if err := users.MarkEmailVerified(context.Background(), s.pool, uuid.MustParse(rcust)); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/reseller/customers/"+custID+"/subscriptions", resellerAccess, map[string]string{"plan_id": planID}), 404, "not_found")
	r = s.doH("POST", "/api/v1/reseller/customers/"+rcust+"/subscriptions", resellerAccess, map[string]string{"plan_id": planID},
		map[string]string{"Idempotency-Key": "sale-" + uuid.NewString()})
	s.expect(r, 201, "")
	if r.data()["transaction"].(map[string]any)["balance_after"].(float64) != 10000 {
		t.Fatalf("sale: %v", r.data())
	}
	s.expect(s.do("POST", "/api/v1/reseller/customers/"+rcust+"/subscriptions", resellerAccess, map[string]string{"plan_id": planID}), 409, "insufficient_balance")
	if c := s.do("GET", "/api/v1/reseller/customers/"+rcust, resellerAccess, nil); c.code != 200 || c.data()["subscription"] == nil {
		t.Fatalf("customer view: %s", c.raw)
	}
	s.expect(s.do("GET", "/api/v1/reseller/customers/"+custID, resellerAccess, nil), 404, "not_found")
	if txs := s.do("GET", "/api/v1/reseller/transactions", resellerAccess, nil); len(txs.body["data"].([]any)) != 2 {
		t.Fatalf("wallet ledger: %s", txs.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/resellers/"+rid+"/adjust", boss, map[string]any{"amount_minor": -10001, "reason": "x"}), 409, "insufficient_balance")

	// Usage and notifications.
	u := s.do("GET", "/api/v1/usage", cust, nil)
	s.expect(u, 200, "")
	if term := u.data()["current_term"].(map[string]any); term["bytes"].(float64) != 0 || term["limit_reached"] != false {
		t.Fatalf("usage: %s", u.raw)
	}
	s.expect(s.do("GET", "/api/v1/usage?from=2026-01-10&to=2026-01-01", cust, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/admin/users/"+custID+"/usage", support, nil), 200, "")
	n := s.do("GET", "/api/v1/notifications", cust, nil)
	s.expect(n, 200, "")
	var receipt string
	for _, x := range n.body["data"].([]any) {
		if x.(map[string]any)["template"] == "payment_receipt" {
			receipt = x.(map[string]any)["id"].(string)
		}
	}
	if receipt == "" {
		t.Fatalf("no receipt: %s", n.raw)
	}
	s.expect(s.do("PATCH", "/api/v1/notifications/"+receipt, other, map[string]bool{"read": true}), 404, "not_found")
	if m := s.do("PATCH", "/api/v1/notifications/"+receipt, cust, map[string]bool{"read": true}); m.code != 200 || m.data()["read_at"] == nil {
		t.Fatalf("mark read: %s", m.raw)
	}
	s.expect(s.do("PATCH", "/api/v1/notifications/"+receipt, cust, map[string]bool{"read": false}), 422, "validation_failed")
}
