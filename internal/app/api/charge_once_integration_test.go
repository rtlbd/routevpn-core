package api

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestLostAnswersAreNotChargedTwice cuts the database connection of every
// operation that moves money or adds time while it commits (ADR-0057). The
// caller is told that it was carried out, at once and for every repeat with
// the same Idempotency-Key, and it happened once.
func TestLostAnswersAreNotChargedTwice(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	faults := dbtest.NewCommits(t, dsn)
	s := newStackOn(t, faults.Pool, pool, dsn)
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	partner, partnerID := s.staffWithMFA("partner", admin.RoleCustomer)
	customer := func(name string) (token, id string) {
		_, token, _ = s.signUp(name)
		return token, s.do("GET", "/api/v1/profile", token, nil).data()["id"].(string)
	}
	made := func(path string, body map[string]any) map[string]any {
		t.Helper()
		r := s.do("POST", path, boss, body)
		s.expect(r, 201, "")
		return r.data()
	}
	plan := func(code string, price int) string {
		return made("/api/v1/admin/plans", map[string]any{"code": code, "name": code, "public": true, "duration_days": 30, "device_limit": 2,
			"prices": []map[string]any{{"currency": "BDT", "amount_minor": price}}})["id"].(string)
	}
	small, big := plan("small", 30000), plan("big", 60000)
	if _, err := pool.Exec(ctx, `UPDATE wallet_settings SET bkash_number = '01712345678'`); err != nil {
		t.Fatal(err)
	}
	cust, custID := customer("cust")
	_, freshID := customer("fresh")
	_, paidID := customer("paid")
	card, _ := customer("card")
	made("/api/v1/admin/users/"+custID+"/wallet/topups", map[string]any{"method": "cash", "amount_minor": 500000, "reference": "SEED-0001"})
	rid := made("/api/v1/admin/resellers", map[string]any{"user_id": partnerID, "name": "Partner", "currency": "BDT"})["id"].(string)
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+rid+"/plans/"+small, boss, map[string]any{"wholesale_minor": 20000, "retail_minor": 30000}), 200, "")
	made("/api/v1/admin/resellers/"+rid+"/credit", map[string]any{"amount_minor": 500000, "reason": "deposit"})
	buyer := s.do("POST", "/api/v1/reseller/customers", partner, map[string]any{"email": s.email("buyer"), "password": pw})
	s.expect(buyer, 201, "")
	cards := s.do("POST", "/api/v1/reseller/card-batches", partner, map[string]any{"name": "One", "plan_id": small, "count": 1})
	s.expect(cards, 201, "")
	number := cards.data()["numbers"].([]any)[0].(string)

	// everything is what an operation could do twice.
	everything := func() (n [7]int64) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM customer_wallet_transactions), (SELECT COALESCE(sum(balance_minor), 0) FROM customer_wallets),
			(SELECT count(*) FROM reseller_transactions), (SELECT count(*) FROM subscription_history),
			(SELECT count(*) FROM payments) + (SELECT COALESCE(sum(refunded_minor), 0) FROM payments),
			(SELECT count(*) FROM wallet_topups), (SELECT count(*) FROM users)`).
			Scan(&n[0], &n[1], &n[2], &n[3], &n[4], &n[5], &n[6]); err != nil {
			t.Fatal(err)
		}
		return n
	}
	carriedOut := map[string]bool{}
	lost := func(route, path, token string, body map[string]any) {
		t.Helper()
		key := map[string]string{"Idempotency-Key": uuid.NewString()}
		// The commit never arrives: nothing happened, and the retry runs.
		before, failed := everything(), faults.Failed()
		faults.Fail(dbtest.CommitLost)
		if r := s.doH("POST", path, token, body, key); r.code != 500 || faults.Failed() != failed+1 || everything() != before {
			t.Fatalf("%s, commit lost: %d %s, %d faults, %v then %v", route, r.code, r.raw, faults.Failed()-failed, before, everything())
		}
		faults.Fail(dbtest.AnswerLost)
		s.expect(s.doH("POST", path, token, body, key), 409, "already_done")
		after := everything()
		if faults.Failed() != failed+2 || after == before {
			t.Fatalf("%s, answer lost: %d faults, %v then %v", route, faults.Failed()-failed, before, after)
		}
		for range 2 {
			s.expect(s.doH("POST", path, token, body, key), 409, "already_done")
		}
		if again := everything(); again != after {
			t.Fatalf("%s happened again: %v then %v", route, after, again)
		}
		carriedOut["POST "+route] = true
	}

	lost("/api/v1/wallet/topups", "/api/v1/wallet/topups", cust, map[string]any{"method": "bkash", "amount_minor": 10000, "reference": "9KD3XY71QA"})
	lost("/api/v1/wallet/purchases", "/api/v1/wallet/purchases", cust, map[string]any{"plan_id": small, "amount_minor": 30000})
	quotes := s.do("GET", "/api/v1/wallet/plan-changes", cust, nil)
	s.expect(quotes, 200, "")
	var change map[string]any
	for _, q := range quotes.body["data"].([]any) {
		if q := q.(map[string]any); q["plan_id"] == big {
			change = map[string]any{"plan_id": big, "starts": q["starts"], "amount_minor": q["amount_minor"], "price_minor": q["price_minor"],
				"duration_days": q["duration_days"], "extra_bytes": q["extra_bytes"], "expected_ends_at": q["ends_at"], "renews": q["renews_at"] != nil}
		}
	}
	lost("/api/v1/wallet/plan-changes", "/api/v1/wallet/plan-changes", cust, change)
	lost("/api/v1/admin/users/{userID}/wallet/topups", "/api/v1/admin/users/"+custID+"/wallet/topups", boss,
		map[string]any{"method": "cash", "amount_minor": 10000, "reference": "R-0001"})
	lost("/api/v1/admin/users/{userID}/wallet/adjust", "/api/v1/admin/users/"+custID+"/wallet/adjust", boss,
		map[string]any{"amount_minor": -100, "reason": "typo"})
	lost("/api/v1/cards/redeem", "/api/v1/cards/redeem", card, map[string]any{"code": number})
	lost("/api/v1/admin/subscriptions", "/api/v1/admin/subscriptions", boss, map[string]any{"user_id": freshID, "plan_id": small})
	var sub string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM subscriptions WHERE user_id = $1`, freshID).Scan(&sub); err != nil {
		t.Fatal(err)
	}
	lost("/api/v1/admin/subscriptions/{subscriptionID}/extend", "/api/v1/admin/subscriptions/"+sub+"/extend", boss, map[string]any{"days": 5})
	lost("/api/v1/admin/payments", "/api/v1/admin/payments", boss,
		map[string]any{"user_id": paidID, "plan_id": small, "currency": "BDT", "reference": "BANK-0001"})
	var pay string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM payments WHERE user_id = $1`, paidID).Scan(&pay); err != nil {
		t.Fatal(err)
	}
	lost("/api/v1/admin/payments/{paymentID}/refund", "/api/v1/admin/payments/"+pay+"/refund", boss, map[string]any{"amount_minor": 1000, "reason": "part"})
	lost("/api/v1/admin/users", "/api/v1/admin/users", boss, map[string]any{"email": s.email("made"), "password": pw})
	lost("/api/v1/admin/resellers", "/api/v1/admin/resellers", boss, map[string]any{"account": map[string]any{"email": s.email("shop"), "password": pw},
		"name": "Shop", "currency": "BDT", "deposit": map[string]any{"amount_minor": 100000, "reason": "first deposit"}})
	lost("/api/v1/admin/resellers/{resellerID}/credit", "/api/v1/admin/resellers/"+rid+"/credit", boss, map[string]any{"amount_minor": 5000, "reason": "more"})
	lost("/api/v1/admin/resellers/{resellerID}/adjust", "/api/v1/admin/resellers/"+rid+"/adjust", boss, map[string]any{"amount_minor": -5000, "reason": "typo"})
	lost("/api/v1/reseller/customers", "/api/v1/reseller/customers", partner, map[string]any{"email": s.email("sold"), "password": pw, "plan_id": small})
	lost("/api/v1/reseller/customers/{userID}/subscriptions", "/api/v1/reseller/customers/"+buyer.data()["user_id"].(string)+"/subscriptions", partner,
		map[string]any{"plan_id": small})

	// Orders of cards have no Idempotency-Key, but a reference.
	for path, c := range map[string]struct {
		token string
		order map[string]any
	}{
		"/api/v1/reseller/card-batches": {partner, map[string]any{"name": "Shop", "plan_id": small, "count": 2, "reference": "order-1"}},
		"/api/v1/admin/card-batches":    {boss, map[string]any{"name": "Desk", "plan_id": small, "count": 2, "reference": "order-2", "reseller_id": rid}},
	} {
		before := everything()
		faults.Fail(dbtest.CommitLost)
		if s.expect(s.do("POST", path, c.token, c.order), 500, ""); everything() != before {
			t.Fatalf("%s, commit lost: %v then %v", path, before, everything())
		}
		faults.Fail(dbtest.AnswerLost)
		s.expect(s.do("POST", path, c.token, c.order), 500, "")
		for range 2 {
			r := s.do("POST", path, c.token, c.order)
			s.expect(r, 200, "")
			if r.header.Get("Idempotent-Replayed") != "true" || r.header.Get("Cache-Control") != "no-store" || len(r.data()["numbers"].([]any)) != 2 {
				t.Fatalf("%s repeated: %s %v", path, r.raw, r.header)
			}
		}
		want := before
		want[2]++ // one debit
		if after := everything(); after != want {
			t.Fatalf("%s: %v then %v", path, before, after)
		}
	}
	s.expectFields(s.do("POST", "/api/v1/admin/card-batches", boss, map[string]any{"name": "Desk", "plan_id": small, "count": 1, "reference": "order-3"}), "reference")
	s.expectFields(s.do("POST", "/api/v1/admin/card-batches", boss, map[string]any{"name": "Desk", "plan_id": small, "count": 1, "reference": " ", "reseller_id": rid}), "reference")
	s.expect(s.do("POST", "/api/v1/admin/card-batches", boss, map[string]any{"name": "Desk", "plan_id": small, "count": 1, "reference": "order-2", "reseller_id": rid}), 409, "conflict")

	// A route that joins the list says here whether it moves money or adds
	// time. The others leave nothing a repeat could do twice at a cost.
	free := map[string]bool{
		"POST /api/v1/devices": true, "POST /api/v1/devices/{deviceID}/keys": true, "POST /api/v1/profile/passkeys": true,
		"POST /api/v1/admin/plans": true, "POST /api/v1/admin/nodes": true, "POST /api/v1/vpn/connect": true,
		"POST /api/v1/admin/backups/operations": true, "POST /api/v1/admin/backups/destinations": true,
		// The money moves at the provider, for the one payment it is asked for.
		"POST /api/v1/payments": true,
	}
	for r := range v1.IdempotentRoutes() {
		if carriedOut[r] == free[r] {
			t.Errorf("%s: carried out above %v, listed as free %v", r, carriedOut[r], free[r])
		}
	}
}
