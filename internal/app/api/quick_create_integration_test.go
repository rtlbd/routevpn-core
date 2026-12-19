package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Quick user creation (ADR-0045): administrators and resellers create an
// account with a password, optionally on a plan, in one transaction.

const createdPW = "handed over passphrase"

// fieldsOf returns the field names of a validation error.
func fieldsOf(r response) []string {
	e, _ := r.body["error"].(map[string]any)
	det, _ := e["details"].([]any)
	var out []string
	for _, d := range det {
		out = append(out, d.(map[string]any)["field"].(string))
	}
	return out
}

// expectFields expects 422 validation_failed naming exactly fields.
func (s *stack) expectFields(r response, fields ...string) {
	s.t.Helper()
	s.expect(r, 422, "validation_failed")
	if got := fieldsOf(r); strings.Join(got, ",") != strings.Join(fields, ",") {
		s.t.Fatalf("fields %v, want %v: %s", got, fields, r.raw)
	}
}

// noAccount fails if an account with email exists.
func (s *stack) noAccount(email string) {
	s.t.Helper()
	if _, err := users.GetByEmail(context.Background(), s.pool, email); !errors.Is(err, users.ErrNotFound) {
		s.t.Fatalf("account %s exists (%v)", email, err)
	}
}

func (s *stack) count(q string, args ...any) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// authMails counts the account e-mails (verification, invitation, reset)
// queued for a user.
func (s *stack) authMails(userID string) int {
	s.t.Helper()
	return s.count(`SELECT count(*) FROM jobs WHERE kind IN ($1, $2) AND payload->>'user_id' = $3`,
		auth.KindSendVerificationEmail, auth.KindSendResetEmail, userID)
}

func (s *stack) auditMethod(userID string) string {
	s.t.Helper()
	var m string
	if err := s.pool.QueryRow(context.Background(), `SELECT metadata->>'method' FROM audit_logs
		WHERE action = 'admin.user_created' AND target_id = $1`, userID).Scan(&m); err != nil {
		s.t.Fatal(err)
	}
	return m
}

// customRole creates a role with perms and returns a staff token holding it.
func (s *stack) customRole(boss, name string, perms ...string) string {
	s.t.Helper()
	s.expect(s.do("POST", "/api/v1/admin/roles", boss, map[string]any{"name": name, "description": name, "permissions": perms}), 201, "")
	access, _ := s.staffWithMFA(name, name)
	return access
}

