package cards

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// budgetLimiter behaves like the Valkey limiter in memory: a counter per
// rule name and key (rules with the same name share it), Hit enforces the
// rule's limit, Exceeded reads without counting.
type budgetLimiter struct {
	mu          sync.Mutex
	hits        map[string]int64
	hitErr      map[string]error // by rule name
	exceededErr error
}

func (l *budgetLimiter) Hit(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.hitErr[r.Name]; err != nil {
		return ratelimit.Decision{Limit: r.Limit}, err
	}
	if l.hits == nil {
		l.hits = map[string]int64{}
	}
	l.hits[r.Name+"|"+key]++
	n := l.hits[r.Name+"|"+key]
	d := ratelimit.Decision{Allowed: n <= r.Limit, Count: n, Limit: r.Limit}
	if !d.Allowed {
		d.RetryAfter = 9 * time.Minute
	}
	return d, nil
}

func (l *budgetLimiter) Exceeded(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.exceededErr != nil {
		return ratelimit.Decision{Limit: r.Limit}, l.exceededErr
	}
	n := l.hits[r.Name+"|"+key]
	d := ratelimit.Decision{Allowed: n < r.Limit, Count: n, Limit: r.Limit}
	if !d.Allowed {
		d.RetryAfter = 9 * time.Minute
	}
	return d, nil
}

func (l *budgetLimiter) get(r ratelimit.Rule, key string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hits[r.Name+"|"+key]
}

func (l *budgetLimiter) set(r ratelimit.Rule, key string, n int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = map[string]int64{}
	}
	l.hits[r.Name+"|"+key] = n
}

// budgetService is a Service for the paths that end before the database:
// it has no pool, so reaching the database would panic.
func budgetService(t *testing.T, lim *budgetLimiter) *Service {
	t.Helper()
	reg := prometheus.NewRegistry()
	s := &Service{limiter: lim, log: logger.Discard(),
		redeemed: prometheus.NewCounter(prometheus.CounterOpts{Name: "redeemed"}),
		rejected: prometheus.NewCounter(prometheus.CounterOpts{Name: "rejected"}),
		events:   prometheus.NewCounterVec(prometheus.CounterOpts{Name: "events"}, []string{"event"}),
		failed:   prometheus.NewCounterVec(prometheus.CounterOpts{Name: "failed"}, []string{"endpoint"}),
		refused:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "refused"}, []string{"endpoint"}),
	}
	reg.MustRegister(s.redeemed, s.rejected, s.events, s.failed, s.refused)
	return s
}

func testDevice(t *testing.T) *devices.Input {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &devices.Input{Name: "Phone", Platform: devices.Platform("android"), AppVersion: "1.0.0",
		PublicKey: base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())}
}

// fromAddress is a request from client address n.
func fromAddress(n int) context.Context {
	ip := netip.AddrFrom4([4]byte{198, 18, byte(n / 250), byte(1 + n%250)})
	return reqctx.WithClientIP(context.Background(), ip)
}

const malformed = "000000000001" // bad check digit: fails before the database

func TestFailureBudgetValues(t *testing.T) {
	a, s := ruleFailedAnonymous, ruleFailedSignedIn
	if a.Name != s.Name || a.Window != s.Window {
		t.Fatal("both thresholds must read the same counter (same name and window)")
	}
	if a.FailOpen || s.FailOpen {
		t.Fatal("the budget must fail closed")
	}
	// Activation is refused first; redemption keeps a wide margin over
	// what refused activations could add.
	if a.Limit >= s.Limit || s.Limit < 2*a.Limit {
		t.Fatalf("thresholds anonymous=%d signed-in=%d", a.Limit, s.Limit)
	}
	// The budget is far above the per-address allowance (one address
	// cannot use it up) and above the RouteVPNCardGuessing burst (100 in
	// 15 minutes), so the alert fires before customers are refused.
	if a.Limit < 10*ruleActivateIP.Limit || a.Limit <= 100 || a.Window != 15*time.Minute {
		t.Fatalf("anonymous budget %+v", a)
	}
}

