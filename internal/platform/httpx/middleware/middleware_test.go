package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/telemetry"
)

func TestRequestIDGeneratesAndPropagates(t *testing.T) {
	var gotReq, gotCorr string
	h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = reqctx.RequestID(r.Context())
		gotCorr = reqctx.CorrelationID(r.Context())
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !reqctx.ValidID(gotReq) || gotCorr != gotReq {
		t.Fatalf("req=%q corr=%q", gotReq, gotCorr)
	}
	if rec.Header().Get(HeaderRequestID) != gotReq || rec.Header().Get(HeaderCorrelationID) != gotCorr {
		t.Fatal("IDs must be echoed in response headers")
	}
}

func TestRequestIDReusesValidAndRejectsInvalidInbound(t *testing.T) {
	var gotReq, gotCorr string
	h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq, gotCorr = reqctx.RequestID(r.Context()), reqctx.CorrelationID(r.Context())
	}))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(HeaderRequestID, "nginx-abc123")
	r.Header.Set(HeaderCorrelationID, "flow-7")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if gotReq != "nginx-abc123" || gotCorr != "flow-7" {
		t.Fatalf("req=%q corr=%q", gotReq, gotCorr)
	}

	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(HeaderRequestID, "evil\r\nSet-Cookie: x=1")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if strings.Contains(gotReq, "evil") || !reqctx.ValidID(gotReq) {
		t.Fatalf("invalid inbound request id must be replaced, got %q", gotReq)
	}
}

func TestResolveClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12")}
	tests := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct untrusted peer ignores XFF", "203.0.113.9:5555", []string{"1.2.3.4"}, "203.0.113.9"},
		{"trusted proxy single hop", "10.0.0.2:5555", []string{"198.51.100.7"}, "198.51.100.7"},
		{"spoofed leftmost entry is ignored", "10.0.0.2:5555", []string{"6.6.6.6, 198.51.100.7"}, "198.51.100.7"},
		{"chain of trusted proxies", "10.0.0.2:1", []string{"198.51.100.7, 172.16.0.5"}, "198.51.100.7"},
		{"multiple headers", "10.0.0.2:1", []string{"6.6.6.6", "198.51.100.7"}, "198.51.100.7"},
		{"trusted proxy without XFF", "10.0.0.2:1", nil, "10.0.0.2"},
		{"malformed hop stops walk", "10.0.0.2:1", []string{"198.51.100.7, garbage"}, "10.0.0.2"},
		{"ipv6 peer", "[2001:db8::1]:443", nil, "2001:db8::1"},
		{"ipv4-mapped peer is unmapped", "[::ffff:203.0.113.9]:1", nil, "203.0.113.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := ResolveClientIP(r, trusted); got.String() != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func newObserved(t *testing.T, h http.Handler) (http.Handler, *bytes.Buffer, *prometheus.Registry) {
	t.Helper()
	var logs bytes.Buffer
	log := logger.New(&logs, logger.Options{})
	reg := prometheus.NewRegistry()
	m := telemetry.NewHTTPMetrics(reg, "test")
	r := chi.NewRouter()
	r.Use(RequestID, Observe(log, m), Recover(log))
	r.Get("/things/{id}", h.ServeHTTP)
	return r, &logs, reg
}

