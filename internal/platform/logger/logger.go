// Package logger builds the structured JSON logger used by every RouteVPN
// process. It adds request/correlation IDs from the context automatically and
// redacts attributes whose keys indicate sensitive content.
package logger

import (
	"context"
	"io"
	"log/slog"
	"strings"

	"github.com/routetechnologies/routevpn-core/internal/platform/reqctx"
)

// RedactedValue replaces the value of any sensitive attribute.
const RedactedValue = "[REDACTED]"

// sensitiveKeyFragments are matched case-insensitively against attribute
// keys (with '-' normalised to '_'). Matching is by substring so that keys
// such as "refresh_token" or "x_api_key" are covered. Over-redaction is the
// intended failure mode.
var sensitiveKeyFragments = []string{
	"password", "passwd", "secret", "token", "authorization", "cookie",
	"private_key", "privatekey", "api_key", "apikey", "credential",
	"database_url", "dsn", "connection_string", "otp", "totp",
}

// Options configure New.
type Options struct {
	Level   slog.Leveler
	Service string
	Version string
}

// New returns a JSON logger writing to w.
func New(w io.Writer, opts Options) *slog.Logger {
	level := opts.Level
	if level == nil {
		level = slog.LevelInfo
	}
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: redactAttr,
	})
	l := slog.New(&contextHandler{inner: h})
	var attrs []any
	if opts.Service != "" {
		attrs = append(attrs, slog.String("service", opts.Service))
	}
	if opts.Version != "" {
		attrs = append(attrs, slog.String("version", opts.Version))
	}
	if len(attrs) > 0 {
		l = l.With(attrs...)
	}
	return l
}

// Discard returns a logger that drops all records; intended for tests.
func Discard() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// IsSensitiveKey reports whether an attribute key must be redacted.
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
	for _, frag := range sensitiveKeyFragments {
		if strings.Contains(k, frag) {
			return true
		}
	}
	return false
}

func redactAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindGroup {
		return a
	}
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, RedactedValue)
	}
	return a
}

// contextHandler enriches records with identifiers stored in the context.
type contextHandler struct {
	inner slog.Handler
}

func (h *contextHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if ctx != nil {
		if id := reqctx.RequestID(ctx); id != "" {
			r.AddAttrs(slog.String("request_id", id))
		}
		if id := reqctx.CorrelationID(ctx); id != "" {
			r.AddAttrs(slog.String("correlation_id", id))
		}
	}
	return h.inner.Handle(ctx, r)
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{inner: h.inner.WithAttrs(attrs)}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{inner: h.inner.WithGroup(name)}
}
