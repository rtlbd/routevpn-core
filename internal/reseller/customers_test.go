package reseller_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func ids(list []*reseller.ListedCustomer) []uuid.UUID {
	out := make([]uuid.UUID, len(list))
	for i, c := range list {
		out[i] = c.UserID
	}
	return out
}

// TestCustomerListing covers the terms, the search, the pages and that a
// reseller finds only its own customers.
func TestCustomerListing(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(10_000)
	_, other := f.newReseller(10_000)

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.pool.Exec(f.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Seven customers added at the same moment (the order then rests on the
	// ID), all sold a term ending in 1, 2, 3 … 40 days or never sold one.
	made := map[string]uuid.UUID{}
	add := func(name string, endsIn time.Duration) uuid.UUID {
		t.Helper()
		id := f.activeCustomer(rp)
		exec(`UPDATE users SET email = $2 WHERE id = $1`, id, name+"@shop.example")
		if endsIn != 0 {
			if _, err := f.svc.SellTerm(f.ctx, rp, id, f.plan.ID); err != nil {
				t.Fatal(err)
			}
			exec(`UPDATE subscriptions SET starts_at = now() - interval '60 days', ends_at = now() + $2::interval WHERE user_id = $1`, id, endsIn)
		}
		made[name] = id
		return id
	}
	const day = 24 * time.Hour
	add("late", 40*day)
	add("third", 6*day)
	add("first", 1*day)
	add("second", 2*day)
	add("never", 0)
	add("100%_real", 0)
	ended := add("ended", 3*day)
	exec(`UPDATE subscriptions SET status = 'expired', ends_at = now() - interval '1 day', ended_at = now() - interval '1 day', end_reason = 'expired' WHERE user_id = $1`, ended)
	gone := add("gone", 0)
	exec(`UPDATE users SET status = 'deleted', deleted_at = now() WHERE id = $1`, gone)
	exec(`UPDATE reseller_customers SET created_at = now() WHERE reseller_id = $1`, r.ID)
	foreign := f.activeCustomer(other)
	exec(`UPDATE users SET email = 'first@other.example' WHERE id = $1`, foreign)

	list := func(p *authctx.Principal, cf reseller.CustomerFilter) []*reseller.ListedCustomer {
		t.Helper()
		var all []*reseller.ListedCustomer
		for page := 0; ; page++ {
			got, next, err := f.svc.Customers(f.ctx, p, cf)
			if err != nil || page > 20 {
				t.Fatalf("%+v page %d: %v", cf, page, err)
			}
			all = append(all, got...)
			if next == nil {
				return all
			}
			if len(got) != cf.Limit {
				t.Fatalf("%+v: a page of %d with a next one", cf, len(got))
			}
			cf.After = next
		}
	}
	same := func(what string, got []uuid.UUID, names ...string) {
		t.Helper()
		want := make([]uuid.UUID, len(names))
		for i, n := range names {
			want[i] = made[n]
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", what, got, want)
		}
	}
	byID := func(names ...string) []string {
		slices.SortFunc(names, func(a, b string) int { return strings.Compare(made[a].String(), made[b].String()) })
		return names
	}
	for _, limit := range []int{0, 1, 2, 3} {
		what := fmt.Sprintf("limit %d", limit)
		if limit == 0 {
			limit = reseller.MaxListed
		}
		same("all, "+what, ids(list(rp, reseller.CustomerFilter{Limit: limit})),
			byID("late", "third", "first", "second", "never", "100%_real", "ended", "gone")...)
		same("any, "+what, ids(list(rp, reseller.CustomerFilter{Term: reseller.TermAny, Limit: limit})),
			byID("late", "third", "first", "second", "never", "100%_real", "ended")...)
		same("ending, "+what, ids(list(rp, reseller.CustomerFilter{Term: reseller.TermEnding, Limit: limit})), "first", "second", "third")
		same("none, "+what, ids(list(rp, reseller.CustomerFilter{Term: reseller.TermNone, Limit: limit})), byID("never", "100%_real", "ended")...)
	}
	// The search takes its text literally, in any case.
	same("search", ids(list(rp, reseller.CustomerFilter{Query: " FIRST@ "})), "first")
	same("search in a term", ids(list(rp, reseller.CustomerFilter{Query: "e", Term: reseller.TermEnding})), "first", "second", "third")
	same("wildcards", ids(list(rp, reseller.CustomerFilter{Query: "%_"})), "100%_real")
	same("another shop's", ids(list(rp, reseller.CustomerFilter{Query: "other.example"})))
	if got := ids(list(other, reseller.CustomerFilter{})); !slices.Equal(got, []uuid.UUID{foreign}) {
		t.Errorf("the other reseller sees %v", got)
	}

	for _, c := range list(rp, reseller.CustomerFilter{}) {
		switch c.UserID {
		case made["first"]:
			if c.Plan == nil || c.Plan.PlanID != f.plan.ID || c.Plan.PlanName != "Monthly" || c.Plan.Status != "active" || c.LastEndedAt != nil {
				t.Errorf("with a plan: %+v %+v", c, c.Plan)
			}
		case ended:
			if c.Plan != nil || c.LastEndedAt == nil {
				t.Errorf("ended: %+v", c)
			}
		case made["never"]:
			if c.Plan != nil || c.LastEndedAt != nil {
				t.Errorf("never had one: %+v", c)
			}
		}
	}

	// Refused: unknown terms, long or odd searches, a cursor of another
	// listing. Not a reseller, or staff without the permission.
	var invalid *users.ValidationError
	_, next, err := f.svc.Customers(f.ctx, rp, reseller.CustomerFilter{Limit: 1})
	if err != nil || next == nil {
		t.Fatal(next, err)
	}
	for _, cf := range []reseller.CustomerFilter{{Term: "soon"}, {Query: string(make([]byte, 101))}, {Query: "a\x00b"},
		{Term: reseller.TermEnding, After: next}, {After: &reseller.CustomerCursor{}}} {
		if _, _, err := f.svc.Customers(f.ctx, rp, cf); !errors.As(err, &invalid) {
			t.Errorf("%+v: %v", cf, err)
		}
	}
	nobody := &authctx.Principal{UserID: f.user()}
	if _, _, err := f.svc.Customers(f.ctx, nobody, reseller.CustomerFilter{}); !errors.Is(err, reseller.ErrNotReseller) {
		t.Errorf("not a reseller: %v", err)
	}
	if _, _, err := f.svc.AdminCustomers(f.ctx, rp, r.ID, reseller.CustomerFilter{}); !errors.Is(err, reseller.ErrForbidden) {
		t.Errorf("a reseller as staff: %v", err)
	}
	support := f.staff(admin.RoleSupport)
	got, _, err := f.svc.AdminCustomers(f.ctx, support, r.ID, reseller.CustomerFilter{Term: reseller.TermEnding})
	if err != nil {
		t.Fatal(err)
	}
	same("staff", ids(got), "first", "second", "third")
	if _, _, err := f.svc.AdminCustomers(f.ctx, support, uuid.New(), reseller.CustomerFilter{}); !errors.Is(err, reseller.ErrNotFound) {
		t.Errorf("unknown reseller: %v", err)
	}

	// The counts are the lengths of the listings.
	b, err := f.svc.Business(f.ctx, rp)
	if err != nil || b.Customers != (reseller.CustomerCounts{Total: 7, Ending: 3, WithoutPlan: 3}) {
		t.Errorf("counts: %+v %v", b, err)
	}
}

// TestBusinessMonths: the sums follow the calendar months of Dhaka, count
// purchases only, and only the reseller's own.
func TestBusinessMonths(t *testing.T) {
	f := newFixture(t)
	r, rp := f.newReseller(100_000)
	o, other := f.newReseller(100_000)

	dhaka, err := time.LoadLocation(reseller.TimeZone)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(dhaka)
	this := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, dhaka)
	last := this.AddDate(0, -1, 0)

	// Rows name a sale and a batch; a third shop's will do.
	_, third := f.newReseller(1000)
	c := f.activeCustomer(third)
	sale, err := f.svc.SellTerm(f.ctx, third, c, f.plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	buy, err := f.svc.BuyCards(f.ctx, third, "Shop", f.plan.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if tx := buy.Transaction; tx.CardBatchName == nil || *tx.CardBatchName != "Shop" || tx.PlanName == nil || tx.CustomerEmail != nil {
		t.Errorf("the batch's row: %+v", tx)
	}
	if b, err := f.svc.Business(f.ctx, third); err != nil || b.Month != (reseller.MonthTotals{PlansMinor: 100, CardsMinor: 200, MarginMinor: 150}) {
		t.Errorf("real purchases: %+v %v", b, err)
	}

	balance := int64(100_000)
	row := func(kind string, amount int64, margin *int64, at time.Time) {
		t.Helper()
		balance += amount
		var retail *int64
		if margin != nil {
			retail = ptr(*margin - amount)
		}
		var sub, customer, batch *uuid.UUID
		if kind == "subscription" {
			sub, customer = sale.Transaction.SubscriptionID, &c
		} else {
			batch = buy.Transaction.CardBatchID
		}
		if _, err := f.pool.Exec(f.ctx, `INSERT INTO reseller_transactions (reseller_id, kind, amount_minor, balance_after, currency, plan_id, quantity,
			unit_wholesale_minor, retail_minor, margin_minor, subscription_id, customer_id, card_batch_id, description, created_at)
			VALUES ($1, $2, $3, $4, 'BDT', $5, 1, $6, $7, $8, $9, $10, $11, 'test', $12)`, r.ID, kind, amount, balance, f.plan.ID, -amount,
			retail, margin, sub, customer, batch, at); err != nil {
			t.Fatal(err)
		}
	}
	row("subscription", -1, ptr(int64(1)), last.Add(-time.Second)) // two months ago
	row("subscription", -10, ptr(int64(5)), last)
	row("card_batch", -200, nil, this.Add(-time.Second))
	row("subscription", -3000, ptr(int64(700)), this)
	row("card_batch", -40000, ptr(int64(9000)), this)

	b, err := f.svc.Business(f.ctx, rp)
	if err != nil {
		t.Fatal(err)
	}
	if b.Currency != "BDT" || b.Month != (reseller.MonthTotals{PlansMinor: 3000, CardsMinor: 40000, MarginMinor: 9700}) || b.Month.SpentMinor() != 43000 ||
		b.LastMonth != (reseller.MonthTotals{PlansMinor: 10, CardsMinor: 200, MarginMinor: 5}) {
		t.Errorf("months: %+v", b)
	}
	if ob, err := f.svc.Business(f.ctx, other); err != nil || *ob != (reseller.Business{Currency: "BDT"}) {
		t.Errorf("the other reseller: %+v %v", ob, err)
	}
	support := f.staff(admin.RoleSupport)
	if sb, err := f.svc.AdminBusiness(f.ctx, support, r.ID); err != nil || *sb != *b {
		t.Errorf("staff: %+v %v", sb, err)
	}
	if _, err := f.svc.AdminBusiness(f.ctx, rp, o.ID); !errors.Is(err, reseller.ErrForbidden) {
		t.Errorf("a reseller as staff: %v", err)
	}
	if _, err := f.svc.AdminBusiness(f.ctx, support, uuid.New()); !errors.Is(err, reseller.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	if _, err := f.svc.Business(f.ctx, &authctx.Principal{UserID: f.user()}); !errors.Is(err, reseller.ErrNotReseller) {
		t.Errorf("not a reseller: %v", err)
	}
	// A suspended reseller still sees its figures.
	if _, err := f.svc.SetStatus(f.ctx, f.boss, r.ID, true, "unpaid"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Business(f.ctx, rp); err != nil {
		t.Errorf("suspended: %v", err)
	}
}

// TestLedgerNames: a row names its plan and customer, in the answer to the
// sale and in the ledger.
func TestLedgerNames(t *testing.T) {
	f := newFixture(t)
	_, rp := f.newReseller(1000)
	c := f.activeCustomer(rp)
	sale, err := f.svc.SellTerm(f.ctx, rp, c, f.plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.Transactions(f.ctx, rp, reseller.TransactionFilter{})
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	for _, tx := range []*reseller.Transaction{sale.Transaction, list[0]} {
		if tx.PlanName == nil || *tx.PlanName != "Monthly" || tx.CustomerEmail == nil || *tx.CustomerID != c || tx.CardBatchName != nil {
			t.Errorf("sale: %+v", tx)
		}
	}
	if tx := list[1]; tx.PlanName != nil || tx.CustomerEmail != nil || tx.CardBatchName != nil {
		t.Errorf("credit: %+v", tx)
	}
}
