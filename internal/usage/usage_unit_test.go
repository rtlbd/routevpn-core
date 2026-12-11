package usage

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

// Byte totals saturate at MaxInt64 instead of wrapping negative.
func TestAddSat(t *testing.T) {
	for _, tc := range []struct{ a, b, want int64 }{
		{0, 0, 0},
		{1, 2, 3},
		{math.MaxInt64, 0, math.MaxInt64},
		{0, math.MaxInt64, math.MaxInt64},
		{math.MaxInt64 - 1, 1, math.MaxInt64},
		{math.MaxInt64 - 1, 2, math.MaxInt64},
		{math.MaxInt64, math.MaxInt64, math.MaxInt64},
		{MaxCounter, MaxCounter, 2 * MaxCounter}, // the bound keeps two counters exact
		{MaxCounter + 1, MaxCounter + 1, math.MaxInt64},
	} {
		if got := addSat(tc.a, tc.b); got != tc.want || got < 0 {
			t.Errorf("addSat(%d, %d) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	// Two maximal counters fit exactly; any larger sum saturates.
	if 2*MaxCounter != math.MaxInt64-1 {
		t.Fatalf("MaxCounter = %d no longer keeps the sum of two counters within int64", int64(MaxCounter))
	}
}

// Ordering of reports: a higher epoch always wins (the counters restarted),
// within an epoch a higher sequence wins; equal is not after (a duplicate).
func TestSampleAfter(t *testing.T) {
	s := func(epoch, seq uint64) Sample { return Sample{Epoch: epoch, Sequence: seq} }
	for _, tc := range []struct {
		a, b Sample
		want bool
	}{
		{s(1, 2), s(1, 1), true},
		{s(1, 1), s(1, 1), false},
		{s(1, 1), s(1, 2), false},
		{s(2, 0), s(1, 1<<40), true}, // a restart beats any old sequence
		{s(1, 1<<40), s(2, 0), false},
		{s(0, 0), s(0, 0), false},
		{s(math.MaxInt64, math.MaxInt64), s(math.MaxInt64, math.MaxInt64-1), true},
	} {
		if got := tc.a.after(tc.b); got != tc.want {
			t.Errorf("%+v.after(%+v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// Guards that run before the database is used (the pool is nil here).
func TestRecordAndAdminGuardsWithoutDatabase(t *testing.T) {
	s, err := NewService(nil, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if n, err := s.Record(ctx, uuid.New(), make([]Sample, MaxBatch+1)); n != 0 || !errors.Is(err, ErrBatchTooLarge) {
		t.Fatalf("oversized: %d %v", n, err)
	}
	for _, p := range []*authctx.Principal{nil, {UserID: uuid.New()}, {UserID: uuid.New(), Permissions: []authctx.Permission{"users:read"}}} {
		if _, err := s.AdminForUser(ctx, p, uuid.New(), time.Now(), time.Now()); !errors.Is(err, ErrForbidden) {
			t.Fatalf("principal %+v: %v", p, err)
		}
	}
}

func TestNewServiceMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	if _, err := NewService(nil, logger.Discard(), reg); err != nil {
		t.Fatal(err)
	}
	if _, err := NewService(nil, logger.Discard(), reg); err == nil {
		t.Fatal("duplicate registration accepted")
	}
}
