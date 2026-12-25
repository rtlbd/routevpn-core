package api

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
)

// TestResellerCustomersHTTP covers the listing of a reseller's customers
// and its figures over HTTP: who may read them, the pages, and that neither
// a reseller nor its API key sees another one's.
func TestResellerCustomersHTTP(t *testing.T) {
	s := newStack(t, nil)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	noPerms, _ := s.staffWithMFA("noperms", admin.RoleCustomer)
	_, plain, _ := s.signUp("plain")

	r := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "month", "name": "Month", "duration_days": 5,
		"device_limit": 2, "public": true, "prices": []map[string]any{{"currency": "BDT", "amount_minor": 100}}})
	s.expect(r, 201, "")
	planID := r.data()["id"].(string)
	shop := func(name string) (id, access string) {
		email, access, _ := s.signUp(name)
		r := s.do("POST", "/api/v1/admin/resellers", boss, map[string]any{"user_id": s.account(email).ID.String(), "name": name, "currency": "BDT",
			"deposit": map[string]any{"amount_minor": 10000, "reason": "cash"}})
		s.expect(r, 201, "")
		return r.data()["id"].(string), access
	}
	shopID, seller := shop("shop")
	otherID, rival := shop("other")
	for i := range 5 {
		body := map[string]any{"email": fmt.Sprintf("buyer%d@example.com", i), "password": "a long enough passphrase"}
		if i < 2 {
			body["plan_id"] = planID
		}
		s.expect(s.do("POST", "/api/v1/reseller/customers", seller, body), 201, "")
	}
	s.expect(s.do("POST", "/api/v1/reseller/customers", rival, map[string]any{"email": "rival-buyer@example.com", "password": "a long enough passphrase"}), 201, "")

	const customers, business = "/api/v1/reseller/customers", "/api/v1/reseller/business"
	admins := "/api/v1/admin/resellers/" + shopID
	for _, path := range []string{customers, business} {
		s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
		s.expect(s.do("GET", path, plain, nil), 403, "forbidden")
		s.expect(s.do("GET", path, boss, nil), 403, "forbidden") // staff is not a reseller
	}
	for _, path := range []string{admins + "/customers", admins + "/business"} {
		s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
		s.expect(s.do("GET", path, seller, nil), 403, "mfa_enrollment_required")
		s.expect(s.do("GET", path, noPerms, nil), 403, "forbidden")
		s.expect(s.do("GET", path, support, nil), 200, "")
		s.expect(s.do("GET", strings.Replace(path, shopID, uuid.NewString(), 1), support, nil), 404, "not_found")
	}

	// Every page once, for the reseller and for staff.
	walk := func(base, access, query string) (emails []string) {
		t.Helper()
		cursor := ""
		for range 10 {
			r := s.do("GET", base+"?limit=2"+query+cursor, access, nil)
			s.expect(r, 200, "")
			for _, c := range r.body["data"].([]any) {
				emails = append(emails, c.(map[string]any)["email"].(string))
			}
			next, _ := r.body["meta"].(map[string]any)["pagination"].(map[string]any)["next_cursor"].(string)
			if next == "" {
				return emails
			}
			cursor = "&cursor=" + url.QueryEscape(next)
		}
		t.Fatal("the pages do not end")
		return nil
	}
	for base, access := range map[string]string{customers: seller, admins + "/customers": support} {
		for query, want := range map[string]int{"": 5, "&term=any": 5, "&term=ending": 2, "&term=none": 3, "&q=BUYER3": 1, "&q=rival": 0} {
			got := walk(base, access, query)
			seen := map[string]bool{}
			for _, e := range got {
				seen[e] = true
			}
			if len(got) != want || len(seen) != want || seen["rival-buyer@example.com"] {
				t.Errorf("%s%s: %v, want %d", base, query, got, want)
			}
		}
	}
	if got := walk(customers, rival, ""); len(got) != 1 || got[0] != "rival-buyer@example.com" {
		t.Errorf("the other reseller sees %v", got)
	}
	s.expectFields(s.do("GET", customers+"?term=soon", seller, nil), "term")
	s.expectFields(s.do("GET", customers+"?limit=201", seller, nil), "limit")
	s.expectFields(s.do("GET", customers+"?cursor=x", seller, nil), "cursor")
	s.expectFields(s.do("GET", customers+"?q="+strings.Repeat("a", 101), seller, nil), "q")

	check := func(who string, r response, total, ending, none, spent float64) {
		t.Helper()
		s.expect(r, 200, "")
		c, m := r.data()["customers"].(map[string]any), r.data()["month"].(map[string]any)
		if c["total"] != total || c["ending"] != ending || c["without_plan"] != none || m["spent_minor"] != spent || m["plans_minor"] != spent ||
			r.data()["currency"] != "BDT" {
			t.Errorf("%s: %s", who, r.raw)
		}
	}
	check("reseller", s.do("GET", business, seller, nil), 5, 2, 3, 200)
	check("the other", s.do("GET", business, rival, nil), 1, 0, 1, 0)
	check("staff", s.do("GET", admins+"/business", support, nil), 5, 2, 3, 200)

	// A key that only reads sees its own reseller's figures, and staff
	// endpoints refuse it.
	s.expect(s.do("PUT", "/api/v1/admin/resellers/"+otherID+"/api", boss, map[string]any{"enabled": true, "daily_limit_minor": 1000, "reason": "site"}), 200, "")
	r = s.do("POST", "/api/v1/reseller/api-keys", rival, map[string]any{"name": "Reports", "password": pw})
	s.expect(r, 201, "")
	key := r.data()["key"].(string)
	check("the other's key", s.do("GET", business, key, nil), 1, 0, 1, 0)
	if got := walk(customers, key, ""); len(got) != 1 || got[0] != "rival-buyer@example.com" {
		t.Errorf("the key sees %v", got)
	}
	s.expect(s.do("GET", admins+"/business", key, nil), 401, "unauthenticated")

	// The ledger names the plan and the customer.
	r = s.do("GET", "/api/v1/reseller/transactions?limit=1", seller, nil)
	s.expect(r, 200, "")
	if row := r.body["data"].([]any)[0].(map[string]any); row["plan_name"] != "Month" || row["customer_email"] != "buyer1@example.com" || row["card_batch_name"] != nil {
		t.Errorf("ledger: %s", r.raw)
	}
}
