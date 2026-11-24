//go:build e2e

// Package e2e runs black-box tests against a running RouteVPN stack through
// its public entry point (Nginx). Run with:
//
//	ROUTEVPN_E2E_BASE_URL=http://127.0.0.1:8080 go test -tags e2e ./tests/e2e/...
//
// or `make e2e` after `docker compose up -d`.
package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func baseURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("ROUTEVPN_E2E_BASE_URL")
	if u == "" {
		t.Skip("ROUTEVPN_E2E_BASE_URL is not set")
	}
	return strings.TrimRight(u, "/")
}

var client = &http.Client{
	Timeout:   10 * time.Second,
	Transport: &http.Transport{Proxy: nil}, // talk to the stack directly
}

func get(t *testing.T, url string, header map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func TestLivenessThroughProxy(t *testing.T) {
	resp, body := get(t, baseURL(t)+"/healthz", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"status":"ok"`) {
		t.Fatalf("healthz = %d %s", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Error("X-Request-ID missing")
	}
}

func TestInternalEndpointsAreNotPublic(t *testing.T) {
	for _, p := range []string{"/readyz", "/metrics"} {
		resp, body := get(t, baseURL(t)+p, nil)
		if resp.StatusCode != 404 || strings.Contains(string(body), "routevpn_") || strings.Contains(string(body), "checks") {
			t.Errorf("%s must be hidden at the edge: %d %s", p, resp.StatusCode, body)
		}
	}
}

func TestErrorEnvelopeAndSecurityHeaders(t *testing.T) {
	resp, body := get(t, baseURL(t)+"/api/v1/does-not-exist", nil)
	var env struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("not JSON: %s", body)
	}
	if resp.StatusCode != 404 || env.Error.Code != "not_found" || env.Error.RequestID != resp.Header.Get("X-Request-ID") {
		t.Fatalf("resp = %d %+v", resp.StatusCode, env)
	}
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Cache-Control":          "no-store",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := resp.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if v := resp.Header.Get("Server"); strings.Contains(v, "/") {
		t.Errorf("Server header leaks version: %q", v)
	}
}

func TestClientCannotChooseRequestID(t *testing.T) {
	resp, _ := get(t, baseURL(t)+"/healthz", map[string]string{"X-Request-ID": "client-chosen-id"})
	if resp.Header.Get("X-Request-ID") == "client-chosen-id" {
		t.Fatal("edge must assign request IDs; client-supplied IDs must not be trusted")
	}
}

func TestEdgeRateLimitReturnsJSON429(t *testing.T) {
	url := baseURL(t) + "/api/v1/rate-limit-probe"
	var mu sync.Mutex
	limited := 0
	var sample string
	var wg sync.WaitGroup
	for i := 0; i < 150; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := client.Get(url)
			if err != nil {
				return
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				mu.Lock()
				limited++
				sample = string(b)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if limited == 0 {
		t.Fatal("expected some requests to be rate limited at the edge")
	}
	if !strings.Contains(sample, `"code":"rate_limited"`) {
		t.Fatalf("429 body must use the error envelope: %s", sample)
	}
	time.Sleep(2 * time.Second) // let the bucket refill for subsequent tests
}
