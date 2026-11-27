// Package ratelimit implements fixed-window rate limiting backed by Valkey.
//
// Counters are transient coordination state: losing them (Valkey restart)
// only resets limits early, which is why they may live in Valkey rather than
// PostgreSQL. Keys are hashed before storage so raw e-mail addresses and IP
// addresses are never written to Valkey.
package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/valkey-io/valkey-go"
)

// Rule is a named limit: at most Limit events per Window per key.
type Rule struct {
	Name   string
	Limit  int64
	Window time.Duration
	// FailOpen allows the request when Valkey is unavailable. Security
	// controls (login, password reset, MFA) must use FailOpen=false.
	FailOpen bool
}

// Decision is the outcome of a limiter call.
type Decision struct {
	Allowed    bool
	Count      int64
	Limit      int64
	RetryAfter time.Duration
}

// ErrUnavailable is returned when Valkey cannot be reached.
var ErrUnavailable = errors.New("ratelimit: backend unavailable")

var ruleName = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,63}$`)

// hitScript increments the counter and starts the window on the first hit.
// Returns {count, ttl_ms}.
var hitScript = valkey.NewLuaScript(`
local c = redis.call('INCR', KEYS[1])
if c == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then redis.call('PEXPIRE', KEYS[1], ARGV[1]); ttl = tonumber(ARGV[1]) end
return {c, ttl}
`)

// peekScript reads the counter without changing it. Returns {count, ttl_ms}.
var peekScript = valkey.NewLuaScript(`
local c = tonumber(redis.call('GET', KEYS[1]) or '0')
local ttl = redis.call('PTTL', KEYS[1])
return {c, ttl}
`)

// Limiter evaluates rules against Valkey.
type Limiter struct {
	client    valkey.Client
	decisions *prometheus.CounterVec
}

// New returns a Limiter. reg may be nil.
func New(client valkey.Client, reg prometheus.Registerer) *Limiter {
	l := &Limiter{client: client}
	l.decisions = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "ratelimit", Name: "decisions_total",
		Help: "Rate-limit decisions by rule and result (allowed, limited, error).",
	}, []string{"rule", "result"})
	if reg != nil {
		reg.MustRegister(l.decisions)
	}
	return l
}

func validate(r Rule) error {
	if !ruleName.MatchString(r.Name) || r.Limit < 1 || r.Window < time.Second {
		return fmt.Errorf("ratelimit: invalid rule %+v", r)
	}
	return nil
}

// storageKey hashes the caller-supplied key so raw identifiers are never
// stored in Valkey.
func storageKey(r Rule, key string) string {
	sum := sha256.Sum256([]byte(r.Name + "\x00" + key))
	return "rl:" + r.Name + ":" + hex.EncodeToString(sum[:16])
}

// Hit records one event and reports whether it is within the limit.
func (l *Limiter) Hit(ctx context.Context, r Rule, key string) (Decision, error) {
	if err := validate(r); err != nil {
		return Decision{}, err
	}
	count, ttl, err := l.run(ctx, hitScript, r, key, true)
	if err != nil {
		return l.onError(r, err)
	}
	d := Decision{Allowed: count <= r.Limit, Count: count, Limit: r.Limit}
	if !d.Allowed {
		d.RetryAfter = ttl
	}
	l.record(r, d)
	return d, nil
}

// Exceeded reports whether the counter has already reached the limit,
// without recording an event. Used to count only failures (e.g. failed
// logins): call Exceeded before the attempt and Hit after a failure.
func (l *Limiter) Exceeded(ctx context.Context, r Rule, key string) (Decision, error) {
	if err := validate(r); err != nil {
		return Decision{}, err
	}
	count, ttl, err := l.run(ctx, peekScript, r, key, false)
	if err != nil {
		return l.onError(r, err)
	}
	d := Decision{Allowed: count < r.Limit, Count: count, Limit: r.Limit}
	if !d.Allowed {
		d.RetryAfter = ttl
	}
	l.record(r, d)
	return d, nil
}

// Reset clears the counter (e.g. after a successful login).
func (l *Limiter) Reset(ctx context.Context, r Rule, key string) error {
	if err := validate(r); err != nil {
		return err
	}
	if err := l.client.Do(ctx, l.client.B().Del().Key(storageKey(r, key)).Build()).Error(); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (l *Limiter) run(ctx context.Context, s *valkey.Lua, r Rule, key string, withWindow bool) (int64, time.Duration, error) {
	var args []string
	if withWindow {
		args = []string{fmt.Sprint(r.Window.Milliseconds())}
	}
	vals, err := s.Exec(ctx, l.client, []string{storageKey(r, key)}, args).ToArray()
	if err != nil {
		return 0, 0, err
	}
	if len(vals) != 2 {
		return 0, 0, fmt.Errorf("unexpected script reply of length %d", len(vals))
	}
	count, err := vals[0].AsInt64()
	if err != nil {
		return 0, 0, err
	}
	ttlMS, err := vals[1].AsInt64()
	if err != nil {
		return 0, 0, err
	}
	ttl := time.Duration(max(ttlMS, 0)) * time.Millisecond
	if ttl == 0 && count > 0 {
		ttl = r.Window
	}
	return count, ttl, nil
}

func (l *Limiter) onError(r Rule, err error) (Decision, error) {
	l.decisions.WithLabelValues(r.Name, "error").Inc()
	if r.FailOpen {
		return Decision{Allowed: true, Limit: r.Limit}, nil
	}
	return Decision{Allowed: false, Limit: r.Limit}, fmt.Errorf("%w: %w", ErrUnavailable, err)
}

func (l *Limiter) record(r Rule, d Decision) {
	result := "allowed"
	if !d.Allowed {
		result = "limited"
	}
	l.decisions.WithLabelValues(r.Name, result).Inc()
}

// IPKey returns the limiter key for a client address. IPv6 addresses are
// reduced to their /64 network, because a single subscriber typically
// controls a whole /64 and could otherwise rotate addresses to evade limits.
func IPKey(ip netip.Addr) string {
	if !ip.IsValid() {
		return "ip:unknown"
	}
	ip = ip.Unmap()
	if ip.Is6() {
		p, err := ip.Prefix(64)
		if err == nil {
			return "ip6:" + p.String()
		}
	}
	return "ip4:" + ip.String()
}

// ExceededError reports a request rejected by a rule and when to retry.
type ExceededError struct{ RetryAfter time.Duration }

func (e *ExceededError) Error() string { return "rate limited" }

// Hitter is the part of Limiter that Enforce needs.
type Hitter interface {
	Hit(ctx context.Context, r Rule, key string) (Decision, error)
}

// Enforce records one event and returns *ExceededError when the rule's limit
// is exceeded, or an error wrapping ErrUnavailable when the limiter cannot
// decide and the rule fails closed.
func Enforce(ctx context.Context, l Hitter, r Rule, key string) error {
	d, err := l.Hit(ctx, r, key)
	if err != nil {
		return err
	}
	if !d.Allowed {
		return &ExceededError{RetryAfter: d.RetryAfter}
	}
	return nil
}