func TestAdminCreateUserHTTP(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	creator := s.customRole(boss, "creator", "users:create", "users:read")
	payer := s.customRole(boss, "payer", "users:create", "payments:write")
	granter := s.customRole(boss, "granter", "users:create", "subscriptions:write")
	_, plainAccess, _ := s.signUp("plain")
	plainStaff, _ := s.staffWithMFA("plainstaff", admin.RoleCustomer)
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 30, "device_limit": 2,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	s.expect(plan, 201, "")
	planID := plan.data()["id"].(string)
	const path = "/api/v1/admin/users"
	paid := func(ref string) map[string]any {
		return map[string]any{"plan_id": planID, "sale": "paid", "currency": "BDT", "reference": ref, "note": "counter"}
	}

	// Authentication, MFA and the permission.
	victim := s.email("victim")
	body := map[string]any{"email": victim, "password": createdPW}
	s.expect(s.do("POST", path, "", body), 401, "unauthenticated")
	s.expect(s.do("POST", path, plainAccess, body), 403, "mfa_enrollment_required")
	s.expect(s.do("POST", path, plainStaff, body), 403, "forbidden")
	// The sale's permission, checked before anything is created.
	s.expect(s.do("POST", path, creator, map[string]any{"email": victim, "password": createdPW, "plan": paid("ref-1")}), 403, "forbidden")
	s.expect(s.do("POST", path, creator, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "free"}}), 403, "forbidden")
	s.expect(s.do("POST", path, granter, map[string]any{"email": victim, "password": createdPW, "plan": paid("ref-1")}), 403, "forbidden")
	s.expect(s.do("POST", path, payer, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "free"}}), 403, "forbidden")
	s.noAccount(victim)

	// Validation.
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "plan": paid("ref-1")}), "plan")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": "short"}), "password")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": ""}), "password")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": victim}), "password")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "name": "  "}), "name")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "name": "bad\x07bell"}), "name")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "name": strings.Repeat("n", 101)}), "name")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "paid"}}), "plan.currency", "plan.reference")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "paid", "currency": "BDT", "reference": "r", "reason": "x"}}), "plan.reason")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "free", "currency": "BDT", "reference": "r", "note": "n"}}),
		"plan.currency", "plan.reference", "plan.note")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": "x", "sale": "gift"}}), "plan.plan_id", "plan.sale")
	s.expect(s.do("POST", path, boss, map[string]any{"email": victim, "password": createdPW, "role": "admin"}), 422, "validation_failed")
	// Errors of the sale itself name the plan's fields too, and roll back.
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "paid", "currency": "USD", "reference": "r-usd"}}), "plan.currency")
	s.expectFields(s.do("POST", path, boss, map[string]any{"email": victim, "password": createdPW,
		"plan": map[string]any{"plan_id": uuid.NewString(), "sale": "paid", "currency": "BDT", "reference": "r-none"}}), "plan.plan_id")
	s.noAccount(victim)

	// With a password: active at once, address confirmed, no e-mail; signs in.
	alice := s.email("alice")
	r := s.do("POST", path, boss, map[string]any{"email": alice, "name": "  Alice Rahman ", "password": createdPW})
	s.expect(r, 201, "")
	d := r.data()
	aliceID := d["id"].(string)
	if d["status"] != "active" || d["email_verified_at"] == nil || d["has_password"] != true || d["display_name"] != "Alice Rahman" ||
		r.header.Get("Location") != path+"/"+aliceID {
		t.Fatalf("password account: %s", r.raw)
	}
	if strings.Contains(r.raw, createdPW) {
		t.Fatal("the response holds the password")
	}
	if n := s.authMails(aliceID); n != 0 {
		t.Fatalf("%d account e-mails queued", n)
	}
	if m := s.auditMethod(aliceID); m != "password" {
		t.Fatalf("audit method %q", m)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%'`, createdPW); n != 0 {
		t.Fatal("the password is in the audit log")
	}
	aliceAccess, _ := s.passwordSignIn(alice, createdPW)
	prof := s.do("GET", "/api/v1/profile", aliceAccess, nil)
	if prof.data()["status"] != "active" || prof.data()["email_verified"] != true || prof.data()["display_name"] != "Alice Rahman" {
		t.Fatalf("profile: %s", prof.raw)
	}
	if roles := prof.data()["roles"].([]any); len(roles) != 1 || roles[0] != "customer" {
		t.Fatalf("roles: %v", roles)
	}
	// Confirmed, so never claimed: registering the address again answers
	// as for any existing account and changes nothing.
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": alice, "password": "someone else's passphrase"}), 202, "")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": alice, "password": "someone else's passphrase"}), 401, "invalid_credentials")
	s.passwordSignIn(alice, createdPW)
	if u := s.account(alice); !u.EmailVerified() || u.Status != users.StatusActive {
		t.Fatalf("account after a registration of its address: %s %v", u.Status, u.EmailVerifiedAt)
	}
	s.expect(s.do("POST", path, boss, map[string]any{"email": strings.ToUpper(alice), "password": createdPW}), 409, "conflict")

	// Without a password: the invitation, as before, with the name.
	bob := s.email("bob")
	r = s.do("POST", path, creator, map[string]any{"email": bob, "name": "Bob"})
	s.expect(r, 201, "")
	if d := r.data(); d["status"] != "pending_verification" || d["has_password"] != false || d["display_name"] != "Bob" {
		t.Fatalf("invited account: %s", r.raw)
	}
	s.sender.waitFor(t, bob, "invited")
	if m := s.auditMethod(r.data()["id"].(string)); m != "invite" {
		t.Fatalf("audit method %q", m)
	}

	// Paid: invoice, payment, subscription, receipt; idempotent.
	carol := s.email("carol")
	idem := map[string]string{"Idempotency-Key": "create-" + uuid.NewString()}
	carolBody := map[string]any{"email": carol, "password": createdPW, "name": "Carol", "plan": paid("bk-carol")}
	r = s.doH("POST", path, payer, carolBody, idem)
	s.expect(r, 201, "")
	carolID := r.data()["id"].(string)
	if again := s.doH("POST", path, payer, carolBody, idem); again.code != 201 || again.header.Get("Idempotent-Replayed") != "true" ||
		again.data()["id"] != carolID {
		t.Fatalf("replay: %d %s", again.code, again.raw)
	}
	if n := s.count(`SELECT count(*) FROM payments WHERE user_id = $1 AND status = 'succeeded' AND provider = 'manual'
		AND provider_ref = 'bk-carol' AND amount_minor = 30000`, carolID); n != 1 {
		t.Fatalf("%d payments", n)
	}
	if n := s.count(`SELECT count(*) FROM invoices WHERE user_id = $1 AND status = 'paid'`, carolID); n != 1 {
		t.Fatalf("%d paid invoices", n)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.payment_recorded' AND metadata->>'user_id' = $1`, carolID); n != 1 {
		t.Fatalf("%d payment audit entries", n)
	}
	carolAccess, _ := s.passwordSignIn(carol, createdPW)
	if cur := s.do("GET", "/api/v1/subscriptions/current", carolAccess, nil); cur.data()["status"] != "active" {
		t.Fatalf("subscription after a paid creation: %s", cur.raw)
	}
	// The receipt goes to the address.
	if n := s.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = 'payment_receipt'`, carolID); n != 1 {
		t.Fatalf("%d receipts", n)
	}
	// A reference that was used rolls everything back: no account.
	dave := s.email("dave")
	s.expect(s.do("POST", path, boss, map[string]any{"email": dave, "password": createdPW, "plan": paid("bk-carol")}), 409, "conflict")
	s.noAccount(dave)

	// Free: a grant.
	erin := s.email("erin")
	r = s.do("POST", path, granter, map[string]any{"email": erin, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "free", "reason": "launch promo"}})
	s.expect(r, 201, "")
	erinID := r.data()["id"].(string)
	if n := s.count(`SELECT count(*) FROM subscriptions WHERE user_id = $1 AND status = 'active' AND source = 'admin'`, erinID); n != 1 {
		t.Fatalf("%d granted subscriptions", n)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.subscription_granted' AND metadata->>'user_id' = $1`, erinID); n != 1 {
		t.Fatalf("%d grant audit entries", n)
	}
	if n := s.count(`SELECT count(*) FROM invoices WHERE user_id = $1`, erinID); n != 0 {
		t.Fatalf("a grant made %d invoices", n)
	}
	// An archived plan cannot be granted: nothing is created.
	s.expect(s.do("PATCH", "/api/v1/admin/plans/"+planID, boss, map[string]any{"status": "archived"}), 200, "")
	frank := s.email("frank")
	s.expect(s.do("POST", path, granter, map[string]any{"email": frank, "password": createdPW,
		"plan": map[string]any{"plan_id": planID, "sale": "free"}}), 409, "conflict")
	s.noAccount(frank)
}

