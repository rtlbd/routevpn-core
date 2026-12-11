//go:build e2e

package e2e

import (
	"encoding/base32"
	"sync"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/auth"
)

// withMFA enrols 2FA for a signed-in customer created by verifiedCustomer
// (password e2ePassword); the session that enrols counts as MFA-verified.
func withMFA(t *testing.T, access string) {
	t.Helper()
	setup := must(t, call(t, "POST", "/api/v1/profile/2fa/setup", access, nil), 200, "").data()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup["secret"].(string))
	if err != nil {
		t.Fatal(err)
	}
	must(t, call(t, "POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": e2ePassword, "code": auth.TOTPCode(secret, time.Now())}), 200, "")
}

// checkerSession is a second administrator (2FA enrolled, role "admin"),
// made once per run, who approves the superadmin's card batches. It is
// invited rather than self-registered, so it does not spend the per-address
// registration limit the other tests rely on.
var checkerSession struct {
	once   sync.Once
	access string
}

func checker(t *testing.T) string {
	t.Helper()
	adminToken, _ := adminSession(t)
	checkerSession.once.Do(func() {
		email := uniqueEmail("e2e-checker")
		id := must(t, call(t, "POST", "/api/v1/admin/users", adminToken, map[string]string{"email": email}), 201, "").data()["id"].(string)
		must(t, call(t, "POST", "/api/v1/auth/reset-password", "", map[string]string{"token": waitForMail(t, email, "invited"), "new_password": e2ePassword}), 204, "")
		login := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": e2ePassword}), 200, "").data()
		access := login["tokens"].(map[string]any)["access_token"].(string)
		withMFA(t, access)
		must(t, call(t, "PUT", "/api/v1/admin/users/"+id+"/roles", adminToken, map[string]any{"roles": []string{"admin"}}), 200, "")
		checkerSession.access = access
	})
	if checkerSession.access == "" {
		t.Fatal("making the second administrator failed in an earlier test")
	}
	return checkerSession.access
}

// approvedBatch makes a staff card batch and has the second administrator
// approve it. It returns the batch and its numbers.
func approvedBatch(t *testing.T, name, planID string, count int) (map[string]any, []any) {
	t.Helper()
	adminToken, _ := adminSession(t)
	created := must(t, call(t, "POST", "/api/v1/admin/card-batches", adminToken, map[string]any{"name": name, "plan_id": planID,
		"count": count}), 201, "").data()
	id := created["batch"].(map[string]any)["id"].(string)
	// The creator cannot approve their own batch.
	must(t, call(t, "POST", "/api/v1/admin/card-batches/"+id+"/approve", adminToken, map[string]string{"reason": "mine"}), 403, "forbidden")
	batch := must(t, call(t, "POST", "/api/v1/admin/card-batches/"+id+"/approve", checker(t), map[string]string{"reason": "e2e check"}), 200, "").data()
	return batch, created["numbers"].([]any)
}

