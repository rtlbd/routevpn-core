package vpn

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
)

// countingLimiter enforces each rule's limit per rule and key in memory,
// like the Valkey limiter, and answers Retry-After by rule.
type countingLimiter struct {
	mu    sync.Mutex
	hits  map[string]int64
	retry map[string]time.Duration
	err   error
}

func (l *countingLimiter) Hit(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return ratelimit.Decision{Limit: r.Limit}, l.err
	}
	if l.hits == nil {
		l.hits = map[string]int64{}
	}
	k := r.Name + "|" + key
	l.hits[k]++
	n := l.hits[k]
	d := ratelimit.Decision{Allowed: n <= r.Limit, Count: n, Limit: r.Limit}
	if !d.Allowed {
		d.RetryAfter = l.retry[r.Name]
	}
	return d, nil
}

func (l *countingLimiter) count(r ratelimit.Rule, key string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hits[r.Name+"|"+key]
}

func TestConnectLimitValues(t *testing.T) {
	// No device may get more than the whole account had before (60 an
	// hour), and the account stays bounded.
	if ruleConnectDevice.Limit != 60 || ruleConnectDevice.Window != time.Hour || ruleConnectDevice.FailOpen {
		t.Errorf("device rule %+v", ruleConnectDevice)
	}
	if ruleConnectUser.Limit < ruleConnectDevice.Limit || ruleConnectUser.Limit > 4*ruleConnectDevice.Limit ||
		ruleConnectUser.Window != time.Hour || ruleConnectUser.FailOpen {
		t.Errorf("account rule %+v", ruleConnectUser)
	}
	if ruleConnectDevice.Name == ruleConnectUser.Name {
		t.Error("the device and account rules must not share a counter")
	}
}

func TestConnectLimitIsPerDevice(t *testing.T) {
	ctx := context.Background()
	lim := &countingLimiter{retry: map[string]time.Duration{ruleConnectDevice.Name: 17 * time.Minute}}
	s := &Service{limiter: lim}
	user, phone, laptop := uuid.New(), uuid.New(), uuid.New()

	for i := range ruleConnectDevice.Limit {
		if err := s.enforceConnectLimits(ctx, user, phone); err != nil {
			t.Fatalf("phone call %d: %v", i+1, err)
		}
	}
	err := s.enforceConnectLimits(ctx, user, phone)
	var rl *ratelimit.ExceededError
	if !errors.As(err, &rl) || rl.RetryAfter != 17*time.Minute {
		t.Fatalf("phone over its limit: %v, want ExceededError with the device rule's Retry-After", err)
	}
	// The refused call did not use the account's allowance.
	if n := lim.count(ruleConnectUser, user.String()); n != ruleConnectDevice.Limit {
		t.Fatalf("account counter %d after a refused device call, want %d", n, ruleConnectDevice.Limit)
	}
	// Another device of the same account has its own allowance.
	if err := s.enforceConnectLimits(ctx, user, laptop); err != nil {
		t.Fatalf("second device: %v", err)
	}
	// The same device ID under another account is a different key: one
	// account cannot use up another's allowance.
	if err := s.enforceConnectLimits(ctx, uuid.New(), phone); err != nil {
		t.Fatalf("same device ID, other account: %v", err)
	}
}

func TestConnectLimitHasAnAccountCeiling(t *testing.T) {
	ctx := context.Background()
	lim := &countingLimiter{retry: map[string]time.Duration{ruleConnectUser.Name: 42 * time.Minute}}
	s := &Service{limiter: lim}
	user := uuid.New()
	devicesNeeded := (ruleConnectUser.Limit + ruleConnectDevice.Limit - 1) / ruleConnectDevice.Limit
	var allowed int64
	var limited error
	for range devicesNeeded + 1 {
		dev := uuid.New()
		for range ruleConnectDevice.Limit {
			if err := s.enforceConnectLimits(ctx, user, dev); err != nil {
				limited = err
				break
			}
			allowed++
		}
		if limited != nil {
			break
		}
	}
	if allowed != ruleConnectUser.Limit {
		t.Fatalf("an account got %d connects across devices, want the ceiling %d", allowed, ruleConnectUser.Limit)
	}
	var rl *ratelimit.ExceededError
	if !errors.As(limited, &rl) || rl.RetryAfter != 42*time.Minute {
		t.Fatalf("over the ceiling: %v, want ExceededError with the account rule's Retry-After", limited)
	}
	// Made-up device IDs do not get past the ceiling.
	if err := s.enforceConnectLimits(ctx, user, uuid.New()); !errors.As(err, &rl) {
		t.Fatalf("new device ID over the ceiling: %v", err)
	}
	// Other accounts are not affected.
	if err := s.enforceConnectLimits(ctx, uuid.New(), uuid.New()); err != nil {
		t.Fatalf("other account: %v", err)
	}
}

func TestConnectLimitFailsClosed(t *testing.T) {
	down := fmt.Errorf("%w: connection refused", ratelimit.ErrUnavailable)
	s := &Service{limiter: &countingLimiter{err: down}}
	if err := s.enforceConnectLimits(context.Background(), uuid.New(), uuid.New()); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("limiter down: %v, want ErrUnavailable", err)
	}
}

func TestConnectIsLimitedBeforeTheDatabase(t *testing.T) {
	// Connect checks the limits before it opens a transaction (the service
	// has no pool here: reaching the database would panic).
	user, dev := uuid.New(), uuid.New()
	lim := &countingLimiter{hits: map[string]int64{ruleConnectDevice.Name + "|" + user.String() + ":" + dev.String(): ruleConnectDevice.Limit}}
	s := &Service{limiter: lim}
	_, _, err := s.Connect(context.Background(), &authctx.Principal{UserID: user}, dev, "")
	var rl *ratelimit.ExceededError
	if !errors.As(err, &rl) {
		t.Fatalf("Connect over the device limit: %v", err)
	}
}
