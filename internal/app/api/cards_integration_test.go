package api

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// TestCardRevealAndOwnerHTTP: the administrators' reveal in one click (the
// reason optional), the reseller's reveal of their own unused cards, and
// each card's owner (account) in listings, for staff with and without
// users:read and for a reseller (ADR-0041, amended 2026-12-18).
func TestCardRevealAndOwnerHTTP(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	checker, _ := s.staffWithMFA("checker", admin.RoleAdmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	// A custom staff role that handles cards but may not read accounts.
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := admin.Repository{}.CreateRole(ctx, tx, "card-desk", "Cards without accounts",
			[]authctx.Permission{admin.PermCardsRead, admin.PermCardsWrite, admin.PermCardsReveal})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	blind, _ := s.staffWithMFA("blind", "card-desk")
	_, plain, _ := s.signUp("plain")

	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 30, "device_limit": 2,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	s.expect(plan, 201, "")
	planID := plan.data()["id"].(string)

	// A reseller with a batch of three cards.
	partner, partnerID := s.staffWithMFA("partner", admin.RoleCustomer)
	r := s.doH("POST", "/api/v1/admin/resellers", boss, map[string]string{"user_id": partnerID, "name": "Partner", "currency": "BDT"},
		map[string]string{"Idempotency-Key": "rs-" + uuid.NewString()})
	s.expect(r, 201, "")
	rid := r.data()["id"].(string)
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+rid+"/plans/"+planID, boss, map[string]any{"wholesale_minor": 100}), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/resellers/"+rid+"/credit", boss, map[string]any{"amount_minor": 10000, "reason": "deposit"}), 201, "")
	r = s.do("POST", "/api/v1/reseller/card-batches", partner, map[string]any{"name": "Shop", "plan_id": planID, "count": 3})
	s.expect(r, 201, "")
	numbers := r.data()["numbers"].([]any)
	batchID := r.data()["batch"].(map[string]any)["id"].(string)

	// Card 1 goes to the reseller's own customer, card 2 to a stranger;
	// card 3 stays unused.
	custEmail, cust, _ := s.signUp("rcust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)
	if _, err := s.pool.Exec(ctx, `INSERT INTO reseller_customers (user_id, reseller_id) VALUES ($1, $2)`, custID, rid); err != nil {
		t.Fatal(err)
	}
	strangerEmail, stranger, _ := s.signUp("stranger")
	strangerID := s.do("GET", "/api/v1/profile", stranger, nil).data()["id"].(string)
	s.expect(s.do("POST", "/api/v1/cards/redeem", cust, map[string]string{"code": numbers[0].(string)}), 200, "")
	s.expect(s.do("POST", "/api/v1/cards/redeem", stranger, map[string]string{"code": numbers[1].(string)}), 200, "")

	bySerial := func(resp response) map[int]map[string]any {
		t.Helper()
		s.expect(resp, 200, "")
		out := map[int]map[string]any{}
		for _, x := range resp.body["data"].([]any) {
			c := x.(map[string]any)
			out[int(c["serial"].(float64))] = c
		}
		return out
	}
	account := func(c map[string]any) map[string]any {
		a, _ := c["account"].(map[string]any)
		return a
	}

	// The reseller: their customer in full, the stranger partly hidden.
	rc := bySerial(s.do("GET", "/api/v1/reseller/cards?batch_id="+batchID, partner, nil))
	if a := account(rc[1]); a == nil || a["id"] != custID || a["kind"] != "email" || a["email"] != custEmail {
		t.Fatalf("reseller, own customer: %v", rc[1])
	}
	if a := account(rc[2]); a == nil || a["id"] != nil || a["kind"] != "email" || a["email"] != cards.MaskEmail(strangerEmail) ||
		strings.Contains(a["email"].(string), strangerEmail[:6]) {
		t.Fatalf("reseller, stranger: %v", rc[2])
	}
	if _, ok := rc[3]["account"]; !ok || rc[3]["account"] != nil {
		t.Fatalf("reseller, unused card: %v", rc[3])
	}
	// Staff with users:read: every owner in full.
	for name, tok := range map[string]string{"superadmin": boss, "support": support} {
		ac := bySerial(s.do("GET", "/api/v1/admin/cards?batch_id="+batchID, tok, nil))
		if a := account(ac[2]); a == nil || a["id"] != strangerID || a["kind"] != "email" || a["email"] != strangerEmail {
			t.Fatalf("%s, stranger: %v", name, ac[2])
		}
		if a := account(ac[1]); a == nil || a["id"] != custID || a["email"] != custEmail {
			t.Fatalf("%s, customer: %v", name, ac[1])
		}
	}
	// Staff without users:read: no owners.
	bc := bySerial(s.do("GET", "/api/v1/admin/cards?batch_id="+batchID, blind, nil))
	for serial, c := range bc {
		if _, ok := c["account"]; !ok || c["account"] != nil {
			t.Fatalf("owner of card %d shown without users:read: %v", serial, c)
		}
	}

	// The administrators' reveal: no body, {}, a reason, or an empty body
	// sent as JSON.
	unused := rc[3]["id"].(string)
	reveal := "/api/v1/admin/cards/" + unused + "/reveal"
	s.expect(s.do("POST", reveal, "", nil), 401, "unauthenticated")
	s.expect(s.do("POST", reveal, support, nil), 403, "forbidden")
	s.expect(s.do("POST", reveal, partner, nil), 403, "forbidden")
	s.expect(s.do("POST", reveal, checker, map[string]any{"reason": "x", "why": "y"}), 422, "validation_failed")
	s.expect(s.do("POST", reveal, checker, map[string]any{"reason": "bad\u0000reason"}), 422, "validation_failed")
	s.expect(s.do("POST", reveal, checker, map[string]any{"reason": 7}), 422, "validation_failed")
	for i, try := range []response{
		s.do("POST", reveal, checker, nil),
		s.do("POST", reveal, checker, map[string]any{}),
		s.do("POST", reveal, checker, map[string]any{"reason": "customer lost the card"}),
		s.doH("POST", reveal, checker, nil, map[string]string{"Content-Type": "application/json"}),
	} {
		if try.code != 200 || try.data()["number"] != numbers[2] || try.header.Get("Cache-Control") != "no-store" ||
			try.data()["card"].(map[string]any)["reveal_count"].(float64) != float64(i+1) {
			t.Fatalf("admin reveal %d: %d %s", i, try.code, try.raw)
		}
	}
	var withReason, without int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE metadata->>'reason' IS NOT NULL), count(*) FILTER (WHERE metadata->>'reason' IS NULL)
		FROM audit_logs WHERE action = 'admin.card_revealed' AND target_id = $1`, unused).Scan(&withReason, &without); err != nil ||
		withReason != 1 || without != 3 {
		t.Fatalf("audit: %d with a reason, %d without, %v", withReason, without, err)
	}
	// The owner in the reveal answer follows users:read too.
	used := rc[2]["id"].(string)
	if rv := s.do("POST", "/api/v1/admin/cards/"+used+"/reveal", blind, nil); rv.code != 200 || rv.data()["number"] != numbers[1] ||
		rv.data()["card"].(map[string]any)["account"] != nil {
		t.Fatalf("reveal without users:read: %s", rv.raw)
	}
	if rv := s.do("POST", "/api/v1/admin/cards/"+used+"/reveal", boss, nil); rv.code != 200 ||
		account(rv.data()["card"].(map[string]any))["email"] != strangerEmail {
		t.Fatalf("reveal with users:read: %s", rv.raw)
	}

	// The reseller's reveal: their own unused card only.
	rreveal := "/api/v1/reseller/cards/" + unused + "/reveal"
	s.expect(s.do("POST", rreveal, "", nil), 401, "unauthenticated")
	// Not a reseller (two-factor authentication is optional for resellers,
	// ADR-0046, so the answer no longer depends on it).
	s.expect(s.do("POST", rreveal, plain, nil), 403, "forbidden")
	s.expect(s.do("POST", rreveal, support, nil), 403, "forbidden")
	rv := s.do("POST", rreveal, partner, nil)
	s.expect(rv, 200, "")
	if card := rv.data()["card"].(map[string]any); rv.data()["number"] != numbers[2] || rv.header.Get("Cache-Control") != "no-store" ||
		card["status"] != "not_active" || card["reveal_count"].(float64) != 0 || card["revealed_at"] != nil || card["account"] != nil {
		t.Fatalf("reseller reveal: %s %v", rv.raw, rv.header)
	}
	if ac := bySerial(s.do("GET", "/api/v1/admin/cards?batch_id="+batchID, boss, nil)); ac[3]["reveal_count"].(float64) != 5 {
		t.Fatalf("reseller reveal not counted: %v", ac[3])
	}
	var audited int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'reseller.card_revealed' AND target_id = $1
		AND actor_id = $2 AND metadata->>'reseller_id' = $3`, unused, partnerID, rid).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("reseller reveal audited %d times: %v", audited, err)
	}
	s.expect(s.do("POST", "/api/v1/reseller/cards/"+rc[1]["id"].(string)+"/reveal", partner, nil), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/reseller/cards/"+uuid.NewString()+"/reveal", partner, nil), 404, "not_found")
	s.expect(s.do("POST", "/api/v1/reseller/cards/not-a-uuid/reveal", partner, nil), 400, "invalid_request")
	// A staff card is not the reseller's: not found, as for any other.
	r = s.do("POST", "/api/v1/admin/card-batches", boss, map[string]any{"name": "Counter", "plan_id": planID, "count": 1})
	s.expect(r, 201, "")
	staffCard := bySerial(s.do("GET", "/api/v1/admin/cards?batch_id="+r.data()["batch"].(map[string]any)["id"].(string), boss, nil))[1]["id"].(string)
	s.expect(s.do("POST", "/api/v1/reseller/cards/"+staffCard+"/reveal", partner, nil), 404, "not_found")
	// A suspended reseller is refused.
	s.expect(s.do("POST", "/api/v1/admin/resellers/"+rid+"/suspend", boss, map[string]string{"reason": "unpaid"}), 200, "")
	s.expect(s.do("POST", rreveal, partner, nil), 403, "forbidden")
}
