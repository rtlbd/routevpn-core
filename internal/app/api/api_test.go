package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"go.yaml.in/yaml/v3"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/health"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/server"
	"github.com/rtlbd/routevpn-core/internal/telemetry"
)

func testHTTPConfig() config.HTTPConfig {
	return config.HTTPConfig{MaxBodyBytes: 1024, RequestTimeout: 5 * time.Second}
}

func newTestRouter(t *testing.T, checks map[string]health.CheckFunc) (http.Handler, *health.Readiness) {
	t.Helper()
	reg := prometheus.NewRegistry()
	ready := health.NewReadiness(time.Second, logger.Discard(), reg)
	for name, fn := range checks {
		ready.Add(name, fn)
	}
	h := NewRouter(RouterDeps{
		Log: logger.Discard(), HTTP: testHTTPConfig(),
		Metrics: telemetry.NewHTTPMetrics(reg, "public"), Readiness: ready,
	})
	return h, ready
}

func do(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHealthAndReadiness(t *testing.T) {
	failing := errors.New("down")
	var valkeyErr error
	h, ready := newTestRouter(t, map[string]health.CheckFunc{
		"database": func(context.Context) error { return nil },
		"valkey":   func(context.Context) error { return valkeyErr },
	})

	if rec := do(h, http.MethodGet, "/healthz"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("healthz = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, http.MethodGet, "/readyz"); rec.Code != 200 {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body.String())
	}
	valkeyErr = failing
	rec := do(h, http.MethodGet, "/readyz")
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), `"valkey":"fail"`) {
		t.Fatalf("readyz with failing valkey = %d %s", rec.Code, rec.Body.String())
	}
	// Liveness is unaffected by dependency failures.
	if rec := do(h, http.MethodGet, "/healthz"); rec.Code != 200 {
		t.Fatal("liveness must not depend on dependencies")
	}
	valkeyErr = nil
	ready.SetDraining()
	if rec := do(h, http.MethodGet, "/readyz"); rec.Code != 503 || !strings.Contains(rec.Body.String(), "draining") {
		t.Fatalf("draining readyz = %d %s", rec.Code, rec.Body.String())
	}
}

func TestUnknownRoutesReturnErrorEnvelope(t *testing.T) {
	h, _ := newTestRouter(t, nil)
	for _, tc := range []struct {
		method, path string
		status       int
		code         httpx.ErrorCode
	}{
		{http.MethodGet, "/nope", 404, httpx.CodeNotFound},
		{http.MethodGet, "/api/v1/users", 404, httpx.CodeNotFound},
		{http.MethodGet, "/api/v1/profile", 401, httpx.CodeUnauthenticated},
		{http.MethodGet, "/api/v1/admin/users", 401, httpx.CodeUnauthenticated},
		{http.MethodGet, "/api/v1/vpn/servers", 401, httpx.CodeUnauthenticated},
		{http.MethodPost, "/healthz", 405, httpx.CodeMethodNotAllowed},
	} {
		rec := do(h, tc.method, tc.path)
		var env httpx.ErrorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s %s: invalid JSON %q", tc.method, tc.path, rec.Body.String())
		}
		if rec.Code != tc.status || env.Error.Code != tc.code || env.Error.RequestID == "" {
			t.Errorf("%s %s = %d %+v", tc.method, tc.path, rec.Code, env)
		}
		if rec.Header().Get("X-Request-ID") != env.Error.RequestID {
			t.Errorf("request id header/body mismatch")
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("security headers missing on error responses")
		}
	}
}

// TestDecommissionNodeNeedsAuthentication: the decommission endpoint is an
// admin route (mounted behind authentication, MFA and nodes:write).
func TestDecommissionNodeNeedsAuthentication(t *testing.T) {
	h, _ := newTestRouter(t, nil)
	rec := do(h, http.MethodPost, "/api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001/decommission")
	var env httpx.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusUnauthorized || env.Error.Code != httpx.CodeUnauthenticated {
		t.Fatalf("unauthenticated decommission: %d %s", rec.Code, rec.Body.String())
	}
	var declared bool
	for _, ar := range v1.AdminRoutes() {
		if ar.Method == http.MethodPost && ar.Pattern == "/nodes/{nodeID}/decommission" {
			declared = ar.Permission == admin.PermNodesWrite
		}
	}
	if !declared {
		t.Fatal("POST /admin/nodes/{nodeID}/decommission must be declared with nodes:write")
	}
}

