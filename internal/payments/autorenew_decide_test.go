package payments

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

// TestDecide: every status of an automatic renewal, their precedence, and
// what is filled in for each.
func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	planID, otherID, subID := uuid.New(), uuid.New(), uuid.New()
	// A customer who agreed to 300.00 for 30 days, with the money, ten days
	// before the end.
	ready := func() *renewalFacts {
		return &renewalFacts{active: true, now: now, balance: 30_000, price: 30_000,
			agreed: &agreement{enabled: true, subID: subID, planID: planID, minor: 30_000, currency: "BDT", days: 30},
			sub: &subscriptions.Subscription{ID: subID, PlanID: planID, PlanName: "Monthly", Status: subscriptions.StatusActive, DurationDays: 30,
				EndsAt: now.Add(240 * time.Hour)},
			plan: &plans.Plan{ID: planID, Status: plans.StatusActive, Public: true, DurationDays: 30}}
	}
	ptr := func(v int64) *int64 { return &v }
	const name, fields, date = 1, 2, 4 // what is filled in
	for _, tc := range []struct {
		name    string
		change  func(f *renewalFacts)
		enabled bool
		status  string
		filled  int
		agreed  *int64
		missing int64
	}{
		{"ready", func(*renewalFacts) {}, true, AutoRenewScheduled, name | fields | date, ptr(30_000), 0},
		{"due now", func(f *renewalFacts) { f.sub.EndsAt = now.Add(time.Second) }, true, AutoRenewScheduled, name | fields | date, ptr(30_000), 0},
		{"cheaper", func(f *renewalFacts) { f.price = 20_000 }, true, AutoRenewScheduled, name | fields | date, ptr(30_000), 0},
		{"longer term", func(f *renewalFacts) { f.plan.DurationDays = 31 }, true, AutoRenewScheduled, name | fields | date, ptr(30_000), 0},
		{"no money", func(f *renewalFacts) { f.balance = 0 }, true, AutoRenewNeedsMoney, name | fields | date, ptr(30_000), 30_000},
		{"one paisa short", func(f *renewalFacts) { f.balance = 29_999 }, true, AutoRenewNeedsMoney, name | fields | date, ptr(30_000), 1},
		{"dearer", func(f *renewalFacts) { f.price = 30_001 }, true, AutoRenewNeedsAgreement, name | fields | date, ptr(30_000), 1},
		{"dearer, with the money", func(f *renewalFacts) { f.price, f.balance = 30_001, 50_000 }, true, AutoRenewNeedsAgreement, name | fields | date, ptr(30_000), 0},
		{"shorter term", func(f *renewalFacts) { f.plan.DurationDays = 29 }, true, AutoRenewNeedsAgreement, name | fields | date, ptr(30_000), 0},
		{"another plan", func(f *renewalFacts) { f.agreed.planID = otherID }, true, AutoRenewNeedsAgreement, name | fields | date, nil, 0},
		{"another currency", func(f *renewalFacts) { f.agreed.currency = "USD" }, true, AutoRenewNeedsAgreement, name | fields | date, nil, 0},
		{"off", func(f *renewalFacts) { f.agreed.enabled = false }, false, AutoRenewOff, name | fields | date, ptr(30_000), 0},
		{"off, no money, dearer", func(f *renewalFacts) { f.agreed.enabled, f.balance, f.price = false, 0, 40_000 }, false, AutoRenewOff, name | fields | date, ptr(30_000), 40_000},
		{"on for the subscription before", func(f *renewalFacts) { f.agreed.subID = otherID }, false, AutoRenewOff, name | fields | date, nil, 0},
		{"never on", func(f *renewalFacts) { f.agreed = nil }, false, AutoRenewOff, name | fields | date, nil, 0},
		{"no subscription", func(f *renewalFacts) { f.sub, f.plan, f.price = nil, nil, 0 }, false, AutoRenewUnavailable, 0, nil, 0},
		{"suspended", func(f *renewalFacts) { f.sub.Status = subscriptions.StatusSuspended }, true, AutoRenewUnavailable, name | fields, ptr(30_000), 0},
		{"suspended and off", func(f *renewalFacts) { f.sub.Status, f.agreed.enabled = subscriptions.StatusSuspended, false }, false, AutoRenewUnavailable, name | fields, ptr(30_000), 0},
		{"ends with its period", func(f *renewalFacts) { f.sub.CancelAtPeriodEnd = true }, true, AutoRenewUnavailable, name | fields, ptr(30_000), 0},
		{"over at this moment", func(f *renewalFacts) { f.sub.EndsAt = now }, true, AutoRenewUnavailable, name | fields, ptr(30_000), 0},
		{"archived plan", func(f *renewalFacts) { f.plan.Status = plans.StatusArchived }, true, AutoRenewUnavailable, name | fields, ptr(30_000), 0},
		{"hidden plan, no money", func(f *renewalFacts) { f.plan.Public, f.balance = false, 0 }, true, AutoRenewUnavailable, name | fields, ptr(30_000), 30_000},
		{"no price", func(f *renewalFacts) { f.price = 0 }, true, AutoRenewUnavailable, name, nil, 0},
		{"account not active", func(f *renewalFacts) { f.active = false }, true, AutoRenewUnavailable, name | fields, ptr(30_000), 0},
	} {
		f := ready()
		tc.change(f)
		a := f.decide()
		if a.Enabled != tc.enabled || a.Status != tc.status || a.MissingMinor != tc.missing {
			t.Errorf("%s: %+v, want enabled %t, %s, missing %d", tc.name, a, tc.enabled, tc.status, tc.missing)
		}
		if (a.PlanName != nil) != (tc.filled&name != 0) || (a.RenewsAt != nil) != (tc.filled&date != 0) ||
			(a.PlanID != nil) != (tc.filled&fields != 0) || (a.DurationDays != nil) != (a.PlanID != nil) || (a.AmountMinor != nil) != (a.PlanID != nil) {
			t.Errorf("%s: filled in %+v", tc.name, a)
		}
		if (a.AgreedMinor == nil) != (tc.agreed == nil) || (a.AgreedMinor != nil && *a.AgreedMinor != *tc.agreed) {
			t.Errorf("%s: agreed %v", tc.name, a.AgreedMinor)
		}
		if (a.AgreedDays == nil) != (a.AgreedMinor == nil) || (a.AgreedDays != nil && *a.AgreedDays != 30) {
			t.Errorf("%s: agreed days %v, price %v", tc.name, a.AgreedDays, a.AgreedMinor)
		}
		if (a.EndsAt == nil) != (f.sub == nil) || (a.EndsAt != nil && !a.EndsAt.Equal(f.sub.EndsAt)) {
			t.Errorf("%s: ends at %v", tc.name, a.EndsAt)
		}
		if a.PlanID != nil && (*a.PlanID != f.plan.ID || *a.AmountMinor != f.price || *a.DurationDays != f.plan.DurationDays) {
			t.Errorf("%s: %+v", tc.name, a)
		}
	}
	for days, lead := range map[int]time.Duration{1: 6 * time.Hour, 2: 12 * time.Hour, 3: 18 * time.Hour, 4: 24 * time.Hour, 5: 24 * time.Hour, 365: 24 * time.Hour} {
		f := ready()
		f.sub.DurationDays = days // the plan's stays 30: the lead is the current term's
		if at := f.decide().RenewsAt; !at.Equal(f.sub.EndsAt.Add(-lead)) {
			t.Errorf("%d days: renews at %s, want %s before %s", days, at, lead, f.sub.EndsAt)
		}
	}
}
