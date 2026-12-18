//go:build e2e

package e2e

import (
	"regexp"
	"testing"
)

var (
	cardNumber = regexp.MustCompile(`^\d{12}$`)
	signInCode = regexp.MustCompile(`\b(\d{6})\b`)
)

func activate(t *testing.T, code string) apiResponse {
	t.Helper()
	return call(t, "POST", "/api/v1/cards/activate", "", map[string]any{"code": code,
		"device": map[string]string{"name": "E2E phone", "platform": "android", "public_key": publicKey(t)}})
}

// TestScratchCardsAndEmailCodes covers ADR-0031 through Nginx: a card
// activated without an account, signed in again on more devices up to the
// plan's limit, reset, and a password-less sign-in with an e-mailed code.
func TestScratchCardsAndEmailCodes(t *testing.T) {
	adminToken, _ := adminSession(t)
	plan := must(t, call(t, "POST", "/api/v1/admin/plans", adminToken, map[string]any{"code": "e2e-card-" + randomSuffix(),
		"name": "E2E cards", "duration_days": 30, "device_limit": 3}), 201, "").data()
	// An admin's staff batch stays pending, its cards unusable, until a
	// second administrator approves it; its creator cannot (migration 00032).
	admin2 := checker(t)
	pending := must(t, call(t, "POST", "/api/v1/admin/card-batches", admin2, map[string]any{"name": "E2E pending",
		"plan_id": plan["id"], "count": 1}), 201, "").data()
	pendingBatch := pending["batch"].(map[string]any)
	if pendingBatch["status"] != "pending" || pendingBatch["self_approved"] != false {
		t.Fatalf("new batch %v", pendingBatch)
	}
	must(t, activate(t, pending["numbers"].([]any)[0].(string)), 422, "invalid_card")
	pendingID := pendingBatch["id"].(string)
	must(t, call(t, "POST", "/api/v1/admin/card-batches/"+pendingID+"/approve", admin2, map[string]string{"reason": "mine"}), 403, "forbidden")
	must(t, call(t, "POST", "/api/v1/admin/card-batches/"+pendingID+"/approve", adminToken, map[string]string{"reason": "e2e check"}), 200, "")
	// A superadmin's batch is approved when it is made (ADR-0041).
	batch, codes := approvedBatch(t, "E2E cards", plan["id"].(string), 2)
	if batch["status"] != "active" || batch["plan_duration_days"].(float64) != 30 {
		t.Fatalf("batch %v", batch)
	}
	card, renewal := codes[0].(string), codes[1].(string)
	if !cardNumber.MatchString(card) {
		t.Fatalf("card number %q", card)
	}

	// Activation: no account needed; the term starts now.
	first := must(t, activate(t, card), 201, "").data()
	access := first["tokens"].(map[string]any)["access_token"].(string)
	sub := first["subscription"].(map[string]any)
	if first["rebound"] != false || sub["status"] != "active" {
		t.Fatalf("activation %v", first)
	}
	must(t, call(t, "GET", "/api/v1/subscriptions/current", access, nil), 200, "")
	// The card on another phone signs the same account in there; the first
	// phone stays signed in (amendment of 2026-12-18): the plan's device
	// limit (3) applies, as for an e-mail account.
	moved := must(t, activate(t, card), 200, "").data()
	if moved["rebound"] != true || moved["subscription"].(map[string]any)["id"] != sub["id"] || moved["device"] == nil {
		t.Fatalf("sign-in again %v", moved)
	}
	must(t, call(t, "GET", "/api/v1/profile", access, nil), 200, "")
	access = moved["tokens"].(map[string]any)["access_token"].(string)
	must(t, call(t, "POST", "/api/v1/devices", access, map[string]string{"name": "Third", "platform": "ios",
		"public_key": publicKey(t)}), 201, "")
	must(t, call(t, "POST", "/api/v1/devices", access, map[string]string{"name": "Fourth", "platform": "ios",
		"public_key": publicKey(t)}), 409, "device_limit_reached")
	// At the limit the card still signs in, without a device.
	if full := must(t, activate(t, card), 200, "").data(); full["device"] != nil {
		t.Fatalf("sign-in at the limit %v", full)
	}
	must(t, activate(t, "000000000000"), 422, "invalid_card")
	must(t, activate(t, card[:4]+"-"+card[4:8]+"-"+card[8:]), 422, "invalid_card")

	// The seller or support resets it: the old device is signed out, and
	// the card works once more on a new device, on the same subscription.
	must(t, call(t, "POST", "/api/v1/admin/cards/reset", adminToken, map[string]string{"code": card, "reason": "e2e lost phone"}), 200, "")
	must(t, call(t, "GET", "/api/v1/profile", access, nil), 401, "unauthenticated")
	again := must(t, activate(t, card), 200, "").data()
	if again["rebound"] != true || again["subscription"].(map[string]any)["id"] != sub["id"] {
		t.Fatalf("rebind %v", again)
	}
	access = again["tokens"].(map[string]any)["access_token"].(string)

	// Renewal with a second card adds a term.
	red := must(t, call(t, "POST", "/api/v1/cards/redeem", access, map[string]string{"code": renewal}), 200, "").data()
	if red["created"] != false {
		t.Fatalf("renewal %v", red)
	}

	// The card manager sees both cards active; suspending the batch keeps
	// activated cards working.
	if st := must(t, call(t, "GET", "/api/v1/admin/card-stats", adminToken, nil), 200, "").data(); st["active"].(float64) < 2 {
		t.Fatalf("stats %v", st)
	}
	must(t, call(t, "POST", "/api/v1/admin/card-batches/"+batch["id"].(string)+"/suspend", adminToken, map[string]string{"reason": "e2e"}), 200, "")
	must(t, call(t, "GET", "/api/v1/subscriptions/current", access, nil), 200, "")

	// An administrator shows one card's full number in one click, even
	// while it is in use (ADR-0041, amended: the reason is optional); the
	// response is never cached. Unknown fields are still refused.
	listed := must(t, call(t, "GET", "/api/v1/admin/cards?batch_id="+batch["id"].(string)+"&q="+card[8:], adminToken, nil), 200, "")
	rows, _ := listed.body["data"].([]any)
	if len(rows) != 1 {
		t.Fatalf("cards ending in %s: %v", card[8:], listed.raw)
	}
	cardID := rows[0].(map[string]any)["id"].(string)
	must(t, call(t, "POST", "/api/v1/admin/cards/"+cardID+"/reveal", adminToken, map[string]string{"why": "e2e"}), 422, "validation_failed")
	for _, body := range []map[string]string{{}, {"reason": "e2e customer lost the card"}} {
		shown := must(t, call(t, "POST", "/api/v1/admin/cards/"+cardID+"/reveal", adminToken, body), 200, "")
		if shown.data()["number"] != card || shown.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("reveal %v: %v %v", body, shown.data()["number"] == card, shown.header.Get("Cache-Control"))
		}
		// The card is activated on a card account: staff see its owner,
		// without an address.
		owner, _ := shown.data()["card"].(map[string]any)["account"].(map[string]any)
		if owner["kind"] != "card" || owner["email"] != nil || owner["id"] == nil {
			t.Fatalf("reveal %v: owner %v", body, owner)
		}
	}
	// Suspending the card stops it signing in; reactivating lifts that.
	must(t, call(t, "POST", "/api/v1/admin/cards/"+cardID+"/suspend", adminToken, map[string]string{"reason": "e2e stolen"}), 200, "")
	must(t, activate(t, card), 422, "invalid_card")
	must(t, call(t, "POST", "/api/v1/admin/cards/"+cardID+"/reactivate", adminToken, map[string]string{"reason": "e2e found"}), 200, "")

	// E-mail sign-in code: no password; the first code creates the account.
	email := uniqueEmail("e2e-code")
	must(t, call(t, "POST", "/api/v1/auth/email-code", "", map[string]string{"email": email}), 202, "")
	text := waitForMailText(t, email, "sign-in code")
	m := signInCode.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no code in %q", text)
	}
	wrong := []byte(m[1])
	wrong[0] = '0' + (wrong[0]-'0'+1)%10
	must(t, call(t, "POST", "/api/v1/auth/email-code/verify", "", map[string]string{"email": email, "code": string(wrong)}), 401, "invalid_login_code")
	tokens := must(t, call(t, "POST", "/api/v1/auth/email-code/verify", "", map[string]string{"email": email, "code": m[1]}), 200, "").data()
	if got := custEmail(t, tokens["access_token"].(string)); got != email {
		t.Fatalf("signed in as %s, want %s", got, email)
	}
}