// TestDeleteNodeNeedsAuthentication: DELETE /admin/nodes/{id} is an admin
// route declared with nodes:write (the service also requires nodes:enrol).
func TestDeleteNodeNeedsAuthentication(t *testing.T) {
	h, _ := newTestRouter(t, nil)
	rec := do(h, http.MethodDelete, "/api/v1/admin/nodes/0193c4e0-0000-7000-8000-000000000001")
	var env httpx.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusUnauthorized || env.Error.Code != httpx.CodeUnauthenticated {
		t.Fatalf("unauthenticated delete: %d %s", rec.Code, rec.Body.String())
	}
	var declared bool
	for _, ar := range v1.AdminRoutes() {
		if ar.Method == http.MethodDelete && ar.Pattern == "/nodes/{nodeID}" {
			declared = ar.Permission == admin.PermNodesWrite
		}
	}
	if !declared {
		t.Fatal("DELETE /admin/nodes/{nodeID} must be declared with nodes:write")
	}
}

func TestOversizedBodyRejected(t *testing.T) {
	h, _ := newTestRouter(t, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/healthz", bytes.NewReader(make([]byte, 4096))))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestRunServersGracefulShutdownSequence(t *testing.T) {
	ready := health.NewReadiness(time.Second, logger.Discard(), nil)
	mk := func(name string) *server.Server {
		s, err := server.Listen(server.Options{Name: name, Addr: "127.0.0.1:0", Handler: ready.Handler(), ShutdownTimeout: time.Second}, logger.Discard())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	public, opsSrv := mk("public"), mk("ops")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runServers(ctx, logger.Discard(), ready, 300*time.Millisecond, public, opsSrv) }()

	waitFor(t, func() bool { return get(opsSrv.Addr().String()) == 200 })
	cancel()
	// During the drain delay the ops listener reports draining (503).
	waitFor(t, func() bool { return get(opsSrv.Addr().String()) == 503 })
	if !ready.Draining() {
		t.Fatal("readiness must be draining during shutdown")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServers: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runServers did not return")
	}
	if get(public.Addr().String()) != 0 || get(opsSrv.Addr().String()) != 0 {
		t.Fatal("servers must be closed after shutdown")
	}
}

// get performs one request on a connection that is never reused. A shared,
// keep-alive transport can leave a dialled-but-unused connection open, which
// http.Server.Shutdown treats as active for up to 5 seconds and which made
// the graceful-shutdown test flaky on Go 1.27.
func get(addr string) int {
	c := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := c.Get("http://" + addr + "/")
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// --- OpenAPI contract synchronisation ---

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

type openAPIDoc struct {
	OpenAPI    string                    `yaml:"openapi"`
	Paths      map[string]map[string]any `yaml:"paths"`
	Components struct {
		Schemas map[string]struct {
			Enum []string `yaml:"enum"`
		} `yaml:"schemas"`
	} `yaml:"components"`
}

func loadSpec(t *testing.T) openAPIDoc {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "api", "openapi", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("openapi.yaml is not valid YAML: %v", err)
	}
	if doc.OpenAPI != "3.2.1" {
		t.Fatalf("openapi version = %q, want 3.2.1", doc.OpenAPI)
	}
	return doc
}

// TestOpenAPICoversRoutes fails when a route is added to the router without
// being documented, or documented without being implemented.
func TestOpenAPICoversRoutes(t *testing.T) {
	doc := loadSpec(t)
	h, _ := newTestRouter(t, nil)

	implemented := map[string]bool{}
	err := chi.Walk(h.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		implemented[strings.ToLower(method)+" "+route] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			switch method {
			case "get", "put", "post", "delete", "patch", "head", "options":
				documented[method+" "+path] = true
			}
		}
	}
	for op := range implemented {
		if !documented[op] {
			t.Errorf("route %q is implemented but missing from api/openapi/openapi.yaml", op)
		}
	}
	for op := range documented {
		if !implemented[op] {
			t.Errorf("operation %q is documented but not implemented", op)
		}
	}
}