func TestObserveLogsWithoutQueryAndUsesRoutePattern(t *testing.T) {
	h, logs, reg := newObserved(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("hi"))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/things/42?token=supersecret", nil))

	line := logs.String()
	if strings.Contains(line, "supersecret") {
		t.Fatalf("query string leaked into access log: %s", line)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &entry); err != nil {
		t.Fatalf("access log not JSON: %v %s", err, line)
	}
	if entry["route"] != "/things/{id}" || entry["status"] != float64(418) || entry["bytes"] != float64(2) || entry["request_id"] == nil {
		t.Fatalf("access log entry = %v", entry)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range families {
		if f.GetName() == "routevpn_http_requests_total" {
			for _, m := range f.GetMetric() {
				labels := map[string]string{}
				for _, l := range m.GetLabel() {
					labels[l.GetName()] = l.GetValue()
				}
				if labels["route"] == "/things/{id}" && labels["code"] == "418" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("request metric with route pattern not recorded")
	}
}

func TestRecoverReturnsEnvelope(t *testing.T) {
	h, logs, _ := newObserved(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("kaboom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/things/1", nil))
	if rec.Code != 500 {
		t.Fatalf("code=%d", rec.Code)
	}
	var env httpx.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code != httpx.CodeInternal || env.Error.RequestID == "" {
		t.Fatalf("body=%s err=%v", rec.Body.String(), err)
	}
	if strings.Contains(rec.Body.String(), "kaboom") {
		t.Fatal("panic value leaked to client")
	}
	if !strings.Contains(logs.String(), "kaboom") || !strings.Contains(logs.String(), `"status":500`) {
		t.Fatalf("panic must be logged and access-logged as 500: %s", logs.String())
	}
}

func TestSecurityHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	SecurityHeaders(true)(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for k, want := range map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "no-referrer",
		"Cache-Control":             "no-store",
		"Strict-Transport-Security": "max-age=63072000; includeSubDomains",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	rec = httptest.NewRecorder()
	SecurityHeaders(false)(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS must be off when disabled")
	}
}

func TestCORS(t *testing.T) {
	h := CORS([]string{"https://admin.example.com"}, logger.Discard())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// No Origin: untouched.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Code != 200 {
		t.Fatal("non-CORS request must be untouched")
	}

	// Allowed simple request.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Origin", "https://admin.example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://admin.example.com" {
		t.Fatal("allowed origin must be echoed")
	}
	if rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("credentials must never be allowed")
	}
	if exp := rec.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(exp, "Idempotent-Replayed") || !strings.Contains(exp, "Location") {
		t.Fatalf("exposed headers: %q", exp)
	}

	// Disallowed simple request: no CORS headers (browser blocks the read).
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Origin", "https://evil.example.net")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("disallowed origin must not be echoed")
	}

	// Allowed preflight.
	r = httptest.NewRequest(http.MethodOptions, "/", nil)
	r.Header.Set("Origin", "https://admin.example.com")
	r.Header.Set("Access-Control-Request-Method", "POST")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent || !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight code=%d headers=%v", rec.Code, rec.Header())
	}

	// Disallowed preflight.
	r.Header.Set("Origin", "https://evil.example.net")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disallowed preflight code=%d", rec.Code)
	}
}

func TestBodyLimit(t *testing.T) {
	var readErr error
	h := BodyLimit(16, logger.Discard())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
	}))

	// Declared Content-Length over the limit: rejected before the handler.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("a", 64))))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code=%d", rec.Code)
	}

	// Unknown length (chunked): capped while reading.
	r := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader(strings.Repeat("a", 64))))
	r.ContentLength = -1
	h.ServeHTTP(httptest.NewRecorder(), r)
	var mbe *http.MaxBytesError
	if readErr == nil || !asMaxBytes(readErr, &mbe) {
		t.Fatalf("expected MaxBytesError, got %v", readErr)
	}
}

func asMaxBytes(err error, target **http.MaxBytesError) bool {
	return errors.As(err, target)
}

func TestTimeoutSetsDeadline(t *testing.T) {
	var deadline time.Time
	var ok bool
	Timeout(time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadline, ok = r.Context().Deadline()
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if !ok || time.Until(deadline) > time.Second {
		t.Fatalf("deadline=%v ok=%v", deadline, ok)
	}
}

// Expected refusals (no capacity, payment not configured) are 503s logged
// as warnings; any other 5xx stays an error.
func TestObserveLogsExpectedRefusalsAsWarnings(t *testing.T) {
	for _, tc := range []struct {
		err   *httpx.Error
		level string
	}{
		{httpx.NewError(http.StatusServiceUnavailable, httpx.CodePaymentProviderUnavailable, "x"), "WARN"},
		{httpx.NewError(http.StatusServiceUnavailable, httpx.CodeNoServerAvailable, "x"), "WARN"},
		{httpx.NewError(http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "x"), "ERROR"},
		{httpx.ErrInternal(), "ERROR"},
	} {
		var logs bytes.Buffer
		log := logger.New(&logs, logger.Options{})
		r := chi.NewRouter()
		r.Use(RequestID, Observe(log, telemetry.NewHTTPMetrics(prometheus.NewRegistry(), "test")))
		r.Get("/x", func(w http.ResponseWriter, req *http.Request) { httpx.WriteError(w, req, log, tc.err) })
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		if rec.Code != tc.err.Status {
			t.Fatalf("%s: status %d", tc.err.Code, rec.Code)
		}
		lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("%s: log lines %q", tc.err.Code, lines)
		}
		for _, l := range lines {
			var e map[string]any
			if err := json.Unmarshal([]byte(l), &e); err != nil || e["level"] != tc.level {
				t.Fatalf("%s: want %s, got %s", tc.err.Code, tc.level, l)
			}
		}
	}
}
