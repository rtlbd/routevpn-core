package reseller_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Reseller onboarding (ADR-0046): plans without a reseller price, one-step creation,
// and the administrators' list, counts and default offers.

func findPlan(list []*reseller.Plan, id uuid.UUID) *reseller.Plan {
	for _, p := range list {
		if p.PlanID == id {
			return p
		}
	}
	return nil
}

// TestRetailOffers: an active public plan without a reseller price is
// offered at the plan's price (no margin).
func TestRetailOffers(t *testing.T) {
	f := newFixture(t)
	svc := f.svc
	ps := plans.NewService(f.pool)
	mk := func(code string, public bool, prices []plans.Price, rprices []plans.ResellerPrice) *plans.Plan {
		t.Helper()
		fl := plans.Fields{Name: ptr(strings.ToUpper(code[:1]) + code[1:]), DurationDays: ptr(30), DeviceLimit: ptr(1), Public: ptr(public),
			Prices: &prices}
		if rprices != nil {
			fl.ResellerPrices = &rprices
		}
		p, err := ps.Create(f.ctx, f.boss, code, fl)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	pub := mk("public", true, []plans.Price{{Currency: "BDT", AmountMinor: 999}, {Currency: "USD", AmountMinor: 7}}, nil)
	hidden := mk("hidden", false, []plans.Price{{Currency: "BDT", AmountMinor: 500}}, nil)
	usdOnly := mk("dollars", true, []plans.Price{{Currency: "USD", AmountMinor: 500}}, nil)
	withDefault := mk("wholesale", true, []plans.Price{{Currency: "BDT", AmountMinor: 2000}},
		[]plans.ResellerPrice{{Currency: "BDT", WholesaleMinor: 1200, RetailMinor: ptr(int64(1900))}})
	archived := mk("archived", true, []plans.Price{{Currency: "BDT", AmountMinor: 800}},
		[]plans.ResellerPrice{{Currency: "BDT", WholesaleMinor: 300}})
	archivedOwn := mk("legacy", true, []plans.Price{{Currency: "BDT", AmountMinor: 800}}, nil)

	r, err := svc.Create(f.ctx, f.boss, f.user(), "Retail shop", "BDT")
	if err != nil {
		t.Fatal(err)
	}
	rp := &authctx.Principal{UserID: r.UserID}
	if _, err := svc.Credit(f.ctx, f.boss, r.ID, 100_000, "prepaid"); err != nil {
		t.Fatal(err)
	}
	// An own price for a plan that is then archived keeps it on sale, as
	// before; the archived plan's default and plan price do not.
	if _, err := svc.SetPlan(f.ctx, f.boss, r.ID, archivedOwn.ID, 250, nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*plans.Plan{archived, archivedOwn} {
		if _, err := ps.Update(f.ctx, f.boss, p.ID, plans.Fields{Status: ptr(plans.StatusArchived)}); err != nil {
			t.Fatal(err)
		}
	}

	list, err := svc.Plans(f.ctx, rp)
	if err != nil {
		t.Fatal(err)
	}
	if p := findPlan(list, pub.ID); p == nil || p.PriceSource != reseller.PriceRetail || p.Custom || p.WholesaleMinor != 999 ||
		p.RetailMinor == nil || *p.RetailMinor != 999 || p.DefaultWholesaleMinor != nil || p.DefaultRetailMinor != nil {
		t.Fatalf("retail offer %+v", p)
	}
	if p := findPlan(list, withDefault.ID); p == nil || p.PriceSource != reseller.PriceDefault || p.WholesaleMinor != 1200 ||
		*p.RetailMinor != 1900 {
		t.Fatalf("the default reseller price before the plan price: %+v", p)
	}
	if p := findPlan(list, archivedOwn.ID); p == nil || p.PriceSource != reseller.PriceCustom || !p.Custom || p.WholesaleMinor != 250 ||
		p.PlanStatus != "archived" {
		t.Fatalf("own price of an archived plan: %+v", p)
	}
	for name, id := range map[string]uuid.UUID{"hidden": hidden.ID, "other currency": usdOnly.ID, "archived": archived.ID} {
		if p := findPlan(list, id); p != nil {
			t.Fatalf("%s plan offered: %+v", name, p)
		}
	}
	if p := findPlan(list, f.plan.ID); p != nil {
		t.Fatalf("plan without prices offered: %+v", p)
	}

	// Selling a term and buying cards use the plan's price, with no margin.
	cust := f.activeCustomer(rp)
	sale, err := svc.SellTerm(f.ctx, rp, cust, pub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tx := sale.Transaction; tx.AmountMinor != -999 || *tx.UnitWholesaleMinor != 999 || *tx.RetailMinor != 999 || *tx.MarginMinor != 0 {
		t.Fatalf("sale at the plan price: %+v", tx)
	}
	buy, err := svc.BuyCards(f.ctx, rp, "Retail cards", pub.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if tx := buy.Transaction; tx.AmountMinor != -2997 || *tx.RetailMinor != 2997 || *tx.MarginMinor != 0 || tx.BalanceAfter != 100_000-999-2997 {
		t.Fatalf("cards at the plan price: %+v", tx)
	}
	for name, id := range map[string]uuid.UUID{"hidden": hidden.ID, "other currency": usdOnly.ID, "archived": archived.ID} {
		if _, err := svc.SellTerm(f.ctx, rp, cust, id); !errors.Is(err, reseller.ErrPlanNotOffered) {
			t.Fatalf("%s plan sold: %v", name, err)
		}
		if _, err := svc.BuyCards(f.ctx, rp, "No", id, 1); !errors.Is(err, reseller.ErrPlanNotOffered) {
			t.Fatalf("%s plan's cards bought: %v", name, err)
		}
	}

	// The reseller's own price comes first, then the default, then the
	// plan's price; removing the own price falls back.
	if _, err := svc.SetPlan(f.ctx, f.boss, r.ID, pub.ID, 700, nil); err != nil {
		t.Fatal(err)
	}
	if list, _ = svc.AdminPlans(f.ctx, f.boss, r.ID); findPlan(list, pub.ID).PriceSource != reseller.PriceCustom ||
		findPlan(list, pub.ID).WholesaleMinor != 700 {
		t.Fatalf("own price over the plan price: %+v", findPlan(list, pub.ID))
	}
	if err := svc.RemovePlan(f.ctx, f.boss, r.ID, pub.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ = svc.AdminPlans(f.ctx, f.boss, r.ID); findPlan(list, pub.ID).PriceSource != reseller.PriceRetail {
		t.Fatalf("back to the plan price: %+v", findPlan(list, pub.ID))
	}
	// Making the plan private ends the offer at once.
	if _, err := ps.Update(f.ctx, f.boss, pub.ID, plans.Fields{Public: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SellTerm(f.ctx, rp, cust, pub.ID); !errors.Is(err, reseller.ErrPlanNotOffered) {
		t.Fatalf("private plan sold: %v", err)
	}
	if _, err := ps.Update(f.ctx, f.boss, pub.ID, plans.Fields{Public: ptr(true)}); err != nil {
		t.Fatal(err)
	}

	f.reconciled()
}

func TestDefaultPlans(t *testing.T) {
	f := newFixture(t)
	svc := f.svc
	ps := plans.NewService(f.pool)
	mk := func(code, name string, public bool, prices []plans.Price, rprices []plans.ResellerPrice) *plans.Plan {
		t.Helper()
		fl := plans.Fields{Name: ptr(name), DurationDays: ptr(30), DeviceLimit: ptr(1), Public: ptr(public), Prices: &prices,
			SortOrder: ptr(100 - len(name))}
		if rprices != nil {
			fl.ResellerPrices = &rprices
		}
		p, err := ps.Create(f.ctx, f.boss, code, fl)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	zeta := mk("zeta", "Zeta", true, []plans.Price{{Currency: "BDT", AmountMinor: 1000}}, nil)
	alpha := mk("alpha", "Alpha", true, []plans.Price{{Currency: "BDT", AmountMinor: 3000}},
		[]plans.ResellerPrice{{Currency: "BDT", WholesaleMinor: 2000}})
	private := mk("private", "Private", false, []plans.Price{{Currency: "BDT", AmountMinor: 1000}},
		[]plans.ResellerPrice{{Currency: "BDT", WholesaleMinor: 900}})
	mk("hidden", "Hidden", false, []plans.Price{{Currency: "BDT", AmountMinor: 1000}}, nil)
	mk("usd", "Usd", true, []plans.Price{{Currency: "USD", AmountMinor: 1000}}, nil)
	gone := mk("gone", "Gone", true, []plans.Price{{Currency: "BDT", AmountMinor: 1000}}, []plans.ResellerPrice{{Currency: "BDT", WholesaleMinor: 1}})
	if _, err := ps.Update(f.ctx, f.boss, gone.ID, plans.Fields{Status: ptr(plans.StatusArchived)}); err != nil {
		t.Fatal(err)
	}
	// A reseller's own prices never show.
	r, _ := f.newReseller(0)
	if _, err := svc.SetPlan(f.ctx, f.boss, r.ID, zeta.ID, 1, nil); err != nil {
		t.Fatal(err)
	}

	support := f.staff(admin.RoleSupport)
	list, err := svc.DefaultPlans(f.ctx, support, "BDT")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range list {
		got = append(got, p.PlanName+":"+p.PriceSource)
	}
	// By name; a private plan only with a default reseller price.
	if strings.Join(got, ",") != "Alpha:default,Private:default,Zeta:retail" {
		t.Fatalf("default plans %v", got)
	}
	if p := findPlan(list, zeta.ID); p.WholesaleMinor != 1000 || *p.RetailMinor != 1000 || p.Custom {
		t.Fatalf("zeta %+v", p)
	}
	if p := findPlan(list, alpha.ID); p.WholesaleMinor != 2000 || p.RetailMinor != nil || *p.DefaultWholesaleMinor != 2000 {
		t.Fatalf("alpha %+v", p)
	}
	if p := findPlan(list, private.ID); p.WholesaleMinor != 900 {
		t.Fatalf("private %+v", p)
	}
	if list, err := svc.DefaultPlans(f.ctx, support, "EUR"); err != nil || len(list) != 0 {
		t.Fatalf("no EUR plans: %v %v", list, err)
	}
	var ve *users.ValidationError
	for _, c := range []string{"", "bdt", "BDTX"} {
		if _, err := svc.DefaultPlans(f.ctx, support, c); !errors.As(err, &ve) || ve.Fields[0].Field != "currency" {
			t.Fatalf("currency %q: %v", c, err)
		}
	}
	if _, err := svc.DefaultPlans(f.ctx, &authctx.Principal{UserID: f.user()}, "BDT"); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("without resellers:read: %v", err)
	}
}

// failingRoles fails to grant the reseller role, after everything before
// it in the transaction has been written.
type failingRoles struct{}

var errInjected = errors.New("injected failure")

func (failingRoles) GrantRole(ctx context.Context, db database.DBTX, userID uuid.UUID, role string, by *uuid.UUID) error {
	if role == "reseller" {
		return errInjected
	}
	return admin.Repository{}.GrantRole(ctx, db, userID, role, by)
}

func fieldNames(err error) string {
	var ve *users.ValidationError
	if !errors.As(err, &ve) {
		return "not a validation error: " + errFmt(err)
	}
	var out []string
	for _, f := range ve.Fields {
		out = append(out, f.Field)
	}
	return strings.Join(out, ",")
}

func errFmt(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

func TestCreateResellerInOneStep(t *testing.T) {
	f := newFixture(t)
	const password = "handed over passphrase"
	writer := &authctx.Principal{UserID: f.user(), Permissions: []authctx.Permission{reseller.PermWrite, reseller.PermRead}}
	creator := &authctx.Principal{UserID: f.user(), Permissions: []authctx.Permission{reseller.PermWrite, reseller.PermRead, "users:create"}}
	support := f.staff(admin.RoleSupport)
	nothing := func(email string) {
		t.Helper()
		if n := f.count(`SELECT count(*) FROM users WHERE email = $1`, strings.ToLower(email)); n != 0 {
			t.Fatalf("account %s created", email)
		}
	}
	resellers := func() int { return f.count(`SELECT count(*) FROM resellers`) }
	before := resellers()
	acct := func(email string) *reseller.NewAccount {
		return &reseller.NewAccount{Email: email, Password: password, Name: "Karim"}
	}

	// Permissions: resellers:write, and users:create for a new account.
	if _, err := f.svc.CreateReseller(f.ctx, support, reseller.NewReseller{UserID: f.user(), Name: "X", Currency: "BDT"}); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("without resellers:write: %v", err)
	}
	if _, err := f.svc.CreateReseller(f.ctx, writer, reseller.NewReseller{Account: acct("new@example.com"), Name: "X", Currency: "BDT"}); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("new account without users:create: %v", err)
	}
	nothing("new@example.com")

	// Validation: exactly one of user_id and account; everything is checked
	// before anything is created.
	for want, n := range map[string]reseller.NewReseller{
		"user_id":              {UserID: f.user(), Account: acct("both@example.com"), Name: "X", Currency: "BDT"},
		"user_id,currency":     {Name: "X", Currency: "taka"},
		"name":                 {Account: acct("name@example.com"), Name: " ", Currency: "BDT"},
		"deposit.amount_minor": {Account: acct("zero@example.com"), Name: "X", Currency: "BDT", Deposit: &reseller.Deposit{AmountMinor: 0, Reason: "x"}},
		"deposit.reason":       {Account: acct("why@example.com"), Name: "X", Currency: "BDT", Deposit: &reseller.Deposit{AmountMinor: 5, Reason: " "}},
		"account.email":        {Account: acct("not an address"), Name: "X", Currency: "BDT"},
		"account.name":         {Account: &reseller.NewAccount{Email: "dn@example.com", Password: password, Name: strings.Repeat("n", 200)}, Name: "X", Currency: "BDT"},
		"account.password":     {Account: &reseller.NewAccount{Email: "pw@example.com", Password: "short"}, Name: "X", Currency: "BDT"},
	} {
		if _, err := f.svc.CreateReseller(f.ctx, creator, n); fieldNames(err) != want {
			t.Fatalf("%s: %v", want, err)
		}
		if n.Account != nil {
			nothing(n.Account.Email)
		}
	}
	if _, err := f.svc.CreateReseller(f.ctx, creator, reseller.NewReseller{UserID: f.user(), Name: "X", Currency: "BDT",
		Deposit: &reseller.Deposit{AmountMinor: reseller.MaxBalance + 1, Reason: "x"}}); fieldNames(err) != "deposit.amount_minor" {
		t.Fatalf("deposit above the maximum: %v", err)
	}

	// A taken address: 409 (users.ErrEmailTaken), nothing created.
	taken, err := users.GetByID(f.ctx, f.pool, f.user())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateReseller(f.ctx, creator, reseller.NewReseller{Account: acct(strings.ToUpper(taken.Email)), Name: "X", Currency: "BDT",
		Deposit: &reseller.Deposit{AmountMinor: 500, Reason: "x"}}); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("taken address: %v", err)
	}
	if resellers() != before {
		t.Fatal("a refused creation left a reseller")
	}
	// A reseller's customer cannot become a reseller; the deposit goes too.
	_, owner := f.newReseller(0)
	custID := f.activeCustomer(owner)
	before = resellers()
	if _, err := f.svc.CreateReseller(f.ctx, creator, reseller.NewReseller{UserID: custID, Name: "X", Currency: "BDT",
		Deposit: &reseller.Deposit{AmountMinor: 500, Reason: "x"}}); !errors.Is(err, reseller.ErrInvalidState) {
		t.Fatalf("customer: %v", err)
	}
	if resellers() != before || f.count(`SELECT count(*) FROM reseller_transactions WHERE description = 'Wallet credit: x'`) != 0 {
		t.Fatal("a failed creation left a reseller or a credit")
	}

	// A failure late in the transaction undoes the new account too.
	rbac := admin.Repository{}
	broken := reseller.NewService(f.pool, f.subs, f.cards, users.NewService(f.pool, rbac, auth.Repository{}, rbac), inviter{}, failingRoles{},
		f.lim, logger.Discard())
	if _, err := broken.CreateReseller(f.ctx, creator, reseller.NewReseller{Account: acct("rollback@example.com"), Name: "X", Currency: "BDT",
		Deposit: &reseller.Deposit{AmountMinor: 500, Reason: "rollback"}}); !errors.Is(err, errInjected) {
		t.Fatalf("injected failure: %v", err)
	}
	nothing("rollback@example.com")
	if resellers() != before || f.count(`SELECT count(*) FROM audit_logs WHERE actor_id = $1 AND action LIKE 'admin.%'`, creator.UserID) != 0 {
		t.Fatal("the failed creation left rows behind")
	}

	// A new account with a deposit.
	r, err := f.svc.CreateReseller(f.ctx, creator, reseller.NewReseller{Account: &reseller.NewAccount{Email: " New.Shop@Example.com ",
		Password: password, Name: " Karim "}, Name: " New shop ", Currency: "BDT", Deposit: &reseller.Deposit{AmountMinor: 5000, Reason: " bKash TX42 "}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Email != "new.shop@example.com" || r.Name != "New shop" || r.BalanceMinor != 5000 || r.Status != reseller.StatusActive || r.Currency != "BDT" {
		t.Fatalf("created %+v", r)
	}
	u, err := users.GetByID(f.ctx, f.pool, r.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if u.Status != users.StatusActive || u.EmailVerifiedAt == nil || u.Profile.DisplayName == nil || *u.Profile.DisplayName != "Karim" {
		t.Fatalf("account %+v", u)
	}
	if n := f.count(`SELECT count(*) FROM user_roles ur JOIN roles ro ON ro.id = ur.role_id WHERE ur.user_id = $1 AND ro.name IN ('customer', 'reseller')`,
		r.UserID); n != 2 {
		t.Fatalf("%d roles", n)
	}
	if n := f.count(`SELECT count(*) FROM reseller_transactions WHERE reseller_id = $1 AND kind = 'credit' AND amount_minor = 5000
		AND balance_after = 5000 AND description = 'Wallet credit: bKash TX42' AND actor_id = $2`, r.ID, creator.UserID); n != 1 {
		t.Fatalf("%d credit rows", n)
	}
	audits := map[string]struct {
		cond   string
		target string
	}{
		"admin.user_created":     {`target_type = 'user' AND metadata->>'method' = 'password'`, r.UserID.String()},
		"admin.reseller_created": {`target_type = 'reseller' AND metadata->>'new_account' = 'true' AND metadata->>'user_id' = '` + r.UserID.String() + `'`, r.ID.String()},
		"admin.reseller_wallet_credit": {`target_type = 'reseller' AND metadata->>'amount_minor' = '5000' AND metadata->>'balance_after' = '5000'
			AND metadata->>'reason' = 'bKash TX42'`, r.ID.String()},
	}
	for action, a := range audits {
		if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = $1 AND target_id = $2 AND actor_id = $3 AND `+a.cond, action, a.target,
			creator.UserID); n != 1 {
			t.Fatalf("%s audited %d times", action, n)
		}
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE actor_id = $1 AND metadata::text LIKE '%passphrase%'`, creator.UserID); n != 0 {
		t.Fatal("the password reached the audit log")
	}
	// The new reseller can sell at once, without two-factor authentication.
	if me, err := f.svc.Me(f.ctx, &authctx.Principal{UserID: r.UserID}); err != nil || me.BalanceMinor != 5000 || me.Email != r.Email {
		t.Fatalf("me %+v %v", me, err)
	}

	// An existing account, without a deposit.
	existing := f.user()
	r2, err := f.svc.CreateReseller(f.ctx, writer, reseller.NewReseller{UserID: existing, Name: "Old shop", Currency: "USD"})
	if err != nil || r2.BalanceMinor != 0 || r2.UserID != existing || r2.Email == "" {
		t.Fatalf("existing account: %+v %v", r2, err)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.reseller_created' AND target_id = $1 AND metadata->>'new_account' = 'false'`,
		r2.ID.String()); n != 1 {
		t.Fatal("new_account not false")
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.user_created' AND target_id = $1`, existing.String()); n != 0 {
		t.Fatal("an existing account audited as created")
	}
	if n := f.count(`SELECT count(*) FROM reseller_transactions WHERE reseller_id = $1`, r2.ID); n != 0 {
		t.Fatal("a ledger row without a deposit")
	}
	if _, err := f.svc.CreateReseller(f.ctx, creator, reseller.NewReseller{UserID: existing, Name: "Again", Currency: "USD"}); !errors.Is(err, reseller.ErrExists) {
		t.Fatalf("twice: %v", err)
	}
	if _, err := f.svc.CreateReseller(f.ctx, creator, reseller.NewReseller{UserID: creator.UserID, Name: "Me", Currency: "USD"}); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("self: %v", err)
	}
	f.reconciled()
}

func TestAdminListFiltersAndPaging(t *testing.T) {
	f := newFixture(t)
	support := f.staff(admin.RoleSupport)
	mk := func(name, currency string, balance int64) *reseller.Reseller {
		t.Helper()
		r, err := f.svc.Create(f.ctx, f.boss, f.user(), name, currency)
		if err != nil {
			t.Fatal(err)
		}
		if balance > 0 {
			if _, err := f.svc.Credit(f.ctx, f.boss, r.ID, balance, "prepaid"); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	alpha := mk("Alpha Telecom", "BDT", 500)
	mk("beta net", "BDT", 0)
	pct := mk("50% Off Shop", "BDT", 100)
	under := mk("Under_Score", "USD", 0)
	gamma := mk("Gamma", "BDT", 500)
	mk("delta", "BDT", 20)
	mk("Epsilon", "BDT", 0)
	if _, err := f.svc.SetStatus(f.ctx, f.boss, gamma.ID, true, "unpaid"); err != nil {
		t.Fatal(err)
	}
	// names lists the names in sorted order (the database's collation
	// decides the listing's order; paging is checked against it below).
	names := func(list []*reseller.Reseller) string {
		var out []string
		for _, r := range list {
			out = append(out, r.Name)
		}
		sort.Strings(out)
		return strings.Join(out, "|")
	}
	list := func(fl reseller.ListFilter) []*reseller.Reseller {
		t.Helper()
		out, _, err := f.svc.AdminList(f.ctx, support, fl)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Search: the name or the account's address, any case, wildcards
	// literal.
	for q, want := range map[string]string{
		"ALPHA":   "Alpha Telecom",
		"%":       "50% Off Shop",
		"50%":     "50% Off Shop",
		"_":       "Under_Score",
		"r_s":     "Under_Score",
		"%o%":     "",
		`\`:       "",
		"  beta ": "beta net",
	} {
		if got := names(list(reseller.ListFilter{Query: q})); got != want {
			t.Fatalf("q %q: %q, want %q", q, got, want)
		}
	}
	if got := list(reseller.ListFilter{Query: strings.ToUpper(pct.Email[:12])}); len(got) != 1 || got[0].ID != pct.ID || got[0].Email != pct.Email {
		t.Fatalf("by e-mail: %v", names(got))
	}
	// The other filters, combined.
	if got := names(list(reseller.ListFilter{Status: reseller.StatusSuspended})); got != "Gamma" {
		t.Fatalf("suspended: %q", got)
	}
	if got := names(list(reseller.ListFilter{ZeroBalance: true})); got != "Epsilon|Under_Score|beta net" {
		t.Fatalf("zero balance: %q", got)
	}
	if got := names(list(reseller.ListFilter{ZeroBalance: true, Currency: "BDT", Status: reseller.StatusActive})); got != "Epsilon|beta net" {
		t.Fatalf("combined: %q", got)
	}
	if got := names(list(reseller.ListFilter{Currency: "USD"})); got != "Under_Score" || under.Currency != "USD" {
		t.Fatalf("currency: %q", got)
	}

	// Every sort pages through every reseller exactly once, in the
	// database's order.
	for sortBy, order := range map[string]string{
		reseller.SortName:    "name, id",
		reseller.SortBalance: "balance_minor, id",
		reseller.SortNewest:  "created_at DESC, id DESC",
		"":                   "name, id",
	} {
		var want []uuid.UUID
		rows, err := f.pool.Query(f.ctx, `SELECT id FROM resellers ORDER BY `+order)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			want = append(want, id)
		}
		rows.Close()
		var got []uuid.UUID
		var after *reseller.ListCursor
		for pages := 0; ; pages++ {
			if pages > len(want) {
				t.Fatalf("%s: paging does not end", sortBy)
			}
			page, next, err := f.svc.AdminList(f.ctx, support, reseller.ListFilter{Sort: sortBy, Limit: 2, After: after})
			if err != nil {
				t.Fatal(err)
			}
			if len(page) > 2 || (next != nil && len(page) != 2) {
				t.Fatalf("%s: page of %d", sortBy, len(page))
			}
			for _, r := range page {
				got = append(got, r.ID)
			}
			if next == nil {
				break
			}
			after = next
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d of %d", sortBy, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: position %d differs", sortBy, i)
			}
		}
	}
	// A page that ends exactly at the last reseller has no next cursor.
	all := list(reseller.ListFilter{})
	if _, next, _ := f.svc.AdminList(f.ctx, support, reseller.ListFilter{Limit: len(all)}); next != nil {
		t.Fatal("a cursor after the last page")
	}
	// Ties on the sort key are broken by ID (two balances of 500, three of 0).
	bal := list(reseller.ListFilter{Sort: reseller.SortBalance})
	if !sort.SliceIsSorted(bal, func(i, j int) bool {
		return bal[i].BalanceMinor < bal[j].BalanceMinor || (bal[i].BalanceMinor == bal[j].BalanceMinor && bal[i].ID.String() < bal[j].ID.String())
	}) || bal[len(bal)-1].BalanceMinor != 500 || bal[0].BalanceMinor != 0 {
		t.Fatalf("balance order %s", names(bal))
	}
	// The newest first.
	if nw := list(reseller.ListFilter{Sort: reseller.SortNewest}); nw[0].ID == alpha.ID || nw[len(nw)-1].ID != alpha.ID {
		t.Fatal("newest order")
	}

	// Invalid filters and foreign cursors.
	_, next, _ := f.svc.AdminList(f.ctx, support, reseller.ListFilter{Limit: 1})
	for want, fl := range map[string]reseller.ListFilter{
		"status":   {Status: "deleted"},
		"currency": {Currency: "bdt"},
		"sort":     {Sort: "oldest"},
		"q":        {Query: strings.Repeat("x", 101)},
		"cursor":   {Sort: reseller.SortBalance, After: next},
	} {
		if _, _, err := f.svc.AdminList(f.ctx, support, fl); fieldNames(err) != want {
			t.Fatalf("%s: %v", want, err)
		}
	}
	if _, _, err := f.svc.AdminList(f.ctx, support, reseller.ListFilter{After: &reseller.ListCursor{Sort: reseller.SortName, ID: uuid.New()}}); fieldNames(err) != "cursor" {
		t.Fatalf("cursor without its key: %v", err)
	}
	if _, _, err := f.svc.AdminList(f.ctx, &authctx.Principal{UserID: f.user()}, reseller.ListFilter{}); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("without resellers:read: %v", err)
	}
}

func TestAdminSummary(t *testing.T) {
	f := newFixture(t)
	support := f.staff(admin.RoleSupport)
	if s, err := f.svc.AdminSummary(f.ctx, support); err != nil || *s != (reseller.Summary{}) {
		t.Fatalf("empty: %+v %v", s, err)
	}
	a, _ := f.newReseller(100)
	f.newReseller(0)
	f.newReseller(0)
	c, _ := f.newReseller(50)
	for _, r := range []*reseller.Reseller{a, c} {
		if _, err := f.svc.SetStatus(f.ctx, f.boss, r.ID, true, "check"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.Adjust(f.ctx, f.boss, c.ID, -50, "refund"); err != nil {
		t.Fatal(err)
	}
	s, err := f.svc.AdminSummary(f.ctx, support)
	if err != nil || *s != (reseller.Summary{Total: 4, Active: 2, Suspended: 2, ZeroBalance: 3}) {
		t.Fatalf("summary %+v %v", s, err)
	}
	if _, err := f.svc.AdminSummary(f.ctx, &authctx.Principal{UserID: f.user()}); !errors.Is(err, reseller.ErrForbidden) {
		t.Fatalf("without resellers:read: %v", err)
	}
}
