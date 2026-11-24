package queue

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBackoffDelay(t *testing.T) {
	b := Backoff{Base: time.Second, Max: time.Minute}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}
	for i, w := range want {
		if got := b.Delay(i + 1); got != w {
			t.Errorf("Delay(%d) = %s, want %s", i+1, got, w)
		}
	}
	if b.Delay(0) != time.Second || b.Delay(-5) != time.Second {
		t.Error("attempt < 1 must be treated as 1")
	}
	if b.Delay(10_000) != time.Minute {
		t.Error("huge attempts must not overflow past Max")
	}
}

func TestBackoffJitter(t *testing.T) {
	b := Backoff{Base: 10 * time.Second, Max: time.Hour, Jitter: 0.5, Rand: func() float64 { return 1 }}
	if got := b.Delay(1); got != 5*time.Second {
		t.Errorf("max jitter: got %s, want 5s", got)
	}
	b.Rand = func() float64 { return 0 }
	if got := b.Delay(1); got != 10*time.Second {
		t.Errorf("zero jitter draw: got %s", got)
	}
	b.Rand = nil
	for i := 0; i < 100; i++ {
		if d := b.Delay(1); d < 5*time.Second || d > 10*time.Second {
			t.Fatalf("jittered delay %s out of [5s, 10s]", d)
		}
	}
}

func TestDecide(t *testing.T) {
	b := Backoff{Base: time.Second, Max: time.Minute}
	plain := errors.New("node unreachable")

	if d := decide(1, 5, plain, b); d.dead || d.delay != time.Second {
		t.Errorf("first failure: %+v", d)
	}
	if d := decide(5, 5, plain, b); !d.dead {
		t.Errorf("exhausted attempts must be dead: %+v", d)
	}
	if d := decide(1, 5, Permanent(plain), b); !d.dead {
		t.Errorf("permanent error must be dead: %+v", d)
	}
	if d := decide(2, 5, RetryAfter(plain, 42*time.Second), b); d.dead || d.delay != 42*time.Second {
		t.Errorf("RetryAfter must override backoff: %+v", d)
	}
	if d := decide(5, 5, RetryAfter(plain, time.Second), b); !d.dead {
		t.Errorf("RetryAfter must not exceed max attempts: %+v", d)
	}
	wrapped := errors.Join(errors.New("ctx"), Permanent(plain))
	if !IsPermanent(wrapped) || !errors.Is(wrapped, plain) {
		t.Error("Permanent must survive wrapping and preserve the cause")
	}
	if Permanent(nil) != nil || RetryAfter(nil, time.Second) != nil {
		t.Error("wrapping nil must return nil")
	}
}

func TestValidation(t *testing.T) {
	for _, k := range []string{"vpn.provision_peer", "a", "billing.process_payment2"} {
		if !ValidKind(k) {
			t.Errorf("kind %q should be valid", k)
		}
	}
	for _, k := range []string{"", "Vpn.x", "1abc", "has space", "a-b", strings.Repeat("a", 101)} {
		if ValidKind(k) {
			t.Errorf("kind %q should be invalid", k)
		}
	}
	for _, q := range []string{"default", "provisioning", "low-priority"} {
		if !ValidQueue(q) {
			t.Errorf("queue %q should be valid", q)
		}
	}
	if ValidQueue("Default") || ValidQueue("") {
		t.Error("invalid queue accepted")
	}
}

func TestNormalise(t *testing.T) {
	ctx := context.Background()
	n, err := normalise(ctx, EnqueueParams{Kind: "x.y"})
	if err != nil {
		t.Fatal(err)
	}
	if n.queue != DefaultQueue || n.maxAttempts != DefaultMaxAttempts || n.timeoutSecs != 300 || string(n.payload) != "{}" {
		t.Errorf("defaults: %+v", n)
	}
	n, err = normalise(ctx, EnqueueParams{Kind: "x.y", Timeout: 1500 * time.Millisecond})
	if err != nil || n.timeoutSecs != 2 {
		t.Errorf("timeout must round up to whole seconds: %d %v", n.timeoutSecs, err)
	}

	bad := []EnqueueParams{
		{Kind: "BAD"},
		{Kind: "x.y", Queue: "Bad Queue"},
		{Kind: "x.y", Payload: []int{1, 2}},
		{Kind: "x.y", Payload: "string"},
		{Kind: "x.y", Payload: map[string]string{"k": strings.Repeat("a", MaxPayloadBytes)}},
		{Kind: "x.y", Priority: 101},
		{Kind: "x.y", MaxAttempts: 101},
		{Kind: "x.y", MaxAttempts: -1},
		{Kind: "x.y", Timeout: time.Millisecond},
		{Kind: "x.y", Timeout: 48 * time.Hour},
		{Kind: "x.y", IdempotencyKey: strings.Repeat("k", MaxIdempotencyKey+1)},
		{Kind: "x.y", Payload: map[string]any{"f": func() {}}},
	}
	for i, p := range bad {
		if _, err := normalise(ctx, p); err == nil {
			t.Errorf("case %d (%+v) should fail validation", i, p.Kind)
		}
	}
}

func TestTruncateError(t *testing.T) {
	short := "boom"
	if truncateError(short) != short {
		t.Fatal("short errors must be unchanged")
	}
	long := strings.Repeat("é", MaxErrorLength) // 2 bytes per rune
	got := truncateError(long)
	if len(got) > MaxErrorLength || !strings.HasSuffix(got, "…[truncated]") {
		t.Fatalf("len=%d", len(got))
	}
	if !strings.HasPrefix(got, "é") || strings.ContainsRune(got, '�') {
		t.Fatal("truncation must not split a UTF-8 sequence")
	}
}

func TestJobDecodePayloadIsStrictAndPermanent(t *testing.T) {
	j := &Job{Kind: "x.y", Payload: []byte(`{"device_id":"d1","extra":1}`)}
	var p struct {
		DeviceID string `json:"device_id"`
	}
	err := j.DecodePayload(&p)
	if err == nil || !IsPermanent(err) {
		t.Fatalf("unknown fields must be a permanent error, got %v", err)
	}
	j.Payload = []byte(`{"device_id":"d1"}`)
	if err := j.DecodePayload(&p); err != nil || p.DeviceID != "d1" {
		t.Fatalf("decode: %v %+v", err, p)
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	h := HandlerFunc(func(context.Context, *Job) error { return nil })
	if err := r.Register("b.kind", h); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("a.kind", h); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("a.kind", h); err == nil {
		t.Error("duplicate registration must fail")
	}
	if err := r.Register("Bad", h); err == nil {
		t.Error("invalid kind must fail")
	}
	if err := r.Register("c.kind", nil); err == nil {
		t.Error("nil handler must fail")
	}
	if got := r.Kinds(); len(got) != 2 || got[0] != "a.kind" || got[1] != "b.kind" {
		t.Errorf("Kinds = %v", got)
	}
}