func TestResellerCreateCustomerHTTP(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 30, "device_limit": 2,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	s.expect(plan, 201, "")
	planID := plan.data()["id"].(string)
	// Private, without a reseller price: not offered (a public plan priced
	// in BDT would be, at its price; ADR-0046).
	other := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "year", "name": "Year", "duration_days": 365, "device_limit": 2,
		"public": false, "prices": []map[string]any{{"currency": "BDT", "amount_minor": 300000}}})
	s.expect(other, 201, "")
	partner, partnerID := s.staffWithMFA("partner", admin.RoleCustomer)
	_, plainAccess, _ := s.signUp("plain")
	notReseller, _ := s.staffWithMFA("notreseller", admin.RoleCustomer)
	rs := s.doH("POST", "/api/v1/admin/resellers", boss, map[string]string{"user_id": partnerID, "name": "Partner", "currency": "BDT"},
		map[string]string{"Idempotency-Key": "rs-" + uuid.NewString()})
	s.expect(rs, 201, "")
	rid := rs.data()["id"].(string)
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+rid+"/plans/"+planID, boss, map[string]any{"wholesale_minor": 20000, "retail_minor": 30000}), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/resellers/"+rid+"/credit", boss, map[string]any{"amount_minor": 30000, "reason": "deposit"}), 201, "")
	const path = "/api/v1/reseller/customers"
	balance := func() float64 {
		return s.do("GET", "/api/v1/reseller/account", partner, nil).data()["balance_minor"].(float64)
	}

	victim := s.email("victim")
	body := map[string]any{"email": victim, "password": createdPW, "plan_id": planID}
	s.expect(s.do("POST", path, "", body), 401, "unauthenticated")
	// Not a reseller: forbidden, with or without two-factor authentication
	// (optional for resellers, ADR-0046).
	s.expect(s.do("POST", path, plainAccess, body), 403, "forbidden")
	s.expect(s.do("POST", path, notReseller, body), 403, "forbidden")
	s.expectFields(s.do("POST", path, partner, map[string]any{"email": victim, "plan_id": planID}), "plan_id")
	s.expectFields(s.do("POST", path, partner, map[string]any{"email": victim, "password": "short"}), "password")
	s.expectFields(s.do("POST", path, partner, map[string]any{"email": victim, "password": createdPW, "plan_id": "x"}), "plan_id")
	s.expectFields(s.do("POST", path, partner, map[string]any{"email": victim, "name": ""}), "name")
	// A plan that is not offered: nothing is created.
	s.expectFields(s.do("POST", path, partner, map[string]any{"email": victim, "password": createdPW, "plan_id": other.data()["id"]}), "plan_id")
	s.noAccount(victim)

	// With a password and a plan: active, sold from the wallet.
	cust := s.email("cust")
	idem := map[string]string{"Idempotency-Key": "cust-" + uuid.NewString()}
	custBody := map[string]any{"email": cust, "name": "Karim", "password": createdPW, "plan_id": planID}
	r := s.doH("POST", path, partner, custBody, idem)
	s.expect(r, 201, "")
	custID := r.data()["user_id"].(string)
	if r.data()["status"] != "active" || r.header.Get("Location") != path+"/"+custID || strings.Contains(r.raw, createdPW) {
		t.Fatalf("customer: %s", r.raw)
	}
	if again := s.doH("POST", path, partner, custBody, idem); again.code != 201 || again.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", again.code, again.raw)
	}
	if b := balance(); b != 10000 {
		t.Fatalf("balance %v", b)
	}
	if c := s.do("GET", path+"/"+custID, partner, nil); c.code != 200 || c.data()["subscription"] == nil {
		t.Fatalf("customer view: %s", c.raw)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.customer_created' AND target_id = $1`, custID); n != 1 {
		t.Fatalf("%d creation audit entries", n)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.term_sold' AND metadata->>'customer_id' = $1`, custID); n != 1 {
		t.Fatalf("%d sale audit entries", n)
	}
	if n := s.authMails(custID); n != 0 {
		t.Fatalf("%d account e-mails queued", n)
	}
	custAccess, _ := s.passwordSignIn(cust, createdPW)
	if p := s.do("GET", "/api/v1/profile", custAccess, nil); p.data()["display_name"] != "Karim" || p.data()["email_verified"] != true {
		t.Fatalf("profile: %s", p.raw)
	}

	// Not enough balance for another term: 409 and nothing is created.
	poor := s.email("poor")
	s.expect(s.do("POST", path, partner, map[string]any{"email": poor, "password": createdPW, "plan_id": planID}), 409, "insufficient_balance")
	s.noAccount(poor)
	if b := balance(); b != 10000 {
		t.Fatalf("balance after a refused sale %v", b)
	}

	// With a password, without a plan.
	r = s.do("POST", path, partner, map[string]any{"email": s.email("nopla"), "password": createdPW})
	if s.expect(r, 201, ""); r.data()["status"] != "active" {
		t.Fatalf("customer without a plan: %s", r.raw)
	}
	// The invitation, as before.
	inv := s.email("invited")
	r = s.do("POST", path, partner, map[string]any{"email": inv, "name": "Invited"})
	if s.expect(r, 201, ""); r.data()["status"] != "pending_verification" {
		t.Fatalf("invited customer: %s", r.raw)
	}
	s.sender.waitFor(t, inv, "invited")
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action = 'reseller.customer_invited' AND target_id = $1`, r.data()["user_id"]); n != 1 {
		t.Fatalf("%d invitation audit entries", n)
	}
	// Existing accounts are never taken over.
	s.expect(s.do("POST", path, partner, map[string]any{"email": cust, "password": createdPW}), 409, "conflict")
	if n := s.count(`SELECT count(*) FROM reseller_customers WHERE reseller_id = $1`, rid); n != 3 {
		t.Fatalf("%d customers", n)
	}
}