func TestPaymentsVouchersResellersAndNotifications(t *testing.T) {
	adminToken, _ := adminSession(t)
	code := "e2e-biz-" + randomSuffix()
	plan := must(t, call(t, "POST", "/api/v1/admin/plans", adminToken, map[string]any{"code": code, "name": "E2E business", "duration_days": 30, "device_limit": 1,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}}), 201, "").data()
	planID := plan["id"].(string)

	// No provider is configured in the stack: checkout says so, and the
	// public webhook endpoint knows no provider.
	cust, custID := verifiedCustomer(t, "e2e-pay")
	if r := must(t, call(t, "POST", "/api/v1/payments", cust, map[string]string{"plan_id": planID, "currency": "BDT"}), 503, "payment_provider_unavailable"); r.header.Get("Retry-After") == "" {
		t.Fatal("no Retry-After on 503")
	}
	must(t, call(t, "POST", "/api/v1/payments/webhooks/manual", "", map[string]string{"id": "x"}), 404, "not_found")

	// A manual payment fulfils the plan, books the ledger and e-mails a
	// receipt through the worker.
	key := map[string]string{"Idempotency-Key": "e2e-pay-" + code}
	body := map[string]string{"user_id": custID, "plan_id": planID, "currency": "BDT", "reference": "e2e-" + code}
	pay := must(t, callH(t, "POST", "/api/v1/admin/payments", adminToken, body, key), 201, "").data()
	if r := callH(t, "POST", "/api/v1/admin/payments", adminToken, body, key); r.status != 201 || r.data()["id"] != pay["id"] || r.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("payment replay: %d %s", r.status, r.raw)
	}
	if cur := must(t, call(t, "GET", "/api/v1/subscriptions/current", cust, nil), 200, "").data(); cur["status"] != "active" || cur["plan"].(map[string]any)["id"] != planID {
		t.Fatalf("subscription after payment: %v", cur)
	}
	waitForMail(t, custEmail(t, cust), "Your RouteVPN receipt")
	must(t, call(t, "POST", "/api/v1/admin/payments/"+pay["id"].(string)+"/refund", adminToken, map[string]any{"amount_minor": 30000, "reason": "e2e"}), 200, "")
	waitForMail(t, custEmail(t, cust), "Your RouteVPN refund")
	if inv := must(t, call(t, "GET", "/api/v1/invoices", cust, nil), 200, "").body["data"].([]any); len(inv) != 1 || inv[0].(map[string]any)["status"] != "refunded" {
		t.Fatalf("invoice after refund: %v", inv)
	}

	// Scratch cards: one redemption per card, and a uniform error otherwise.
	_, numbers := approvedBatch(t, "E2E counter", planID, 1)
	card := numbers[0].(string)
	// Any signed-in account may redeem a card. The second administrator's
	// account does here: each new account spends a verification token, and
	// the run stays within the per-address token limit (10 a minute).
	vcust := checker(t)
	must(t, call(t, "POST", "/api/v1/cards/redeem", vcust, map[string]string{"code": card}), 200, "")
	must(t, call(t, "POST", "/api/v1/cards/redeem", vcust, map[string]string{"code": card}), 422, "invalid_card")
	waitForMail(t, custEmail(t, vcust), "Your RouteVPN card was redeemed")

	// Resellers need 2FA; the wallet pays for sales and never overdraws.
	partner, partnerID := verifiedCustomer(t, "e2e-partner")
	must(t, call(t, "GET", "/api/v1/reseller/account", partner, nil), 403, "mfa_enrollment_required")
	withMFA(t, partner)
	waitForMail(t, custEmail(t, partner), "Two-factor authentication was turned on")
	must(t, call(t, "GET", "/api/v1/reseller/account", partner, nil), 403, "forbidden")
	rs := must(t, call(t, "POST", "/api/v1/admin/resellers", adminToken, map[string]string{"user_id": partnerID, "name": "E2E partner", "currency": "BDT"}), 201, "").data()
	rid := rs["id"].(string)
	must(t, call(t, "PUT", "/api/v1/admin/resellers/"+rid+"/plans/"+planID, adminToken, map[string]any{"wholesale_minor": 25000, "retail_minor": 30000}), 200, "")
	must(t, call(t, "POST", "/api/v1/admin/resellers/"+rid+"/credit", adminToken, map[string]any{"amount_minor": 40000, "reason": "e2e deposit"}), 201, "")

	invited := uniqueEmail("e2e-rcust")
	rc := must(t, call(t, "POST", "/api/v1/reseller/customers", partner, map[string]string{"email": invited}), 201, "").data()
	must(t, call(t, "POST", "/api/v1/auth/reset-password", "", map[string]string{"token": waitForMail(t, invited, "invited"), "new_password": e2ePassword}), 204, "")
	sale := must(t, call(t, "POST", "/api/v1/reseller/customers/"+rc["user_id"].(string)+"/subscriptions", partner, map[string]string{"plan_id": planID}), 201, "").data()
	if sale["transaction"].(map[string]any)["balance_after"].(float64) != 15000 {
		t.Fatalf("sale: %v", sale)
	}
	must(t, call(t, "POST", "/api/v1/reseller/customers/"+rc["user_id"].(string)+"/subscriptions", partner, map[string]string{"plan_id": planID}), 409, "insufficient_balance")
	must(t, call(t, "GET", "/api/v1/reseller/customers/"+custID, partner, nil), 404, "not_found")
	login := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": invited, "password": e2ePassword}), 200, "").data()
	rcAccess := login["tokens"].(map[string]any)["access_token"].(string)
	if cur := must(t, call(t, "GET", "/api/v1/subscriptions/current", rcAccess, nil), 200, "").data(); cur["status"] != "active" {
		t.Fatalf("reseller customer subscription: %v", cur)
	}

	// Usage and in-app notifications.
	if u := must(t, call(t, "GET", "/api/v1/usage", vcust, nil), 200, "").data(); u["current_term"] == nil {
		t.Fatalf("usage: %v", u)
	}
	waitFor(t, "receipt and refund notifications marked sent", func() bool {
		notes := must(t, call(t, "GET", "/api/v1/notifications", cust, nil), 200, "").body["data"].([]any)
		sent := 0
		for _, n := range notes {
			if n.(map[string]any)["status"] == "sent" {
				sent++
			}
		}
		return len(notes) == 2 && sent == 2
	})
	audit := must(t, call(t, "GET", "/api/v1/admin/audit-logs?target_type=payment&target_id="+pay["id"].(string), adminToken, nil), 200, "").body["data"].([]any)
	if len(audit) < 2 {
		t.Fatalf("payment audit entries: %d", len(audit))
	}
}

// custEmail reads the signed-in user's e-mail address.
func custEmail(t *testing.T, access string) string {
	t.Helper()
	return must(t, call(t, "GET", "/api/v1/profile", access, nil), 200, "").data()["email"].(string)
}
