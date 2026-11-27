package reqctx

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNewIDIsValidAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewID()
		if !ValidID(id) {
			t.Fatalf("generated ID %q is not valid", id)
		}
		if seen[id] {
			t.Fatalf("duplicate ID %q", id)
		}
		seen[id] = true
	}
}

func TestValidID(t *testing.T) {
	valid := []string{"abc", "A-b_c.d:e", "0190f1d8-7b5c-7cc5-a8a6-0c2a2a4c1e3f"}
	invalid := []string{"", "has space", "new\nline", "quote\"", strings.Repeat("a", MaxIDLength+1), "ünïcode", "<script>"}
	for _, s := range valid {
		if !ValidID(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range invalid {
		if ValidID(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
}

func TestContextRoundTrip(t *testing.T) {
	ctx := context.Background()
	if RequestID(ctx) != "" || CorrelationID(ctx) != "" {
		t.Fatal("empty context should have no IDs")
	}
	if _, ok := ClientIP(ctx); ok {
		t.Fatal("empty context should have no client IP")
	}
	ctx = WithRequestID(ctx, "r")
	ctx = WithCorrelationID(ctx, "c")
	ctx = WithClientIP(ctx, netip.MustParseAddr("203.0.113.7"))
	if RequestID(ctx) != "r" || CorrelationID(ctx) != "c" {
		t.Fatal("IDs not round-tripped")
	}
	if ip, ok := ClientIP(ctx); !ok || ip.String() != "203.0.113.7" {
		t.Fatalf("ClientIP = %v %v", ip, ok)
	}
}

func TestUserAgent(t *testing.T) {
	if UserAgent(context.Background()) != "" {
		t.Fatal("empty context must have no user agent")
	}
	if got := UserAgent(WithUserAgent(context.Background(), "RouteVPN-Android/1.0")); got != "RouteVPN-Android/1.0" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("é", MaxUserAgentLength) // 2 bytes per rune
	got := UserAgent(WithUserAgent(context.Background(), long))
	if len(got) > MaxUserAgentLength || strings.ContainsRune(got, '\uFFFD') || !utf8.ValidString(got) {
		t.Fatalf("truncation broke UTF-8 or the limit: len=%d", len(got))
	}
}
