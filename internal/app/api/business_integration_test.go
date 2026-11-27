package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func TestBusinessHTTPFlow(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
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

	// Vouchers.
	expires := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	r = s.do("POST", "/api/v1/admin/voucher-batches", boss, map[string]any{"plan_id": planID, "count": 2, "expires_at": expires})
	s.expect(r, 201, "")
	codes := r.data()["codes"].([]any)
	batchID := r.data()["id"].(string)
	if len(codes) != 2 {
		t.Fatalf("codes: %v", r.data())
	}
	if b := s.do("GET", "/api/v1/admin/voucher-batches/"+batchID, support, nil); b.code != 200 || strings.Contains(b.raw, codes[0].(string)) {
		t.Fatalf("batch view shows codes: %s", b.raw)
	}
	r = s.do("POST", "/api/v1/vouchers/redeem", other, map[string]string{"code": codes[0].(string)})
	s.expect(r, 200, "")
	if r.data()["created"] != true || r.data()["subscription"].(map[string]any)["status"] != "active" {
		t.Fatalf("redeem: %v", r.data())
	}
	s.expect(s.do("POST", "/api/v1/vouchers/redeem", other, map[string]string{"code": codes[0].(string)}), 422, "invalid_voucher")
	s.expect(s.do("POST", "/api/v1/vouchers/redeem", other, map[string]string{"code": "AAAAA-AAAAA"}), 422, "invalid_voucher")

	// Resellers: account, wallet, plan, customers, sales, vouchers.
	resellerAccess, resellerID := s.staffWithMFA("partner", admin.RoleCustomer)
	_, plainAccess, _ := s.signUp("plain")
	s.expect(s.do("GET", "/api/v1/reseller/account", plainAccess, nil), 403, "mfa_enrollment_required")
	s.expect(s.do("GET", "/api/v1/reseller/account", resellerAccess, nil), 403, "forbidden")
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