func TestActivationRefusedWhenTheBudgetIsUsedUp(t *testing.T) {
	lim := &budgetLimiter{}
	s := budgetService(t, lim)
	// Every failure counts, from any address.
	for i := range failedLimitAnonymous {
		if _, err := s.Activate(fromAddress(i), malformed, testDevice(t)); !errors.Is(err, ErrInvalidCard) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if n := lim.get(ruleFailedAnonymous, failedKey); n != failedLimitAnonymous {
		t.Fatalf("budget counter %d, want %d", n, failedLimitAnonymous)
	}
	// Now even a well-formed number from a new address is refused before
	// it is looked up (no pool: a lookup would panic), with Retry-After.
	number, err := newNumber()
	if err != nil {
		t.Fatal(err)
	}
	fresh := fromAddress(failedLimitAnonymous + 1)
	_, err = s.Activate(fresh, number, testDevice(t))
	var rl *ratelimit.ExceededError
	if !errors.As(err, &rl) || rl.RetryAfter != 9*time.Minute {
		t.Fatalf("activation over the budget: %v, want ExceededError with the window's Retry-After", err)
	}
	// A refusal is not a failure, and it does not use the address's allowance.
	if n := lim.get(ruleFailedAnonymous, failedKey); n != failedLimitAnonymous {
		t.Fatalf("a refusal was counted: %d", n)
	}
	ip, _ := reqctx.ClientIP(fresh)
	if n := lim.get(ruleActivateIP, ratelimit.IPKey(ip)); n != 0 {
		t.Fatalf("a refusal used the address allowance: %d", n)
	}
	if v := testutil.ToFloat64(s.failed.WithLabelValues(endpointActivate)); v != failedLimitAnonymous {
		t.Errorf("failed{activate} = %v", v)
	}
	if v := testutil.ToFloat64(s.refused.WithLabelValues(endpointActivate)); v != 1 {
		t.Errorf("refused{activate} = %v", v)
	}
	if v := testutil.ToFloat64(s.rejected); v != failedLimitAnonymous {
		t.Errorf("rejected_total = %v (it still counts every failure)", v)
	}
}

func TestRedemptionContinuesUntilTheSignedInThreshold(t *testing.T) {
	lim := &budgetLimiter{}
	s := budgetService(t, lim)
	lim.set(ruleFailedAnonymous, failedKey, failedLimitAnonymous) // activation is refused
	if _, err := s.Activate(fromAddress(1), malformed, testDevice(t)); !errors.As(err, new(*ratelimit.ExceededError)) {
		t.Fatalf("activation: %v", err)
	}
	// A signed-in account still redeems (here: fails with invalid_card,
	// which counts), under its own limits.
	p := &authctx.Principal{UserID: uuid.New()}
	if _, err := s.Redeem(fromAddress(2), p, malformed); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("redemption while activation is refused: %v", err)
	}
	if n := lim.get(ruleFailedSignedIn, failedKey); n != failedLimitAnonymous+1 {
		t.Fatalf("redemption failure not counted: %d", n)
	}
	// At the signed-in threshold redemption is refused too.
	lim.set(ruleFailedSignedIn, failedKey, failedLimitSignedIn)
	_, err := s.Redeem(fromAddress(3), &authctx.Principal{UserID: uuid.New()}, malformed)
	var rl *ratelimit.ExceededError
	if !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatalf("redemption over the budget: %v", err)
	}
	if v := testutil.ToFloat64(s.refused.WithLabelValues(endpointRedeem)); v != 1 {
		t.Errorf("refused{redeem} = %v", v)
	}
	// The refused account's own allowance was not used.
	if n := lim.get(ruleRedeemUser, p.UserID.String()); n != 1 {
		t.Errorf("per-account counter %d, want 1", n)
	}
}

func TestRedemptionFailuresCountForActivation(t *testing.T) {
	lim := &budgetLimiter{}
	s := budgetService(t, lim)
	// Accounts guessing within their own limits (10 an hour each) use up
	// the activation budget.
	for i := range failedLimitAnonymous {
		p := &authctx.Principal{UserID: uuid.New()}
		if _, err := s.Redeem(fromAddress(i), p, malformed); !errors.Is(err, ErrInvalidCard) {
			t.Fatalf("redemption %d: %v", i+1, err)
		}
	}
	if _, err := s.Activate(fromAddress(9999), malformed, testDevice(t)); !errors.As(err, new(*ratelimit.ExceededError)) {
		t.Fatalf("activation after %d failed redemptions: %v", failedLimitAnonymous, err)
	}
	if v := testutil.ToFloat64(s.failed.WithLabelValues(endpointRedeem)); v != failedLimitAnonymous {
		t.Errorf("failed{redeem} = %v", v)
	}
}

func TestOnlyInvalidCardCounts(t *testing.T) {
	lim := &budgetLimiter{}
	s := budgetService(t, lim)
	// A bad device is refused before the number, and is not a failed
	// card attempt.
	bad := testDevice(t)
	bad.PublicKey = "not a key"
	if _, err := s.Activate(fromAddress(1), malformed, bad); err == nil || errors.Is(err, ErrInvalidCard) {
		t.Fatalf("bad device: %v", err)
	}
	// Per-address refusals are not failed attempts either.
	ctx := fromAddress(2)
	for range ruleActivateIP.Limit {
		_, _ = s.Activate(ctx, malformed, testDevice(t)) // ErrInvalidCard, counted
	}
	if _, err := s.Activate(ctx, malformed, testDevice(t)); !errors.As(err, new(*ratelimit.ExceededError)) {
		t.Fatalf("address limit: %v", err)
	}
	if n := lim.get(ruleFailedAnonymous, failedKey); n != ruleActivateIP.Limit {
		t.Fatalf("budget counter %d, want %d (only invalid_card counts)", n, ruleActivateIP.Limit)
	}
}

func TestFailureBudgetFailsClosed(t *testing.T) {
	down := fmt.Errorf("%w: connection refused", ratelimit.ErrUnavailable)
	s := budgetService(t, &budgetLimiter{exceededErr: down})
	if _, err := s.Activate(fromAddress(1), malformed, testDevice(t)); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("activation without the limiter: %v", err)
	}
	if _, err := s.Redeem(fromAddress(1), &authctx.Principal{UserID: uuid.New()}, malformed); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("redemption without the limiter: %v", err)
	}
}

func TestUncountedFailureStillAnswersInvalidCard(t *testing.T) {
	// The counter cannot be written after the attempt: the attempt was
	// processed, so its answer does not change.
	lim := &budgetLimiter{hitErr: map[string]error{ruleFailedSignedIn.Name: fmt.Errorf("%w: timeout", ratelimit.ErrUnavailable)}}
	s := budgetService(t, lim)
	if _, err := s.Activate(fromAddress(1), malformed, testDevice(t)); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("activation: %v", err)
	}
	if v := testutil.ToFloat64(s.failed.WithLabelValues(endpointActivate)); v != 1 {
		t.Errorf("failed{activate} = %v", v)
	}
}
