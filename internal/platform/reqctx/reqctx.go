// Package reqctx carries request-scoped identifiers (request ID, correlation
// ID, client IP) through context.Context so that logs, jobs and outbound calls
// can be correlated end to end.
package reqctx

import (
	"context"
	"net/netip"

	"github.com/google/uuid"
)

type ctxKey int

const (
	requestIDKey ctxKey = iota
	correlationIDKey
	clientIPKey
	userAgentKey
)

// MaxUserAgentLength bounds the stored User-Agent (audit, sessions).
const MaxUserAgentLength = 512

// MaxIDLength is the maximum accepted length of an externally supplied ID.
const MaxIDLength = 128

// NewID returns a new random, time-ordered identifier (UUIDv7).
func NewID() string {
	id, err := uuid.NewV7()
	if err != nil {
		// NewV7 only fails if the system random source fails; fall back to v4
		// which panics in that same situation, matching crypto/rand semantics.
		return uuid.NewString()
	}
	return id.String()
}

// ValidID reports whether s is acceptable as an externally supplied request or
// correlation ID. Only a conservative character set is allowed so that IDs can
// never be used for log or header injection.
func ValidID(s string) bool {
	if len(s) == 0 || len(s) > MaxIDLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.', c == ':':
		default:
			return false
		}
	}
	return true
}

// WithRequestID returns a copy of ctx carrying the request ID.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

// RequestID returns the request ID stored in ctx, or "".
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey).(string)
	return v
}

// WithCorrelationID returns a copy of ctx carrying the correlation ID.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationIDKey, id)
}

// CorrelationID returns the correlation ID stored in ctx, or "".
func CorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(correlationIDKey).(string)
	return v
}

// WithClientIP returns a copy of ctx carrying the resolved client IP.
func WithClientIP(ctx context.Context, ip netip.Addr) context.Context {
	return context.WithValue(ctx, clientIPKey, ip)
}

// ClientIP returns the resolved client IP stored in ctx.
func ClientIP(ctx context.Context) (netip.Addr, bool) {
	v, ok := ctx.Value(clientIPKey).(netip.Addr)
	return v, ok && v.IsValid()
}

// WithUserAgent returns a copy of ctx carrying the request's User-Agent,
// truncated to MaxUserAgentLength bytes on a UTF-8 boundary.
func WithUserAgent(ctx context.Context, ua string) context.Context {
	if len(ua) > MaxUserAgentLength {
		cut := MaxUserAgentLength
		for cut > 0 && (ua[cut]&0xC0) == 0x80 {
			cut--
		}
		ua = ua[:cut]
	}
	return context.WithValue(ctx, userAgentKey, ua)
}

// UserAgent returns the User-Agent stored in ctx, or "".
func UserAgent(ctx context.Context) string {
	v, _ := ctx.Value(userAgentKey).(string)
	return v
}
