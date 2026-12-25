package subscriptions

import (
	"math"
	"testing"
	"time"
)

func TestDaysUntil(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]int{-time.Hour: 0, 0: 0, 1: 1, day: 1, day + 1: 2, 30 * day: 30} {
		if got := DaysUntil(now, now.Add(d)); got != want {
			t.Errorf("%s: %d, want %d", d, got, want)
		}
	}
}

func TestChangedData(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	for _, tc := range []struct {
		name string
		left *int64
		to   dataPlan
		from dataPlan
		want *int64
	}{
		{"the difference for the days left", n(1), dataPlan{n(500), 30, 18, 0}, dataPlan{n(100), 30, 18, 0}, n(241)},
		{"on top of what is left", n(60), dataPlan{n(500), 30, 18, 0}, dataPlan{n(100), 30, 18, 0}, n(300)},
		{"a term after this one", n(1), dataPlan{n(500), 30, 18, 1}, dataPlan{n(100), 30, 18, 1}, n(241)},
		{"one day", n(1), dataPlan{n(500), 30, 1, 0}, dataPlan{n(100), 30, 1, 0}, n(14)},
		{"to a longer plan", n(1), dataPlan{n(3650), 365, 10, 0}, dataPlan{n(100), 30, 10, 0}, n(67)},
		{"to a shorter plan", n(1), dataPlan{n(500), 30, 200, 0}, dataPlan{n(1200), 365, 200, 0}, n(2676)},
		{"a day more than the term", n(1), dataPlan{n(500), 30, 31, 0}, dataPlan{n(100), 30, 30, 1}, n(417)},
		{"not less than without the change", n(1), dataPlan{n(500), 30, 2, 0}, dataPlan{n(100), 30, 1, 1}, n(101)},
		{"less data than before", n(60), dataPlan{n(50), 30, 18, 1}, dataPlan{n(100), 30, 18, 1}, n(110)},
		{"to unlimited", n(60), dataPlan{nil, 30, 18, 0}, dataPlan{n(100), 30, 18, 0}, nil},
		{"from unlimited", nil, dataPlan{n(500), 30, 18, 0}, dataPlan{nil, 30, 18, 0}, n(300)},
		{"never nothing", nil, dataPlan{n(1), 30, 1, 0}, dataPlan{nil, 30, 1, 0}, n(1)},
		{"no overflow", n(math.MaxInt64), dataPlan{n(math.MaxInt64), 1, 3660, 0}, dataPlan{n(1), 3660, 1, 0}, n(math.MaxInt64)},
	} {
		got := changedData(tc.left, tc.to, tc.from)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: %v, want %v", tc.name, deref(got), deref(tc.want))
		}
	}
	if got := MoreData(1, 1, 1, math.MaxInt64, 1, 3660); got != -math.MaxInt64 {
		t.Errorf("far less: %d", got)
	}
}

func deref(v *int64) any {
	if v == nil {
		return "unlimited"
	}
	return *v
}
