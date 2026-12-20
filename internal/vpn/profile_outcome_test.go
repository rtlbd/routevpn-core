package vpn

import (
	"errors"
	"fmt"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
)

// TestProfileOutcome: every outcome of a profile request is counted under
// its label, wrapped errors included, and the labels are pre-initialised.
func TestProfileOutcome(t *testing.T) {
	cases := []struct {
		notModified bool
		err         error
		want        string
	}{
		{false, nil, ProfileOK},
		{true, nil, ProfileNotModified},
		{false, ErrDeviceNotFound, ProfileNotFound},
		{false, fmt.Errorf("x: %w", ErrProfileUnavailable), ProfileUnavailable},
		{false, fmt.Errorf("vpn: profile limit per device: %w", &ratelimit.ExceededError{}), ProfileRateLimited},
		{false, ErrFleetFull, ProfileFleetFull},
		{false, fmt.Errorf("%w: down", ratelimit.ErrUnavailable), ProfileError},
		{false, errors.New("boom"), ProfileError},
	}
	for _, c := range cases {
		if got := profileOutcome(c.notModified, c.err); got != c.want {
			t.Errorf("profileOutcome(%v, %v) = %q, want %q", c.notModified, c.err, got, c.want)
		}
	}
	m := newFleetMetrics()
	for _, o := range profileOutcomes {
		if _, err := m.profiles.GetMetricWithLabelValues(o); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(profileOutcomes); n != 7 {
		t.Fatalf("%d outcomes", n)
	}
}
