package probe

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestURLFor(t *testing.T) {
	cases := map[string]string{
		":9091":          "http://127.0.0.1:9091/readyz",
		"0.0.0.0:9091":   "http://127.0.0.1:9091/readyz",
		"[::]:9091":      "http://127.0.0.1:9091/readyz",
		"10.1.2.3:9091":  "http://10.1.2.3:9091/readyz",
		"localhost:9091": "http://localhost:9091/readyz",
	}
	for in, want := range cases {
		got, err := URLFor(in, "/readyz")
		if err != nil || got != want {
			t.Errorf("URLFor(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := URLFor("9091", "/x"); err == nil {
		t.Error("expected error for address without port separator")
	}
}

func TestCheckAndMain(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer bad.Close()

	if err := Check(context.Background(), ok.URL, time.Second); err != nil {
		t.Fatalf("healthy endpoint: %v", err)
	}
	if err := Check(context.Background(), bad.URL, time.Second); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("unhealthy endpoint: %v", err)
	}
	if code := Main(strings.TrimPrefix(ok.URL, "http://"), "/", io.Discard); code != 0 {
		t.Fatalf("Main healthy = %d", code)
	}
	if code := Main(strings.TrimPrefix(bad.URL, "http://"), "/", io.Discard); code != 1 {
		t.Fatalf("Main unhealthy = %d", code)
	}
	if code := Main("127.0.0.1:1", "/", io.Discard); code != 1 {
		t.Fatalf("Main unreachable = %d", code)
	}
}
