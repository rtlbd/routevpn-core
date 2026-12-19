package api

import (
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
)

// Reseller onboarding (ADR-0046): one-step creation with a new account and
// a deposit, any public plan at its price, optional two-factor
// authentication for resellers, and the administrators' list, counts and
// default offers.

func dataList(r response) []map[string]any {
	var out []map[string]any
	for _, x := range r.body["data"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func planByID(list []map[string]any, id string) map[string]any {
	for _, p := range list {
		if p["plan_id"] == id {
			return p
		}
	}
	return nil
}

func TestResellerOnboardingHTTP(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	writer := s.customRole(boss, "rwriter", "resellers:write", "resellers:read")
	creator := s.customRole(boss, "rcreator", "resellers:write", "resellers:read", "users:create")
	noPerms, _ := s.staffWithMFA("noperms", admin.RoleCustomer)
	_, plainAccess, _ := s.signUp("plain")

	mkPlan := func(code string, public bool, amount int) string {
		r := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": code, "name": strings.ToUpper(code[:1]) + code[1:],
			"duration_days": 30, "device_limit": 2, "public": public, "prices": []map[string]any{{"currency": "BDT", "amount_minor": amount}}})
		s.expect(r, 201, "")
		return r.data()["id"].(string)
	}
	pubID := mkPlan("month", true, 1000)
	privateID := mkPlan("secret", false, 1000)

	// --- default offers -------------------------------------------------------
	const defaults = "/api/v1/admin/resellers/default-plans?currency=BDT"
	s.expect(s.do("GET", defaults, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", defaults, plainAccess, nil), 403, "mfa_enrollment_required") // staff endpoints keep 2FA
	s.expect(s.do("GET", defaults, noPerms, nil), 403, "forbidden")
	s.expectFields(s.do("GET", "/api/v1/admin/resellers/default-plans", support, nil), "currency")
	s.expectFields(s.do("GET", "/api/v1/admin/resellers/default-plans?currency=bdt", support, nil), "currency")
	d := s.do("GET", defaults, support, nil)
	s.expect(d, 200, "")
	if p := planByID(dataList(d), pubID); p == nil || p["price_source"] != "retail" || p["wholesale_minor"].(float64) != 1000 ||
		p["retail_minor"].(float64) != 1000 || p["custom"] != false || p["default_wholesale_minor"] != nil {
		t.Fatalf("default offer: %s", d.raw)
	}
	if planByID(dataList(d), privateID) != nil {
		t.Fatalf("private plan offered: %s", d.raw)
	}

	// --- summary --------------------------------------------------------------
	const summary = "/api/v1/admin/resellers/summary"
	s.expect(s.do("GET", summary, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", summary, plainAccess, nil), 403, "mfa_enrollment_required")
	s.expect(s.do("GET", summary, noPerms, nil), 403, "forbidden")
	if r := s.do("GET", summary, support, nil); r.code != 200 || r.data()["total"].(float64) != 0 || r.data()["zero_balance"].(float64) != 0 {
		t.Fatalf("empty summary: %s", r.raw)
	}

	// --- one-step creation ------------------------------------------------------
	const path = "/api/v1/admin/resellers"
	newEmail := s.email("shop")
	account := map[string]any{"email": newEmail, "password": createdPW, "name": "Karim"}
	deposit := map[string]any{"amount_minor": 5000, "reason": "bKash TX42"}
	body := map[string]any{"account": account, "name": "Karim Telecom", "currency": "BDT", "deposit": deposit}
	_, existingID := s.staffWithMFA("existing", admin.RoleCustomer)

	s.expect(s.do("POST", path, "", body), 401, "unauthenticated")
	s.expect(s.do("POST", path, plainAccess, body), 403, "mfa_enrollment_required")
	s.expect(s.do("POST", path, support, body), 403, "forbidden") // no resellers:write
	s.expect(s.do("POST", path, writer, body), 403, "forbidden")  // a new account needs users:create
	s.expect(s.do("POST", path, writer, map[string]any{"account": map[string]any{"email": "x"}, "name": "X", "currency": "BDT"}),
		403, "forbidden") // before the account is validated
	s.noAccount(newEmail)
	// Exactly one of user_id and account.
	s.expectFields(s.do("POST", path, creator, map[string]any{"user_id": existingID, "account": account, "name": "X", "currency": "BDT"}), "user_id")
	s.expectFields(s.do("POST", path, creator, map[string]any{"name": "X", "currency": "BDT"}), "user_id")
	s.expectFields(s.do("POST", path, creator, map[string]any{"user_id": "nope", "name": "X", "currency": "BDT"}), "user_id")
	// Invalid parts: nothing is created.
	for fields, b := range map[string]map[string]any{
		"deposit.amount_minor": {"account": account, "name": "X", "currency": "BDT", "deposit": map[string]any{"amount_minor": 0, "reason": "x"}},
		"deposit.reason":       {"account": account, "name": "X", "currency": "BDT", "deposit": map[string]any{"amount_minor": 10, "reason": " "}},
		"account.password":     {"account": map[string]any{"email": newEmail, "password": "short"}, "name": "X", "currency": "BDT"},
		"account.email":        {"account": map[string]any{"email": "not an address", "password": createdPW}, "name": "X", "currency": "BDT"},
		"account.name":         {"account": map[string]any{"email": newEmail, "password": createdPW, "name": ""}, "name": "X", "currency": "BDT"},
		"currency":             {"account": account, "name": "X", "currency": "taka"},
	} {
		s.expectFields(s.do("POST", path, creator, b), strings.Split(fields, ",")...)
	}
	s.expectFields(s.do("POST", path, creator, map[string]any{"account": account, "name": "X", "currency": "BDT",
		"deposit": map[string]any{"reason": "x"}}), "deposit.amount_minor")
	s.expect(s.do("POST", path, creator, map[string]any{"account": account, "name": "X", "currency": "BDT",
		"deposit": map[string]any{"amount_minor": 10, "reason": "x", "note": "y"}}), 422, "validation_failed") // unknown field
	s.expect(s.do("POST", path, creator, map[string]any{"account": map[string]any{"email": newEmail, "password": createdPW, "role": "admin"},
		"name": "X", "currency": "BDT"}), 422, "validation_failed")
	s.noAccount(newEmail)
	if n := s.count(`SELECT count(*) FROM resellers`); n != 0 {
		t.Fatalf("%d resellers after failed creations", n)
	}
	// A taken address: 409, nothing created.
	takenEmail, _, _ := s.signUp("taken")
	s.expect(s.do("POST", path, creator, map[string]any{"account": map[string]any{"email": takenEmail, "password": createdPW}, "name": "X",
		"currency": "BDT", "deposit": deposit}), 409, "conflict")
	if n := s.count(`SELECT count(*) FROM resellers`); n != 0 {
		t.Fatal("a reseller for a taken address")
	}

	// A new account with a deposit, replayed with the same Idempotency-Key.
	idem := map[string]string{"Idempotency-Key": "rs-" + uuid.NewString()}
	r := s.doH("POST", path, creator, body, idem)
	s.expect(r, 201, "")
	rid, userID := r.data()["id"].(string), r.data()["user_id"].(string)
	if r.data()["email"] != newEmail || r.data()["balance_minor"].(float64) != 5000 || r.data()["status"] != "active" ||
		r.header.Get("Location") != path+"/"+rid || strings.Contains(r.raw, createdPW) {
		t.Fatalf("created: %s", r.raw)
	}
	if again := s.doH("POST", path, creator, body, idem); again.code != 201 || again.data()["id"] != rid {
		t.Fatalf("replay: %s", again.raw)
	}
	if s.auditMethod(userID) != "password" || s.authMails(userID) != 0 {
		t.Fatal("not created like POST /admin/users with a password")
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.reseller_created' AND target_id = $1
		AND metadata->>'new_account' = 'true'`, rid); n != 1 {
		t.Fatal("admin.reseller_created without new_account")
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.reseller_wallet_credit' AND target_id = $1
		AND metadata->>'reason' = 'bKash TX42'`, rid); n != 1 {
		t.Fatal("the deposit was not audited")
	}
	if txs := s.do("GET", path+"/"+rid+"/transactions", support, nil); len(dataList(txs)) != 1 ||
		dataList(txs)[0]["kind"] != "credit" || dataList(txs)[0]["description"] != "Wallet credit: bKash TX42" {
		t.Fatalf("ledger: %s", txs.raw)
	}
	if g := s.do("GET", path+"/"+rid, support, nil); g.code != 200 || g.data()["email"] != newEmail {
		t.Fatalf("get: %s", g.raw)
	}
	// An existing account, without users:create.
	r2 := s.do("POST", path, writer, map[string]any{"user_id": existingID, "name": "Old Shop", "currency": "USD"})
	s.expect(r2, 201, "")
	if r2.data()["email"] != s.email("existing") || r2.data()["balance_minor"].(float64) != 0 {
		t.Fatalf("existing account: %s", r2.raw)
	}

	// --- the reseller, signed in with a password only (no 2FA) ------------------
	login := s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": newEmail, "password": createdPW})
	s.expect(login, 200, "")
	shop := accessOf(login)
	if me := s.do("GET", "/api/v1/reseller/account", shop, nil); me.code != 200 || me.data()["email"] != newEmail ||
		me.data()["balance_minor"].(float64) != 5000 {
		t.Fatalf("reseller account without 2FA: %s", me.raw)
	}
	pl := s.do("GET", "/api/v1/reseller/plans", shop, nil)
	s.expect(pl, 200, "")
	if p := planByID(dataList(pl), pubID); p == nil || p["price_source"] != "retail" || p["wholesale_minor"].(float64) != 1000 {
		t.Fatalf("reseller plans: %s", pl.raw)
	}
	if planByID(dataList(pl), privateID) != nil {
		t.Fatalf("private plan offered: %s", pl.raw)
	}
	// Sell a term on creation, buy cards, export and reveal: all without 2FA.
	c := s.do("POST", "/api/v1/reseller/customers", shop, map[string]any{"email": s.email("buyer"), "password": createdPW, "plan_id": pubID})
	s.expect(c, 201, "")
	s.expectFields(s.do("POST", "/api/v1/reseller/customers/"+c.data()["user_id"].(string)+"/subscriptions", shop,
		map[string]any{"plan_id": privateID}), "plan_id")
	b := s.do("POST", "/api/v1/reseller/card-batches", shop, map[string]any{"name": "Shop cards", "plan_id": pubID, "count": 2})
	s.expect(b, 201, "")
	if tx := b.data()["transaction"].(map[string]any); tx["amount_minor"].(float64) != -2000 || tx["balance_after"].(float64) != 5000-1000-2000 {
		t.Fatalf("cards at the plan price: %s", b.raw)
	}
	batchID := b.data()["batch"].(map[string]any)["id"].(string)
	if e := s.do("POST", "/api/v1/reseller/card-batches/"+batchID+"/export", shop, nil); e.code != 200 || len(e.data()["cards"].([]any)) != 2 {
		t.Fatalf("export without 2FA: %s", e.raw)
	}
	cardsList := s.do("GET", "/api/v1/reseller/cards?batch_id="+batchID, shop, nil)
	s.expect(cardsList, 200, "")
	cardID := dataList(cardsList)[0]["id"].(string)
	if rv := s.do("POST", "/api/v1/reseller/cards/"+cardID+"/reveal", shop, nil); rv.code != 200 || rv.data()["number"] == nil ||
		rv.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("reveal without 2FA: %s", rv.raw)
	}
	// Still not an administrator, and other accounts are still not resellers.
	s.expect(s.do("GET", path, shop, nil), 403, "mfa_enrollment_required")
	s.expect(s.do("GET", "/api/v1/reseller/account", plainAccess, nil), 403, "forbidden")
	s.expect(s.do("GET", "/api/v1/reseller/account", "", nil), 401, "unauthenticated")

	// --- list ----------------------------------------------------------------------
	for i, n := range []string{"Alpha_1", "Beta%2", "gamma"} {
		s.expect(s.do("POST", path, boss, map[string]any{"account": map[string]any{"email": s.email("list" + string(rune('a'+i))),
			"password": createdPW}, "name": n, "currency": "BDT"}), 201, "")
	}
	s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", path, plainAccess, nil), 403, "mfa_enrollment_required")
	s.expect(s.do("GET", path, noPerms, nil), 403, "forbidden")
	names := func(r response) string {
		t.Helper()
		s.expect(r, 200, "")
		var out []string
		for _, x := range dataList(r) {
			if x["email"] == "" || x["email"] == nil {
				t.Fatalf("no email: %v", x)
			}
			out = append(out, x["name"].(string))
		}
		return strings.Join(out, "|")
	}
	for q, want := range map[string]string{
		"karim":                   "Karim Telecom",
		strings.ToUpper(newEmail): "Karim Telecom",
		"_":                       "Alpha_1",
		"%":                       "Beta%2",
		"GAMMA":                   "gamma",
	} {
		if got := names(s.do("GET", path+"?q="+url.QueryEscape(q), support, nil)); got != want {
			t.Fatalf("q=%q: %q, want %q", q, got, want)
		}
	}
	if got := names(s.do("GET", path+"?currency=USD", support, nil)); got != "Old Shop" {
		t.Fatalf("currency: %q", got)
	}
	if got := names(s.do("GET", path+"?balance=zero&currency=USD&status=active", support, nil)); got != "Old Shop" {
		t.Fatalf("combined: %q", got)
	}
	if got := names(s.do("GET", path+"?status=suspended", support, nil)); got != "" {
		t.Fatalf("suspended: %q", got)
	}
	if got := names(s.do("GET", path+"?sort=balance&q=karim", support, nil)); got != "Karim Telecom" {
		t.Fatalf("sort and q: %q", got)
	}
	for _, bad := range []string{"?sort=oldest", "?status=deleted", "?balance=positive", "?currency=bdt", "?limit=0", "?cursor=%25%25",
		"?q=" + strings.Repeat("x", 101)} {
		s.expect(s.do("GET", path+bad, support, nil), 422, "validation_failed")
	}
	// Paging: one at a time, newest first, every reseller once.
	seen := map[string]bool{}
	next := ""
	var first string
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("paging does not end")
		}
		q := path + "?sort=newest&limit=1"
		if next != "" {
			q += "&cursor=" + url.QueryEscape(next)
		}
		r := s.do("GET", q, support, nil)
		s.expect(r, 200, "")
		page := dataList(r)
		meta := r.body["meta"].(map[string]any)["pagination"].(map[string]any)
		if meta["limit"].(float64) != 1 || len(page) > 1 {
			t.Fatalf("page: %s", r.raw)
		}
		for _, x := range page {
			if seen[x["id"].(string)] {
				t.Fatalf("seen twice: %v", x)
			}
			seen[x["id"].(string)] = true
		}
		if pages == 0 {
			first, _ = meta["next_cursor"].(string)
		}
		n, _ := meta["next_cursor"].(string)
		if n == "" {
			break
		}
		next = n
	}
	if len(seen) != 5 {
		t.Fatalf("%d resellers paged", len(seen))
	}
	// A cursor belongs to its sort order.
	s.expectFields(s.do("GET", path+"?sort=name&limit=1&cursor="+url.QueryEscape(first), support, nil), "cursor")
	if sum := s.do("GET", summary, support, nil); sum.code != 200 || sum.data()["total"].(float64) != 5 || sum.data()["active"].(float64) != 5 ||
		sum.data()["suspended"].(float64) != 0 || sum.data()["zero_balance"].(float64) != 4 {
		t.Fatalf("summary: %s", sum.raw)
	}
}
