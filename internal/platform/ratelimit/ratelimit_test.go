package ratelimit

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/valkey-io/valkey-go"
)

func TestIPKey(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7":          "ip4:203.0.113.7",
		"::ffff:203.0.113.7":   "ip4:203.0.113.7",
		"2001:db8:1:2:3:4:5:6": "ip6:2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1": "ip6:2001:db8:1:2::/64",
	}
	for in, want := range cases {
		if got := IPKey(netip.MustParseAddr(in)); got != want {
			t.Errorf("IPKey(%s) = %s, want %s", in, got, want)
		}
	}
	if IPKey(netip.Addr{}) != "ip:unknown" {
		t.Error("invalid address must map to a fixed key")
	}
}

func TestStorageKeyHidesIdentifiers(t *testing.T) {
	r := Rule{Name: "login.email", Limit: 5, Window: time.Minute}
	k := storageKey(r, "alice@example.com")
	if strings.Contains(k, "alice") || !strings.HasPrefix(k, "rl:login.email:") {
		t.Fatalf("storage key %q leaks the identifier", k)
	}
	if storageKey(r, "alice@example.com") != k || storageKey(r, "bob@example.com") == k {
		t.Fatal("storage key must be deterministic and distinct per key")
	}
}

func TestInvalidRulesRejected(t *testing.T) {
	l := New(nil, nil)
	for _, r := range []Rule{
		{Name: "", Limit: 1, Window: time.Minute},
		{Name: "Bad Name", Limit: 1, Window: time.Minute},
		{Name: "x", Limit: 0, Window: time.Minute},
		{Name: "x", Limit: 1, Window: time.Millisecond},
	} {
		if _, err := l.Hit(context.Background(), r, "k"); err == nil {
			t.Errorf("rule %+v should be rejected", r)
		}
	}
}

func valkeyClient(t *testing.T) valkey.Client {
	t.Helper()
	addr := os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("integration test skipped: ROUTEVPN_TEST_VALKEY_ADDR is not set")
	}
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{addr}, Password: os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD"), DisableCache: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func uniqueRule(limit int64, window time.Duration, failOpen bool) Rule {
	return Rule{Name: "test." + strings.ReplaceAll(uuid.NewString()[:8], "-", ""), Limit: limit, Window: window, FailOpen: failOpen}
}

func TestHitEnforcesLimitAndWindow(t *testing.T) {
	c := valkeyClient(t)
	reg := prometheus.NewRegistry()
	l := New(c, reg)
	ctx := context.Background()
	r := uniqueRule(3, 2*time.Second, false)

	for i := 1; i <= 3; i++ {
		d, err := l.Hit(ctx, r, "k1")
		if err != nil || !d.Allowed || d.Count != int64(i) {
			t.Fatalf("hit %d: %+v %v", i, d, err)
		}
	}
	d, err := l.Hit(ctx, r, "k1")
	if err != nil || d.Allowed || d.RetryAfter <= 0 || d.RetryAfter > 2*time.Second {
		t.Fatalf("4th hit must be limited with Retry-After in (0, 2s]: %+v %v", d, err)
	}
	// Other keys are independent.
	if d, _ := l.Hit(ctx, r, "k2"); !d.Allowed {
		t.Fatal("independent key limited")
	}
	// The window expires.
	time.Sleep(2100 * time.Millisecond)
	if d, err := l.Hit(ctx, r, "k1"); err != nil || !d.Allowed || d.Count != 1 {
		t.Fatalf("after window: %+v %v", d, err)
	}
	if v := testutil.ToFloat64(l.decisions.WithLabelValues(r.Name, "limited")); v != 1 {
		t.Errorf("limited metric = %v", v)
	}
}

func TestExceededAndReset(t *testing.T) {
	c := valkeyClient(t)
	l := New(c, nil)
	ctx := context.Background()
	r := uniqueRule(2, time.Minute, false)

	if d, err := l.Exceeded(ctx, r, "user"); err != nil || !d.Allowed || d.Count != 0 {
		t.Fatalf("fresh key: %+v %v", d, err)
	}
	_, _ = l.Hit(ctx, r, "user")
	if d, _ := l.Exceeded(ctx, r, "user"); !d.Allowed {
		t.Fatal("one failure of two must still be allowed")
	}
	_, _ = l.Hit(ctx, r, "user")
	d, err := l.Exceeded(ctx, r, "user")
	if err != nil || d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("limit reached must block: %+v %v", d, err)
	}
	// Exceeded never increments.
	if d2, _ := l.Exceeded(ctx, r, "user"); d2.Count != 2 {
		t.Fatalf("Exceeded changed the counter: %d", d2.Count)
	}
	if err := l.Reset(ctx, r, "user"); err != nil {
		t.Fatal(err)
	}
	if d, _ := l.Exceeded(ctx, r, "user"); !d.Allowed || d.Count != 0 {
		t.Fatalf("after reset: %+v", d)
	}
}

func TestBackendFailureHonoursFailMode(t *testing.T) {
	valkeyClient(t) // skip unless a Valkey server is configured
	// A closed client fails every command deterministically.
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")},
		Password:    os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD"), DisableCache: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	l := New(c, nil)
	ctx := context.Background()

	closed := uniqueRule(5, time.Minute, false)
	d, err := l.Hit(ctx, closed, "k")
	if !errors.Is(err, ErrUnavailable) || d.Allowed {
		t.Fatalf("fail-closed rule must deny with ErrUnavailable: %+v %v", d, err)
	}
	if _, err := l.Exceeded(ctx, closed, "k"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Exceeded must report ErrUnavailable: %v", err)
	}
	open := uniqueRule(5, time.Minute, true)
	d, err = l.Hit(ctx, open, "k")
	if err != nil || !d.Allowed {
		t.Fatalf("fail-open rule must allow: %+v %v", d, err)
	}
}
