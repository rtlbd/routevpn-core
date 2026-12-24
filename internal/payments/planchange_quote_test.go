package payments

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

func TestChangeAmount(t *testing.T) {
	for _, tc := range []struct {
		name             string
		price            int64
		term             int
		curPrice         int64
		curTerm, days    int
		want             int64
		tooLargeForMoney bool
	}{
		{"300 to 700 with 18 days left", 70_000, 30, 30_000, 30, 18, 24_000, false},
		{"rounded up to a whole taka", 70_000, 30, 30_000, 30, 1, 1_400, false}, // 13.33
		{"the smallest difference", 30_001, 30, 30_000, 30, 1, 100, false},
		{"a whole term", 70_000, 30, 30_000, 30, 30, 40_000, false},
		{"more than a term", 70_000, 30, 30_000, 30, 60, 80_000, false},
		{"a longer plan, cheaper per day", 80_000, 90, 30_000, 30, 18, 0, false},
		{"a longer plan, dearer per day", 100_000, 90, 30_000, 30, 9, 1_000, false},
		{"the same per day", 90_000, 90, 30_000, 30, 18, 0, false},
		{"cheaper", 30_000, 30, 70_000, 30, 18, 0, false},
		{"from a free plan", 30_000, 30, 0, 30, 15, 15_000, false},
		{"no overflow", maxChangeMinor, 3650, maxChangeMinor - 3650*100, 3650, 3650, 365_000, false},
		{"too large", maxChangeMinor, 1, 0, 1, 2, 0, true},
		{"far too large", maxChangeMinor, 1, 0, 1, math.MaxInt32, 0, true},
	} {
		got, ok := changeAmount(tc.price, tc.term, tc.curPrice, tc.curTerm, tc.days)
		if ok == tc.tooLargeForMoney || got != tc.want {
			t.Errorf("%s: %d %t, want %d", tc.name, got, ok, tc.want)
		}
	}
}

// changing is a customer on 300.00 for 30 days with 17.5 days left, two
// devices and automatic renewal off.
func changing(now time.Time) *changeFacts {
	cur := &plans.Plan{ID: uuid.New(), Name: "Basic", Status: plans.StatusActive, Public: true, DurationDays: 30, DeviceLimit: 5}
	sub := &subscriptions.Subscription{ID: uuid.New(), PlanID: cur.ID, PlanName: "Basic", Status: subscriptions.StatusActive, DurationDays: 30,
		EndsAt: now.Add(420 * time.Hour)}
	return &changeFacts{renewalFacts: &renewalFacts{active: true, now: now, sub: sub, plan: cur, price: 30_000}, curPlan: cur, curPrice: 30_000, devices: 2}
}