// TestOpenAPIErrorCodesMatchCatalogue keeps the ErrorCode enum in sync with
// the Go catalogue in internal/platform/httpx.
func TestOpenAPIErrorCodesMatchCatalogue(t *testing.T) {
	doc := loadSpec(t)
	got := append([]string(nil), doc.Components.Schemas["ErrorCode"].Enum...)
	want := []string{
		string(httpx.CodeInvalidRequest), string(httpx.CodeValidationFailed), string(httpx.CodeUnauthenticated),
		string(httpx.CodeForbidden), string(httpx.CodeNotFound), string(httpx.CodeMethodNotAllowed),
		string(httpx.CodeConflict), string(httpx.CodePayloadTooLarge), string(httpx.CodeUnsupportedMediaType),
		string(httpx.CodeRateLimited), string(httpx.CodeInternal), string(httpx.CodeServiceUnavailable),
		string(httpx.CodeTimeout), string(httpx.CodeInvalidLogin), string(httpx.CodeAccountSuspended),
		string(httpx.CodeInvalidToken), string(httpx.CodeInvalidMFACode), string(httpx.CodeMFAEnrollmentRequired),
		string(httpx.CodeSubscriptionRequired), string(httpx.CodeDeviceLimitReached), string(httpx.CodeNoServerAvailable),
		string(httpx.CodePaymentProviderUnavailable), string(httpx.CodeInvalidCard), string(httpx.CodeInsufficientBalance),
		string(httpx.CodeBandwidthLimitReached), string(httpx.CodeCardInUse), string(httpx.CodeInvalidLoginCode),
		string(httpx.CodeConfigUnavailable), string(httpx.CodeSpendLimitReached), string(httpx.CodeWalletLimitReached), string(httpx.CodeReferenceAlreadyUsed),
		string(httpx.CodePriceChanged), string(httpx.CodeAlreadyDone),
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ErrorCode enum mismatch:\n spec: %v\n code: %v", got, want)
	}
}

// TestOpenAPIHasNoNullValues catches an unquoted text with a comma inside a
// YAML flow mapping (`{ type: integer, description: Cents, paisa. }`): YAML
// cuts the text at the comma and turns the rest into a key with no value. The
// spec uses no null values on purpose, so any one is such a mistake.
func TestOpenAPIHasNoNullValues(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "api", "openapi", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("openapi.yaml is not valid YAML: %v", err)
	}
	var walk func(v any, path string)
	walk = func(v any, path string) {
		switch x := v.(type) {
		case map[string]any:
			for k, child := range x {
				if child == nil {
					t.Errorf("%s/%s has no value: quote the text before it if it contains a comma", path, k)
				}
				walk(child, path+"/"+k)
			}
		case []any:
			for i, child := range x {
				walk(child, fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
	walk(doc, "")
}

// TestDocsOpenAPICopyIsInSync enforces that docs/api/openapi.yaml is an exact
// copy of the canonical spec (run `make openapi-sync` to update it).
func TestDocsOpenAPICopyIsInSync(t *testing.T) {
	root := repoRoot(t)
	canonical, err := os.ReadFile(filepath.Join(root, "api", "openapi", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	copyB, err := os.ReadFile(filepath.Join(root, "docs", "api", "openapi.yaml"))
	if err != nil {
		t.Fatalf("docs/api/openapi.yaml missing: %v (run `make openapi-sync`)", err)
	}
	if !bytes.Equal(canonical, copyB) {
		t.Fatal("docs/api/openapi.yaml is out of date; run `make openapi-sync`")
	}
}
