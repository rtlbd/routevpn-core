package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// TestWalletHTTPFlow: a customer adds money, buys a plan and gets a refund
// (ADR-0054), and what each caller may do and see.
func TestWalletHTTPFlow(t *testing.T) {
	s := newStack(t)
	// boss confirms with the code after the one that turned the second
	// factor on, which is used up.
	enabled := time.Now()
	boss, bossSecret := s.bossWithSecret("boss", enabled)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	adm, _ := s.staffWithMFA("adm", admin.RoleAdmin)
	custEmail, cust, _ := s.signUp("cust")
	_, other, _ := s.signUp("other")
	idOf := func(token string) string { return s.do("GET", "/api/v1/profile", token, nil).data()["id"].(string) }
	custID, admID := idOf(cust), idOf(adm)
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 30, "device_limit": 2,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	s.expect(plan, 201, "")
	planID := plan.data()["id"].(string)
	key := func() map[string]string { return map[string]string{"Idempotency-Key": "w-" + uuid.NewString()} }
	list := func(r response) []map[string]any {
		t.Helper()
		s.expect(r, 200, "")
		out := []map[string]any{}
		for _, v := range r.body["data"].([]any) {
			out = append(out, v.(map[string]any))
		}
		return out
	}

	// Every endpoint needs a session, and every admin one its permission.
	id := uuid.NewString()
	reads := []string{"/api/v1/admin/wallet/summary", "/api/v1/admin/wallet/settings", "/api/v1/admin/wallet/topups",
		"/api/v1/admin/users/" + custID + "/wallet", "/api/v1/admin/users/" + custID + "/wallet/transactions"}
	writes := []struct {
		method, path string
		body         any
	}{
		{"PUT", "/api/v1/admin/wallet/settings", map[string]any{"bkash_number": "01712345678", "nagad_number": nil}},
		{"POST", "/api/v1/admin/wallet/topups/" + id + "/approve", nil},
		{"POST", "/api/v1/admin/wallet/topups/" + id + "/reject", map[string]string{"reason": "x"}},
		{"POST", "/api/v1/admin/users/" + custID + "/wallet/topups", map[string]any{"method": "cash", "amount_minor": 1000, "reference": "R-1234"}},
		{"POST", "/api/v1/admin/users/" + custID + "/wallet/adjust", map[string]any{"amount_minor": 1000, "reason": "x"}},
	}
	for _, path := range []string{"/api/v1/wallet", "/api/v1/wallet/transactions", "/api/v1/wallet/topups"} {
		s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
	}
	for _, path := range []string{"/api/v1/wallet/topups", "/api/v1/wallet/topups/" + id + "/cancel", "/api/v1/wallet/purchases"} {
		s.expect(s.do("POST", path, "", nil), 401, "unauthenticated")
	}
	for _, path := range reads {
		s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
		s.expect(s.do("GET", path, cust, nil), 403, "")
		s.expect(s.do("GET", path, support, nil), 200, "")
	}
	for _, w := range writes {
		s.expect(s.do(w.method, w.path, "", w.body), 401, "unauthenticated")
		s.expect(s.do(w.method, w.path, cust, w.body), 403, "")
		s.expect(s.do(w.method, w.path, support, w.body), 403, "forbidden")
	}

	// Without a number customers cannot submit; staff set it.
	w := s.do("GET", "/api/v1/wallet", cust, nil)
	s.expect(w, 200, "")
	if off := w.data()["topup"].(map[string]any); w.data()["balance_minor"].(float64) != 0 || w.data()["currency"] != "BDT" ||
		len(off["methods"].([]any)) != 0 || off["min_minor"].(float64) != 1000 || off["max_minor"].(float64) != 1000000 ||
		off["max_balance_minor"].(float64) != 5000000 {
		t.Fatalf("new wallet: %s", w.raw)
	}
	topup := map[string]any{"method": "bkash", "amount_minor": 50000, "reference": "ab12 cd34 ef"}
	s.expect(s.do("POST", "/api/v1/wallet/topups", cust, topup), 409, "conflict")
	settings := "/api/v1/admin/wallet/settings"
	code := totpNow(t, bossSecret, enabled.Add(30*time.Second))
	put := func(change map[string]any) response {
		body := map[string]any{"bkash_number": "01712345678", "nagad_number": nil, "updated_at": nil, "password": pw, "code": code}
		for k, v := range change {
			if body[k] = v; v == "missing" {
				delete(body, k)
			}
		}
		return s.do("PUT", settings, boss, body)
	}
	for _, field := range []string{"bkash_number", "nagad_number", "updated_at", "password", "code"} {
		s.expectFields(put(map[string]any{field: "missing"}), field)
	}
	s.expectFields(put(map[string]any{"bkash_number": 1712345678}), "bkash_number")
	s.expectFields(put(map[string]any{"bkash_number": "1712345678"}), "bkash_number")
	s.expectFields(put(map[string]any{"updated_at": "yesterday"}), "updated_at")
	s.expect(put(map[string]any{"password": "not the passphrase"}), 401, "invalid_credentials")
	s.expect(put(map[string]any{"code": "000000"}), 401, "invalid_mfa_code")
	s.expect(put(map[string]any{"updated_at": "2026-12-24T10:00:00Z"}), 409, "conflict")
	set := put(nil)
	s.expect(set, 200, "")
	s.expect(put(nil), 409, "conflict") // read before that change
	if set.data()["bkash_number"] != "01712345678" || set.data()["nagad_number"] != nil || set.data()["updated_by"] == nil {
		t.Fatalf("settings: %s", set.raw)
	}
	if m := s.do("GET", "/api/v1/wallet", cust, nil).data()["topup"].(map[string]any)["methods"].([]any); len(m) != 1 ||
		m[0].(map[string]any)["number"] != "01712345678" {
		t.Fatalf("methods: %v", m)
	}

	// Submit, with a replay; validation; another customer's is 404.
	idem := key()
	r := s.doH("POST", "/api/v1/wallet/topups", cust, topup, idem)
	s.expect(r, 201, "")
	topID := r.data()["id"].(string)
	if r.data()["reference"] != "AB12CD34EF" || r.data()["status"] != "pending" {
		t.Fatalf("submitted: %s", r.raw)
	}
	if again := s.doH("POST", "/api/v1/wallet/topups", cust, topup, idem); again.code != 201 || again.header.Get("Idempotent-Replayed") != "true" ||
		again.data()["id"] != topID {
		t.Fatalf("replay: %d %s", again.code, again.raw)
	}
	s.expect(s.do("POST", "/api/v1/wallet/topups", cust, map[string]any{"method": "bkash", "amount_minor": 50, "reference": "AB12CD34EF"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/wallet/topups", cust, map[string]any{"method": "bkash", "reference": "AB12CD34EF"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/wallet/topups", cust, map[string]any{"method": "bkash", "amount_minor": 50000, "reference": "AB12CD34EF", "user_id": custID}), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/wallet/topups?status=paid", cust, nil), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/wallet/topups/"+topID+"/cancel", other, nil), 404, "not_found")
	s.expect(s.do("POST", "/api/v1/wallet/topups/x/cancel", cust, nil), 400, "invalid_request")
	s.expect(s.do("POST", "/api/v1/wallet/topups", other, map[string]any{"method": "bkash", "amount_minor": 50000, "reference": "AB12 cd34ef"}), 409, "reference_already_used")
	if len(list(s.do("GET", "/api/v1/wallet/topups", other, nil))) != 0 {
		t.Fatal("another customer's top-ups are listed")
	}

	// Staff see who and how much; approval credits once.
	pending := list(s.do("GET", "/api/v1/admin/wallet/topups?status=pending&user_id="+custID, support, nil))
	if len(pending) != 1 || pending[0]["user_email"] != custEmail || pending[0]["user_card_last4"] != nil {
		t.Fatalf("pending: %v", pending)
	}
	r = s.do("POST", "/api/v1/admin/wallet/topups/"+topID+"/approve", adm, nil)
	s.expect(r, 200, "")
	if r.data()["status"] != "approved" || r.data()["balance_minor"].(float64) != 50000 || r.data()["decided_by"] != admID {
		t.Fatalf("approved: %s", r.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/wallet/topups/"+topID+"/approve", adm, nil), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/admin/wallet/topups/"+topID+"/reject", adm, map[string]string{"reason": "x"}), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/admin/wallet/topups/"+id+"/approve", adm, nil), 404, "not_found")
	// The reference is used up, for a manual payment too.
	s.expect(s.do("POST", "/api/v1/admin/payments", boss, map[string]string{"user_id": custID, "plan_id": planID, "currency": "BDT", "reference": "ab12cd34ef"}), 409, "reference_already_used")

	// Staff record and correct; nobody for themselves.
	staffTop := map[string]any{"method": "cash", "amount_minor": 1000000, "reference": "R-0001"}
	idem = key()
	r = s.doH("POST", "/api/v1/admin/users/"+custID+"/wallet/topups", adm, staffTop, idem)
	s.expect(r, 201, "")
	if r.data()["recorded_by"] != admID || r.data()["balance_minor"].(float64) != 1050000 {
		t.Fatalf("recorded: %s", r.raw)
	}
	if again := s.doH("POST", "/api/v1/admin/users/"+custID+"/wallet/topups", adm, staffTop, idem); again.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", again.code, again.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/users/"+custID+"/wallet/topups", adm, staffTop), 409, "reference_already_used")
	s.expect(s.do("POST", "/api/v1/admin/users/"+admID+"/wallet/topups", adm, staffTop), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/users/"+id+"/wallet/topups", adm, staffTop), 404, "not_found")
	adjust := "/api/v1/admin/users/" + custID + "/wallet/adjust"
	s.expect(s.do("POST", adjust, adm, map[string]any{"amount_minor": -1050001, "reason": "x"}), 409, "insufficient_balance")
	s.expect(s.do("POST", adjust, adm, map[string]any{"amount_minor": 5000000, "reason": "x"}), 409, "wallet_limit_reached")
	s.expect(s.do("POST", adjust, adm, map[string]any{"amount_minor": 0, "reason": "x"}), 422, "validation_failed")
	idem = key()
	r = s.doH("POST", adjust, adm, map[string]any{"amount_minor": -1000000, "reason": "typed one zero too many"}, idem)
	s.expect(r, 201, "")
	if r.data()["balance_after"].(float64) != 50000 || !strings.Contains(r.data()["description"].(string), "one zero too many") ||
		r.data()["actor_email"] != s.email("adm") {
		t.Fatalf("adjusted: %s", r.raw)
	}
	if again := s.doH("POST", adjust, adm, map[string]any{"amount_minor": -1000000, "reason": "typed one zero too many"}, idem); again.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", again.code, again.raw)
	}

	// Buying.
	buy := func(amount int, h map[string]string) response {
		return s.doH("POST", "/api/v1/wallet/purchases", cust, map[string]any{"plan_id": planID, "amount_minor": amount}, h)
	}
	s.expect(buy(29000, nil), 409, "price_changed")
	s.expect(buy(0, nil), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/wallet/purchases", cust, map[string]any{"plan_id": id, "amount_minor": 30000}), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/wallet/purchases", other, map[string]any{"plan_id": planID, "amount_minor": 30000}), 409, "insufficient_balance")
	idem = key()
	r = buy(30000, idem)
	s.expect(r, 201, "")
	pay := r.data()["payment"].(map[string]any)
	if pay["provider"] != "wallet" || pay["status"] != "succeeded" || r.data()["balance_minor"].(float64) != 20000 ||
		r.data()["subscription"].(map[string]any)["status"] != "active" {
		t.Fatalf("bought: %s", r.raw)
	}
	if again := buy(30000, idem); again.code != 201 || again.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", again.code, again.raw)
	}
	s.expect(buy(30000, key()), 409, "insufficient_balance")

	// A refund returns to the wallet.
	r = s.do("POST", "/api/v1/admin/payments/"+pay["id"].(string)+"/refund", boss, map[string]any{"amount_minor": 30000, "reason": "goodwill"})
	s.expect(r, 200, "")
	if b := s.do("GET", "/api/v1/admin/users/"+custID+"/wallet", support, nil); b.data()["balance_minor"].(float64) != 50000 {
		t.Fatalf("balance after the refund: %s", b.raw)
	}

	// The customer's ledger has the documented fields and nothing of the
	// staff's; staff see who and why.
	mine := s.do("GET", "/api/v1/wallet/transactions", cust, nil)
	rows := list(mine)
	kinds := []string{}
	for _, row := range rows {
		kinds = append(kinds, row["kind"].(string))
		if got := keysOf(row); got != "amount_minor,automatic,balance_after,created_at,currency,id,invoice_id,kind,method,plan_name" {
			t.Fatalf("a ledger row shows %s", got)
		}
	}
	if strings.Join(kinds, ",") != "refund,purchase,adjustment,topup,topup" || rows[0]["plan_name"] != "Month" || rows[3]["method"] != "cash" {
		t.Fatalf("ledger: %s", mine.raw)
	}
	for _, secret := range []string{"zero too many", admID, s.email("adm")} {
		if strings.Contains(mine.raw, secret) {
			t.Fatalf("the customer sees %q: %s", secret, mine.raw)
		}
	}
	tops := list(s.do("GET", "/api/v1/wallet/topups", cust, nil))
	for _, row := range tops {
		if got := keysOf(row); got != "amount_minor,created_at,currency,decided_at,id,method,reference,reject_reason,status" {
			t.Fatalf("a top-up shows %s", got)
		}
	}
	staffRows := list(s.do("GET", "/api/v1/admin/users/"+custID+"/wallet/transactions", support, nil))
	if len(staffRows) != 5 || staffRows[3]["reference"] != "R0001" || staffRows[3]["actor_email"] != s.email("adm") ||
		staffRows[1]["actor_email"] != nil {
		t.Fatalf("admin ledger: %v", staffRows)
	}
	if page := list(s.do("GET", "/api/v1/wallet/transactions?limit=1&before="+jsonNumber(rows[0]["id"]), cust, nil)); len(page) != 1 || page[0]["kind"] != "purchase" {
		t.Fatalf("page: %v", page)
	}
	sum := s.do("GET", "/api/v1/admin/wallet/summary", support, nil)
	if d := sum.data(); d["pending_topups"].(float64) != 0 || d["balance_minor"].(float64) != 50000 || d["topped_up_today_minor"].(float64) != 1050000 ||
		d["topped_up_month_minor"].(float64) != 1050000 || d["currency"] != "BDT" {
		t.Fatalf("summary: %s", sum.raw)
	}

	// Rejecting tells the customer why; withdrawing works while it waits.
	r = s.do("POST", "/api/v1/wallet/topups", cust, map[string]any{"method": "bkash", "amount_minor": 1000, "reference": "WRONG12345"})
	s.expect(r, 201, "")
	wrong := r.data()["id"].(string)
	s.expect(s.do("POST", "/api/v1/admin/wallet/topups/"+wrong+"/reject", adm, map[string]string{"reason": ""}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/admin/wallet/topups/"+wrong+"/reject", adm, map[string]string{"reason": "No such payment"}), 200, "")
	if got := list(s.do("GET", "/api/v1/wallet/topups?status=rejected", cust, nil)); len(got) != 1 || got[0]["reject_reason"] != "No such payment" {
		t.Fatalf("rejected: %v", got)
	}
	r = s.do("POST", "/api/v1/wallet/topups", cust, map[string]any{"method": "bkash", "amount_minor": 1000, "reference": "WITHDRAW12"})
	s.expect(r, 201, "")
	s.expect(s.do("POST", "/api/v1/wallet/topups/"+r.data()["id"].(string)+"/cancel", cust, nil), 200, "")
	s.expect(s.do("POST", "/api/v1/wallet/topups/"+r.data()["id"].(string)+"/cancel", cust, nil), 409, "conflict")

	// Deleting the account closes the wallet: the hook is registered.
	s.expect(s.do("DELETE", "/api/v1/admin/users/"+custID, boss, nil), 204, "")
	if got := list(s.do("GET", "/api/v1/admin/users/"+custID+"/wallet/transactions?limit=1", support, nil)); got[0]["kind"] != "forfeit" || got[0]["balance_after"].(float64) != 0 {
		t.Fatalf("after deletion: %v", got)
	}
	s.expect(s.do("POST", adjust, adm, map[string]any{"amount_minor": 1, "reason": "x"}), 409, "conflict")
}

// bossWithSecret is staffWithMFA for a superadmin whose authenticator secret
// the test knows; the code of at is used up.
func (s *stack) bossWithSecret(name string, at time.Time) (token, secret string) {
	s.t.Helper()
	email, token, _ := s.signUp(name)
	u, err := users.GetByEmail(context.Background(), s.pool, email)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(context.Background(), s.pool, u.ID, admin.RoleSuperadmin, nil); err != nil {
		s.t.Fatal(err)
	}
	r := s.do("POST", "/api/v1/profile/2fa/setup", token, nil)
	s.expect(r, 200, "")
	secret = r.data()["secret"].(string)
	s.expect(s.do("POST", "/api/v1/profile/2fa/enable", token, map[string]string{"password": pw, "code": totpNow(s.t, secret, at)}), 200, "")
	return token, secret
}

func keysOf(m map[string]any) string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func jsonNumber(v any) string { b, _ := json.Marshal(v); return string(b) }
