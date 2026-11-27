// Package middleware contains the HTTP middleware chain shared by every
// RouteVPN HTTP server. The recommended order (outermost first) is:
//
//	RequestID → ClientIP → Observe → Recover → SecurityHeaders → CORS → BodyLimit → Timeout → router
//
// so that panics and limit violations are still logged and counted, and every
// response (including errors) carries security headers and the request ID.
package middleware

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/telemetry"
)

// Header names.
const (
	HeaderRequestID     = "X-Request-ID"
	HeaderCorrelationID = "X-Correlation-ID"
)

// RequestID assigns every request an ID. An inbound X-Request-ID (normally set
// by Nginx) is reused only when it passes reqctx.ValidID; otherwise a new one is
// generated. The correlation ID defaults to the request ID and is propagated to
// background jobs and Agent calls. Both are echoed in response headers.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(HeaderRequestID)
		if !reqctx.ValidID(id) {
			id = reqctx.NewID()
		}
		corr := r.Header.Get(HeaderCorrelationID)
		if !reqctx.ValidID(corr) {
			corr = id
		}
		ctx := reqctx.WithRequestID(r.Context(), id)
		ctx = reqctx.WithCorrelationID(ctx, corr)
		ctx = reqctx.WithUserAgent(ctx, r.UserAgent())
		w.Header().Set(HeaderRequestID, id)
		w.Header().Set(HeaderCorrelationID, corr)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// ClientIP resolves the real client address. X-Forwarded-For is honoured only
// when the direct peer is a trusted proxy; the header is then walked from
// right to left and the first address that is not itself a trusted proxy is
// the client. This prevents clients from spoofing their IP (which would
// defeat IP-based rate limiting and audit attribution).
func ClientIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ip := ResolveClientIP(r, trusted); ip.IsValid() {
				r = r.WithContext(reqctx.WithClientIP(r.Context(), ip))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ResolveClientIP implements the algorithm described on ClientIP.
func ResolveClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	peer := parseHostIP(r.RemoteAddr)
	if !peer.IsValid() || !isTrusted(peer, trusted) {
		return peer
	}
	var hops []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(h, ",")...)
	}
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break // malformed hop: stop at the last address we could trust
		}
		ip = ip.Unmap()
		client = ip
		if !isTrusted(ip, trusted) {
			break
		}
	}
	return client
}

func parseHostIP(remoteAddr string) netip.Addr {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}

func isTrusted(ip netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Observe logs one structured access-log line per request and records HTTP
// metrics. Only the path is logged, never the query string, because query
// strings may carry one-time tokens (email verification, password reset).
func Observe(log *slog.Logger, metrics *telemetry.HTTPMetrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			done := metrics.Start()
			rec := &statusRecorder{ResponseWriter: w}
			ctx, hint := httpx.WithLogHint(r.Context())
			r = r.WithContext(ctx)
			defer func() {
				elapsed := time.Since(start)
				status := rec.Status()
				route := routePattern(r)
				done(r.Method, route, status, elapsed)

				level := slog.LevelInfo
				switch {
				case status >= 500 && !hint.Expected:
					level = slog.LevelError
				case status >= 500:
					level = slog.LevelWarn // an expected refusal (httpx.Error.Expected)
				case status >= 400:
					level = slog.LevelWarn
				}
				attrs := []slog.Attr{
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.String("route", route),
					slog.Int("status", status),
					slog.Int64("bytes", rec.bytes),
					slog.Float64("duration_ms", float64(elapsed.Microseconds())/1000),
					slog.String("user_agent", truncate(r.UserAgent(), 256)),
				}
				if ip, ok := reqctx.ClientIP(r.Context()); ok {
					attrs = append(attrs, slog.String("client_ip", ip.String()))
				}
				log.LogAttrs(r.Context(), level, "http request", attrs...)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// routePattern returns the matched chi route pattern, or "unmatched" so that
// arbitrary 404 paths never become metric label values.
func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); p != "" {
			return p
		}
	}
	return "unmatched"
}

// Recover converts panics into a 500 internal_error response and logs the
// stack trace. http.ErrAbortHandler is re-panicked as the stdlib expects.
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				p := recover()
				if p == nil {
					return
				}
				if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(p)
				}
				log.ErrorContext(r.Context(), "panic in http handler",
					slog.String("panic", fmt.Sprint(p)),
					slog.String("stack", string(debug.Stack())))
				if rec, ok := w.(*statusRecorder); ok && rec.wroteHeader {
					return // too late to send an error response
				}
				httpx.WriteError(w, r, log, httpx.ErrInternal())
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// SecurityHeaders sets conservative headers appropriate for a JSON API. HSTS
// is optional because TLS is normally terminated (and HSTS set) by Nginx.
func SecurityHeaders(hsts bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			h.Set("Cache-Control", "no-store")
			if hsts {
				h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CORS implements an allow-list CORS policy. Requests without an Origin
// header (the Android client, server-to-server) are unaffected. Credentials
// (cookies) are never allowed: the API authenticates with bearer tokens.
func CORS(allowed []string, log *slog.Logger) func(http.Handler) http.Handler {
	allowedMethods := "GET, POST, PUT, PATCH, DELETE"
	allowedHeaders := "Authorization, Content-Type, Idempotency-Key, X-Request-ID, X-Correlation-ID"
	exposed := "X-Request-ID, X-Correlation-ID, Retry-After, Location, Idempotent-Replayed"
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Add("Vary", "Origin")
			ok := slices.Contains(allowed, origin)
			preflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
			if preflight {
				w.Header().Add("Vary", "Access-Control-Request-Method")
				w.Header().Add("Vary", "Access-Control-Request-Headers")
				if !ok {
					httpx.WriteError(w, r, log, httpx.ErrForbidden())
					return
				}
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", allowedMethods)
				w.Header().Set("Access-Control-Allow-Headers", allowedHeaders)
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if ok {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Expose-Headers", exposed)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// BodyLimit rejects bodies larger than limit. A declared Content-Length above
// the limit is rejected immediately; chunked bodies are capped by
// http.MaxBytesReader and surface as payload_too_large when decoded.
func BodyLimit(limit int64, log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > limit {
				httpx.WriteError(w, r, log, httpx.ErrPayloadTooLarge())
				return
			}
			if r.Body != nil && r.Body != http.NoBody {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Timeout bounds the handler's context. Handlers must pass the context to all
// I/O so the deadline propagates to PostgreSQL, Valkey and gRPC calls.
func Timeout(d time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// statusRecorder captures the status code and byte count of a response while
// preserving optional interfaces via Unwrap (for http.ResponseController).
type statusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.status = code
		s.wroteHeader = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

// Status returns the response status (200 if the handler wrote nothing).
func (s *statusRecorder) Status() int {
	if s.status == 0 {
		return http.StatusOK
	}
	return s.status
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Flush supports streaming responses.
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack supports protocol upgrades where the underlying writer allows it.
func (s *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := s.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("hijacking not supported")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…(" + strconv.Itoa(len(s)) + " bytes)"
}