func TestQuote(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	other := func(limit int) *plans.Plan {
		return &plans.Plan{ID: uuid.New(), Status: plans.StatusActive, Public: true, DurationDays: 30, DeviceLimit: limit}
	}
	f := changing(now)
	ends := f.sub.EndsAt
	q := f.quote(other(2), 70_000)
	if q == nil || q.Starts != ChangeStartsNow || q.AmountMinor != 24_000 || q.PriceMinor != 70_000 || q.DurationDays != 30 || q.DaysLeft != 18 ||
		!q.EndsAt.Equal(ends) || q.RenewsAt != nil || q.ExcessDevices != 0 || q.Scheduled {
		t.Errorf("dearer: %+v", q)
	}
	if q := f.quote(other(1), 70_000); q == nil || q.ExcessDevices != 1 {
		t.Errorf("dearer for fewer devices: %+v", q)
	}
	cheap := other(1)
	q = f.quote(cheap, 20_000)
	if q == nil || q.Starts != ChangeStartsNextTerm || q.AmountMinor != 0 || q.PriceMinor != 20_000 || !q.RenewsAt.Equal(ends.Add(-time.Hour)) ||
		q.ExcessDevices != 1 || q.Scheduled {
		t.Errorf("cheaper: %+v", q)
	}
	if q := f.quote(other(5), 30_000); q == nil || q.Starts != ChangeStartsNextTerm {
		t.Errorf("the same price: %+v", q)
	}
	f.agreed = &agreement{enabled: true, subID: f.sub.ID, planID: f.sub.PlanID, minor: 30_000, currency: "BDT", days: 30,
		next: nextTerm{planID: cheap.ID, minor: 20_000, days: 30}}
	if q := f.quote(cheap, 20_000); !q.Scheduled {
		t.Errorf("scheduled: %+v", q)
	}
	if q := f.quote(other(5), 70_000); q.Scheduled || !q.RenewsAt.Equal(ends.Add(-24*time.Hour)) {
		t.Errorf("dearer with automatic renewal on: %+v", q)
	}
	f.agreed.enabled = false // on only for the change, which goes
	if q := f.quote(other(5), 70_000); q.RenewsAt != nil {
		t.Errorf("dearer with only a change scheduled: %+v", q)
	}

	archived, hidden := other(5), other(5)
	archived.Status, hidden.Public = plans.StatusArchived, false
	for name, q := range map[string]*PlanChange{"the current plan": f.quote(f.curPlan, 30_000), "an archived plan": f.quote(archived, 70_000),
		"a hidden plan": f.quote(hidden, 70_000), "a free plan": f.quote(other(5), 0)} {
		if q != nil {
			t.Errorf("%s: %+v", name, q)
		}
	}
	f.now = ends.Add(-time.Second)
	if q := f.quote(other(5), 70_000); q.DaysLeft != 1 || q.AmountMinor != 1_400 {
		t.Errorf("in the last second: %+v", q)
	}
}

// TestDecideChange: the automatic renewal when the next term is another plan.
func TestDecideChange(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	ready := func() *renewalFacts {
		f := changing(now).renewalFacts
		f.plan = &plans.Plan{ID: uuid.New(), Name: "Small", Status: plans.StatusActive, Public: true, DurationDays: 30, DeviceLimit: 2}
		f.price, f.balance, f.devices = 20_000, 20_000, 2
		f.agreed = &agreement{subID: f.sub.ID, planID: f.plan.ID, minor: 90_000, currency: "BDT", days: 1,
			next: nextTerm{planID: f.plan.ID, minor: 20_000, days: 30}}
		return f
	}
	for _, tc := range []struct {
		name   string
		change func(f *renewalFacts)
		status string
	}{
		{"ready", func(*renewalFacts) {}, AutoRenewScheduled},
		{"no money", func(f *renewalFacts) { f.balance = 19_999 }, AutoRenewNeedsMoney},
		{"dearer than agreed", func(f *renewalFacts) { f.price = 20_001 }, AutoRenewNeedsAgreement},
		{"shorter than agreed", func(f *renewalFacts) { f.plan.DurationDays = 29 }, AutoRenewNeedsAgreement},
		{"a device too many, no money", func(f *renewalFacts) { f.devices, f.balance = 3, 0 }, AutoRenewNeedsDevices},
		{"archived", func(f *renewalFacts) { f.plan.Status = plans.StatusArchived }, AutoRenewUnavailable},
		{"ends with its period", func(f *renewalFacts) { f.sub.CancelAtPeriodEnd = true }, AutoRenewUnavailable},
		{"suspended", func(f *renewalFacts) { f.sub.Status = subscriptions.StatusSuspended }, AutoRenewUnavailable},
	} {
		f := ready()
		tc.change(f)
		a := f.decide()
		if a.Status != tc.status || !a.Enabled || !a.ChangesPlan || *a.PlanID != f.plan.ID || *a.PlanName != "Small" ||
			*a.AgreedMinor != 20_000 || *a.AgreedDays != 30 || a.ExcessDevices != max(0, f.devices-2) {
			t.Errorf("%s: %+v", tc.name, a)
		}
		if a.RenewsAt != nil && !a.RenewsAt.Equal(f.sub.EndsAt.Add(-time.Hour)) {
			t.Errorf("%s: renews at %s", tc.name, a.RenewsAt)
		}
	}
	f := ready()
	f.agreed.subID = uuid.New() // of the subscription before
	if a := f.decide(); a.Enabled || a.ChangesPlan || a.Status != AutoRenewOff {
		t.Errorf("a change of an ended subscription: %+v", a)
	}
}
